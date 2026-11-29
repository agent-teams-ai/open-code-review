// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
)

// scriptedTransport is a deterministic provider stand-in that records what the
// run actually dispatched: request kind, start and completion time, and the
// request bytes. The race detector and the lifecycle assertions both need this
// instrumentation to be safe for concurrent use.
type scriptedTransport struct {
	mu        sync.Mutex
	respond   func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)
	kinds     []string
	requests  []llm.ChatRequest
	started   []time.Time
	completed []time.Time
}

func newScripted(respond func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)) *scriptedTransport {
	return &scriptedTransport{respond: respond}
}

func (s *scriptedTransport) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	s.mu.Lock()
	step := len(s.kinds)
	s.kinds = append(s.kinds, requestKind(req))
	s.requests = append(s.requests, req)
	s.started = append(s.started, time.Now())
	s.mu.Unlock()

	resp, err := s.respond(step, req)

	s.mu.Lock()
	s.completed = append(s.completed, time.Now())
	s.mu.Unlock()
	return resp, err
}

func (s *scriptedTransport) snapshot() (kinds []string, requests []llm.ChatRequest, completed []time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.kinds...), append([]llm.ChatRequest(nil), s.requests...), append([]time.Time(nil), s.completed...)
}

func (s *scriptedTransport) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.kinds)
}

func countKind(kinds []string, kind string) int {
	total := 0
	for _, k := range kinds {
		if k == kind {
			total++
		}
	}
	return total
}

// lifecycleRepo returns a repository with one large source file, whose tool
// result is big enough to move the conversation across the compression
// thresholds.
func lifecycleRepo(t *testing.T, body string) (string, string) {
	t.Helper()
	repo := newRepo(t, map[string]string{"svc/main.go": body})
	return repo, commitAll(t, repo, "initial")
}

func bigSource(lines int) string {
	var sb strings.Builder
	sb.WriteString("package svc\n")
	for index := 0; index < lines; index++ {
		sb.WriteString("// line of ordinary source used for compression pressure\n")
	}
	return sb.String()
}

// readOnlyTransport keeps investigating: every investigation request re-reads the
// same file, so the loop never completes on its own and the compression path is
// reachable before the grace round.
func readOnlyTransport() *scriptedTransport {
	return newScripted(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch {
		case isFinalSubmission(req):
			return ToolCallResponse(Call("final", ToolResult, map[string]any{"summary": "final"})), nil
		case requestKind(req) == "compression":
			return TextResponse("compressed investigation summary"), nil
		default:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "svc/main.go"})), nil
		}
	})
}

func newStore(t *testing.T) *FindingStore {
	t.Helper()
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// calibrationTokens runs the fixture once without a compression window and
// returns the token count the loop saw for each investigation request. Those
// counts are what the tests turn into context windows, so the fixture follows the
// real tokenizer and prompt instead of a guessed size.
func calibrationTokens(t *testing.T, repo, head string) []int {
	t.Helper()
	transport := readOnlyTransport()
	if _, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:     []Requirement{{ID: "r1", Text: "the file is ordinary source"}},
		AuthorizedFiles:  []string{"svc/main.go"},
		MaxRequests:      6,
		MaxContextTokens: 200000,
		Store:            newStore(t),
		Client:           transport,
		Model:            "spike-offline",
		Session:          newTestSession(t, repo),
	}); err != nil {
		t.Fatalf("calibration run: %v", err)
	}
	_, requests, _ := transport.snapshot()
	var tokens []int
	for _, req := range requests {
		if requestKind(req) == "investigation" {
			tokens = append(tokens, llmloop.CountMessagesTokens(req.Messages))
		}
	}
	if len(tokens) < 5 {
		t.Fatalf("calibration produced %d investigation requests, want 5", len(tokens))
	}
	t.Logf("calibration tokens=%v", tokens)
	return tokens
}

// warningWindow puts tokens[index] above the 80%% warning threshold, which is
// where an unmanaged loop compresses synchronously.
func warningWindow(t *testing.T, tokens []int, index int) int {
	t.Helper()
	window := int(float64(tokens[index]) / 0.85)
	if tokens[index] <= int(float64(window)*0.80) {
		t.Fatalf("window %d does not put %d tokens past the warning threshold", window, tokens[index])
	}
	return window
}

// softWindow puts tokens[index] between the 60%% and 80%% thresholds, which is
// the band where an unmanaged loop schedules compression in the background.
func softWindow(t *testing.T, tokens []int, index int) int {
	t.Helper()
	window := int(float64(tokens[index]) / 0.65)
	if tokens[index] <= int(float64(window)*0.60) || tokens[index] >= int(float64(window)*0.80) {
		t.Fatalf("window %d does not put %d tokens in the soft band", window, tokens[index])
	}
	return window
}

