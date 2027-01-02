// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func managedFixtureEntry() managedProviderEntry {
	return managedProviderEntry{
		Protocol: "openai-responses", URL: "http://127.0.0.1:8787", APIKey: "Bearer deadbeefcafebabe",
		Model: "admitted-model", TimeoutSec: 300,
		ExtraBody: map[string]any{"service_tier": "default", "reasoning": map[string]any{"effort": "xhigh"}},
	}
}

func managedFixtureConfig(entry managedProviderEntry) managedConfigFile {
	return managedConfigFile{Provider: ManagedProviderName, CustomProviders: map[string]managedProviderEntry{ManagedProviderName: entry}}
}

func managedFixtureJSON(t *testing.T, cfg managedConfigFile) []byte {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeManagedFixture(t *testing.T, data []byte, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func clearManagedFixtureEnv(t *testing.T) {
	t.Helper()
	for _, key := range managedEnvRejects {
		t.Setenv(key, "")
	}
}

func managedFixtureOptions(t *testing.T) ResolveOptions {
	return ResolveOptions{Provider: ManagedProviderName, Context: t.Context(), Managed: true}
}

func managedDiagnosticMatches(err error, want string) bool {
	return err != nil && err.Error() == want
}

func requireManagedRejection(t *testing.T, endpoint ResolvedEndpoint, err error, want string) {
	t.Helper()
	if !managedDiagnosticMatches(err, want) {
		t.Fatalf("diagnostic = %v; want exactly %q", err, want)
	}
	if !reflect.DeepEqual(endpoint, ResolvedEndpoint{}) {
		t.Fatal("rejection returned a nonzero endpoint")
	}
	t.Logf("diagnostic: %s", err)
}

func managedPrivacyDiagnostic(path string, mode os.FileMode) string {
	return fmt.Sprintf("managed mode requires a private config file: %s must not be group/world accessible (mode %04o)", path, mode)
}

func assertManagedResponsesEndpoint(t *testing.T, ep ResolvedEndpoint) {
	t.Helper()
	if ep.URL != "http://127.0.0.1:8787" || ep.Token != "deadbeefcafebabe" || ep.Model != "admitted-model" ||
		ep.Provider != ManagedProviderName || ep.Protocol != ProtocolOpenAIResponses || ep.Source != "managed:reviewrouter" {
		t.Errorf("unexpected managed Responses identity: %+v", ep)
	}
	if !ep.RequiresStreaming || !ep.RejectsSamplingParams || !ep.StrictTerminal || ep.ChatGPTPlan {
		t.Errorf("unexpected transport flags: %+v", ep)
	}
	if ep.MaxRetries == nil || *ep.MaxRetries != 0 {
		t.Errorf("MaxRetries = %v; want explicit zero", ep.MaxRetries)
	}
	if ep.Timeout != 300*time.Second || !reflect.DeepEqual(ep.ExtraBody, managedFixtureEntry().ExtraBody) {
		t.Errorf("unexpected timeout or extra body: %v, %v", ep.Timeout, ep.ExtraBody)
	}
}

func TestResolveManagedEndpointContract(t *testing.T) {
	ep, err := resolveManagedEntry(managedFixtureEntry(), managedFixtureOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	assertManagedResponsesEndpoint(t, ep)
}

const managedDoublePrefixDiagnostic = `managed mode: api_key is double-prefixed; expected a single "Bearer " prefix`

func TestResolveManagedEndpointRejects(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*managedProviderEntry)
		want   string
	}{
		{"api_key_cmd", func(e *managedProviderEntry) { e.APIKeyCmd = "fixture-command" }, "managed mode rejects api_key_cmd"},
		{"auth_header override", func(e *managedProviderEntry) { e.AuthHeader = "X-Api-Key" }, "managed mode rejects auth_header overrides"},
		{"extra_headers", func(e *managedProviderEntry) { e.ExtraHeaders = map[string]string{"X-Trace": "1"} }, "managed mode rejects extra_headers overrides"},
		{"retry_codes", func(e *managedProviderEntry) { e.RetryCodes = []int{500} }, "managed mode rejects retry_codes; retry count is set by typed mode"},
		{"ambient aws auth", func(e *managedProviderEntry) { e.AWSProfile = "fixture" }, "managed mode rejects ambient auth configuration (aws_profile/aws_region)"},
		{"wrong protocol", func(e *managedProviderEntry) { e.Protocol = "openai-chat-completions" }, `managed mode requires protocol "openai-responses" or "anthropic", got "openai-chat-completions"`},
		{"url carries /v1", func(e *managedProviderEntry) { e.URL += "/v1" }, "managed mode: url must be the bare base URL without a /v1 or /responses suffix"},
		{"url carries /responses", func(e *managedProviderEntry) { e.URL += "/responses" }, "managed mode: url must be the bare base URL without a /v1 or /responses suffix"},
		{"url not loopback", func(e *managedProviderEntry) { e.URL = "https://api.example.com" }, `managed mode: url host "api.example.com" must be loopback`},
		{"url with userinfo", func(e *managedProviderEntry) { e.URL = "http://u:p@127.0.0.1:8787" }, "managed mode: url must not carry userinfo"},
		{"double-prefixed api key", func(e *managedProviderEntry) { e.APIKey = "Bearer Bearer hex" }, managedDoublePrefixDiagnostic},
		{"empty api key", func(e *managedProviderEntry) { e.APIKey = "  " }, "managed mode: api_key is empty"},
		{"malformed api key", func(e *managedProviderEntry) { e.APIKey = "hex token with spaces" }, "managed mode: api_key is malformed"},
		{"missing model", func(e *managedProviderEntry) { e.Model = "" }, "managed mode requires the captured model in custom_providers.reviewrouter.model"},
		{"missing timeout", func(e *managedProviderEntry) { e.TimeoutSec = 0 }, "managed mode requires a positive timeout_sec per-request cap"},
		{"extra_body stream", func(e *managedProviderEntry) { e.ExtraBody["stream"] = true }, `managed mode: extra_body key "stream" is not allowed (only service_tier and reasoning)`},
		{"extra_body previous_response_id", func(e *managedProviderEntry) { e.ExtraBody["previous_response_id"] = "fixture" }, `managed mode: extra_body key "previous_response_id" is not allowed (only service_tier and reasoning)`},
		{"extra_body service_tier not default", func(e *managedProviderEntry) { e.ExtraBody["service_tier"] = "flex" }, `managed mode: extra_body.service_tier must be "default"`},
		{"extra_body unknown reasoning key", func(e *managedProviderEntry) { e.ExtraBody["reasoning"].(map[string]any)["summary"] = "auto" }, `managed mode: extra_body.reasoning key "summary" is not allowed (only effort)`},
		{"extra_body unknown effort", func(e *managedProviderEntry) { e.ExtraBody["reasoning"].(map[string]any)["effort"] = "ultra" }, `managed mode: extra_body.reasoning.effort "ultra" is not an allowlisted model effort`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := managedFixtureEntry()
			tc.change(&entry)
			ep, err := resolveManagedEntry(entry, managedFixtureOptions(t))
			requireManagedRejection(t, ep, err, tc.want)
		})
	}
}

