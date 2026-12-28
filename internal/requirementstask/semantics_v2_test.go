// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// executorFor builds an executor over a requirement set without a repository.
// These tests are about status derivation, so they feed accepted findings
// directly and never pretend a source was read.
func executorFor(runID string, reqs ...Requirement) *Executor {
	return newExecutor(runID, Identity{Digest: "cand-x"}, &Inventory{}, nil, nil, nil, reqs)
}

func statusByID(t *testing.T, e *Executor, id string) RequirementStatus {
	t.Helper()
	e.finalize()
	for _, status := range e.requirementStatuses() {
		if status.ID == id {
			return status
		}
	}
	t.Fatalf("requirement %s missing from the result", id)
	return RequirementStatus{}
}

func accept(e *Executor, id, kind, findingID string) {
	e.reqs[id].assess(Finding{ID: findingID, RequirementID: id, ClaimKind: kind})
}

// Finding 2.1: a final explicit insufficient declaration must not be overridden
// by an earlier satisfaction finding, and the earlier finding must survive.
func TestFinalInsufficiencyOverridesEarlierSatisfaction(t *testing.T) {
	e := executorFor("run-a", Requirement{ID: "R1", Text: "window rolls over"})
	accept(e, "R1", ClaimSatisfaction, "find-early")
	e.insufficient["R1"] = "the sweep is present but its trigger is not established"

	status := statusByID(t, e, "R1")
	if status.Status != StatusInsufficient {
		t.Fatalf("status = %s, want %s", status.Status, StatusInsufficient)
	}
	if status.Resolved {
		t.Fatal("an insufficient requirement must not read as resolved")
	}
	if len(status.Findings) != 1 || status.Findings[0] != "find-early" {
		t.Fatalf("the earlier accepted finding was dropped: %v", status.Findings)
	}
	if status.Reason == "" {
		t.Fatal("the declared reason was dropped")
	}
}

// A demonstrated violation is a fact about observed behaviour; a later "I could
// not establish this" is a statement about proof and cannot erase it.
func TestFinalInsufficiencyDoesNotEraseAViolation(t *testing.T) {
	e := executorFor("run-a", Requirement{ID: "R1", Text: "window rolls over"})
	accept(e, "R1", ClaimViolation, "find-violation")
	e.insufficient["R1"] = "not sure about the timer path"

	status := statusByID(t, e, "R1")
	if status.Status != StatusViolated {
		t.Fatalf("status = %s, want %s", status.Status, StatusViolated)
	}
	if len(status.Findings) != 1 {
		t.Fatalf("findings = %v", status.Findings)
	}
}

// Several observations of different polarity on one obligation are two facts.
// Violation wins, and both records stay visible.
func TestContradictoryPolarityKeepsBothFindings(t *testing.T) {
	e := executorFor("run-a", Requirement{ID: "R1", Text: "window rolls over"})
	accept(e, "R1", ClaimSatisfaction, "find-a")
	accept(e, "R1", ClaimViolation, "find-b")
	accept(e, "R1", ClaimSatisfaction, "find-c")

	status := statusByID(t, e, "R1")
	if status.Status != StatusViolated {
		t.Fatalf("status = %s, want %s", status.Status, StatusViolated)
	}
	if len(status.Findings) != 3 {
		t.Fatalf("findings = %v, want all three", status.Findings)
	}
}

// A declaration about a clause that was never examined is still the run's own
// conclusion: examined-nothing must not read as unassessed once it is declared.
func TestDeclarationOnAnUnexaminedClauseIsInsufficient(t *testing.T) {
	e := executorFor("run-a",
		Requirement{ID: "R1", Text: "window rolls over"},
		Requirement{ID: "R1.1", Text: "before serving", ClauseOf: "R1"},
	)
	e.insufficient["R1.1"] = "startup wiring is not in the authorized inventory"

	clause := statusByID(t, e, "R1.1")
	if clause.Status != StatusInsufficient {
		t.Fatalf("clause = %s, want %s", clause.Status, StatusInsufficient)
	}
	parent := statusByID(t, e, "R1")
	if parent.Status != StatusInsufficient {
		t.Fatalf("parent = %s, want %s", parent.Status, StatusInsufficient)
	}
}

// Finding 2.2: an accepted violation aimed at the parent is not erased by
// satisfied children, and the parent's own evidence is retained.
func TestParentViolationSurvivesSatisfiedChildren(t *testing.T) {
	e := executorFor("run-a",
		Requirement{ID: "R1", Text: "window rolls over"},
		Requirement{ID: "R1.1", Text: "before serving", ClauseOf: "R1"},
		Requirement{ID: "R1.2", Text: "exhausted becomes admissible", ClauseOf: "R1"},
	)
	accept(e, "R1", ClaimViolation, "find-parent")
	accept(e, "R1.1", ClaimSatisfaction, "find-c1")
	accept(e, "R1.2", ClaimSatisfaction, "find-c2")

	parent := statusByID(t, e, "R1")
	if parent.Status != StatusViolated {
		t.Fatalf("parent = %s, want %s", parent.Status, StatusViolated)
	}
	if len(parent.Findings) != 1 || parent.Findings[0] != "find-parent" {
		t.Fatalf("parent evidence = %v", parent.Findings)
	}
	if c1 := statusByID(t, e, "R1.1"); c1.Status != StatusSupported {
		t.Fatalf("clause R1.1 = %s, want supported", c1.Status)
	}
}

