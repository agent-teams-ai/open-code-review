// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llmloop"
)

// provenanceFixture is a two-revision candidate where src/app.go changes, so the
// base revision and the head revision have different content ids for the same
// path. Every provenance assertion below runs against real git objects.
func provenanceFixture(t *testing.T) *fixture {
	t.Helper()
	return derivedFixture(t,
		map[string]string{
			"src/app.go":   "package app\n\nvar closed = true\n",
			"src/other.go": "package app\n\nvar other = true\n",
		},
		map[string]string{"src/app.go": "package app\n\nvar closed = false\n"},
		[]string{"src/app.go", "src/other.go"}, derivedOwnerText)
}

// TestP8BaseContractCitationNamesThePinnedCommit is the regression for the defect
// P7 found: the citation described a content id as the base revision and never
// named the base commit at all.
func TestP8BaseContractCitationNamesThePinnedCommit(t *testing.T) {
	f := provenanceFixture(t)
	baseSide := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go", "side": "old"})
	observation := observationIDFrom(t, baseSide)
	baseBlob := git(t, f.repo, "rev-parse", f.ident.Base+":src/app.go")

	out := f.call(t, ToolIntent, map[string]any{"requirements": []any{
		map[string]any{"id": "R1", "text": "An expired window is rolled over after a restart.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
		map[string]any{"id": "R2", "text": "A closed account is still refused.", "source": SourcePreservedContract, "evidence_id": observation},
	}})
	if statusOf(t, out) != StatusComplete {
		t.Fatalf("a base-side contract must be accepted:\n%s", out)
	}
	_, versions, ok := f.exec.derivedIntent()
	if !ok || len(versions) != 1 {
		t.Fatalf("versions = %d, ok = %v", len(versions), ok)
	}
	var provenance string
	for _, req := range versions[0].Requirements {
		if req.ID == "R2" {
			provenance = req.Provenance
		}
	}
	if !strings.Contains(provenance, "base commit "+f.ident.Base) {
		t.Fatalf("citation does not name the pinned base commit %s: %q", f.ident.Base, provenance)
	}
	if !strings.Contains(provenance, "blob "+baseBlob) {
		t.Fatalf("citation does not name the observed object %s as a blob: %q", baseBlob, provenance)
	}
	if strings.Contains(provenance, "base revision ") {
		t.Fatalf("citation still describes a content id as a revision: %q", provenance)
	}
	if observation != "" && !strings.Contains(provenance, observation) {
		t.Fatalf("citation does not name the observation it rests on: %q", provenance)
	}
}

// TestP8ImpliedCitationNamesItsOwnCommit checks the non-base case: an implication
// read from the head still has to say which commit it came from.
func TestP8ImpliedCitationNamesItsOwnCommit(t *testing.T) {
	f := provenanceFixture(t)
	headSide := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	observation := observationIDFrom(t, headSide)

	out := f.call(t, ToolIntent, map[string]any{"requirements": []any{
		map[string]any{"id": "R1", "text": "An expired window is rolled over at startup.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
		map[string]any{"id": "R2", "text": "Restart recovery does not double count usage.", "source": SourceImplied, "evidence_id": observation},
	}})
	if statusOf(t, out) != StatusComplete {
		t.Fatalf("a head-side implication must be accepted:\n%s", out)
	}
	_, versions, _ := f.exec.derivedIntent()
	var provenance string
	for _, req := range versions[0].Requirements {
		if req.ID == "R2" {
			provenance = req.Provenance
		}
	}
	if !strings.Contains(provenance, "head commit "+f.ident.Head) {
		t.Fatalf("implication does not name the head commit %s: %q", f.ident.Head, provenance)
	}
}

// TestP8RejectsObjectIdsThatAreNotTheRevision covers the substitution the old
// code could not detect: a real, existing object id that is not the revision.
func TestP8RejectsObjectIdsThatAreNotTheRevision(t *testing.T) {
	f := provenanceFixture(t)
	ctx := context.Background()
	baseBlob := git(t, f.repo, "rev-parse", f.ident.Base+":src/app.go")
	otherBlob := git(t, f.repo, "rev-parse", f.ident.Base+":src/other.go")

	cases := []struct {
		name    string
		ident   Identity
		side    string
		path    string
		commit  string
		blob    string
		want    error
		wantMsg string
	}{
		{
			name: "blob supplied as the revision", ident: f.ident, side: "old", path: "src/app.go",
			commit: baseBlob, blob: baseBlob,
			want: ErrSourceMisattributed, wantMsg: "the pinned base is",
		},
		{
			// A candidate pinned to a content id is a broken identity, and the
			// object type is what catches it: the id exists, but it is not a
			// revision and nothing may be cited against it.
			name: "candidate pinned to a blob id", ident: Identity{Base: baseBlob, Head: f.ident.Head}, side: "old", path: "src/app.go",
			commit: baseBlob, blob: baseBlob,
			want: ErrSourceMisattributed, wantMsg: "which is a blob, not a commit",
		},
		{
			name: "valid but unrelated commit", ident: f.ident, side: "old", path: "src/app.go",
			commit: f.ident.Head, blob: baseBlob,
			want: ErrSourceMisattributed, wantMsg: "the pinned base is",
		},
		{
			name: "correct commit with a different path's object", ident: f.ident, side: "old", path: "src/app.go",
			commit: f.ident.Base, blob: otherBlob,
			want: ErrSourceMisattributed, wantMsg: "the citation names",
		},
		{
			name: "wrong revision side", ident: f.ident, side: "new", path: "src/app.go",
			commit: f.ident.Base, blob: baseBlob,
			want: ErrSourceMisattributed, wantMsg: "the pinned head is",
		},
		{
			name: "candidate pinned to a tree id", ident: Identity{Base: git(t, f.repo, "rev-parse", f.ident.Base+"^{tree}"), Head: f.ident.Head}, side: "old", path: "src/app.go",
			commit: git(t, f.repo, "rev-parse", f.ident.Base+"^{tree}"), blob: baseBlob,
			want: ErrSourceMisattributed, wantMsg: "which is a tree, not a commit",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyPinnedSource(ctx, f.repo, tc.ident, tc.side, tc.path, tc.commit, tc.blob)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %q, want it to mention %q", err, tc.wantMsg)
			}
		})
	}
}

