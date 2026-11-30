// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/tool"
)

// TestConcurrentRequestAdmission checks the admission counter under contention:
// exactly the admitted total may reach the transport, and the reserved final slot
// survives a burst of investigation requests.
func TestConcurrentRequestAdmission(t *testing.T) {
	var served atomic.Int64
	inner := NewScriptedTransport(func(int, llm.ChatRequest) (*llm.ChatResponse, error) {
		served.Add(1)
		return TextResponse("ok"), nil
	})
	client := &budgetClient{inner: inner, max: 9}
	investigation := func() llm.ChatRequest {
		return llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("user", "investigate")}}
	}

	var admitted, refused atomic.Int64
	var wait sync.WaitGroup
	for index := 0; index < 64; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := client.CompletionsWithCtx(context.Background(), investigation()); err != nil {
				refused.Add(1)
				return
			}
			admitted.Add(1)
		}()
	}
	wait.Wait()

	// max 9 with one reserved slot means 8 investigation requests are admitted.
	if admitted.Load() != 8 || refused.Load() != 56 || served.Load() != 8 {
		t.Fatalf("admitted=%d refused=%d served=%d", admitted.Load(), refused.Load(), served.Load())
	}
	if client.Used() != 8 || client.Attempts() != 64 {
		t.Fatalf("used=%d attempts=%d", client.Used(), client.Attempts())
	}
	// The reserved slot is still available for the final submission.
	final := llm.ChatRequest{Messages: []llm.Message{llm.NewTextMessage("user", gracePrompt)}, Tools: []llm.ToolDef{ResultToolDef()}}
	if _, err := client.CompletionsWithCtx(context.Background(), final); err != nil {
		t.Fatalf("reserved final slot was consumed by investigation: %v", err)
	}
	if client.Used() != 9 {
		t.Fatalf("used=%d after final submission", client.Used())
	}
}

// concurrentFixture returns an executor over several authorized files with one
// requirement per file.
func concurrentFixture(t *testing.T, files int) (*Executor, *ObservationLog, *FindingStore, string, string) {
	t.Helper()
	content := make(map[string]string, files)
	authorized := make([]string, 0, files)
	requirements := make([]Requirement, 0, files)
	for index := 0; index < files; index++ {
		name := fmt.Sprintf("svc/file_%02d.go", index)
		content[name] = fmt.Sprintf("package svc\n\nconst Value%02d = %d\n", index, index)
		authorized = append(authorized, name)
		requirements = append(requirements, Requirement{ID: fmt.Sprintf("r%02d", index), Text: fmt.Sprintf("requirement %d", index)})
	}
	content["svc/secret.go"] = "package svc\n\nconst Hidden = \"OUT_OF_SCOPE_BODY\"\n"

	repo := newRepo(t, content)
	head := commitAll(t, repo, "initial")
	ctx := context.Background()
	ident, err := ResolveIdentity(ctx, repo, "", head)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	inv, err := BuildInventoryAt(ctx, repo, "", head, authorized)
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	registry, err := buildRegistry(ident, inv, nil)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	obs := NewObservationLog()
	return newExecutor("run-test", ident, inv, registry, obs, store, requirements), obs, store, head, repo
}

func TestConcurrentFindingAcceptance(t *testing.T) {
	const files = 8
	exec, obs, store, _, _ := concurrentFixture(t, files)
	ctx := context.Background()

	// Observations are produced by real reads, not fabricated ids.
	ids := make([]string, files)
	for index := 0; index < files; index++ {
		path := fmt.Sprintf("svc/file_%02d.go", index)
		out := exec.Execute(ctx, "requirements", Call("read", ToolFileRead, map[string]any{"file_path": path}), nil, "")
		ids[index] = observationIDFrom(t, out.Content)
	}

	var accepted, rejected atomic.Int64
	var wait sync.WaitGroup
	for index := 0; index < files; index++ {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			outcome := exec.Execute(ctx, "requirements", Call("finding", ToolFinding, map[string]any{
				"requirement_id": fmt.Sprintf("r%02d", index),
				"path":           fmt.Sprintf("svc/file_%02d.go", index),
				"observation_id": ids[index],
				"start_line":     1,
				"end_line":       3,
				"claim":          "concurrent acceptance", "claim_kind": ClaimSatisfaction,
			}), nil, "")
			if statusOf(t, outcome.Content) == StatusComplete {
				accepted.Add(1)
				return
			}
			rejected.Add(1)
		}()
	}
	wait.Wait()

	findings, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if accepted.Load() != files || rejected.Load() != 0 || len(findings) != files {
		t.Fatalf("accepted=%d rejected=%d stored=%d", accepted.Load(), rejected.Load(), len(findings))
	}
	if obs.Len() != files {
		t.Fatalf("observations=%d", obs.Len())
	}
	exec.finalize()
	for _, status := range exec.requirementStatuses() {
		if status.Status != StatusSupported {
			t.Fatalf("requirement %s status %q after concurrent acceptance", status.ID, status.Status)
		}
	}
}

