// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

// MaxToolResultBytes bounds one model-visible tool result. It covers the status
// line, the body and any truncation marker: the limit applies to the whole
// admitted string, so a caller can enforce it by measuring what the loop receives.
const MaxToolResultBytes = 8192

// Tool names. The four source tools are the existing native providers; the two
// submission tools belong to this task.
const (
	ToolFileRead     = "file_read"
	ToolFileFind     = "file_find"
	ToolCodeSearch   = "code_search"
	ToolFileReadDiff = "file_read_diff"
	ToolFinding      = "submit_finding"
	ToolResult       = "submit_result"
)

// sideParameter lets a read name the revision it wants. Both sides are the same
// authorized path at two pinned commits, so naming a side cannot widen scope; it
// only chooses which candidate revision the evidence is about.
var sideParameter = map[string]any{
	"type":        "string",
	"enum":        []string{"new", "old"},
	"description": "Revision to read: new is the candidate head (default), old is the candidate base.",
}

// ToolDefs returns the investigation tool set. Definitions are static so the
// model cannot be handed a tool the executor would not dispatch. submit_result is
// part of it: an investigation that finishes early must be able to close without
// spending the reserved final request, exactly as the existing behavior task
// exposes its submission tool in the main round.
func ToolDefs() []llm.ToolDef { return ToolDefsFor(false) }

// ToolDefsFor offers the declaration tool only when the run has to derive its
// own interpretation. A supplied-intent run sees exactly the tool set the frozen
// P3 runs saw, so the two paths are not silently different investigations.
func ToolDefsFor(derive bool) []llm.ToolDef {
	defs := []llm.ToolDef{
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFileRead,
				Description: "Read an authorized source file at a bound revision. Returns STATUS, then numbered lines.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"file_path":  map[string]any{"type": "string"},
						"start_line": map[string]any{"type": "integer"},
						"end_line":   map[string]any{"type": "integer"},
						"side":       sideParameter,
					},
					"required": []string{"file_path"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFileFind,
				Description: "Find files by name inside the authorized inventory.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query_name":     map[string]any{"type": "string"},
						"case_sensitive": map[string]any{"type": "boolean"},
						"side":           sideParameter,
					},
					"required": []string{"query_name"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolCodeSearch,
				Description: "Search text inside the authorized inventory. An empty result is not proof of absence.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"search_text":     map[string]any{"type": "string"},
						"case_sensitive":  map[string]any{"type": "boolean"},
						"use_perl_regexp": map[string]any{"type": "boolean"},
						"file_patterns":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"side":            sideParameter,
					},
					"required": []string{"search_text"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFileReadDiff,
				Description: "Read the candidate diff for authorized paths.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path_array": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
					"required": []string{"path_array"},
				},
			},
		},
		ResultToolDef(),
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFinding,
				Description: "Record one requirement decision backed by an observation_id returned by a source tool.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"requirement_id": map[string]any{"type": "string"},
						"path":           map[string]any{"type": "string"},
						"observation_id": map[string]any{"type": "string"},
						"start_line":     map[string]any{"type": "integer"},
						"end_line":       map[string]any{"type": "integer"},
						"claim":          map[string]any{"type": "string"},
						"claim_kind": map[string]any{
							"type": "string",
							"enum": []string{ClaimSatisfaction, ClaimViolation},
							"description": "satisfaction when the observed source supports the requirement, " +
								"violation when it demonstrates the requirement is not met.",
						},
					},
					"required": []string{"requirement_id", "path", "observation_id", "start_line", "end_line", "claim", "claim_kind"},
				},
			},
		},
	}
	if !derive {
		return defs
	}
	return append([]llm.ToolDef{IntentToolDef()}, defs...)
}

// ResultToolDef is the only tool available in the final submission request, so a
// spent investigation budget cannot be used to open new source reads.
func ResultToolDef() llm.ToolDef {
	return llm.ToolDef{
		Type: "function",
		Function: llm.FunctionDef{
			Name:        ToolResult,
			Description: "Declare the investigation finished and summarize what was established.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"summary": map[string]any{"type": "string"},
					"insufficient": map[string]any{
						"type": "array",
						"description": "Requirements you examined but could not establish from authorized source, " +
							"with the reason. Omit a requirement entirely rather than listing it here if you never examined it.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"requirement_id": map[string]any{"type": "string"},
								"reason":         map[string]any{"type": "string"},
							},
							"required": []string{"requirement_id", "reason"},
						},
					},
				},
				"required": []string{"summary"},
			},
		},
	}
}

// Admit renders one model-visible tool result under the byte limit. The status
// line is always first, so truncation, exclusion and absence are distinguishable
// by a machine reader even when the body itself was cut.
func Admit(status Status, body string) string {
	return admit(status, body, MaxToolResultBytes)
}

