// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
)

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
