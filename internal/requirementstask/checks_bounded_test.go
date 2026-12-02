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

// boundedFixture builds a real base/head candidate so the bounded bundle is
// derived from git rather than from text a test wrote into a prompt.
func boundedFixture(t *testing.T) (dir, base, head string, files []string) {
	t.Helper()
	dir = newRepo(t, map[string]string{
		"src/router.ts":         "export function handle() { return 404 }\n",
		"src/format.ts":         "export const utc = (value: string) => new Date(value).toISOString()\n",
		"tests/records.test.ts": "import { handle } from '../src/router';\n// GET /records listing\n",
		"package.json":          "{\"scripts\":{\"test\":\"node --test\"}}\n",
	})
	base = commitAll(t, dir, "base")
	writeFile(t, dir, "src/records.ts", "export function list() { return [] }\n")
	writeFile(t, dir, "src/router.ts", "import { list } from './records';\nexport function handle(path: string) { if (path === '/records') return list(); return 404 }\n")
	head = commitAll(t, dir, "head")
	return dir, base, head, []string{"src/router.ts", "src/format.ts", "src/records.ts", "tests/records.test.ts", "package.json"}
}

func boundedCheck(revision string) CheckEvidence {
	return CheckEvidence{
		ID: "suite", Command: "node --experimental-strip-types --test tests/*.test.ts", Status: CheckPassed,
		Passed: 21, HasExitCode: true, ExitCode: 0, Revision: revision,
		Environment: "node v22.14, Windows 11", Files: []string{"tests/records.test.ts"},
		Provenance: "operator ran package.json#scripts.test at the candidate head",
		Coverage: []CheckCoverageNote{
			{RequirementID: "R1", Coverage: CoverageExercises, Observed: "tests/records.test.ts calls GET /records"},
			{RequirementID: "R2", Coverage: CoverageExercises, Observed: "tests assert UTC ISO-8601"},
			{RequirementID: "R3", Coverage: CoverageNone, Observed: "no committed test references a CSV export route"},
		},
	}
}

func boundedRequest(t *testing.T, dir, base, head string, files []string, transport llm.LLMClient, checks []CheckEvidence) Request {
	t.Helper()
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatal(err)
	}
	return Request{
		RepoDir: dir, Base: base, Head: head, Requirements: directionBRequirements(),
		AuthorizedFiles: files, MaxRequests: 2, Store: store, Client: transport, Model: "scripted",
		Session: newTestSession(t, dir), Checks: checks, Bounded: true,
	}
}

// bundleObservation reads the observation id the baked bundle assigned to one
// file. The model can only cite what the request actually showed it, so the test
// takes the id from the same message the scripted model receives.
func bundleObservation(t *testing.T, messages []llm.Message, path string) string {
	t.Helper()
	text := messageText(messages)
	marker := "--- " + path + " (observation_id: "
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("the bundle does not expose an observation id for %s", path)
	}
	rest := text[start+len(marker):]
	end := strings.Index(rest, ";")
	if end < 0 {
		t.Fatalf("the bundle header for %s is malformed", path)
	}
	return rest[:end]
}

