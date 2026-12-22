// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

type Executor struct {
	// runID scopes every finding this run accepts. A store directory may be
	// shared with earlier runs, and their evidence is not this run's evidence.
	runID     string
	identity  Identity
	inventory *Inventory
	registry  *tool.Registry
	obs       *ObservationLog
	store     *FindingStore
	head      string

	mu              sync.Mutex
	reqs            map[string]*RequirementStatus
	order           []string
	rejected        []string
	revisions       map[string]string
	lastObservation string
	calls           int
	closed          bool
	// finalSubmitted and finalRejected record the fate of the final submission
	// attempt, which the loop itself does not report: a rejected submission ends
	// the run indistinguishable from a run that never submitted.
	finalSubmitted bool
	finalRejected  bool

	// specs is the caller's requirement metadata, kept so validation can refuse a
	// violation of an optional or ambiguous obligation.
	specs map[string]Requirement
	// insufficient records the requirements the submission declared it could not
	// establish, with the reason. This is what separates "insufficient evidence"
	// from "never examined".
	insufficient map[string]string
	// Coverage counters.
	searches  []string
	truncated int
	refusals  int

	// Derived-intent state. A task launched without a requirement set declares
	// its own interpretation through ToolIntent; a supplied set leaves these
	// empty and the tool refuses to run.
	derive         bool
	ownerText      string
	intentVersions []IntentVersion
	intentDigest   string
	recorder       ToolRecorder
	recorderErr    error
}

func newExecutor(runID string, identity Identity, inv *Inventory, reg *tool.Registry, obs *ObservationLog, store *FindingStore, reqs []Requirement) *Executor {
	e := &Executor{
		runID: runID, identity: identity, inventory: inv, registry: reg, obs: obs, store: store, head: identity.Head,
		reqs:      make(map[string]*RequirementStatus, len(reqs)),
		specs:     make(map[string]Requirement, len(reqs)),
		revisions: make(map[string]string), insufficient: make(map[string]string),
	}
	for _, req := range reqs {
		e.specs[req.ID] = req
		e.reqs[req.ID] = &RequirementStatus{
			ID: req.ID, Text: req.Text, Kind: req.Kind, Source: req.Source,
			ClauseOf: req.ClauseOf, Ambiguity: req.Ambiguous,
		}
		e.order = append(e.order, req.ID)
	}
	return e
}

// Execute implements llmloop.ToolExecutor.
func (e *Executor) Execute(ctx context.Context, taskKey string, call llm.ToolCall, rec *session.TaskRecord, thinking string) (outcome llmloop.ToolOutcome) {
	e.mu.Lock()
	e.calls++
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, "investigation closed")}
	}

	args := map[string]any{}
	if raw := strings.TrimSpace(call.Function.Arguments); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			return llmloop.ToolOutcome{Content: Admit(StatusFailed, "arguments are not valid JSON: "+err.Error())}
		}
	}
	before, _ := e.intentState()
	defer func() {
		if e.recorder == nil {
			return
		}
		after, versions := e.intentState()
		status := recordStatus(outcome.Content)
		start, end := recordRange(outcome.Content)
		record := ToolRecord{RunID: e.runID, CandidateID: e.identity.Digest, Tool: call.Function.Name, Arguments: args, Response: outcome.Content, ResponseSHA256: recordDigest(outcome.Content), Status: status, ObservationID: recordObservation(outcome.Content), IntentBefore: before, IntentAfter: after, IntentVersions: versions, RenderedStart: start, RenderedEnd: end, Truncated: recordTruncated(outcome.Content, status)}
		if err := e.recorder.RecordTool(record); err != nil {
			e.mu.Lock()
			e.recorderErr = err
			e.mu.Unlock()
			outcome.Content = recorderFailure(err)
		}
	}()

	switch call.Function.Name {
	case ToolIntent:
		outcome = e.declareIntent(ctx, args)
	case ToolFinding:
		outcome = e.submitFinding(args)
	case ToolResult:
		outcome = e.submitResult(args)
	case ToolFileRead, ToolFileFind, ToolCodeSearch, ToolFileReadDiff:
		outcome = llmloop.ToolOutcome{Content: e.source(ctx, call.Function.Name, args)}
	default:
		outcome = llmloop.ToolOutcome{Content: Admit(StatusFailed, "unknown tool "+call.Function.Name)}
	}
	return outcome
}

func (e *Executor) recorderFailure() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.recorderErr
}

func (e *Executor) provider(name string) (tool.Provider, bool) {
	return e.registry.Get(name)
}

