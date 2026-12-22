// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// ToolRecord is an opt-in research artifact. Response is exactly the bytes handed
// to the model; callers must not enable it where retaining authorized source is unsafe.
type ToolRecord struct {
	RunID          string         `json:"run_id"`
	CandidateID    string         `json:"candidate_id"`
	Tool           string         `json:"tool"`
	Arguments      map[string]any `json:"arguments"`
	Response       string         `json:"response"`
	ResponseSHA256 string         `json:"response_sha256"`
	Status         Status         `json:"status"`
	ObservationID  string         `json:"observation_id,omitempty"`
	IntentBefore   string         `json:"intent_before,omitempty"`
	IntentAfter    string         `json:"intent_after,omitempty"`
	IntentVersions int            `json:"intent_versions"`
	RenderedStart  int            `json:"rendered_start_line,omitempty"`
	RenderedEnd    int            `json:"rendered_end_line,omitempty"`
	Truncated      bool           `json:"truncated"`
}

// ToolRecorder receives only already-authorized model-visible results. Nil disables
// recording entirely. A recorder error fails the research run rather than emitting an
// unrecorded response presented as a qualified trace.
type ToolRecorder interface{ RecordTool(ToolRecord) error }

// JSONLToolRecorder appends one immutable record per tool interaction. Its directory
// is private to the research run; credentials and transport headers never reach this seam.
type JSONLToolRecorder struct {
	mu   sync.Mutex
	file *os.File
}

func NewJSONLToolRecorder(path string) (*JSONLToolRecorder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &JSONLToolRecorder{file: f}, nil
}

func (r *JSONLToolRecorder) RecordTool(record ToolRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if _, err = r.file.Write(append(b, '\n')); err != nil {
		return err
	}
	return r.file.Sync()
}

func (r *JSONLToolRecorder) Close() error { r.mu.Lock(); defer r.mu.Unlock(); return r.file.Close() }

func recordDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])
}
func recordStatus(value string) Status {
	if len(value) < len("STATUS: ") {
		return StatusFailed
	}
	line := value[len("STATUS: "):]
	for i, r := range line {
		if r == '\n' {
			line = line[:i]
			break
		}
	}
	return Status(line)
}
func recordObservation(value string) string {
	for _, line := range splitLines(value) {
		if len(line) > 13 && line[:13] == "OBSERVATION: " {
			return line[13:]
		}
	}
	return ""
}
func recordRange(value string) (int, int) {
	for _, line := range splitLines(value) {
		if !strings.HasPrefix(line, "LINE_RANGE: ") {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(line, "LINE_RANGE: "), "-")
		if len(parts) != 2 {
			return 0, 0
		}
		start, firstErr := strconv.Atoi(parts[0])
		end, lastErr := strconv.Atoi(parts[1])
		if firstErr == nil && lastErr == nil && start > 0 && end >= start {
			return start, end
		}
	}
	return 0, 0
}
func recordTruncated(value string, status Status) bool {
	return status == StatusTruncated || strings.Contains(value, "IS_TRUNCATED: true") || strings.Contains(value, "[TRUNCATED:") || strings.Contains(value, "truncated")
}
func recorderFailure(err error) string {
	return Admit(StatusFailed, fmt.Sprintf("research recorder failed: %v", err))
}
