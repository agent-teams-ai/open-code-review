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

// listTrackedFiles returns the tracked paths at revision, slash-normalized and
// sorted, which is the universe the authorized inventory is drawn from.
func listTrackedFiles(ctx context.Context, repoDir, revision string) ([]string, error) {
	out, err := runGit(ctx, repoDir, "-c", "core.quotepath=false", "ls-tree", "-r", "--name-only", "--end-of-options", revision)
	if err != nil {
		return nil, fmt.Errorf("requirements: list tracked files at %s: %w", revision, err)
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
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
