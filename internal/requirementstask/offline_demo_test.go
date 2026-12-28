// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"path/filepath"
	"testing"
)

// TestOfflineDemoAdmitsItsFinding runs the demo producer through the real loop: no
// provider, no credential, no network. The demo must emit a claim kind the current
// schema accepts, and its finding must survive validation, be the current run's
// finding, and reach the final result instead of relying on a legacy default.
func TestOfflineDemoAdmitsItsFinding(t *testing.T) {
	isolateHome(t)
	repo := newRepo(t, map[string]string{
		"service/worker.go": "package service\n\n// sweep re-arms an expired window\nfunc sweep() {}\n",
	})
	head := commitAll(t, repo, "initial")
	ctx := context.Background()
	if _, err := ResolveIdentity(ctx, repo, "", head); err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	store, err := NewFindingStore(filepath.Join(t.TempDir(), "findings"))
	if err != nil {
		t.Fatalf("finding store: %v", err)
	}
	requirements := []Requirement{{
		ID: "r1", Text: "an expired window is re-armed without operator action", Source: SourceOwnerStated,
	}}
	transport := NewOfflineScript("r1", "service/worker.go")

	result, err := Run(ctx, Request{
		RepoDir:         repo,
		Head:            head,
		OwnerText:       "Roll the quota window over so users can keep working.",
		Requirements:    requirements,
		AuthorizedFiles: []string{"service/worker.go"},
		MaxRequests:     6,
		Store:           store,
		Client:          transport,
		Model:           "spike-offline",
		Session:         newTestSession(t, repo),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != ResultStatusCompleted || result.StopCause != StopCauseCompleted {
		t.Fatalf("offline demo stopped at %s/%s", result.Status, result.StopCause)
	}
	if transport.StepCount() < 3 {
		t.Fatalf("the demo served %d requests; it did not run read, finding and submit", transport.StepCount())
	}
	if len(result.Findings) != 1 {
		t.Fatalf("findings = %+v, want exactly the demo's one admitted finding", result.Findings)
	}
	finding := result.Findings[0]
	if finding.ClaimKind != ClaimSatisfaction {
		t.Fatalf("claim_kind = %q, want %q from the producer, not a default", finding.ClaimKind, ClaimSatisfaction)
	}
	if finding.RequirementID != "r1" || finding.Path != "service/worker.go" {
		t.Fatalf("finding identity = %+v", finding)
	}
	if finding.RunID != result.RunID {
		t.Fatalf("finding run id = %q, want this run's %q", finding.RunID, result.RunID)
	}
	if want := git(t, repo, "rev-parse", head+":service/worker.go"); finding.Revision != want {
		t.Fatalf("finding revision = %q, want the head blob %q", finding.Revision, want)
	}
	if status := statusOfID(t, result, "r1"); status.Status != StatusSupported {
		t.Fatalf("r1 = %q, want the demo's cited satisfaction", status.Status)
	}
	stored, ok := store.Get(finding.ID)
	if !ok || stored.ClaimKind != ClaimSatisfaction || stored.RunID != result.RunID {
		t.Fatalf("the admitted finding was not persisted as this run's evidence: %+v (present=%t)", stored, ok)
	}
	if got := result.Intent.OwnerTextSHA256; got == "" {
		t.Fatal("the demo run did not freeze its owner text")
	}
}
