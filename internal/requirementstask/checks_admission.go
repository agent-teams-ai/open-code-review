// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// CheckSet is the admitted evidence bundle for one run. A check exists here only
// after it passed admission, so a reference to it is a reference to real,
// revision-bound evidence rather than to a string the model invented.
type CheckSet struct {
	Revision string
	Digest   string
	order    []string
	byID     map[string]CheckEvidence
}

// AdmitChecks validates the caller-supplied results against the resolved
// candidate and returns the set a run may cite. It fails closed: an ambiguous
// revision, an unknown status, or counts that contradict the status refuse the
// whole set rather than admitting the plausible parts.
func AdmitChecks(checks []CheckEvidence, ident Identity, reqs []Requirement) (*CheckSet, error) {
	if len(checks) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(ident.Head) == "" {
		return nil, fmt.Errorf("%w: the candidate head is not resolved", ErrStaleCheck)
	}
	known := make(map[string]bool, len(reqs))
	for _, req := range reqs {
		known[req.ID] = true
	}
	set := &CheckSet{Revision: ident.Head, byID: make(map[string]CheckEvidence, len(checks))}
	digests := make([]string, 0, len(checks))
	for _, raw := range checks {
		check, err := admitCheck(raw, ident, known)
		if err != nil {
			return nil, err
		}
		if _, dup := set.byID[check.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate check id %q", ErrInvalidCheck, check.ID)
		}
		set.byID[check.ID] = check
		set.order = append(set.order, check.ID)
		digests = append(digests, check.Digest)
	}
	sort.Strings(set.order)
	sort.Strings(digests)
	sum := sha256.Sum256([]byte(strings.Join(append([]string{ident.Head}, digests...), "\x00")))
	set.Digest = "checks-" + hex.EncodeToString(sum[:12])
	return set, nil
}

func admitCheck(raw CheckEvidence, ident Identity, known map[string]bool) (CheckEvidence, error) {
	check := raw
	check.ID = strings.TrimSpace(raw.ID)
	check.Command = strings.TrimSpace(raw.Command)
	check.Revision = strings.TrimSpace(raw.Revision)
	check.Environment = strings.TrimSpace(raw.Environment)
	check.Provenance = strings.TrimSpace(raw.Provenance)
	check.Digest = ""
	if check.ID == "" {
		return CheckEvidence{}, fmt.Errorf("%w: a check has no id", ErrInvalidCheck)
	}
	if check.Command == "" {
		return CheckEvidence{}, fmt.Errorf("%w: check %s has no command", ErrInvalidCheck, check.ID)
	}
	if !check.Status.valid() {
		return CheckEvidence{}, fmt.Errorf("%w: check %s has unknown status %q", ErrInvalidCheck, check.ID, check.Status)
	}
	if check.Revision == "" {
		return CheckEvidence{}, fmt.Errorf("%w: check %s does not name its revision", ErrInvalidCheck, check.ID)
	}
	if check.Revision != ident.Head {
		return CheckEvidence{}, fmt.Errorf("%w: check %s ran at %s, candidate head is %s",
			ErrStaleCheck, check.ID, check.Revision, ident.Head)
	}
	if check.CandidateDigest != "" && check.CandidateDigest != ident.Digest {
		return CheckEvidence{}, fmt.Errorf("%w: check %s cites %s, candidate is %s",
			ErrForeignCheck, check.ID, check.CandidateDigest, ident.Digest)
	}
	if check.Environment == "" {
		return CheckEvidence{}, fmt.Errorf("%w: check %s does not name its execution environment", ErrInvalidCheck, check.ID)
	}
	if check.Provenance == "" {
		return CheckEvidence{}, fmt.Errorf("%w: check %s does not record how the result was obtained", ErrInvalidCheck, check.ID)
	}
	if check.Passed < 0 || check.Failed < 0 || check.Skipped < 0 {
		return CheckEvidence{}, fmt.Errorf("%w: check %s has a negative count", ErrInvalidCheck, check.ID)
	}
	if err := checkCountsConsistent(check); err != nil {
		return CheckEvidence{}, err
	}
	files, err := normalizeCheckFiles(check.ID, check.Files)
	if err != nil {
		return CheckEvidence{}, err
	}
	check.Files = files
	coverage, err := normalizeCoverage(check, known)
	if err != nil {
		return CheckEvidence{}, err
	}
	check.Coverage = coverage
	check.SchemaVersion = CheckSchemaVersion
	check.Digest = checkDigest(check)
	return check, nil
}

