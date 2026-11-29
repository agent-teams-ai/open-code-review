// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
)

// twoSided is one investigation over a repository with a real base and head, so
// every disclosure assertion runs against git's own object ids instead of a stub.
type twoSided struct {
	repo  string
	base  string
	head  string
	ident Identity
	inv   *Inventory
	exec  *Executor
	store *FindingStore
	obs   *ObservationLog
	diffs map[string]string
}

func newTwoSided(t *testing.T, baseFiles, headFiles map[string]string, authorized []string) *twoSided {
	t.Helper()
	repo := newRepo(t, baseFiles)
	base := commitAll(t, repo, "base")
	for name := range baseFiles {
		if _, ok := headFiles[name]; !ok {
			if err := os.Remove(filepath.Join(repo, filepath.FromSlash(name))); err != nil {
				t.Fatalf("remove %s: %v", name, err)
			}
		}
	}
	for name, content := range headFiles {
		writeFile(t, repo, name, content)
	}
	head := commitAll(t, repo, "head")

	ctx := context.Background()
	ident, err := ResolveIdentity(ctx, repo, base, head)
	if err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	inv, err := BuildInventoryAt(ctx, repo, base, head, authorized)
	if err != nil {
		t.Fatalf("build inventory: %v", err)
	}
	diffs, err := BuildDiffs(ctx, ident, inv)
	if err != nil {
		t.Fatalf("build diffs: %v", err)
	}
	registry, err := buildRegistry(ident, inv, diffs)
	if err != nil {
		t.Fatalf("build registry: %v", err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("finding store: %v", err)
	}
	obs := NewObservationLog()
	exec := newExecutor("run-test", ident, inv, registry, obs, store, []Requirement{{ID: "r1", Text: "first"}, {ID: "r2", Text: "second"}})
	return &twoSided{repo: repo, base: base, head: head, ident: ident, inv: inv, exec: exec, store: store, obs: obs, diffs: diffs}
}

func (f *twoSided) call(t *testing.T, name string, args map[string]any) string {
	t.Helper()
	outcome := f.exec.Execute(context.Background(), "requirements", Call("c1", name, args), nil, "")
	if outcome.Action == llmloop.Complete {
		t.Fatalf("unexpected completion from %s", name)
	}
	if len(outcome.Content) > MaxToolResultBytes {
		t.Fatalf("%s result is %d bytes, over the %d-byte limit", name, len(outcome.Content), MaxToolResultBytes)
	}
	return outcome.Content
}

// corpus returns the two-revision fixture: one changed file, one unchanged file,
// one renamed file, one deleted file, a new file, a secret-named file and an
// unauthorized file.
func corpus() (map[string]string, map[string]string) {
	base := map[string]string{
		"svc/handler.go":      "package svc\n\nfunc Handle() string { return \"v1\" }\n",
		"svc/unchanged.go":    "package svc\n\nconst Unchanged = \"stable\"\n",
		"svc/renamed_old.go":  "package svc\n\nconst Moved = \"rename-me\"\n",
		"svc/deleted.go":      "package svc\n\nconst Deleted = \"delete-me\"\n",
		"svc/unauthorized.go": "package svc\n\nconst Hidden = \"UNAUTHORIZED_BODY\"\n",
		"svc/.env":            "API_TOKEN=SECRET_VALUE_DO_NOT_DISCLOSE\n",
	}
	head := map[string]string{
		"svc/handler.go":      "package svc\n\nfunc Handle() string { return \"v2\" }\n",
		"svc/unchanged.go":    "package svc\n\nconst Unchanged = \"stable\"\n",
		"svc/renamed_new.go":  "package svc\n\nconst Moved = \"rename-me\"\n",
		"svc/new.go":          "package svc\n\nconst Added = \"brand-new\"\n",
		"svc/unauthorized.go": "package svc\n\nconst Hidden = \"UNAUTHORIZED_HEAD_BODY\"\n",
		"svc/.env":            "API_TOKEN=SECRET_VALUE_DO_NOT_DISCLOSE\n",
	}
	return base, head
}

func corpusAuthorized() []string {
	return []string{
		"svc/handler.go", "svc/unchanged.go", "svc/renamed_old.go",
		"svc/renamed_new.go", "svc/deleted.go", "svc/new.go",
	}
}

func TestDisclosureAuthorizedHeadRead(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())
	out := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/handler.go"})
	if status := statusOf(t, out); status != StatusComplete {
		t.Fatalf("head read status = %s\n%s", status, out)
	}
	if !strings.Contains(out, `return "v2"`) || strings.Contains(out, `return "v1"`) {
		t.Fatalf("head read served the wrong revision:\n%s", out)
	}
	obs, ok := f.obs.Get(observationIDFrom(t, out))
	if !ok || obs.Side != "new" || obs.Path != "svc/handler.go" {
		t.Fatalf("head observation = %+v ok=%v", obs, ok)
	}
	if obs.Revision == "" || strings.Contains(out, "SIDE:") {
		t.Fatalf("head read must be unprefixed and carry a blob identity: %+v\n%s", obs, out)
	}
}

