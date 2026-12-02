// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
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
	flags.StringArray("requirement", nil, "requirement as id=text (repeatable); loses structured provenance, prefer --task-file")
	flags.String("task-file", "", "JSON task with owner_text and structured requirements (experimental)")
	flags.Int("max-requests", 4, "total model requests admitted, final submission included")
	flags.String("out", "", "artifact directory for findings and result.json")
	flags.Int("max-completion-tokens", 0, "per-request output ceiling; 0 keeps the native 2048")
	flags.Bool("offline-fake", false, "run the deterministic offline script instead of a provider")
	flags.Bool("live", false, "run against a loopback model endpoint (experimental launcher only)")
	flags.String("llm-url", "", "loopback Responses API URL used with --live")
	flags.String("llm-token", "", "capability token for the loopback endpoint used with --live")
	flags.String("llm-protocol", "openai-responses", "protocol of the loopback endpoint; only openai-responses is supported")
	flags.String("model", "", "model identifier reported to the loopback endpoint")
	flags.Int("llm-timeout-sec", 150, "per-request timeout in seconds used with --live")
	flags.String("checks-file", "", "JSON array of admitted executable check results (experimental)")
	flags.String("run-label", "", "label recorded in the run artifact; the launcher's run id")
	_ = flags.MarkHidden("offline-fake")
	_ = flags.MarkHidden("live")
	_ = flags.MarkHidden("llm-url")
	_ = flags.MarkHidden("llm-token")
	_ = flags.MarkHidden("llm-protocol")
	_ = flags.MarkHidden("llm-timeout-sec")
	_ = flags.MarkHidden("checks-file")
	_ = flags.MarkHidden("run-label")
}

func runRequirements(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	repo, _ := flags.GetString("repo")
	base, _ := flags.GetString("base")
	head, _ := flags.GetString("head")
	candidates, _ := flags.GetStringArray("candidate")
	requirementFlags, _ := flags.GetStringArray("requirement")
	taskFile, _ := flags.GetString("task-file")
	maxRequests, _ := flags.GetInt("max-requests")
	out, _ := flags.GetString("out")
	offlineFake, _ := flags.GetBool("offline-fake")
	live, _ := flags.GetBool("live")
	llmURL, _ := flags.GetString("llm-url")
	llmToken, _ := flags.GetString("llm-token")
	llmProtocol, _ := flags.GetString("llm-protocol")
	model, _ := flags.GetString("model")
	maxCompletion, _ := flags.GetInt("max-completion-tokens")
	timeoutSec, _ := flags.GetInt("llm-timeout-sec")
	checksFile, _ := flags.GetString("checks-file")
	runLabel, _ := flags.GetString("run-label")
	if runLabel != "" {
		fmt.Printf("run: %s\n", runLabel)
	}

	if offlineFake == live {
		return fmt.Errorf("ocr requirements needs exactly one transport: --offline-fake (deterministic script) or --live (loopback model endpoint)")
	}
	if !live && !offlineFake {
		return fmt.Errorf("ocr requirements is offline-only in this phase: pass --offline-fake (no provider, no credential, no paid inference)")
	}

	var client llm.LLMClient
	sessionModel := "spike-offline"
	if live {
		liveClient, err := liveRequirementsClient(llmURL, llmToken, llmProtocol, model, timeoutSec)
		if err != nil {
			return err
		}
		client = liveClient
		sessionModel = model
	}
	if len(candidates) == 0 {
		return fmt.Errorf("--candidate is required: the authorized source inventory must be declared explicitly")
	}
	ownerText, requirements, err := loadRequirements(taskFile, requirementFlags)
	if err != nil {
		return err
	}
	var checks []requirementstask.CheckEvidence
	if strings.TrimSpace(checksFile) != "" {
		raw, readErr := os.ReadFile(checksFile)
		if readErr != nil {
			return fmt.Errorf("read --checks-file: %w", readErr)
		}
		if decodeErr := json.Unmarshal(raw, &checks); decodeErr != nil {
			return fmt.Errorf("parse --checks-file %s: %w", checksFile, decodeErr)
		}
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
	if !live {
		if len(requirements) == 0 {
			return fmt.Errorf("--offline-fake replays a scripted finding for a supplied requirement; a derived-intent task has no requirement to script")
		}
		client = requirementstask.NewOfflineScript(requirements[0].ID, candidates[0])
	}

	history := session.New(absRepo, "", sessionModel, session.SessionOptions{
		ReviewMode: session.ReviewModeCommit, DiffCommit: head,
	})
	defer history.Finalize()

	result, runErr := requirementstask.Run(cmd.Context(), requirementstask.Request{
		RepoDir:             absRepo,
		Base:                base,
		Head:                head,
		OwnerText:           ownerText,
		Requirements:        requirements,
		AuthorizedFiles:     candidates,
		MaxRequests:         maxRequests,
		MaxCompletionTokens: maxCompletion,
		Store:               store,
		Checks:              checks,
		Client:              client,
		Model:               sessionModel,
		Session:             history,
	})
	if _, writeErr := requirementstask.WriteResult(out, result); writeErr != nil && runErr == nil {
		runErr = writeErr
	}

	fmt.Printf("candidate: %s\n", result.Identity.Digest)
	fmt.Printf("requests: %d/%d\n", result.Requests, result.MaxRequests)
	fmt.Printf("findings: %d\n", len(result.Findings))
	fmt.Printf("artifacts: %s\n", out)
	fmt.Printf("REQUIREMENTS_STATUS: %s\n", result.Status)
	// The durable record is a log of accepted findings, and a parent may keep a
	// positive claim beside a violated clause. The view is derived from that same
	// result, so what the owner reads cannot disagree with what was stored.
	fmt.Print(requirementstask.BuildOwnerView(result).Text())
	return runErr
}

// liveRequirementsClient builds the experimental provider client. The endpoint must
// be loopback: this mode exists for the bounded proxy, and refusing a routable
// endpoint keeps the experimental path from becoming a direct paid provider call.
func liveRequirementsClient(rawURL, token, protocol, model string, timeoutSec int) (llm.LLMClient, error) {
	if err := validateLoopbackEndpoint(rawURL); err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("--llm-token is required with --live")
	}
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("--model is required with --live")
	}
	if canonical := llm.NormalizeProtocol(protocol); canonical != llm.ProtocolOpenAIResponses {
		return nil, fmt.Errorf("--llm-protocol %q is not supported here: the experimental launcher speaks %s", protocol, llm.ProtocolOpenAIResponses)
	}
	if timeoutSec <= 0 {
		timeoutSec = 150
	}
	return llm.NewOpenAIResponsesClient(llm.ClientConfig{
		URL:     rawURL,
		APIKey:  token,
		Model:   model,
		Timeout: time.Duration(timeoutSec) * time.Second,
	}), nil
}

