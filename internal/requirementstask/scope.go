// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	allowedext "github.com/alibaba/open-code-review/internal/config/allowlist"
	"github.com/alibaba/open-code-review/internal/diff"
	"github.com/alibaba/open-code-review/internal/tool"
)

// Status is the machine-readable admission state of one tool result. It is
// rendered as the first line of every model-visible tool result so a caller can
// distinguish "no such file" from "not allowed to see it" and both from a
// complete read. Absence must never be inferred from a non-complete status.
type Status string

const (
	// StatusComplete means the body holds the whole result.
	StatusComplete Status = "complete"
	// StatusTruncated means the body was cut at MaxToolResultBytes.
	StatusTruncated Status = "truncated"
	// StatusUnauthorized means the path is outside the authorized inventory.
	StatusUnauthorized Status = "unauthorized"
	// StatusExcluded means the path is tracked but a hard exclusion applies
	// (secret-like name, provider directory, or an explicitly excluded source).
	StatusExcluded Status = "excluded"
	// StatusMissing means the path is authorized but has no source at the
	// bound revision.
	StatusMissing Status = "missing"
	// StatusFailed means the tool itself failed (read error, timeout, bad args).
	StatusFailed Status = "failed"
	// StatusRejected means a submission was well-formed JSON but failed
	// validation against the candidate or evidence contracts.
	StatusRejected Status = "rejected"
	// StatusCancelled means the caller's context ended the read. It is not an
	// absent file and must never be reported as one.
	StatusCancelled Status = "cancelled"
	// StatusTimeout means the read hit its deadline.
	StatusTimeout Status = "timeout"
	// StatusExecutionFailed means the underlying command or provider failed, so
	// nothing can be concluded about the source itself.
	StatusExecutionFailed Status = "execution_failed"
)

// Inventory is the candidate-authorized source scope: the files a requirements
// investigation may see, intersected with the hard exclusions the managed
// context mechanism already enforces.
//
// It is deliberately built from the tracked file list at the bound revision, not
// from a caller-supplied pattern, so an authorized path that is missing at that
// revision is a construction error rather than a silent widening.
type Inventory struct {
	repoDir string
	// files is the authorized set, normalized to slash form.
	files map[string]bool
	// tracked is the full tracked file list at the bound revision.
	tracked []string
	// excluded is the complement of files within tracked, which is what
	// tool.Registry.SetManagedContextExclusions receives.
	excluded []string
}

// BuildInventory resolves the authorized file set against one revision's tracked
// file list. Every requested path must exist at that revision: accepting a path
// that does not exist would make the scope claim wider than the repository.
func BuildInventory(ctx context.Context, repoDir, revision string, authorized []string) (*Inventory, error) {
	return buildInventory(ctx, repoDir, revision, "", authorized)
}

// BuildInventoryAt resolves the authorized file set over both candidate
// revisions. A path is authorized if it is tracked at the head or at the base,
// because a deleted file still carries base-side evidence, while reading it at a
// revision that does not hold it stays a missing source at that side. The hard
// exclusion complement is taken over the union, so no path outside the
// authorized set is readable from either revision.
func BuildInventoryAt(ctx context.Context, repoDir, base, head string, authorized []string) (*Inventory, error) {
	return buildInventory(ctx, repoDir, head, base, authorized)
}

