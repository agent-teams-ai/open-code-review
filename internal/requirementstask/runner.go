// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

// SchemaVersion identifies the spike's result document.
const SchemaVersion = "ocr.requirements-spike/v1"

// defaultMaxContextTokens is the loop's own context window, used when a caller
// does not pin a smaller one. Only tests lower it, to reach compression.
const defaultMaxContextTokens = 200000

// Result status values. They answer "was the investigation allowed to finish",
// while StopCause answers "what stopped it"; the two are kept separate so a
// budget stop can never be read as a completed assessment.
const (
	ResultStatusCompleted = "completed"
	ResultStatusPartial   = "partial"
	ResultStatusFailed    = "failed"
	ResultStatusCancelled = "cancelled"
)

// Stop causes. Every run ends with exactly one of them, and every one is a
// distinct fact about the run rather than a single "not completed" bucket.
const (
	// StopCauseCompleted means the loop finished inside its budget.
	StopCauseCompleted = "completed"
	// StopCausePartial means investigation ended for a reason that is neither a
	// declared budget nor a specific failure.
	StopCausePartial = "partial"
	// StopCauseBudgetExhausted means the aggregate request budget stopped the run.
	StopCauseBudgetExhausted = "budget_exhausted"
	// StopCauseCancelled means the caller's context was cancelled.
	StopCauseCancelled = "cancelled"
	// StopCauseExecutionFailed means the loop, the store or compression failed.
	StopCauseExecutionFailed = "execution_failed"
	// StopCauseInvalidSubmission means no usable final submission was produced.
	StopCauseInvalidSubmission = "invalid_submission"
	// StopCauseMissingEvidence means the run ended without any observed source,
	// so no requirement could be supported by evidence.
	StopCauseMissingEvidence = "missing_evidence"
)

// ErrRequestBudgetExceeded is returned when an outbound model request would
// exceed the run's admitted total. It is enforced at the client boundary, so it
// covers investigation rounds, compression and the final submission alike.
var ErrRequestBudgetExceeded = errors.New("requirements: request budget exhausted")

// Request is one offline investigation.
type Request struct {
	RepoDir string
	Base    string
	Head    string
	// OwnerText is the owner's task description as supplied. When it is set its
	// digest is frozen into the result, so a requirement can be traced to the text
	// it came from rather than to the candidate it was applied to.
	OwnerText       string
	Requirements    []Requirement
	AuthorizedFiles []string
	// MaxRequests is the total admitted model requests, final submission
	// included. It must be at least 2: one investigation round plus finalization.
	MaxRequests int
	// MaxContextTokens overrides the loop's context window. Zero keeps the
	// native default. There is no caller-supplied diff text: diffs are derived
	// from the pinned commits by BuildDiffs.
	MaxContextTokens int
	// MaxCompletionTokens overrides the per-request output ceiling. Zero keeps
	// the native 2048. Reasoning tokens are billed inside this ceiling, so a
	// medium-reasoning run needs it raised explicitly rather than silently.
	MaxCompletionTokens int
	Store               *FindingStore
	Client              llm.LLMClient
	Model               string
	Session             *session.SessionHistory
}

// Result is the run's outcome. Status separates a completed investigation from a
// partial one that stopped on the request budget with accepted findings intact;
// StopCause names the single fact that ended it.
type Result struct {
	SchemaVersion string `json:"schema_version"`
	// RunID is this investigation's own identity. Only findings carrying it are
	// reported, so a reused artifact directory cannot merge two runs.
	RunID     string   `json:"run_id"`
	Status    string   `json:"status"`
	StopCause string   `json:"stop_cause"`
	Identity  Identity `json:"candidate"`
	// Intent is the frozen interpretation the run started with, and Coverage is
	// what it actually attempted.
	Intent          IntentRecord        `json:"intent"`
	Coverage        Coverage            `json:"coverage"`
	Decision        string              `json:"decision"`
	Requirements    []RequirementStatus `json:"requirements"`
	Findings        []Finding           `json:"findings"`
	Rejected        []string            `json:"rejected,omitempty"`
	Requests        int                 `json:"requests"`
	RequestAttempts int                 `json:"request_attempts"`
	MaxRequests     int                 `json:"max_requests"`
	StopReason      string              `json:"stop_reason"`
	BudgetExhausted bool                `json:"budget_exhausted"`
	ToolCalls       int                 `json:"tool_calls"`
	Observations    int                 `json:"observations"`
	FinalSummary    string              `json:"final_summary,omitempty"`
	Errors          []string            `json:"errors,omitempty"`
}

