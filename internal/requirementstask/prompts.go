// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"embed"
	"strings"
)

//go:embed prompts/*.md
var promptFS embed.FS

// Prompt markers identify a request's purpose from its content alone, which is
// how the request counter can label auxiliary inference without trusting a call
// site to report itself.
const (
	graceMarker       = "[FINAL SUBMISSION REQUEST]"
	compressionMarker = "[CONTEXT COMPRESSION]"
)

var (
	systemPrompt             = mustPrompt("requirements_system.md")
	intentPrompt             = mustPrompt("requirements_intent.md")
	gracePrompt              = graceMarker + "\n" + mustPrompt("requirements_grace.md")
	compressionSystemPrompt  = compressionMarker + "\n" + mustPrompt("requirements_compression_system.md")
	compressionUserPrompt    = mustPrompt("requirements_compression_user.md")
	compressionSummaryPrompt = mustPrompt("requirements_compression_summary.md")
)

func mustPrompt(name string) string {
	raw, err := promptFS.ReadFile("prompts/" + name)
	if err != nil {
		panic("requirementstask: missing embedded prompt " + name)
	}
	return strings.TrimSpace(string(raw))
}
