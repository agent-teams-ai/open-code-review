// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"strings"
)

type sourceWindow struct {
	start int
	end   int
}

// lineCutMarker is the provider's own mid-line cut marker. A line carrying it
// was not shown in full, so it is not citable.
const lineCutMarker = "…[line truncated,"

// observedWindow derives the citable range from the rendered result itself. It
// fails closed: a truncated suffix, a partially displayed line, or a gap in the
// numbering ends the citable range at the last fully visible line.
func observedWindow(out string) (sourceWindow, bool) {
	body := out
	if idx := strings.Index(body, "\n[TRUNCATED:"); idx >= 0 {
		body = body[:idx]
	}
	if !strings.HasSuffix(body, "\n") {
		// The final line was cut mid-render and is not fully visible.
		if idx := strings.LastIndex(body, "\n"); idx >= 0 {
			body = body[:idx+1]
		} else {
			return sourceWindow{}, false
		}
	}
	window := sourceWindow{}
	previous := 0
	for _, line := range strings.Split(body, "\n") {
		number, ok := renderedLineNumber(line)
		if !ok {
			continue
		}
		if strings.Contains(line, lineCutMarker) {
			break
		}
		if previous != 0 && number != previous+1 {
			break
		}
		if window.start == 0 {
			window.start = number
		}
		window.end = number
		previous = number
	}
	if window.start == 0 || window.end == 0 {
		return sourceWindow{}, false
	}
	return window, true
}

// renderedLineNumber reads the provider's "<n>|content" line prefix.
func renderedLineNumber(line string) (int, bool) {
	bar := strings.IndexByte(line, '|')
	if bar <= 0 {
		return 0, false
	}
	number := 0
	for _, r := range line[:bar] {
		if r < '0' || r > '9' {
			return 0, false
		}
		number = number*10 + int(r-'0')
	}
	if number <= 0 {
		return 0, false
	}
	return number, true
}

// parseShownRange reads LINE_RANGE from a file_read result header.
func parseShownRange(out string, fallback int) int {
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "LINE_RANGE: ") {
			continue
		}
		var start, end int
		if _, err := fmt.Sscanf(strings.TrimPrefix(line, "LINE_RANGE: "), "%d-%d", &start, &end); err == nil && end >= start {
			return end
		}
	}
	return fallback
}
