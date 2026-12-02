// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// runGit runs one read-only git command in dir and returns its trimmed stdout.
// The spike deliberately shells out rather than growing a source layer of its
// own: these are the same plumbing commands the existing tools already rely on.
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// runGitRaw runs one read-only git command and returns stdout verbatim. It is
// used where the output is a structured stream (NUL-delimited paths), so no
// trimming or line splitting can change a filename.
func runGitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// listTrackedFiles returns the tracked paths at revision, slash-normalized and
// sorted, which is the universe the authorized inventory is drawn from.
//
// Paths are read as a NUL-delimited stream (-z). Splitting newline-delimited
// `ls-tree` output cannot represent a filename containing a newline, and trimming
// each line would silently rename " hidden.ts" to "hidden.ts": the inventory
// would then exclude a different path than the native search provider can see.
// Each name is validated by normalizePath, so a path the tools cannot address
// exactly makes construction fail before any source is disclosed.
func listTrackedFiles(ctx context.Context, repoDir, revision string) ([]string, error) {
	out, err := runGitRaw(ctx, repoDir, "-c", "core.quotepath=false", "ls-tree", "-r", "-z", "--name-only", "--end-of-options", revision)
	if err != nil {
		return nil, fmt.Errorf("requirements: list tracked files at %s: %w", revision, err)
	}
	var files []string
	for _, name := range strings.Split(out, "\x00") {
		if name == "" {
			continue
		}
		if _, err := normalizePath(name); err != nil {
			return nil, fmt.Errorf("requirements: tracked path at %s cannot be addressed exactly: %w", revision, err)
		}
		files = append(files, name)
	}
	return files, nil
}

// resolveCommit pins a revision to a commit hash. Every result binds to the
// resolved hash, never to the symbolic name it arrived under, so a branch that
// moves cannot silently change what a finding is about.
func resolveCommit(ctx context.Context, repoDir, revision string) (string, error) {
	if strings.TrimSpace(revision) == "" {
		return "", fmt.Errorf("requirements: revision is empty")
	}
	out, err := runGit(ctx, repoDir, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("requirements: resolve revision %q: %w", revision, err)
	}
	return out, nil
}

// gitObjectType reports the kind of object an id resolves to: commit, tree, blob
// or tag. A provenance citation has to know the difference. A commit id and a
// content id are both forty hex characters and both name real objects, so a
// citation that only checks that "the sha exists" cannot tell a revision from the
// bytes found at that revision.
func gitObjectType(ctx context.Context, repoDir, oid string) (string, error) {
	if strings.TrimSpace(oid) == "" {
		return "", fmt.Errorf("requirements: object id is empty")
	}
	out, err := runGit(ctx, repoDir, "cat-file", "-t", "--end-of-options", oid)
	if err != nil {
		return "", fmt.Errorf("requirements: object %s: %w", oid, err)
	}
	return out, nil
}

// blobSHA returns the object id of path at revision, which is the source
// identity a finding cites. A file path alone is never evidence of applicability:
// the same path at another revision is different source.
func blobSHA(ctx context.Context, repoDir, revision, path string) (string, error) {
	out, err := runGit(ctx, repoDir, "rev-parse", "--verify", "--end-of-options", revision+":"+path)
	if err != nil {
		return "", fmt.Errorf("requirements: source %q at %s: %w", path, revision, err)
	}
	return out, nil
}

func originURL(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return out
}
