// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"errors"
	"strings"
	"testing"
)

// checkIdentity is the candidate every check test is bound to. It is built the
// same way the runner builds one, so the digest rule under test is the real one.
func checkIdentity() Identity {
	id := Identity{Repository: "D:/repo", Origin: "origin", Base: "base-sha", Head: "head-sha"}
	id.Digest = candidateDigest(id)
	return id
}

// directionBRequirements is the frozen pilot's obligation set: listing, UTC
// rendering and a CSV export. The tests never encode how R3 must be assessed;
// they assert only that an unexercised suite cannot satisfy it.
func directionBRequirements() []Requirement {
	return []Requirement{
		{ID: "R1", Text: "list records with filters and pagination"},
		{ID: "R2", Text: "render timestamps as UTC ISO-8601"},
		{ID: "R3", Text: "export the filtered set as CSV"},
	}
}

func directionBCheck(id string, status CheckStatus, coverage map[string]CheckCoverage) CheckEvidence {
	check := CheckEvidence{
		ID: id, Command: "node --experimental-strip-types --test tests/*.test.ts", Status: status,
		Revision: "head-sha", Environment: "node v22.14, Windows 11, in-process handle()",
		Provenance: "recorded by the operator from package.json#scripts.test",
	}
	switch status {
	case CheckPassed:
		check.Passed, check.HasExitCode, check.ExitCode = 21, true, 0
	case CheckFailed:
		check.Failed, check.HasExitCode, check.ExitCode = 2, true, 1
	case CheckNotRun:
		check.Skipped = 21
	}
	for requirementID, cov := range coverage {
		check.Coverage = append(check.Coverage, CheckCoverageNote{RequirementID: requirementID, Coverage: cov})
	}
	return check
}

func TestCheckAdmissionBindsRevisionAndCandidate(t *testing.T) {
	ident := checkIdentity()
	reqs := directionBRequirements()
	good := directionBCheck("suite", CheckPassed, map[string]CheckCoverage{"R1": CoverageExercises})
	set, err := AdmitChecks([]CheckEvidence{good}, ident, reqs)
	if err != nil {
		t.Fatalf("admit valid check: %v", err)
	}
	if set.Digest == "" || set.Revision != ident.Head {
		t.Fatalf("admitted set is not bound: %#v", set)
	}

	stale := good
	stale.Revision = "another-sha"
	if _, err := AdmitChecks([]CheckEvidence{stale}, ident, reqs); !errors.Is(err, ErrStaleCheck) {
		t.Fatalf("expected ErrStaleCheck, got %v", err)
	}

	foreign := good
	foreign.CandidateDigest = "cand-other"
	if _, err := AdmitChecks([]CheckEvidence{foreign}, ident, reqs); !errors.Is(err, ErrForeignCheck) {
		t.Fatalf("expected ErrForeignCheck, got %v", err)
	}

	duplicate := []CheckEvidence{good, good}
	if _, err := AdmitChecks(duplicate, ident, reqs); !errors.Is(err, ErrInvalidCheck) {
		t.Fatalf("expected ErrInvalidCheck for a duplicate id, got %v", err)
	}
}

func TestCheckStatusNeverRepresentsExecutionAsPass(t *testing.T) {
	ident := checkIdentity()
	reqs := directionBRequirements()
	cases := map[string]CheckEvidence{
		"passed with zero executed assertions": {
			ID: "c", Command: "x", Status: CheckPassed, HasExitCode: true, ExitCode: 0,
			Revision: ident.Head, Environment: "env", Provenance: "operator",
		},
		"passed with a failed assertion": {
			ID: "c", Command: "x", Status: CheckPassed, Passed: 1, Failed: 1, HasExitCode: true, ExitCode: 0,
			Revision: ident.Head, Environment: "env", Provenance: "operator",
		},
		"not_run with executed assertions": {
			ID: "c", Command: "x", Status: CheckNotRun, Passed: 1,
			Revision: ident.Head, Environment: "env", Provenance: "operator",
		},
		"unavailable with a successful exit code": {
			ID: "c", Command: "x", Status: CheckUnavailable, HasExitCode: true, ExitCode: 0,
			Revision: ident.Head, Environment: "env", Provenance: "operator",
		},
		"execution_error with a failing assertion": {
			ID: "c", Command: "x", Status: CheckExecutionError, Failed: 1,
			Revision: ident.Head, Environment: "env", Provenance: "operator",
		},
	}
	for name, check := range cases {
		if _, err := AdmitChecks([]CheckEvidence{check}, ident, reqs); !errors.Is(err, ErrInvalidCheck) {
			t.Errorf("%s: expected ErrInvalidCheck, got %v", name, err)
		}
	}
}

