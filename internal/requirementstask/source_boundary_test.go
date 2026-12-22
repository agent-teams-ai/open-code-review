// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// boundaryFixture builds one investigation context over a real two-commit
// repository. The source-boundary cases must run against git's own behaviour: a
// stub that returns the error the test expects would prove nothing about how a
// real deletion or a real failed command is classified.
func boundaryFixture(t *testing.T, files map[string]string, remove, authorized []string) *fixture {
	t.Helper()
	repo := newRepo(t, files)
	base := commitAll(t, repo, "base")
	for _, name := range remove {
		if err := os.Remove(filepath.Join(repo, filepath.FromSlash(name))); err != nil {
			t.Fatalf("remove %s: %v", name, err)
		}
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
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("finding store: %v", err)
	}
	registry := registryFor(t, ident, inv)
	obs := NewObservationLog()
	exec := newExecutor("run-boundary", ident, inv, registry, obs, store,
		[]Requirement{{ID: "r1", Text: "the service re-arms the window"}})
	return &fixture{repo: repo, head: head, ident: ident, inv: inv, exec: exec, store: store, obs: obs}
}

// TestDeletedSourceIsMissingAndBaseSideStillReads covers the legitimate absence:
// a file tracked at the base and deleted at the head has no source at the head, so
// reading it there is missing, while the base side still holds the evidence.
func TestDeletedSourceIsMissingAndBaseSideStillReads(t *testing.T) {
	f := boundaryFixture(t,
		map[string]string{"service/a.go": "package service\n\n// a\n", "service/b.go": "package service\n"},
		[]string{"service/a.go"},
		[]string{"service/a.go", "service/b.go"})

	atHead := f.call(t, ToolFileRead, map[string]any{"file_path": "service/a.go"})
	if got := statusOf(t, atHead); got != StatusMissing {
		t.Fatalf("deleted path at head = %s, want missing; body:\n%s", got, atHead)
	}
	atBase := f.call(t, ToolFileRead, map[string]any{"file_path": "service/a.go", "side": "old"})
	if got := statusOf(t, atBase); got != StatusComplete {
		t.Fatalf("deleted path at base = %s, want complete; body:\n%s", got, atBase)
	}
	if !strings.Contains(atBase, "package service") {
		t.Fatalf("base-side read lost the source: %q", atBase)
	}
}

// TestGitFailureIsExecutionFailureNotAbsence reproduces the maintainer's finding:
// the native reader wraps every failure as "not found", so a genuine git storage
// failure used to be disclosed as an absent file. The path here is still tracked
// at the head revision — the object is unreadable — so the only honest status is
// execution_failed, with the wrapped cause preserved.
func TestGitFailureIsExecutionFailureNotAbsence(t *testing.T) {
	f := boundaryFixture(t,
		map[string]string{
			"service/b.go":    "package service\n\n// the tracked source whose object we remove\n",
			"service/gone.go": "package service\n",
		},
		[]string{"service/gone.go"},
		[]string{"service/b.go", "service/gone.go"})

	// The file must still be listed at the head, or the case would be proving the
	// deletion path instead of the failure path.
	tracked := git(t, f.repo, "ls-tree", "-r", "--name-only", f.head)
	if !strings.Contains(tracked, "service/b.go") {
		t.Fatalf("fixture precondition: service/b.go is not tracked at head:\n%s", tracked)
	}

	blob := git(t, f.repo, "rev-parse", f.head+":service/b.go")
	object := filepath.Join(f.repo, ".git", "objects", blob[:2], blob[2:])
	if err := os.Remove(object); err != nil {
		t.Fatalf("remove git object for service/b.go: %v", err)
	}

	out := f.call(t, ToolFileRead, map[string]any{"file_path": "service/b.go"})
	if got := statusOf(t, out); got != StatusExecutionFailed {
		t.Fatalf("unreadable git object = %s, want execution_failed; body:\n%s", got, out)
	}
	// The reader's own wording is preserved as the cause, which is exactly why the
	// status may not be derived from it.
	if !strings.Contains(out, "not found") {
		t.Fatalf("the wrapped cause was not preserved: %q", out)
	}
	if !strings.Contains(out, "execution failure, not an absence") {
		t.Fatalf("the failure result does not distinguish itself from absence: %q", out)
	}
}

