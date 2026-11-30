// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// medianMillis runs measure count times and returns the median duration in
// milliseconds, which keeps a single cold-cache sample from being reported as if
// it were the cost of the operation.
func medianMillis(t *testing.T, count int, measure func() int) float64 {
	t.Helper()
	samples := make([]float64, 0, count)
	for index := 0; index < count; index++ {
		begin := time.Now()
		measure()
		samples = append(samples, float64(time.Since(begin).Microseconds())/1000)
	}
	slices.Sort(samples)
	return samples[len(samples)/2]
}

// scaleReceipt is one measured repository size. Every field is a measurement, not
// an estimate; the report cites these numbers directly.
type scaleReceipt struct {
	TrackedFiles            int     `json:"tracked_files"`
	AuthorizedFiles         int     `json:"authorized_files"`
	ExcludedPaths           int     `json:"excluded_paths"`
	ExclusionNameBytes      int     `json:"exclusion_name_bytes"`
	InventoryMillis         float64 `json:"inventory_millis"`
	InventoryAllocBytes     uint64  `json:"inventory_alloc_bytes"`
	RepoBuildMillis         float64 `json:"repo_build_millis"`
	AuthorizedReadMillis    float64 `json:"authorized_read_millis"`
	AuthorizedReadBytes     int     `json:"authorized_read_bytes"`
	ScopedSearchMillis      float64 `json:"scoped_search_millis"`
	ScopedSearchBytes       int     `json:"scoped_search_bytes"`
	BroadSearchMillis       float64 `json:"broad_search_millis"`
	BroadSearchBytes        int     `json:"broad_search_bytes"`
	AbsentSearchMillis      float64 `json:"absent_search_millis"`
	AbsentSearchBytes       int     `json:"absent_search_bytes"`
	NarrowerThanRepository  bool    `json:"narrower_than_repository"`
	UnauthorizedReadBlocked bool    `json:"unauthorized_read_blocked"`
}

