// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"strings"
	"testing"
)

// The live mode exists only so the bounded experimental proxy can stand between
// the Requirements loop and a provider. A routable endpoint would turn it into a
// direct paid path, so it must be refused before any client is built.
func TestLiveRequirementsClientRefusesNonLoopback(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{name: "public host", url: "https://api.openai.com/v1/responses", want: "scheme"},
		{name: "public http host", url: "http://api.openai.com/v1/responses", want: "not loopback"},
		{name: "private address", url: "http://10.0.0.5:8787/responses", want: "not loopback"},
		{name: "unix socket", url: "unix:///tmp/model.sock", want: "scheme"},
		{name: "empty", url: "", want: "scheme"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := liveRequirementsClient(testCase.url, "capability", "openai-responses", "openai/gpt-5.2", 150)
			if err == nil {
				t.Fatalf("a routable endpoint %q was accepted", testCase.url)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not mention %q", err, testCase.want)
			}
		})
	}
}

func TestLiveRequirementsClientRequiresCapabilityAndModel(t *testing.T) {
	if _, err := liveRequirementsClient("http://127.0.0.1:8787/responses", "", "openai-responses", "openai/gpt-5.2", 150); err == nil {
		t.Fatal("a missing capability token was accepted")
	}
	if _, err := liveRequirementsClient("http://127.0.0.1:8787/responses", "capability", "openai-responses", "", 150); err == nil {
		t.Fatal("a missing model was accepted")
	}
	if _, err := liveRequirementsClient("http://127.0.0.1:8787/responses", "capability", "anthropic", "openai/gpt-5.2", 150); err == nil {
		t.Fatal("an unsupported protocol was accepted")
	}
}

func TestLiveRequirementsClientAcceptsLoopbackLoopbackAliases(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:8787/responses",
		"http://localhost:8787/responses",
		"http://[::1]:8787/responses",
	} {
		client, err := liveRequirementsClient(raw, "capability", "openai-responses", "openai/gpt-5.2", 150)
		if err != nil {
			t.Fatalf("loopback endpoint %q was refused: %v", raw, err)
		}
		if client == nil {
			t.Fatalf("loopback endpoint %q produced no client", raw)
		}
	}
}
