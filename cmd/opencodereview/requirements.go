// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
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
	flags.StringArray("requirement", nil, "requirement as id=text (repeatable)")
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
	flags.String("run-label", "", "label recorded in the run artifact; the launcher's run id")
	_ = flags.MarkHidden("offline-fake")
	_ = flags.MarkHidden("live")
	_ = flags.MarkHidden("llm-url")
	_ = flags.MarkHidden("llm-token")
	_ = flags.MarkHidden("llm-protocol")
	_ = flags.MarkHidden("llm-timeout-sec")
	_ = flags.MarkHidden("run-label")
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
	live, _ := flags.GetBool("live")
	llmURL, _ := flags.GetString("llm-url")
	llmToken, _ := flags.GetString("llm-token")
	llmProtocol, _ := flags.GetString("llm-protocol")
	model, _ := flags.GetString("model")
	maxCompletion, _ := flags.GetInt("max-completion-tokens")
	timeoutSec, _ := flags.GetInt("llm-timeout-sec")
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
	if !live {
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
		Requirements:        requirements,
		AuthorizedFiles:     candidates,
		MaxRequests:         maxRequests,
		MaxCompletionTokens: maxCompletion,
		Store:               store,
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