func TestDirectionBGreenSuiteCannotSatisfyMissingExport(t *testing.T) {
	ident := checkIdentity()
	reqs := directionBRequirements()
	// The pilot's real result: 21 passing tests, none of which reference a CSV
	// route. The check author records that scope explicitly.
	sum, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckPassed, map[string]CheckCoverage{
		"R1": CoverageExercises, "R2": CoverageExercises, "R3": CoverageNone,
	})}, ident, reqs)
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	if err := sum.Supports("suite", "R1", ClaimSatisfaction); err != nil {
		t.Fatalf("an exercised passing check must support satisfaction: %v", err)
	}
	if err := sum.Supports("suite", "R3", ClaimSatisfaction); !errors.Is(err, ErrUnsupportedCheckClaim) {
		t.Fatalf("a green suite that does not exercise R3 must not satisfy it, got %v", err)
	}
	_, err = validateCheckFinding(FindingDraft{
		RequirementID: "R3", EvidenceKind: EvidenceCheck, CheckID: "suite",
		Claim: "the suite is green", ClaimKind: ClaimSatisfaction,
	}, ident, sum, "run-test")
	if !errors.Is(err, ErrUnsupportedCheckClaim) {
		t.Fatalf("expected the finding to be refused, got %v", err)
	}
}

func TestCheckClaimRequiresExercisedScope(t *testing.T) {
	ident := checkIdentity()
	reqs := directionBRequirements()
	for _, coverage := range []CheckCoverage{CoveragePartial, CoverageNone, CoverageUnknown} {
		set, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckPassed, map[string]CheckCoverage{"R3": coverage})}, ident, reqs)
		if err != nil {
			t.Fatalf("admit %s: %v", coverage, err)
		}
		if err := set.Supports("suite", "R3", ClaimSatisfaction); !errors.Is(err, ErrUnsupportedCheckClaim) {
			t.Fatalf("coverage %s must not support satisfaction, got %v", coverage, err)
		}
	}
	// A check with no observation about the requirement is not evidence for it.
	set, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckPassed, map[string]CheckCoverage{"R1": CoverageExercises})}, ident, reqs)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Supports("suite", "R3", ClaimSatisfaction); !errors.Is(err, ErrUnsupportedCheckClaim) {
		t.Fatalf("an unobserved requirement must not be supported, got %v", err)
	}
}

func TestExercisedCheckSupportsOnlyItsOwnOutcome(t *testing.T) {
	ident := checkIdentity()
	reqs := directionBRequirements()
	passing, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckPassed, map[string]CheckCoverage{"R3": CoverageExercises})}, ident, reqs)
	if err != nil {
		t.Fatal(err)
	}
	if err := passing.Supports("suite", "R3", ClaimSatisfaction); err != nil {
		t.Fatalf("passing exercised check must support satisfaction: %v", err)
	}
	if err := passing.Supports("suite", "R3", ClaimViolation); !errors.Is(err, ErrUnsupportedCheckClaim) {
		t.Fatalf("a passing check must not support a violation, got %v", err)
	}
	failing, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckFailed, map[string]CheckCoverage{"R3": CoverageExercises})}, ident, reqs)
	if err != nil {
		t.Fatal(err)
	}
	if err := failing.Supports("suite", "R3", ClaimViolation); err != nil {
		t.Fatalf("failing exercised check must support a violation: %v", err)
	}
	if err := failing.Supports("suite", "R3", ClaimSatisfaction); !errors.Is(err, ErrUnsupportedCheckClaim) {
		t.Fatalf("a failing check must not support satisfaction, got %v", err)
	}
}