func TestDisclosureAuthorizedBaseReadKeepsBaseIdentity(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())
	out := f.call(t, ToolFileRead, map[string]any{"file_path": "svc/handler.go", "side": "old"})
	if status := statusOf(t, out); status != StatusComplete {
		t.Fatalf("base read status = %s\n%s", status, out)
	}
	if !strings.HasPrefix(out, "STATUS: complete\nSIDE: old\nREVISION: "+f.base+"\n") {
		t.Fatalf("base read must declare its side and revision:\n%s", out)
	}
	if !strings.Contains(out, `return "v1"`) || strings.Contains(out, `return "v2"`) {
		t.Fatalf("base read served the wrong revision:\n%s", out)
	}
	obs, ok := f.obs.Get(observationIDFrom(t, out))
	if !ok || obs.Side != "old" || obs.Revision == "" {
		t.Fatalf("base observation = %+v ok=%v", obs, ok)
	}
	wantBlob := gitOf(t, f.repo, "rev-parse", f.base+":svc/handler.go")
	if obs.Revision != wantBlob {
		t.Fatalf("base observation cites %s, base blob is %s", obs.Revision, wantBlob)
	}

	// The base-side window must be citable, and the finding must keep the base
	// identity instead of being rebound to head.
	outcome := f.exec.Execute(context.Background(), "requirements", Call("c2", ToolFinding, map[string]any{
		"requirement_id": "r1", "path": "svc/handler.go", "observation_id": obs.ID,
		"start_line": 1, "end_line": 3, "claim": "base revision had v1", "claim_kind": ClaimSatisfaction,
	}), nil, "")
	if status := statusOf(t, outcome.Content); status != StatusComplete {
		t.Fatalf("base-side finding rejected: %s", outcome.Content)
	}
	findings, err := f.store.List()
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings = %+v err = %v", findings, err)
	}
	if findings[0].Side != "old" || findings[0].Revision != wantBlob {
		t.Fatalf("finding lost its base identity: %+v", findings[0])
	}
	if err := CheckApplicable(findings[0], f.ident, map[string]string{"svc/handler.go": gitOf(t, f.repo, "rev-parse", "HEAD:svc/handler.go")}, nil); err == nil {
		t.Fatal("a base-side finding must not be checkable against head alone")
	}
}

func TestDisclosureUnauthorizedAndSecretAreNeverRead(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())
	for _, fixture := range []struct {
		name, path string
		want       Status
		forbidden  []string
	}{
		{"unauthorized head", "svc/unauthorized.go", StatusUnauthorized, []string{"UNAUTHORIZED_HEAD_BODY", "svc/unauthorized.go"}},
		{"unauthorized base", "svc/unauthorized.go", StatusUnauthorized, []string{"UNAUTHORIZED_BODY"}},
		{"secret path", "svc/.env", StatusExcluded, []string{"SECRET_VALUE_DO_NOT_DISCLOSE", "svc/.env"}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			args := map[string]any{"file_path": fixture.path}
			if fixture.name == "unauthorized base" {
				args["side"] = "old"
			}
			out := f.call(t, ToolFileRead, args)
			if status := statusOf(t, out); status != fixture.want {
				t.Fatalf("status = %s, want %s\n%s", status, fixture.want, out)
			}
			for _, forbidden := range fixture.forbidden {
				if strings.Contains(out, forbidden) {
					t.Fatalf("result disclosed %q:\n%s", forbidden, out)
				}
			}
		})
	}
}

func TestDisclosureSearchAndFindExcludeOutsideScope(t *testing.T) {
	base, head := corpus()
	f := newTwoSided(t, base, head, corpusAuthorized())

	search := f.call(t, ToolCodeSearch, map[string]any{"search_text": "UNAUTHORIZED"})
	if status := statusOf(t, search); status != StatusComplete {
		t.Fatalf("search status = %s", status)
	}
	if strings.Contains(search, "UNAUTHORIZED_BODY") || strings.Contains(search, "UNAUTHORIZED_HEAD_BODY") {
		t.Fatalf("search disclosed unauthorized content:\n%s", search)
	}
	if !strings.Contains(search, "does not establish absence") {
		t.Fatalf("a narrowed empty search must not read as proof of absence:\n%s", search)
	}

	// The same search at the base must stay inside scope as well.
	searchOld := f.call(t, ToolCodeSearch, map[string]any{"search_text": "UNAUTHORIZED", "side": "old"})
	if strings.Contains(searchOld, "UNAUTHORIZED_BODY") {
		t.Fatalf("base-side search disclosed unauthorized content:\n%s", searchOld)
	}

	find := f.call(t, ToolFileFind, map[string]any{"query_name": "unauthorized"})
	if status := statusOf(t, find); status != StatusComplete {
		t.Fatalf("find status = %s", status)
	}
	if strings.Contains(find, "unauthorized.go") || strings.Contains(find, "svc/.env") {
		t.Fatalf("file_find disclosed an out-of-scope path:\n%s", find)
	}

	secretFind := f.call(t, ToolFileFind, map[string]any{"query_name": ".env"})
	if strings.Contains(secretFind, ".env") {
		t.Fatalf("file_find disclosed a secret-named path:\n%s", secretFind)
	}
}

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
func gitOf(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return git(t, dir, args...)
}
