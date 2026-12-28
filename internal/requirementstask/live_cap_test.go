// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

// The per-request output ceiling is the only place reasoning tokens are bounded:
// a medium-reasoning run must be able to raise it, and an unset value must keep
// the native 2048 so every existing caller is unchanged.
func TestCompletionCapReachesTheRequest(t *testing.T) {
	cases := []struct {
		name string
		cap  int
		want int
	}{
		{name: "native default", cap: 0, want: 2048},
		{name: "experiment cap", cap: 8192, want: 8192},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			isolateHome(t)
			repo := newRepo(t, map[string]string{
				"service/worker.go": "package service\n\nfunc sweep() {}\n",
			})
			head := commitAll(t, repo, "initial")
			store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
			if err != nil {
				t.Fatalf("finding store: %v", err)
			}
			seen := make([]int, 0, 1)
			transport := NewScriptedTransport(func(step int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				seen = append(seen, req.MaxTokens)
				return nil, errors.New("stop after the first admitted request")
			})
			_, _ = Run(context.Background(), Request{
				RepoDir:             repo,
				Head:                head,
				OwnerText:           "Roll the quota window over.",
				Requirements:        []Requirement{{ID: "r1", Text: "an expired window is re-armed", Source: SourceOwnerStated}},
				AuthorizedFiles:     []string{"service/worker.go"},
				MaxRequests:         4,
				MaxCompletionTokens: testCase.cap,
				Store:               store,
				Client:              transport,
				Model:               "spike-offline",
				Session:             newTestSession(t, repo),
			})
			if len(seen) == 0 {
				t.Fatal("the run made no request")
			}
			if seen[0] != testCase.want {
				t.Fatalf("request MaxTokens = %d, want %d", seen[0], testCase.want)
			}
		})
	}
}
