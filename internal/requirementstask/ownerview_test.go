// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
	"testing"
)

// ownerViewResult is a small result shaped like the live runs: a parent whose
// clause is violated still carries the positive claim it earned earlier, and a
// second clause stayed unresolved.
func ownerViewResult() Result {
	return Result{
		Status:    ResultStatusCompleted,
		StopCause: StopCauseCompleted,
		Decision:  "confirmed violation: R1; supported: R2; insufficient evidence: R6",
		Requirements: []RequirementStatus{
			{ID: "R1", Text: "An expired window is rolled over.", Kind: KindMandatory, Status: StatusViolated,
				Findings: []string{"find-parent"}, Clauses: []string{"R1.1", "R1.2"}},
			{ID: "R1.1", Text: "The window is re-armed before serving.", Kind: KindMandatory, ClauseOf: "R1",
				Status: StatusViolated, Findings: []string{"find-child"}},
			{ID: "R1.2", Text: "The re-armed window starts at the sweep instant.", Kind: KindMandatory, ClauseOf: "R1",
				Status: StatusInsufficient, Findings: []string{"find-unproven"}},
			{ID: "R2", Text: "A closed plan is refused.", Kind: KindMandatory, Status: StatusSupported,
				Findings: []string{"find-r2"}},
			{ID: "R6", Text: "The reconciler must not double-count.", Kind: KindMandatory,
				Status: StatusInsufficient, Reason: "outside the authorized sources"},
		},
		Findings: []Finding{
			{ID: "find-parent", RequirementID: "R1", Path: "internal/worker/expiry.go", StartLine: 28, EndLine: 62,
				ClaimKind: ClaimSatisfaction, Claim: "Rollover happens without operator action."},
			{ID: "find-child", RequirementID: "R1.1", Path: "cmd/quota-service/main.go", StartLine: 58, EndLine: 82,
				ClaimKind: ClaimViolation, Claim: "The startup sweep was removed."},
			{ID: "find-unproven", RequirementID: "R1.2", Path: "internal/worker/expiry.go", StartLine: 38, EndLine: 45,
				ClaimKind: ClaimSatisfaction, Claim: "The sweep clears the persisted flag."},
			{ID: "find-r2", RequirementID: "R2", Path: "internal/admission/handler.go", StartLine: 84, EndLine: 87,
				ClaimKind: ClaimSatisfaction, Claim: "A closed plan is refused before quota is charged."},
		},
	}
}

// The presentation defect this view exists for: a parent keeps a positive claim
// beside a violated clause. The claim must stay, and must stop reading as the
// verdict.
func TestOwnerViewLabelsAParentClaimThatItsClauseOverrides(t *testing.T) {
	view := BuildOwnerView(ownerViewResult())
	parent := view.Requirements[0]
	if parent.ID != "R1" || parent.Status != StatusViolated {
		t.Fatalf("parent = %s/%s, want R1/%s", parent.ID, parent.Status, StatusViolated)
	}
	if len(parent.ViolatedClauses) != 1 || parent.ViolatedClauses[0] != "R1.1" {
		t.Fatalf("violated clauses = %v, want [R1.1]", parent.ViolatedClauses)
	}
	if len(parent.UnresolvedClauses) != 1 || parent.UnresolvedClauses[0] != "R1.2" {
		t.Fatalf("unresolved clauses = %v, want [R1.2]", parent.UnresolvedClauses)
	}
	if len(parent.Findings) != 1 {
		t.Fatalf("the parent finding was dropped: %v", parent.Findings)
	}
	if !parent.Findings[0].Superseded {
		t.Fatal("a positive parent claim beside a violated clause was presented as a verdict")
	}
	if parent.Findings[0].Claim == "" {
		t.Fatal("the original claim text was dropped")
	}
	if view.SupersededClaims != 2 {
		t.Fatalf("superseded count = %d, want 2 (parent violation, unproven clause)", view.SupersededClaims)
	}
}

