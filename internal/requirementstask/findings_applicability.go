// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import "fmt"

// CheckFresh verifies a stored finding against the current repository state. This
// is what stops an accepted result from being reused after the source moved: the
// path still exists, but its object id no longer matches the cited revision.
func CheckFresh(f Finding, ident Identity, current map[string]string) error {
	return CheckApplicable(f, ident, current, nil)
}

// CheckApplicable verifies a finding against the revision map for the side it
// claims. Head-side findings are checked against head only; a base-side finding
// needs the base map and is rejected without it, so base evidence cannot be
// silently rebound to head by passing the head tree.
func CheckApplicable(f Finding, ident Identity, head, base map[string]string) error {
	if f.EvidenceKind == EvidenceCheck {
		return applicableCheckFinding(f, ident)
	}
	if f.CandidateID != ident.Digest {
		return fmt.Errorf("%w: finding cites %s, candidate is %s", ErrStaleCandidate, f.CandidateID, ident.Digest)
	}
	current := head
	where := "the current head"
	switch f.Side {
	case "", "new":
	case "old":
		if base == nil {
			return fmt.Errorf("%w: base-side finding for %q cannot be checked without the base revision", ErrStaleSource, f.Path)
		}
		current, where = base, "the candidate base"
	default:
		return fmt.Errorf("%w: unknown evidence side %q", ErrStaleSource, f.Side)
	}
	sha, ok := current[f.Path]
	if !ok {
		return fmt.Errorf("%w: %q is not tracked at %s", ErrStaleSource, f.Path, where)
	}
	if sha != f.Revision {
		return fmt.Errorf("%w: %q is %s at %s, finding cites %s", ErrStaleSource, f.Path, sha, where, f.Revision)
	}
	// A record written before the commit was stored has no revision identity to
	// check and is history, not current evidence. Anything newer must name the
	// pinned commit for its side.
	if f.Commit != "" {
		if err := verifyPinnedCommit(ident, f.Side, f.Commit); err != nil {
			return fmt.Errorf("%w: %v", ErrStaleSource, err)
		}
	}
	return nil
}
