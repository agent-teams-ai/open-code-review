// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"strings"

	"github.com/alibaba/open-code-review/internal/llm"
)

func (e *Executor) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

func (e *Executor) requirementStatuses() []RequirementStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]RequirementStatus, 0, len(e.order))
	for _, id := range e.order {
		status := *e.reqs[id]
		status.Rejected = append([]string(nil), status.Rejected...)
		status.Findings = append([]string(nil), status.Findings...)
		status.Clauses = append([]string(nil), status.Clauses...)
		out = append(out, status)
	}
	return out
}

func (e *Executor) rejectedReasons() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.rejected...)
}

func initialMessages(identity Identity, inventory *Inventory, requirements []Requirement, maxRequests int, ownerText string, derive bool) []llm.Message {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Candidate: repository %s at commit %s", identity.Repository, identity.Head))
	if identity.Base != "" {
		sb.WriteString(fmt.Sprintf(", base %s", identity.Base))
	}
	sb.WriteString(fmt.Sprintf(" (candidate id %s).\n", identity.Digest))
	// The owner's own words travel with the interpretation, so the investigation
	// can tell what was asked from what an evaluator added. Without this the model
	// would only see a curated obligation list and could not distinguish the two.
	if strings.TrimSpace(ownerText) != "" {
		sb.WriteString("\nOwner task (verbatim, as supplied):\n")
		sb.WriteString(strings.TrimSpace(ownerText))
		if derive {
			sb.WriteString("\n" + intentPrompt + "\n")
		} else {
			sb.WriteString("\nThe requirements below are the frozen interpretation supplied with that task. ")
			sb.WriteString("Investigate them against the candidate; nothing in the candidate may widen or narrow them.\n")
		}
	}
	sb.WriteString("\nAuthorized sources (the only files you may read, find or search):\n")
	for _, name := range inventory.Files() {
		sb.WriteString("  - " + name + "\n")
	}
	sb.WriteString(fmt.Sprintf("\nRequests available (final submission included): %d. One request is always reserved for the final submission.\n", maxRequests))
	if derive {
		sb.WriteString("\nRequirements: none supplied. Derive them with declare_intent before any finding.\n")
		return []llm.Message{llm.NewTextMessage("user", sb.String())}
	}
	sb.WriteString("\nRequirements:\n")
	for _, req := range requirements {
		annotations := make([]string, 0, 3)
		if req.ClauseOf != "" {
			annotations = append(annotations, "clause of "+req.ClauseOf)
		}
		if req.Kind == KindOptional {
			annotations = append(annotations, "optional: advice, never a violation")
		}
		if req.Source == SourcePreservedContract {
			annotations = append(annotations, "accepted base behaviour that must be preserved")
		}
		if req.Ambiguous != "" {
			annotations = append(annotations, "ambiguous: "+req.Ambiguous)
		}
		switch req.Source {
		case SourceOwnerStated, "":
			annotations = append(annotations, "owner-stated")
		case SourcePreservedContract:
			if req.Provenance != "" {
				annotations = append(annotations, "provenance: "+req.Provenance)
			}
		case SourceImplied:
			if req.Provenance != "" {
				annotations = append(annotations, "implied by the owner task, provenance: "+req.Provenance)
			}
		case SourceEvaluatorSupplied:
			if req.Provenance != "" {
				annotations = append(annotations, "evaluator-supplied, not stated in the owner task (provenance: "+req.Provenance+"); assess it and do not report it as owner-stated")
			} else {
				annotations = append(annotations, "evaluator-supplied, not stated in the owner task; assess it and do not report it as owner-stated")
			}
		}
		suffix := ""
		if len(annotations) > 0 {
			suffix = " (" + strings.Join(annotations, "; ") + ")"
		}
		sb.WriteString(fmt.Sprintf("  [%s] %s%s\n", req.ID, req.Text, suffix))
	}
	return []llm.Message{
		llm.NewTextMessage("system", systemPrompt),
		llm.NewTextMessage("user", sb.String()),
	}
}
