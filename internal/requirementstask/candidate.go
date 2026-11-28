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
type Requirement struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// RequirementStatus reports what the run established for one requirement.
type RequirementStatus struct {
	ID       string   `json:"id"`
	Resolved bool     `json:"resolved"`
	Finding  string   `json:"finding,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Rejected []string `json:"rejected,omitempty"`
}

// resolve marks the requirement satisfied by findingID. Duplicate resolution is
// refused rather than merged: two accepted findings for one obligation would make
// the durable record ambiguous.
func (r *RequirementStatus) resolve(findingID string) error {
	if r.Resolved {
		return fmt.Errorf("requirement %s is already resolved by %s", r.ID, r.Finding)
	}
	r.Resolved = true
	r.Finding = findingID
	return nil
}

// sortRequirements normalizes caller order so a run's output does not depend on
// map iteration or flag order.
func sortRequirements(reqs []Requirement) []Requirement {
	out := append([]Requirement(nil), reqs...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
