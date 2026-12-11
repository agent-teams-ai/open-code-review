// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"fmt"

	"github.com/alibaba/open-code-review/internal/tool"
)

func buildRegistry(ident Identity, inventory *Inventory, diffs map[string]string) (*tool.Registry, error) {
	newReader := tool.FileReader{RepoDir: ident.Repository, Mode: tool.ModeCommit, Ref: ident.Head}
	oldReader := tool.FileReader{RepoDir: ident.Repository, Mode: tool.ModeEmpty}
	if ident.Base != "" {
		oldReader.Mode, oldReader.Ref = tool.ModeCommit, ident.Base
	}
	access, err := tool.NewComparisonCodeAccess(newReader, oldReader)
	if err != nil {
		return nil, fmt.Errorf("requirements: build two-sided source access: %w", err)
	}

	diffMap := make(map[string]string, len(diffs))
	for path, text := range diffs {
		if status, ok := inventory.Allows(path); ok && status == StatusComplete {
			diffMap[path] = text
		}
	}

	registry := tool.NewRegistry()
	fileRead := tool.NewFileRead(&newReader)
	fileRead.Access = access
	fileFind := tool.NewFileFind(&newReader)
	fileFind.Access = access
	codeSearch := tool.NewCodeSearch(&newReader)
	codeSearch.Access = access
	registry.Register(fileRead)
	registry.Register(fileFind)
	registry.Register(codeSearch)
	registry.Register(tool.NewFileReadDiff(tool.NewDiffMap(diffMap)))
	inventory.InstallExclusions(registry)
	registry.Freeze()
	return registry, nil
}

// budgetClient is the single authoritative request-admission counter. It counts
// every outbound request — investigation, compression and final submission — and
// refuses the first one past the ceiling before the transport is reached, instead
// of relying on MaxRounds, which bounds only the investigation loop.