// source runs one existing native provider under the scope gate.
func (e *Executor) source(ctx context.Context, name string, args map[string]any) string {
	prepared, status := e.gate(name, args)
	if status != StatusComplete {
		e.noteRefusal()
		return Admit(status, scopeMessage(status, name))
	}
	if name == ToolCodeSearch {
		e.noteSearch(stringArg(prepared, "search_text"))
	}
	provider, ok := e.provider(name)
	if !ok {
		return Admit(StatusFailed, "tool not registered: "+name)
	}
	out, err := provider.Execute(ctx, prepared)
	if err != nil {
		status := classifyError(err)
		if name == ToolFileRead && status == StatusExecutionFailed {
			// The native reader describes every failure as "not found", including a
			// failed command, so absence is proven from the revision's own tree
			// listing instead of from that wording. A listing that cannot be read
			// leaves the failure a failure.
			if absent, verified := e.verifiedAbsence(ctx, prepared); verified && absent {
				status = StatusMissing
			}
		}
		body := err.Error()
		if status == StatusExecutionFailed {
			body += "\nThe source tool itself failed, so nothing is concluded about this file: this is an execution failure, not an absence."
		}
		return Admit(status, body)
	}
	if name == ToolFileReadDiff && strings.HasPrefix(out, "Error: diff not found") {
		// A path outside the candidate's change set is missing evidence, not a
		// successful empty answer.
		return Admit(StatusMissing, out)
	}
	if name == ToolFileReadDiff && strings.HasPrefix(out, "Error: no files found") {
		return Admit(StatusMissing, out)
	}
	if name == ToolCodeSearch && isNoMatch(out) && e.inventory.Narrower() {
		out += fmt.Sprintf("\nNote: only %d of the tracked files were in scope, so no match here does not establish absence elsewhere in the repository.\n",
			len(e.inventory.Files()))
	}
	if len("STATUS: complete\n")+len(out) > MaxToolResultBytes {
		e.noteTruncated()
	}
	if name == ToolFileRead {
		// The observation suffix is reserved before admission, so the window the
		// model sees is the window the observation describes. Admitting first and
		// appending afterwards would let the suffix push the visible source past
		// the byte limit after the citable range had already been computed.
		admitted := admit(StatusComplete, out, MaxToolResultBytes-observationReserve)
		if id := e.observe(ctx, prepared, admitted); id != "" {
			// The observation id is surfaced with the source window so the model
			// cites evidence it actually saw instead of inventing an identifier.
			return admitted + "\nOBSERVATION: " + id + "\n"
		}
		return admitted
	}
	return Admit(StatusComplete, out)
}

// gate validates a model-supplied argument set against the authorized inventory
// before dispatch. Unknown or out-of-scope paths never reach a provider.
func (e *Executor) gate(name string, args map[string]any) (map[string]any, Status) {
	// The side selects a pinned revision, never a wider scope: an unknown side is
	// rejected and old without a base cannot resolve to any source at all.
	if raw, supplied := args["side"]; supplied {
		side, _ := raw.(string)
		if side != "new" && side != "old" {
			return nil, StatusFailed
		}
		if side == "old" && e.identity.Base == "" {
			return nil, StatusFailed
		}
	}
	switch name {
	case ToolFileRead:
		path, _ := args["file_path"].(string)
		status, ok := e.inventory.Allows(path)
		if !ok {
			return nil, status
		}
		// The provider receives the path that was checked, not the string the
		// model sent: checking one spelling and reading another is exactly the
		// gap a scoped reader must not have.
		norm, err := normalizePath(path)
		if err != nil {
			return nil, StatusUnauthorized
		}
		args["file_path"] = norm
		return args, StatusComplete
	case ToolFileReadDiff:
		raw, _ := args["path_array"].([]any)
		if len(raw) == 0 {
			return nil, StatusFailed
		}
		normalized := make([]any, 0, len(raw))
		for _, item := range raw {
			path, _ := item.(string)
			status, ok := e.inventory.Allows(path)
			if !ok {
				return nil, status
			}
			norm, err := normalizePath(path)
			if err != nil {
				return nil, StatusUnauthorized
			}
			normalized = append(normalized, norm)
		}
		args["path_array"] = normalized
		return args, StatusComplete
	case ToolCodeSearch:
		raw, _ := args["file_patterns"].([]any)
		if len(raw) == 0 {
			return args, StatusComplete
		}
		normalized := make([]any, 0, len(raw))
		for _, item := range raw {
			pattern, _ := item.(string)
			// The pattern is not trimmed: a search aimed at " hidden.ts" must
			// address that exact path or be refused, never the trimmed one.
			if pattern == "" {
				continue
			}
			// A pattern that is not itself an authorized path would let the
			// caller aim the search at files it may not read; a glob is therefore
			// rejected rather than interpreted.
			status, ok := e.inventory.Allows(strings.TrimSuffix(pattern, "/"))
			if !ok {
				return nil, status
			}
			norm, err := normalizePath(strings.TrimSuffix(pattern, "/"))
			if err != nil {
				return nil, StatusUnauthorized
			}
			normalized = append(normalized, norm)
		}
		args["file_patterns"] = normalized
		return args, StatusComplete
	default:
		return args, StatusComplete
	}
}