// A satisfied requirement keeps its claim; the view must not relabel a result
// that has nothing to correct.
func TestOwnerViewKeepsConsistentClaims(t *testing.T) {
	result := ownerViewResult()
	result.Requirements[3].Status = StatusSupported
	view := BuildOwnerView(result)
	r2 := view.Requirements[3]
	if r2.Findings[0].Superseded {
		t.Fatal("a supported requirement's own satisfaction claim was relabelled")
	}
	if r2.Findings[0].SupersededNote != "" {
		t.Fatalf("unexpected note: %q", r2.Findings[0].SupersededNote)
	}
}

// The rendered text is what a reader sees. It must never describe a violated
// parent as supported, must name the clause that decided it, and must keep the
// unresolved requirement visible.
func TestOwnerViewTextNamesTheVerdictAndTheClause(t *testing.T) {
	text := BuildOwnerView(ownerViewResult()).Text()
	lines := strings.Split(strings.TrimSpace(text), "\n")
	var parent string
	for _, line := range lines {
		if strings.HasPrefix(line, "R1 ") {
			parent = line
		}
	}
	if parent == "" {
		t.Fatalf("no parent line in:\n%s", text)
	}
	if !strings.Contains(parent, StatusViolated) {
		t.Fatalf("parent line = %q, want status %s", parent, StatusViolated)
	}
	if strings.Contains(parent, StatusSupported) {
		t.Fatalf("parent line = %q describes a violated requirement as supported", parent)
	}
	for _, want := range []string{
		"violated clause: R1.1",
		"unresolved clause: R1.2",
		"superseded satisfaction claim find-parent",
		"evidence find-child (violation): cmd/quota-service/main.go:58-82",
		"unresolved mandatory requirements: R6",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text is missing %q:\n%s", want, text)
		}
	}
}

// A stopped investigation says so, so its statuses are not read as a final
// verdict on the change.
func TestOwnerViewReportsAStoppedInvestigation(t *testing.T) {
	result := ownerViewResult()
	result.Status = ResultStatusPartial
	result.StopCause = StopCauseBudgetExhausted
	text := BuildOwnerView(result).Text()
	if !strings.Contains(text, "investigation: partial (budget_exhausted)") {
		t.Fatalf("a stopped investigation was presented as complete:\n%s", text)
	}
}

// Optional advice and an open question are not violations, and their findings
// must keep their polarity.
func TestOwnerViewDoesNotSupersedeAdviceOrAmbiguity(t *testing.T) {
	result := Result{
		Status:   ResultStatusCompleted,
		Decision: "ambiguous: R5; optional: R4",
		Requirements: []RequirementStatus{
			{ID: "R4", Kind: KindOptional, Status: StatusOptional, Findings: []string{"find-advice"}},
			{ID: "R5", Kind: KindMandatory, Status: StatusAmbiguous, Ambiguity: "no latency budget was given",
				Findings: []string{"find-ambiguous"}},
		},
		Findings: []Finding{
			{ID: "find-advice", RequirementID: "R4", Path: "internal/worker/expiry.go", StartLine: 50, EndLine: 60,
				ClaimKind: ClaimSatisfaction, Claim: "No cumulative counter is exposed."},
			{ID: "find-ambiguous", RequirementID: "R5", Path: "cmd/quota-service/main.go", StartLine: 58, EndLine: 70,
				ClaimKind: ClaimSatisfaction, Claim: "Sweeps run off the admission path."},
		},
	}
	view := BuildOwnerView(result)
	if view.SupersededClaims != 0 {
		t.Fatalf("advice or ambiguity was relabelled: %d superseded", view.SupersededClaims)
	}
	if len(view.Unresolved) != 1 || view.Unresolved[0] != "R5" {
		t.Fatalf("unresolved = %v, want [R5] (optional advice is not a gap in coverage)", view.Unresolved)
	}
	if !strings.Contains(view.Text(), "open question: no latency budget was given") {
		t.Fatalf("the open question was dropped:\n%s", view.Text())
	}
}
