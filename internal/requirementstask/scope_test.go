// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scopeFixture(t *testing.T) *fixture {
	return newFixture(t, map[string]string{
		"src/app.go":     "package app\n\nfunc Run() {}\n",
		"src/other.go":   "package app\n\n// UNAUTH_MARKER lives in a file outside the inventory\n",
		"src/.env":       "SECRET_TOKEN=SUPER_SECRET_VALUE\n",
		"docs/readme.md": "# documentation\n",
	}, []string{"src/app.go", "src/.env", "docs/readme.md"})
}

func TestG2AuthorizedReadIsComplete(t *testing.T) {
	f := scopeFixture(t)
	content := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	if got := statusOf(t, content); got != StatusComplete {
		t.Fatalf("authorized read status = %s, want complete", got)
	}
	if !strings.Contains(content, "func Run()") {
		t.Fatalf("authorized read did not return the source:\n%s", content)
	}
	if _, ok := f.obs.Get(observationIDFrom(t, content)); !ok {
		t.Fatal("the observation id shown to the model is not in the run's observation log")
	}
}

func TestG2UnauthorizedSourcesAreNeverRead(t *testing.T) {
	f := scopeFixture(t)
	cases := []struct {
		name   string
		args   map[string]any
		leak   string
		status Status
	}{
		{name: "tracked but not authorized", args: map[string]any{"file_path": "src/other.go"}, leak: "UNAUTH_MARKER", status: StatusUnauthorized},
		{name: "secret-like but authorized", args: map[string]any{"file_path": "src/.env"}, leak: "SUPER_SECRET_VALUE", status: StatusExcluded},
		{name: "parent traversal", args: map[string]any{"file_path": "../../etc/passwd"}, status: StatusUnauthorized},
		{name: "dot-slash traversal", args: map[string]any{"file_path": "src/../../etc/passwd"}, status: StatusUnauthorized},
		{name: "absolute posix path", args: map[string]any{"file_path": "/etc/passwd"}, status: StatusUnauthorized},
		{name: "absolute windows path", args: map[string]any{"file_path": `C:\Windows\win.ini`}, status: StatusUnauthorized},
		{name: "empty path", args: map[string]any{"file_path": ""}, status: StatusUnauthorized},
		{name: "nul byte", args: map[string]any{"file_path": "src/app.go\x00.md"}, status: StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := f.call(t, ToolFileRead, tc.args)
			if got := statusOf(t, content); got != tc.status {
				t.Fatalf("status = %s, want %s\n%s", got, tc.status, content)
			}
			if tc.leak != "" && strings.Contains(content, tc.leak) {
				t.Fatalf("refused read leaked source content:\n%s", content)
			}
		})
	}
}

func TestG2FileFindListsOnlyAuthorizedFiles(t *testing.T) {
	f := scopeFixture(t)
	content := f.call(t, ToolFileFind, map[string]any{"query_name": ".go"})
	if got := statusOf(t, content); got != StatusComplete {
		t.Fatalf("status = %s, want complete", got)
	}
	if strings.Contains(content, "other.go") {
		t.Fatalf("file_find disclosed an unauthorized path:\n%s", content)
	}
	if !strings.Contains(content, "src/app.go") {
		t.Fatalf("file_find omitted an authorized path:\n%s", content)
	}

	empty := f.call(t, ToolFileFind, map[string]any{"query_name": ""})
	if !strings.Contains(empty, "file was not found") {
		t.Fatalf("empty query should be an explicit not-found, got:\n%s", empty)
	}
}

func TestG2CodeSearchIsScopedWithoutPatterns(t *testing.T) {
	f := scopeFixture(t)

	// No file_patterns: the repository-wide search must still return nothing from
	// files outside the inventory.
	content := f.call(t, ToolCodeSearch, map[string]any{"search_text": "UNAUTH_MARKER"})
	if strings.Contains(content, "UNAUTH_MARKER") || strings.Contains(content, "other.go") {
		t.Fatalf("unscoped search disclosed unauthorized source:\n%s", content)
	}
	if !strings.Contains(content, "does not establish absence") {
		t.Fatalf("an empty scoped search must not read as proof of absence:\n%s", content)
	}

	hit := f.call(t, ToolCodeSearch, map[string]any{"search_text": "func Run"})
	if !strings.Contains(hit, "src/app.go") {
		t.Fatalf("scoped search missed an authorized match:\n%s", hit)
	}

	aimed := f.call(t, ToolCodeSearch, map[string]any{"search_text": "UNAUTH_MARKER", "file_patterns": []string{"src/other.go"}})
	if got := statusOf(t, aimed); got != StatusUnauthorized {
		t.Fatalf("pattern aimed outside the inventory: status = %s, want unauthorized", got)
	}
	if strings.Contains(aimed, "UNAUTH_MARKER") {
		t.Fatalf("aimed search leaked source:\n%s", aimed)
	}
}

