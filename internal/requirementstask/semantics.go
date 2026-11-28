// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// SchemaVersionV2 adds the per-clause, intent and coverage fields to the result
// document. The change is additive: every v1 field keeps its meaning and a v1
// document still parses, missing only the new fields.
const SchemaVersionV2 = "ocr.requirements-spike/v2"

// Requirement kinds.
const (
	// KindMandatory is an obligation the candidate must meet.
	KindMandatory = "mandatory"
	// KindOptional is a suggestion. It can be reported as an improvement but it
	// can never be reported as a violation.
	KindOptional = "optional"
)

// Requirement sources: where the obligation came from.
const (
	// SourceOwnerStated means the owner's task text states it.
	SourceOwnerStated = "owner_stated"
	// SourcePreservedContract means it is accepted behaviour of the base
	// revision that the change must not break.
	SourcePreservedContract = "preserved_contract"
	// SourceImplied means it follows necessarily from an owner-stated
	// requirement, and the derivation is recorded.
	SourceImplied = "implied"
)

// Assessment statuses. They are deliberately not one "not satisfied" bucket:
// a violation is a demonstrated fact, insufficient evidence is an absence of
// proof, an unassessed obligation was never examined, ambiguity is the owner's
// open question, and an optional item is advice.
const (
	StatusSupported     = "supported_satisfaction"
	StatusViolated      = "confirmed_violation"
	StatusInsufficient  = "insufficient_evidence"
	StatusUnassessed    = "unassessed"
	StatusAmbiguous     = "ambiguous"
	StatusOptional      = "optional_improvement"
	StatusNotApplicable = "not_applicable"
)

// Claim kinds a finding may carry.
const (
	ClaimSatisfaction = "satisfaction"
	ClaimViolation    = "violation"
)

// IntentRecord is the frozen interpretation the run was launched with. It is
// computed before any source is read, so a candidate cannot define or widen its
// own acceptance criteria during the investigation.
type IntentRecord struct {
	OwnerTextSHA256 string   `json:"owner_text_sha256,omitempty"`
	FrozenAt        string   `json:"frozen_at"`
	Mandatory       []string `json:"mandatory"`
	Preserved       []string `json:"preserved_contracts,omitempty"`
	Implied         []string `json:"implied_requirements,omitempty"`
	Optional        []string `json:"optional_improvements,omitempty"`
	Ambiguous       []string `json:"ambiguous_requirements,omitempty"`
	Clauses         []string `json:"clauses,omitempty"`
}

// Coverage records what the run actually attempted, so an empty result cannot be
// read as proof that something does not exist.
type Coverage struct {
	TrackedFiles    int      `json:"tracked_files"`
	AuthorizedFiles int      `json:"authorized_files"`
	ExcludedFiles   int      `json:"excluded_files"`
	Reads           int      `json:"reads"`
	Searches        int      `json:"searches"`
	Patterns        []string `json:"patterns,omitempty"`
	Truncated       int      `json:"truncated_results"`
	Refused         int      `json:"refused_requests"`
	TouchedFiles    []string `json:"observed_files,omitempty"`
	// NarrowerThanRepository means the authorized set is a strict subset, so an
	// empty search cannot speak for the whole repository.
	NarrowerThanRepository bool `json:"narrower_than_repository"`
}

// freezeIntent validates the requirement set and records where each obligation
// came from. It fails closed: a requirement with no provenance, a clause whose
// parent does not exist, or an optional item marked mandatory is a construction
// error, not something to guess about.
func freezeIntent(ownerText string, requirements []Requirement, now time.Time) (IntentRecord, error) {
	record := IntentRecord{FrozenAt: now.UTC().Format(time.RFC3339)}
	if strings.TrimSpace(ownerText) != "" {
		sum := sha256.Sum256([]byte(strings.TrimSpace(ownerText)))
		record.OwnerTextSHA256 = "sha256:" + hex.EncodeToString(sum[:])
	}
	seen := make(map[string]bool, len(requirements))
	for _, req := range requirements {
		if strings.TrimSpace(req.ID) == "" {
			return IntentRecord{}, fmt.Errorf("requirements: requirement id is empty")
		}
		if seen[req.ID] {
			return IntentRecord{}, fmt.Errorf("requirements: duplicate requirement id %q", req.ID)
		}
		seen[req.ID] = true
		if strings.TrimSpace(req.Text) == "" {
			return IntentRecord{}, fmt.Errorf("requirements: requirement %s has no text", req.ID)
		}
		switch req.Kind {
		case "", KindMandatory:
		case KindOptional:
		default:
			return IntentRecord{}, fmt.Errorf("requirements: requirement %s has unknown kind %q", req.ID, req.Kind)
		}
		switch req.Source {
		// An unset source is the v1 shape: the caller supplied the requirement
		// directly, so it is owner-stated by construction.
		case "", SourceOwnerStated:
		case SourcePreservedContract, SourceImplied:
			if strings.TrimSpace(req.Provenance) == "" {
				return IntentRecord{}, fmt.Errorf("requirements: requirement %s claims source %q without provenance", req.ID, req.Source)
			}
		default:
			return IntentRecord{}, fmt.Errorf("requirements: requirement %s has unknown source %q", req.ID, req.Source)
		}
	}
	for _, req := range requirements {
		if req.ClauseOf == "" {
			continue
		}
		if !seen[req.ClauseOf] {
			return IntentRecord{}, fmt.Errorf("requirements: clause %s names unknown parent %q", req.ID, req.ClauseOf)
		}
		if req.ClauseOf == req.ID {
			return IntentRecord{}, fmt.Errorf("requirements: clause %s is its own parent", req.ID)
		}
	}
	for _, req := range requirements {
		switch req.Kind {
		case KindOptional:
			record.Optional = append(record.Optional, req.ID)
		default:
			if req.Ambiguous != "" {
				record.Ambiguous = append(record.Ambiguous, req.ID)
			}
			switch req.Source {
			case SourcePreservedContract:
				record.Preserved = append(record.Preserved, req.ID)
			case SourceImplied:
				record.Implied = append(record.Implied, req.ID)
			}
			record.Mandatory = append(record.Mandatory, req.ID)
		}
		if req.ClauseOf != "" {
			record.Clauses = append(record.Clauses, req.ID)
		}
	}
	sort.Strings(record.Mandatory)
	sort.Strings(record.Preserved)
	sort.Strings(record.Implied)
	sort.Strings(record.Optional)
	sort.Strings(record.Ambiguous)
	sort.Strings(record.Clauses)
	return record, nil
}

