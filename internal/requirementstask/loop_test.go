// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/session"
)

// investigation runs a scripted investigation through the real llmloop over a
// real repository, and returns everything the assertions need.
func investigation(t *testing.T, f *fixture, maxRequests int, script func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)) (Result, *ScriptedTransport, *session.SessionHistory, error) {
	t.Helper()
	isolateHome(t)
	history := newTestSession(t, f.repo)
	transport := NewScriptedTransport(script)
	result, err := Run(context.Background(), Request{
		RepoDir:         f.repo,
		Head:            f.head,
		Requirements:    []Requirement{{ID: "r1", Text: "first"}, {ID: "r2", Text: "second"}},
		AuthorizedFiles: []string{"src/app.go"},
		MaxRequests:     maxRequests,
		Store:           f.store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         history,
	})
	return result, transport, history, err
}

// submitFindingFromObservation builds the finding call a competent model would
// make: it cites the observation id the tool actually returned.
func submitFindingFromObservation(req llm.ChatRequest) llm.ToolCall {
	observation, endLine, _ := lastObservation(req.Messages)
	return Call("finding", ToolFinding, map[string]any{
		"requirement_id": "r1",
		"path":           "src/app.go",
		"observation_id": observation,
		"start_line":     1,
		"end_line":       endLine,
		"claim":          "the file declares Run",
		"claim_kind":     ClaimSatisfaction,
	})
}

func TestG1NativeLoopReuseAndCompletion(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	result, transport, history, err := investigation(t, f, 4, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		case 1:
			return ToolCallResponse(submitFindingFromObservation(req)), nil
		default:
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "requirement r1 is established"})), nil
		}
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != "completed" {
		t.Fatalf("status = %s, want completed (stop: %s)", result.Status, result.StopReason)
	}
	if result.Requests != 3 || transport.StepCount() != 3 {
		t.Fatalf("requests = %d (transport %d), want 3; stop=%s rejected=%v requirements=%+v",
			result.Requests, transport.StepCount(), result.StopReason, result.Rejected, result.Requirements)
	}
	if mainTaskRequests(history) != 3 {
		t.Fatalf("session recorded %d main-task requests, want 3", mainTaskRequests(history))
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(result.Findings))
	}
	if !result.Requirements[0].Resolved && !result.Requirements[1].Resolved {
		t.Fatal("no requirement is marked resolved although one finding was accepted")
	}
	// The loop really carried bounded results: every tool message it replayed is
	// an admitted, status-headed result under the byte limit.
	for _, message := range toolMessages(lastRequestMessages(transportRequests(history))) {
		if len(message) > MaxToolResultBytes {
			t.Fatalf("replayed tool message is %d bytes", len(message))
		}
		if !strings.HasPrefix(message, "STATUS: ") {
			t.Fatalf("replayed tool message has no status line: %q", message[:min(40, len(message))])
		}
	}
}

// lastRequestMessages returns the messages of the final recorded request, which is
// what the loop actually sent.
func lastRequestMessages(requests [][]llm.Message) []llm.Message {
	if len(requests) == 0 {
		return nil
	}
	return requests[len(requests)-1]
}

func transportRequests(history *session.SessionHistory) [][]llm.Message {
	var out [][]llm.Message
	for _, fileSession := range history.FileSessions {
		for _, record := range fileSession.TaskRecords[session.MainTask] {
			out = append(out, record.RequestMessages)
		}
	}
	return out
}

func TestG4FindingIsDurableBeforeTheNextRequest(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	var sawOnDisk int
	result, _, _, err := investigation(t, f, 4, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step == 2 {
			// Request 3 is dispatched only after the finding recorded from request 2
			// was admitted, so the provider can see it on disk. This is the ordering
			// the loop must provide, observed from the transport boundary.
			list, readErr := f.store.List()
			if readErr != nil {
				t.Fatalf("store unreadable at request %d: %v", step, readErr)
			}
			sawOnDisk = len(list)
		}
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		case 1:
			return ToolCallResponse(submitFindingFromObservation(req)), nil
		default:
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "done"})), nil
		}
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if sawOnDisk != 1 {
		t.Fatalf("store held %d findings when request 3 was dispatched, want 1", sawOnDisk)
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(result.Findings))
	}
}

func TestG4LaterFailureDoesNotEraseAcceptedFindings(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	_, _, _, err := investigation(t, f, 4, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		case 1:
			return ToolCallResponse(submitFindingFromObservation(req)), nil
		default:
			return nil, errors.New("provider transport failed")
		}
	})
	if err == nil {
		t.Fatal("a failing provider must surface an error")
	}
	onDisk, listErr := f.store.List()
	if listErr != nil {
		t.Fatalf("store unreadable: %v", listErr)
	}
	if len(onDisk) != 1 {
		t.Fatalf("accepted finding was lost after a later failure: %d on disk", len(onDisk))
	}
}

func TestG5PartialTerminationKeepsFindingsAndReservesFinalSlot(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	const maxRequests = 4
	result, transport, _, err := investigation(t, f, maxRequests, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if isFinalSubmission(req) {
			return ToolCallResponse(Call("final", ToolResult, map[string]any{"summary": "partial: r1 established, r2 unresolved"})), nil
		}
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		case 1:
			return ToolCallResponse(submitFindingFromObservation(req)), nil
		default:
			// Keep investigating until the budget is spent: this is the shape that
			// MaxRounds alone does not bound, because grace adds a request.
			return ToolCallResponse(Call(fmt.Sprintf("read-%d", step), ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		}
	})
	if err != nil {
		t.Fatalf("a partial run must not be an error: %v", err)
	}
	if result.Status != "partial" {
		t.Fatalf("status = %s, want partial", result.Status)
	}
	if result.Requests != maxRequests || transport.StepCount() != maxRequests {
		t.Fatalf("requests = %d (transport %d), want exactly %d", result.Requests, transport.StepCount(), maxRequests)
	}
	if len(result.Findings) != 1 {
		t.Fatalf("partial run lost its accepted finding: %d", len(result.Findings))
	}
	unresolved := 0
	for _, status := range result.Requirements {
		if !status.Resolved {
			unresolved++
			if status.Reason == "" {
				t.Fatalf("unresolved requirement %s carries no reason", status.ID)
			}
		}
	}
	if unresolved != 1 {
		t.Fatalf("unresolved requirements = %d, want 1", unresolved)
	}
}

