// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/session"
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
	// Checks is optional executable evidence. When present it is admitted against
	// the resolved candidate before any model request, and a finding may cite it.
	Checks []CheckEvidence
	// Bounded runs one assessment over the mechanically assembled bundle with no
	// source tools, so the run cannot spend requests re-reading what it was given.
	Bounded bool
	// MaxBundleBytes bounds the bounded bundle. Zero keeps DefaultMaxBundleBytes.
	MaxBundleBytes int
	Store          *FindingStore
	Client         llm.LLMClient
	Model          string
	Session        *session.SessionHistory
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
	// Checks reports the executable evidence the run was given, so an empty
	// assessment is distinguishable from one made without any check results.
	Checks  *CheckReport `json:"checks,omitempty"`
	Bounded bool         `json:"bounded,omitempty"`

	FinalSummary string   `json:"final_summary,omitempty"`
	Errors       []string `json:"errors,omitempty"`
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
	checks, err := AdmitChecks(req.Checks, identity, requirements)
	if err != nil {
		return Result{}, err
	}
	registry, err := buildRegistry(identity, inventory, diffs)
	if err != nil {
		return Result{}, err
	}

	obs := NewObservationLog()
	// A bounded run has no source tools, so the bundle it is given is recorded as
	// the run's source observations. The citation a model may make is therefore
	// bound to the bytes it was shown, at the candidate head.
	var bundle []bundleSection
	bundleObservations := 0
	if req.Bounded {
		bundle = buildBundleSections(diffs, req.MaxBundleBytes)
		bundleObservations = sealBundleSections(bundle, obs, identity.Head)
	}
	executor := newExecutor(runID, identity, inventory, registry, obs, req.Store, requirements)
	executor.enableChecks(checks)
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
		ToolDefs:             ToolDefsForMode(derive, req.Bounded),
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

	startMessages := assessmentMessages(identity, inventory, requirements, req.MaxRequests, req.OwnerText, derive,
		checks, bundle, req.Bounded)
	runResult, runErr := runner.Run(ctx, startMessages, "requirements")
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
		Checks:          checks.Report(),
		Bounded:         req.Bounded,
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
		ExcludedFiles: inventory.ExcludedCount(), Reads: obs.Len() - bundleObservations, Searches: len(searches),
		Patterns: searches, Truncated: truncated, Refused: refusals,
		NarrowerThanRepository: inventory.Narrower(),
	}
	result.Decision = decisionText(result.Requirements, result.StopCause)
	return result, runErr
}

// newRunID mints the run boundary. It is random rather than derived from the
// candidate or the clock so two runs over the same candidate in the same second
// still cannot share a namespace.