func TestParentAggregatesMixedClausesWithoutHidingThem(t *testing.T) {
	cases := []struct {
		name    string
		child2  string
		status2 string
		want    string
	}{
		{name: "violated child", child2: "clause", status2: StatusViolated, want: StatusViolated},
		{name: "unresolved child", child2: "clause", status2: StatusUnassessed, want: StatusUnassessed},
		{name: "insufficient child", child2: "clause", status2: StatusInsufficient, want: StatusInsufficient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := executorFor("run-a",
				Requirement{ID: "R1", Text: "window rolls over"},
				Requirement{ID: "R1.1", Text: "first", ClauseOf: "R1"},
				Requirement{ID: "R1.2", Text: "second", ClauseOf: "R1"},
			)
			accept(e, "R1.1", ClaimSatisfaction, "find-1")
			switch tc.status2 {
			case StatusViolated:
				accept(e, "R1.2", ClaimViolation, "find-2")
			case StatusSupported:
				accept(e, "R1.2", ClaimSatisfaction, "find-2")
			case StatusInsufficient:
				e.insufficient["R1.2"] = "not enough source"
			}
			if tc.status2 == StatusViolated {
				if tc.want != StatusViolated {
					t.Fatalf("bad case")
				}
			}
			parent := statusByID(t, e, "R1")
			if parent.Status != tc.want {
				t.Fatalf("parent = %s, want %s", parent.Status, tc.want)
			}
		})
	}
}

func TestParentViolationWithUnresolvedChildStaysViolated(t *testing.T) {
	e := executorFor("run-a",
		Requirement{ID: "R1", Text: "window rolls over"},
		Requirement{ID: "R1.1", Text: "first", ClauseOf: "R1"},
		Requirement{ID: "R1.2", Text: "second", ClauseOf: "R1"},
	)
	accept(e, "R1.1", ClaimSatisfaction, "find-1")
	accept(e, "R1", ClaimViolation, "find-parent")
	parent := statusByID(t, e, "R1")
	if parent.Status != StatusViolated {
		t.Fatalf("parent = %s, want violated", parent.Status)
	}
	if child := statusByID(t, e, "R1.2"); child.Status != StatusUnassessed {
		t.Fatalf("unresolved child = %s, want unassessed", child.Status)
	}
}

// Finding 11.2: a requirement the owner never wrote must be recorded as
// evaluator-supplied material, not as something the owner asked for.
func TestEvaluatorSuppliedRequirementIsNeverOwnerStated(t *testing.T) {
	reqs := []Requirement{
		{ID: "R1", Text: "roll the window over", Source: SourceOwnerStated},
		{ID: "R6", Text: "the billing reconciler must not double-count a reset",
			Kind: KindMandatory, Source: SourceEvaluatorSupplied,
			Provenance: "synthetic evaluator material: the owner text says nothing about billing"},
	}
	intent, err := freezeIntent("roll the window over", sortRequirements(reqs), time.Now())
	if err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if len(intent.Synthetic) != 1 || intent.Synthetic[0] != "R6" {
		t.Fatalf("synthetic = %v", intent.Synthetic)
	}
	for _, id := range intent.Mandatory {
		if id == "R6" {
			t.Fatalf("R6 was counted as owner-derived: %+v", intent)
		}
	}
	withoutProvenance := append([]Requirement(nil), reqs...)
	withoutProvenance[1].Provenance = ""
	if _, err := freezeIntent("roll the window over", sortRequirements(withoutProvenance), time.Now()); err == nil {
		t.Fatal("evaluator-supplied material without provenance must be refused")
	}
}

// Finding 2.3: clause policy. Accepted combinations settle; unsupported ones are
// refused during intent construction rather than reinterpreted.
func TestOptionalParentPolicy(t *testing.T) {
	optionalParent := []Requirement{
		{ID: "R9", Text: "a nicer sweep", Kind: KindOptional},
		{ID: "R9.1", Text: "log the sweep", Kind: KindOptional, ClauseOf: "R9"},
	}
	if _, err := freezeIntent("owner text", sortRequirements(optionalParent), time.Now()); err != nil {
		t.Fatalf("optional parent with optional clause must be accepted: %v", err)
	}
	e := executorFor("run-a", optionalParent...)
	accept(e, "R9", ClaimSatisfaction, "find-9")
	if got := statusByID(t, e, "R9").Status; got != StatusOptional {
		t.Fatalf("optional parent = %s", got)
	}
	if got := statusByID(t, e, "R9.1").Status; got != StatusOptional {
		t.Fatalf("optional clause = %s", got)
	}

	mandatoryUnderOptional := []Requirement{
		{ID: "R9", Text: "a nicer sweep", Kind: KindOptional},
		{ID: "R9.1", Text: "must log", ClauseOf: "R9"},
	}
	if _, err := freezeIntent("owner text", sortRequirements(mandatoryUnderOptional), time.Now()); err == nil {
		t.Fatal("a mandatory clause under an optional parent must be refused")
	}

	nested := []Requirement{
		{ID: "R1", Text: "parent"},
		{ID: "R1.1", Text: "child", ClauseOf: "R1"},
		{ID: "R1.1.1", Text: "grandchild", ClauseOf: "R1.1"},
	}
	if _, err := freezeIntent("owner text", sortRequirements(nested), time.Now()); err == nil {
		t.Fatal("nesting deeper than one level must be refused")
	}
}

