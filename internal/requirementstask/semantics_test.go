// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func statusMap(t *testing.T, statuses []RequirementStatus) map[string]RequirementStatus {
	t.Helper()
	out := make(map[string]RequirementStatus, len(statuses))
	for _, status := range statuses {
		out[status.ID] = status
	}
	return out
}

func TestPerClauseCompositionKeepsViolationAndOpenClauseTogether(t *testing.T) {
	reqs := []Requirement{
		{ID: "R1", Text: "an expired window is rolled over", Source: SourceOwnerStated},
		{ID: "R1.1", Text: "the window is re-armed at start", ClauseOf: "R1", Source: SourceOwnerStated},
		{ID: "R1.2", Text: "an exhausted entry becomes admissible", ClauseOf: "R1", Source: SourceOwnerStated},
		{ID: "R1.3", Text: "the window restarts at the sweep instant", ClauseOf: "R1", Source: SourceOwnerStated},
	}
	reqs = sortRequirements(reqs)
	if _, err := freezeIntent("roll the window over", reqs, time.Now()); err != nil {
		t.Fatalf("freeze: %v", err)
	}

	exec := newExecutor("run-test", Identity{Digest: "cand-x", Head: "head"}, &Inventory{}, nil, nil, nil, reqs)
	// R1.1 and R1.3 are supported; R1.2 has no evidence and is declared
	// insufficient. The composite must keep both facts.
	for _, id := range []string{"R1.1", "R1.3"} {
		exec.reqs[id].assess(Finding{ID: "find-" + id, RequirementID: id, ClaimKind: ClaimSatisfaction})
	}
	exec.insufficient["R1.2"] = "the decisive reset path is outside the authorized source"
	exec.finalize()

	statuses := statusMap(t, exec.requirementStatuses())
	if statuses["R1.1"].Status != StatusSupported || statuses["R1.3"].Status != StatusSupported {
		t.Fatalf("supported clauses: %+v", statuses)
	}
	if statuses["R1.2"].Status != StatusInsufficient {
		t.Fatalf("R1.2 status = %q, want insufficient", statuses["R1.2"].Status)
	}
	if statuses["R1.2"].Reason == "" {
		t.Fatal("insufficient evidence must carry the reason it was declared with")
	}
	if statuses["R1"].Status != StatusInsufficient {
		t.Fatalf("parent status = %q, want insufficient (no violation, one open clause)", statuses["R1"].Status)
	}
	if len(statuses["R1"].Clauses) != 3 {
		t.Fatalf("parent clauses = %v", statuses["R1"].Clauses)
	}
}

func TestParentWithViolatedClauseIsViolated(t *testing.T) {
	reqs := sortRequirements([]Requirement{
		{ID: "R1", Text: "rollover", Source: SourceOwnerStated},
		{ID: "R1.1", Text: "re-armed", ClauseOf: "R1", Source: SourceOwnerStated},
		{ID: "R1.2", Text: "admissible", ClauseOf: "R1", Source: SourceOwnerStated},
	})
	exec := newExecutor("run-test", Identity{Digest: "cand-x"}, &Inventory{}, nil, nil, nil, reqs)
	exec.reqs["R1.1"].assess(Finding{ID: "find-a", RequirementID: "R1.1", ClaimKind: ClaimSatisfaction})
	exec.reqs["R1.2"].assess(Finding{ID: "find-b", RequirementID: "R1.2", ClaimKind: ClaimViolation})
	exec.finalize()
	statuses := statusMap(t, exec.requirementStatuses())
	if statuses["R1.2"].Status != StatusViolated {
		t.Fatalf("R1.2 = %q", statuses["R1.2"].Status)
	}
	if statuses["R1"].Status != StatusViolated {
		t.Fatalf("parent = %q, want violated", statuses["R1"].Status)
	}
	if statuses["R1.1"].Status != StatusSupported {
		t.Fatalf("R1.1 = %q, want supported", statuses["R1.1"].Status)
	}
}

func TestOptionalRequirementCannotBeViolated(t *testing.T) {
	reqs := map[string]Requirement{
		"R4": {ID: "R4", Text: "expose a sweep counter", Kind: KindOptional, Source: SourceOwnerStated},
	}
	draft := FindingDraft{RequirementID: "R4", Path: "src/app.go", ObservationID: "obs-1",
		StartLine: 1, EndLine: 1, Claim: "no counter", ClaimKind: ClaimViolation}
	_, err := Validate(draft, Identity{Digest: "cand"}, &Inventory{}, NewObservationLog(), reqs, "run-test")
	if !errors.Is(err, ErrOptionalViolation) {
		t.Fatalf("err = %v, want ErrOptionalViolation", err)
	}
}