// checkCountsConsistent refuses a status that the counts contradict. It is the
// rule that keeps `not_run` and `unavailable` from being presented as a pass.
func checkCountsConsistent(check CheckEvidence) error {
	switch check.Status {
	case CheckPassed:
		if check.Failed > 0 {
			return fmt.Errorf("%w: check %s is passed with %d failed assertions", ErrInvalidCheck, check.ID, check.Failed)
		}
		if check.Passed == 0 {
			return fmt.Errorf("%w: check %s reports no executed assertion; that is not_run, not passed", ErrInvalidCheck, check.ID)
		}
		if !check.HasExitCode || check.ExitCode != 0 {
			return fmt.Errorf("%w: check %s is passed without a zero exit code", ErrInvalidCheck, check.ID)
		}
	case CheckFailed:
		if check.Failed == 0 && (!check.HasExitCode || check.ExitCode == 0) {
			return fmt.Errorf("%w: check %s is failed without a failing count or a non-zero exit code", ErrInvalidCheck, check.ID)
		}
	case CheckNotRun, CheckUnavailable, CheckExecutionError:
		if check.Passed > 0 || check.Failed > 0 {
			return fmt.Errorf("%w: check %s is %s but reports executed assertions", ErrInvalidCheck, check.ID, check.Status)
		}
		if check.HasExitCode && check.ExitCode == 0 {
			return fmt.Errorf("%w: check %s is %s with a successful exit code", ErrInvalidCheck, check.ID, check.Status)
		}
	}
	return nil
}

