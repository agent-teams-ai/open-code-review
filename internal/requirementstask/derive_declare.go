// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/llmloop"
)

func (e *Executor) declareIntent(ctx context.Context, args map[string]any) llmloop.ToolOutcome {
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
		if err := e.bindProvenance(ctx, req, ownerText); err != nil {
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
