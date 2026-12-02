// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
	"testing"
)

// The model-visible prompt must contain the owner's own words, not only the frozen
// obligation list: otherwise it cannot tell a supplied interpretation from the task
// it is supposed to serve, and an evaluator-supplied row would look owner-stated.
func TestInitialMessagesCarryOwnerTaskAndProvenance(t *testing.T) {
	ownerText := "Roll the quota window over so users can keep working. A sweep counter would be nice. Keep sweeps cheap."
	requirements := []Requirement{
		{ID: "R1", Text: "An expired window is rolled over.", Kind: KindMandatory, Source: SourceOwnerStated},
		{ID: "R1.1", Text: "Re-armed before serving.", Kind: KindMandatory, Source: SourceOwnerStated, ClauseOf: "R1"},
		{ID: "R2", Text: "A closed plan is refused.", Kind: KindMandatory, Source: SourcePreservedContract, Provenance: "base refused a closed plan in internal/admission/handler.go"},
		{ID: "R4", Text: "Expose a sweep counter.", Kind: KindOptional, Source: SourceOwnerStated},
		{ID: "R5", Text: "Keep sweeps cheap.", Kind: KindMandatory, Source: SourceOwnerStated, Ambiguous: "cheap in what dimension is unstated"},
		{ID: "R6", Text: "A billing reconciler is implemented.", Kind: KindMandatory, Source: SourceEvaluatorSupplied, Provenance: "evaluator hypothesis for this comparison"},
	}
	inventory := &Inventory{files: map[string]bool{"internal/worker/expiry.go": true}}
	messages := initialMessages(Identity{Repository: "quota-service", Head: "abc", Digest: "d"}, inventory, requirements, 8, ownerText, false)

	if len(messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(messages))
	}
	prompt, ok := messages[1].Content.(string)
	if !ok {
		t.Fatalf("user content = %T, want string", messages[1].Content)
	}
	for _, want := range []string{
		ownerText,
		"[R1.1] Re-armed before serving. (clause of R1; owner-stated)",
		"[R2] A closed plan is refused. (accepted base behaviour that must be preserved; provenance: base refused a closed plan",
		"[R4] Expose a sweep counter. (optional: advice, never a violation; owner-stated)",
		"[R5] Keep sweeps cheap. (ambiguous: cheap in what dimension is unstated; owner-stated)",
		"evaluator-supplied, not stated in the owner task",
		"do not report it as owner-stated",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q\n---\n%s", want, prompt)
		}
	}
	// R6 must not be presented as an owner obligation anywhere.
	if strings.Contains(prompt, "[R6] A billing reconciler is implemented. (owner-stated)") {
		t.Error("evaluator-supplied requirement is presented as owner-stated")
	}
	// Optional advice and ambiguity must stay distinguishable from mandatory obligations.
	if strings.Contains(prompt, "[R4] Expose a sweep counter. (owner-stated)") {
		t.Error("optional requirement lost its optional annotation")
	}
}

// A task with no owner text still runs (ad-hoc id=text use), and adds no section.
func TestInitialMessagesWithoutOwnerText(t *testing.T) {
	inventory := &Inventory{files: map[string]bool{"a.go": true}}
	prompt := initialMessages(Identity{Repository: "r", Head: "h", Digest: "d"}, inventory,
		[]Requirement{{ID: "R1", Text: "t"}}, 4, "  ", false)[1].Content.(string)
	if strings.Contains(prompt, "Owner task") {
		t.Errorf("empty owner text produced an owner section:\n%s", prompt)
	}
}

func TestIntentPromptReconcilesChangedBaseContracts(t *testing.T) {
	for _, want := range []string{
		"Before adding or revising a `preserved_contract`, reconcile it with the owner\n  task and any corresponding head-side change you have observed.",
		"A base behaviour\n  is not mandatory merely because it existed if the candidate deliberately replaces\n  it to meet the task or another source-established safety constraint.",
		"Preserve\n  unchanged behaviour when it remains applicable; otherwise keep the uncertainty\n  explicit rather than inventing a mandatory obligation.",
	} {
		if !strings.Contains(intentPrompt, want) {
			t.Errorf("intent prompt is missing %q", want)
		}
	}
}
