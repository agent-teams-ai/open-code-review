// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestG8FileReadOf256KiBIsAdmittedUnderTheLimit(t *testing.T) {
	// One byte under the native file_read ceiling of 256 KiB, as many short lines.
	var body strings.Builder
	for i := 0; body.Len() < 256*1024-32; i++ {
		fmt.Fprintf(&body, "%06d %s\n", i, strings.Repeat("y", 90))
	}
	f := newFixture(t, map[string]string{"big.txt": body.String()}, []string{"big.txt"})

	content := f.call(t, ToolFileRead, map[string]any{"file_path": "big.txt"})
	if len(content) > MaxToolResultBytes {
		t.Fatalf("result is %d bytes, over the %d-byte limit", len(content), MaxToolResultBytes)
	}
	if got := statusOf(t, content); got != StatusTruncated {
		t.Fatalf("status = %s, want truncated for a 256 KiB source", got)
	}
	if !strings.Contains(content, "bytes omitted") {
		t.Fatalf("truncation marker missing:\n%s", content)
	}
	if !utf8.ValidString(content) {
		t.Fatal("truncated result is not valid UTF-8")
	}
}

func TestG8LargeSearchIsTruncatedNotAbsent(t *testing.T) {
	files := make(map[string]string, 150)
	authorized := make([]string, 0, 150)
	// Long match lines: 100 rendered matches then exceed the tool-result limit,
	// so the 8 KiB admission cap and the provider's own 100-match cap are both
	// exercised by one call.
	line := strings.Repeat("z", 200) + " needle\n"
	for i := 0; i < 150; i++ {
		name := fmt.Sprintf("src/f%03d.txt", i)
		files[name] = line
		authorized = append(authorized, name)
	}
	f := newFixture(t, files, authorized)

	content := f.call(t, ToolCodeSearch, map[string]any{"search_text": "needle"})
	if len(content) > MaxToolResultBytes {
		t.Fatalf("search result is %d bytes, over the %d-byte limit", len(content), MaxToolResultBytes)
	}
	if got := statusOf(t, content); got != StatusTruncated {
		t.Fatalf("status = %s, want truncated for 150 matching files", got)
	}
	if strings.Contains(content, "No matches found") {
		t.Fatalf("truncated search must not read as no matches:\n%s", content)
	}
	if !strings.Contains(content, "Showing the first") {
		t.Fatalf("provider truncation note was lost:\n%s", content)
	}
	if !utf8.ValidString(content) {
		t.Fatal("truncated search result is not valid UTF-8")
	}
}

func TestG8AdmitBoundaryIsExact(t *testing.T) {
	header := "STATUS: complete\n"
	exact := strings.Repeat("a", MaxToolResultBytes-len(header))
	if got := Admit(StatusComplete, exact); len(got) != MaxToolResultBytes {
		t.Fatalf("exact-limit body admitted as %d bytes, want %d", len(got), MaxToolResultBytes)
	} else if statusOf(t, got) != StatusComplete {
		t.Fatal("an exactly-fitting body must stay complete")
	}

	over := Admit(StatusComplete, exact+"a")
	if len(over) > MaxToolResultBytes {
		t.Fatalf("over-limit body admitted as %d bytes", len(over))
	}
	if statusOf(t, over) != StatusTruncated {
		t.Fatal("an over-limit body must be reported truncated")
	}
}

func TestG8MultibyteTruncationKeepsUTF8(t *testing.T) {
	// Three-byte runes guarantee that a naive byte cut lands mid-rune.
	body := strings.Repeat("汉", 4000) // allow-non-english: fixture exercises multibyte rune boundaries
	got := Admit(StatusComplete, body)
	if len(got) > MaxToolResultBytes {
		t.Fatalf("multibyte result is %d bytes", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("byte cut split a multibyte rune")
	}
}

func TestG8ErrorResultsAreBoundedAndTyped(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\n"}, []string{"src/app.go"})
	content := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go", "start_line": 99, "end_line": 1})
	if got := statusOf(t, content); got != StatusFailed {
		t.Fatalf("invalid range status = %s, want failed", got)
	}
	if len(content) > MaxToolResultBytes {
		t.Fatalf("error result exceeded the limit: %d bytes", len(content))
	}
}
