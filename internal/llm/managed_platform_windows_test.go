// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llm

import (
	"os"
	"testing"
)

func TestManagedWindowsNegativeAdmission(t *testing.T) {
	clearManagedFixtureEnv(t)
	path := writeManagedFixture(t, managedFixtureJSON(t, managedFixtureConfig(managedFixtureEntry())), 0o600)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// This verifies the synthetic Go mode for a writable Windows file, not its ACL.
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o666 {
		t.Fatalf("fixture mode = %v; want regular writable Windows file reported as 0666", info.Mode())
	}
	ep, err := ResolveManagedEndpoint(path, managedFixtureOptions(t))
	requireManagedRejection(t, ep, err, managedPrivacyDiagnostic(path, 0o666))
}
