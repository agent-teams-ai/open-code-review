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
	// SourceEvaluatorSupplied means the obligation is synthetic: the evaluator
	// added it to exercise a requirement whose source is outside the repository.
	// It is assessed like a mandatory requirement but it is never presented as
	// owner-stated, and its provenance names the evaluator as the author.
	SourceEvaluatorSupplied = "evaluator_supplied"
)

// Assessment statuses. They are deliberately not one "not satisfied" bucket:
// a violation is a demonstrated fact, insufficient evidence is an absence of
// proof, an unassessed obligation was never examined, ambiguity is the owner's
// open question, and an optional item is advice.
// StopCauseNoIntent means the run never froze an interpretation, so it judged
// nothing. It is a stop cause of its own: reporting it as a budget stop would
// suggest more requests would have produced a verdict, which is false.
const StopCauseNoIntent = "intent_not_declared"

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
	// Synthetic lists requirements that no owner text or base contract states.
	Synthetic []string `json:"evaluator_supplied,omitempty"`
	// Derived is true when the investigation produced this interpretation from a
	// short owner task rather than receiving it with the launch. A derived
	// record carries the versions it passed through; a supplied one does not.
	Derived bool `json:"derived,omitempty"`
	// Versions is the append-only interpretation history, oldest first. Each
	// entry names the digest it replaced and why, so a refinement can be read
	// without reconstructing it from the result.
	Versions []IntentVersion `json:"versions,omitempty"`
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

// effectiveKind resolves the v1 default: a requirement with no kind is mandatory.
func effectiveKind(kind string) string {
	if kind == "" {
		return KindMandatory
	}
	return kind
}

// Clause policy, versioned as ocr.requirements-clauses/v1.
//
// A composite obligation is one mandatory parent with one level of mandatory or
// optional clauses. Nesting deeper than one level is refused, because a parent
// that aggregates a child which itself aggregates grandchildren has no single
// honest status to report. An optional parent may only carry optional clauses:
// a mandatory clause under an optional parent would silently promote advice into
// an obligation, which is exactly the reinterpretation this task forbids. The
// combinations that are accepted are settled as follows:
//
//	optional parent, optional clauses   -> parent is optional_improvement
//	mandatory parent, optional clause   -> clause is optional_improvement and is
//	                                       ignored when the parent aggregates
//	mandatory parent, mandatory clauses -> parent aggregates those clauses
const ClausePolicyVersion = "ocr.requirements-clauses/v1"

// freezeIntent validates the requirement set and records where each obligation
// came from. It fails closed: a requirement with no provenance, a clause whose
// parent does not exist, an illegal nesting combination, or an unknown kind or
// source is a construction error, not something to guess about.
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
		case SourcePreservedContract, SourceImplied, SourceEvaluatorSupplied:
			if strings.TrimSpace(req.Provenance) == "" {
				return IntentRecord{}, fmt.Errorf("requirements: requirement %s claims source %q without provenance", req.ID, req.Source)
			}
		default:
			return IntentRecord{}, fmt.Errorf("requirements: requirement %s has unknown source %q", req.ID, req.Source)
		}
	}
	parents := make(map[string]Requirement, len(requirements))
	for _, req := range requirements {
		parents[req.ID] = req
	}
	for _, req := range requirements {
		if req.ClauseOf == "" {
			continue
		}
		parent, ok := parents[req.ClauseOf]
		if !ok {
			return IntentRecord{}, fmt.Errorf("requirements: clause %s names unknown parent %q", req.ID, req.ClauseOf)
		}
		if req.ClauseOf == req.ID {
			return IntentRecord{}, fmt.Errorf("requirements: clause %s is its own parent", req.ID)
		}
		if parent.ClauseOf != "" {
			return IntentRecord{}, fmt.Errorf("requirements: clause %s nests deeper than one level (%s is itself a clause of %s)", req.ID, parent.ID, parent.ClauseOf)
		}
		if effectiveKind(parent.Kind) == KindOptional && effectiveKind(req.Kind) == KindMandatory {
			return IntentRecord{}, fmt.Errorf("requirements: clause %s is mandatory under optional parent %s; an optional improvement cannot acquire a mandatory clause", req.ID, parent.ID)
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
			case SourceEvaluatorSupplied:
				// Assessed, but never counted as owner-derived.
				record.Synthetic = append(record.Synthetic, req.ID)
				continue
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
	sort.Strings(record.Synthetic)
	return record, nil
}

// finalizeStatuses derives one status per requirement from the accepted findings
// and the run's own declarations. Precedence is fixed so two runs over the same
// facts cannot label the same requirement differently:
//
//	optional        -> optional_improvement   (never a violation)
//	ambiguous       -> ambiguous              (never a violation)
//	violation claim -> confirmed_violation     (a demonstrated fact)
//	declared lack   -> insufficient_evidence  (the run's own last word)
//	supported claim -> supported_satisfaction
//	otherwise       -> unassessed
//
// The order encodes the two precedence rules that matter. A violation is never
// erased by a later declaration, because the declaration is about proof and the
// violation is about observed behaviour. A final insufficient declaration does
// override an earlier satisfaction, because "I could not establish this" is the
// run's considered conclusion about evidence it had already collected; the
// accepted finding stays in Findings and in the durable store as history.
//
// A parent requirement aggregates its clauses: a direct violation of the parent
// is preserved even when every clause is satisfied, and otherwise one resolved
// clause cannot conceal another clause that stayed unresolved.
func finalizeStatuses(order []string, reqs map[string]*RequirementStatus, insufficient, conflicts, uncorroborated map[string]string) {
	settle := func(status *RequirementStatus, examined bool) {
		switch {
		case status.Kind == KindOptional:
			status.Status = StatusOptional
		case status.Ambiguity != "":
			status.Status = StatusAmbiguous
		case conflicts[status.ID] != "":
			// Contradictory evidence is not proof of either conclusion.
			status.Status = StatusInsufficient
			status.Reason = conflicts[status.ID]
		case status.violation:
			status.Status = StatusViolated
		case uncorroborated[status.ID] != "":
			// The check passed, but nothing independently observed the behaviour.
			status.Status = StatusInsufficient
			status.Reason = uncorroborated[status.ID]
		case insufficient[status.ID] != "":
			status.Status = StatusInsufficient
			status.Reason = insufficient[status.ID]
		case examined:
			status.Status = StatusSupported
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
		if status.Kind == KindOptional {
			// An optional parent is advice, never an obligation to aggregate.
			settle(status, len(status.Findings) > 0)
			continue
		}
		var children []string
		mandatoryChildren := 0
		for _, other := range order {
			if reqs[other].ClauseOf == id {
				children = append(children, other)
				if reqs[other].Kind != KindOptional {
					mandatoryChildren++
				}
			}
		}
		if len(children) == 0 || mandatoryChildren == 0 {
			// No mandatory clause to aggregate: the parent is settled on its own
			// evidence, exactly like a leaf. Optional clauses are still reported.
			status.Clauses = children
			settle(status, len(status.Findings) > 0)
			continue
		}
		status.Clauses = children
		anyViolation, unresolved := false, ""
		for _, childID := range children {
			child := reqs[childID]
			if child.Kind == KindOptional {
				continue
			}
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
		case conflicts[id] != "":
			status.Status = StatusInsufficient
			status.Reason = conflicts[id]
		case status.violation, anyViolation:
			status.Status = StatusViolated
		case uncorroborated[id] != "":
			status.Status = StatusInsufficient
			status.Reason = uncorroborated[id]
		case insufficient[id] != "":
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