func admit(status Status, body string, limit int) string {
	header := "STATUS: " + string(status) + "\n"
	if len(header)+len(body) <= limit {
		return header + body
	}
	// Truncation is itself a status change, so the header is recomputed and the
	// marker length is solved for rather than guessed.
	truncatedHeader := "STATUS: " + string(StatusTruncated) + "\n"
	cut := limit - len(truncatedHeader) - 160
	if cut < 0 {
		cut = 0
	}
	marker := ""
	for i := 0; i < 3; i++ {
		if cut > len(body) {
			cut = len(body)
		}
		cut = runeBoundary(body, cut)
		omitted := len(body) - cut
		marker = fmt.Sprintf("\n[TRUNCATED: %d bytes omitted at the %d-byte tool-result limit. The omitted text was not shown and is not evidence of absence.]\n",
			omitted, limit)
		if len(truncatedHeader)+cut+len(marker) <= limit {
			break
		}
		cut -= len(truncatedHeader) + cut + len(marker) - limit
		if cut < 0 {
			cut = 0
		}
	}
	if cut > len(body) {
		cut = len(body)
	}
	return truncatedHeader + body[:cut] + marker
}

// runeBoundary backs a byte cut up to a UTF-8 rune start so a multibyte character
// is never split in half.
func runeBoundary(s string, cut int) int {
	if cut >= len(s) {
		return len(s)
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return cut
}

// Executor dispatches the task's tools. It is the single place where a
// model-supplied path becomes source access, so scope checks live here and run
// before any provider is invoked.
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
func (e *Executor) Execute(ctx context.Context, taskKey string, call llm.ToolCall, rec *session.TaskRecord, thinking string) llmloop.ToolOutcome {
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

	switch call.Function.Name {
	case ToolIntent:
		return e.declareIntent(args)
	case ToolFinding:
		return e.submitFinding(args)
	case ToolResult:
		return e.submitResult(args)
	case ToolFileRead, ToolFileFind, ToolCodeSearch, ToolFileReadDiff:
		return llmloop.ToolOutcome{Content: e.source(ctx, call.Function.Name, args)}
	default:
		return llmloop.ToolOutcome{Content: Admit(StatusFailed, "unknown tool "+call.Function.Name)}
	}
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

func scopeMessage(status Status, name string) string {
	switch status {
	case StatusCancelled:
		return name + ": the investigation was cancelled before this source could be read. Nothing is concluded about the file."
	case StatusTimeout:
		return name + ": the read hit its deadline. Nothing is concluded about the file."
	case StatusExecutionFailed:
		return name + ": the source tool failed. This is an execution failure, not an absence."
	case StatusExcluded:
		return name + ": the requested path is tracked but excluded from this investigation (secret-like name, provider directory, or an explicitly excluded source). No content was read."
	case StatusFailed:
		return name + ": the request is not well-formed (side must be new or old, and old requires a bound base revision). No content was read."
	default:
		return name + ": the requested path is outside the authorized inventory for this candidate. No content was read, and this is not evidence that the file does not exist."
	}
}

// classifyError maps a provider failure onto a status. Typed causes decide it:
// a cancelled read is not an absent file, a filesystem absence is, and a failed
// command is neither. The reader's human-readable wording is never used to infer
// absence, because the native reader labels every failure "not found" — a git
// execution or storage failure included — and a file is missing only when the
// revision's own tree listing proves it is.
func classifyError(err error) Status {
	if err == nil {
		return StatusComplete
	}
	switch {
	case errors.Is(err, context.Canceled):
		return StatusCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return StatusTimeout
	case errors.Is(err, fs.ErrNotExist):
		// A typed filesystem absence is an absent source, not a broken tool.
		return StatusMissing
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "context canceled"), strings.Contains(msg, "context deadline exceeded"):
		// The wrapping provider may only keep the text.
		if strings.Contains(msg, "deadline") {
			return StatusTimeout
		}
		return StatusCancelled
	case strings.Contains(msg, "unavailable to managed context"), strings.Contains(msg, "outside repository"):
		return StatusExcluded
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return StatusExecutionFailed
	}
	return StatusFailed
}

// verifiedAbsence proves whether a file_read path is genuinely absent at the
// revision the read named. The tree listing is exact (NUL-delimited names, no
// quoting) and is read from the same pinned revision, so a path that was deleted
// at the head or never existed there is reported absent while a listing failure
// leaves the original failure intact.
func (e *Executor) verifiedAbsence(ctx context.Context, args map[string]any) (absent, verified bool) {
	raw, _ := args["file_path"].(string)
	path, err := normalizePath(raw)
	if err != nil {
		return false, false
	}
	revision := e.head
	if stringArg(args, "side") == "old" {
		if e.identity.Base == "" {
			return false, false
		}
		revision = e.identity.Base
	}
	names, err := listTrackedFiles(ctx, e.identity.Repository, revision)
	if err != nil {
		return false, false
	}
	for _, name := range names {
		if name == path {
			return false, true
		}
	}
	return true, true
}

func isNoMatch(out string) bool {
	trimmed := strings.TrimSpace(out)
	return trimmed == "No matches found" || trimmed == "// The file was not found" || trimmed == ""
}

// observe records the source window a file_read actually returned, so a finding
// can only cite bytes the run saw. It returns the observation id.
func (e *Executor) observe(ctx context.Context, args map[string]any, out string) string {
	path, _ := args["file_path"].(string)
	norm, err := normalizePath(path)
	if err != nil {
		return ""
	}
	side, commit := "new", e.head
	if stringArg(args, "side") == "old" {
		if e.identity.Base == "" {
			return ""
		}
		side, commit = "old", e.identity.Base
	}
	key := side + "\x00" + norm
	e.mu.Lock()
	revision, cached := e.revisions[key]
	e.mu.Unlock()
	if !cached {
		if revision, err = blobSHA(ctx, e.identity.Repository, commit, norm); err != nil {
			return ""
		}
		e.mu.Lock()
		e.revisions[key] = revision
		e.mu.Unlock()
	}
	// The citable range is the range of fully rendered lines that were actually
	// present in the admitted result, never the range the model asked for.
	window, ok := observedWindow(out)
	if !ok {
		return ""
	}
	obs := e.obs.RecordAt(side, norm, revision, window.start, window.end, out)
	e.mu.Lock()
	e.lastObservation = obs.ID
	e.mu.Unlock()
	return obs.ID
}

// observationReserve is the space an observation suffix needs, so it can be
// subtracted from the admission limit before the result is rendered.
const observationReserve = len("\nOBSERVATION: obs-0123456789abcdef\n")

// sourceWindow is the range of source lines a tool actually displayed in full.
type sourceWindow struct {
	start int
	end   int
}

// lineCutMarker is the provider's own mid-line cut marker. A line carrying it
// was not shown in full, so it is not citable.
const lineCutMarker = "…[line truncated,"

// observedWindow derives the citable range from the rendered result itself. It
// fails closed: a truncated suffix, a partially displayed line, or a gap in the
// numbering ends the citable range at the last fully visible line.
func observedWindow(out string) (sourceWindow, bool) {
	body := out
	if idx := strings.Index(body, "\n[TRUNCATED:"); idx >= 0 {
		body = body[:idx]
	}
	if !strings.HasSuffix(body, "\n") {
		// The final line was cut mid-render and is not fully visible.
		if idx := strings.LastIndex(body, "\n"); idx >= 0 {
			body = body[:idx+1]
		} else {
			return sourceWindow{}, false
		}
	}
	window := sourceWindow{}
	previous := 0
	for _, line := range strings.Split(body, "\n") {
		number, ok := renderedLineNumber(line)
		if !ok {
			continue
		}
		if strings.Contains(line, lineCutMarker) {
			break
		}
		if previous != 0 && number != previous+1 {
			break
		}
		if window.start == 0 {
			window.start = number
		}
		window.end = number
		previous = number
	}
	if window.start == 0 || window.end == 0 {
		return sourceWindow{}, false
	}
	return window, true
}

// renderedLineNumber reads the provider's "<n>|content" line prefix.
func renderedLineNumber(line string) (int, bool) {
	bar := strings.IndexByte(line, '|')
	if bar <= 0 {
		return 0, false
	}
	number := 0
	for _, r := range line[:bar] {
		if r < '0' || r > '9' {
			return 0, false
		}
		number = number*10 + int(r-'0')
	}
	if number <= 0 {
		return 0, false
	}
	return number, true
}

// parseShownRange reads LINE_RANGE from a file_read result header.
func parseShownRange(out string, fallback int) int {
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "LINE_RANGE: ") {
			continue
		}
		var start, end int
		if _, err := fmt.Sscanf(strings.TrimPrefix(line, "LINE_RANGE: "), "%d-%d", &start, &end); err == nil && end >= start {
			return end
		}
	}
	return fallback
}

