// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

func TestDisclosureOldNewComparison(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())

	out := f.call(t, ToolFileReadDiff, map[string]any{"path_array": []any{"svc/handler.go"}})
	if status := statusOf(t, out); status != StatusComplete {
		t.Fatalf("diff status = %s\n%s", status, out)
	}
	if !strings.Contains(out, `-func Handle() string { return "v1" }`) || !strings.Contains(out, `+func Handle() string { return "v2" }`) {
		t.Fatalf("diff is not the candidate's own change:\n%s", out)
	}
	if strings.Contains(out, "UNAUTHORIZED") || strings.Contains(out, "SECRET_VALUE") {
		t.Fatalf("diff disclosed out-of-scope content:\n%s", out)
	}

	unauthorized := f.call(t, ToolFileReadDiff, map[string]any{"path_array": []any{"svc/unauthorized.go"}})
	if status := statusOf(t, unauthorized); status != StatusUnauthorized {
		t.Fatalf("unauthorized diff status = %s\n%s", status, unauthorized)
	}
	if strings.Contains(unauthorized, "UNAUTHORIZED_HEAD_BODY") || strings.Contains(unauthorized, "unauthorized.go") {
		t.Fatalf("unauthorized diff disclosed content or path:\n%s", unauthorized)
	}

	// A path outside the change set is missing evidence, never an empty success.
	unchanged := f.call(t, ToolFileReadDiff, map[string]any{"path_array": []any{"svc/unchanged.go"}})
	if status := statusOf(t, unchanged); status != StatusMissing {
		t.Fatalf("unchanged path diff status = %s\n%s", status, unchanged)
	}
}

func TestDisclosureDeletedAndRenamedSource(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())

	deletedNew := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/deleted.go"})
	if status := statusOf(t, deletedNew); status != StatusMissing {
		t.Fatalf("deleted file at head = %s\n%s", status, deletedNew)
	}
	deletedOld := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/deleted.go", "side": "old"})
	if status := statusOf(t, deletedOld); status != StatusComplete || !strings.Contains(deletedOld, "delete-me") {
		t.Fatalf("deleted file base read = %s\n%s", status, deletedOld)
	}

	renamedOld := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/renamed_old.go", "side": "old"})
	if status := statusOf(t, renamedOld); status != StatusComplete || !strings.Contains(renamedOld, "rename-me") {
		t.Fatalf("renamed source base read = %s\n%s", status, renamedOld)
	}
	renamedOldAtHead := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/renamed_old.go"})
	if status := statusOf(t, renamedOldAtHead); status != StatusMissing {
		t.Fatalf("renamed-away path at head = %s\n%s", status, renamedOldAtHead)
	}
	renamedNew := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/renamed_new.go"})
	if status := statusOf(t, renamedNew); status != StatusComplete || !strings.Contains(renamedNew, "rename-me") {
		t.Fatalf("renamed source head read = %s\n%s", status, renamedNew)
	}
}

func TestDisclosureRenameOutOfExcludedPathIsDropped(t *testing.T) {
	// The old path is a provider directory: authorized at neither side, so the
	// diff must not be built at all rather than filtered after construction.
	base := map[string]string{
		"vendor/acme/guard.go": "package acme\n\nconst Guard = \"vendor-body\"\n",
		"svc/keep.go":          "package svc\n\nconst Keep = \"keep\"\n",
	}
	head := map[string]string{
		"svc/guard.go": "package acme\n\nconst Guard = \"vendor-body\"\n",
		"svc/keep.go":  "package svc\n\nconst Keep = \"keep\"\n",
	}
	f := newTwoSided(t, base, head, []string{"svc/guard.go", "svc/keep.go"})
	if _, ok := f.diffs["svc/guard.go"]; ok {
		t.Fatalf("a rename out of an excluded directory produced a diff: %v", f.diffs["svc/guard.go"])
	}
	out := f.call(t, ToolFileReadDiff, map[string]any{"path_array": []any{"svc/guard.go"}})
	if strings.Contains(out, "vendor/") {
		t.Fatalf("diff header disclosed the excluded source path:\n%s", out)
	}
}

