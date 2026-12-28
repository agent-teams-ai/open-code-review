// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func gitOf(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return git(t, dir, args...)
}
