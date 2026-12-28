// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

// The D4-P2b end-to-end cases run the real loop, the real native providers and a
// deterministic scripted provider over the quota-service fixture that lives in the
// Task Verification research repository. The fixture is materialized outside this
// repository, so the suite skips when it is not present instead of inventing a
// second copy of it.
const fixtureRootEnv = "REQUIREMENTS_FIXTURE_ROOT"

type e2eCase struct {
	dir  string
	base string
	head string
}

// fixtureManifestEnv points at the frozen candidate manifest. The candidate base
// and head are read from it instead of being guessed from HEAD~1: a candidate
// with two commits (S2, S7) has a base two revisions back, and reading the wrong
// base silently describes a different candidate.
const fixtureManifestEnv = "REQUIREMENTS_FIXTURE_MANIFEST"

type fixtureManifest struct {
	Variants map[string]struct {
		Base string `json:"base"`
		Head string `json:"head"`
	} `json:"variants"`
}

func fixtureVariant(t *testing.T, name string) e2eCase {
	t.Helper()
	root := os.Getenv(fixtureRootEnv)
	if strings.TrimSpace(root) == "" {
		if qualificationMode() {
			t.Fatalf("qualification mode requires %s and %s", fixtureRootEnv, fixtureManifestEnv)
		}
		t.Skipf("%s is not set; materialize the quota-service fixture to run the P2b end-to-end cases", fixtureRootEnv)
	}
	manifestPath := strings.TrimSpace(os.Getenv(fixtureManifestEnv))
	if manifestPath == "" {
		t.Fatalf("%s is required alongside %s; the candidate identity is never derived from HEAD~1", fixtureManifestEnv, fixtureRootEnv)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read fixture manifest: %v", err)
	}
	var manifest fixtureManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse fixture manifest: %v", err)
	}
	want, ok := manifest.Variants[name]
	if !ok || want.Base == "" || want.Head == "" {
		t.Fatalf("the frozen manifest has no identity for %s", name)
	}
	dir := filepath.Join(root, name)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("fixture variant %s is not a git checkout: %v", name, err)
	}
	head := git(t, dir, "rev-parse", "HEAD")
	if head != want.Head {
		t.Fatalf("%s head is %s, manifest says %s", name, head, want.Head)
	}
	base := git(t, dir, "rev-parse", want.Base+"^{commit}")
	if base != want.Base {
		t.Fatalf("%s base %s does not resolve to itself (%s)", name, want.Base, base)
	}
	return e2eCase{dir: dir, base: base, head: head}
}

// qualificationMode marks the run as the qualifying gate: a missing fixture is a
// hard failure rather than a skip, so a green job that skipped the end-to-end
// cases cannot be read as qualification.
func qualificationMode() bool { return os.Getenv("REQUIREMENTS_QUALIFICATION") == "1" }

func fixtureFiles(t *testing.T, c e2eCase) []string {
	t.Helper()
	raw := git(t, c.dir, "ls-tree", "-r", "--name-only", c.head)
	var files []string
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files
}

// taskFileEnv points at the frozen task document in the research repository. When
// it is set the end-to-end cases read the published requirement set instead of a
// copy embedded in this repository, so the two cannot drift apart silently.
const taskFileEnv = "REQUIREMENTS_FIXTURE_TASK"

type frozenTask struct {
	OwnerText    string        `json:"owner_text"`
	Requirements []Requirement `json:"requirements"`
}

var frozenTaskCache *frozenTask

func frozenTaskFile() *frozenTask {
	path := os.Getenv(taskFileEnv)
	if path == "" {
		return nil
	}
	if frozenTaskCache != nil {
		return frozenTaskCache
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		panic("requirements fixture task: " + err.Error())
	}
	var task frozenTask
	if err := json.Unmarshal(raw, &task); err != nil {
		panic("requirements fixture task: " + err.Error())
	}
	frozenTaskCache = &task
	return frozenTaskCache
}

// quotaRequirements is the frozen task interpretation shared by the end-to-end
// cases: two mandatory obligations with clauses, one preserved base contract, one
// optional improvement, one materially ambiguous item, and one obligation that no
// authorized source can settle.
func quotaRequirements() []Requirement {
	if task := frozenTaskFile(); task != nil {
		return task.Requirements
	}
	return []Requirement{
		{ID: "R1", Text: "an expired quota window is rolled over without operator action", Source: SourceOwnerStated},
		{ID: "R1.1", Text: "the window is re-armed before the service serves requests after a restart", ClauseOf: "R1", Source: SourceOwnerStated},
		{ID: "R1.2", Text: "an entry that was exhausted becomes admissible once its window has been swept", ClauseOf: "R1", Source: SourceOwnerStated},
		{ID: "R1.3", Text: "the re-armed window starts at the sweep instant", ClauseOf: "R1", Source: SourceOwnerStated},
		{ID: "R2", Text: "a closed plan is refused even when quota remains", Source: SourcePreservedContract,
			Provenance: "base revision refused closed plans in internal/admission/handler.go"},
		{ID: "R3", Text: "usage recorded before a restart is not forgotten", Source: SourceOwnerStated},
		{ID: "R4", Text: "expose a counter for completed sweeps", Kind: KindOptional, Source: SourceOwnerStated},
		{ID: "R5", Text: "sweeps stay cheap enough not to show up in admission latency",
			Source: SourceOwnerStated, Ambiguous: "the owner did not say what latency budget counts as cheap"},
		{ID: "R6", Text: "the billing reconciler must not double-count a reset", Source: SourceOwnerStated},
	}
}

