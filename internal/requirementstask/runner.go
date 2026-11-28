// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

// SchemaVersion identifies the spike's result document.
const SchemaVersion = "ocr.requirements-spike/v1"

// ErrRequestBudgetExceeded is returned when an outbound model request would
// exceed the run's admitted total. It is enforced at the client boundary, so it
// covers investigation rounds, compression and the final submission alike.
var ErrRequestBudgetExceeded = errors.New("requirements: request budget exhausted")

// Request is one offline investigation.
type Request struct {
	RepoDir         string
	Base            string
	Head            string
	Requirements    []Requirement
	AuthorizedFiles []string
	// Diffs is the candidate diff text per path. The diff provider is built from
	// this map after filtering to authorized paths, so a diff outside the
	// inventory is never constructible rather than merely filtered later.
	Diffs map[string]string
	// MaxRequests is the total admitted model requests, final submission
	// included. It must be at least 2: one investigation round plus finalization.
	MaxRequests int
	Store       *FindingStore
	Client      llm.LLMClient
	Model       string
	Session     *session.SessionHistory
}

// Result is the run's outcome. Status separates a completed investigation from a
// partial one that stopped on the request budget with accepted findings intact.
type Result struct {
	SchemaVersion   string              `json:"schema_version"`
	Status          string              `json:"status"`
	Identity        Identity            `json:"candidate"`
	Requirements    []RequirementStatus `json:"requirements"`
	Findings        []Finding           `json:"findings"`
	Rejected        []string            `json:"rejected,omitempty"`
	Requests        int                 `json:"requests"`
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
	if len(requirements) == 0 {
		return Result{}, fmt.Errorf("requirements: no requirements to investigate")
	}

	identity, err := ResolveIdentity(ctx, req.RepoDir, req.Base, req.Head)
	if err != nil {
		return Result{}, err
	}
	inventory, err := BuildInventory(ctx, req.RepoDir, identity.Head, req.AuthorizedFiles)
	if err != nil {
		return Result{}, err
	}

	registry := buildRegistry(req, identity, inventory)
	obs := NewObservationLog()
	executor := newExecutor(identity, inventory, registry, obs, req.Store, requirements)
	client := &budgetClient{inner: req.Client, max: req.MaxRequests}

	task := llmloop.Task{
		ToolDefs:             ToolDefs(),
		ExecuteTool:          executor.Execute,
		MaxRounds:            req.MaxRequests - 1,
		MaxContextTokens:     200000,
		MaxCompletionTokens:  2048,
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

	runResult, runErr := runner.Run(ctx, initialMessages(identity, inventory, requirements, req.MaxRequests), "requirements")

	result := Result{
		SchemaVersion: SchemaVersion,
		Identity:      identity,
		MaxRequests:   req.MaxRequests,
		Requests:      client.Used(),
		ToolCalls:     executor.callCount(),
		Observations:  obs.Len(),
		Requirements:  executor.requirementStatuses(),
		Rejected:      executor.rejectedReasons(),
	}
	findings, listErr := req.Store.List()
	if listErr != nil {
		runErr = errors.Join(runErr, listErr)
	}
	result.Findings = findings
	result.StopReason = runResult.StopReason.Reason()
	if runErr != nil {
		result.Errors = append(result.Errors, runErr.Error())
	}
	switch {
	case runErr != nil:
		result.Status = "failed"
	case runResult.Completed && runResult.StopReason == llmloop.StopNone:
		result.Status = "completed"
	case runResult.Completed:
		// The final submission was delivered, but only after the investigation
		// budget was spent, so coverage is bounded by the budget: the outcome is
		// partial even though the model closed the task.
		result.Status = "partial"
		result.BudgetExhausted = true
		for i := range result.Requirements {
			if !result.Requirements[i].Resolved {
				result.Requirements[i].Reason = "not established before the request budget was spent"
			}
		}
	default:
		result.Status = "partial"
		result.BudgetExhausted = runResult.StopReason == llmloop.StopMaxRounds || runResult.StopReason == llmloop.StopTokenBudget
		for i := range result.Requirements {
			if !result.Requirements[i].Resolved {
				result.Requirements[i].Reason = "not established before the request budget was spent"
			}
		}
	}
	return result, runErr
}

// buildRegistry assembles the existing native providers over one pinned
// revision, installs the authorized scope as hard exclusions, then freezes.
// Order matters: SetManagedContextExclusions panics on a frozen registry by
// design, and the freeze is what makes the scope immutable for the run.
func buildRegistry(req Request, identity Identity, inventory *Inventory) *tool.Registry {
	reader := &tool.FileReader{RepoDir: identity.Repository, Mode: tool.ModeCommit, Ref: identity.Head}
	diffMap := make(map[string]string, len(req.Diffs))
	for path, text := range req.Diffs {
		if status, ok := inventory.Allows(path); ok && status == StatusComplete {
			diffMap[path] = text
		}
	}
	registry := tool.NewRegistry()
	registry.Register(tool.NewFileRead(reader))
	registry.Register(tool.NewFileFind(reader))
	registry.Register(tool.NewCodeSearch(reader))
	registry.Register(tool.NewFileReadDiff(tool.NewDiffMap(diffMap)))
	inventory.InstallExclusions(registry)
	registry.Freeze()
	return registry
}

// budgetClient is the single authoritative request-admission counter. It counts
// every outbound request — investigation, compression and final submission — and
// refuses the first one past the ceiling instead of relying on MaxRounds, which
// bounds only the investigation loop.
type budgetClient struct {
	inner llm.LLMClient
	max   int
	mu    sync.Mutex
	used  int
	kinds []string
}

func (c *budgetClient) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	c.mu.Lock()
	c.used++
	n := c.used
	c.kinds = append(c.kinds, requestKind(req))
	c.mu.Unlock()
	if n > c.max {
		return nil, fmt.Errorf("%w: request %d exceeds the admitted total %d", ErrRequestBudgetExceeded, n, c.max)
	}
	return c.inner.CompletionsWithCtx(ctx, req)
}