func normalizeCheckFiles(id string, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(files))
	out := make([]string, 0, len(files))
	for _, name := range files {
		norm, err := normalizePath(name)
		if err != nil {
			return nil, fmt.Errorf("%w: check %s: %v", ErrInvalidCheck, id, err)
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	return out, nil
}

func normalizeCoverage(check CheckEvidence, known map[string]bool) ([]CheckCoverageNote, error) {
	if len(check.Coverage) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(check.Coverage))
	out := make([]CheckCoverageNote, 0, len(check.Coverage))
	for _, note := range check.Coverage {
		id := strings.TrimSpace(note.RequirementID)
		if id == "" {
			return nil, fmt.Errorf("%w: check %s has a coverage note with no requirement", ErrInvalidCheck, check.ID)
		}
		if seen[id] {
			return nil, fmt.Errorf("%w: check %s has two coverage notes for %s", ErrInvalidCheck, check.ID, id)
		}
		if !note.Coverage.valid() {
			return nil, fmt.Errorf("%w: check %s has unknown coverage %q for %s", ErrInvalidCheck, check.ID, note.Coverage, id)
		}
		if len(known) > 0 && !known[id] {
			return nil, fmt.Errorf("%w: check %s covers unknown requirement %s", ErrInvalidCheck, check.ID, id)
		}
		seen[id] = true
		out = append(out, CheckCoverageNote{RequirementID: id, Coverage: note.Coverage, Observed: strings.TrimSpace(note.Observed)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RequirementID < out[j].RequirementID })
	return out, nil
}

// checkDigest identifies the exact evidence a finding cites: the command, the
// revision, the outcome and the declared scope. It excludes the digest field
// itself and any wall-clock observation, so two readings of the same result
// produce the same identity.
func checkDigest(check CheckEvidence) string {
	clone := check
	clone.Digest = ""
	clone.CandidateDigest = ""
	payload, err := json.Marshal(clone)
	if err != nil {
		// The struct is composed of marshalable fields; a failure here is a
		// programming error, and the empty digest then fails closed at admission.
		return ""
	}
	sum := sha256.Sum256(payload)
	return "chk-" + hex.EncodeToString(sum[:12])
}

// Get returns one admitted check.
func (s *CheckSet) Get(id string) (CheckEvidence, bool) {
	if s == nil {
		return CheckEvidence{}, false
	}
	check, ok := s.byID[id]
	return check, ok
}

// Len reports how many checks were admitted.
func (s *CheckSet) Len() int {
	if s == nil {
		return 0
	}
	return len(s.order)
}

// Supports decides whether one admitted check can support one claim about one
// requirement. A check is evidence only for the behaviour it exercised: a green
// suite whose scope does not reach the requirement is not support for it, and a
// failing check outside the requirement's scope is not a violation of it.
func (s *CheckSet) Supports(checkID, requirementID, claimKind string) error {
	check, ok := s.Get(checkID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownCheck, checkID)
	}
	note, ok := check.coverageFor(requirementID)
	if !ok {
		return fmt.Errorf("%w: check %s makes no observation about requirement %s", ErrUnsupportedCheckClaim, check.ID, requirementID)
	}
	if note.Coverage != CoverageExercises {
		return fmt.Errorf("%w: check %s observes %s for requirement %s, not that it exercises it",
			ErrUnsupportedCheckClaim, check.ID, note.Coverage, requirementID)
	}
	if !check.Status.executed() {
		return fmt.Errorf("%w: check %s has status %s, so it establishes nothing about requirement %s",
			ErrUnsupportedCheckClaim, check.ID, check.Status, requirementID)
	}
	switch claimKind {
	case ClaimSatisfaction:
		if check.Status != CheckPassed {
			return fmt.Errorf("%w: check %s is %s, so it cannot support satisfaction of %s",
				ErrUnsupportedCheckClaim, check.ID, check.Status, requirementID)
		}
	case ClaimViolation:
		if check.Status != CheckFailed {
			return fmt.Errorf("%w: check %s is %s, so it cannot support a violation of %s",
				ErrUnsupportedCheckClaim, check.ID, check.Status, requirementID)
		}
	default:
		return fmt.Errorf("%w: unknown claim kind %q", ErrUnsupportedCheckClaim, claimKind)
	}
	return nil
}

func (c CheckEvidence) coverageFor(requirementID string) (CheckCoverageNote, bool) {
	for _, note := range c.Coverage {
		if note.RequirementID == requirementID {
			return note, true
		}
	}
	return CheckCoverageNote{}, false
}

// Report projects the admitted set into the result document.
func (s *CheckSet) Report() *CheckReport {
	if s == nil {
		return nil
	}
	report := &CheckReport{SchemaVersion: CheckSchemaVersion, Digest: s.Digest, Revision: s.Revision, Checks: len(s.order),
		Entries: make([]CheckEntry, 0, len(s.order))}
	for _, id := range s.order {
		check := s.byID[id]
		entry := CheckEntry{ID: check.ID, Command: check.Command, Status: check.Status, ExitCode: check.ExitCode,
			HasExit: check.HasExitCode, Passed: check.Passed, Failed: check.Failed, Skipped: check.Skipped,
			Coverage: append([]CheckCoverageNote(nil), check.Coverage...)}
		switch check.Status {
		case CheckPassed:
			report.Passed++
		case CheckFailed:
			report.Failed++
		case CheckNotRun:
			report.NotRun++
		case CheckUnavailable:
			report.Unavailable++
		case CheckExecutionError:
			report.ExecutionError++
		}
		report.Entries = append(report.Entries, entry)
	}
	return report
}