func TestBudgetCompressionSharesAggregateLimit(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, bigSource(1200))
	syncWindow := warningWindow(t, calibrationTokens(t, repo, head), 3)
	store := newStore(t)
	transport := readOnlyTransport()
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:     []Requirement{{ID: "r1", Text: "the file is ordinary source"}},
		AuthorizedFiles:  []string{"svc/main.go"},
		MaxRequests:      9,
		MaxContextTokens: syncWindow,
		Store:            store,
		Client:           transport,
		Model:            "spike-offline",
		Session:          newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	kinds, _, _ := transport.snapshot()
	if countKind(kinds, "compression") == 0 {
		t.Fatalf("the run never reached compression: %v", kinds)
	}
	if got, admitted := result.Requests, transport.count(); got != admitted {
		t.Fatalf("result reports %d admitted requests, transport served %d", got, admitted)
	}
	if transport.count() > 9 || result.Requests > 9 {
		t.Fatalf("aggregate limit breached: transport=%d result=%d", transport.count(), result.Requests)
	}
	if result.RequestAttempts <= result.Requests {
		t.Fatalf("the fixture must include a refused request: admitted=%d attempts=%d", result.Requests, result.RequestAttempts)
	}
	if result.StopCause != StopCauseBudgetExhausted || result.Status == ResultStatusCompleted {
		t.Fatalf("status=%s cause=%s", result.Status, result.StopCause)
	}
	if result.RequestAttempts < result.Requests {
		t.Fatalf("attempts %d < admitted %d", result.RequestAttempts, result.Requests)
	}
	if result.Status == ResultStatusCompleted && countKind(kinds, "final_submission") == 0 {
		t.Fatalf("completion without a final submission: %v", kinds)
	}
}

func TestBudgetExhaustedByCompressionIsBudgetStop(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, bigSource(1200))
	// A window that starts compressing after the first round leaves room for a
	// refused compression later, which is the case this test is about.
	syncWindow := warningWindow(t, calibrationTokens(t, repo, head), 1)
	store := newStore(t)
	// Round one and two read, so the third admitted request is compression and the
	// reserved final slot is gone; the refused grace round must read as budget
	// exhaustion, not as an execution failure.
	transport := readOnlyTransport()
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:     []Requirement{{ID: "r1", Text: "the file is ordinary source"}},
		AuthorizedFiles:  []string{"svc/main.go"},
		MaxRequests:      4,
		MaxContextTokens: syncWindow,
		Store:            store,
		Client:           transport,
		Model:            "spike-offline",
		Session:          newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("a spent budget must not surface as an execution error: %v", err)
	}
	kinds, _, _ := transport.snapshot()
	// Two investigation rounds then the reserved final submission: the
	// compression that round two wanted is the request that gets refused.
	if countKind(kinds, "final_submission") != 1 {
		t.Fatalf("the reserved final slot was not used: %v", kinds)
	}
	if result.RequestAttempts <= result.Requests {
		t.Fatalf("the compression attempt was not refused: admitted=%d attempts=%d", result.Requests, result.RequestAttempts)
	}
	if result.Status != ResultStatusPartial || result.StopCause != StopCauseBudgetExhausted || !result.BudgetExhausted {
		t.Fatalf("status=%s cause=%s budget=%v", result.Status, result.StopCause, result.BudgetExhausted)
	}
	if result.Requests > result.MaxRequests {
		t.Fatalf("admitted %d > %d", result.Requests, result.MaxRequests)
	}
}