// TestP8AcceptsExactCitationForBothSides is the positive control: the gate must
// not reject a correct base or head citation.
func TestP8AcceptsExactCitationForBothSides(t *testing.T) {
	f := provenanceFixture(t)
	ctx := context.Background()
	for _, side := range []string{"old", "new"} {
		commit := f.ident.Base
		if side == "new" {
			commit = f.ident.Head
		}
		blob := git(t, f.repo, "rev-parse", commit+":src/app.go")
		if err := verifyPinnedSource(ctx, f.repo, f.ident, side, "src/app.go", commit, blob); err != nil {
			t.Fatalf("%s-side exact citation must be accepted: %v", sideName(side), err)
		}
	}
}

// TestP8ReportsAbsentSourceSeparatelyFromFailure preserves the distinction the
// phase has to keep: missing evidence is not an execution failure.
func TestP8ReportsAbsentSourceSeparatelyFromFailure(t *testing.T) {
	f := provenanceFixture(t)
	ctx := context.Background()
	blob := git(t, f.repo, "rev-parse", f.ident.Base+":src/app.go")

	err := verifyPinnedSource(ctx, f.repo, f.ident, "old", "src/absent.go", f.ident.Base, blob)
	if !errors.Is(err, ErrSourceUnavailable) {
		t.Fatalf("absent path = %v, want ErrSourceUnavailable", err)
	}
	if errors.Is(err, ErrSourceMisattributed) {
		t.Fatalf("an absent source must not be reported as a misattribution: %v", err)
	}

	// A pinned commit that is not in the repository at all cannot verify
	// anything, so it stays an execution failure rather than becoming "absent".
	missing := f.ident
	missing.Base = strings.Repeat("0", 40)
	err = verifyPinnedSource(ctx, f.repo, missing, "old", "src/app.go", missing.Base, blob)
	if err == nil {
		t.Fatal("a pinned commit that is not in the repository must not verify")
	}
	if errors.Is(err, ErrSourceUnavailable) || errors.Is(err, ErrSourceMisattributed) {
		t.Fatalf("an unreadable revision is an execution failure, not an evidence verdict: %v", err)
	}
}

