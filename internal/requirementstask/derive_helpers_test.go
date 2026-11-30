// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"strings"

	"github.com/alibaba/open-code-review/internal/llm"
)

// newestObservation finds the most recent tool result that carries an observation
// id. lastObservation deliberately stops at the newest tool message even when it
// is a declaration acknowledgement: a script that declares between two reads
// needs to look past that acknowledgement, which is a property of the script, not
// of the native path.
func newestObservation(messages []llm.Message) (string, int) {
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
		if id != "" {
			return id, parseShownRange(text, 1)
		}
	}
	return "", 0
}