// finalizeStatuses derives one status per requirement from the accepted findings
// and the run's own declarations. Precedence is fixed so two runs over the same
// facts cannot label the same requirement differently:
//
//	optional        -> optional_improvement   (never a violation)
//	ambiguous       -> ambiguous              (never a violation)
//	violation claim -> confirmed_violation
//	declared lack   -> insufficient_evidence
//	supported claim -> supported_satisfaction
//	otherwise       -> unassessed
//
// A parent requirement aggregates its clauses: one violated clause makes the
// parent violated, otherwise an unresolved clause keeps the parent unresolved
// rather than collapsing everything into one summary.
func finalizeStatuses(order []string, reqs map[string]*RequirementStatus, insufficient map[string]string) {
	settle := func(status *RequirementStatus, examined bool) {
		switch {
		case status.Kind == KindOptional:
			status.Status = StatusOptional
		case status.Ambiguity != "":
			status.Status = StatusAmbiguous
		case status.violation:
			status.Status = StatusViolated
		case examined:
			status.Status = StatusSupported
		case insufficient[status.ID] != "":
			status.Status = StatusInsufficient
			status.Reason = insufficient[status.ID]
		default:
			status.Status = StatusUnassessed
		}
		status.Resolved = status.Status == StatusSupported
	}

	// Clauses first: a parent aggregates its children's final statuses.
	for _, id := range order {
		status := reqs[id]
		if status.ClauseOf == "" {
			continue
		}
		settle(status, len(status.Findings) > 0)
	}

	for _, id := range order {
		status := reqs[id]
		if status.ClauseOf != "" {
			continue
		}
		var children []string
		for _, other := range order {
			if reqs[other].ClauseOf == id {
				children = append(children, other)
			}
		}
		if len(children) == 0 {
			settle(status, len(status.Findings) > 0)
			continue
		}
		status.Clauses = children
		anyViolation, unresolved := false, ""
		for _, childID := range children {
			child := reqs[childID]
			if child.Status == StatusViolated {
				anyViolation = true
			}
			if unresolved == "" {
				switch child.Status {
				case StatusInsufficient, StatusUnassessed, StatusAmbiguous:
					unresolved = child.Status
				}
			}
		}
		switch {
		case status.Ambiguity != "":
			status.Status = StatusAmbiguous
		case anyViolation:
			status.Status = StatusViolated
		case unresolved == StatusUnassessed && insufficient[id] != "":
			status.Status = StatusInsufficient
			status.Reason = insufficient[id]
		case unresolved != "":
			status.Status = unresolved
		default:
			status.Status = StatusSupported
		}
		status.Resolved = status.Status == StatusSupported
	}
}

// decisionText is the owner-facing sentence. It names the counts and the
// requirements behind them, so a reader does not have to re-derive the verdict
// from the JSON.
func decisionText(statuses []RequirementStatus, stopCause string) string {
	counts := map[string][]string{}
	for _, status := range statuses {
		if status.ClauseOf != "" {
			continue
		}
		counts[status.Status] = append(counts[status.Status], status.ID)
	}
	var parts []string
	add := func(status, label string) {
		ids := counts[status]
		if len(ids) == 0 {
			return
		}
		sort.Strings(ids)
		parts = append(parts, fmt.Sprintf("%s: %s", label, strings.Join(ids, ", ")))
	}
	add(StatusViolated, "confirmed violation")
	add(StatusSupported, "supported")
	add(StatusInsufficient, "insufficient evidence")
	add(StatusUnassessed, "unassessed")
	add(StatusAmbiguous, "ambiguous")
	add(StatusOptional, "optional")
	if len(parts) == 0 {
		return "no requirement reached a verdict"
	}
	text := strings.Join(parts, "; ")
	switch stopCause {
	case StopCauseBudgetExhausted:
		text += " (investigation stopped on the request budget; unassessed items were not examined)"
	case StopCauseCancelled:
		text += " (investigation cancelled)"
	case StopCauseExecutionFailed:
		text += " (investigation failed; this is not a verdict on the requirements)"
	case StopCauseInvalidSubmission:
		text += " (no usable final submission; this is not a verdict on the requirements)"
	}
	return text
}
