// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/alibaba/open-code-review/internal/llm"
)

// ScriptedTransport is a deterministic offline transport. It exists so the spike
// can drive the real loop without a provider, an endpoint or a credential; it is
// not a production client and performs no I/O.
type ScriptedTransport struct {
	mu       sync.Mutex
	step     int
	requests int
	respond  func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)
}

// NewScriptedTransport builds a transport from a step function.
func NewScriptedTransport(respond func(step int, req llm.ChatRequest) (*llm.ChatResponse, error)) *ScriptedTransport {
	return &ScriptedTransport{respond: respond}
}

// CompletionsWithCtx implements llm.LLMClient.
func (t *ScriptedTransport) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	t.mu.Lock()
	step := t.step
	t.step++
	t.requests++
	t.mu.Unlock()
	return t.respond(step, req)
}

// StepCount reports how many requests this transport served.
func (t *ScriptedTransport) StepCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.requests
}

// ToolCallResponse builds a response containing tool calls.
func ToolCallResponse(calls ...llm.ToolCall) *llm.ChatResponse {
	empty := ""
	return &llm.ChatResponse{
		Model: "spike-offline",
		Choices: []llm.Choice{{
			Message: llm.ResponseMessage{Role: "assistant", Content: &empty, ToolCalls: calls},
		}},
	}
}

// TextResponse builds a response with no tool calls, which the loop treats as an
// empty round.
func TextResponse(text string) *llm.ChatResponse {
	body := text
	return &llm.ChatResponse{
		Model:   "spike-offline",
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Role: "assistant", Content: &body}}},
	}
}

// Call builds one tool call with JSON arguments. Arguments are encoded with
// encoding/json so an argument containing a NUL byte or a control character is
// rejected by the executor's own validation rather than by a broken escape.
func Call(id, name string, args map[string]any) llm.ToolCall {
	encoded := "{}"
	if len(args) > 0 {
		if raw, err := json.Marshal(args); err == nil {
			encoded = string(raw)
		}
	}
	return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: encoded}}
}

// NewOfflineScript returns the spike's demo investigation: read the authorized
// file, cite the observation the tool returned, then submit. It refuses to
// invent an observation id: if the tool result carried none, it submits a result
// with no finding, which is the honest outcome for "nothing was observed".
func NewOfflineScript(requirementID, path string) *ScriptedTransport {
	return NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if isFinalSubmission(req) {
			return ToolCallResponse(Call("final", ToolResult, map[string]any{
				"summary": "offline spike final submission",
			})), nil
		}
		switch step {
		case 0:
			return ToolCallResponse(Call("read", ToolFileRead, map[string]any{"file_path": path})), nil
		case 1:
			observation, endLine, ok := lastObservation(req.Messages)
			if !ok {
				return ToolCallResponse(Call("result", ToolResult, map[string]any{
					"summary": "no observation was returned, so no finding was recorded",
				})), nil
			}
			return ToolCallResponse(Call("finding", ToolFinding, map[string]any{
				"requirement_id": requirementID,
				"path":           path,
				"observation_id": observation,
				"start_line":     1,
				"end_line":       endLine,
				"claim":          "offline spike: the authorized source was read and cited",
				// The current schema requires the claim kind. The demo states the
				// reading it made instead of relying on a legacy default.
				"claim_kind": ClaimSatisfaction,
			})), nil
		default:
			return ToolCallResponse(Call("result", ToolResult, map[string]any{
				"summary": "offline spike completed with a cited finding",
			})), nil
		}
	})
}

func isFinalSubmission(req llm.ChatRequest) bool {
	for _, msg := range req.Messages {
		if text, ok := msg.Content.(string); ok && strings.Contains(text, graceMarker) {
			return true
		}
	}
	return false
}

// lastObservation reads the observation id and shown range from the most recent
// tool result, which is the only place a model legitimately learns them.
func lastObservation(messages []llm.Message) (string, int, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "tool" {
			continue
		}
		text, _ := messages[i].Content.(string)
		id := ""
		for _, line := range strings.Split(text, "\n") {
			if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "OBSERVATION: ") {
				id = strings.TrimSpace(strings.TrimPrefix(trimmed, "OBSERVATION: "))
			}
		}
		if id == "" {
			return "", 0, false
		}
		return id, parseShownRange(text, 1), true
	}
	return "", 0, false
}
