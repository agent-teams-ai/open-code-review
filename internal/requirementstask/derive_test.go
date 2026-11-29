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

// derivedFixture builds a two-revision repository whose investigation was
// launched with the owner's words only: no requirement set, and an executor that
// must declare its own interpretation.
func derivedFixture(t *testing.T, baseFiles, headFiles map[string]string, authorized []string, ownerText string) *fixture {
	t.Helper()
	repo := newRepo(t, baseFiles)
	base := commitAll(t, repo, "base")
	for name, content := range headFiles {
		writeFile(t, repo, name, content)
	}
	if len(headFiles) > 0 {
		commitAll(t, repo, "head")
	}
	head := git(t, repo, "rev-parse", "HEAD")
	ctx := context.Background()
	ident, err := ResolveIdentity(ctx, repo, base, head)
	if err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	inv, err := BuildInventoryAt(ctx, repo, ident.Base, ident.Head, authorized)
	if err != nil {
		t.Fatalf("build inventory: %v", err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("finding store: %v", err)
	}
	obs := NewObservationLog()
	exec := newExecutor("run-derived", ident, inv, registryFor(t, ident, inv), obs, store, nil)
	exec.enableDerivation(ownerText)
	return &fixture{repo: repo, head: head, ident: ident, inv: inv, exec: exec, store: store, obs: obs}
}

const derivedOwnerText = "Make quota rollover reliable after a restart, and keep closed accounts refused."

func TestD1FindingAndSubmissionWaitForTheInterpretation(t *testing.T) {
	f := derivedFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, nil, []string{"src/app.go"}, derivedOwnerText)
	readResult := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	if statusOf(t, readResult) != StatusComplete {
		t.Fatalf("reading source must still be allowed before declaring: %s", readResult)
	}
	observation := observationIDFrom(t, readResult)

	blocked := f.call(t, ToolFinding, map[string]any{
		"requirement_id": "R1", "path": "src/app.go", "observation_id": observation,
		"start_line": 1, "end_line": 1, "claim": "x", "claim_kind": ClaimSatisfaction,
	})
	if statusOf(t, blocked) != StatusRejected || !strings.Contains(blocked, "declare_intent") {
		t.Fatalf("a finding before the interpretation must be refused with a pointer to declare_intent:\n%s", blocked)
	}
	if _, _, ok := f.exec.derivedIntent(); ok {
		t.Fatal("a refused finding must not freeze an interpretation")
	}
}

func TestD2OwnerStatedObligationNeedsTheOwnersVerbatimWords(t *testing.T) {
	f := derivedFixture(t, map[string]string{"src/app.go": "package app\n"}, nil, []string{"src/app.go"}, derivedOwnerText)
	cases := []struct {
		name string
		req  map[string]any
		want Status
	}{
		{"paraphrase", map[string]any{"id": "R1", "text": "windows roll over", "source": SourceOwnerStated, "basis": "rotate the quota window automatically"}, StatusRejected},
		{"too short", map[string]any{"id": "R1", "text": "windows roll over", "source": SourceOwnerStated, "basis": "rollover"}, StatusRejected},
		{"no basis", map[string]any{"id": "R1", "text": "windows roll over", "source": SourceOwnerStated}, StatusRejected},
		{"quoted", map[string]any{"id": "R1", "text": "An expired window is rolled over without operator action.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"}, StatusComplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := f.call(t, ToolIntent, map[string]any{"requirements": []any{tc.req}})
			if got := statusOf(t, out); got != tc.want {
				t.Fatalf("status = %s, want %s:\n%s", got, tc.want, out)
			}
		})
	}
}

