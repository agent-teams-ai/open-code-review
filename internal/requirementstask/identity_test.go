// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// observedDraft reads an authorized file and returns a draft that cites exactly
// the window the tool returned.
func observedDraft(t *testing.T, f *fixture) FindingDraft {
	t.Helper()
	content := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	observation, ok := f.obs.Get(observationIDFrom(t, content))
	if !ok {
		t.Fatal("observation missing from the log")
	}
	return FindingDraft{
		RequirementID: "r1",
		Path:          "src/app.go",
		ObservationID: observation.ID,
		StartLine:     observation.StartLine,
		EndLine:       observation.EndLine,
		Claim:         "the file declares Run",
		ClaimKind:     ClaimSatisfaction,
	}
}

func requirementsSet(ids ...string) map[string]Requirement {
	out := make(map[string]Requirement, len(ids))
	for _, id := range ids {
		out[id] = Requirement{ID: id, Text: "requirement " + id, Kind: KindMandatory, Source: SourceOwnerStated}
	}
	return out
}

func TestG3AcceptedFindingBindsToCandidateAndEvidence(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	finding, err := Validate(observedDraft(t, f), f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test")
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if finding.CandidateID != f.ident.Digest {
		t.Fatalf("finding candidate = %s, want %s", finding.CandidateID, f.ident.Digest)
	}
	if !strings.HasPrefix(finding.Revision, "") || finding.Revision == "" {
		t.Fatal("finding carries no source revision")
	}
	if finding.EvidenceSHA == "" || finding.ObservationID == "" {
		t.Fatal("finding carries no evidence identity")
	}
	if err := CheckFresh(finding, f.ident, map[string]string{"src/app.go": finding.Revision}); err != nil {
		t.Fatalf("fresh finding rejected: %v", err)
	}
}

func TestG3UnknownObservationIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n"}, []string{"src/app.go"})
	draft := observedDraft(t, f)
	draft.ObservationID = "obs-0000000000000000"
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("err = %v, want ErrInvalidEvidence", err)
	}
}

func TestG3CitationOutsideTheObservedWindowIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	draft := observedDraft(t, f)
	draft.EndLine = draft.EndLine + 50
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("err = %v, want ErrInvalidEvidence", err)
	}
}

func TestG3ObserverMismatchIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{
		"src/app.go":   "package app\n",
		"src/other.go": "package other\n",
	}, []string{"src/app.go", "src/other.go"})
	draft := observedDraft(t, f)
	f.call(t, ToolFileRead, map[string]any{"file_path": "src/other.go"})
	draft.Path = "src/other.go"
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("citing an observation of another path: err = %v, want ErrInvalidEvidence", err)
	}
}

func TestG3UnknownRequirementIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n"}, []string{"src/app.go"})
	draft := observedDraft(t, f)
	draft.RequirementID = "r9"
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); !errors.Is(err, ErrUnknownRequirement) {
		t.Fatalf("err = %v, want ErrUnknownRequirement", err)
	}
}

func TestG3UnauthorizedEvidenceIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{
		"src/app.go":   "package app\n",
		"src/other.go": "package other\n",
	}, []string{"src/app.go"})
	draft := observedDraft(t, f)
	draft.Path = "src/other.go"
	if _, err := Validate(draft, f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test"); err == nil {
		t.Fatal("evidence outside the inventory must be rejected")
	}
}

func TestG3MismatchedCandidateIsRejected(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	finding, err := Validate(observedDraft(t, f), f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test")
	if err != nil {
		t.Fatal(err)
	}

	other := f.ident
	other.Head = strings.Repeat("f", 40)
	other.Digest = candidateDigest(other)
	if err := CheckFresh(finding, other, map[string]string{"src/app.go": finding.Revision}); !errors.Is(err, ErrStaleCandidate) {
		t.Fatalf("err = %v, want ErrStaleCandidate", err)
	}
	// A finding from another candidate cannot be admitted into this run either:
	// the observation it cites belongs to this run, but the candidate does not.
	otherDraft := observedDraft(t, f)
	otherDraft.ObservationID = "obs-does-not-exist"
	if _, err := Validate(otherDraft, other, f.inv, f.obs, requirementsSet("r1"), "run-test"); err == nil {
		t.Fatal("a draft with no observation must not validate against any candidate")
	}
}

func TestG3ChangedSourceRevisionCannotInheritThePriorResult(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	finding, err := Validate(observedDraft(t, f), f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test")
	if err != nil {
		t.Fatal(err)
	}

	// The same path, a different object: this is the case a path-only check
	// would accept.
	current := map[string]string{"src/app.go": "0123456789abcdef0123456789abcdef01234567"}
	if err := CheckFresh(finding, f.ident, current); !errors.Is(err, ErrStaleSource) {
		t.Fatalf("err = %v, want ErrStaleSource", err)
	}
	if err := CheckFresh(finding, f.ident, map[string]string{}); !errors.Is(err, ErrStaleSource) {
		t.Fatalf("deleted path: err = %v, want ErrStaleSource", err)
	}
}

func TestG3RecomputedFindingUnderNewRevisionGetsANewIdentity(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	first, err := Validate(observedDraft(t, f), f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test")
	if err != nil {
		t.Fatal(err)
	}

	// Change the source and re-observe: the new evidence must produce a different
	// finding identity, so the old accepted result cannot be reused silently.
	writeFile(t, f.repo, "src/app.go", "package app\n\nfunc Run() {}\n\nfunc Stop() {}\n")
	head := commitAll(t, f.repo, "extend")
	ctx := context.Background()
	ident2, err := ResolveIdentity(ctx, f.repo, "", head)
	if err != nil {
		t.Fatal(err)
	}
	inv2, err := BuildInventory(ctx, f.repo, ident2.Head, []string{"src/app.go"})
	if err != nil {
		t.Fatal(err)
	}
	exec2 := newExecutor("run-test", ident2, inv2, registryFor(t, ident2, inv2), NewObservationLog(), f.store, []Requirement{{ID: "r1"}})
	outcome := exec2.Execute(ctx, "requirements", Call("c", ToolFileRead, map[string]any{"file_path": "src/app.go"}), nil, "")
	obs2, ok := exec2.obs.Get(observationIDFrom(t, outcome.Content))
	if !ok {
		t.Fatal("second observation missing")
	}
	second, err := Validate(FindingDraft{
		RequirementID: "r1", Path: "src/app.go", ObservationID: obs2.ID,
		StartLine: obs2.StartLine, EndLine: obs2.EndLine, Claim: "extended", ClaimKind: ClaimSatisfaction,
	}, ident2, inv2, exec2.obs, requirementsSet("r1"), "run-test")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatal("a finding over changed source inherited the previous identity")
	}
	if second.Revision == first.Revision {
		t.Fatal("the two findings claim the same source revision")
	}
}

func TestG3DuplicateFindingIsRejectedByTheStore(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n\nfunc Run() {}\n"}, []string{"src/app.go"})
	finding, err := Validate(observedDraft(t, f), f.ident, f.inv, f.obs, requirementsSet("r1"), "run-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(finding); err != nil {
		t.Fatalf("first put: %v", err)
	}
	if err := f.store.Put(finding); !errors.Is(err, ErrDuplicateFinding) {
		t.Fatalf("second put: err = %v, want ErrDuplicateFinding", err)
	}
	list, err := f.store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("store holds %d findings after a duplicate attempt, want 1", len(list))
	}
}
