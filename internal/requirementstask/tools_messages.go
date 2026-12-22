// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
)

func scopeMessage(status Status, name string) string {
	switch status {
	case StatusCancelled:
		return name + ": the investigation was cancelled before this source could be read. Nothing is concluded about the file."
	case StatusTimeout:
		return name + ": the read hit its deadline. Nothing is concluded about the file."
	case StatusExecutionFailed:
		return name + ": the source tool failed. This is an execution failure, not an absence."
	case StatusExcluded:
		return name + ": the requested path is tracked but excluded from this investigation (secret-like name, provider directory, or an explicitly excluded source). No content was read."
	case StatusFailed:
		return name + ": the request is not well-formed (side must be new or old, and old requires a bound base revision). No content was read."
	default:
		return name + ": the requested path is outside the authorized inventory for this candidate. No content was read, and this is not evidence that the file does not exist."
	}
}

// classifyError maps a provider failure onto a status. Typed causes decide it:
// a cancelled read is not an absent file, a filesystem absence is, and a failed
// command is neither. The reader's human-readable wording is never used to infer
// absence, because the native reader labels every failure "not found" — a git
// execution or storage failure included — and a file is missing only when the
// revision's own tree listing proves it is.
func classifyError(err error) Status {
	if err == nil {
		return StatusComplete
	}
	switch {
	case errors.Is(err, context.Canceled):
		return StatusCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return StatusTimeout
	case errors.Is(err, fs.ErrNotExist):
		// A typed filesystem absence is an absent source, not a broken tool.
		return StatusMissing
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "context canceled"), strings.Contains(msg, "context deadline exceeded"):
		// The wrapping provider may only keep the text.
		if strings.Contains(msg, "deadline") {
			return StatusTimeout
		}
		return StatusCancelled
	case strings.Contains(msg, "unavailable to managed context"), strings.Contains(msg, "outside repository"):
		return StatusExcluded
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return StatusExecutionFailed
	}
	return StatusFailed
}

// verifiedAbsence proves whether a file_read path is genuinely absent at the
// revision the read named. The tree listing is exact (NUL-delimited names, no
// quoting) and is read from the same pinned revision, so a path that was deleted
// at the head or never existed there is reported absent while a listing failure
// leaves the original failure intact.
