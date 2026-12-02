// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"
)

func (e *Executor) noteRefusal() {
	e.mu.Lock()
	e.refusals++
	e.mu.Unlock()
}

func (e *Executor) noteSearch(pattern string) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return
	}
	e.mu.Lock()
	e.searches = append(e.searches, pattern)
	e.mu.Unlock()
}

func (e *Executor) noteTruncated() {
	e.mu.Lock()
	e.truncated++
	e.mu.Unlock()
}

// coverageCounts reports what the investigation attempted, so the result can
// distinguish "searched and found nothing" from "never looked".
func (e *Executor) coverageCounts() (searches []string, truncated, refusals int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.searches...), e.truncated, e.refusals
}

// finalize derives one status per requirement. It runs after the background work
// is joined and before any status is reported, so no reader sees a half-settled
// requirement.
func (e *Executor) finalize() {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Two exercised checks that disagree about the same requirement are two
	// definitive conclusions that cannot both stand. The requirement becomes
	// inconclusive with that reason, ahead of either claim.
	conflicts := make(map[string]string)
	for id, kinds := range e.checkClaims {
		if kinds[ClaimSatisfaction] > 0 && kinds[ClaimViolation] > 0 {
			conflicts[id] = "contradictory check evidence: an exercised check passed while another exercised check failed"
		}
	}
	finalizeStatuses(e.order, e.reqs, e.insufficient, conflicts)
}

// finalSubmissionRejected reports whether the last final-submission attempt was
// refused, including the case where a valid one followed it.
func (e *Executor) finalSubmissionRejected() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.finalRejected && !e.finalSubmitted
}