func (e *Executor) submitFinding(args map[string]any) llmloop.ToolOutcome {
	if blocked, stop := e.intentGate(); stop {
		return blocked
	}
	draft := FindingDraft{
		RequirementID: stringArg(args, "requirement_id"),
		Path:          stringArg(args, "path"),
		Revision:      stringArg(args, "revision"),
		ObservationID: stringArg(args, "observation_id"),
		StartLine:     intArg(args, "start_line"),
		EndLine:       intArg(args, "end_line"),
		Claim:         stringArg(args, "claim"),
		ClaimKind:     stringArg(args, "claim_kind"),
	}
	e.mu.Lock()
	specs := make(map[string]Requirement, len(e.specs))
	for id, spec := range e.specs {
		specs[id] = spec
	}
	e.mu.Unlock()
	finding, err := Validate(draft, e.identity, e.inventory, e.obs, specs, e.runID)
	if err != nil {
		e.mu.Lock()
		e.rejected = append(e.rejected, err.Error())
		e.mu.Unlock()
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, err.Error())}
	}
	if err := e.store.Put(finding); err != nil {
		e.mu.Lock()
		e.rejected = append(e.rejected, err.Error())
		e.mu.Unlock()
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, err.Error())}
	}
	e.mu.Lock()
	e.reqs[finding.RequirementID].assess(finding)
	e.mu.Unlock()

	body := "admitted " + finding.ClaimKind + " finding " + finding.ID + " for requirement " + finding.RequirementID +
		" on " + finding.Path + fmt.Sprintf(" (lines %d-%d, source %s)", finding.StartLine, finding.EndLine, finding.Revision)
	return llmloop.ToolOutcome{Content: Admit(StatusComplete, body)}
}

