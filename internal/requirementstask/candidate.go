// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Identity is the immutable candidate a run is bound to: which repository, which
// base and head commits. Digest is what findings carry, so a finding can be
// checked against a candidate without trusting a path or a branch name.
type Identity struct {
	Repository string `json:"repository"`
	Origin     string `json:"origin,omitempty"`
	Base       string `json:"base"`
	Head       string `json:"head"`
	Digest     string `json:"digest"`
}

// ResolveIdentity pins the candidate. The repository directory is canonicalized
// so that two spellings of the same checkout cannot produce two identities.
func ResolveIdentity(ctx context.Context, repoDir, base, head string) (Identity, error) {
	abs, err := filepath.Abs(repoDir)
	if err != nil {
		return Identity{}, fmt.Errorf("requirements: resolve repository: %w", err)
	}
	headSHA, err := resolveCommit(ctx, abs, head)
	if err != nil {
		return Identity{}, err
	}
	baseSHA := ""
	if strings.TrimSpace(base) != "" {
		if baseSHA, err = resolveCommit(ctx, abs, base); err != nil {
			return Identity{}, err
		}
	}
	id := Identity{Repository: filepath.ToSlash(abs), Origin: originURL(ctx, abs), Base: baseSHA, Head: headSHA}
	id.Digest = candidateDigest(id)
	return id, nil
}

// candidateDigest is a stable hash over exactly the fields that define which
// source a finding is about. It is not a security boundary; it is the value a
// finding stores so a mismatched candidate is detectable instead of plausible.
func candidateDigest(id Identity) string {
	parts := []string{id.Repository, id.Origin, id.Base, id.Head}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "cand-" + hex.EncodeToString(sum[:12])
}

// Requirement is one obligation the investigation must answer. The identity is
// supplied by the caller, never inferred from prose, so findings and unresolved
// obligations refer to the same set of names.
//
// A requirement may be a clause of another requirement (ClauseOf), which is how
// one composite obligation reports a confirmed violation on one clause while
// another clause stays unresolved.
type Requirement struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	// Kind is mandatory (default) or optional. An optional requirement is advice:
	// it can never be reported as a violation.
	Kind string `json:"kind,omitempty"`
	// Source records where the obligation came from: the owner's text, accepted
	// base behaviour, or a recorded implication of an owner requirement.
	Source string `json:"source,omitempty"`
	// Provenance is required when Source is preserved_contract or implied.
	Provenance string `json:"provenance,omitempty"`
	// ClauseOf names the requirement this row is a clause of.
	ClauseOf string `json:"clause_of,omitempty"`
	// Ambiguous records a material ambiguity the owner left open. Such a
	// requirement is reported as ambiguous, never as a violation.
	Ambiguous string `json:"ambiguity,omitempty"`
	// Basis quotes the owner's words a derived obligation rests on. It is set
	// only when the interpretation is derived from a short task, and the quote
	// has to appear in that task verbatim.
	Basis string `json:"basis,omitempty"`
	// EvidenceID is the observation a derived contract or implication rests on:
	// a base-side window for preserved_contract, any observed window for implied.
	EvidenceID string `json:"evidence_id,omitempty"`
}

// RequirementStatus reports what the run established for one requirement.
type RequirementStatus struct {
	ID       string `json:"id"`
	Text     string `json:"text,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Source   string `json:"source,omitempty"`
	ClauseOf string `json:"clause_of,omitempty"`
	// Status is one of supported_satisfaction, confirmed_violation,
	// insufficient_evidence, unassessed, ambiguous or optional_improvement.
	Status string `json:"status"`
	// Resolved is the v1 field, kept so an older reader still understands the
	// document. It is true only for a supported satisfaction.
	Resolved bool     `json:"resolved"`
	Finding  string   `json:"finding,omitempty"`
	Findings []string `json:"findings,omitempty"`
	// Reason explains an unresolved status: what blocked an answer.
	Reason   string   `json:"reason,omitempty"`
	Rejected []string `json:"rejected,omitempty"`
	// Ambiguity mirrors the requirement's open question.
	Ambiguity string   `json:"ambiguity,omitempty"`
	Clauses   []string `json:"clauses,omitempty"`

	// violation is derived from the accepted findings and never serialized.
	violation bool `json:"-"`
}

// assess records an accepted finding against the requirement. Several findings
// may accumulate on one requirement: evidence for a clause can be partial, and a
// satisfaction and a violation of the same obligation are different facts that
// must both survive into the result.
func (r *RequirementStatus) assess(f Finding) {
	if r.Finding == "" {
		r.Finding = f.ID
	}
	r.Findings = append(r.Findings, f.ID)
	if f.ClaimKind == ClaimViolation {
		r.violation = true
	}
}

// sortRequirements normalizes caller order so a run's output does not depend on
// map iteration or flag order.
func sortRequirements(reqs []Requirement) []Requirement {
	out := append([]Requirement(nil), reqs...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