func (c *budgetClient) Used() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}

// Kinds returns the classified request sequence, which is how the tests show that
// no auxiliary inference happened silently.
func (c *budgetClient) Kinds() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.kinds...)
}

// requestKind labels a request by the prompt that identifies it. It is derived
// from the request itself so a new request path cannot be counted as something it
// is not.
func requestKind(req llm.ChatRequest) string {
	for _, msg := range req.Messages {
		text, _ := msg.Content.(string)
		switch {
		case strings.Contains(text, graceMarker):
			return "final_submission"
		case strings.Contains(text, compressionMarker):
			return "compression"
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
		out = append(out, status)
	}
	return out
}

func (e *Executor) rejectedReasons() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.rejected...)
}

func initialMessages(identity Identity, inventory *Inventory, requirements []Requirement, maxRequests int) []llm.Message {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Candidate: repository %s at commit %s", identity.Repository, identity.Head))
	if identity.Base != "" {
		sb.WriteString(fmt.Sprintf(", base %s", identity.Base))
	}
	sb.WriteString(fmt.Sprintf(" (candidate id %s).\n", identity.Digest))
	sb.WriteString("Authorized sources (the only files you may read, find or search):\n")
	for _, name := range inventory.Files() {
		sb.WriteString("  - " + name + "\n")
	}
	sb.WriteString(fmt.Sprintf("\nRequests available (final submission included): %d. One request is always reserved for the final submission.\n", maxRequests))
	sb.WriteString("\nRequirements:\n")
	for _, req := range requirements {
		sb.WriteString(fmt.Sprintf("  [%s] %s\n", req.ID, req.Text))
	}
	return []llm.Message{
		llm.NewTextMessage("system", systemPrompt),
		llm.NewTextMessage("user", sb.String()),
	}
}