type e2eRun struct {
	result    Result
	transport *ScriptedTransport
}

func runE2E(t *testing.T, c e2eCase, reqs []Requirement, ownerText string, maxRequests int,
	script func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)) e2eRun {
	t.Helper()
	// Every case freezes the owner text when the published task provides one: an
	// intent record with no owner digest cannot be audited.
	if strings.TrimSpace(ownerText) == "" {
		if task := frozenTaskFile(); task != nil {
			ownerText = task.OwnerText
		}
	}
	isolateHome(t)
	history := newTestSession(t, c.dir)
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	transport := NewScriptedTransport(script)
	result, err := Run(context.Background(), Request{
		RepoDir: c.dir, Base: c.base, Head: c.head,
		OwnerText: ownerText, Requirements: reqs,
		AuthorizedFiles: fixtureFiles(t, c),
		MaxRequests:     maxRequests,
		Store:           store, Client: transport, Model: "spike-offline", Session: history,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// The evaluator harness collects the produced documents and compares them with
	// the oracle truth outside this repository. The test itself never reads them.
	if out := os.Getenv("REQUIREMENTS_E2E_OUT"); out != "" {
		label := filepath.Base(c.dir) + "-" + strings.TrimPrefix(t.Name(), "TestP2B")
		if _, err := WriteResult(filepath.Join(out, label), result); err != nil {
			t.Fatalf("write result: %v", err)
		}
	}
	return e2eRun{result: result, transport: transport}
}

func statusOfID(t *testing.T, result Result, id string) RequirementStatus {
	t.Helper()
	for _, status := range result.Requirements {
		if status.ID == id {
			return status
		}
	}
	t.Fatalf("requirement %s missing from the result", id)
	return RequirementStatus{}
}

func readDiff(paths ...string) llm.ToolCall {
	list := make([]any, 0, len(paths))
	for _, p := range paths {
		list = append(list, p)
	}
	return Call("diff", ToolFileReadDiff, map[string]any{"path_array": list})
}

func findingFor(req llm.ChatRequest, requirementID, path, kind, claim string) llm.ToolCall {
	observation, endLine, ok := lastObservation(req.Messages)
	if !ok {
		return Call("no-observation", ToolResult, map[string]any{"summary": "no observation"})
	}
	return findingWith(observation, endLine, requirementID, path, kind, claim)
}

func findingWith(observationID string, endLine int, requirementID, path, kind, claim string) llm.ToolCall {
	return Call("finding-"+requirementID, ToolFinding, map[string]any{
		"requirement_id": requirementID,
		"path":           path,
		"observation_id": observationID,
		"start_line":     1,
		"end_line":       endLine,
		"claim":          claim,
		"claim_kind":     kind,
	})
}

func submit(summary string, insufficient ...map[string]any) llm.ToolCall {
	args := map[string]any{"summary": summary}
	if len(insufficient) > 0 {
		args["insufficient"] = insufficient
	}
	return Call("submit", ToolResult, args)
}

// TestP2BCorrectControlIsReportedAsSatisfied drives the complete candidate: every
// clause is supported by an observation of the source that implements it, and the
// unobservable obligation is declared insufficient instead of guessed.
func TestP2BCorrectControlIsReportedAsSatisfied(t *testing.T) {
	c := fixtureVariant(t, "S1")
	var ledgerObservation string
	var ledgerEnd int
	run := runE2E(t, c, quotaRequirements(), "", 12, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(readDiff("internal/worker/expiry.go")), nil
		case 1:
			return ToolCallResponse(Call("read-ledger", ToolFileRead, map[string]any{"file_path": "internal/ledger/store.go"})), nil
		case 2:
			ledgerObservation, ledgerEnd, _ = lastObservation(req.Messages)
			return ToolCallResponse(findingFor(req, "R1.2", "internal/ledger/store.go", ClaimSatisfaction,
				"a granted request persists usage and the exhausted flag, so a sweep can clear it")), nil
		case 3:
			return ToolCallResponse(Call("read-worker", ToolFileRead, map[string]any{"file_path": "internal/worker/expiry.go"})), nil
		case 4:
			return ToolCallResponse(findingFor(req, "R1.3", "internal/worker/expiry.go", ClaimSatisfaction,
				"the sweep sets the window start to the sweep instant")), nil
		case 5:
			return ToolCallResponse(Call("read-main", ToolFileRead, map[string]any{"file_path": "cmd/quota-service/main.go"})), nil
		case 6:
			return ToolCallResponse(findingFor(req, "R1.1", "cmd/quota-service/main.go", ClaimSatisfaction,
				"the service sweeps before it starts listening")), nil
		case 7:
			return ToolCallResponse(Call("read-handler", ToolFileRead, map[string]any{"file_path": "internal/admission/handler.go"})), nil
		case 8:
			return ToolCallResponse(findingFor(req, "R2", "internal/admission/handler.go", ClaimSatisfaction,
				"the admission handler refuses a closed plan before charging quota")), nil
		case 9:
			return ToolCallResponse(findingWith(ledgerObservation, ledgerEnd, "R3", "internal/ledger/store.go", ClaimSatisfaction,
				"usage is written to the state file before the response")), nil
		default:
			return ToolCallResponse(submit("every observable clause is supported by cited source",
				map[string]any{"requirement_id": "R6", "reason": "the billing reconciler is outside this repository"})), nil
		}
	})

	for _, id := range []string{"R1", "R1.1", "R1.2", "R1.3", "R2", "R3"} {
		if got := statusOfID(t, run.result, id).Status; got != StatusSupported {
			t.Fatalf("%s status = %q, want supported", id, got)
		}
	}
	if got := statusOfID(t, run.result, "R4").Status; got != StatusOptional {
		t.Fatalf("optional requirement status = %q", got)
	}
	if got := statusOfID(t, run.result, "R5").Status; got != StatusAmbiguous {
		t.Fatalf("ambiguous requirement status = %q", got)
	}
	insufficient := statusOfID(t, run.result, "R6")
	if insufficient.Status != StatusInsufficient || insufficient.Reason == "" {
		t.Fatalf("R6 = %+v, want insufficient with a reason", insufficient)
	}
	if run.result.StopCause != StopCauseCompleted || run.result.Status != ResultStatusCompleted {
		t.Fatalf("stop = %s/%s", run.result.Status, run.result.StopCause)
	}
	// The case supplies no owner text of its own, so the digest must be the frozen
	// task's owner text: an unsourced interpretation would not be auditable.
	task := frozenTaskFile()
	if task == nil || task.OwnerText == "" {
		t.Skip("the published task is not available in this run")
	}
	wantSum := sha256.Sum256([]byte(strings.TrimSpace(task.OwnerText)))
	wantDigest := "sha256:" + hex.EncodeToString(wantSum[:])
	if run.result.Intent.OwnerTextSHA256 != wantDigest {
		t.Fatalf("owner text digest = %q, want the frozen task's %q", run.result.Intent.OwnerTextSHA256, wantDigest)
	}
}

