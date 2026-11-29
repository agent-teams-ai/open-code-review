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

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

// isolateHome redirects the session writer away from the developer's real home so
// a test cannot append to (or read) real session history.
func isolateHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=spike", "GIT_AUTHOR_EMAIL=spike@example.invalid",
		"GIT_COMMITTER_NAME=spike", "GIT_COMMITTER_EMAIL=spike@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo creates a real git repository so every identity assertion runs against
// git's own object ids rather than a stub.
func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func commitAll(t *testing.T, dir, message string) string {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", message)
	return git(t, dir, "rev-parse", "HEAD")
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture is one isolated investigation context over a real repository.
type fixture struct {
	repo  string
	head  string
	ident Identity
	inv   *Inventory
	exec  *Executor
	store *FindingStore
	obs   *ObservationLog
}

func newFixture(t *testing.T, files map[string]string, authorized []string) *fixture {
	t.Helper()
	repo := newRepo(t, files)
	head := commitAll(t, repo, "initial")
	ctx := context.Background()
	ident, err := ResolveIdentity(ctx, repo, "", head)
	if err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	inv, err := BuildInventory(ctx, repo, ident.Head, authorized)
	if err != nil {
		t.Fatalf("build inventory: %v", err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("finding store: %v", err)
	}
	registry := registryFor(t, ident, inv)
	obs := NewObservationLog()
	exec := newExecutor("run-test", ident, inv, registry, obs, store, []Requirement{{ID: "r1", Text: "first"}, {ID: "r2", Text: "second"}})
	return &fixture{repo: repo, head: head, ident: ident, inv: inv, exec: exec, store: store, obs: obs}
}

// registryFor builds the native provider registry for a fixture, failing the test
// rather than returning a partially configured scope.
func registryFor(t *testing.T, ident Identity, inv *Inventory) *tool.Registry {
	t.Helper()
	registry, err := buildRegistry(ident, inv, nil)
	if err != nil {
		t.Fatalf("build registry: %v", err)
	}
	return registry
}

// call runs one tool through the executor and returns its admitted content.
func (f *fixture) call(t *testing.T, name string, args map[string]any) string {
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

func statusOf(t *testing.T, content string) Status {
	t.Helper()
	first, _, _ := strings.Cut(content, "\n")
	if !strings.HasPrefix(first, "STATUS: ") {
		t.Fatalf("result does not start with a status line: %q", first)
	}
	return Status(strings.TrimPrefix(first, "STATUS: "))
}

func observationIDFrom(t *testing.T, content string) string {
	t.Helper()
	for _, line := range strings.Split(content, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "OBSERVATION: ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "OBSERVATION: "))
		}
	}
	t.Fatalf("no observation id in result:\n%s", content)
	return ""
}

func newTestSession(t *testing.T, repo string) *session.SessionHistory {
	t.Helper()
	history := session.New(repo, "", "spike-offline", session.SessionOptions{ReviewMode: session.ReviewModeCommit})
	// Finalize closes the JSONL writer; without it Windows refuses to remove the
	// temporary home directory while the handle is still open.
	t.Cleanup(func() { _ = history.Finalize() })
	return history
}

// mainTaskRequests returns the number of main-task records the real session
// recorded, which is the loop's own account of what it dispatched.
func mainTaskRequests(history *session.SessionHistory) int {
	total := 0
	for _, fileSession := range history.FileSessions {
		total += len(fileSession.TaskRecords[session.MainTask])
	}
	return total
}

func toolMessages(messages []llm.Message) []string {
	var out []string
	for _, msg := range messages {
		if msg.Role == "tool" {
			text, _ := msg.Content.(string)
			out = append(out, text)
		}
	}
	return out
}