func TestDisclosureMalformedIdentities(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())
	for _, fixture := range []struct {
		name string
		args map[string]any
		want Status
	}{
		{"unknown side", map[string]any{"file_path": "svc/handler.go", "side": "base"}, StatusFailed},
		{"absolute path", map[string]any{"file_path": "/etc/passwd"}, StatusUnauthorized},
		{"escaping traversal", map[string]any{"file_path": "../outside.go"}, StatusUnauthorized},
		{"empty", map[string]any{"file_path": ""}, StatusUnauthorized},
		// A spelling of an authorized path resolves to that path; two spellings
		// of it cannot name two different scopes.
		{"relative spelling", map[string]any{"file_path": "./svc/handler.go"}, StatusComplete},
		{"interior traversal", map[string]any{"file_path": "svc/../svc/handler.go"}, StatusComplete},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			out := f.call(t, ToolFileRead, fixture.args)
			if status := statusOf(t, out); status != fixture.want {
				t.Fatalf("status = %s, want %s", status, fixture.want)
			}
			if fixture.want == StatusComplete {
				obs, ok := f.obs.Get(observationIDFrom(t, out))
				if !ok || obs.Path != "svc/handler.go" {
					t.Fatalf("accepted spelling did not resolve to the authorized path: %+v", obs)
				}
			}
		})
	}

	// A side value the schema does not allow is refused before any provider runs.
	badSearch := f.call(t, ToolCodeSearch, map[string]any{"search_text": "v2", "side": "oldish"})
	if status := statusOf(t, badSearch); status != StatusFailed {
		t.Fatalf("bad side search = %s", status)
	}
}

// TestDisclosureModelVisibleBytes proves the guarantee at the boundary that
// matters: the bytes handed to the model request, not the provider's intent.

func TestDisclosureModelVisibleBytes(t *testing.T) {
	isolateHome(t)
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())
	forbidden := []string{
		"UNAUTHORIZED_BODY", "UNAUTHORIZED_HEAD_BODY", "SECRET_VALUE_DO_NOT_DISCLOSE",
		"svc/unauthorized.go", "svc/.env",
	}

	var seen []string
	transport := NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(
				Call("a", ToolFileRead, map[string]any{"file_path": "svc/unauthorized.go"}),
				Call("b", ToolFileRead, map[string]any{"file_path": "svc/unauthorized.go", "side": "old"}),
				Call("c", ToolFileRead, map[string]any{"file_path": "svc/.env"}),
				Call("d", ToolCodeSearch, map[string]any{"search_text": "UNAUTHORIZED"}),
				Call("e", ToolCodeSearch, map[string]any{"search_text": "SECRET_VALUE"}),
				Call("f", ToolFileFind, map[string]any{"query_name": ".env"}),
				Call("g", ToolFileReadDiff, map[string]any{"path_array": []any{"svc/unauthorized.go"}}),
				Call("h", ToolFileRead, map[string]any{"file_path": "svc/handler.go"}),
			), nil
		case 1:
			seen = toolMessages(req.Messages)
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "read what was authorized"})), nil
		default:
			if isFinalSubmission(req) {
				return ToolCallResponse(Call("final", ToolResult, map[string]any{"summary": "done"})), nil
			}
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "done"})), nil
		}
	})
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Run(context.Background(), Request{
		RepoDir: f.repo, Base: f.base, Head: f.head,
		Requirements:    []Requirement{{ID: "r1", Text: "the handler version"}},
		AuthorizedFiles: corpusAuthorized(),
		MaxRequests:     3,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, f.repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("no tool results reached the model request")
	}
	for _, message := range seen {
		for _, banned := range forbidden {
			if strings.Contains(message, banned) {
				t.Fatalf("model-visible tool result disclosed %q:\n%s", banned, message)
			}
		}
	}
	if status := result.Status; status != ResultStatusCompleted {
		t.Fatalf("status = %s cause = %s", status, result.StopCause)
	}
	// The authorized read in the same turn must still have produced evidence.
	if result.Observations != 1 {
		t.Fatalf("observations = %d, want the one authorized read", result.Observations)
	}
}

// gitOf runs git in dir and returns trimmed stdout, failing the test on error.
