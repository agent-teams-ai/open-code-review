// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// WriteResult persists the run's result document atomically beside its findings,
// so the reproduced evidence is the bytes the run produced rather than a summary
// of them.
func WriteResult(dir string, result Result) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("requirements: create result dir: %w", err)
	}
	payload, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("requirements: encode result: %w", err)
	}
	final := filepath.Join(dir, "result.json")
	tmp, err := os.CreateTemp(dir, ".result-*.tmp")
	if err != nil {
		return "", fmt.Errorf("requirements: create result temp file: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		return "", fmt.Errorf("requirements: write result: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("requirements: sync result: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("requirements: close result: %w", err)
	}
	if err := os.Rename(name, final); err != nil {
		return "", fmt.Errorf("requirements: publish result: %w", err)
	}
	syncDir(dir)
	return final, nil
}
