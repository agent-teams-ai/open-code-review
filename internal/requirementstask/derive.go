// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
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
func (e *Executor) declareIntent(args map[string]any) llmloop.ToolOutcome {
	declared, err := decodeDeclaration(args["requirements"])
	if err != nil {
		return toolOutcome(Admit(StatusRejected, err.Error()))
	}

	e.mu.Lock()
	derive := e.derive
	ownerText := e.ownerText
	versions := len(e.intentVersions)
	lastDigest := e.intentDigest
	previous := make([]Requirement, 0, len(e.order))
	previousFindings := make(map[string]int, len(e.order))
	for _, id := range e.order {
		previous = append(previous, e.specs[id])
		previousFindings[id] = len(e.reqs[id].Findings)
	}
	e.mu.Unlock()

	if !derive {
		return toolOutcome(Admit(StatusRejected, "this task was launched with a supplied requirement set; declare_intent is not available"))
	}
	if versions >= MaxIntentVersions {
		return toolOutcome(Admit(StatusRejected, fmt.Sprintf("the interpretation is already frozen at version %d and cannot be declared again", versions)))
	}
	if versions == 0 {
		if strings.TrimSpace(stringArg(args, "revises")) != "" {
			return toolOutcome(Admit(StatusRejected, "there is no earlier interpretation to revise"))
		}
	} else {
		if stringArg(args, "revises") != lastDigest {
			return toolOutcome(Admit(StatusRejected, fmt.Sprintf("a revision must name the interpretation it replaces: revises=%s", lastDigest)))
		}
		if strings.TrimSpace(stringArg(args, "revision_reason")) == "" {
			return toolOutcome(Admit(StatusRejected, "a revision needs revision_reason: say what evidence changed the interpretation"))
		}
	}
	if len(declared) == 0 {
		return toolOutcome(Admit(StatusRejected, "declare at least one obligation the owner task requires"))
	}
	if len(declared) > MaxDeclaredRequirements {
		return toolOutcome(Admit(StatusRejected, fmt.Sprintf("%d obligations declared; at most %d fit one interpretation", len(declared), MaxDeclaredRequirements)))
	}

	// A revision restates the set. Dropping an obligation would erase the thing
	// the earlier version promised to assess, so it is refused rather than
	// diffed away.
	declaredIDs := make(map[string]bool, len(declared))
	for _, req := range declared {
		declaredIDs[req.ID] = true
	}
	for _, prev := range previous {
		if !declaredIDs[prev.ID] {
			return toolOutcome(Admit(StatusRejected, fmt.Sprintf("a revision may not drop obligation %s; keep it and mark it ambiguous or insufficient if the evidence changed", prev.ID)))
		}
	}

	mandatory := 0
	for i := range declared {
		req := &declared[i]
		req.ID = strings.TrimSpace(req.ID)
		req.Text = strings.TrimSpace(req.Text)
		if req.ID == "" || req.Text == "" {
			return toolOutcome(Admit(StatusRejected, "every obligation needs a non-empty id and text"))
		}
		if len(req.Text) > maxRequirementText {
			return toolOutcome(Admit(StatusRejected, fmt.Sprintf("obligation %s is longer than %d characters; state one obligation, not a paragraph", req.ID, maxRequirementText)))
		}
		switch req.Kind {
		case "":
			req.Kind = KindMandatory
		case KindMandatory, KindOptional:
		default:
			return toolOutcome(Admit(StatusRejected, fmt.Sprintf("obligation %s has unknown kind %q (mandatory or optional)", req.ID, req.Kind)))
		}
		if req.Kind == KindMandatory {
			mandatory++
		}
		source, err := normalizeDerivedSource(req.Source)
		if err != nil {
			return toolOutcome(Admit(StatusRejected, fmt.Sprintf("obligation %s: %v", req.ID, err)))
		}
		req.Source = source
		if err := e.bindProvenance(req, ownerText); err != nil {
			return toolOutcome(Admit(StatusRejected, fmt.Sprintf("obligation %s: %v", req.ID, err)))
		}
	}
	if mandatory == 0 {
		return toolOutcome(Admit(StatusRejected, "an interpretation with no mandatory obligation cannot be assessed; declare what the owner asked for"))
	}

	merged := mergeDeclarations(previous, declared)
	record, err := freezeIntent(ownerText, merged, time.Now())
	if err != nil {
		return toolOutcome(Admit(StatusRejected, err.Error()))
	}
	digest := intentDigest(record, merged, stringArg(args, "revises"), stringArg(args, "revision_reason"))
	version := IntentVersion{
		Version: versions + 1, Digest: digest, FrozenAt: record.FrozenAt,
		Revises: stringArg(args, "revises"), Reason: strings.TrimSpace(stringArg(args, "revision_reason")),
		Requirements: merged,
	}

	// Refuse the two ways a late revision could launder a finding: rewording the
	// obligation already violated, or declaring ambiguous what was demonstrated.
	for _, req := range declared {
		if previousFindings[req.ID] == 0 {
			continue
		}
		for _, prev := range previous {
			if prev.ID != req.ID {
				continue
			}
			if prev.Text != req.Text || prev.Kind != req.Kind || prev.Source != req.Source {
				return toolOutcome(Admit(StatusRejected, fmt.Sprintf("obligation %s already has evidence recorded against it; a revision may refine the set but may not reword it", req.ID)))
			}
			if req.Ambiguous != "" && prev.Ambiguous == "" {
				return toolOutcome(Admit(StatusRejected, fmt.Sprintf("obligation %s already has evidence recorded against it; ambiguity cannot be introduced after the fact", req.ID)))
			}
		}
	}

	e.mu.Lock()
	e.intentVersions = append(e.intentVersions, version)
	e.intentDigest = digest
	statuses := make([]RequirementStatus, 0, len(merged))
	for _, req := range merged {
		status, ok := e.reqs[req.ID]
		if !ok {
			status = &RequirementStatus{ID: req.ID, Kind: req.Kind}
			e.reqs[req.ID] = status
		}
		status.Text, status.Kind, status.Source = req.Text, req.Kind, req.Source
		status.ClauseOf, status.Ambiguity = req.ClauseOf, req.Ambiguous
		e.specs[req.ID] = req
		statuses = append(statuses, *status)
	}
	e.order = e.order[:0]
	for _, req := range merged {
		e.order = append(e.order, req.ID)
	}
	e.mu.Unlock()

	var body strings.Builder
	fmt.Fprintf(&body, "intent v%d frozen: %s\n", version.Version, digest)
	fmt.Fprintf(&body, "%d mandatory, %d optional, %d ambiguous, %d clauses\n",
		len(record.Mandatory), len(record.Optional), len(record.Ambiguous), len(record.Clauses))
	body.WriteString("These are now the obligations you must assess. Findings may only cite these ids:\n")
	for _, req := range merged {
		body.WriteString("  - " + req.ID + " [" + req.Kind + ", " + req.Source + "] " + req.Text + "\n")
	}
	return toolOutcome(Admit(StatusComplete, body.String()))
}

