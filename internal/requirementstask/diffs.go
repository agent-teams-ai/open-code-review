// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"fmt"
	"strings"
)

// change is one entry of `git diff --name-status` between the candidate's base
// and head. oldPath is set only for a rename or copy, where the diff text names
// both sides.
type change struct {
	status  byte
	oldPath string
	newPath string
}

// BuildDiffs derives the candidate's per-path diff text from the pinned base and
// head commits.
//
// Diff content cannot go through SetManagedContextExclusions: the native
// file_read_diff provider serves whatever a caller-supplied DiffMap holds and
// never re-checks authorization per path, so provenance has to be established
// when the map is built. Deriving the text from git means a diff can only exist
// for an authorized path at the two pinned revisions, and no caller-supplied text
// can introduce a hunk that those commits do not contain.
//
// A path that is authorized at head but whose diff would name another path (a
// rename or copy out of an excluded directory) is dropped: the diff header would
// otherwise disclose the excluded source's path even though its content is never
// read.
func BuildDiffs(ctx context.Context, ident Identity, inv *Inventory) (map[string]string, error) {
	if ident.Base == "" {
		return nil, nil
	}
	out, err := runGit(ctx, ident.Repository,
		"--literal-pathspecs", "-c", "core.quotepath=false",
		"diff", "--no-color", "--no-ext-diff", "--find-renames", "--find-copies",
		"--name-status", "-z", ident.Base, ident.Head)
	if err != nil {
		return nil, fmt.Errorf("requirements: list candidate changes: %w", err)
	}
	changes, err := parseNameStatus(out)
	if err != nil {
		return nil, err
	}

	diffs := make(map[string]string, len(changes))
	for _, c := range changes {
		paths := []string{c.newPath}
		if c.oldPath != "" {
			paths = append(paths, c.oldPath)
		}
		authorized := true
		for _, name := range paths {
			if status, ok := inv.Allows(name); !ok {
				_ = status
				authorized = false
			}
		}
		if !authorized {
			continue
		}
		text, err := runGit(ctx, ident.Repository,
			"--literal-pathspecs", "-c", "core.quotepath=false",
			"diff", "--no-color", "--no-ext-diff", ident.Base, ident.Head, "--", c.newPath)
		if err != nil {
			return nil, fmt.Errorf("requirements: diff %q: %w", c.newPath, err)
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		diffs[c.newPath] = text
	}
	return diffs, nil
}

// parseNameStatus decodes `git diff --name-status -z` output. With -z every field
// is NUL-terminated and no path is quoted, which is why a path containing a tab,
// a quote or a non-ASCII byte survives intact.
func parseNameStatus(out string) ([]change, error) {
	if out == "" {
		return nil, nil
	}
	fields := strings.Split(out, "\x00")
	var changes []change
	for index := 0; index < len(fields); index++ {
		status := strings.TrimSpace(fields[index])
		if status == "" {
			continue
		}
		kind := status[0]
		switch kind {
		case 'R', 'C':
			if index+2 >= len(fields) {
				return nil, fmt.Errorf("requirements: truncated rename entry in candidate changes")
			}
			changes = append(changes, change{status: kind, oldPath: fields[index+1], newPath: fields[index+2]})
			index += 2
		default:
			if index+1 >= len(fields) {
				return nil, fmt.Errorf("requirements: truncated entry in candidate changes")
			}
			changes = append(changes, change{status: kind, newPath: fields[index+1]})
			index++
		}
	}
	return changes, nil
}
