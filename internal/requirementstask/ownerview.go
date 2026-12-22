// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"sort"
	"strings"
)

// OwnerView is the derived presentation of a result for the person who asked for
// the change. It is a read-only projection of Result: it never re-derives a
// status and never edits a finding, so the raw evidence stays authoritative.
//
// The view exists because the durable record is a log of accepted findings and
// two of them can contradict each other. A parent requirement may keep a
// satisfaction claim it earned before a clause was found violated: the claim is
// still history, but it is not the verdict. Presenting both without a label
// makes a violated obligation read as satisfied, which is the one reading the
// result must not support.
type OwnerView struct {
	// Decision is the result's own owner-facing sentence, unchanged.
	Decision string
	// Status and StopCause say whether the investigation itself finished.
	Status    string
	StopCause string
	// Requirements keeps the result's order. A parent is followed by its
	// clauses, so a violation is read next to the obligation it belongs to.
	Requirements []OwnerViewRequirement
	// Unresolved lists mandatory requirements the run did not settle, so an
	// owner cannot read a completed investigation as a clean bill of health.
	Unresolved []string
	// SupersededClaims counts positive claims the view relabelled, so the
	// relabelling is visible rather than silent.
	SupersededClaims int
}

// OwnerViewRequirement is one requirement with the status the run derived for
// it, plus the clause detail an owner needs to act on it.
type OwnerViewRequirement struct {
	ID       string
	Text     string
	Kind     string
	ClauseOf string
	// Status is the authoritative derived status and is never recomputed here.
	Status string
	// Reason explains an unresolved status; Ambiguity names the open question.
	Reason    string
	Ambiguity string
	// ViolatedClauses and UnresolvedClauses are the mandatory children that
	// forced the parent's status, named so the parent verdict is checkable.
	ViolatedClauses   []string
	UnresolvedClauses []string
	Findings          []OwnerViewFinding
}

// OwnerViewFinding is one accepted finding as an owner reads it. Superseded
// marks a positive claim that does not decide its requirement.
type OwnerViewFinding struct {
	ID        string
	Path      string
	StartLine int
	EndLine   int
	ClaimKind string
	Claim     string
	// Superseded is true when the claim's polarity disagrees with the derived
	// status, so the claim is retained history rather than a current verdict.
	// Optional and ambiguous rows cannot trigger it: their findings are evidence
	// whose polarity the status line already qualifies.
	Superseded bool
	// SupersededNote says why in one clause.
	SupersededNote string
}

// BuildOwnerView projects a result into the owner view. It is total: every
// requirement and every finding of the result appears, including the ones it
// relabels.
func BuildOwnerView(result Result) OwnerView {
	findings := make(map[string]Finding, len(result.Findings))
	for _, finding := range result.Findings {
		findings[finding.ID] = finding
	}

	view := OwnerView{Decision: result.Decision, Status: result.Status, StopCause: result.StopCause}
	for _, status := range result.Requirements {
		row := OwnerViewRequirement{
			ID:        status.ID,
			Text:      status.Text,
			Kind:      effectiveKind(status.Kind),
			ClauseOf:  status.ClauseOf,
			Status:    status.Status,
			Reason:    status.Reason,
			Ambiguity: status.Ambiguity,
		}
		for _, clauseID := range status.Clauses {
			clause := findStatus(result.Requirements, clauseID)
			if clause == nil {
				continue
			}
			switch clause.Status {
			case StatusViolated:
				row.ViolatedClauses = append(row.ViolatedClauses, clauseID)
			case StatusInsufficient, StatusUnassessed, StatusAmbiguous:
				row.UnresolvedClauses = append(row.UnresolvedClauses, clauseID)
			}
		}
		for _, id := range status.Findings {
			finding, ok := findings[id]
			if !ok {
				continue
			}
			entry := OwnerViewFinding{
				ID:        finding.ID,
				Path:      finding.Path,
				StartLine: finding.StartLine,
				EndLine:   finding.EndLine,
				ClaimKind: finding.ClaimKind,
				Claim:     finding.Claim,
			}
			if note := supersededNote(status.Status, finding.ClaimKind); note != "" {
				entry.Superseded = true
				entry.SupersededNote = note
				view.SupersededClaims++
			}
			row.Findings = append(row.Findings, entry)
		}
		view.Requirements = append(view.Requirements, row)
		if status.ClauseOf == "" && row.Kind != KindOptional {
			switch status.Status {
			case StatusInsufficient, StatusUnassessed, StatusAmbiguous:
				view.Unresolved = append(view.Unresolved, status.ID)
			}
		}
	}
	sort.Strings(view.Unresolved)
	return view
}

