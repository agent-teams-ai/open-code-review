// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package tool

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// indexOnlyFileTool records one path in git's index without creating it on disk.
// Windows cannot store a tab or a quote in a filename, and the whole point of this
// regression is that git reports those names, so the fixture is built through
// git's index instead of the filesystem.
func indexOnlyFileTool(t *testing.T, repo, name, content string) {
	t.Helper()
	hash := exec.Command("git", "hash-object", "-w", "--stdin")
	hash.Dir = repo
	hash.Stdin = strings.NewReader(content)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("hash-object %q: %v", name, err)
	}
	sha := strings.TrimSpace(string(out))
	// core.protectNTFS=false is what lets this host record a name Windows itself
	// cannot store; the listing under test never writes such a file.
	add := exec.Command("git", "-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+sha+","+name)
	add.Dir = repo
	if combined, err := add.CombinedOutput(); err != nil {
		t.Fatalf("update-index %q: %v\n%s", name, err, combined)
	}
}

// exoticNames are the spellings git quotes when it writes paths one per line.
func exoticNames() map[string]string {
	return map[string]string{
		"tab\tname.ts":   "export const tabbed = 1\n",
		"quote\"name.ts": "export const quoted = 1\n",
		" lead space.ts": "export const spaced = 1\n",
		"line\nbreak.ts": "export const broken = 1\n",
		"ünïcode.ts":     "export const unicode = 1\n", // allow-non-english: fixture exercises non-ASCII path identity
		"notes.ts":       "export const notes = 1\n",
		"notes.ts.bak":   "export const nearMiss = 1\n",
	}
}

func exoticRepo(t *testing.T) string {
	t.Helper()
	repo := setupTestRepo(t)
	for name, content := range exoticNames() {
		indexOnlyFileTool(t, repo, name, content)
	}
	return repo
}

// TestFileFindListsExactGitPathIdentity pins the identity the tool must report: the
// bytes git holds, never a quoted display spelling. The listing is NUL-delimited
// for exactly this reason.
func TestFileFindListsExactGitPathIdentity(t *testing.T) {
	repo := exoticRepo(t)
	finder := NewFileFind(&FileReader{RepoDir: repo, Mode: ModeWorkspace})
	out, err := finder.Execute(context.Background(), map[string]any{"query_name": ".ts"})
	if err != nil {
		t.Fatalf("file_find: %v", err)
	}
	// The result is one path per line, so a name containing a line break cannot be
	// read back unambiguously from the display; the bytes still have to be exact,
	// which is what the containment checks below assert. Requirements refuses such
	// a path in its inventory for exactly this reason.
	for name := range exoticNames() {
		if !strings.Contains(out, name) {
			t.Fatalf("file_find did not report %q exactly; output:\n%s", name, out)
		}
	}
	// A C-style escape is a different string from the path it describes, so a
	// quoted rendering here would already be a different identity.
	for _, escape := range []string{`\t`, `\"`, `\n`, `\\`} {
		if strings.Contains(out, escape) {
			t.Fatalf("file_find returned a quoted path spelling (%q):\n%s", escape, out)
		}
	}
}

// TestFileFindDoesNotDiscloseExcludedNamesInAnySpelling is the disclosure
// regression. The excluded names differ from authorized ones only by characters git
// quotes, so an implementation that filters on a quoted display name would let them
// through.
func TestFileFindDoesNotDiscloseExcludedNamesInAnySpelling(t *testing.T) {
	repo := exoticRepo(t)
	reader := &FileReader{RepoDir: repo, Mode: ModeWorkspace}
	finder := NewFileFind(reader)
	registry := NewRegistry()
	registry.Register(finder)
	registry.SetManagedContextExclusions([]string{
		"tab\tname.ts",
		"quote\"name.ts",
		" lead space.ts",
		"line\nbreak.ts",
		"ünïcode.ts", // allow-non-english: fixture exercises non-ASCII path identity
		"notes.ts.bak",
	})
	registry.Freeze()

	out, err := finder.Execute(context.Background(), map[string]any{"query_name": ".ts"})
	if err != nil {
		t.Fatalf("file_find: %v", err)
	}
	if strings.TrimSpace(out) != "notes.ts" {
		t.Fatalf("excluded names were disclosed or the authorized one was lost:\n%s", out)
	}
	for _, forbidden := range []string{"tab", "quote", "lead space", "break.ts", "nicode", "notes.ts.bak"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("file_find disclosed %q:\n%s", forbidden, out)
		}
	}
}