// TestBoundedAssessmentUsesOneRequestAndNoSourceTools is the AFTER arm: the
// evidence is assembled before the request, so the run cannot re-read source and
// cannot iterate. R1 and R2 need both a source citation of the shown diff and a
// corroborating exercised check; the unexercised export is declared insufficient.
func TestBoundedAssessmentUsesOneRequestAndNoSourceTools(t *testing.T) {
	isolateHome(t)
	dir, base, head, files := boundedFixture(t)
	transport := NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if step != 0 {
			t.Fatalf("bounded run issued %d requests; the bundle must be enough for one", step+1)
		}
		for _, def := range req.Tools {
			switch def.Function.Name {
			case ToolFileRead, ToolFileFind, ToolCodeSearch, ToolFileReadDiff:
				t.Fatalf("bounded run was offered source tool %s", def.Function.Name)
			}
		}
		r1 := bundleObservation(t, req.Messages, "src/records.ts")
		r2 := bundleObservation(t, req.Messages, "src/router.ts")
		return ToolCallResponse(
			Call("s1", ToolFinding, map[string]any{
				"requirement_id": "R1", "evidence_kind": EvidenceSource, "path": "src/records.ts",
				"observation_id": r1, "start_line": 1, "end_line": 1,
				"claim": "the diff shows the records listing the route returns", "claim_kind": ClaimSatisfaction,
			}),
			Call("s2", ToolFinding, map[string]any{
				"requirement_id": "R2", "evidence_kind": EvidenceSource, "path": "src/router.ts",
				"observation_id": r2, "start_line": 1, "end_line": 1,
				"claim": "the diff shows how timestamps are rendered", "claim_kind": ClaimSatisfaction,
			}),
			Call("f1", ToolFinding, map[string]any{
				"requirement_id": "R1", "evidence_kind": EvidenceCheck, "check_id": "suite",
				"claim": "the exercised listing assertions pass", "claim_kind": ClaimSatisfaction,
			}),
			Call("f2", ToolFinding, map[string]any{
				"requirement_id": "R2", "evidence_kind": EvidenceCheck, "check_id": "suite",
				"claim": "the exercised UTC assertions pass", "claim_kind": ClaimSatisfaction,
			}),
			Call("f3", ToolResult, map[string]any{
				"summary": "two requirements supported by the exercised checks; the export is not exercised",
				"insufficient": []any{map[string]any{
					"requirement_id": "R3", "reason": "no admitted check exercises a CSV export and the bundle shows no export route",
				}},
			}),
		), nil
	})
	result, err := Run(context.Background(), boundedRequest(t, dir, base, head, files, transport, []CheckEvidence{boundedCheck(head)}))
	if err != nil {
		t.Fatalf("bounded run: %v", err)
	}
	if !result.Bounded {
		t.Fatal("result must record that the run was bounded")
	}
	if result.Requests != 1 || transport.StepCount() != 1 {
		t.Fatalf("expected exactly one request, got %d (transport %d)", result.Requests, transport.StepCount())
	}
	if result.Checks == nil || result.Checks.Passed != 1 || result.Checks.Revision != head {
		t.Fatalf("result must report the admitted evidence: %#v", result.Checks)
	}
	for _, status := range result.Requirements {
		switch status.ID {
		case "R1", "R2":
			if status.Status != StatusSupported {
				t.Errorf("%s: expected supported_satisfaction, got %s (%s)", status.ID, status.Status, status.Reason)
			}
		case "R3":
			if status.Status != StatusInsufficient {
				t.Errorf("R3: a green suite that does not exercise the export must not satisfy it, got %s", status.Status)
			}
			if !strings.Contains(status.Reason, "no admitted check exercises") {
				t.Errorf("R3: expected the missing evidence to be named, got %q", status.Reason)
			}
		}
	}
}

// TestBoundedRunRefusesCheckSatisfactionOutsideScope proves the refusal happens
// in the executor, not only in a unit validator: the model tries to turn the
// green suite into an R3 satisfaction and the loop must reject it.
func TestBoundedRunRefusesCheckSatisfactionOutsideScope(t *testing.T) {
	isolateHome(t)
	dir, base, head, files := boundedFixture(t)
	transport := NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(Call("f1", ToolFinding, map[string]any{
				"requirement_id": "R3", "evidence_kind": EvidenceCheck, "check_id": "suite",
				"claim": "all 21 tests pass, so the export is complete", "claim_kind": ClaimSatisfaction,
			})), nil
		case 1:
			return ToolCallResponse(Call("r1", ToolResult, map[string]any{
				"summary": "the export could not be established from the supplied evidence",
				"insufficient": []any{map[string]any{
					"requirement_id": "R3", "reason": "no check exercises the export and the diff shows no export route",
				}},
			})), nil
		}
		t.Fatalf("unexpected request %d", step+1)
		return nil, nil
	})
	result, err := Run(context.Background(), boundedRequest(t, dir, base, head, files, transport, []CheckEvidence{boundedCheck(head)}))
	if err != nil {
		t.Fatalf("bounded run: %v", err)
	}
	joined := strings.Join(result.Rejected, "\n")
	if !strings.Contains(joined, "cannot support this claim") {
		t.Fatalf("expected the out-of-scope satisfaction to be rejected, got %q", joined)
	}
	for _, status := range result.Requirements {
		if status.ID == "R3" && status.Status == StatusSupported {
			t.Fatal("the model's unsupported satisfaction became a verdict")
		}
	}
}
