// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import "errors"

// CheckSchemaVersion identifies one executable-check evidence document.
const CheckSchemaVersion = "ocr.requirements-check/v1"

// Check admission failures. Every one of them refuses the evidence; none of them
// degrades a definitive claim into a weaker one silently.
var (
	ErrStaleCheck            = errors.New("requirements: check result is bound to another revision")
	ErrForeignCheck          = errors.New("requirements: check result belongs to another candidate")
	ErrInvalidCheck          = errors.New("requirements: check evidence is malformed")
	ErrUnknownCheck          = errors.New("requirements: unknown check id")
	ErrUnsupportedCheckClaim = errors.New("requirements: check evidence cannot support this claim")
)

// CheckStatus is the execution outcome of one explicitly authorized check. It is
// deliberately not a pass/fail boolean: a check that never ran, could not run, or
// failed to start is not a failing assertion, and none of them is a pass.
type CheckStatus string

const (
	// CheckPassed means the command executed and every assertion it ran passed.
	CheckPassed CheckStatus = "passed"
	// CheckFailed means the command executed and at least one assertion failed,
	// or it exited non-zero.
	CheckFailed CheckStatus = "failed"
	// CheckNotRun means the command was defined but never executed, including a
	// run that executed zero assertions.
	CheckNotRun CheckStatus = "not_run"
	// CheckUnavailable means no runner or environment could execute the command.
	CheckUnavailable CheckStatus = "unavailable"
	// CheckExecutionError means the command started but the runner itself failed,
	// so nothing can be concluded about the assertions.
	CheckExecutionError CheckStatus = "execution_error"
)

func (s CheckStatus) valid() bool {
	switch s {
	case CheckPassed, CheckFailed, CheckNotRun, CheckUnavailable, CheckExecutionError:
		return true
	}
	return false
}

// executed reports whether the status describes assertions that actually ran.
// Only an executed check can support a verdict about behaviour.
func (s CheckStatus) executed() bool { return s == CheckPassed || s == CheckFailed }

// CheckCoverage is how far one check exercises one requirement, as observed by
// whoever recorded the evidence. `exercises` means the check asserts the required
// behaviour itself; a lexical mention of a route is not enough to claim it.
type CheckCoverage string

const (
	CoverageExercises CheckCoverage = "exercises"
	CoveragePartial   CheckCoverage = "partial"
	CoverageNone      CheckCoverage = "none"
	CoverageUnknown   CheckCoverage = "unknown"
)

func (c CheckCoverage) valid() bool {
	switch c {
	case CoverageExercises, CoveragePartial, CoverageNone, CoverageUnknown:
		return true
	}
	return false
}

// CheckCoverageNote is one requirement-level observation about one check.
type CheckCoverageNote struct {
	RequirementID string        `json:"requirement_id"`
	Coverage      CheckCoverage `json:"coverage"`
	// Observed records what the check actually asserts. It is descriptive, and
	// the validator never treats it as proof of semantic coverage.
	Observed string `json:"observed,omitempty"`
}

// CheckEvidence is one executed (or explicitly not executed) project check,
// bound to the candidate revision it ran against. It carries no free-form result
// text: only the facts a deterministic reader can verify.
type CheckEvidence struct {
	SchemaVersion string      `json:"schema_version,omitempty"`
	ID            string      `json:"id"`
	Command       string      `json:"command"`
	Status        CheckStatus `json:"status"`
	// ExitCode is meaningful only when HasExitCode is true. A check that never
	// started has no exit code, and zero must not be invented for it.
	ExitCode    int  `json:"exit_code,omitempty"`
	HasExitCode bool `json:"exit_code_known,omitempty"`
	Passed      int  `json:"passed"`
	Failed      int  `json:"failed"`
	Skipped     int  `json:"skipped"`
	// Revision is the candidate commit the command ran against. It must equal the
	// bound head; a result from another revision cannot support a completion claim.
	Revision string `json:"revision"`
	// CandidateDigest binds the result to one resolved candidate identity, so a
	// result cannot be replayed onto a different base/head pair.
	CandidateDigest string `json:"candidate_digest,omitempty"`
	// Environment identifies the runtime that executed the command.
	Environment string `json:"environment"`
	// Files are the tested paths the run actually exercised.
	Files []string `json:"files,omitempty"`
	// Coverage maps requirements to the observed scope of this check.
	Coverage []CheckCoverageNote `json:"coverage,omitempty"`
	// Limitations are the known reasons this check cannot establish more.
	Limitations []string `json:"limitations,omitempty"`
	// Provenance says how the result was obtained and who authorized running it.
	Provenance string `json:"provenance"`
	// Digest is computed at admission, never trusted from the caller.
	Digest string `json:"digest,omitempty"`
}

// CheckEntry is the compact projection of one admitted check in the result.
type CheckEntry struct {
	ID       string              `json:"id"`
	Command  string              `json:"command"`
	Status   CheckStatus         `json:"status"`
	ExitCode int                 `json:"exit_code,omitempty"`
	HasExit  bool                `json:"exit_code_known,omitempty"`
	Passed   int                 `json:"passed"`
	Failed   int                 `json:"failed"`
	Skipped  int                 `json:"skipped"`
	Coverage []CheckCoverageNote `json:"coverage,omitempty"`
}

// CheckReport is what the result says about the evidence it was given, so a
// reader can tell a run that had no checks from one that had only failing ones.
type CheckReport struct {
	SchemaVersion  string       `json:"schema_version"`
	Digest         string       `json:"digest"`
	Revision       string       `json:"revision"`
	Checks         int          `json:"checks"`
	Passed         int          `json:"passed_checks"`
	Failed         int          `json:"failed_checks"`
	NotRun         int          `json:"not_run_checks"`
	Unavailable    int          `json:"unavailable_checks"`
	ExecutionError int          `json:"execution_error_checks"`
	Entries        []CheckEntry `json:"entries"`
}