func TestG5MalformedFinalSubmissionIsPartialNotComplete(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	result, _, _, err := investigation(t, f, 3, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if isFinalSubmission(req) {
			return ToolCallResponse(Call("final", ToolResult, map[string]any{"summary": ""})), nil
		}
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		default:
			return ToolCallResponse(Call(fmt.Sprintf("read-%d", step), ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		}
	})
	if result.Status == "completed" {
		t.Fatal("a rejected final submission must not be reported as completed")
	}
	if err != nil {
		t.Fatalf("a rejected submission is not a transport failure: %v", err)
	}
	if result.Requests != 3 {
		t.Fatalf("requests = %d, want 3", result.Requests)
	}
}

func TestG5FailedFinalSubmissionConsumesItsAttempt(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	result, transport, _, err := investigation(t, f, 3, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if isFinalSubmission(req) {
			return nil, errors.New("final submission timed out")
		}
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		case 1:
			return ToolCallResponse(submitFindingFromObservation(req)), nil
		default:
			return ToolCallResponse(Call("read-2", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		}
	})
	if err == nil {
		t.Fatal("a failed final submission must surface an error")
	}
	if result.Status != "failed" {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	if result.Requests != 3 || transport.StepCount() != 3 {
		t.Fatalf("requests = %d (transport %d), want 3: the failed attempt still counts", result.Requests, transport.StepCount())
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings after a failed final request = %d, want 1", len(result.Findings))
	}
}

func TestG5NoFindingsMeansNoPartialSuccess(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	result, _, _, _ := investigation(t, f, 3, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if isFinalSubmission(req) {
			return TextResponse("I could not establish anything."), nil
		}
		return ToolCallResponse(Call(fmt.Sprintf("read-%d", step), ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
	})
	if result.Status == "completed" {
		t.Fatal("a run with no accepted finding must not complete")
	}
	if len(result.Findings) != 0 {
		t.Fatalf("findings = %d, want 0", len(result.Findings))
	}
	for _, status := range result.Requirements {
		if status.Resolved {
			t.Fatalf("requirement %s was marked resolved without a finding", status.ID)
		}
	}
}

func TestG5BudgetClientRefusesBeyondTheCeiling(t *testing.T) {
	inner := NewScriptedTransport(func(int, llm.ChatRequest) (*llm.ChatResponse, error) {
		return ToolCallResponse(), nil
	})
	// One of the admitted requests is reserved for the final submission, so two
	// investigation requests are admitted out of a ceiling of three.
	client := &budgetClient{inner: inner, max: 3}
	for i := 0; i < 2; i++ {
		if _, err := client.CompletionsWithCtx(context.Background(), llm.ChatRequest{}); err != nil {
			t.Fatalf("request %d within budget failed: %v", i+1, err)
		}
	}
	_, err := client.CompletionsWithCtx(context.Background(), llm.ChatRequest{})
	if !errors.Is(err, ErrRequestBudgetExceeded) {
		t.Fatalf("third investigation request: err = %v, want ErrRequestBudgetExceeded", err)
	}
	if inner.StepCount() != 2 {
		t.Fatalf("the refused request still reached the provider: transport served %d", inner.StepCount())
	}
	// The reserved slot still accepts the final submission.
	final := llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("user", gracePrompt)}, Tools: []llm.ToolDef{ResultToolDef()}}
	if _, err := client.CompletionsWithCtx(context.Background(), final); err != nil {
		t.Fatalf("reserved final slot was refused: %v", err)
	}
	if inner.StepCount() != 3 {
		t.Fatalf("transport served %d, want 3", inner.StepCount())
	}
}

func TestG5RequestKindsAreClassified(t *testing.T) {
	cases := []struct {
		name string
		req  llm.ChatRequest
		want string
	}{
		{name: "investigation", req: llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("user", "investigate")}, Tools: ToolDefs()}, want: "investigation"},
		{name: "final submission", req: llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("user", gracePrompt)}, Tools: []llm.ToolDef{ResultToolDef()}}, want: "final_submission"},
		{name: "compression", req: llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("system", compressionSystemPrompt)}}, want: "compression"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := requestKind(tc.req); got != tc.want {
				t.Fatalf("kind = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestG5CancellationStopsWithoutReachingTheProvider(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n"}, []string{"src/app.go"})
	isolateHome(t)
	history := newTestSession(t, f.repo)
	transport := NewScriptedTransport(func(int, llm.ChatRequest) (*llm.ChatResponse, error) {
		return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := Run(ctx, Request{
		RepoDir: f.repo, Head: f.head,
		Requirements:    []Requirement{{ID: "r1", Text: "first"}},
		AuthorizedFiles: []string{"src/app.go"},
		MaxRequests:     3, Store: f.store, Client: transport, Model: "spike-offline", Session: history,
	})
	if err == nil {
		t.Fatal("a cancelled run must return an error")
	}
	if result.Requests != 0 || transport.StepCount() != 0 {
		t.Fatalf("cancelled run dispatched %d requests", transport.StepCount())
	}
}
