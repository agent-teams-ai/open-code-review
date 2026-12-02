// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"
	"strings"

	"github.com/alibaba/open-code-review/internal/llm"
)

// DefaultMaxBundleBytes bounds the mechanically assembled evidence that a
// bounded run is given in its single assessment request. It is a request-size
// guard, not a claim that everything left out was irrelevant.
const DefaultMaxBundleBytes = 49152

// maxCheckSectionBytes bounds the model-visible check section after per-field
// limits. It is a last-resort aggregate guard, not a substitute for admission.
const maxCheckSectionBytes = 65536

// assessmentMessages builds the model-visible task message. It starts from the
// same initial messages every run uses, then appends the evidence this run was
// given: the check results always, and the candidate diff only when the run has
// no source tools to fetch it.
func assessmentMessages(identity Identity, inventory *Inventory, requirements []Requirement, maxRequests int,
	ownerText string, derive bool, checks *CheckSet, bundle []bundleSection, bounded bool) []llm.Message {
	messages := initialMessages(identity, inventory, requirements, maxRequests, ownerText, derive)
	last := len(messages) - 1
	text, _ := messages[last].Content.(string)
	var sb strings.Builder
	sb.WriteString(text)
	renderCheckSection(&sb, checks)
	if bounded {
		renderBoundedEvidence(&sb, bundle)
		sb.WriteString("\nRecord one finding per requirement with submit_finding. When the diff establishes a\n")
		sb.WriteString("requirement, cite that file's observation_id with evidence_kind \"source\" and the line\n")
		sb.WriteString("range shown beside it. A passing check corroborates a source observation of the same\n")
		sb.WriteString("requirement; it never establishes satisfaction by itself. A requirement this evidence\n")
		sb.WriteString("cannot settle must be declared insufficient with the specific missing evidence.\n")
	}
	messages[last] = llm.NewTextMessage("user", sb.String())
	return messages
}

// renderCheckSection writes the admitted check evidence. Every line is derived
// from admitted fields; no timing, out-of-scope path or free-form output is
// reproduced, so the section is byte-stable for the same evidence.
func renderCheckSection(sb *strings.Builder, set *CheckSet) {
	if set == nil || set.Len() == 0 {
		return
	}
	sb.WriteString("\nExecutable checks supplied with this task. They were run by the project, not by this investigation.\n")
	sb.WriteString("A check is evidence only for the requirements it exercises. A green suite that does not\n")
	sb.WriteString("reach a requirement says nothing about it, and missing coverage is not a violation.\n")
	sb.WriteString("A passing check corroborates a source observation of the same requirement; it does not\n")
	sb.WriteString("establish satisfaction on its own. A failing exercised check is direct evidence against it.\n")
	statusCount := map[CheckStatus]int{}
	sectionStart := sb.Len()
	for _, id := range set.order {
		if sb.Len()-sectionStart > maxCheckSectionBytes {
			sb.WriteString("\n[Check section truncated at its aggregate size limit; the omitted checks are not evidence.]\n")
			return
		}
		check := set.byID[id]
		statusCount[check.Status]++
		sb.WriteString("\n[" + check.ID + "] " + check.Command + "\n")
		sb.WriteString("  status: " + string(check.Status))
		if check.HasExitCode {
			sb.WriteString(fmt.Sprintf("; exit: %d", check.ExitCode))
		} else {
			sb.WriteString("; exit: not reported")
		}
		sb.WriteString(fmt.Sprintf("; passed: %d; failed: %d; skipped: %d\n", check.Passed, check.Failed, check.Skipped))
		sb.WriteString("  revision: " + check.Revision + " (the candidate head)\n")
		sb.WriteString("  environment: " + check.Environment + "\n")
		if len(check.Files) > 0 {
			sb.WriteString("  tested files: " + strings.Join(check.Files, ", ") + "\n")
		}
		if len(check.Coverage) > 0 {
			sb.WriteString("  requirement coverage:\n")
			for _, note := range check.Coverage {
				line := "    " + note.RequirementID + ": " + string(note.Coverage)
				if note.Observed != "" {
					line += " - " + note.Observed
				}
				sb.WriteString(line + "\n")
			}
		} else {
			sb.WriteString("  requirement coverage: none recorded; this check establishes no requirement on its own\n")
		}
		if len(check.Limitations) > 0 {
			sb.WriteString("  limitations:\n")
			for _, limit := range check.Limitations {
				sb.WriteString("    - " + limit + "\n")
			}
		}
		sb.WriteString("  provenance: " + check.Provenance + "\n")
	}
	sb.WriteString(fmt.Sprintf("\nCheck summary: %d admitted; %d passed, %d failed, %d not run, %d unavailable, %d execution error.\n",
		set.Len(), statusCount[CheckPassed], statusCount[CheckFailed], statusCount[CheckNotRun],
		statusCount[CheckUnavailable], statusCount[CheckExecutionError]))
}

// renderBoundedEvidence writes the visible bundle into the single assessment
// request. Every file carries the observation id and line range that may be
// cited, so a source finding is a citation of bytes the model was shown rather
// than a path it named. Only authorized changed paths appear because the bundle
// is derived from the pinned commits through the inventory gate.
func renderBoundedEvidence(sb *strings.Builder, bundle []bundleSection) {
	sb.WriteString("\nBounded assessment: this request has no read, find, search or diff tools.\n")
	sb.WriteString("The diff below and the check results above are the complete evidence for this request.\n")
	sb.WriteString("Each file names the observation_id and line range that may be cited as source evidence.\n")
	sb.WriteString("If they cannot establish a requirement, record it as insufficient and name the missing\n")
	sb.WriteString("evidence. Do not infer that something is absent because this diff does not show it.\n")
	if len(bundle) == 0 {
		sb.WriteString("\nCandidate diff: unavailable (the candidate has no base revision or no changed authorized file).\n")
		return
	}
	sb.WriteString("\nCandidate diff (base to head, authorized changed files only):\n")
	for _, section := range bundle {
		if section.Path == "" {
			sb.WriteString("\n" + section.Text)
			continue
		}
		sb.WriteString(fmt.Sprintf("\n--- %s (observation_id: %s; lines 1-%d)\n",
			section.Path, section.ObservationID, bundleLineCount(section.Text)))
		sb.WriteString(section.Text)
		if !strings.HasSuffix(section.Text, "\n") {
			sb.WriteString("\n")
		}
	}
}