// decodeDeclaration turns the tool arguments into requirement records. Unknown
// keys are refused: a misspelled provenance field would otherwise be dropped and
// the obligation would lose the reason it exists.
func decodeDeclaration(raw any) ([]Requirement, error) {
	if raw == nil {
		return nil, fmt.Errorf("requirements is required: a list of {id, text, kind, source, basis, evidence_id, clause_of, ambiguity}")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("requirements is not encodable: %w", err)
	}
	var declared []Requirement
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&declared); err != nil {
		return nil, fmt.Errorf("requirements must be a list of {id, text, kind, source, basis, evidence_id, clause_of, ambiguity}: %w", err)
	}
	return declared, nil
}

// normalizeDerivedSource accepts the frozen vocabulary plus the wording the
// prompt uses, and refuses anything else.
func normalizeDerivedSource(source string) (string, error) {
	switch strings.TrimSpace(source) {
	case SourceOwnerStated:
		return SourceOwnerStated, nil
	case SourcePreservedContract:
		return SourcePreservedContract, nil
	case SourceImplied:
		return SourceImplied, nil
	case sourceNecessaryImplication:
		return SourceImplied, nil
	case "":
		return "", fmt.Errorf("source is required (owner_stated, preserved_contract or implied)")
	default:
		return "", fmt.Errorf("unknown source %q (owner_stated, preserved_contract or implied)", source)
	}
}