// indexOnlyFile records one path in git's index — and therefore in the commit that
// follows — without creating it on disk, because Windows cannot store a name
// containing a tab or a quote. Git still reports the exact bytes.
func indexOnlyFile(t *testing.T, repo, name, content string) {
	t.Helper()
	hash := exec.Command("git", "hash-object", "-w", "--stdin")
	hash.Dir = repo
	hash.Stdin = strings.NewReader(content)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("hash-object %q: %v", name, err)
	}
	sha := strings.TrimSpace(string(out))
	add := exec.Command("git", "-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+sha+","+name)
	add.Dir = repo
	if combined, err := add.CombinedOutput(); err != nil {
		t.Fatalf("update-index %q: %v\n%s", name, err, combined)
	}
}

// TestFileFindDoesNotDiscloseExcludedPathIdentities is the disclosure regression:
// the authorized inventory excludes the exotic names, so file_find must not return
// them in any spelling. A quoted or escaped rendering of an excluded name is still
// that name.
func TestFileFindDoesNotDiscloseExcludedPathIdentities(t *testing.T) {
	repo := newRepo(t, map[string]string{"keep.ts": "export const keep = 1\n", "notes.ts": "export {}\n"})
	// The ordinary files are staged by name first: git add -A would stage the
	// index-only entries below as deletions, since they have no working-tree file.
	git(t, repo, "add", "keep.ts", "notes.ts")
	indexOnlyFile(t, repo, "secret\tkey.ts", "export const secret = 1\n")
	indexOnlyFile(t, repo, "notes.ts.bak", "export const nearMiss = 1\n")
	git(t, repo, "-c", "core.protectNTFS=false", "commit", "-q", "-m", "exotic names")
	head := git(t, repo, "rev-parse", "HEAD")
	ctx := context.Background()
	ident, err := ResolveIdentity(ctx, repo, "", head)
	if err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	inv, invErr := BuildInventory(ctx, repo, head, []string{"keep.ts", "notes.ts"})
	if invErr != nil {
		t.Fatalf("build inventory: %v", invErr)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("finding store: %v", err)
	}
	exec := newExecutor("run-disclosure", ident, inv, registryFor(t, ident, inv), NewObservationLog(), store,
		[]Requirement{{ID: "r1", Text: "first"}})
	f := &fixture{repo: repo, head: head, ident: ident, inv: inv, exec: exec, store: store}

	out := f.call(t, ToolFileFind, map[string]any{"query_name": ".ts"})
	if got := statusOf(t, out); got != StatusComplete {
		t.Fatalf("file_find status = %s; body:\n%s", got, out)
	}
	lines := strings.Split(strings.TrimSpace(strings.SplitN(out, "\n", 2)[1]), "\n")
	seen := map[string]bool{}
	for _, line := range lines {
		seen[line] = true
	}
	if !seen["keep.ts"] || !seen["notes.ts"] {
		t.Fatalf("authorized names missing from file_find output: %q", out)
	}
	for _, forbidden := range []string{"secret", "notes.ts.bak", `\t`, `\"`} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("file_find disclosed the excluded identity %q:\n%s", forbidden, out)
		}
	}
	if _, ok := seen["secret\tkey.ts"]; ok {
		t.Fatalf("excluded tab name was returned exactly, which is the disclosure:\n%s", out)
	}
	// The path exists but is not authorized, so reading it is refused rather than
	// reported as missing.
	if got := statusOf(t, f.call(t, ToolFileRead, map[string]any{"file_path": "secret\tkey.ts"})); got != StatusUnauthorized {
		t.Fatalf("excluded path read = %s, want unauthorized", got)
	}
}