// Run executes the investigation through the real OCR loop.
func Run(ctx context.Context, req Request) (Result, error) {
	if req.MaxRequests < 2 {
		return Result{}, fmt.Errorf("requirements: MaxRequests must be at least 2 (investigation plus final submission)")
	}
	if req.Client == nil {
		return Result{}, fmt.Errorf("requirements: no LLM client configured")
	}
	if req.Session == nil {
		return Result{}, fmt.Errorf("requirements: no session configured")
	}
	if req.Store == nil {
		return Result{}, fmt.Errorf("requirements: no finding store configured")
	}
	requirements := sortRequirements(req.Requirements)
	// No requirement set means the task was launched with the owner's words only.
	// The obligations then do not exist until the investigation states them, which
	// it does through declare_intent before any finding is accepted.
	derive := len(requirements) == 0
	if derive && strings.TrimSpace(req.OwnerText) == "" {
		return Result{}, fmt.Errorf("requirements: no requirements to investigate and no owner text to derive them from")
	}

	// With a supplied set the interpretation is frozen before the candidate is
	// resolved and before any source is read: a candidate may not define or widen
	// its own acceptance criteria during the investigation. With a derived set the
	// record is filled from the declaration once it is accepted.
	intent, err := freezeIntent(req.OwnerText, requirements, time.Now())
	if err != nil {
		return Result{}, err
	}

	runID, err := newRunID()
	if err != nil {
		return Result{}, err
	}

	identity, err := ResolveIdentity(ctx, req.RepoDir, req.Base, req.Head)
	if err != nil {
		return Result{}, err
	}
	inventory, err := BuildInventoryAt(ctx, req.RepoDir, identity.Base, identity.Head, req.AuthorizedFiles)
	if err != nil {
		return Result{}, err
	}
	diffs, err := BuildDiffs(ctx, identity, inventory)
	if err != nil {
		return Result{}, err
	}
	registry, err := buildRegistry(identity, inventory, diffs)
	if err != nil {
		return Result{}, err
	}

	obs := NewObservationLog()
	executor := newExecutor(runID, identity, inventory, registry, obs, req.Store, requirements)
	if derive {
		executor.enableDerivation(req.OwnerText)
	}
	client := &budgetClient{inner: req.Client, max: req.MaxRequests}

	maxContextTokens := req.MaxContextTokens
	if maxContextTokens <= 0 {
		maxContextTokens = defaultMaxContextTokens
	}
	maxCompletionTokens := req.MaxCompletionTokens
	if maxCompletionTokens <= 0 {
		maxCompletionTokens = 2048
	}

	task := llmloop.Task{
		ToolDefs:             ToolDefsFor(derive),
		ExecuteTool:          executor.Execute,
		MaxRounds:            req.MaxRequests - 1,
		MaxContextTokens:     maxContextTokens,
		MaxCompletionTokens:  maxCompletionTokens,
		EmptyResponseMessage: "Every response must call one of the provided tools. Read authorized source, then record findings, then submit the result.",
		Compression: llmloop.CompressionPolicy{
			Messages: []llmloop.MessageTemplate{
				{Role: "system", Content: compressionSystemPrompt},
				{Role: "user", Content: compressionUserPrompt},
			},
			SummaryTemplate: compressionSummaryPrompt,
		},
		Grace: llmloop.GracePolicy{
			Messages:     []llm.Message{llm.NewTextMessage("user", gracePrompt)},
			Tools:        []llm.ToolDef{ResultToolDef()},
			ReportErrors: true,
		},
	}
	deps := llmloop.Deps{
		LLMClient: client,
		Model:     req.Model,
		Session:   req.Session,
		// The spike bounds requests, not tokens: an aggregate token budget would
		// add a second stop reason without making the ceiling tighter, and the
		// offline provider reports no usage at all.
		MaxTokensBudget: 0,
	}
	runner := llmloop.NewRunner(deps, task)

	runResult, runErr := runner.Run(ctx, initialMessages(identity, inventory, requirements, req.MaxRequests, req.OwnerText, derive), "requirements")
	// Join the loop's native background work before freezing anything the result
	// reports. The unmanaged loop schedules compression asynchronously at the
	// soft threshold, and that goroutine can still be inside an admitted model
	// request when Run returns; without this join the request count and the
	// finding set would describe a run that had not finished.
	runner.WaitBackground()

	executor.finalize()
	result := Result{
		SchemaVersion:   SchemaVersionV2,
		RunID:           runID,
		Identity:        identity,
		Intent:          intent,
		MaxRequests:     req.MaxRequests,
		Requests:        client.Used(),
		RequestAttempts: client.Attempts(),
		ToolCalls:       executor.callCount(),
		Observations:    obs.Len(),
		Requirements:    executor.requirementStatuses(),
		Rejected:        executor.rejectedReasons(),
	}
	findings, listErr := req.Store.ListRun(runID)
	if listErr != nil {
		runErr = errors.Join(runErr, listErr)
	}
	result.Findings = findings
	result.StopReason = runResult.StopReason.Reason()
	if runErr != nil {
		result.Errors = append(result.Errors, runErr.Error())
	}

	if derive {
		// The result reports the interpretation the run actually froze, not the
		// empty placeholder it started with.
		if record, _, ok := executor.derivedIntent(); ok {
			result.Intent = record
		}
	}
	result.StopCause = classifyStop(ctx, runErr, runResult, client, executor, obs.Len())
	if derive {
		if _, versions := executor.intentState(); versions == 0 {
			// Nothing was ever frozen, so there was nothing to judge. This is not a
			// budget stop: more requests would have allowed the same submission.
			result.StopCause = StopCauseNoIntent
		}
	}
	result.BudgetExhausted = result.StopCause == StopCauseBudgetExhausted
	switch result.StopCause {
	case StopCauseCompleted:
		result.Status = ResultStatusCompleted
	case StopCauseCancelled:
		result.Status = ResultStatusCancelled
	case StopCauseExecutionFailed:
		result.Status = ResultStatusFailed
	default:
		result.Status = ResultStatusPartial
	}
	if result.StopCause != StopCauseCompleted {
		for i := range result.Requirements {
			if result.Requirements[i].Status == StatusUnassessed && result.Requirements[i].Reason == "" {
				result.Requirements[i].Reason = unresolvedReason(result.StopCause)
			}
		}
	}
	searches, truncated, refusals := executor.coverageCounts()
	result.Coverage = Coverage{
		TrackedFiles: inventory.TrackedCount(), AuthorizedFiles: len(inventory.Files()),
		ExcludedFiles: inventory.ExcludedCount(), Reads: obs.Len(), Searches: len(searches),
		Patterns: searches, Truncated: truncated, Refused: refusals,
		NarrowerThanRepository: inventory.Narrower(),
	}
	result.Decision = decisionText(result.Requirements, result.StopCause)
	return result, runErr
}