func TestAmbiguousRequirementStaysAmbiguous(t *testing.T) {
	reqs := map[string]Requirement{
		"R5": {ID: "R5", Text: "sweeps stay cheap", Source: SourceOwnerStated,
			Ambiguous: "'cheap' is not quantified by the owner"},
	}
	draft := FindingDraft{RequirementID: "R5", Path: "src/app.go", ObservationID: "obs-1",
		StartLine: 1, EndLine: 1, Claim: "sweep takes 40ms", ClaimKind: ClaimViolation}
	if _, err := Validate(draft, Identity{Digest: "cand"}, &Inventory{}, NewObservationLog(), reqs, "run-test"); !errors.Is(err, ErrAmbiguousViolation) {
		t.Fatalf("violation of an ambiguous requirement: err = %v", err)
	}

	exec := newExecutor("run-test", Identity{Digest: "cand"}, &Inventory{}, nil, nil, nil, []Requirement{
		{ID: "R5", Text: "sweeps stay cheap", Source: SourceOwnerStated, Ambiguous: "'cheap' is not quantified"},
	})
	exec.reqs["R5"].assess(Finding{ID: "find-s", RequirementID: "R5", ClaimKind: ClaimSatisfaction})
	exec.finalize()
	if got := exec.reqs["R5"].Status; got != StatusAmbiguous {
		t.Fatalf("status = %q, want ambiguous", got)
	}
}

func TestProvenanceIsRequiredForDerivedRequirements(t *testing.T) {
	bad := []Requirement{{ID: "R2", Text: "closed tenants stay refused", Source: SourcePreservedContract}}
	if _, err := freezeIntent("do not break closed accounts", bad, time.Now()); err == nil {
		t.Fatal("a preserved contract without provenance must be refused")
	}
	good := []Requirement{{ID: "R2", Text: "closed tenants stay refused", Source: SourcePreservedContract,
		Provenance: "base commit refused closed plans in internal/admission/handler.go"}}
	intent, err := freezeIntent("do not break closed accounts", good, time.Now())
	if err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if len(intent.Preserved) != 1 || intent.Preserved[0] != "R2" {
		t.Fatalf("preserved = %v", intent.Preserved)
	}
	if intent.OwnerTextSHA256 == "" {
		t.Fatal("the owner text digest must be frozen")
	}
}

func TestSatisfactionAndViolationAreDifferentFacts(t *testing.T) {
	reqs := sortRequirements([]Requirement{{ID: "R1", Text: "rollover", Source: SourceOwnerStated}})
	exec := newExecutor("run-test", Identity{Digest: "cand"}, &Inventory{}, nil, nil, nil, reqs)
	exec.reqs["R1"].assess(Finding{ID: "find-1", RequirementID: "R1", ClaimKind: ClaimSatisfaction})
	exec.reqs["R1"].assess(Finding{ID: "find-2", RequirementID: "R1", ClaimKind: ClaimViolation})
	exec.finalize()
	status := exec.reqs["R1"]
	if status.Status != StatusViolated {
		t.Fatalf("status = %q, want violated", status.Status)
	}
	if len(status.Findings) != 2 {
		t.Fatalf("findings = %v, want both", status.Findings)
	}
}

func TestNoEvidenceIsUnassessedNotViolatedAndNotInsufficient(t *testing.T) {
	reqs := sortRequirements([]Requirement{{ID: "R1", Text: "rollover", Source: SourceOwnerStated}})
	exec := newExecutor("run-test", Identity{Digest: "cand"}, &Inventory{}, nil, nil, nil, reqs)
	exec.finalize()
	status := exec.reqs["R1"]
	if status.Status != StatusUnassessed {
		t.Fatalf("status = %q, want unassessed", status.Status)
	}
	if status.Resolved {
		t.Fatal("an unexamined requirement is not resolved")
	}
}

func TestDecisionTextNamesTheStopCause(t *testing.T) {
	statuses := []RequirementStatus{
		{ID: "R1", Status: StatusViolated},
		{ID: "R2", Status: StatusSupported},
		{ID: "R3", Status: StatusUnassessed},
	}
	text := decisionText(statuses, StopCauseBudgetExhausted)
	for _, want := range []string{"confirmed violation: R1", "supported: R2", "unassessed: R3", "request budget"} {
		if !contains(text, want) {
			t.Fatalf("decision %q missing %q", text, want)
		}
	}
}

func TestV1ResultDocumentStillParses(t *testing.T) {
	// A P2a result has no intent, coverage, clauses or claim kinds. It must keep
	// its meaning rather than failing to decode.
	legacy := `{
	  "schema_version": "ocr.requirements-spike/v1",
	  "status": "completed",
	  "stop_cause": "completed",
	  "candidate": {"repository": "x", "base": "b", "head": "h", "digest": "cand-1"},
	  "requirements": [{"id": "R1", "resolved": true, "finding": "find-1"}],
	  "findings": [{"id": "find-1", "requirement_id": "R1", "claim": "ok"}],
	  "requests": 3, "request_attempts": 3, "max_requests": 4,
	  "stop_reason": "completed", "budget_exhausted": false, "tool_calls": 2, "observations": 1
	}`
	var result Result
	if err := json.Unmarshal([]byte(legacy), &result); err != nil {
		t.Fatalf("legacy document: %v", err)
	}
	if !result.Requirements[0].Resolved || result.Requirements[0].Status != "" {
		t.Fatalf("legacy requirement = %+v", result.Requirements[0])
	}
	if result.Findings[0].ClaimKind != "" {
		t.Fatalf("legacy finding claim kind = %q", result.Findings[0].ClaimKind)
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