// TestCompressionRefusalMapsToBudgetCause pins the stop-cause mapping that the
// loop cannot express itself: a compression request refused by the aggregate
// counter is a budget stop, while a genuine compression failure is not.
func TestCompressionRefusalMapsToBudgetCause(t *testing.T) {
	refused := &budgetClient{max: 1, refusals: []string{"compression"}}
	genuine := &budgetClient{max: 1}
	result := llmloop.RunResult{Completed: false, StopReason: llmloop.StopCompression}
	if cause := classifyStop(context.Background(), nil, result, refused, &Executor{}, 1); cause != StopCauseBudgetExhausted {
		t.Fatalf("refused compression cause = %s", cause)
	}
	if cause := classifyStop(context.Background(), nil, result, genuine, &Executor{}, 1); cause != StopCauseExecutionFailed {
		t.Fatalf("failed compression cause = %s", cause)
	}
	if cause := classifyStop(context.Background(), ErrRequestBudgetExceeded, llmloop.RunResult{}, genuine, &Executor{}, 0); cause != StopCauseBudgetExhausted {
		t.Fatalf("budget error cause = %s", cause)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if cause := classifyStop(cancelled, cancelled.Err(), llmloop.RunResult{}, genuine, &Executor{}, 0); cause != StopCauseCancelled {
		t.Fatalf("cancelled cause = %s", cause)
	}
}

func TestBudgetReservesFinalSubmission(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, "package svc\n\nconst Value = \"ordinary\"\n")
	store := newStore(t)
	transport := readOnlyTransport()
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:    []Requirement{{ID: "r1", Text: "the value is ordinary"}},
		AuthorizedFiles: []string{"svc/main.go"},
		MaxRequests:     4,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	kinds, _, _ := transport.snapshot()
	if len(kinds) != 4 || kinds[3] != "final_submission" {
		t.Fatalf("final slot was not reserved: %v", kinds)
	}
	if result.Requests != 4 || result.StopCause != StopCauseBudgetExhausted || !result.BudgetExhausted {
		t.Fatalf("requests=%d cause=%s budget=%v", result.Requests, result.StopCause, result.BudgetExhausted)
	}
}

func TestInvalidFinalSubmissionIsNotCompletion(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, "package svc\n\nconst Value = \"ordinary\"\n")
	store := newStore(t)
	transport := newScripted(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if isFinalSubmission(req) {
			// An empty summary is refused by submit_result's own validation.
			return ToolCallResponse(Call("final", ToolResult, map[string]any{"summary": "  "})), nil
		}
		return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "svc/main.go"})), nil
	})
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:    []Requirement{{ID: "r1", Text: "the value is ordinary"}},
		AuthorizedFiles: []string{"svc/main.go"},
		MaxRequests:     3,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status == ResultStatusCompleted || result.StopCause != StopCauseInvalidSubmission {
		t.Fatalf("status=%s cause=%s", result.Status, result.StopCause)
	}
}

func TestMissingEvidenceIsNotCompletion(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, "package svc\n\nconst Value = \"ordinary\"\n")
	store := newStore(t)
	transport := newScripted(func(_ int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "nothing was read"})), nil
	})
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:    []Requirement{{ID: "r1", Text: "the value is ordinary"}},
		AuthorizedFiles: []string{"svc/main.go"},
		MaxRequests:     3,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.StopCause != StopCauseMissingEvidence || result.Status == ResultStatusCompleted {
		t.Fatalf("status=%s cause=%s observations=%d", result.Status, result.StopCause, result.Observations)
	}
}

func TestExecutionFailureRetainsFindings(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, "package svc\n\nconst Value = \"ordinary\"\n")
	store := newStore(t)
	transport := newScripted(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "svc/main.go"})), nil
		case 1:
			return ToolCallResponse(Call("finding", ToolFinding, map[string]any{
				"requirement_id": "r1", "path": "svc/main.go", "observation_id": lastObservationID(req.Messages),
				"start_line": 1, "end_line": 3, "claim": "the value is ordinary", "claim_kind": ClaimSatisfaction,
			})), nil
		default:
			return nil, errors.New("provider transport failed")
		}
	})
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:    []Requirement{{ID: "r1", Text: "the value is ordinary"}},
		AuthorizedFiles: []string{"svc/main.go"},
		MaxRequests:     6,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err == nil {
		t.Fatal("transport failure must surface as an error")
	}
	if result.Status != ResultStatusFailed || result.StopCause != StopCauseExecutionFailed {
		t.Fatalf("status=%s cause=%s", result.Status, result.StopCause)
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings were lost on failure: %+v", result.Findings)
	}
}