func buildInventory(ctx context.Context, repoDir, head, base string, authorized []string) (*Inventory, error) {
	if len(authorized) == 0 {
		return nil, fmt.Errorf("requirements: authorized inventory is empty")
	}
	headTracked, err := listTrackedFiles(ctx, repoDir, head)
	if err != nil {
		return nil, err
	}
	trackedSet := make(map[string]bool, len(headTracked))
	for _, name := range headTracked {
		trackedSet[name] = true
	}
	var baseTracked []string
	if base != "" {
		if baseTracked, err = listTrackedFiles(ctx, repoDir, base); err != nil {
			return nil, err
		}
		for _, name := range baseTracked {
			trackedSet[name] = true
		}
	}

	files := make(map[string]bool, len(authorized))
	for _, name := range authorized {
		norm, err := normalizePath(name)
		if err != nil {
			return nil, err
		}
		if !trackedSet[norm] {
			return nil, fmt.Errorf("requirements: authorized path %q is not tracked at %s", norm, head)
		}
		files[norm] = true
	}

	// The complement is taken over every tracked path of every bound revision, so
	// the exclusion mechanism covers base-side reads as tightly as head-side ones.
	// The same union is the repository the inventory is compared against: a base
	// path that has since been deleted or renamed is still a file this run cannot
	// search, so an empty search is narrower than the repository even when every
	// head-tracked file is authorized.
	known := make([]string, 0, len(trackedSet))
	excluded := make([]string, 0, len(trackedSet))
	for name := range trackedSet {
		known = append(known, name)
		if !files[name] {
			excluded = append(excluded, name)
		}
	}
	sort.Strings(known)
	sort.Strings(excluded)
	return &Inventory{repoDir: repoDir, files: files, tracked: known, excluded: excluded}, nil
}

// InstallExclusions reuses the managed hard-exclusion mechanism instead of
// re-implementing path security. Passing the complement of the authorized set
// means the mechanism's own guards — traversal, absolute paths, secret-like
// names and provider directories — apply on top of that complement, and search
// and file-find results are filtered by the same predicate. The registry must not
// be frozen yet: SetManagedContextExclusions panics afterwards by design.
func (inv *Inventory) InstallExclusions(reg *tool.Registry) {
	reg.SetManagedContextExclusions(inv.excluded)
}

// Files returns the authorized paths in sorted order.
func (inv *Inventory) Files() []string {
	out := make([]string, 0, len(inv.files))
	for name := range inv.files {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// TrackedCount reports how many paths exist across the bound revisions.
func (inv *Inventory) TrackedCount() int { return len(inv.tracked) }

// ExcludedCount reports how many tracked paths the run may not read.
func (inv *Inventory) ExcludedCount() int { return len(inv.excluded) }

// Narrower reports whether the authorized set is a strict subset of the tracked
// set. Callers use it to avoid reading an empty search result as proof that a
// string is absent from the repository.
func (inv *Inventory) Narrower() bool { return len(inv.files) < len(inv.tracked) }

// Allows reports whether a model-supplied path is inside the authorized
// inventory. It is the pre-dispatch gate: a path rejected here is never handed to
// a provider, so no content is read at all rather than filtered afterwards.
func (inv *Inventory) Allows(name string) (Status, bool) {
	norm, err := normalizePath(name)
	if err != nil {
		return StatusUnauthorized, false
	}
	if allowedext.IsSecretPath(norm) || diff.ProviderDirPrefix(norm) != "" {
		return StatusExcluded, false
	}
	if !inv.files[norm] {
		return StatusUnauthorized, false
	}
	return StatusComplete, true
}

// normalizes a model-supplied path to the repository-relative slash form, or
// reports why it cannot be trusted. Rejecting is the only safe answer for an
// ambiguous identity: "./a/b", "a/./b" and "a/b" must not name different scopes.
//
// The path is never trimmed: Git allows a leading or trailing space in a tracked
// filename, and trimming would silently turn " hidden.ts" into a different file
// whose exclusion state is not the one the inventory computed. A path carrying a
// line break or NUL is refused outright, because it cannot be represented
// unambiguously in the line-oriented tool output the model reads. A tab is kept:
// it stays inside one line and the tools receive the exact bytes.
func normalizePath(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("requirements: empty path")
	}
	for _, r := range name {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return "", fmt.Errorf("requirements: path %q contains a control character that cannot be represented safely", name)
		}
	}
	slashed := strings.ReplaceAll(name, "\\", "/")
	if path.IsAbs(slashed) || strings.HasPrefix(slashed, "/") {
		return "", fmt.Errorf("requirements: absolute path %q is not allowed", name)
	}
	if len(slashed) > 1 && slashed[1] == ':' {
		return "", fmt.Errorf("requirements: drive-qualified path %q is not allowed", name)
	}
	clean := path.Clean(slashed)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("requirements: path %q escapes the repository", name)
	}
	return clean, nil
}