// supersededNote is the whole relabelling rule, kept in one place. A positive
// claim cannot decide a requirement that is violated or that the run finally
// declared unresolved. Every other combination keeps its polarity.
func supersededNote(status, claimKind string) string {
	if claimKind != ClaimSatisfaction {
		return ""
	}
	switch status {
	case StatusViolated:
		return "the requirement is violated, so this positive claim is retained history and not the verdict"
	case StatusInsufficient:
		return "the run finally declared this requirement unproven, so this positive claim is retained history and not the verdict"
	default:
		return ""
	}
}

func findStatus(statuses []RequirementStatus, id string) *RequirementStatus {
	for i := range statuses {
		if statuses[i].ID == id {
			return &statuses[i]
		}
	}
	return nil
}

// Text renders the view as the compact block the command prints. Quantities and
// identifiers come from the result; nothing here is inferred from the diff.
func (v OwnerView) Text() string {
	var sb strings.Builder
	sb.WriteString("decision: " + strings.TrimSpace(v.Decision) + "\n")
	if v.Status != "" && v.Status != ResultStatusCompleted {
		sb.WriteString(fmt.Sprintf("investigation: %s", v.Status))
		if v.StopCause != "" {
			sb.WriteString(" (" + v.StopCause + ")")
		}
		sb.WriteString("\n")
	}
	for _, row := range v.Requirements {
		indent := ""
		if row.ClauseOf != "" {
			indent = "  "
		}
		label := row.ID + " " + row.Status
		if row.ClauseOf != "" {
			label = row.ID + " " + row.Status + " (clause of " + row.ClauseOf + ")"
		}
		if row.Kind == KindOptional {
			label += " (optional)"
		}
		line := indent + label
		if row.Text != "" {
			line += ": " + row.Text
		}
		sb.WriteString(line + "\n")
		if row.Ambiguity != "" {
			sb.WriteString(indent + "  open question: " + row.Ambiguity + "\n")
		}
		if row.Reason != "" {
			sb.WriteString(indent + "  why unresolved: " + row.Reason + "\n")
		}
		for _, id := range row.ViolatedClauses {
			sb.WriteString(indent + "  violated clause: " + id + describeClause(v.Requirements, id) + "\n")
		}
		for _, id := range row.UnresolvedClauses {
			sb.WriteString(indent + "  unresolved clause: " + id + describeClause(v.Requirements, id) + "\n")
		}
		for _, finding := range row.Findings {
			evidence := fmt.Sprintf("%s:%d-%d", finding.Path, finding.StartLine, finding.EndLine)
			if finding.Superseded {
				sb.WriteString(indent + "  superseded " + finding.ClaimKind + " claim " + finding.ID + " (" + finding.SupersededNote + "): " + evidence + "\n")
				continue
			}
			// The verdict is the status line above; a finding states which way a
			// claim points, so an ambiguous or optional row cannot read as settled.
			sb.WriteString(indent + "  evidence " + finding.ID + " (" + finding.ClaimKind + "): " + evidence + "\n")
		}
	}
	if len(v.Unresolved) > 0 {
		sb.WriteString("unresolved mandatory requirements: " + strings.Join(v.Unresolved, ", ") + "\n")
	}
	return sb.String()
}

func describeClause(rows []OwnerViewRequirement, id string) string {
	for _, row := range rows {
		if row.ID == id && row.Text != "" {
			return ": " + row.Text
		}
	}
	return ""
}
