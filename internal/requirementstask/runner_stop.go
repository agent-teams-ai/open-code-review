// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/alibaba/open-code-review/internal/llmloop"
)

func newRunID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("requirements: mint run id: %w", err)
	}
	return "run-" + hex.EncodeToString(buf[:]), nil
}

// unresolvedReason states why an unresolved requirement stayed unresolved
// without implying the candidate failed it.
func unresolvedReason(cause string) string {
	switch cause {
	case StopCauseBudgetExhausted:
		return "not established before the request budget was spent"
	case StopCauseCancelled:
		return "not established: the investigation was cancelled"
	case StopCauseMissingEvidence:
		return "not established: no authorized source could be observed"
	case StopCauseNoIntent:
		return "not established: the investigation never froze an interpretation, so nothing was judged"
	case StopCauseExecutionFailed:
		return "not established: the investigation failed"
	case StopCauseInvalidSubmission:
		return "not established: no usable final submission"
	default:
		return "not established before the investigation ended"
	}
}

// classifyStop maps the loop's outcome and this run's own counters onto exactly
// one stop cause. The order matters: a refusal by the admission counter is a
// budget stop even when the loop reports it as a compression stop, and a
// cancelled context is cancellation rather than an execution error.
func classifyStop(ctx context.Context, runErr error, runResult llmloop.RunResult, client *budgetClient, executor *Executor, observations int) string {
	switch {
	case runErr != nil && errors.Is(runErr, ErrRequestBudgetExceeded):
		return StopCauseBudgetExhausted
	case runErr != nil && ctx.Err() != nil:
		return StopCauseCancelled
	case runErr != nil:
		return StopCauseExecutionFailed
	case ctx.Err() != nil:
		return StopCauseCancelled
	case runResult.Completed && runResult.StopReason == llmloop.StopNone:
		if observations == 0 {
			// A submission that was produced without ever observing source is
			// not a completed assessment: nothing backs it.
			return StopCauseMissingEvidence
		}
		return StopCauseCompleted
	case runResult.Completed:
		return StopCauseBudgetExhausted
	}
	if executor.finalSubmissionRejected() {
		// A submission that reached the loop and was refused is an invalid
		// submission, not a budget stop: the failure is in what was submitted,
		// and it would be refused with a larger budget too.
		return StopCauseInvalidSubmission
	}
	switch runResult.StopReason {
	case llmloop.StopMaxRounds, llmloop.StopTokenBudget:
		return StopCauseBudgetExhausted
	case llmloop.StopCompression:
		if client.RefusedDuringCompression() {
			// Compression was refused only because the aggregate budget was
			// spent, which is a budget stop, not a compression fault.
			return StopCauseBudgetExhausted
		}
		return StopCauseExecutionFailed
	case llmloop.StopEmptyRounds:
		return StopCauseInvalidSubmission
	}
	return StopCausePartial
}

// buildRegistry assembles the existing native providers over both pinned
// revisions, installs the authorized scope as hard exclusions, then freezes.
//
// Both comparison sides carry the exclusion configuration: SetManagedContextExclusions
// configures a CodeAccess's new and old readers, so an old-side read is filtered
// by the same predicate as a new-side read instead of by a second implementation.
// Order matters: SetManagedContextExclusions panics on a frozen registry by
// design, and the freeze is what makes the scope immutable for the run.
