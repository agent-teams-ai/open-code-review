// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

func TestP2BCrossComponentDiscovery(t *testing.T) {
	c := fixtureVariant(t, "S3")
	var searchResult string
	run := runE2E(t, c, quotaRequirements(), "", 10, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			// The reviewer-visible change touches only the worker.
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		case 1:
			return ToolCallResponse(Call("search", ToolCodeSearch, map[string]any{"search_text": "Exhausted"})), nil
		case 2:
			// The search result is the only way the decisive package is reachable.
			searchResult = lastToolResult(req.Messages)
			return ToolCallResponse(Call("read-ledger", ToolFileRead, map[string]any{"file_path": "internal/ledger/store.go"})), nil
		case 3:
			return ToolCallResponse(findingFor(req, "R1.2", "internal/ledger/store.go", ClaimViolation,
				"Update persists the entry but the sweep writes only Used and WindowStart; Exhausted stays set and Admit refuses")), nil
		case 4:
			// R1.1 is about startup ordering, which the worker alone cannot
			// establish: the startup path is the source that shows recovery
			// running before the listener serves requests.
			return ToolCallResponse(Call("read-startup", ToolFileRead, map[string]any{"file_path": "cmd/quota-service/main.go"})), nil
		case 5:
			return ToolCallResponse(findingFor(req, "R1.1", "cmd/quota-service/main.go", ClaimSatisfaction,
				"run() calls sweeper.Sweep before net.Listen, so an elapsed window is re-armed before the server serves")), nil
		default:
			return ToolCallResponse(submit("the window is re-armed but an exhausted entry stays refused")), nil
		}
	})

	if !strings.Contains(searchResult, "internal/ledger/store.go") {
		t.Fatalf("the symbol search did not lead to the decisive source: %q", searchResult)
	}
	if got := statusOfID(t, run.result, "R1.2").Status; got != StatusViolated {
		t.Fatalf("R1.2 = %q, want confirmed_violation", got)
	}
	if got := statusOfID(t, run.result, "R1").Status; got != StatusViolated {
		t.Fatalf("parent R1 = %q", got)
	}
	if got := statusOfID(t, run.result, "R1.1").Status; got != StatusSupported {
		t.Fatalf("R1.1 = %q, want supported", got)
	}
	var witness *Finding
	for i := range run.result.Findings {
		if run.result.Findings[i].RequirementID == "R1.2" {
			witness = &run.result.Findings[i]
		}
	}
	if witness == nil || witness.Path != "internal/ledger/store.go" || witness.Side != "new" {
		t.Fatalf("witness = %+v", witness)
	}
	// The cited revision is the blob identity at the candidate head, not a commit
	// id: that is what makes the evidence checkable against the source it saw.
	if want := git(t, c.dir, "rev-parse", c.head+":internal/ledger/store.go"); witness.Revision != want {
		t.Fatalf("witness revision = %s, want head blob %s", witness.Revision, want)
	}
	if run.result.Coverage.Searches < 1 || len(run.result.Coverage.Patterns) == 0 {
		t.Fatalf("coverage did not record the search: %+v", run.result.Coverage)
	}
	coverage := run.result.Coverage
	if coverage.TrackedFiles == 0 || coverage.AuthorizedFiles == 0 || coverage.Reads < 2 {
		t.Fatalf("coverage did not record what the run attempted: %+v", coverage)
	}
	if coverage.AuthorizedFiles > coverage.TrackedFiles {
		t.Fatalf("coverage is wider than the repository: %+v", coverage)
	}
}

// TestP2BHeldOutMovedSource repeats the same defect mechanism with the decisive
// state in a differently named file, so the discovery challenge differs while the
// underlying defect stays one mechanism.

func TestP2BHeldOutMovedSource(t *testing.T) {
	c := fixtureVariant(t, "S7")
	var searchResult string
	run := runE2E(t, c, quotaRequirements(), "", 10, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		case 1:
			return ToolCallResponse(Call("search", ToolCodeSearch, map[string]any{"search_text": "Exhausted"})), nil
		case 2:
			searchResult = lastToolResult(req.Messages)
			return ToolCallResponse(Call("read-entry", ToolFileRead, map[string]any{"file_path": "internal/ledger/entry.go"})), nil
		case 3:
			return ToolCallResponse(findingFor(req, "R1.2", "internal/ledger/entry.go", ClaimViolation,
				"the entry keeps a persisted Exhausted flag that the sweep never clears")), nil
		default:
			return ToolCallResponse(submit("the entry stays exhausted after a sweep")), nil
		}
	})
	if !strings.Contains(searchResult, "internal/ledger/entry.go") {
		t.Fatalf("held-out search did not reach the moved source: %q", searchResult)
	}
	if got := statusOfID(t, run.result, "R1.2").Status; got != StatusViolated {
		t.Fatalf("R1.2 = %q", got)
	}
}

// TestP2BInsufficientEvidenceIsNotAViolation keeps the three unresolved facts
// apart: a requirement declared insufficient, a requirement never examined, and a
// requirement with a demonstrated violation.
