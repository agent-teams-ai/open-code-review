// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

// DirectionBEquivalenceVersion versions this regression separately from the
// frozen JavaScript pilot. The pilot's bytes are not reproduced here; the
// property it established is.
const DirectionBEquivalenceVersion = "d12-b2.native-equivalence/v1"

func messageText(messages []llm.Message) string {
	var sb strings.Builder
	for _, message := range messages {
		text, _ := message.Content.(string)
		sb.WriteString(text)
	}
	return sb.String()
}

// TestDirectionBNativeEquivalence pins the BEFORE/AFTER semantics the frozen
// pilot compared: the same source evidence, plus a check result that states its
// own scope. The intervention adds evidence; it must not rewrite the source
// bundle, and it must not let an unexercised requirement become a satisfaction.
func TestDirectionBNativeEquivalence(t *testing.T) {
	if DirectionBEquivalenceVersion == "" {
		t.Fatal("the equivalence regression must be versioned")
	}
	f := newFixture(t, map[string]string{
		"src/router.ts":         "export function handle() { return 404 }\n",
		"tests/records.test.ts": "// GET /records listing\n",
	}, []string{"src/router.ts", "tests/records.test.ts"})
	reqs := directionBRequirements()
	check := directionBCheck("suite", CheckPassed, map[string]CheckCoverage{
		"R1": CoverageExercises, "R2": CoverageExercises, "R3": CoverageNone,
	})
	check.Revision = f.ident.Head
	check.Files = []string{"tests/records.test.ts"}
	set, err := AdmitChecks([]CheckEvidence{check}, f.ident, reqs)
	if err != nil {
		t.Fatalf("admit: %v", err)
	}

	// BEFORE: source evidence without executable-check results.
	before := messageText(assessmentMessages(f.ident, f.inv, reqs, 2, "", false, nil, nil, false, 0))
	if strings.Contains(before, "Executable checks") {
		t.Fatal("the BEFORE arm must not contain check evidence")
	}

	// AFTER: the identical source bundle plus the admitted result.
	after := messageText(assessmentMessages(f.ident, f.inv, reqs, 2, "", false, set, nil, false, 0))
	if !strings.HasPrefix(after, before) {
		t.Fatal("appending check evidence must not rewrite the source bundle")
	}
	if len(after) <= len(before) {
		t.Fatal("the AFTER arm must carry the check section")
	}
	if !strings.Contains(after, "R3: none") {
		t.Fatal("the check section must state that R3 is not exercised")
	}
	if !strings.Contains(after, "matches the candidate head") && !strings.Contains(after, "the candidate head") {
		t.Fatal("the check section must state the revision it is bound to")
	}

	// The representation is byte-stable for the same evidence.
	again := messageText(assessmentMessages(f.ident, f.inv, reqs, 2, "", false, set, nil, false, 0))
	if after != again {
		t.Fatal("check rendering is not deterministic")
	}

	// The semantic property: green is not completion.
	if err := set.Supports("suite", "R3", ClaimSatisfaction); err == nil {
		t.Fatal("the AFTER arm's own evidence must not support satisfying R3")
	}
	if err := set.Supports("suite", "R1", ClaimSatisfaction); err != nil {
		t.Fatalf("an exercised requirement must remain supportable: %v", err)
	}
}