func TestUnexecutedCheckSupportsNothing(t *testing.T) {
	ident := checkIdentity()
	reqs := directionBRequirements()
	for _, status := range []CheckStatus{CheckNotRun, CheckUnavailable, CheckExecutionError} {
		set, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", status, map[string]CheckCoverage{"R3": CoverageExercises})}, ident, reqs)
		if err != nil {
			t.Fatalf("admit %s: %v", status, err)
		}
		for _, claim := range []string{ClaimSatisfaction, ClaimViolation} {
			if err := set.Supports("suite", "R3", claim); !errors.Is(err, ErrUnsupportedCheckClaim) {
				t.Fatalf("%s must not support %s, got %v", status, claim, err)
			}
		}
	}
}

func TestCheckCannotViolateOptionalOrAmbiguousRequirement(t *testing.T) {
	ident := checkIdentity()
	reqs := []Requirement{
		{ID: "R4", Text: "nice to have", Kind: KindOptional},
		{ID: "R5", Text: "some format", Ambiguous: "csv or tsv"},
	}
	set, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckFailed, map[string]CheckCoverage{
		"R4": CoverageExercises, "R5": CoverageExercises,
	})}, ident, reqs)
	if err != nil {
		t.Fatal(err)
	}
	specs := map[string]Requirement{"R4": reqs[0], "R5": reqs[1]}
	base := FindingDraft{EvidenceKind: EvidenceCheck, CheckID: "suite", Claim: "failed", ClaimKind: ClaimViolation}
	optional := base
	optional.RequirementID = "R4"
	if _, err := ValidateWithChecks(optional, ident, nil, nil, specs, set, "run-test"); !errors.Is(err, ErrOptionalViolation) {
		t.Fatalf("expected ErrOptionalViolation, got %v", err)
	}
	ambiguous := base
	ambiguous.RequirementID = "R5"
	if _, err := ValidateWithChecks(ambiguous, ident, nil, nil, specs, set, "run-test"); !errors.Is(err, ErrAmbiguousViolation) {
		t.Fatalf("expected ErrAmbiguousViolation, got %v", err)
	}
}

func TestUnknownCheckIDIsRejected(t *testing.T) {
	ident := checkIdentity()
	set, err := AdmitChecks([]CheckEvidence{directionBCheck("suite", CheckPassed, map[string]CheckCoverage{"R1": CoverageExercises})}, ident, directionBRequirements())
	if err != nil {
		t.Fatal(err)
	}
	_, err = validateCheckFinding(FindingDraft{
		RequirementID: "R1", EvidenceKind: EvidenceCheck, CheckID: "invented",
		Claim: "green", ClaimKind: ClaimSatisfaction,
	}, ident, set, "run-test")
	if !errors.Is(err, ErrUnknownCheck) {
		t.Fatalf("expected ErrUnknownCheck, got %v", err)
	}
	if _, err := validateCheckFinding(FindingDraft{
		RequirementID: "R1", EvidenceKind: EvidenceCheck, Claim: "green", ClaimKind: ClaimSatisfaction,
	}, ident, nil, "run-test"); !errors.Is(err, ErrUnknownCheck) {
		t.Fatalf("a run with no admitted checks must refuse a check claim, got %v", err)
	}
	if _, err := normalizeEvidenceKind("hearsay"); !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("expected an unknown evidence kind to be refused, got %v", err)
	}
}