func TestD3PreservedContractMustComeFromTheBaseRevision(t *testing.T) {
	f := derivedFixture(t,
		map[string]string{"src/app.go": "package app\n\nvar closed = true\n"},
		map[string]string{"src/app.go": "package app\n\nvar closed = false\n"},
		[]string{"src/app.go"}, derivedOwnerText)
	headSide := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	headObservation := observationIDFrom(t, headSide)
	headOnly := f.call(t, ToolIntent, map[string]any{"requirements": []any{map[string]any{
		"id": "R2", "text": "A closed account is refused.", "source": SourcePreservedContract,
		"evidence_id": headObservation,
	}}})
	if statusOf(t, headOnly) != StatusRejected || !strings.Contains(headOnly, "base revision") {
		t.Fatalf("a head-side observation must not define the preserved contract:\n%s", headOnly)
	}

	baseSide := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go", "side": "old"})
	baseObservation := observationIDFrom(t, baseSide)
	out := f.call(t, ToolIntent, map[string]any{"requirements": []any{
		map[string]any{"id": "R1", "text": "An expired window is rolled over after a restart.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
		map[string]any{"id": "R2", "text": "A closed account is still refused.", "source": SourcePreservedContract, "evidence_id": baseObservation},
	}})
	if statusOf(t, out) != StatusComplete {
		t.Fatalf("a base-side contract must be accepted:\n%s", out)
	}
	record, versions, ok := f.exec.derivedIntent()
	if !ok || !record.Derived || len(versions) != 1 {
		t.Fatalf("derived intent = %+v versions=%d ok=%v", record, len(versions), ok)
	}
	if len(record.Preserved) != 1 || record.Preserved[0] != "R2" {
		t.Fatalf("preserved contracts = %v, want [R2]", record.Preserved)
	}
	if !strings.Contains(out, "intent v1 frozen") {
		t.Fatalf("declaration must report the frozen version:\n%s", out)
	}
}

func TestD4RevisionCannotDropOrRewordAnAssessedObligation(t *testing.T) {
	f := derivedFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, nil, []string{"src/app.go"}, derivedOwnerText)
	first := f.call(t, ToolIntent, map[string]any{"requirements": []any{
		map[string]any{"id": "R1", "text": "Rollover happens without operator action.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
	}})
	if statusOf(t, first) != StatusComplete {
		t.Fatalf("first declaration:\n%s", first)
	}
	digest, _ := f.exec.intentState()

	dropped := f.call(t, ToolIntent, map[string]any{
		"revises": digest, "revision_reason": "narrowed the set",
		"requirements": []any{map[string]any{"id": "R2", "text": "A closed account is refused.", "source": SourceOwnerStated, "basis": "keep closed accounts refused"}},
	})
	if statusOf(t, dropped) != StatusRejected || !strings.Contains(dropped, "may not drop") {
		t.Fatalf("dropping an obligation must be refused:\n%s", dropped)
	}

	readResult := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	observation := observationIDFrom(t, readResult)
	finding := f.call(t, ToolFinding, map[string]any{
		"requirement_id": "R1", "path": "src/app.go", "observation_id": observation,
		"start_line": 1, "end_line": 1, "claim": "rollover is implemented at startup", "claim_kind": ClaimSatisfaction,
	})
	if statusOf(t, finding) != StatusComplete {
		t.Fatalf("finding against the declared obligation:\n%s", finding)
	}

	reworded := f.call(t, ToolIntent, map[string]any{
		"revises": digest, "revision_reason": "made it more precise",
		"requirements": []any{map[string]any{"id": "R1", "text": "Rollover happens at some point.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"}},
	})
	if statusOf(t, reworded) != StatusRejected || !strings.Contains(reworded, "may not reword") {
		t.Fatalf("rewording an assessed obligation must be refused:\n%s", reworded)
	}

	added := f.call(t, ToolIntent, map[string]any{
		"revises": digest, "revision_reason": "the owner task also requires that closed accounts stay refused",
		"requirements": []any{
			map[string]any{"id": "R1", "text": "Rollover happens without operator action.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
			map[string]any{"id": "R2", "text": "A closed account is still refused.", "source": SourceOwnerStated, "basis": "keep closed accounts refused"},
		},
	})
	if statusOf(t, added) != StatusComplete {
		t.Fatalf("adding a grounded obligation on revision must be accepted:\n%s", added)
	}
	if _, versions := f.exec.intentState(); versions != 2 {
		t.Fatalf("versions = %d, want 2", versions)
	}
}

func TestD5SuppliedIntentDoesNotOfferTheDeclarationTool(t *testing.T) {
	for _, def := range ToolDefsFor(false) {
		if def.Function.Name == ToolIntent {
			t.Fatal("a supplied-intent run must see the same tool set the frozen P3 runs saw")
		}
	}
	found := false
	for _, def := range ToolDefsFor(true) {
		if def.Function.Name == ToolIntent {
			found = true
		}
	}
	if !found {
		t.Fatal("a derived-intent run must offer declare_intent")
	}

	f := newFixture(t, map[string]string{"src/app.go": "package app\n"}, []string{"src/app.go"})
	out := f.call(t, ToolIntent, map[string]any{"requirements": []any{map[string]any{"id": "R9", "text": "x", "source": SourceOwnerStated, "basis": "whatever the owner said"}}})
	if statusOf(t, out) != StatusRejected || !strings.Contains(out, "supplied requirement set") {
		t.Fatalf("declaration must be refused when the caller supplied the set:\n%s", out)
	}
}

// TestD6DerivedRunEndToEnd exercises the whole path through the real loop: no
// requirement set, a declaration, a finding against it, and a completed result
// whose intent record names what the run actually decided to assess.
func TestD6DerivedRunEndToEnd(t *testing.T) {
	f := derivedFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, nil, []string{"src/app.go"}, derivedOwnerText)
	isolateHome(t)
	history := newTestSession(t, f.repo)
	transport := NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": "src/app.go"})), nil
		case 1:
			return ToolCallResponse(Call("intent", ToolIntent, map[string]any{"requirements": []any{
				map[string]any{"id": "R1", "text": "Rollover happens without operator action.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
				map[string]any{"id": "R2", "text": "A closed account is refused.", "source": SourceOwnerStated, "basis": "keep closed accounts refused"},
			}})), nil
		case 2:
			observation, endLine := newestObservation(req.Messages)
			return ToolCallResponse(Call("finding", ToolFinding, map[string]any{
				"requirement_id": "R1", "path": "src/app.go", "observation_id": observation,
				"start_line": 1, "end_line": endLine, "claim": "Run is declared", "claim_kind": ClaimSatisfaction,
			})), nil
		default:
			return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "R1 is supported; R2 was not examined"})), nil
		}
	})
	result, err := Run(context.Background(), Request{
		RepoDir: f.repo, Base: f.ident.Base, Head: f.head, OwnerText: derivedOwnerText,
		AuthorizedFiles: []string{"src/app.go"}, MaxRequests: 6, Store: f.store,
		Client: transport, Model: "spike-offline", Session: history,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != ResultStatusCompleted {
		t.Fatalf("status = %s, stop = %s, errors = %v", result.Status, result.StopCause, result.Errors)
	}
	if !result.Intent.Derived || len(result.Intent.Versions) != 1 {
		t.Fatalf("intent = %+v, want one derived version", result.Intent)
	}
	if len(result.Intent.Mandatory) != 2 {
		t.Fatalf("mandatory = %v, want R1 and R2", result.Intent.Mandatory)
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings = %d, want 1 (rejected: %v)", len(result.Findings), result.Rejected)
	}
	statuses := map[string]string{}
	for _, status := range result.Requirements {
		statuses[status.ID] = status.Status
	}
	if statuses["R1"] != StatusSupported || statuses["R2"] != StatusUnassessed {
		t.Fatalf("statuses = %v, want R1 supported and R2 unassessed", statuses)
	}
}

// TestD7RunWithoutADeclarationStopsWithItsOwnCause proves a run that never states
// what it is assessing is not reported as a budget stop.
func TestD7RunWithoutADeclarationStopsWithItsOwnCause(t *testing.T) {
	f := derivedFixture(t, map[string]string{"src/app.go": "package app\n"}, nil, []string{"src/app.go"}, derivedOwnerText)
	isolateHome(t)
	history := newTestSession(t, f.repo)
	transport := NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		return ToolCallResponse(Call("result", ToolResult, map[string]any{"summary": "done"})), nil
	})
	result, _ := Run(context.Background(), Request{
		RepoDir: f.repo, Base: f.ident.Base, Head: f.head, OwnerText: derivedOwnerText,
		AuthorizedFiles: []string{"src/app.go"}, MaxRequests: 3, Store: f.store,
		Client: transport, Model: "spike-offline", Session: history,
	})
	if result.StopCause != StopCauseNoIntent {
		t.Fatalf("stop cause = %s, want %s (status %s)", result.StopCause, StopCauseNoIntent, result.Status)
	}
	if len(result.Findings) != 0 {
		t.Fatalf("findings = %d, want 0", len(result.Findings))
	}
}