// validateLoopbackEndpoint rejects anything that is not an http loopback origin.
func validateLoopbackEndpoint(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("--llm-url is not a URL: %w", err)
	}
	if parsed.Scheme != "http" {
		return fmt.Errorf("--llm-url must use http on loopback, got scheme %q", parsed.Scheme)
	}
	switch parsed.Hostname() {
	case "127.0.0.1", "localhost", "::1":
		return nil
	default:
		return fmt.Errorf("--llm-url host %q is not loopback; the experimental path may only reach the bounded proxy", parsed.Hostname())
	}
}

// taskFile is the frozen task document: the owner's text plus the structured
// requirements interpreted from it. It is the only seam that preserves clause
// relationships, optionality, ambiguity and provenance; `--requirement id=text`
// remains for ad-hoc use and carries none of that.
// Top-level extras (id, frozen_at, base_contracts, candidate_repository) are part
// of the frozen task document and are carried by the research manifest, so they are
// tolerated here. Requirement fields are decoded strictly: an unknown key there would
// silently drop structure the interpretation is supposed to preserve.
type taskFile struct {
	OwnerText    string            `json:"owner_text"`
	Requirements []json.RawMessage `json:"requirements"`
}

// loadRequirements resolves exactly one requirement source. Supplying both is
// refused rather than merged: a bit of structure from one file and a bit from
// flags would produce an interpretation nobody wrote down.
func loadRequirements(taskPath string, flags []string) (string, []requirementstask.Requirement, error) {
	if strings.TrimSpace(taskPath) != "" {
		if len(flags) > 0 {
			return "", nil, fmt.Errorf("--task-file and --requirement are alternatives; supplying both would merge two interpretations")
		}
		return parseTaskFile(taskPath)
	}
	requirements, err := parseRequirements(flags)
	return "", requirements, err
}

func parseTaskFile(taskPath string) (string, []requirementstask.Requirement, error) {
	raw, err := os.ReadFile(taskPath)
	if err != nil {
		return "", nil, fmt.Errorf("read --task-file: %w", err)
	}
	var file taskFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", nil, fmt.Errorf("parse --task-file %s: %w", taskPath, err)
	}
	ownerText := strings.TrimSpace(file.OwnerText)
	if ownerText == "" {
		return "", nil, fmt.Errorf("--task-file %s has no owner_text: the task must carry the owner's own words", taskPath)
	}
	if len(file.Requirements) == 0 {
		// A task file with the owner's words and no requirement set asks the
		// investigator to derive the obligations itself. That is a deliberate
		// mode, not a malformed file: the run refuses to judge anything until it
		// has frozen an interpretation through declare_intent.
		return ownerText, nil, nil
	}
	requirements := make([]requirementstask.Requirement, 0, len(file.Requirements))
	seen := make(map[string]bool, len(file.Requirements))
	for index, rawRequirement := range file.Requirements {
		var requirement requirementstask.Requirement
		strict := json.NewDecoder(bytes.NewReader(rawRequirement))
		strict.DisallowUnknownFields()
		if err := strict.Decode(&requirement); err != nil {
			return "", nil, fmt.Errorf("--task-file %s requirement %d: %w", taskPath, index+1, err)
		}
		id, text := strings.TrimSpace(requirement.ID), strings.TrimSpace(requirement.Text)
		if id == "" || text == "" {
			return "", nil, fmt.Errorf("--task-file %s has a requirement with an empty id or text", taskPath)
		}
		if seen[id] {
			return "", nil, fmt.Errorf("--task-file %s declares requirement %q twice", taskPath, id)
		}
		seen[id] = true
		requirements = append(requirements, requirement)
	}
	return ownerText, requirements, nil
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