func TestMandatoryParentIgnoresOptionalChildWhenAggregating(t *testing.T) {
	e := executorFor("run-a",
		Requirement{ID: "R1", Text: "window rolls over"},
		Requirement{ID: "R1.1", Text: "before serving", ClauseOf: "R1"},
		Requirement{ID: "R4", Text: "sweep counter", Kind: KindOptional, ClauseOf: "R1"},
	)
	accept(e, "R1.1", ClaimSatisfaction, "find-1")
	if got := statusByID(t, e, "R1").Status; got != StatusSupported {
		t.Fatalf("parent = %s, want supported: an optional clause must not block it", got)
	}
	if got := statusByID(t, e, "R4").Status; got != StatusOptional {
		t.Fatalf("optional clause = %s", got)
	}
}

// A parent with only optional clauses has no mandatory clause to aggregate, so it
// must be settled on its own evidence instead of defaulting to satisfied.
func TestParentWithOnlyOptionalClausesIsNotAutomaticallySatisfied(t *testing.T) {
	e := executorFor("run-a",
		Requirement{ID: "R1", Text: "window rolls over"},
		Requirement{ID: "R4", Text: "sweep counter", Kind: KindOptional, ClauseOf: "R1"},
	)
	if got := statusByID(t, e, "R1").Status; got != StatusUnassessed {
		t.Fatalf("parent = %s, want unassessed", got)
	}
}

// Finding 3.1: current submissions must name the claim kind.
func TestMissingClaimKindIsRejected(t *testing.T) {
	reqs := map[string]Requirement{"R1": {ID: "R1", Text: "window rolls over"}}
	draft := FindingDraft{RequirementID: "R1", Path: "src/app.go", ObservationID: "obs-1",
		StartLine: 1, EndLine: 1, Claim: "looks fine"}
	if _, err := Validate(draft, Identity{Digest: "cand"}, &Inventory{}, NewObservationLog(), reqs, "run-a"); !errors.Is(err, ErrMissingClaimKind) {
		t.Fatalf("err = %v, want ErrMissingClaimKind", err)
	}
	draft.ClaimKind = "probably"
	if _, err := Validate(draft, Identity{Digest: "cand"}, &Inventory{}, NewObservationLog(), reqs, "run-a"); err == nil {
		t.Fatal("an unknown claim kind must be refused")
	}
}

// Legacy v1 records still decode, but only their historical meaning is restored:
// they are never imported into a current run.
func TestLegacyFindingDecodesButStaysOutOfCurrentRun(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFindingStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `{"schema_version":"ocr.requirements-finding/v1","id":"find-legacy","candidate_id":"cand-old",
"requirement_id":"R1","path":"src/app.go","side":"new","revision":"abc","observation_id":"obs-1",
"start_line":1,"end_line":2,"claim":"old","recorded_at":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "find-legacy.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	all, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ClaimKind != ClaimSatisfaction {
		t.Fatalf("legacy decode = %+v", all)
	}
	current, err := store.ListRun("run-new")
	if err != nil {
		t.Fatal(err)
	}
	if len(current) != 0 {
		t.Fatalf("a v1 record entered a current run: %+v", current)
	}
	if _, err := os.Stat(filepath.Join(dir, "find-legacy.json")); err != nil {
		t.Fatal("the historical record must not be deleted")
	}
}

// Finding 3.2: run isolation over a shared artifact directory.
func TestRunBoundaryKeepsFindingsSeparate(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFindingStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(runID, id string) {
		t.Helper()
		if err := store.Put(Finding{SchemaVersion: FindingSchemaVersion, ID: id, RunID: runID,
			CandidateID: "cand-x", RequirementID: "R1", Path: "src/app.go", Side: "new",
			Revision: "abc", ObservationID: "obs-1", StartLine: 1, EndLine: 1,
			Claim: "seen", ClaimKind: ClaimSatisfaction}); err != nil {
			t.Fatalf("put %s: %v", id, err)
		}
	}
	put("run-a", "find-a1")
	put("run-a", "find-a2")
	put("run-b", "find-b1")

	a, err := store.ListRun("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 2 {
		t.Fatalf("run-a imported %d findings, want 2", len(a))
	}
	b, err := store.ListRun("run-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 1 || b[0].ID != "find-b1" {
		t.Fatalf("run-b = %+v, want only its own finding", b)
	}
	// Run B's conclusion is stored beside run A's, and run A's evidence survives.
	if all, _ := store.List(); len(all) != 3 {
		t.Fatalf("all = %d, want 3 retained records", len(all))
	}
}
