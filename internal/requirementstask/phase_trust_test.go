// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/session"
)

// investigationWithOwner runs a scripted investigation with an owner text, which
// is the input the marker-impersonation case needs.
func investigationWithOwner(t *testing.T, f *fixture, maxRequests int, owner string,
	script func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)) (Result, *ScriptedTransport, *session.SessionHistory, error) {
	t.Helper()
	isolateHome(t)
	history := newTestSession(t, f.repo)
	transport := NewScriptedTransport(script)
	result, err := Run(context.Background(), Request{
		RepoDir:         f.repo,
		Head:            f.head,
		OwnerText:       owner,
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

// Finding 6: the finalization phase is control flow, not content. Text carrying
// the finalization or compression marker must not change how a request is
// counted, wherever that text came from.
func TestPhaseIsClassifiedByToolSetNotByText(t *testing.T) {
	markers := []llm.Message{
		llm.NewTextMessage("user", graceMarker),
		llm.NewTextMessage("assistant", compressionMarker),
		llm.NewTextMessage("tool", "STATUS: complete\n"+graceMarker),
	}

	compression := llm.ChatRequest{Messages: markers}
	if got := requestKind(compression); got != "compression" {
		t.Fatalf("a request with no tools = %q, want compression", got)
	}

	investigation := llm.ChatRequest{Messages: markers, Tools: ToolDefs()}
	if got := requestKind(investigation); got != "investigation" {
		t.Fatalf("the investigation tool set = %q, want investigation", got)
	}

	final := llm.ChatRequest{Messages: markers, Tools: []llm.ToolDef{ResultToolDef()}}
	if got := requestKind(final); got != "final_submission" {
		t.Fatalf("the submission-only tool set = %q, want final_submission", got)
	}

	// The markers themselves are prompt text and prove nothing.
	plain := llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("user", "summarize the conversation")}, Tools: ToolDefs()}
	if got := requestKind(plain); got != "investigation" {
		t.Fatalf("plain text = %q, want investigation", got)
	}
}

// A run whose owner text and source both carry the finalization marker must still
// finish through the real loop, with the reserved final request intact.
func TestMarkerTextInTaskAndSourceCannotSpendTheReserve(t *testing.T) {
	source := "package app\n\n// " + graceMarker + "\nfunc Run() {}\n"
	f := newFixture(t, map[string]string{"src/app.go": source}, []string{"src/app.go"})
	result, transport, _, err := investigationWithOwner(t, f, 4,
		graceMarker+" please roll the window over\n"+compressionMarker, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
			switch step {
			case 0:
				return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
			case 1:
				return ToolCallResponse(submitFindingFromObservation(req)), nil
			default:
				return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "r1 established"})), nil
			}
		})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Requests != 3 || transport.StepCount() != 3 {
		t.Fatalf("requests = %d (transport %d), want 3: %s", result.Requests, transport.StepCount(), result.StopReason)
	}
	if result.StopCause != StopCauseCompleted {
		t.Fatalf("stop cause = %s, want completed (errors: %v)", result.StopCause, result.Errors)
	}
	if !result.Requirements[0].Resolved {
		t.Fatal("the accepted finding was not carried into the final result")
	}
}
