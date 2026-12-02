// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"strings"

	"github.com/alibaba/open-code-review/internal/llmloop"
)

func (e *Executor) submitFinding(args map[string]any) llmloop.ToolOutcome {
	if blocked, stop := e.intentGate(); stop {
		return blocked
	}
	draft := FindingDraft{
		RequirementID: stringArg(args, "requirement_id"),
		EvidenceKind:  stringArg(args, "evidence_kind"),
		CheckID:       stringArg(args, "check_id"),
		Path:          stringArg(args, "path"),
		Revision:      stringArg(args, "revision"),
		ObservationID: stringArg(args, "observation_id"),
		StartLine:     intArg(args, "start_line"),
		EndLine:       intArg(args, "end_line"),
		Claim:         stringArg(args, "claim"),
		ClaimKind:     stringArg(args, "claim_kind"),
	}
	e.mu.Lock()
	specs := make(map[string]Requirement, len(e.specs))
	for id, spec := range e.specs {
		specs[id] = spec
	}
	e.mu.Unlock()
	finding, err := ValidateWithChecks(draft, e.identity, e.inventory, e.obs, specs, e.checksSnapshot(), e.runID)
	if err != nil {
		e.mu.Lock()
		e.rejected = append(e.rejected, err.Error())
		e.mu.Unlock()
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, err.Error())}
	}
	if err := e.store.Put(finding); err != nil {
		e.mu.Lock()
		e.rejected = append(e.rejected, err.Error())
		e.mu.Unlock()
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, err.Error())}
	}
	e.noteCheckClaim(finding)
	e.mu.Lock()
	e.reqs[finding.RequirementID].assess(finding)
	e.mu.Unlock()

	body := "admitted " + finding.ClaimKind + " finding " + finding.ID + " for requirement " + finding.RequirementID +
		" on " + finding.Path + fmt.Sprintf(" (lines %d-%d, source %s)", finding.StartLine, finding.EndLine, finding.Revision)
	return llmloop.ToolOutcome{Content: Admit(StatusComplete, body)}
}

func (e *Executor) submitResult(args map[string]any) llmloop.ToolOutcome {
	if blocked, stop := e.intentGate(); stop {
		return blocked
	}
	summary := stringArg(args, "summary")
	if strings.TrimSpace(summary) == "" {
		e.mu.Lock()
		e.finalRejected = true
		e.mu.Unlock()
		return llmloop.ToolOutcome{Content: Admit(StatusRejected, "summary is empty")}
	}
	declared := map[string]string{}
	if raw, ok := args["insufficient"].([]any); ok {
		for _, item := range raw {
			entry, _ := item.(map[string]any)
			id := stringArg(entry, "requirement_id")
			reason := strings.TrimSpace(stringArg(entry, "reason"))
			if id == "" || reason == "" {
				e.mu.Lock()
				e.finalRejected = true
				e.mu.Unlock()
				return llmloop.ToolOutcome{Content: Admit(StatusRejected, "every insufficient entry needs a requirement_id and a reason")}
			}
			e.mu.Lock()
			spec, known := e.specs[id]
			e.mu.Unlock()
			if !known {
				e.mu.Lock()
				e.finalRejected = true
				e.mu.Unlock()
				return llmloop.ToolOutcome{Content: Admit(StatusRejected, "unknown requirement "+id)}
			}
			if spec.Kind == KindOptional {
				e.mu.Lock()
				e.finalRejected = true
				e.mu.Unlock()
				return llmloop.ToolOutcome{Content: Admit(StatusRejected, id+" is an optional improvement and needs no sufficiency declaration")}
			}
			declared[id] = reason
		}
	}
	e.mu.Lock()
	for id, reason := range declared {
		e.insufficient[id] = reason
	}
	e.closed = true
	e.finalSubmitted = true
	e.mu.Unlock()
	return llmloop.ToolOutcome{Action: llmloop.Complete, Content: Admit(StatusComplete, summary)}
}

// noteRefusal counts a tool request that never reached a provider because it was
// outside the authorized scope. It is coverage, not a finding.