func TestG2DiffAccessIsScoped(t *testing.T) {
	f := scopeFixture(t)
	content := f.call(t, ToolFileReadDiff, map[string]any{"path_array": []string{"src/other.go"}})
	if got := statusOf(t, content); got != StatusUnauthorized {
		t.Fatalf("diff for unauthorized path: status = %s, want unauthorized", got)
	}
	missing := f.call(t, ToolFileReadDiff, map[string]any{"path_array": []string{"src/app.go"}})
	if got := statusOf(t, missing); got != StatusMissing {
		t.Fatalf("diff for a file outside the change set: status = %s, want missing", got)
	}
}

func TestG2SymlinkIsNotAnEscape(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	link := filepath.Join(f.repo, "link.go")
	if err := os.Symlink("src/app.go", link); err != nil {
		t.Skipf("symlinks are unavailable on this platform: %v", err)
	}
	git(t, f.repo, "add", "-A")
	git(t, f.repo, "commit", "-q", "-m", "symlink")
	head := git(t, f.repo, "rev-parse", "HEAD")

	// Authorize the link itself and confirm the pinned-revision read returns the
	// link target text rather than following out of the repository.
	ctx := context.Background()
	inv, err := BuildInventory(ctx, f.repo, head, []string{"link.go"})
	if err != nil {
		t.Fatalf("inventory over symlink: %v", err)
	}
	ident, err := ResolveIdentity(ctx, f.repo, "", head)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	exec := newExecutor("run-test", ident, inv, registryFor(t, ident, inv), NewObservationLog(), store, []Requirement{{ID: "r1"}})
	outcome := exec.Execute(ctx, "requirements", Call("c", ToolFileRead, map[string]any{"file_path": "link.go"}), nil, "")
	if strings.Contains(outcome.Content, "func Run()") {
		t.Fatalf("symlink read followed its target:\n%s", outcome.Content)
	}
}

func TestG2RenamedPathFailsClosedAtInventoryBuild(t *testing.T) {
	repo := newRepo(t, map[string]string{"src/old.go": "package app\n"})
	commitAll(t, repo, "initial")
	git(t, repo, "mv", "src/old.go", "src/new.go")
	head := commitAll(t, repo, "rename")

	// The old name no longer resolves at head, so declaring it as authorized must
	// fail rather than silently authorize a path that does not exist.
	if _, err := BuildInventory(context.Background(), repo, head, []string{"src/old.go"}); err == nil {
		t.Fatal("authorizing a renamed-away path must fail closed")
	}
	if _, err := BuildInventory(context.Background(), repo, head, []string{"src/new.go"}); err != nil {
		t.Fatalf("authorizing the current path must succeed: %v", err)
	}
}

func TestG2StaleRevisionReadIsMissingNotAbsentEvidence(t *testing.T) {
	repo := newRepo(t, map[string]string{"src/app.go": "package app\n"})
	head1 := commitAll(t, repo, "initial")
	git(t, repo, "rm", "-q", "src/app.go")
	head2 := commitAll(t, repo, "delete")

	ctx := context.Background()
	// The inventory was built for head1; the reader is bound to head2, where the
	// file no longer exists. The read must report missing source — never stale
	// content, and never a claim that the file was never there.
	inv, err := BuildInventory(ctx, repo, head1, []string{"src/app.go"})
	if err != nil {
		t.Fatal(err)
	}
	ident, err := ResolveIdentity(ctx, repo, "", head2)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	exec := newExecutor("run-test", ident, inv, registryFor(t, ident, inv), NewObservationLog(), store, []Requirement{{ID: "r1"}})
	outcome := exec.Execute(ctx, "requirements", Call("c", ToolFileRead, map[string]any{"file_path": "src/app.go"}), nil, "")
	if got := statusOf(t, outcome.Content); got != StatusMissing {
		t.Fatalf("read of a deleted source: status = %s, want missing\n%s", got, outcome.Content)
	}
	if strings.Contains(outcome.Content, "package app") {
		t.Fatalf("deleted source content was served:\n%s", outcome.Content)
	}
}