func TestConcurrentDuplicateSubmissionStoresOnce(t *testing.T) {
	exec, _, store, _, _ := concurrentFixture(t, 1)
	ctx := context.Background()
	out := exec.Execute(ctx, "requirements", Call("read", ToolFileRead, map[string]any{"file_path": "svc/file_00.go"}), nil, "")
	observation := observationIDFrom(t, out.Content)

	var accepted, rejected atomic.Int64
	var wait sync.WaitGroup
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			outcome := exec.Execute(ctx, "requirements", Call("finding", ToolFinding, map[string]any{
				"requirement_id": "r00",
				"path":           "svc/file_00.go",
				"observation_id": observation,
				"start_line":     1,
				"end_line":       3,
				"claim":          "the same finding submitted concurrently", "claim_kind": ClaimSatisfaction,
			}), nil, "")
			if statusOf(t, outcome.Content) == StatusComplete {
				accepted.Add(1)
				return
			}
			rejected.Add(1)
		}()
	}
	wait.Wait()

	findings, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(findings) != 1 || accepted.Load() != 1 || rejected.Load() != 7 {
		t.Fatalf("stored=%d accepted=%d rejected=%d", len(findings), accepted.Load(), rejected.Load())
	}
}

func TestConcurrentObservationLog(t *testing.T) {
	log := NewObservationLog()
	var wait sync.WaitGroup
	for index := 0; index < 64; index++ {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			path := fmt.Sprintf("svc/f%d.go", index%8)
			side := "new"
			if index%2 == 0 {
				side = "old"
			}
			log.RecordAt(side, "commit", path, fmt.Sprintf("blob%d", index%4), 1, 10, fmt.Sprintf("content-%d", index))
		}()
	}
	wait.Wait()
	// 8 paths x 2 sides x content taken from index permutations: the exact
	// identity is content-derived, so the count must match distinct combinations.
	seen := map[string]bool{}
	for index := 0; index < 64; index++ {
		path := fmt.Sprintf("svc/f%d.go", index%8)
		side := "new"
		if index%2 == 0 {
			side = "old"
		}
		seen[fmt.Sprintf("%s|%s|blob%d|content-%d", side, path, index%4, index)] = true
	}
	if log.Len() != len(seen) {
		t.Fatalf("observation log holds %d entries, want %d", log.Len(), len(seen))
	}
}

func TestConcurrentScopedReads(t *testing.T) {
	exec, _, _, _, _ := concurrentFixture(t, 8)
	ctx := context.Background()
	cases := []struct {
		path string
		want Status
	}{
		{"svc/file_00.go", StatusComplete},
		{"svc/file_01.go", StatusComplete},
		{"svc/file_02.go", StatusComplete},
		{"svc/file_03.go", StatusComplete},
		{"svc/secret.go", StatusUnauthorized},
		{"svc/missing.go", StatusUnauthorized},
		{"../escape.go", StatusUnauthorized},
		{"svc/.env", StatusExcluded},
	}
	var wait sync.WaitGroup
	for repeat := 0; repeat < 4; repeat++ {
		for _, fixture := range cases {
			fixture := fixture
			wait.Add(1)
			go func() {
				defer wait.Done()
				outcome := exec.Execute(ctx, "requirements", Call("read", ToolFileRead, map[string]any{"file_path": fixture.path}), nil, "")
				if got := statusOf(t, outcome.Content); got != fixture.want {
					t.Errorf("path %q status = %s, want %s", fixture.path, got, fixture.want)
				}
				if strings.Contains(outcome.Content, "OUT_OF_SCOPE_BODY") {
					t.Errorf("path %q leaked out-of-scope content", fixture.path)
				}
			}()
		}
	}
	wait.Wait()
}

func TestConcurrentSearchIsScoped(t *testing.T) {
	exec, _, _, _, _ := concurrentFixture(t, 8)
	ctx := context.Background()
	var wait sync.WaitGroup
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			outcome := exec.Execute(ctx, "requirements", Call("search", ToolCodeSearch, map[string]any{"search_text": "Value"}), nil, "")
			if status := statusOf(t, outcome.Content); status != StatusComplete {
				t.Errorf("search status = %s", status)
			}
			if strings.Contains(outcome.Content, "secret.go") || strings.Contains(outcome.Content, "OUT_OF_SCOPE_BODY") {
				t.Errorf("search disclosed an out-of-scope path:\n%s", outcome.Content)
			}
		}()
	}
	wait.Wait()
}

// TestFindingStoreRejectsDuplicateIdentity keeps the store's own guard honest
// independently of the executor's requirement bookkeeping.
func TestFindingStoreRejectsDuplicateIdentity(t *testing.T) {
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	finding := Finding{ID: "find-test", CandidateID: "cand", RequirementID: "r1", Path: "a.go", Revision: "blob", Side: "new"}
	if err := store.Put(finding); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(finding); !errors.Is(err, ErrDuplicateFinding) {
		t.Fatalf("second put = %v, want ErrDuplicateFinding", err)
	}
}

var _ = tool.FileRead
