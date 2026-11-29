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
