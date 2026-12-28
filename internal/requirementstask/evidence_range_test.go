// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// Finding 4: a requested range is not an observed range. The citable window is
// the lines the tool actually rendered, even when the model asks for more.
func TestObservationRangeIsWhatWasDisplayed(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	content := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go", "start_line": 1, "end_line": 100})
	observation, ok := f.obs.Get(observationIDFrom(t, content))
	if !ok {
		t.Fatal("no observation recorded")
	}
	shown := parseShownRange(content, 0)
	if observation.StartLine != 1 || observation.EndLine != shown || shown >= 100 {
		t.Fatalf("observed %d-%d, provider displayed 1-%d after a request for 1-100", observation.StartLine, observation.EndLine, shown)
	}
	if observation.EndLine > 4 {
		t.Fatalf("observed end = %d, beyond the file's rendered lines", observation.EndLine)
	}
}

func TestCitationOutsideTheDisplayedWindowIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	draft := observedDraft(t, f)
	draft.StartLine, draft.EndLine = 50, 51
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("a citation past the displayed window: err = %v, want ErrInvalidEvidence", err)
	}
	draft.StartLine, draft.EndLine = 2, 3
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); err != nil {
		t.Fatalf("a citation inside the displayed window was refused: %v", err)
	}
}

// A result truncated by the admission envelope must not extend the citable range
// past the text the model received.
func TestAdmissionTruncationShrinksTheCitableWindow(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 400; i++ {
		sb.WriteString("a line of ordinary Go source that fills the tool result budget\n")
	}
	f := newFixture(t, map[string]string{"src/app.go": sb.String()}, []string{"src/app.go"})
	content := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	if !strings.HasPrefix(content, "STATUS: truncated") {
		t.Fatalf("expected the admission envelope to truncate, got %q", content[:min(40, len(content))])
	}
	observation, ok := f.obs.Get(observationIDFrom(t, content))
	if !ok {
		t.Fatal("a truncated read must still record the window it did show")
	}
	visible := strings.Count(strings.SplitN(content, "\n[TRUNCATED:", 2)[0], "\n")
	if observation.EndLine > visible {
		t.Fatalf("observed end %d exceeds the %d visible lines", observation.EndLine, visible)
	}
	// The line the truncation cut into is the first one past the window.
	draft := observedDraft(t, f)
	draft.StartLine, draft.EndLine = observation.EndLine+1, observation.EndLine+1
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("citing the cut line: err = %v, want ErrInvalidEvidence", err)
	}
}

// Finding 5: a tracked name with a leading space keeps its identity. Trimming it
// would authorize a different file than the one that exists.
func TestLeadingSpaceFilenameKeepsItsIdentity(t *testing.T) {
	f := newFixture(t, map[string]string{" hidden.ts": "export const hidden = 1;\n"}, []string{" hidden.ts"})
	if got := f.inv.Files(); len(got) != 1 || got[0] != " hidden.ts" {
		t.Fatalf("inventory = %q", got)
	}
	if status, ok := f.inv.Allows(" hidden.ts"); !ok || status != StatusComplete {
		t.Fatalf("the exact name must be authorized: %s", status)
	}
	if _, ok := f.inv.Allows("hidden.ts"); ok {
		t.Fatal("the trimmed name must not resolve to the space-prefixed file")
	}
	content := f.call(t, ToolFileRead, map[string]any{"file_path": " hidden.ts"})
	if !strings.HasPrefix(content, "STATUS: complete") {
		t.Fatalf("reading the exact name failed: %q", content[:min(60, len(content))])
	}
}

func TestTabAndUnicodeFilenamesKeepTheirIdentity(t *testing.T) {
	names := []string{"café/ünïcode.ts", "  leading.ts"} // allow-non-english: Unicode path-identity fixture
	if runtime.GOOS != "windows" {
		// Windows forbids a tab in a file name; the parser itself is covered by
		// the NUL-delimited path listing on platforms that allow it.
		names = append(names, "dir\tname.ts")
	}
	files := map[string]string{}
	for _, name := range names {
		files[name] = "export const value = 1;\n"
	}
	f := newFixture(t, files, names)
	for _, name := range names {
		if _, ok := f.inv.Allows(name); !ok {
			t.Fatalf("%q is not addressable", name)
		}
	}
}

// A newline in a tracked name cannot be represented in the line-oriented tool
// output, so the inventory fails closed instead of disclosing a mis-addressed file.
func TestNewlineFilenameFailsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows forbids control characters in file names")
	}
	dir := newRepo(t, map[string]string{"src/app.go": "package app\n"})
	name := "src/weird\nname.go"
	writeFile(t, dir, name, "package weird\n")
	head := commitAll(t, dir, "add a newline path")
	_, err := BuildInventory(context.Background(), dir, head, []string{name})
	if err == nil {
		t.Fatal("a path that cannot be addressed exactly must fail closed")
	}
}

// Finding 7: cancellation is not absence.
func TestCancelledReadIsNotMissingSource(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n"}, []string{"src/app.go"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	content := f.callCtx(ctx, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	if strings.HasPrefix(content, "STATUS: missing") {
		t.Fatalf("cancellation was reported as absence:\n%s", content)
	}
	if !strings.HasPrefix(content, "STATUS: cancelled") {
		t.Fatalf("status = %q, want cancelled", content[:min(40, len(content))])
	}
}

// callCtx runs one tool through the executor under a caller-supplied context.
func (f *fixture) callCtx(ctx context.Context, name string, args map[string]any) string {
	outcome := f.exec.Execute(ctx, "requirements", Call("c1", name, args), nil, "")
	return outcome.Content
}

func TestTypedFailuresClassifyBeforeTextMatching(t *testing.T) {
	if got := classifyError(context.Canceled); got != StatusCancelled {
		t.Fatalf("context.Canceled = %s", got)
	}
	if got := classifyError(context.DeadlineExceeded); got != StatusTimeout {
		t.Fatalf("context.DeadlineExceeded = %s", got)
	}
	if got := classifyError(&exec.ExitError{}); got != StatusExecutionFailed {
		t.Fatalf("exec.ExitError = %s", got)
	}
	// The native reader wraps a cancelled read in its own "not found" wording.
	if got := classifyError(errors.New("file \"a.go\" not found: context canceled")); got != StatusCancelled {
		t.Fatalf("wrapped cancellation = %s", got)
	}
	// A genuine absence is a typed filesystem cause. The same words without one
	// are not absence: the native reader labels every failure "not found", so
	// text alone would report a broken git command as an absent file.
	if got := classifyError(fmt.Errorf("file %q not found: %w", "a.go", fs.ErrNotExist)); got != StatusMissing {
		t.Fatalf("typed absence = %s", got)
	}
	if got := classifyError(errors.New(`file "a.go" not found: no such file or directory`)); got == StatusMissing {
		t.Fatalf("absence wording without a typed cause was accepted as absence")
	}
}
