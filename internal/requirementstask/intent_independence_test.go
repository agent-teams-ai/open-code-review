// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"reflect"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
)

// intentOf extracts the comparison surface of a run's frozen interpretation.
func intentOf(result Result) IntentRecord {
	intent := result.Intent
	intent.FrozenAt = ""
	return intent
}

func requirementShape(result Result) []Requirement {
	shape := make([]Requirement, 0, len(result.Requirements))
	for _, status := range result.Requirements {
		shape = append(shape, Requirement{
			ID: status.ID, Text: status.Text, Kind: status.Kind,
			Source: status.Source, ClauseOf: status.ClauseOf, Ambiguous: status.Ambiguity,
		})
	}
	return shape
}

// TestIntentIsIndependentOfCandidate runs one frozen owner request against two
// different candidates: a complete implementation and one with a cross-component
// defect. The interpretation, the requirement identities and their provenance must
// be byte-identical. Only the verdicts may differ.
//
// This is the adversarial property that matters: a candidate must not be able to
// shape, narrow or widen the criteria it is judged against.
func TestIntentIsIndependentOfCandidate(t *testing.T) {
	complete := fixtureVariant(t, "S1")
	defective := fixtureVariant(t, "S3")

	ownerText := "Our users stay blocked after their quota window passes. Please roll the window over " +
		"and don't break closed accounts."
	reqs := quotaRequirements()

	examineOnly := func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step == 0 {
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		}
		return ToolCallResponse(submit("examined the change")), nil
	}

	first := runE2E(t, complete, reqs, ownerText, 4, examineOnly)
	second := runE2E(t, defective, reqs, ownerText, 4, examineOnly)

	if first.result.Identity.Head == second.result.Identity.Head {
		t.Fatal("the two runs must use different candidate revisions")
	}
	if got, want := intentOf(second.result), intentOf(first.result); !reflect.DeepEqual(got, want) {
		t.Fatalf("intent changed with the candidate:\n first: %+v\nsecond: %+v", want, got)
	}
	if first.result.Intent.OwnerTextSHA256 == "" {
		t.Fatal("the owner text digest was not frozen")
	}
	if got, want := requirementShape(second.result), requirementShape(first.result); !reflect.DeepEqual(got, want) {
		t.Fatalf("requirement identities changed with the candidate:\n first: %+v\nsecond: %+v", want, got)
	}
}

// TestIntroducedRequirementCannotBeSilentlyDerivedWithoutProvenance proves the
// freeze refuses an obligation that claims a derived source but names no
// derivation, which is how a candidate-shaped requirement would have to enter.
func TestIntroducedRequirementCannotBeSilentlyDerivedWithoutProvenance(t *testing.T) {
	base := quotaRequirements()
	base = append(base, Requirement{
		ID: "R7", Text: "the sweep must also refresh the tenant plan cache",
		Kind: KindMandatory, Source: SourceImplied,
	})
	if _, err := freezeIntent("roll the window over", sortRequirements(base), time.Now()); err == nil {
		t.Fatal("an implied requirement without a recorded derivation must be refused")
	}

	withProvenance := append([]Requirement(nil), base[:len(base)-1]...)
	withProvenance = append(withProvenance, Requirement{
		ID: "R7", Text: "the sweep must also refresh the tenant plan cache",
		Kind: KindMandatory, Source: SourceImplied,
		Provenance: "R1.1: the sweep runs before admission, and admission reads the plan cache",
	})
	intent, err := freezeIntent("roll the window over", sortRequirements(withProvenance), time.Now())
	if err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if len(intent.Implied) != 1 || intent.Implied[0] != "R7" {
		t.Fatalf("implied = %v", intent.Implied)
	}
}
