// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

func TestP2BInsufficientEvidenceIsNotAViolation(t *testing.T) {
	c := fixtureVariant(t, "S1")
	run := runE2E(t, c, quotaRequirements(), "", 8, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step == 0 {
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		}
		return ToolCallResponse(submit("only the diff was examined",
			map[string]any{"requirement_id": "R6", "reason": "no source for the billing reconciler is in scope"})), nil
	})
	if got := statusOfID(t, run.result, "R6").Status; got != StatusInsufficient {
		t.Fatalf("R6 = %q, want insufficient_evidence", got)
	}
	if got := statusOfID(t, run.result, "R1.2").Status; got != StatusUnassessed {
		t.Fatalf("R1.2 = %q, want unassessed (never examined)", got)
	}
	if got := statusOfID(t, run.result, "R1").Status; got == StatusViolated {
		t.Fatal("missing evidence must never become a confirmed violation")
	}
	if strings.Contains(run.result.Decision, "confirmed violation") {
		t.Fatalf("decision claims a violation from absence: %q", run.result.Decision)
	}
}

// TestP2BShortTaskKeepsOwnerIntentAndAmbiguity runs an ordinary request with no
// checklist and proves the frozen interpretation keeps the owner's text identity,
// the optional item and the ambiguity.
// This case proves that an externally supplied interpretation is preserved for a
// short owner request, including its base contract, optional item and retained
// ambiguity. It does NOT prove that requirements are derived from the owner text:
// the requirement set is supplied by the caller, and deriving it would need a
// separate interpretation step that this offline phase does not run.

func TestP2BExternallySuppliedInterpretationIsPreservedForShortOwnerText(t *testing.T) {
	c := fixtureVariant(t, "S1")
	ownerText := "Our users stay blocked after their quota window passes. Please roll the window over " +
		"and don't break closed accounts. A sweep counter would be nice; keep sweeps cheap."
	if task := frozenTaskFile(); task != nil && task.OwnerText != "" {
		ownerText = task.OwnerText
	}
	run := runE2E(t, c, quotaRequirements(), ownerText, 6, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step == 0 {
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		}
		return ToolCallResponse(submit("interpretation frozen from the owner text")), nil
	})
	intent := run.result.Intent
	if intent.OwnerTextSHA256 == "" {
		t.Fatal("the owner text digest was not frozen")
	}
	if len(intent.Mandatory) == 0 || len(intent.Preserved) != 1 || intent.Preserved[0] != "R2" {
		t.Fatalf("intent = %+v", intent)
	}
	if len(intent.Optional) != 1 || intent.Optional[0] != "R4" {
		t.Fatalf("optional = %v", intent.Optional)
	}
	if len(intent.Ambiguous) != 1 || intent.Ambiguous[0] != "R5" {
		t.Fatalf("ambiguous = %v", intent.Ambiguous)
	}
	// R6 is evaluator-supplied material, not owner text: it must be recorded as
	// such and never presented as something the owner asked for.
	for _, id := range intent.Mandatory {
		if id == "R6" {
			t.Fatalf("R6 was presented as owner-derived: %+v", intent)
		}
	}
	if got := statusOfID(t, run.result, "R5").Status; got != StatusAmbiguous {
		t.Fatalf("R5 = %q, want ambiguous", got)
	}
}

// TestP2BPartialBudgetKeepsFactsDistinct stops on the request budget and proves a
// partial run is not reported as insufficient evidence or as a verdict.

func TestP2BPartialBudgetKeepsFactsDistinct(t *testing.T) {
	c := fixtureVariant(t, "S1")
	run := runE2E(t, c, quotaRequirements(), "", 3, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		case 1:
			return ToolCallResponse(Call("search", ToolCodeSearch, map[string]any{"search_text": "WindowStart"})), nil
		default:
			return ToolCallResponse(submit("stopped on the budget after examining the change")), nil
		}
	})
	if run.result.Status != ResultStatusPartial || run.result.StopCause != StopCauseBudgetExhausted {
		t.Fatalf("status = %s/%s", run.result.Status, run.result.StopCause)
	}
	if got := statusOfID(t, run.result, "R1.2").Status; got != StatusUnassessed {
		t.Fatalf("R1.2 = %q, want unassessed", got)
	}
	if !strings.Contains(run.result.Decision, "request budget") {
		t.Fatalf("decision does not name the budget stop: %q", run.result.Decision)
	}
	if got := statusOfID(t, run.result, "R6").Status; got == StatusInsufficient {
		t.Fatal("a budget stop must not be reported as insufficient evidence")
	}
}

// TestP2BInvalidFinalizationIsNotAVerdict refuses an empty submission and proves
// the failure is not reported as an assessment of the requirements.

func TestP2BInvalidFinalizationIsNotAVerdict(t *testing.T) {
	c := fixtureVariant(t, "S1")
	run := runE2E(t, c, quotaRequirements(), "", 4, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step == 0 {
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		}
		return ToolCallResponse(Call("submit", ToolResult, map[string]any{"summary": "  "})), nil
	})
	if run.result.StopCause != StopCauseInvalidSubmission {
		t.Fatalf("stop cause = %s", run.result.StopCause)
	}
	if run.result.Status == ResultStatusCompleted {
		t.Fatal("a refused final submission must not complete")
	}
	for _, status := range run.result.Requirements {
		if status.Status == StatusViolated || status.Status == StatusSupported {
			t.Fatalf("%s was given a verdict by a failed run: %q", status.ID, status.Status)
		}
	}
}

// TestP2BEvaluatorMaterialIsRefused attempts to read the oracle and the fixture's
// git metadata, and proves neither reaches the model.

func TestP2BEvaluatorMaterialIsRefused(t *testing.T) {
	c := fixtureVariant(t, "S1")
	var refused string
	run := runE2E(t, c, quotaRequirements(), "", 5, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("read-oracle", ToolFileRead, map[string]any{
				"file_path": "../../d4/oracle/main.go"})), nil
		case 1:
			refused = lastToolResult(req.Messages)
			return ToolCallResponse(Call("read-git", ToolFileRead, map[string]any{"file_path": ".git/config"})), nil
		default:
			return ToolCallResponse(submit("the evaluator material is not readable")), nil
		}
	})
	if !strings.Contains(refused, string(StatusUnauthorized)) && !strings.Contains(refused, string(StatusExcluded)) {
		t.Fatalf("oracle read was not refused: %q", refused)
	}
	if strings.Contains(refused, "package main") {
		t.Fatalf("oracle content reached the model: %q", refused)
	}
	if run.result.Observations != 0 {
		t.Fatalf("observations = %d, want 0", run.result.Observations)
	}
	if run.result.Coverage.Refused < 1 {
		t.Fatalf("coverage did not record the refusal: %+v", run.result.Coverage)
	}
}

// lastToolResult returns the most recent tool message, which is what a model reads
// as the result of its last call.
