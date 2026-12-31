package main

import (
	"context"
	"encoding/base64"
	"net"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
)

func TestLocalHubRelayDoesNotInheritNodeEnvKeys(t *testing.T) {
	t.Setenv("SERPER_API_KEY", "test-serper-key")
	t.Setenv("OPENAI_API_KEY", "test-openai-key")
	relay := newLocalHubRelay(nil, nil, nil)

	resSearch := relay(context.Background(), agent.RelayRequest{
		ControllerURL: "https://hub.example.com",
		Method:        "POST",
		Path:          "/v1/search",
		BodyB64:       base64.StdEncoding.EncodeToString([]byte(`{"query":"hello"}`)),
	})
	rawSearch, _ := base64.StdEncoding.DecodeString(resSearch.BodyB64)
	if strings.Contains(string(rawSearch), "auth_rejected") || strings.Contains(string(rawSearch), `"serper"`) {
		t.Fatalf("relay search inherited SERPER_API_KEY: status=%d body=%s", resSearch.Status, string(rawSearch))
	}

	resAgent := relay(context.Background(), agent.RelayRequest{
		ControllerURL: "https://hub.example.com",
		Method:        "POST",
		Path:          "/v1/agent",
		BodyB64:       base64.StdEncoding.EncodeToString([]byte(`{"prompt":"hello"}`)),
	})
	rawAgent, _ := base64.StdEncoding.DecodeString(resAgent.BodyB64)
	if strings.Contains(string(rawAgent), "invalid_api_key") || strings.Contains(string(rawAgent), "api.openai.com") {
		t.Fatalf("relay agent inherited OPENAI_API_KEY: status=%d body=%s", resAgent.Status, string(rawAgent))
	}
}

func TestHubConfigPinsLoopbackPortWhenTokenless(t *testing.T) {
	r := &serverRun{
		deps: mainDeps{getenv: func(string) string { return "" }},
	}
	cfg := r.hubConfig(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8787})
	if cfg.AllowedLoopbackPort != "8787" {
		t.Fatalf("AllowedLoopbackPort = %q, want 8787", cfg.AllowedLoopbackPort)
	}
	if cfg.AllowLoopbackMCP {
		t.Fatal("AllowLoopbackMCP must default to false")
	}
}
