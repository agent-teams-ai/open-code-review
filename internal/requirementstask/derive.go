// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
)

// Derived intent: the owner supplies one sentence, not a checklist.
//
// The same loop that investigates a supplied requirement set also accepts a task
// with no requirement set at all. In that mode the obligations do not exist until
// the investigation states them, so the run has to record its own interpretation
// before it may judge anything. The declaration is a tool call, not a second
// engine: it uses the same observations, the same validator and the same result
// document as the supplied-intent path, and the frozen interpretation it produces
// is the same IntentRecord the P3 runs were launched with.
const (
	// ToolIntent declares (or revises) the interpretation. It is offered only in
	// derived mode: when a caller supplies the requirement set, letting the run
	// restate it would turn the supplied set into advice.
	ToolIntent = "declare_intent"

	// MaxDeclaredRequirements bounds one interpretation. The bound is not a cost
	// control. An unbounded list is a way to be right about everything after the
	// fact, and the study is about what the task actually asks for.
	MaxDeclaredRequirements = 12

	// MaxIntentVersions bounds the revision history. Two revisions are enough to
	// record a discovered contract or a recognised ambiguity; a third is the last
	// chance before the interpretation is clearly being tuned against the
	// candidate it is supposed to judge.
	MaxIntentVersions = 3

	maxRequirementText = 400
	minBasisQuote      = 12
)

// Sources a derived obligation may claim. They reuse the frozen provenance
// vocabulary: owner_stated, preserved_contract and implied.
const (
	sourceNecessaryImplication = "necessary_implication"
)

// toolOutcome wraps an admitted body as a tool outcome. The declaration tool
// never completes the loop: it freezes state and the investigation continues.
func toolOutcome(content string) llmloop.ToolOutcome {
	return llmloop.ToolOutcome{Content: content}
}

// IntentToolDef describes the declaration tool. The schema is deliberately flat:
// one obligation per object, with the words it rests on, so a declaration cannot
// hide a set of claims inside a paragraph.
func IntentToolDef() llm.ToolDef {
	return llm.ToolDef{
		Type: "function",
		Function: llm.FunctionDef{
			Name:        ToolIntent,
			Description: "Freeze the obligations the owner task requires before judging the candidate. Call once with the derived set; call again only to revise it with evidence and a reason.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"requirements": map[string]any{
						"type":        "array",
						"description": "Every obligation this task requires, including the ones it implies. Restate the whole set on a revision.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":          map[string]any{"type": "string", "description": "stable short id, e.g. R1 or R1.1"},
								"text":        map[string]any{"type": "string", "description": "the obligation, as one behaviour"},
								"kind":        map[string]any{"type": "string", "enum": []string{KindMandatory, KindOptional}},
								"source":      map[string]any{"type": "string", "enum": []string{SourceOwnerStated, SourcePreservedContract, SourceImplied}, "description": "owner_stated quotes the owner, preserved_contract cites base behaviour, implied cites why the goal needs it"},
								"basis":       map[string]any{"type": "string", "description": "verbatim owner words, required for owner_stated"},
								"evidence_id": map[string]any{"type": "string", "description": "observation id, required for preserved_contract (base-side) and implied"},
								"clause_of":   map[string]any{"type": "string", "description": "parent obligation id when this is one clause of a composite obligation"},
								"ambiguity":   map[string]any{"type": "string", "description": "what the owner left open, when a material choice is not determined"},
							},
							"required": []string{"id", "text", "source"},
						},
					},
					"revises":         map[string]any{"type": "string", "description": "the frozen digest this declaration replaces, on a revision"},
					"revision_reason": map[string]any{"type": "string", "description": "what evidence changed the interpretation, on a revision"},
				},
				"required": []string{"requirements"},
			},
		},
	}
}

// intentGate refuses to record findings or submit a result while a derived task
// has no frozen interpretation. This is what makes the interpretation precede the
// assessment instead of being reconstructed from it.
func (e *Executor) intentGate() (llmloop.ToolOutcome, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.derive || len(e.intentVersions) > 0 {
		return llmloop.ToolOutcome{}, false
	}
	return toolOutcome(Admit(StatusRejected,
		"no interpretation is frozen yet: this task was launched with no requirement inventory, so call declare_intent with the obligations the owner task requires before recording findings or submitting")), true
}

// IntentVersion is one frozen interpretation. Versions are append-only: a later
// declaration may add obligations or record a newly discovered ambiguity, but it
// may not delete an obligation or silently reword one that already has evidence
// against it.
type IntentVersion struct {
	Version      int           `json:"version"`
	Digest       string        `json:"digest"`
	FrozenAt     string        `json:"frozen_at"`
	Revises      string        `json:"revises,omitempty"`
	Reason       string        `json:"reason,omitempty"`
	Requirements []Requirement `json:"requirements"`
}

// enableDerivation switches the executor into derived-intent mode. It is called
// once, before the loop starts.
func (e *Executor) enableDerivation(ownerText string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.derive = true
	e.ownerText = strings.TrimSpace(ownerText)
}

// intentState reports the current frozen interpretation digest, if any.
func (e *Executor) intentState() (string, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.intentDigest, len(e.intentVersions)
}

// derivedIntent returns the interpretation the run froze, with every version it
// passed through. The boolean is false when no declaration was accepted, which is
// itself a fact about the run rather than an empty requirement set.
func (e *Executor) derivedIntent() (IntentRecord, []IntentVersion, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.intentVersions) == 0 {
		return IntentRecord{}, nil, false
	}
	specs := make([]Requirement, 0, len(e.order))
	for _, id := range e.order {
		specs = append(specs, e.specs[id])
	}
	record, err := freezeIntent(e.ownerText, specs, time.Now())
	if err != nil {
		// freezeIntent already accepted this set when the declaration was
		// admitted; a failure here would mean the stored set drifted, so report
		// the versions without inventing a record.
		return IntentRecord{Derived: true, Versions: append([]IntentVersion(nil), e.intentVersions...)}, e.intentVersions, true
	}
	record.Derived = true
	record.Versions = append([]IntentVersion(nil), e.intentVersions...)
	return record, e.intentVersions, true
}

// declareIntent validates a model-authored interpretation and freezes it. Every
// rule the supplied-intent path enforces (kinds, provenance, clause policy) is
// applied to the merged set by freezeIntent, so a derived interpretation cannot
// use a vocabulary the frozen results do not already have.