// newRunID mints the run boundary. It is random rather than derived from the
// candidate or the clock so two runs over the same candidate in the same second
// still cannot share a namespace.
func newRunID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("requirements: mint run id: %w", err)
	}
	return "run-" + hex.EncodeToString(buf[:]), nil
}

// unresolvedReason states why an unresolved requirement stayed unresolved
// without implying the candidate failed it.
func unresolvedReason(cause string) string {
	switch cause {
	case StopCauseBudgetExhausted:
		return "not established before the request budget was spent"
	case StopCauseCancelled:
		return "not established: the investigation was cancelled"
	case StopCauseMissingEvidence:
		return "not established: no authorized source could be observed"
	case StopCauseNoIntent:
		return "not established: the investigation never froze an interpretation, so nothing was judged"
	case StopCauseExecutionFailed:
		return "not established: the investigation failed"
	case StopCauseInvalidSubmission:
		return "not established: no usable final submission"
	default:
		return "not established before the investigation ended"
	}
}

// classifyStop maps the loop's outcome and this run's own counters onto exactly
// one stop cause. The order matters: a refusal by the admission counter is a
// budget stop even when the loop reports it as a compression stop, and a
// cancelled context is cancellation rather than an execution error.
func classifyStop(ctx context.Context, runErr error, runResult llmloop.RunResult, client *budgetClient, executor *Executor, observations int) string {
	switch {
	case runErr != nil && errors.Is(runErr, ErrRequestBudgetExceeded):
		return StopCauseBudgetExhausted
	case runErr != nil && ctx.Err() != nil:
		return StopCauseCancelled
	case runErr != nil:
		return StopCauseExecutionFailed
	case ctx.Err() != nil:
		return StopCauseCancelled
	case runResult.Completed && runResult.StopReason == llmloop.StopNone:
		if observations == 0 {
			// A submission that was produced without ever observing source is
			// not a completed assessment: nothing backs it.
			return StopCauseMissingEvidence
		}
		return StopCauseCompleted
	case runResult.Completed:
		return StopCauseBudgetExhausted
	}
	if executor.finalSubmissionRejected() {
		// A submission that reached the loop and was refused is an invalid
		// submission, not a budget stop: the failure is in what was submitted,
		// and it would be refused with a larger budget too.
		return StopCauseInvalidSubmission
	}
	switch runResult.StopReason {
	case llmloop.StopMaxRounds, llmloop.StopTokenBudget:
		return StopCauseBudgetExhausted
	case llmloop.StopCompression:
		if client.RefusedDuringCompression() {
			// Compression was refused only because the aggregate budget was
			// spent, which is a budget stop, not a compression fault.
			return StopCauseBudgetExhausted
		}
		return StopCauseExecutionFailed
	case llmloop.StopEmptyRounds:
		return StopCauseInvalidSubmission
	}
	return StopCausePartial
}