// bindProvenance attaches the evidence a derived obligation must carry. The rules
// are the point of the seam: an owner-stated obligation has to quote the owner,
// and a claim about existing behaviour has to cite a base-side observation that
// was actually seen in this run.
func (e *Executor) bindProvenance(req *Requirement, ownerText string) error {
	switch req.Source {
	case SourceOwnerStated:
		quote := strings.TrimSpace(req.Basis)
		if len([]rune(quote)) < minBasisQuote {
			return fmt.Errorf("owner_stated needs basis: the owner's words you rely on, quoted verbatim (at least %d characters)", minBasisQuote)
		}
		if ownerText == "" {
			return fmt.Errorf("owner_stated is impossible: this task carries no owner text")
		}
		if !containsQuote(ownerText, quote) {
			return fmt.Errorf("basis %q does not appear in the owner task; quote the owner's words, do not paraphrase them", quote)
		}
		req.Provenance = "owner text: \"" + quote + "\""
		return nil
	case SourcePreservedContract:
		obs, err := e.requireObservation(req.EvidenceID, true)
		if err != nil {
			return fmt.Errorf("preserved_contract %w", err)
		}
		req.Provenance = fmt.Sprintf("base revision %s at %s lines %d-%d, observed as %s",
			obs.Revision, obs.Path, obs.StartLine, obs.EndLine, obs.ID)
		return nil
	case SourceImplied:
		obs, err := e.requireObservation(req.EvidenceID, false)
		if err != nil {
			return fmt.Errorf("implied %w", err)
		}
		req.Provenance = fmt.Sprintf("necessary for the stated goal, grounded in %s at %s lines %d-%d",
			obs.ID, obs.Path, obs.StartLine, obs.EndLine)
		return nil
	}
	return nil
}

// requireObservation resolves an evidence id. A preserved contract must come from
// the base side: claiming that head-side code is "existing behaviour" would let
// the candidate define the contract it is judged against.
func (e *Executor) requireObservation(id string, baseSide bool) (Observation, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return Observation{}, fmt.Errorf("needs evidence_id: the observation that shows it")
	}
	obs, ok := e.obs.Get(trimmed)
	if !ok {
		return Observation{}, fmt.Errorf("cites %q, which is not an observation of this run", trimmed)
	}
	if baseSide && obs.Side != "old" {
		return Observation{}, fmt.Errorf("cites a %s-side observation (%s); existing behaviour has to be read from the base revision with side=old", obs.Side, obs.Path)
	}
	return obs, nil
}

// containsQuote reports whether the owner's words appear in the owner text after
// whitespace and case are normalised. Punctuation is kept: a quote that only
// matches by dropping punctuation is a paraphrase the owner did not write.
func containsQuote(ownerText, quote string) bool {
	return strings.Contains(normalizeProse(ownerText), normalizeProse(quote))
}

func normalizeProse(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// mergeDeclarations applies a declaration to the previous version. Existing ids
// keep their evidence history; new ids are appended in the declared order.
func mergeDeclarations(previous, declared []Requirement) []Requirement {
	byID := make(map[string]Requirement, len(previous)+len(declared))
	order := make([]string, 0, len(previous)+len(declared))
	for _, req := range previous {
		byID[req.ID] = req
		order = append(order, req.ID)
	}
	for _, req := range declared {
		if _, exists := byID[req.ID]; !exists {
			order = append(order, req.ID)
		}
		byID[req.ID] = req
	}
	sort.Strings(order)
	merged := make([]Requirement, 0, len(order))
	for _, id := range order {
		merged = append(merged, byID[id])
	}
	return merged
}

// intentDigest identifies one frozen interpretation, including the revision it
// replaces and the reason. Two declarations that differ only in why they changed
// are different versions of the intent.
func intentDigest(record IntentRecord, reqs []Requirement, revises, reason string) string {
	payload := struct {
		OwnerTextSHA256 string        `json:"owner_text_sha256"`
		Revises         string        `json:"revises,omitempty"`
		Reason          string        `json:"reason,omitempty"`
		Requirements    []Requirement `json:"requirements"`
	}{record.OwnerTextSHA256, revises, strings.TrimSpace(reason), reqs}
	encoded, _ := json.Marshal(payload)
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:])
}