// TestP8RejectsUnreadableObject proves a citation fails closed when the object it
// names became corrupt, instead of passing because the id is well formed.
func TestP8RejectsUnreadableObject(t *testing.T) {
	f := provenanceFixture(t)
	ctx := context.Background()
	blob := git(t, f.repo, "rev-parse", f.ident.Base+":src/app.go")
	rel := git(t, f.repo, "rev-parse", "--git-path", "objects/"+blob[:2]+"/"+blob[2:])
	objectPath := filepath.Join(f.repo, filepath.FromSlash(rel))
	// Git marks its objects read-only; Windows needs the attribute cleared before
	// the bytes can be replaced.
	if err := os.Chmod(objectPath, 0o666); err != nil {
		t.Fatalf("unlock object: %v", err)
	}
	if err := os.WriteFile(objectPath, []byte("not a zlib stream"), 0o644); err != nil {
		t.Fatalf("corrupt object: %v", err)
	}
	err := verifyPinnedSource(ctx, f.repo, f.ident, "old", "src/app.go", f.ident.Base, blob)
	if !errors.Is(err, ErrSourceMisattributed) {
		t.Fatalf("corrupt object = %v, want ErrSourceMisattributed", err)
	}
	if !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("error = %q, want it to report the object as unreadable", err)
	}
}

// TestP8AcceptsUnusualAndDeletedPaths covers paths that are easy to normalise or
// prefix-match wrongly, and a base file that the head legitimately deleted.
//
// A tab or a double quote cannot exist in a path here: Windows refuses both at the
// filesystem, and Git itself refuses a control character in a path, so those
// documented tolerances are not exercised on this platform.
func TestP8AcceptsUnusualAndDeletedPaths(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t, map[string]string{
		"src/two words.go":            "package app\n",
		"src/two  words.go":           "package app\n\nvar doubleSpace = true\n",
		"src/quote'here.go":           "package app\n\nvar quoted = true\n",
		"src/a.go":                    "package app\n\nvar a = true\n",
		"src/a.go2":                   "package app\n\nvar a2 = true\n",
		"src/a.go.bak":                "package app\n\nvar backup = true\n",
		"src/removed/collectede.go":   "package app\n\nvar collected = true\n",
		"src/unicode/\u00e5ndring.go": "package app\n",
	})
	base := commitAll(t, repo, "base")
	if err := os.Remove(filepath.Join(repo, "src", "removed", "collectede.go")); err != nil {
		t.Fatal(err)
	}
	head := commitAll(t, repo, "head")

	ident, err := ResolveIdentity(ctx, repo, base, head)
	if err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	unusual := []string{
		"src/two words.go", "src/two  words.go", "src/quote'here.go",
		"src/a.go", "src/a.go2", "src/a.go.bak", "src/unicode/\u00e5ndring.go",
	}
	for _, path := range unusual {
		blob := git(t, repo, "rev-parse", base+":"+path)
		if err := verifyPinnedSource(ctx, repo, ident, "old", path, base, blob); err != nil {
			t.Fatalf("unusual path %q must verify: %v", path, err)
		}
		if err := verifyPinnedSource(ctx, repo, ident, "new", path, head, blob); err != nil {
			t.Fatalf("unusual path %q must verify at head: %v", path, err)
		}
	}
	// A path that shares a prefix with the cited one is different source.
	prefixBlob := git(t, repo, "rev-parse", base+":src/a.go2")
	if err := verifyPinnedSource(ctx, repo, ident, "old", "src/a.go", base, prefixBlob); !errors.Is(err, ErrSourceMisattributed) {
		t.Fatalf("a prefix-related path must not satisfy the citation, got %v", err)
	}

	// A file the head deleted is still legitimate base evidence, and absent from
	// the head: the same citation is valid on one side and missing on the other.
	deleted := "src/removed/collectede.go"
	blob := git(t, repo, "rev-parse", base+":"+deleted)
	if err := verifyPinnedSource(ctx, repo, ident, "old", deleted, base, blob); err != nil {
		t.Fatalf("a deleted file is still base source: %v", err)
	}
	if err := verifyPinnedSource(ctx, repo, ident, "new", deleted, head, blob); !errors.Is(err, ErrSourceUnavailable) {
		t.Fatalf("a deleted file must be absent at head, got %v", err)
	}
}