// buildRegistry assembles the existing native providers over both pinned
// revisions, installs the authorized scope as hard exclusions, then freezes.
//
// Both comparison sides carry the exclusion configuration: SetManagedContextExclusions
// configures a CodeAccess's new and old readers, so an old-side read is filtered
// by the same predicate as a new-side read instead of by a second implementation.
// Order matters: SetManagedContextExclusions panics on a frozen registry by
// design, and the freeze is what makes the scope immutable for the run.
func buildRegistry(ident Identity, inventory *Inventory, diffs map[string]string) (*tool.Registry, error) {
	newReader := tool.FileReader{RepoDir: ident.Repository, Mode: tool.ModeCommit, Ref: ident.Head}
	oldReader := tool.FileReader{RepoDir: ident.Repository, Mode: tool.ModeEmpty}
	if ident.Base != "" {
		oldReader.Mode, oldReader.Ref = tool.ModeCommit, ident.Base
	}
	access, err := tool.NewComparisonCodeAccess(newReader, oldReader)
	if err != nil {
		return nil, fmt.Errorf("requirements: build two-sided source access: %w", err)
	}

	diffMap := make(map[string]string, len(diffs))
	for path, text := range diffs {
		if status, ok := inventory.Allows(path); ok && status == StatusComplete {
			diffMap[path] = text
		}
	}

	registry := tool.NewRegistry()
	fileRead := tool.NewFileRead(&newReader)
	fileRead.Access = access
	fileFind := tool.NewFileFind(&newReader)
	fileFind.Access = access
	codeSearch := tool.NewCodeSearch(&newReader)
	codeSearch.Access = access
	registry.Register(fileRead)
	registry.Register(fileFind)
	registry.Register(codeSearch)
	registry.Register(tool.NewFileReadDiff(tool.NewDiffMap(diffMap)))
	inventory.InstallExclusions(registry)
	registry.Freeze()
	return registry, nil
}