func (e *Executor) submitResult(args map[string]any) llmloop.ToolOutcome {
	if blocked, stop := e.intentGate(); stop {
		return blocked
	}
	summary := stringArg(args, "summary")
	if strings.TrimSpace(summary) == "" {
		e.mu.Lock()
		e.finalRejected = true
		e.mu.Unlock()
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, "summary is empty")}
	}
	declared := map[string]string{}
	if raw, ok := args["insufficient"].([]any); ok {
		for _, item := range raw {
			entry, _ := item.(map[string]any)
			id := stringArg(entry, "requirement_id")
			reason := strings.TrimSpace(stringArg(entry, "reason"))
			if id == "" || reason == "" {
				e.mu.Lock()
				e.finalRejected = true
				e.mu.Unlock()
				return llmloop.ToolOutcome{Content: Admit(StatusRejected, "every insufficient entry needs a requirement_id and a reason")}
			}
			e.mu.Lock()
			spec, known := e.specs[id]
			e.mu.Unlock()
			if !known {
				e.mu.Lock()
				e.finalRejected = true
				e.mu.Unlock()
				return llmloop.ToolOutcome{Content: Admit(StatusRejected, "unknown requirement "+id)}
			}
			if spec.Kind == KindOptional {
				e.mu.Lock()
				e.finalRejected = true
				e.mu.Unlock()
				return llmloop.ToolOutcome{Content: Admit(StatusRejected, id+" is an optional improvement and needs no sufficiency declaration")}
			}
			declared[id] = reason
		}
	}
	e.mu.Lock()
	for id, reason := range declared {
		e.insufficient[id] = reason
	}
	e.closed = true
	e.finalSubmitted = true
	e.mu.Unlock()
	return llmloop.ToolOutcome{Action: llmloop.Complete, Content: Admit(StatusComplete, summary)}
}

// noteRefusal counts a tool request that never reached a provider because it was
// outside the authorized scope. It is coverage, not a finding.
func (e *Executor) noteRefusal() {
	e.mu.Lock()
	e.refusals++
	e.mu.Unlock()
}

func (e *Executor) noteSearch(pattern string) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return
	}
	e.mu.Lock()
	e.searches = append(e.searches, pattern)
	e.mu.Unlock()
}

func (e *Executor) noteTruncated() {
	e.mu.Lock()
	e.truncated++
	e.mu.Unlock()
}

// coverageCounts reports what the investigation attempted, so the result can
// distinguish "searched and found nothing" from "never looked".
func (e *Executor) coverageCounts() (searches []string, truncated, refusals int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.searches...), e.truncated, e.refusals
}

// finalize derives one status per requirement. It runs after the background work
// is joined and before any status is reported, so no reader sees a half-settled
// requirement.
func (e *Executor) finalize() {
	e.mu.Lock()
	defer e.mu.Unlock()
	finalizeStatuses(e.order, e.reqs, e.insufficient)
}

// finalSubmissionRejected reports whether the last final-submission attempt was
// refused, including the case where a valid one followed it.
func (e *Executor) finalSubmissionRejected() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.finalRejected && !e.finalSubmitted
}

func stringArg(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return value
}

func intArg(args map[string]any, key string) int {
	value, _ := args[key].(float64)
	return int(value)
}
