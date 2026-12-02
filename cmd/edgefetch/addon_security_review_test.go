package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
)

func TestSecurityReviewAddonHubHardeningRegressions(t *testing.T) {
	t.Run("F04_SupervisorSubnetRequiredAndBindOverridesIgnored", func(t *testing.T) {
		mustCIDR := func(cidr string) net.Addr {
			ip, ipNet, err := net.ParseCIDR(cidr)
			if err != nil {
				t.Fatalf("ParseCIDR(%q): %v", cidr, err)
			}
			ipNet.IP = ip
			return ipNet
		}

		// 1. When 172.30.32.0/23 is absent, resolveHAHubBindAddr MUST fail closed instead of falling back to :8080.
		gotAddr, err := resolveHAHubBindAddr("8080", func() ([]net.Addr, error) {
			return []net.Addr{
				mustCIDR("127.0.0.1/8"),
				mustCIDR("192.168.1.50/24"),
			}, nil
		})
		if err == nil || gotAddr != "" {
			t.Fatalf("SECURITY: expected resolveHAHubBindAddr to fail closed outside 172.30.32.0/23, got addr=%q err=%v", gotAddr, err)
		}

		// 2. Even if --addr=127.0.0.1:0 and EDGEFETCH_BIND_ADDR=0.0.0.0:8080 are passed, HA hub mode ignores both
		// and refuses to start when no 172.30.32.0/23 interface is present!
		dataDir := filepath.Join(t.TempDir(), "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		optsPath := filepath.Join(dataDir, "options.json")
		if err := os.WriteFile(optsPath, []byte(`{"mode":"hub","caller_key":"ef_valid_caller_key_0123456789abcdef"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		rc := runMain(context.Background(), []string{"edgefetch", "--addr=127.0.0.1:0"}, &stdout, &stderr, mainDeps{
			getenv: func(k string) string {
				if k == "EDGEFETCH_BIND_ADDR" {
					return "0.0.0.0:8080"
				}
				return ""
			},
			haPath: optsPath,
			interfaceAddrs: func() ([]net.Addr, error) {
				return []net.Addr{mustCIDR("192.168.1.50/24")}, nil
			},
		})
		if rc != 2 || !strings.Contains(stdout.String(), "hub_supervisor_network_required") {
			t.Fatalf("SECURITY: expected rc=2 hub_supervisor_network_required, got rc=%d stdout=%s", rc, stdout.String())
		}
	})

	t.Run("F05_ZeroBudgetSearchSkipsPaidOpenRouterRerank", func(t *testing.T) {
		var rerankCalls atomic.Int32
		var serperCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "rerank") {
				rerankCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"results":[{"index":1,"relevance_score":0.99},{"index":0,"relevance_score":0.1}]}`))
				return
			}
			serperCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"title":"Hit A","url":"https://a.example.com/1","content":"first"},{"title":"Hit B","url":"https://b.example.com/2","content":"second"}]}`))
		}))
		defer srv.Close()

		rewriteTr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u, _ := http.NewRequestWithContext(req.Context(), req.Method, srv.URL+req.URL.RequestURI(), req.Body)
			u.Header = req.Header.Clone()
			return http.DefaultTransport.RoundTrip(u)
		})
		client := &http.Client{Transport: rewriteTr}

		zeroBudget := 0.0
		res, err := hubstore.ExecuteWebSearch(context.Background(), hubstore.SearchConfig{
			SearxngURL:       "https://searx.example.com",
			OpenRouterAPIKey: "openrouter-paid-key-123",
			RerankModel:      "cohere/rerank-5-fast",
			OperatorClient:   client,
		}, hubstore.SearchParams{
			Query:   "edgefetch security test",
			Payload: mustJSONBytes(t, map[string]any{"query": "edgefetch security test", "budgetUsd": zeroBudget, "rerank": "cohere/rerank-5-fast", "cacheMaxAge": 0}),
		})
		if err != nil {
			t.Fatalf("ExecuteWebSearch failed: %v", err)
		}
		if rerankCalls.Load() != 0 {
			t.Fatalf("SECURITY: expected 0 paid OpenRouter rerank calls when budgetUsd=0, got %d (res=%+v)", rerankCalls.Load(), res)
		}
	})

	t.Run("F06_SupervisorTokenUnsetAndReadableOptionsAfterDropRootFailsClosed", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		optsPath := filepath.Join(dataDir, "options.json")
		if err := os.WriteFile(optsPath, []byte(`{"mode":"hub","caller_key":"ef_valid_caller_key_0123456789abcdef"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		unsetKeys := map[string]bool{}
		var stdout, stderr bytes.Buffer
		rc := runMain(context.Background(), []string{"edgefetch"}, &stdout, &stderr, mainDeps{
			getenv: func(k string) string {
				if k == "SUPERVISOR_TOKEN" || k == "HASSIO_TOKEN" {
					return "sup_secret_token_12345"
				}
				return ""
			},
			unsetenv: func(k string) error {
				unsetKeys[k] = true
				return nil
			},
			haPath:            optsPath,
			haTestBindAddr:    "127.0.0.1:0",
			lockDownSecrets:   func(...string) error { return nil },
			prepareHubDataDir: func(_, hubDir string) error { return os.MkdirAll(hubDir, 0o700) },
			dropRoot:          func() error { return nil },
			verifySecretsUnreadable: func(path string) error {
				// Simulate non-root UID 65532 still able to open /data/options.json!
				f, oErr := os.Open(path)
				if oErr == nil {
					_ = f.Close()
					return fmt.Errorf("secret file %s remained readable after privilege drop", path)
				}
				return nil
			},
		})
		if !unsetKeys["SUPERVISOR_TOKEN"] || !unsetKeys["HASSIO_TOKEN"] {
			t.Fatalf("SECURITY: expected SUPERVISOR_TOKEN and HASSIO_TOKEN scrubbed from env, got %+v", unsetKeys)
		}
		if rc != 2 || !strings.Contains(stdout.String(), "secrets_readable_after_drop_root") {
			t.Fatalf("SECURITY: expected rc=2 secrets_readable_after_drop_root, got rc=%d stdout=%s", rc, stdout.String())
		}
	})

	t.Run("F07_RuneCountCallerKeyOAuthDisabledInHAHubAndPersistentHubID", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		// 8 emojis = 32 UTF-8 bytes (>= 24 bytes!) but ONLY 8 Unicode runes (< 24 characters)!
		emojiKeyOpts := filepath.Join(dataDir, "emoji_options.json")
		if err := os.WriteFile(emojiKeyOpts, []byte(`{"mode":"hub","caller_key":"🔑🔑🔑🔑🔑🔑🔑🔑"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		rc := runMain(context.Background(), []string{"edgefetch"}, &stdout, &stderr, mainDeps{
			getenv:         func(string) string { return "" },
			haPath:         emojiKeyOpts,
			haTestBindAddr: "127.0.0.1:0",
		})
		if rc != 2 || !strings.Contains(stdout.String(), "hub_caller_key_invalid") {
			t.Fatalf("SECURITY: expected 8-rune emoji caller_key (32 bytes) rejected as < 24 chars, got rc=%d stdout=%s", rc, stdout.String())
		}

		// Verify doctor also rejects 8-rune emoji caller_key.
		stdout.Reset()
		stderr.Reset()
		if drc := runOneShotCLI(context.Background(), []string{"doctor", "--json"}, &stdout, &stderr, cliDeps{
			getenv: func(string) string { return "" },
			haPath: emojiKeyOpts,
		}); drc == 0 {
			t.Fatalf("SECURITY: expected doctor to reject 8-rune emoji caller_key, got rc=0 out=%s", stdout.String())
		}

		// Verify HA Hub mode disables unauthenticated /oauth/register AND emits a persistent hubId across restarts!
		hubDir := filepath.Join(t.TempDir(), "hubdata")
		const callerTok = "ef_ha_hub_valid_caller_key_0123456789"
		srv1 := hub.NewServer(hub.Config{
			CallerToken:  callerTok,
			DataDir:      hubDir,
			DisableOAuth: true,
		})
		ts1 := httptest.NewServer(srv1)
		regRes, err := http.Post(ts1.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"rogue","redirect_uris":["http://127.0.0.1:9999/cb"]}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = regRes.Body.Close()
		if regRes.StatusCode != http.StatusUnauthorized && regRes.StatusCode != http.StatusNotFound {
			t.Fatalf("SECURITY: expected unauthenticated /oauth/register rejected when DisableOAuth=true, got %d", regRes.StatusCode)
		}

		hRes1, err := http.Get(ts1.URL + "/health")
		if err != nil {
			t.Fatal(err)
		}
		rawH1, _ := io.ReadAll(hRes1.Body)
		_ = hRes1.Body.Close()
		var health1 map[string]any
		_ = json.Unmarshal(rawH1, &health1)
		hubID1, _ := health1["hubId"].(string)
		if !strings.HasPrefix(hubID1, "efhub_") || len(hubID1) < 18 {
			t.Fatalf("expected persistent efhub_* hubId in /health, got %q (%s)", hubID1, string(rawH1))
		}
		ts1.Close()
		_ = srv1.Close()

		srv2 := hub.NewServer(hub.Config{
			CallerToken:  callerTok,
			DataDir:      hubDir,
			DisableOAuth: true,
		})
		defer func() { _ = srv2.Close() }()
		ts2 := httptest.NewServer(srv2)
		defer ts2.Close()
		hRes2, err := http.Get(ts2.URL + "/health")
		if err != nil {
			t.Fatal(err)
		}
		rawH2, _ := io.ReadAll(hRes2.Body)
		_ = hRes2.Body.Close()
		var health2 map[string]any
		_ = json.Unmarshal(rawH2, &health2)
		if health2["hubId"] != hubID1 {
			t.Fatalf("expected hubId %q persisted across Hub restarts, got %v", hubID1, health2["hubId"])
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
