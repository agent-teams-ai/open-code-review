// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"unicode/utf8"

	"github.com/alibaba/open-code-review/internal/llm"
)

// ToolDefs returns the investigation tool set. Definitions are static so the
// model cannot be handed a tool the executor would not dispatch. submit_result is
// part of it: an investigation that finishes early must be able to close without
// spending the reserved final request, exactly as the existing behavior task
// exposes its submission tool in the main round.
func ToolDefs() []llm.ToolDef { return ToolDefsFor(false) }

// ToolDefsFor offers the declaration tool only when the run has to derive its
// own interpretation. A supplied-intent run sees exactly the tool set the frozen
// P3 runs saw, so the two paths are not silently different investigations.
func ToolDefsFor(derive bool) []llm.ToolDef { return ToolDefsForMode(derive, false) }

// ToolDefsForMode adds the bounded variant. A bounded run has no source tools at
// all: the evidence it may use was assembled mechanically before the request, so
// it can neither widen the bundle nor spend a request re-reading it.
func ToolDefsForMode(derive, bounded bool) []llm.ToolDef {
	if !bounded {
		defs := sourceToolDefs()
		defs = append(defs, ResultToolDef(), FindingToolDef())
		if !derive {
			return defs
		}
		return append([]llm.ToolDef{IntentToolDef()}, defs...)
	}
	defs := []llm.ToolDef{FindingToolDef(), ResultToolDef()}
	if !derive {
		return defs
	}
	return append([]llm.ToolDef{IntentToolDef()}, defs...)
}

func sourceToolDefs() []llm.ToolDef {
	return []llm.ToolDef{
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFileRead,
				Description: "Read an authorized source file at a bound revision. Returns STATUS, then numbered lines.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"file_path":  map[string]any{"type": "string"},
						"start_line": map[string]any{"type": "integer"},
						"end_line":   map[string]any{"type": "integer"},
						"side":       sideParameter,
					},
					"required": []string{"file_path"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFileFind,
				Description: "Find files by name inside the authorized inventory.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query_name":     map[string]any{"type": "string"},
						"case_sensitive": map[string]any{"type": "boolean"},
						"side":           sideParameter,
					},
					"required": []string{"query_name"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolCodeSearch,
				Description: "Search text inside the authorized inventory. An empty result is not proof of absence.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"search_text":     map[string]any{"type": "string"},
						"case_sensitive":  map[string]any{"type": "boolean"},
						"use_perl_regexp": map[string]any{"type": "boolean"},
						"file_patterns":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"side":            sideParameter,
					},
					"required": []string{"search_text"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        ToolFileReadDiff,
				Description: "Read the candidate diff for authorized paths.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path_array": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
					"required": []string{"path_array"},
				},
			},
		},
	}
}

// FindingToolDef describes submit_finding. A source claim names the observation it
// cites; a check claim names one admitted check. The required list is therefore
// the intersection, and the executor enforces the rest per evidence kind rather
// than letting a schema accept a claim with no evidence at all.
func FindingToolDef() llm.ToolDef {
	return llm.ToolDef{
		Type: "function",
		Function: llm.FunctionDef{
			Name:        ToolFinding,
			Description: "Record one requirement decision backed by an observation_id or by an admitted check_id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"requirement_id": map[string]any{"type": "string"},
					"evidence_kind": map[string]any{
						"type":        "string",
						"enum":        []string{EvidenceSource, EvidenceCheck},
						"description": "source cites an observation this run read; check cites one admitted executable result.",
					},
					"check_id":       map[string]any{"type": "string"},
					"path":           map[string]any{"type": "string"},
					"observation_id": map[string]any{"type": "string"},
					"start_line":     map[string]any{"type": "integer"},
					"end_line":       map[string]any{"type": "integer"},
					"claim":          map[string]any{"type": "string"},
					"claim_kind": map[string]any{
						"type": "string",
						"enum": []string{ClaimSatisfaction, ClaimViolation},
						"description": "satisfaction when the observed source supports the requirement, " +
							"violation when it demonstrates the requirement is not met.",
					},
				},
				"required": []string{"requirement_id", "claim", "claim_kind"},
			},
		},
	}
}

// ResultToolDef is the only tool available in the final submission request, so a
// spent investigation budget cannot be used to open new source reads.
func ResultToolDef() llm.ToolDef {
	return llm.ToolDef{
		Type: "function",
		Function: llm.FunctionDef{
			Name:        ToolResult,
			Description: "Declare the investigation finished and summarize what was established.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"summary": map[string]any{"type": "string"},
					"insufficient": map[string]any{
						"type": "array",
						"description": "Requirements you examined but could not establish from authorized source, " +
							"with the reason. Omit a requirement entirely rather than listing it here if you never examined it.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"requirement_id": map[string]any{"type": "string"},
								"reason":         map[string]any{"type": "string"},
							},
							"required": []string{"requirement_id", "reason"},
						},
					},
				},
				"required": []string{"summary"},
			},
		},
	}
}

// Admit renders one model-visible tool result under the byte limit. The status
// line is always first, so truncation, exclusion and absence are distinguishable
// by a machine reader even when the body itself was cut.
func Admit(status Status, body string) string {
	return admit(status, body, MaxToolResultBytes)
}

func admit(status Status, body string, limit int) string {
	header := "STATUS: " + string(status) + "\n"
	if len(header)+len(body) <= limit {
		return header + body
	}
	// Truncation is itself a status change, so the header is recomputed and the
	// marker length is solved for rather than guessed.
	truncatedHeader := "STATUS: " + string(StatusTruncated) + "\n"
	cut := limit - len(truncatedHeader) - 160
	if cut < 0 {
		cut = 0
	}
	marker := ""
	for i := 0; i < 3; i++ {
		if cut > len(body) {
			cut = len(body)
		}
		cut = runeBoundary(body, cut)
		omitted := len(body) - cut
		marker = fmt.Sprintf("\n[TRUNCATED: %d bytes omitted at the %d-byte tool-result limit. The omitted text was not shown and is not evidence of absence.]\n",
			omitted, limit)
		if len(truncatedHeader)+cut+len(marker) <= limit {
			break
		}
		cut -= len(truncatedHeader) + cut + len(marker) - limit
		if cut < 0 {
			cut = 0
		}
	}
	if cut > len(body) {
		cut = len(body)
	}
	return truncatedHeader + body[:cut] + marker
}

// runeBoundary backs a byte cut up to a UTF-8 rune start so a multibyte character
// is never split in half.
func runeBoundary(s string, cut int) int {
	if cut >= len(s) {
		return len(s)
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return cut
}

// Executor dispatches the task's tools. It is the single place where a
// model-supplied path becomes source access, so scope checks live here and run
// before any provider is invoked.
