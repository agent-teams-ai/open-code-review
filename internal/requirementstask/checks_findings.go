// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"strings"
	"time"
)

// Evidence kinds a finding may cite. A source finding cites an observation the
// run actually saw; a check finding cites one admitted executable result.
const (
	EvidenceSource = "source"
	EvidenceCheck  = "check"
)

// CheckEvidenceVersion identifies the check-cited finding contract.
const CheckEvidenceVersion = "ocr.requirements-check-evidence/v1"

// normalizeEvidenceKind maps the v1 default (no field) to source, and refuses
// anything else rather than guessing which contract the caller meant.
func normalizeEvidenceKind(kind string) (string, error) {
	switch strings.TrimSpace(kind) {
	case "", EvidenceSource:
		return EvidenceSource, nil
	case EvidenceCheck:
		return EvidenceCheck, nil
	}
	return "", fmt.Errorf("%w: unknown evidence_kind %q", ErrInvalidEvidence, kind)
}

// validateCheckFinding accepts a claim that cites one admitted check. The claim
// kind and the requirement's optional/ambiguous policy were already checked by
// Validate; this function adds the check-specific rules:
//
//   - the check id must name an admitted check;
//   - that check must observe `exercises` for this requirement, so a green suite
//     whose scope never reaches the requirement cannot support satisfaction;
//   - satisfaction needs a passed check and violation needs a failed one;
//   - a not_run, unavailable or execution_error check supports neither.
func validateCheckFinding(draft FindingDraft, ident Identity, checks *CheckSet, runID string) (Finding, error) {
	checkID := strings.TrimSpace(draft.CheckID)
	if checks == nil {
		return Finding{}, fmt.Errorf("%w: no check evidence was admitted to this run", ErrUnknownCheck)
	}
	if checkID == "" {
		return Finding{}, fmt.Errorf("%w: a check finding must name check_id", ErrUnknownCheck)
	}
	if err := checks.Supports(checkID, draft.RequirementID, draft.ClaimKind); err != nil {
		return Finding{}, err
	}
	check, _ := checks.Get(checkID)
	id := checkFindingID(runID, ident.Digest, draft.RequirementID, check.ID, check.Digest, draft.ClaimKind)
	return Finding{
		SchemaVersion: FindingSchemaVersion,
		ID:            id,
		CandidateID:   ident.Digest,
		RunID:         runID,
		RequirementID: draft.RequirementID,
		EvidenceKind:  EvidenceCheck,
		CheckID:       check.ID,
		CheckDigest:   check.Digest,
		CheckStatus:   check.Status,
		Side:          "new",
		Commit:        check.Revision,
		Revision:      check.Digest,
		Claim:         strings.TrimSpace(draft.Claim),
		ClaimKind:     draft.ClaimKind,
		RecordedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

// checkFindingID derives the identity of a check-cited finding from the run, the
// candidate, the requirement and the exact evidence. A reworded claim about the
// same result is the same finding, and a different result is a different one.
func checkFindingID(runID, candidateID, requirementID, checkID, checkDigest, claimKind string) string {
	return "find-" + shortHash(runID, candidateID, requirementID, checkID, checkDigest, claimKind)
}

// applicableCheckFinding is what CheckApplicable does for a check-cited finding.
// Re-running the command is not the reader's job, so freshness is proven from
// the recorded identities instead: the candidate must still match and the
// evidence must still name its check and digest. An unexecuted check can never
// be applicable.
func applicableCheckFinding(f Finding, ident Identity) error {
	if f.CandidateID != ident.Digest {
		return fmt.Errorf("%w: finding cites %s, candidate is %s", ErrStaleCandidate, f.CandidateID, ident.Digest)
	}
	if strings.TrimSpace(f.CheckID) == "" || strings.TrimSpace(f.CheckDigest) == "" {
		return fmt.Errorf("%w: check finding does not name its check and digest", ErrInvalidEvidence)
	}
	if !f.CheckStatus.executed() {
		return fmt.Errorf("%w: check %s is %s", ErrInvalidEvidence, f.CheckID, f.CheckStatus)
	}
	return nil
}

// checkClaimConflicts reports the requirements for which the accepted check
// claims are mutually contradictory: a passing exercised check and a failing
// exercised check both claim the same requirement. Two definitive conclusions
// cannot both stand, so the requirement is inconclusive with that reason.
func checkClaimConflicts(claims map[string]map[string]int) map[string]string {
	out := make(map[string]string)
	for requirementID, kinds := range claims {
		if kinds[ClaimSatisfaction] > 0 && kinds[ClaimViolation] > 0 {
			out[requirementID] = "contradictory check evidence: an exercised check passed while another exercised check failed"
		}
	}
	return out
}

// noteCheckClaim records the claim a just-accepted finding makes, so the final
// status can detect a contradiction between two definitive check conclusions and
// can tell whether a check satisfaction has a source observation behind it.
func (e *Executor) noteCheckClaim(f Finding) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if f.ClaimKind == ClaimSatisfaction && f.EvidenceKind == EvidenceSource {
		if e.sourceSatisfactions == nil {
			e.sourceSatisfactions = make(map[string]bool)
		}
		e.sourceSatisfactions[f.RequirementID] = true
	}
	if f.EvidenceKind != EvidenceCheck {
		return
	}
	if e.checkClaims == nil {
		e.checkClaims = make(map[string]map[string]int)
	}
	kinds := e.checkClaims[f.RequirementID]
	if kinds == nil {
		kinds = make(map[string]int)
		e.checkClaims[f.RequirementID] = kinds
	}
	kinds[f.ClaimKind]++
}

// checksSnapshot returns the admitted set under the executor lock, so a
// submission cannot read it while enableChecks is replacing it.
func (e *Executor) checksSnapshot() *CheckSet {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.checks
}

// checkClaimSnapshot copies the tracked claims for the final status pass.
func (e *Executor) checkClaimSnapshot() map[string]map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]map[string]int, len(e.checkClaims))
	for requirementID, kinds := range e.checkClaims {
		copied := make(map[string]int, len(kinds))
		for kind, count := range kinds {
			copied[kind] = count
		}
		out[requirementID] = copied
	}
	return out
}
