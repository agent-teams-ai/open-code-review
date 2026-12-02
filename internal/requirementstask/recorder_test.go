// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memoryRecorder struct {
	records []ToolRecord
	err     error
}

func (r *memoryRecorder) RecordTool(record ToolRecord) error {
	r.records = append(r.records, record)
	return r.err
}

func TestRecorderCapturesExactModelVisibleSource(t *testing.T) {
	f := newFixture(t, map[string]string{"src/app.go": "package app\nconst Value = 1\n"}, []string{"src/app.go"})
	recorder := &memoryRecorder{}
	f.exec.recorder = recorder
	got := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"})
	if len(recorder.records) != 1 {
		t.Fatalf("records = %d, want 1", len(recorder.records))
	}
	record := recorder.records[0]
	if record.Response != got || record.ResponseSHA256 != recordDigest(got) {
		t.Fatalf("recorder changed or mis-hashed model response")
	}
	if record.Status != StatusComplete || record.ObservationID == "" {
		t.Fatalf("record = %+v", record)
	}
	if record.RenderedStart != 1 || record.RenderedEnd != 3 || record.Truncated {
		t.Fatalf("range/truncation = %+v", record)
	}
	if record.Arguments["file_path"] != "src/app.go" || record.CandidateID != f.ident.Digest {
		t.Fatalf("record identity = %+v", record)
	}
}

func TestRecorderSeesTruncationAndUnauthorizedWithoutContent(t *testing.T) {
	f := newFixture(t, map[string]string{"allowed.go": strings.Repeat("x", MaxToolResultBytes), "secret.go": "SECRET"}, []string{"allowed.go"})
	recorder := &memoryRecorder{}
	f.exec.recorder = recorder
	truncated := f.call(t, ToolFileRead, map[string]any{"file_path": "allowed.go"})
	denied := f.call(t, ToolFileRead, map[string]any{"file_path": "secret.go"})
	if recorder.records[0].Status != statusOf(t, truncated) || !recorder.records[0].Truncated || recorder.records[0].Response != truncated {
		t.Fatalf("truncation record = %+v response=%q", recorder.records[0], truncated)
	}
	if recorder.records[1].Status != StatusUnauthorized || strings.Contains(recorder.records[1].Response, "SECRET") || recorder.records[1].Response != denied {
		t.Fatal("unauthorized response leaked or changed")
	}
}

func TestRecorderDoesNotChangeToolResponse(t *testing.T) {
	files := map[string]string{"src/app.go": "package app\nconst Value = 1\n"}
	plain := newFixture(t, files, []string{"src/app.go"})
	recorded := newFixture(t, files, []string{"src/app.go"})
	recorded.exec.recorder = &memoryRecorder{}
	args := map[string]any{"file_path": "src/app.go"}
	if got, want := withoutObservation(recorded.call(t, ToolFileRead, args)), withoutObservation(plain.call(t, ToolFileRead, args)); got != want {
		t.Fatalf("recorded response differs from normal response")
	}
}

func withoutObservation(value string) string {
	lines := make([]string, 0)
	for _, line := range strings.Split(value, "\n") {
		if !strings.HasPrefix(line, "OBSERVATION: ") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func TestJSONLToolRecorderIsExclusiveAndFailureIsVisible(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	recorder, err := NewJSONLToolRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewJSONLToolRecorder(path); err == nil {
		t.Fatal("second recorder opened existing trace")
	}
	if err := recorder.RecordTool(ToolRecord{Tool: ToolFileRead, Response: "STATUS: complete\n"}); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Close(); err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record ToolRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(line))), &record); err != nil || record.Tool != ToolFileRead {
		t.Fatalf("record = %+v err=%v", record, err)
	}
	f := newFixture(t, map[string]string{"src/app.go": "x"}, []string{"src/app.go"})
	f.exec.recorder = &memoryRecorder{err: errors.New("disk full")}
	if got := f.call(t, ToolFileRead, map[string]any{"file_path": "src/app.go"}); statusOf(t, got) != StatusFailed || !strings.Contains(got, "recorder failed") {
		t.Fatalf("recorder failure was hidden: %q", got)
	}
	if f.exec.recorderFailure() == nil {
		t.Fatal("recorder failure was not retained for run finalization")
	}
	_ = context.Background()
}