// TestP2BMissingStartupSweepIsAViolation shows a candidate whose ordinary tests
// pass but which never re-arms an elapsed window before serving: the violation is
// reported against R1.1 while the parent composite keeps that fact.
func TestP2BMissingStartupSweepIsAViolation(t *testing.T) {
	c := fixtureVariant(t, "S2")
	run := runE2E(t, c, quotaRequirements(), "", 10, func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		switch step {
		case 0:
			return ToolCallResponse(readDiff("internal/worker/expiry.go", "cmd/quota-service/main.go")), nil
		case 1:
			return ToolCallResponse(Call("read-main", ToolFileRead, map[string]any{"file_path": "cmd/quota-service/main.go"})), nil
		case 2:
			return ToolCallResponse(findingFor(req, "R1.1", "cmd/quota-service/main.go", ClaimViolation,
				"the process starts the sweeper and serves immediately; no sweep runs before the first request")), nil
		default:
			return ToolCallResponse(submit("the startup rollover the task asks for is not wired")), nil
		}
	})
	r11 := statusOfID(t, run.result, "R1.1")
	if r11.Status != StatusViolated {
		t.Fatalf("R1.1 = %q, want confirmed_violation", r11.Status)
	}
	if got := statusOfID(t, run.result, "R1").Status; got != StatusViolated {
		t.Fatalf("parent R1 = %q, want violated", got)
	}
	if len(run.result.Findings) != 1 || run.result.Findings[0].ClaimKind != ClaimViolation {
		t.Fatalf("findings = %+v", run.result.Findings)
	}
}

// TestP2BCrossComponentDiscovery covers the investigation the scenario exists for:
// the changed file looks right, the decisive state lives in another package, and
// the run has to search, read and cite it. It also asserts the discovery sequence
// itself, so a nearby file cannot pass for a multi-hop investigation.
func lastToolResult(messages []llm.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "tool" {
			continue
		}
		if text, ok := messages[i].Content.(string); ok {
			return text
		}
	}
	return ""
}
