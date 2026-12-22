// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

// MaxToolResultBytes bounds one model-visible tool result. It covers the status
// line, the body and any truncation marker: the limit applies to the whole
// admitted string, so a caller can enforce it by measuring what the loop receives.
const MaxToolResultBytes = 8192

// Tool names. The four source tools are the existing native providers; the two
// submission tools belong to this task.
const (
	ToolFileRead     = "file_read"
	ToolFileFind     = "file_find"
	ToolCodeSearch   = "code_search"
	ToolFileReadDiff = "file_read_diff"
	ToolFinding      = "submit_finding"
	ToolResult       = "submit_result"
)

// sideParameter lets a read name the revision it wants. Both sides are the same
// authorized path at two pinned commits, so naming a side cannot widen scope; it
// only chooses which candidate revision the evidence is about.
var sideParameter = map[string]any{
	"type":        "string",
	"enum":        []string{"new", "old"},
	"description": "Revision to read: new is the candidate head (default), old is the candidate base.",
}