func TestManagedTokenNormalization(t *testing.T) {
	for _, input := range []string{"fixture", "Bearer fixture", "  Bearer fixture  "} {
		if got, err := managedToken(input); err != nil || got != "fixture" {
			t.Errorf("managedToken(%q) = %q, %v; want fixture, nil", input, got, err)
		}
	}
	got, err := managedToken("Bearer Bearer fixture")
	if got != "" || !managedDiagnosticMatches(err, managedDoublePrefixDiagnostic) {
		t.Fatalf("double prefix: token = %q, diagnostic = %v", got, err)
	}
}

func TestManagedDoublePrefixAssertionControl(t *testing.T) {
	path := filepath.Join(t.TempDir(), "double-prefixed", "config.json")
	privacyErr := errors.New(managedPrivacyDiagnostic(path, 0o666))
	if managedDiagnosticMatches(privacyErr, managedDoublePrefixDiagnostic) {
		t.Fatal("token assertion accepted a privacy error containing the token text in its path")
	}
}

func TestManagedProviderMismatch(t *testing.T) {
	clearManagedFixtureEnv(t)
	opts := managedFixtureOptions(t)
	opts.Provider = "openai"
	ep, err := ResolveManagedEndpoint(filepath.Join(t.TempDir(), "absent.json"), opts)
	requireManagedRejection(t, ep, err, "managed mode requires explicit --provider reviewrouter")
}

func TestManagedCLIModel(t *testing.T) {
	t.Run("mismatch", func(t *testing.T) {
		opts := managedFixtureOptions(t)
		opts.Model = "other-model"
		ep, err := resolveManagedEntry(managedFixtureEntry(), opts)
		requireManagedRejection(t, ep, err, `managed mode: --model "other-model" does not match the captured model "admitted-model"`)
	})
	t.Run("match", func(t *testing.T) {
		opts := managedFixtureOptions(t)
		opts.Model = "admitted-model"
		ep, err := resolveManagedEntry(managedFixtureEntry(), opts)
		if err != nil {
			t.Fatal(err)
		}
		assertManagedResponsesEndpoint(t, ep)
	})
}

func TestManagedInheritedOverrides(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{
		{"inherited endpoint override", "OCR_LLM_URL", "http://127.0.0.1:1"},
		{"inherited token override", "OCR_LLM_TOKEN", "fixture-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearManagedFixtureEnv(t)
			t.Setenv(tc.key, tc.value)
			ep, err := ResolveManagedEndpoint(filepath.Join(t.TempDir(), "absent.json"), managedFixtureOptions(t))
			requireManagedRejection(t, ep, err, fmt.Sprintf("managed mode rejects inherited endpoint/header override: %s must not be set", tc.key))
		})
	}
}