// budgetClient is the single authoritative request-admission counter. It counts
// every outbound request — investigation, compression and final submission — and
// refuses the first one past the ceiling before the transport is reached, instead
// of relying on MaxRounds, which bounds only the investigation loop.
type budgetClient struct {
	inner llm.LLMClient
	max   int
	mu    sync.Mutex
	used  int
	tries int
	kinds []string
	// refusals records the kind of every refused attempt, which is how the run
	// can tell "compression could not run because the budget was spent" from
	// "compression itself failed".
	refusals []string
}

func (c *budgetClient) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	kind := requestKind(req)
	c.mu.Lock()
	c.tries++
	// The final submission keeps a slot of its own: investigation, tool-follow-up
	// and compression requests can never spend the last admitted request, so
	// running out of budget degrades to a partial assessment instead of an
	// assessment with no submission at all.
	limit := c.max
	if kind != "final_submission" {
		limit = max(1, c.max-1)
	}
	if c.used >= limit {
		c.refusals = append(c.refusals, kind)
		// The attempt number is read under the lock: reading it after the unlock
		// races with another goroutine's increment.
		attempt := c.tries
		c.mu.Unlock()
		// The refusal wraps the native token-budget sentinel as well: the loop
		// already knows how to stop on a spent budget and hand over to its grace
		// round, which is exactly the stop this is. Reporting it as a plain error
		// would turn an exhausted budget into an execution failure.
		return nil, fmt.Errorf("%w: %w: request %d exceeds the admitted total %d", ErrRequestBudgetExceeded, llm.ErrTokenBudget, attempt, limit)
	}
	c.used++
	c.kinds = append(c.kinds, kind)
	c.mu.Unlock()
	return c.inner.CompletionsWithCtx(ctx, req)
}

// Used returns the number of requests admitted to the transport. A refused
// attempt is not a dispatched request, so this can never exceed the ceiling.
func (c *budgetClient) Used() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}

// Attempts returns every attempt, admitted or refused.
func (c *budgetClient) Attempts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tries
}

// RefusedDuringCompression reports whether the budget refused a compression
// request at least once.
func (c *budgetClient) RefusedDuringCompression() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, kind := range c.refusals {
		if kind == "compression" {
			return true
		}
	}
	return false
}

// Kinds returns the classified admitted request sequence, which is how the tests
// show that no auxiliary inference happened silently.
func (c *budgetClient) Kinds() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.kinds...)
}

// Refusals returns the classified refused attempts.
func (c *budgetClient) Refusals() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.refusals...)
}

// requestKind labels a request by the tool set the loop attached to it. The tool
// set is control flow chosen by llmloop before the request exists: investigation
// rounds carry the task's tools, the grace round carries only the submission
// tool, and compression carries none.
//
// This replaces matching marker text in the messages. Text is content: an owner
// requirement, a source file or a tool result can contain the finalization
// marker, and classifying by it would let that content spend the reserved final
// request, or make a compression call consume the reserve that guarantees a
// submission. Nothing a model, a task or a repository can write changes the tool
// set, so this classification cannot be impersonated.
func requestKind(req llm.ChatRequest) string {
	switch len(req.Tools) {
	case 0:
		return "compression"
	case 1:
		if req.Tools[0].Function.Name == ToolResult {
			return "final_submission"
		}
	}
	return "investigation"
}