// TestP8RejectsAnotherRunsObservation keeps run scoping: evidence from a different
// investigation is not this investigation's evidence.
func TestP8RejectsAnotherRunsObservation(t *testing.T) {
	f := provenanceFixture(t)
	baseSide := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go", "side": "old"})
	observation := observationIDFrom(t, baseSide)

	other := newExecutor("run-other", f.ident, f.inv, registryFor(t, f.ident, f.inv), NewObservationLog(), f.store, nil)
	other.enableDerivation(derivedOwnerText)
	outcome := other.Execute(context.Background(), "requirements", Call("c1", ToolIntent, map[string]any{"requirements": []any{
		map[string]any{"id": "R2", "text": "A closed account is still refused.", "source": SourcePreservedContract, "evidence_id": observation},
	}}), nil, "")
	if outcome.Action == llmloop.Complete {
		t.Fatal("a declaration must not complete the loop")
	}
	if got := statusOf(t, outcome.Content); got != StatusRejected {
		t.Fatalf("status = %s, want rejected:\n%s", got, outcome.Content)
	}
	if !strings.Contains(outcome.Content, "not an observation of this run") {
		t.Fatalf("refusal must name the run-scoping reason:\n%s", outcome.Content)
	}
}

// TestP8FindingCarriesItsRevisionBinding checks the stored record: a finding names
// the commit it was read from, and a finding rebound to the other side is stale.
func TestP8FindingCarriesItsRevisionBinding(t *testing.T) {
	f := provenanceFixture(t)
	baseSide := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go", "side": "old"})
	observation := observationIDFrom(t, baseSide)

	out := f.call(t, ToolIntent, map[string]any{"requirements": []any{
		map[string]any{"id": "R1", "text": "An expired window is rolled over after a restart.", "source": SourceOwnerStated, "basis": "Make quota rollover reliable after a restart"},
		map[string]any{"id": "R2", "text": "A closed account is still refused.", "source": SourcePreservedContract, "evidence_id": observation},
	}})
	if statusOf(t, out) != StatusComplete {
		t.Fatalf("declaration:\n%s", out)
	}
	findingOut := f.call(t, ToolFinding, map[string]any{
		"requirement_id": "R2", "path": "src/app.go", "observation_id": observation,
		"start_line": 1, "end_line": 3, "claim": "the base refuses a closed account", "claim_kind": ClaimSatisfaction,
	})
	if statusOf(t, findingOut) != StatusComplete {
		t.Fatalf("finding on base evidence:\n%s", findingOut)
	}
	stored, err := f.store.ListRun("run-derived")
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored findings = %d, err = %v", len(stored), err)
	}
	if stored[0].Commit != f.ident.Base || stored[0].Side != "old" {
		t.Fatalf("finding binds commit %q side %q, want the base %s", stored[0].Commit, stored[0].Side, f.ident.Base)
	}
	headBlobs := map[string]string{"src/app.go": stored[0].Revision}
	if err := CheckApplicable(stored[0], f.ident, headBlobs, nil); err == nil {
		t.Fatal("a base-side finding cannot be checked against the head")
	}
	rebound := stored[0]
	rebound.Commit = f.ident.Head
	if err := CheckApplicable(rebound, f.ident, nil, headBlobs); !errors.Is(err, ErrStaleSource) {
		t.Fatalf("a finding rebound to the head commit must be stale, got %v", err)
	}
}
