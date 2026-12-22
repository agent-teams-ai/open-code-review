// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"fmt"
	"sync"

	"github.com/alibaba/open-code-review/internal/llm"
)

type budgetClient struct {
	inner llm.LLMClient
	max   int
	mu    sync.Mutex
	used  int
	tries int
	kinds []string
	// refusals records the kind of every refused attempt, which is how the run
	// can tell "compression could not run because the budget was spent" from
	// "compression itself failed".
	refusals []string
}

func (c *budgetClient) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	kind := requestKind(req)
	c.mu.Lock()
	c.tries++
	// The final submission keeps a slot of its own: investigation, tool-follow-up
	// and compression requests can never spend the last admitted request, so
	// running out of budget degrades to a partial assessment instead of an
	// assessment with no submission at all.
	limit := c.max
	if kind != "final_submission" {
		limit = max(1, c.max-1)
	}
	if c.used >= limit {
		c.refusals = append(c.refusals, kind)
		// The attempt number is read under the lock: reading it after the unlock
		// races with another goroutine's increment.
		attempt := c.tries
		c.mu.Unlock()
		// The refusal wraps the native token-budget sentinel as well: the loop
		// already knows how to stop on a spent budget and hand over to its grace
		// round, which is exactly the stop this is. Reporting it as a plain error
		// would turn an exhausted budget into an execution failure.
		return nil, fmt.Errorf("%w: %w: request %d exceeds the admitted total %d", ErrRequestBudgetExceeded, llm.ErrTokenBudget, attempt, limit)
	}
	c.used++
	c.kinds = append(c.kinds, kind)
	c.mu.Unlock()
	return c.inner.CompletionsWithCtx(ctx, req)
}

// Used returns the number of requests admitted to the transport. A refused
// attempt is not a dispatched request, so this can never exceed the ceiling.
func (c *budgetClient) Used() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}

// Attempts returns every attempt, admitted or refused.
func (c *budgetClient) Attempts() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tries
}

// RefusedDuringCompression reports whether the budget refused a compression
// request at least once.
func (c *budgetClient) RefusedDuringCompression() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, kind := range c.refusals {
		if kind == "compression" {
			return true
		}
	}
	return false
}

// Kinds returns the classified admitted request sequence, which is how the tests
// show that no auxiliary inference happened silently.
func (c *budgetClient) Kinds() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.kinds...)
}

// Refusals returns the classified refused attempts.
func (c *budgetClient) Refusals() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.refusals...)
}

// requestKind labels a request by the tool set the loop attached to it. The tool
// set is control flow chosen by llmloop before the request exists: investigation
// rounds carry the task's tools, the grace round carries only the submission
// tool, and compression carries none.
//
// This replaces matching marker text in the messages. Text is content: an owner
// requirement, a source file or a tool result can contain the finalization
// marker, and classifying by it would let that content spend the reserved final
// request, or make a compression call consume the reserve that guarantees a
// submission. Nothing a model, a task or a repository can write changes the tool
// set, so this classification cannot be impersonated.
func requestKind(req llm.ChatRequest) string {
	switch len(req.Tools) {
	case 0:
		return "compression"
	case 1:
		if req.Tools[0].Function.Name == ToolResult {
			return "final_submission"
		}
	}
	return "investigation"
}