func (e *Executor) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

func (e *Executor) requirementStatuses() []RequirementStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]RequirementStatus, 0, len(e.order))
	for _, id := range e.order {
		status := *e.reqs[id]
		status.Rejected = append([]string(nil), status.Rejected...)
		status.Findings = append([]string(nil), status.Findings...)
		status.Clauses = append([]string(nil), status.Clauses...)
		out = append(out, status)
	}
	return out
}

func (e *Executor) rejectedReasons() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.rejected...)
}

func initialMessages(identity Identity, inventory *Inventory, requirements []Requirement, maxRequests int, ownerText string, derive bool) []llm.Message {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Candidate: repository %s at commit %s", identity.Repository, identity.Head))
	if identity.Base != "" {
		sb.WriteString(fmt.Sprintf(", base %s", identity.Base))
	}
	sb.WriteString(fmt.Sprintf(" (candidate id %s).\n", identity.Digest))
	// The owner's own words travel with the interpretation, so the investigation
	// can tell what was asked from what an evaluator added. Without this the model
	// would only see a curated obligation list and could not distinguish the two.
	if strings.TrimSpace(ownerText) != "" {
		sb.WriteString("\nOwner task (verbatim, as supplied):\n")
		sb.WriteString(strings.TrimSpace(ownerText))
		if derive {
			sb.WriteString("\n" + intentPrompt + "\n")
		} else {
			sb.WriteString("\nThe requirements below are the frozen interpretation supplied with that task. ")
			sb.WriteString("Investigate them against the candidate; nothing in the candidate may widen or narrow them.\n")
		}
	}
	sb.WriteString("\nAuthorized sources (the only files you may read, find or search):\n")
	for _, name := range inventory.Files() {
		sb.WriteString("  - " + name + "\n")
	}
	sb.WriteString(fmt.Sprintf("\nRequests available (final submission included): %d. One request is always reserved for the final submission.\n", maxRequests))
	if derive {
		sb.WriteString("\nRequirements: none supplied. Derive them with declare_intent before any finding.\n")
		return []llm.Message{llm.NewTextMessage("user", sb.String())}
	}
	sb.WriteString("\nRequirements:\n")
	for _, req := range requirements {
		annotations := make([]string, 0, 3)
		if req.ClauseOf != "" {
			annotations = append(annotations, "clause of "+req.ClauseOf)
		}
		if req.Kind == KindOptional {
			annotations = append(annotations, "optional: advice, never a violation")
		}
		if req.Source == SourcePreservedContract {
			annotations = append(annotations, "accepted base behaviour that must be preserved")
		}
		if req.Ambiguous != "" {
			annotations = append(annotations, "ambiguous: "+req.Ambiguous)
		}
		switch req.Source {
		case SourceOwnerStated, "":
			annotations = append(annotations, "owner-stated")
		case SourcePreservedContract:
			if req.Provenance != "" {
				annotations = append(annotations, "provenance: "+req.Provenance)
			}
		case SourceImplied:
			if req.Provenance != "" {
				annotations = append(annotations, "implied by the owner task, provenance: "+req.Provenance)
			}
		case SourceEvaluatorSupplied:
			if req.Provenance != "" {
				annotations = append(annotations, "evaluator-supplied, not stated in the owner task (provenance: "+req.Provenance+"); assess it and do not report it as owner-stated")
			} else {
				annotations = append(annotations, "evaluator-supplied, not stated in the owner task; assess it and do not report it as owner-stated")
			}
		}
		suffix := ""
		if len(annotations) > 0 {
			suffix = " (" + strings.Join(annotations, "; ") + ")"
		}
		sb.WriteString(fmt.Sprintf("  [%s] %s%s\n", req.ID, req.Text, suffix))
	}
	return []llm.Message{
		llm.NewTextMessage("system", systemPrompt),
		llm.NewTextMessage("user", sb.String()),
	}
}
