// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"strings"
)

func (e *Executor) verifiedAbsence(ctx context.Context, args map[string]any) (absent, verified bool) {
	raw, _ := args["file_path"].(string)
	path, err := normalizePath(raw)
	if err != nil {
		return false, false
	}
	revision := e.head
	if stringArg(args, "side") == "old" {
		if e.identity.Base == "" {
			return false, false
		}
		revision = e.identity.Base
	}
	names, err := listTrackedFiles(ctx, e.identity.Repository, revision)
	if err != nil {
		return false, false
	}
	for _, name := range names {
		if name == path {
			return false, true
		}
	}
	return true, true
}

func isNoMatch(out string) bool {
	trimmed := strings.TrimSpace(out)
	return trimmed == "No matches found" || trimmed == "// The file was not found" || trimmed == ""
}

// observe records the source window a file_read actually returned, so a finding
// can only cite bytes the run saw. It returns the observation id.
func (e *Executor) observe(ctx context.Context, args map[string]any, out string) string {
	path, _ := args["file_path"].(string)
	norm, err := normalizePath(path)
	if err != nil {
		return ""
	}
	side, commit := "new", e.head
	if stringArg(args, "side") == "old" {
		if e.identity.Base == "" {
			return ""
		}
		side, commit = "old", e.identity.Base
	}
	key := side + "\x00" + norm
	e.mu.Lock()
	revision, cached := e.revisions[key]
	e.mu.Unlock()
	if !cached {
		if revision, err = blobSHA(ctx, e.identity.Repository, commit, norm); err != nil {
			return ""
		}
		e.mu.Lock()
		e.revisions[key] = revision
		e.mu.Unlock()
	}
	// The citable range is the range of fully rendered lines that were actually
	// present in the admitted result, never the range the model asked for.
	window, ok := observedWindow(out)
	if !ok {
		return ""
	}
	obs := e.obs.RecordAt(side, commit, norm, revision, window.start, window.end, out)
	e.mu.Lock()
	e.lastObservation = obs.ID
	e.mu.Unlock()
	return obs.ID
}

// observationReserve is the space an observation suffix needs, so it can be
// subtracted from the admission limit before the result is rendered.
const observationReserve = len("\nOBSERVATION: obs-0123456789abcdef\n")

// sourceWindow is the range of source lines a tool actually displayed in full.