func TestScaleExclusionComplementMeasurements(t *testing.T) {
	if os.Getenv("REQUIREMENTS_SCALE") == "" {
		t.Skip("set REQUIREMENTS_SCALE=1 to run the exclusion-complement scale measurements")
	}
	sizes := []int{100, 1000, 10000}
	if raw := os.Getenv("REQUIREMENTS_SCALE_SIZES"); raw != "" {
		sizes = nil
		for _, part := range strings.Split(raw, ",") {
			size, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil {
				t.Fatalf("bad REQUIREMENTS_SCALE_SIZES entry %q", part)
			}
			sizes = append(sizes, size)
		}
	}

	var receipts []scaleReceipt
	for _, size := range sizes {
		receipt := measureScale(t, size)
		receipts = append(receipts, receipt)
		payload, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("scale %s", payload)
	}
	payload, err := json.MarshalIndent(struct {
		Generated string         `json:"generated_at"`
		GoVersion string         `json:"go_version"`
		GOOS      string         `json:"goos"`
		GOARCH    string         `json:"goarch"`
		Receipts  []scaleReceipt `json:"receipts"`
	}{time.Now().UTC().Format(time.RFC3339Nano), runtime.Version(), runtime.GOOS, runtime.GOARCH, receipts}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if out := os.Getenv("REQUIREMENTS_SCALE_OUT"); out != "" {
		if err := os.WriteFile(out, payload, 0o644); err != nil {
			t.Fatalf("write receipt: %v", err)
		}
		t.Logf("receipt written to %s", out)
	}
}

func measureScale(t *testing.T, size int) scaleReceipt {
	t.Helper()
	start := time.Now()
	files := make(map[string]string, size+1)
	for index := 0; index < size; index++ {
		files[fmt.Sprintf("pkg/f%05d.go", index)] = fmt.Sprintf("package pkg\n\nconst Value%05d = %d\n", index, index)
	}
	files["svc/target.go"] = "package svc\n\nconst TARGET_ONLY = \"target-token\"\n"
	repo := newRepo(t, files)
	head := commitAll(t, repo, "initial")
	repoMillis := float64(time.Since(start).Microseconds()) / 1000

	ctx := context.Background()
	identity, err := ResolveIdentity(ctx, repo, "", head)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	inventoryStart := time.Now()
	inventory, err := BuildInventoryAt(ctx, repo, "", identity.Head, []string{"svc/target.go"})
	inventoryMillis := float64(time.Since(inventoryStart).Microseconds()) / 1000
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	nameBytes := 0
	for _, name := range inventory.excluded {
		nameBytes += len(name)
	}

	registry, err := buildRegistry(identity, inventory, nil)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	exec := newExecutor("run-test", identity, inventory, registry, NewObservationLog(), newStore(t), []Requirement{
		{ID: "r1", Text: "the target constant"}, {ID: "r2", Text: "the absent constant"},
	})

	const readRepeats = 20
	readMillis := 0.0
	readBytes := 0
	for repeat := 0; repeat < readRepeats; repeat++ {
		begin := time.Now()
		outcome := exec.Execute(ctx, "requirements", Call("read", ToolFileRead, map[string]any{"file_path": "svc/target.go"}), nil, "")
		readMillis += float64(time.Since(begin).Microseconds()) / 1000
		readBytes = len(outcome.Content)
	}
	readMillis /= readRepeats

	// Searches are measured as the median of three runs: the first search in a
	// freshly built repository is served from a cold OS cache, and a single cold
	// sample would report cache behaviour as if it were repository size.
	scopedBytes, broadBytes, absentBytes := 0, 0, 0
	scopedMillis := medianMillis(t, 3, func() int {
		outcome := exec.Execute(ctx, "requirements", Call("search", ToolCodeSearch, map[string]any{
			"search_text": "TARGET_ONLY", "file_patterns": []any{"svc/target.go"},
		}), nil, "")
		scopedBytes = len(outcome.Content)
		return 0
	})
	// Broad search scans every tracked file in the repository; the inventory
	// filters the output, it cannot narrow what git grep reads.
	broadMillis := medianMillis(t, 3, func() int {
		outcome := exec.Execute(ctx, "requirements", Call("search", ToolCodeSearch, map[string]any{"search_text": "TARGET_ONLY"}), nil, "")
		broadBytes = len(outcome.Content)
		return 0
	})
	absentMillis := medianMillis(t, 3, func() int {
		outcome := exec.Execute(ctx, "requirements", Call("search", ToolCodeSearch, map[string]any{"search_text": "NO_SUCH_TOKEN_ANYWHERE"}), nil, "")
		absentBytes = len(outcome.Content)
		return 0
	})

	unauthorized := exec.Execute(ctx, "requirements", Call("read", ToolFileRead, map[string]any{"file_path": "pkg/f00000.go"}), nil, "")

	return scaleReceipt{
		TrackedFiles:            len(inventory.tracked),
		AuthorizedFiles:         len(inventory.Files()),
		ExcludedPaths:           len(inventory.excluded),
		ExclusionNameBytes:      nameBytes,
		InventoryMillis:         inventoryMillis,
		InventoryAllocBytes:     after.TotalAlloc - before.TotalAlloc,
		RepoBuildMillis:         repoMillis,
		AuthorizedReadMillis:    readMillis,
		AuthorizedReadBytes:     readBytes,
		ScopedSearchMillis:      scopedMillis,
		ScopedSearchBytes:       scopedBytes,
		BroadSearchMillis:       broadMillis,
		BroadSearchBytes:        broadBytes,
		AbsentSearchMillis:      absentMillis,
		AbsentSearchBytes:       absentBytes,
		NarrowerThanRepository:  inventory.Narrower(),
		UnauthorizedReadBlocked: statusOf(t, unauthorized.Content) == StatusUnauthorized,
	}
}
