// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
)

// Observation is one source window a tool actually returned to the model in this
// run. A finding may only cite an observation: citing a path is not evidence that
// the source was read, and citing a window that was never shown would let a
// submission reference bytes the investigation did not see.
type Observation struct {
	ID string `json:"id"`
	// Side names the revision the window came from: "new" is the candidate head,
	// "old" is the candidate base. It is part of the observation identity so a
	// base-side window can never be cited as head-side evidence.
	Side string `json:"side"`
	// Commit is the pinned candidate commit this window was read from: the base
	// for side=old, the head for side=new. It is the revision a provenance
	// citation must name, and it is not interchangeable with Revision: Revision is
	// the content object found at Path in Commit, while Commit is the revision
	// that carries it. Recording both is what lets a citation be checked against
	// Git's objects instead of only against a stored string.
	Commit     string `json:"commit"`
	Path       string `json:"path"`
	Revision   string `json:"revision"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	ContentSHA string `json:"content_sha256"`
	Bytes      int    `json:"bytes"`
}

// ObservationLog accumulates the run's observations. It is safe for concurrent
// use because the loop may execute several tool calls from one model turn.
type ObservationLog struct {
	mu   sync.Mutex
	byID map[string]Observation
	seq  int
}

func NewObservationLog() *ObservationLog {
	return &ObservationLog{byID: make(map[string]Observation)}
}

// RecordAt stores a returned source window and returns its identity. The id is
// derived from the commit, side, path, content and range, not from a counter
// alone, so the same window observed twice is one observation and a changed file
// or a different revision cannot inherit the old id.
func (l *ObservationLog) RecordAt(side, commit, path, revision string, startLine, endLine int, content string) Observation {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byID == nil {
		l.byID = make(map[string]Observation)
	}
	if side == "" {
		side = "new"
	}
	sum := sha256.Sum256([]byte(content))
	obs := Observation{
		Side: side, Commit: commit, Path: path, Revision: revision,
		StartLine: startLine, EndLine: endLine,
		ContentSHA: "sha256:" + hex.EncodeToString(sum[:]), Bytes: len(content),
	}
	obs.ID = observationID(obs)
	l.seq++
	l.byID[obs.ID] = obs
	return obs
}

func observationID(obs Observation) string {
	raw := strings.Join([]string{obs.Side, obs.Commit, obs.Path, obs.Revision, fmt.Sprint(obs.StartLine), fmt.Sprint(obs.EndLine), obs.ContentSHA}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return "obs-" + hex.EncodeToString(sum[:8])
}

// Get returns a recorded observation.
func (l *ObservationLog) Get(id string) (Observation, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	obs, ok := l.byID[id]
	return obs, ok
}

// Len reports how many distinct observations the run has produced.
func (l *ObservationLog) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.byID)
}
