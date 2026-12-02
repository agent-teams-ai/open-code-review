// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// bundleSection is one changed file's diff as the bounded request actually shows
// it. Text is exactly the visible bytes: when the bundle budget cuts a file, the
// section holds the truncated text and its marker, so an observation can never
// cover lines the model did not receive.
type bundleSection struct {
	Path          string
	Text          string
	ObservationID string
}

// buildBundleSections assembles the deterministic bundle. It is the only place
// the per-file truncation happens, so what is rendered and what is citable are
// the same bytes.
func buildBundleSections(diffs map[string]string, limit int) []bundleSection {
	if limit <= 0 {
		limit = DefaultMaxBundleBytes
	}
	paths := make([]string, 0, len(diffs))
	for name := range diffs {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	out := make([]bundleSection, 0, len(paths))
	remaining := limit
	for _, name := range paths {
		// Reserve room for the per-file header the renderer adds around the text.
		reserve := len(name) + 160
		if remaining <= reserve {
			out = append(out, bundleSection{Text: "[Bundle budget exhausted: the remaining changed files were not shown. This omission is not evidence of absence.]\n"})
			return out
		}
		text := diffs[name]
		if len(text) > remaining-reserve {
			keep := runeBoundary(text, remaining-reserve-200)
			text = text[:keep] + fmt.Sprintf("\n[TRUNCATED: %d bytes of this file's diff were not shown.]\n", len(diffs[name])-keep)
		}
		out = append(out, bundleSection{Path: name, Text: text})
		remaining -= len(text) + reserve
	}
	return out
}

// sealBundleSections records every visible section in the run's observation log.
// The citation a model may make is therefore a real observation of bytes it was
// shown, bound to the candidate head, not a path it named.
func sealBundleSections(sections []bundleSection, obs *ObservationLog, head string) int {
	sealed := 0
	for i := range sections {
		if sections[i].Path == "" || sections[i].Text == "" {
			continue
		}
		sum := sha256.Sum256([]byte(sections[i].Text))
		revision := "bundle:" + hex.EncodeToString(sum[:12])
		recorded := obs.RecordAt("new", head, sections[i].Path, revision, 1, bundleLineCount(sections[i].Text), sections[i].Text)
		sections[i].ObservationID = recorded.ID
		sealed++
	}
	return sealed
}

// bundleLineCount is the number of citable lines in one section. A trailing
// newline does not open an empty line, so the last cited line is a line that
// carries evidence.
func bundleLineCount(text string) int {
	if text == "" {
		return 0
	}
	lines := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		lines++
	}
	return lines
}