func TestCancellationIsDistinctAndKeepsFindings(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, "package svc\n\nconst Value = \"ordinary\"\n")
	store := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := newScripted(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "svc/main.go"})), nil
		case 1:
			cancel()
			return ToolCallResponse(Call("finding", ToolFinding, map[string]any{
				"requirement_id": "r1", "path": "svc/main.go", "observation_id": lastObservationID(req.Messages),
				"start_line": 1, "end_line": 3, "claim": "the value is ordinary", "claim_kind": ClaimSatisfaction,
			})), nil
		default:
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "done"})), nil
		}
	})
	result, err := Run(ctx, Request{
		RepoDir: repo, Head: head,
		Requirements:    []Requirement{{ID: "r1", Text: "the value is ordinary"}},
		AuthorizedFiles: []string{"svc/main.go"},
		MaxRequests:     6,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err == nil {
		t.Fatal("cancellation must surface as an error")
	}
	if result.StopCause != StopCauseCancelled || result.Status != ResultStatusCancelled {
		t.Fatalf("status=%s cause=%s", result.Status, result.StopCause)
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings were lost on cancellation: %+v", result.Findings)
	}
}

// TestFindingsAreDurableBeforeTheNextRequest checks the ordering claim from the
// outside: when the request that follows a finding reaches the transport, the
// finding is already on disk.
func TestFindingsAreDurableBeforeTheNextRequest(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, "package svc\n\nconst Value = \"ordinary\"\n")
	store := newStore(t)
	var onDiskAtThirdRequest int
	transport := newScripted(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step == 2 {
			list, err := store.List()
			if err != nil {
				t.Errorf("list findings: %v", err)
			}
			onDiskAtThirdRequest = len(list)
		}
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "svc/main.go"})), nil
		case 1:
			return ToolCallResponse(Call("finding", ToolFinding, map[string]any{
				"requirement_id": "r1", "path": "svc/main.go", "observation_id": lastObservationID(req.Messages),
				"start_line": 1, "end_line": 3, "claim": "the value is ordinary", "claim_kind": ClaimSatisfaction,
			})), nil
		default:
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "done"})), nil
		}
	})
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:    []Requirement{{ID: "r1", Text: "the value is ordinary"}},
		AuthorizedFiles: []string{"svc/main.go"},
		MaxRequests:     4,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if onDiskAtThirdRequest != 1 || len(result.Findings) != 1 {
		t.Fatalf("finding was not durable before the next request: on-disk=%d result=%d", onDiskAtThirdRequest, len(result.Findings))
	}
	if result.Status != ResultStatusCompleted {
		t.Fatalf("status=%s cause=%s", result.Status, result.StopCause)
	}
}

// TestBackgroundCompressionJoinedBeforeReturn exercises the loop's asynchronous
// compression path. The window is derived from the run's own token count, so the
// soft-threshold branch — the one that schedules compression in the background
// when the loop is unmanaged — is selected by arithmetic rather than by a guess.
func TestBackgroundCompressionJoinedBeforeReturn(t *testing.T) {
	isolateHome(t)
	repo, head := lifecycleRepo(t, bigSource(1200))

	window := softWindow(t, calibrationTokens(t, repo, head), 2)

	store := newStore(t)
	// The investigation request that follows the soft-threshold round waits for the
	// background compression request to be served. That is a join point, not a
	// sleep: if the loop never schedules compression in the background, the wait
	// times out and the test reports it instead of silently passing.
	compressionServed := make(chan struct{})
	var servedOnce sync.Once
	transport := newScripted(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch {
		case isFinalSubmission(req):
			return ToolCallResponse(Call("final", ToolResult, map[string]any{"summary": "final"})), nil
		case requestKind(req) == "compression":
			servedOnce.Do(func() { close(compressionServed) })
			time.Sleep(40 * time.Millisecond)
			return TextResponse("compressed"), nil
		default:
			if step >= 2 {
				select {
				case <-compressionServed:
				case <-time.After(2 * time.Second):
					t.Error("background compression was never dispatched")
				}
			}
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "svc/main.go"})), nil
		}
	})
	start := time.Now()
	result, err := Run(context.Background(), Request{
		RepoDir: repo, Head: head,
		Requirements:     []Requirement{{ID: "r1", Text: "the file is ordinary source"}},
		AuthorizedFiles:  []string{"svc/main.go"},
		MaxRequests:      12,
		MaxContextTokens: window,
		Store:            store,
		Client:           transport,
		Model:            "spike-offline",
		Session:          newTestSession(t, repo),
	})
	returned := time.Now()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	kinds, _, completed := transport.snapshot()
	compressionAt := -1
	for index, kind := range kinds {
		if kind == "compression" {
			compressionAt = index
		}
	}
	if compressionAt < 0 {
		t.Fatalf("background compression was not exercised: %v", kinds)
	}
	if completed[compressionAt].After(returned) {
		t.Fatalf("Run returned before background compression finished: compression %v after return", completed[compressionAt].Sub(returned))
	}
	if result.Requests != transport.count() {
		t.Fatalf("result reports %d requests, transport served %d", result.Requests, transport.count())
	}

	// Nothing may be dispatched after the run's evidence was frozen.
	before := transport.count()
	time.Sleep(150 * time.Millisecond)
	if after := transport.count(); after != before {
		t.Fatalf("%d requests were dispatched after Run returned", after-before)
	}
	if returned.Sub(start) < 40*time.Millisecond {
		t.Fatal("the run cannot have joined a 40ms compression request this quickly")
	}
}

func lastObservationID(messages []llm.Message) string {
	id, _, ok := lastObservation(messages)
	if !ok {
		return ""
	}
	return id
}
