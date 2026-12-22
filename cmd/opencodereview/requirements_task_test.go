// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTask(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "task.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A task file is the only requirement source that preserves structure. The parse
// must keep clause links, optionality, ambiguity and provenance intact rather than
// flattening them into id/text pairs.
func TestParseTaskFilePreservesStructure(t *testing.T) {
	path := writeTask(t, `{
	  "id": "d4-p2b-quota-rollover",
	  "owner_text": "Roll the window over. A sweep counter would be nice. Keep sweeps cheap.",
	  "requirements": [
	    {"id": "R1", "text": "Expired window is rolled over.", "kind": "mandatory", "source": "owner_stated"},
	    {"id": "R1.1", "text": "Re-armed before serving.", "kind": "mandatory", "source": "owner_stated", "clause_of": "R1"},
	    {"id": "R2", "text": "Closed plan refused.", "kind": "mandatory", "source": "preserved_contract", "provenance": "base refused it in internal/admission/handler.go"},
	    {"id": "R4", "text": "Counter for sweeps.", "kind": "optional", "source": "owner_stated"},
	    {"id": "R5", "text": "Cheap sweeps.", "kind": "mandatory", "source": "owner_stated", "ambiguity": "cheap is unstated"},
	    {"id": "R6", "text": "Billing reconciler.", "kind": "mandatory", "source": "evaluator_supplied", "provenance": "evaluator hypothesis"}
	  ]
	}`)
	ownerText, requirements, err := loadRequirements(path, nil)
	if err != nil {
		t.Fatalf("loadRequirements: %v", err)
	}
	if !strings.Contains(ownerText, "sweep counter") {
		t.Errorf("owner text = %q", ownerText)
	}
	if len(requirements) != 6 {
		t.Fatalf("requirements = %d, want 6", len(requirements))
	}
	if requirements[1].ClauseOf != "R1" {
		t.Errorf("clause link lost: %+v", requirements[1])
	}
	if requirements[3].Kind != "optional" {
		t.Errorf("optionality lost: %+v", requirements[3])
	}
	if requirements[4].Ambiguous == "" {
		t.Errorf("ambiguity lost: %+v", requirements[4])
	}
	if requirements[2].Provenance == "" || requirements[5].Source != "evaluator_supplied" {
		t.Errorf("provenance lost: %+v %+v", requirements[2], requirements[5])
	}
}

func TestLoadRequirementsRefusesAmbiguousSources(t *testing.T) {
	path := writeTask(t, `{"owner_text":"t","requirements":[{"id":"R1","text":"x"}]}`)
	if _, _, err := loadRequirements(path, []string{"R2=y"}); err == nil {
		t.Fatal("task file plus --requirement must be refused")
	}
	if _, _, err := loadRequirements(writeTask(t, `{"requirements":[{"id":"R1","text":"x"}]}`), nil); err == nil {
		t.Fatal("a task file without owner_text must be refused")
	}
	// A task file with the owner's words and no requirement set is the derived
	// mode: it loads, with an empty requirement list, rather than being refused.
	if ownerText, derived, err := loadRequirements(writeTask(t, `{"owner_text":"t","requirements":[]}`), nil); err != nil || ownerText != "t" || len(derived) != 0 {
		t.Fatalf("a task file without requirements must load as a derived task: owner=%q derived=%d err=%v", ownerText, len(derived), err)
	}
	if _, _, err := loadRequirements(writeTask(t, `{"owner_text":"t","requirements":[{"id":"R1","text":"a"},{"id":"R1","text":"b"}]}`), nil); err == nil {
		t.Fatal("a duplicated requirement id must be refused")
	}
	if _, _, err := loadRequirements(writeTask(t, `{"owner_text":"t","requirements":[{"id":"R1","text":"a","knd":"optional"}]}`), nil); err == nil {
		t.Fatal("an unknown requirement field must be refused rather than silently dropped")
	}
	// The frozen document carries metadata the CLI does not use; it must still load.
	if _, _, err := loadRequirements(writeTask(t, `{"id":"d4","frozen_at":"2026-11-28T21:00:00Z","owner_text":"t","requirements":[{"id":"R1","text":"a"}],"candidate_repository":"quota-service"}`), nil); err != nil {
		t.Fatalf("frozen task metadata rejected: %v", err)
	}
	if _, _, err := loadRequirements(filepath.Join(t.TempDir(), "absent.json"), nil); err == nil {
		t.Fatal("a missing task file must be refused")
	}
}
