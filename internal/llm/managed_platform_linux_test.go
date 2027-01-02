// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func writeLinuxManagedFixture(t *testing.T, data []byte, mode os.FileMode) string {
	t.Helper()
	path := writeManagedFixture(t, data, mode)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != mode {
		t.Fatalf("fixture mode = %v; want regular file with mode %04o", info.Mode(), mode)
	}
	return path
}

func TestManagedLinuxPrivateAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		entry  managedProviderEntry
		assert func(*testing.T, ResolvedEndpoint)
	}{
		{"Responses", managedFixtureEntry(), assertManagedResponsesEndpoint},
		{"Anthropic", managedAnthropicFixtureEntry(), assertManagedAnthropicEndpoint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearManagedFixtureEnv(t)
			path := writeLinuxManagedFixture(t, managedFixtureJSON(t, managedFixtureConfig(tc.entry)), 0o600)
			opts := managedFixtureOptions(t)
			opts.Model = tc.entry.Model
			ep, err := ResolveManagedEndpoint(path, opts)
			if err != nil {
				t.Fatal(err)
			}
			tc.assert(t, ep)
		})
	}
}

func TestManagedLinuxPublicRejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"valid JSON", managedFixtureJSON(t, managedFixtureConfig(managedFixtureEntry()))},
		{"invalid JSON", []byte("{")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearManagedFixtureEnv(t)
			path := writeLinuxManagedFixture(t, tc.data, 0o644)
			ep, err := ResolveManagedEndpoint(path, managedFixtureOptions(t))
			requireManagedRejection(t, ep, err, managedPrivacyDiagnostic(path, 0o644))
		})
	}
}

func TestManagedLinuxPrivateInvalidJSON(t *testing.T) {
	clearManagedFixtureEnv(t)
	path := writeLinuxManagedFixture(t, []byte("{"), 0o600)
	ep, err := ResolveManagedEndpoint(path, managedFixtureOptions(t))
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) || !strings.HasPrefix(err.Error(), "managed mode: parse config: ") {
		t.Fatalf("diagnostic = %v; want wrapped config JSON syntax error", err)
	}
	requireManagedRejection(t, ep, err, "managed mode: parse config: unexpected end of JSON input")
}

func TestManagedLinuxCLIMismatch(t *testing.T) {
	clearManagedFixtureEnv(t)
	path := writeLinuxManagedFixture(t, managedFixtureJSON(t, managedFixtureConfig(managedFixtureEntry())), 0o600)
	opts := managedFixtureOptions(t)
	opts.Model = "other-model"
	ep, err := ResolveManagedEndpoint(path, opts)
	requireManagedRejection(t, ep, err, `managed mode: --model "other-model" does not match the captured model "admitted-model"`)
}

func TestManagedLinuxConfigEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*managedConfigFile)
		want   func(string) string
	}{
		{"wrong provider name", func(c *managedConfigFile) { c.Provider = "openai" }, func(string) string {
			return `managed mode requires config provider "reviewrouter", got "openai"`
		}},
		{"missing custom provider entry", func(c *managedConfigFile) { c.CustomProviders = nil }, func(path string) string {
			return fmt.Sprintf("managed mode requires custom_providers.reviewrouter in %s", path)
		}},
		{"extra custom provider", func(c *managedConfigFile) { c.CustomProviders["other"] = managedProviderEntry{} }, func(string) string {
			return `managed mode rejects custom provider "other"; only reviewrouter is allowed`
		}},
		{"providers section", func(c *managedConfigFile) { c.Providers = map[string]managedProviderEntry{"openai": {}} }, func(string) string {
			return "managed mode rejects the providers section; only custom_providers.reviewrouter is allowed"
		}},
		{"llm section", func(c *managedConfigFile) { c.Llm = json.RawMessage(`{}`) }, func(string) string {
			return "managed mode rejects the llm section; only custom_providers.reviewrouter is allowed"
		}},
		{"top-level model override", func(c *managedConfigFile) { c.Model = "other" }, func(string) string {
			return "managed mode rejects a top-level model override; the admitted model lives in custom_providers.reviewrouter.model"
		}},
		{"telemetry enabled", func(c *managedConfigFile) { enabled := true; c.Telemetry = &managedTelemetrySection{Enabled: &enabled} }, func(string) string {
			return "managed mode requires telemetry.enabled=false"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearManagedFixtureEnv(t)
			cfg := managedFixtureConfig(managedFixtureEntry())
			tc.change(&cfg)
			path := writeLinuxManagedFixture(t, managedFixtureJSON(t, cfg), 0o600)
			ep, err := ResolveManagedEndpoint(path, managedFixtureOptions(t))
			requireManagedRejection(t, ep, err, tc.want(path))
		})
	}
}
