// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"fmt"
)

// Two provenance failures are kept distinct on purpose. Missing evidence is a
// fact about the repository at the pinned revision; misattribution is a fact
// about the citation. Reporting one as the other would let a broken citation read
// as an absent file, and an absent file read as a tool failure.
var (
	// ErrSourceUnavailable means the cited path has no source at the pinned
	// revision, so the claim rests on evidence that does not exist there.
	ErrSourceUnavailable = errors.New("requirements: cited source is absent at the pinned revision")
	// ErrSourceMisattributed means the citation names a revision, side, object or
	// object type that does not belong to the pinned candidate.
	ErrSourceMisattributed = errors.New("requirements: cited source does not belong to the pinned revision")
)

// sideName renders an evidence side for a human reader.
func sideName(side string) string {
	if side == "old" {
		return "base"
	}
	return "head"
}

// pinnedCommit maps an evidence side to the exact commit a citation on that side
// must name. The mapping is the candidate identity itself, never a caller-supplied
// string, so a citation cannot choose its own revision.
func (id Identity) pinnedCommit(side string) (string, error) {
	switch side {
	case "new":
		if id.Head == "" {
			return "", fmt.Errorf("%w: the candidate has no head revision", ErrSourceMisattributed)
		}
		return id.Head, nil
	case "old":
		if id.Base == "" {
			return "", fmt.Errorf("%w: the candidate has no base revision", ErrSourceMisattributed)
		}
		return id.Base, nil
	default:
		return "", fmt.Errorf("%w: unknown evidence side %q", ErrSourceMisattributed, side)
	}
}

// verifyPinnedCommit is the identity-only half of the provenance gate. It needs no
// repository access, so it also runs where a finding is validated from a stored
// observation.
func verifyPinnedCommit(ident Identity, side, commit string) error {
	expected, err := ident.pinnedCommit(side)
	if err != nil {
		return err
	}
	if commit != expected {
		return fmt.Errorf("%w: %s-side citation names revision %q, the pinned %s is %s",
			ErrSourceMisattributed, sideName(side), commit, sideName(side), expected)
	}
	return nil
}

// verifyPinnedSource proves a citation against Git's own objects. Four identities
// have to agree: the side selects the pinned commit, that commit really is a
// commit object, the path resolves to the cited object at that commit, and the
// cited object is a blob. A content id is never accepted in place of the revision
// it was read at, and a revision is never accepted merely because some object with
// that id exists.
//
// A failure to read the pinned tree stays an execution failure: it is returned
// unwrapped, so a caller can tell "the source is not there" apart from "the
// mechanism failed" without parsing prose.
func verifyPinnedSource(ctx context.Context, repoDir string, ident Identity, side, path, commit, blob string) error {
	if err := verifyPinnedCommit(ident, side, commit); err != nil {
		return err
	}
	kind, err := gitObjectType(ctx, repoDir, commit)
	if err != nil {
		return err
	}
	if kind != "commit" {
		return fmt.Errorf("%w: the %s citation names %s, which is a %s, not a commit",
			ErrSourceMisattributed, sideName(side), commit, kind)
	}
	committed, err := blobSHA(ctx, repoDir, commit, path)
	if err != nil {
		tracked, listErr := listTrackedFiles(ctx, repoDir, commit)
		if listErr != nil {
			return listErr
		}
		if !containsPath(tracked, path) {
			return fmt.Errorf("%w: %q is not present in the %s commit %s",
				ErrSourceUnavailable, path, sideName(side), commit)
		}
		return fmt.Errorf("%w: %q cannot be resolved at the %s commit %s: %v",
			ErrSourceMisattributed, path, sideName(side), commit, err)
	}
	if committed != blob {
		return fmt.Errorf("%w: %q is %s at the %s commit %s, the citation names %s",
			ErrSourceMisattributed, path, committed, sideName(side), commit, blob)
	}
	objectKind, err := gitObjectType(ctx, repoDir, blob)
	if err != nil {
		return fmt.Errorf("%w: the cited object %s cannot be read: %v", ErrSourceMisattributed, blob, err)
	}
	if objectKind != "blob" {
		return fmt.Errorf("%w: the cited object %s for %q is a %s, not a blob",
			ErrSourceMisattributed, blob, path, objectKind)
	}
	return nil
}

// verifyCitation applies the gate to an admitted observation. It re-derives the
// observation identity first, so a record cannot be edited while keeping the id of
// the window it no longer describes.
func (e *Executor) verifyCitation(ctx context.Context, obs Observation) error {
	if obs.ID != observationID(obs) {
		return fmt.Errorf("%w: observation %s does not match its own evidence identity", ErrSourceMisattributed, obs.ID)
	}
	return verifyPinnedSource(ctx, e.identity.Repository, e.identity, obs.Side, obs.Path, obs.Commit, obs.Revision)
}

func containsPath(paths []string, want string) bool {
	for _, name := range paths {
		if name == want {
			return true
		}
	}
	return false
}
