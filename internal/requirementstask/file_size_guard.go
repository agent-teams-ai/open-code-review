// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const ownedGoFileLineLimit = 400

type ownedGoFileSizeViolation struct {
	Path  string
	Lines int
}

func collectOwnedGoFiles(repoRoot string) ([]string, error) {
	var files []string
	pkgDir := filepath.Join(repoRoot, "internal", "requirementstask")
	if _, err := os.Stat(pkgDir); err == nil {
		err := filepath.WalkDir(pkgDir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || filepath.Ext(path) != ".go" {
				return nil
			}
			files = append(files, path)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	cliDir := filepath.Join(repoRoot, "cmd", "opencodereview")
	entries, err := os.ReadDir(cliDir)
	if err != nil {
		if os.IsNotExist(err) {
			return files, nil
		}
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" {
			continue
		}
		if !strings.HasPrefix(entry.Name(), "requirements") {
			continue
		}
		files = append(files, filepath.Join(cliDir, entry.Name()))
	}

	sort.Strings(files)
	return files, nil
}

func isGeneratedGoFile(data []byte) bool {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	text := string(head)
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "Code generated") && strings.Contains(line, "DO NOT EDIT") {
			return true
		}
	}
	return false
}

func countPhysicalLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	lines := bytes.Count(data, []byte("\n"))
	if data[len(data)-1] != '\n' {
		lines++
	}
	return lines
}

func checkOwnedGoFileSizes(repoRoot string) ([]ownedGoFileSizeViolation, error) {
	files, err := collectOwnedGoFiles(repoRoot)
	if err != nil {
		return nil, err
	}
	var violations []ownedGoFileSizeViolation
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if isGeneratedGoFile(data) {
			continue
		}
		lines := countPhysicalLines(data)
		if lines > ownedGoFileLineLimit {
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				rel = path
			}
			violations = append(violations, ownedGoFileSizeViolation{
				Path:  filepath.ToSlash(rel),
				Lines: lines,
			})
		}
	}
	sort.Slice(violations, func(i, j int) bool {
		return violations[i].Path < violations[j].Path
	})
	return violations, nil
}

func formatOwnedGoFileSizeViolations(violations []ownedGoFileSizeViolation) string {
	if len(violations) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("owned Go files exceed 400 physical lines:\n")
	for _, v := range violations {
		fmt.Fprintf(&b, "  %s: %d lines\n", v.Path, v.Lines)
	}
	return b.String()
}