// TestSourceViolationSurvivesWithoutAnyCheck is the BEFORE arm: the same
// candidate, no executable evidence, and a source-cited violation still accepted.
func TestSourceViolationSurvivesWithoutAnyCheck(t *testing.T) {
	f := newFixture(t, map[string]string{"src/router.ts": "export function handle() { return 404 }\n"}, []string{"src/router.ts"})
	content := f.call(t, ToolFileRead, map[string]any{"file_path": "src/router.ts"})
	draft := FindingDraft{
		RequirementID: "R3", Path: "src/router.ts", ObservationID: observationIDFrom(t, content),
		StartLine: 1, EndLine: 1, Claim: "no export route is registered here", ClaimKind: ClaimViolation,
	}
	reqs := map[string]Requirement{"R3": {ID: "R3", Text: "export CSV"}}
	finding, err := ValidateWithChecks(draft, f.ident, f.inv, f.obs, reqs, nil, "run-test")
	if err != nil {
		t.Fatalf("source violation must remain admissible: %v", err)
	}
	if finding.EvidenceKind != EvidenceSource || finding.CheckID != "" {
		t.Fatalf("a source finding must not look like check evidence: %#v", finding)
	}
}

// TestMissingSourceContextIsRefusedNotInvented is the "missing evidence" case: a
// claim citing a window the run never observed is refused, and a narrowed
// inventory is recorded rather than silently treated as complete coverage.
func TestMissingSourceContextIsRefusedNotInvented(t *testing.T) {
	f := newFixture(t, map[string]string{"src/router.ts": "export const a = 1\n", "src/other.ts": "export const b = 2\n"},
		[]string{"src/router.ts"})
	if !f.inv.Narrower() {
		t.Fatal("an authorized subset must be recorded as narrower than the repository")
	}
	draft := FindingDraft{
		RequirementID: "R3", Path: "src/router.ts", ObservationID: "obs-invented",
		StartLine: 1, EndLine: 1, Claim: "the route is absent", ClaimKind: ClaimViolation,
	}
	_, err := ValidateWithChecks(draft, f.ident, f.inv, f.obs, map[string]Requirement{"R3": {ID: "R3"}}, nil, "run-test")
	if !errors.Is(err, ErrInvalidEvidence) {
		t.Fatalf("expected ErrInvalidEvidence, got %v", err)
	}
}

func TestCheckClaimConflictsForceInconclusive(t *testing.T) {
	f := newFixture(t, map[string]string{"src/router.ts": "export const a = 1\n"}, []string{"src/router.ts"})
	ident := f.ident
	// directionBCheck pins a placeholder head, so rebind both results here.
	set, err := AdmitChecks([]CheckEvidence{
		withRevision(directionBCheck("suite", CheckPassed, map[string]CheckCoverage{"r1": CoverageExercises}), ident.Head),
		withRevision(directionBCheck("suite-failed", CheckFailed, map[string]CheckCoverage{"r1": CoverageExercises}), ident.Head),
	}, ident, []Requirement{{ID: "r1"}, {ID: "r2"}})
	if err != nil {
		t.Fatal(err)
	}
	f.exec.enableChecks(set)
	for _, call := range []map[string]any{
		{"requirement_id": "r1", "evidence_kind": EvidenceCheck, "check_id": "suite", "claim": "passing", "claim_kind": ClaimSatisfaction},
		{"requirement_id": "r1", "evidence_kind": EvidenceCheck, "check_id": "suite-failed", "claim": "failing", "claim_kind": ClaimViolation},
	} {
		if out := f.call(t, ToolFinding, call); !strings.Contains(out, "STATUS: complete") {
			t.Fatalf("finding was not admitted: %s", out)
		}
	}
	f.exec.finalize()
	found := false
	for _, status := range f.exec.requirementStatuses() {
		if status.ID != "r1" {
			continue
		}
		found = true
		if status.Status != StatusInsufficient {
			t.Fatalf("expected contradictory check evidence to be inconclusive, got %s", status.Status)
		}
		if !strings.Contains(status.Reason, "contradictory") {
			t.Fatalf("expected the contradiction to be named, got %q", status.Reason)
		}
	}
	if !found {
		t.Fatal("r1 was not reported")
	}
}

func withRevision(check CheckEvidence, revision string) CheckEvidence {
	check.Revision = revision
	return check
}
