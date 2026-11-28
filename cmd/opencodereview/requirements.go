// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alibaba/open-code-review/internal/requirementstask"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/spf13/cobra"
)

// requirementsCmd is the experimental offline requirements investigation. It is
// hidden while the design is being qualified: it has no stable output contract, no
// managed-mode integration and no user documentation, and it refuses to run
// against a live provider.
var requirementsCmd = &cobra.Command{
	Use:    "requirements",
	Short:  "Investigate requirements against authorized sources (experimental, offline only)",
	Hidden: true,
	RunE:   runRequirements,
}

func init() {
	flags := requirementsCmd.Flags()
	flags.String("repo", ".", "repository to investigate")
	flags.String("base", "", "base commit of the candidate")
	flags.String("head", "HEAD", "head commit of the candidate")
	flags.StringArray("candidate", nil, "authorized source path (repeatable); nothing outside this list is readable")
	flags.StringArray("requirement", nil, "requirement as id=text (repeatable)")
	flags.Int("max-requests", 4, "total model requests admitted, final submission included")
	flags.String("out", "", "artifact directory for findings and result.json")
	flags.Bool("offline-fake", false, "run the deterministic offline script instead of a provider")
	_ = flags.MarkHidden("offline-fake")
}

func runRequirements(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	repo, _ := flags.GetString("repo")
	base, _ := flags.GetString("base")
	head, _ := flags.GetString("head")
	candidates, _ := flags.GetStringArray("candidate")
	requirementFlags, _ := flags.GetStringArray("requirement")
	maxRequests, _ := flags.GetInt("max-requests")
	out, _ := flags.GetString("out")
	offlineFake, _ := flags.GetBool("offline-fake")

	if !offlineFake {
		return fmt.Errorf("ocr requirements is offline-only in this phase: pass --offline-fake (no provider, no credential, no paid inference)")
	}
	if len(candidates) == 0 {
		return fmt.Errorf("--candidate is required: the authorized source inventory must be declared explicitly")
	}
	requirements, err := parseRequirements(requirementFlags)
	if err != nil {
		return err
	}

	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return err
	}
	if out == "" {
		out = filepath.Join(os.TempDir(), "ocr-requirements-spike")
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}

	store, err := requirementstask.NewFindingStore(filepath.Join(out, "findings"))
	if err != nil {
		return err
	}
	history := session.New(absRepo, "", "spike-offline", session.SessionOptions{
		ReviewMode: session.ReviewModeCommit, DiffCommit: head,
	})
	defer history.Finalize()

	result, runErr := requirementstask.Run(cmd.Context(), requirementstask.Request{
		RepoDir:         absRepo,
		Base:            base,
		Head:            head,
		Requirements:    requirements,
		AuthorizedFiles: candidates,
		MaxRequests:     maxRequests,
		Store:           store,
		Client:          requirementstask.NewOfflineScript(requirements[0].ID, candidates[0]),
		Model:           "spike-offline",
		Session:         history,
	})
	if _, writeErr := requirementstask.WriteResult(out, result); writeErr != nil && runErr == nil {
		runErr = writeErr
	}

	fmt.Printf("candidate: %s\n", result.Identity.Digest)
	fmt.Printf("requests: %d/%d\n", result.Requests, result.MaxRequests)
	fmt.Printf("findings: %d\n", len(result.Findings))
	fmt.Printf("artifacts: %s\n", out)
	fmt.Printf("REQUIREMENTS_STATUS: %s\n", result.Status)
	return runErr
}

// parseRequirements parses id=text pairs, refusing duplicates so a requirement
// cannot hold two competing obligations under one name.
func parseRequirements(values []string) ([]requirementstask.Requirement, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("--requirement id=text is required at least once")
	}
	seen := make(map[string]bool, len(values))
	out := make([]requirementstask.Requirement, 0, len(values))
	for _, value := range values {
		id, text, ok := strings.Cut(value, "=")
		id, text = strings.TrimSpace(id), strings.TrimSpace(text)
		if !ok || id == "" || text == "" {
			return nil, fmt.Errorf("requirement %q must be id=text", value)
		}
		if seen[id] {
			return nil, fmt.Errorf("requirement %q is declared twice", id)
		}
		seen[id] = true
		out = append(out, requirementstask.Requirement{ID: id, Text: text})
	}
	return out, nil
}
