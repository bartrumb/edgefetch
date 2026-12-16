package captcha

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type mockHandler struct {
	create   func(body map[string]any) (int, map[string]any)
	get      func(body map[string]any) (int, map[string]any)
	lastTask map[string]any
}

func (m *mockHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	var code int
	var resp map[string]any
	switch r.URL.Path {
	case "/createTask":
		code, resp = m.create(body)
	case "/getTaskResult":
		code, resp = m.get(body)
	default:
		code, resp = http.StatusNotFound, map[string]any{"errorId": 1, "errorDescription": "not found"}
	}
	if m.lastTask == nil {
		m.lastTask = body
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

func newMockProvider(t *testing.T, h *mockHandler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSolveFailover(t *testing.T) {
	// Provider 1 fails at createTask; provider 2 returns a token.
	bad := &mockHandler{
		create: func(body map[string]any) (int, map[string]any) {
			return 200, map[string]any{"errorId": 1, "errorCode": "ERROR_KEY", "errorDescription": "bad key"}
		},
	}
	good := &mockHandler{
		create: func(body map[string]any) (int, map[string]any) {
			return 200, map[string]any{"errorId": 0, "taskId": "t-123"}
		},
		get: func(body map[string]any) (int, map[string]any) {
			return 200, map[string]any{"status": "ready", "solution": map[string]any{"gRecaptchaResponse": "token-abc"}}
		},
	}

	s := New(Config{
		Providers: []ProviderConfig{
			{Provider: TwoCaptcha, APIKey: "key-1", Endpoint: newMockProvider(t, bad)},
			{Provider: CapSolver, APIKey: "key-2", Endpoint: newMockProvider(t, good)},
		},
		PollEvery: time.Millisecond,
	})
	res, err := s.Solve(context.Background(), Task{Type: RecaptchaV2, WebsiteURL: "https://x.test", WebsiteKey: "sitekey"})
	if err != nil {
		t.Fatalf("Solve: %v", err)
	}
	if res.Token != "token-abc" || res.Provider != CapSolver {
		t.Fatalf("expected failover token from capsolver, got %+v", res)
	}
	// The winning provider must have received the normalized task shape.
	if got := good.lastTask["task"].(map[string]any)["websiteKey"]; got != "sitekey" {
		t.Fatalf("expected sitekey forwarded to provider, got %v", got)
	}
}

func TestSolvePolling(t *testing.T) {
	var polls atomic.Int32
	h := &mockHandler{
		create: func(body map[string]any) (int, map[string]any) {
			return 200, map[string]any{"errorId": 0, "taskId": "t-9"}
		},
		get: func(body map[string]any) (int, map[string]any) {
			if polls.Add(1) == 1 {
				return 200, map[string]any{"status": "processing"}
			}
			return 200, map[string]any{"status": "ready", "solution": map[string]any{"token": "turnstile-token"}}
		},
	}
	s := New(Config{
		Providers: []ProviderConfig{{Provider: TwoCaptcha, APIKey: "k", Endpoint: newMockProvider(t, h)}},
		PollEvery: time.Millisecond,
	})
	res, err := s.Solve(context.Background(), Task{Type: Turnstile, WebsiteURL: "https://y.test", WebsiteKey: "sk"})
	if err != nil {
		t.Fatalf("Solve: %v", err)
	}
	if res.Token != "turnstile-token" {
		t.Fatalf("expected turnstile token, got %q", res.Token)
	}
	if polls.Load() < 2 {
		t.Fatalf("expected polling (processing then ready), got %d polls", polls.Load())
	}
}

func TestSolveAllFail(t *testing.T) {
	h := &mockHandler{
		create: func(body map[string]any) (int, map[string]any) {
			return 200, map[string]any{"errorId": 1, "errorCode": "E", "errorDescription": "nope"}
		},
	}
	s := New(Config{
		Providers: []ProviderConfig{{Provider: TwoCaptcha, APIKey: "k", Endpoint: newMockProvider(t, h)}},
	})
	if _, err := s.Solve(context.Background(), Task{Type: RecaptchaV2}); err == nil || !strings.Contains(err.Error(), "failed across 1 provider") {
		t.Fatalf("expected all-providers-failed error, got %v", err)
	}
}

func TestUnconfigured(t *testing.T) {
	if New(Config{}) != nil {
		t.Fatal("expected nil solver for empty config")
	}
	if New(Config{Providers: []ProviderConfig{{Provider: TwoCaptcha, APIKey: "  "}}}) != nil {
		t.Fatal("expected nil solver for blank API key")
	}
	var nilSolver *Solver
	if _, err := nilSolver.Solve(context.Background(), Task{}); err != ErrUnconfigured {
		t.Fatalf("expected ErrUnconfigured, got %v", err)
	}
}

func TestConfigFromEnv(t *testing.T) {
	getenv := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if ConfigFromEnv(nil) != nil {
		t.Fatal("nil getenv must return nil config")
	}
	if ConfigFromEnv(getenv(map[string]string{})) != nil {
		t.Fatal("no keys must return nil config")
	}
	cfg := ConfigFromEnv(getenv(map[string]string{
		"CAPTCHA_TWOCAPTCHA_API_KEY": "tk",
		"CAPTCHA_CAPSOLVER_API_KEY":  "cs",
	}))
	if cfg == nil || len(cfg.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %+v", cfg)
	}
	if cfg.Providers[0].Provider != TwoCaptcha || cfg.Providers[1].Provider != CapSolver {
		t.Fatalf("expected 2captcha then capsolver order, got %+v", cfg.Providers)
	}
	// A single key yields a single-provider config.
	one := ConfigFromEnv(getenv(map[string]string{"CAPTCHA_CAPSOLVER_API_KEY": "cs"}))
	if one == nil || len(one.Providers) != 1 || one.Providers[0].Provider != CapSolver {
		t.Fatalf("expected single capsolver provider, got %+v", one)
	}
}

func TestNativeTaskType(t *testing.T) {
	cases := []struct {
		p    Provider
		tt   TaskType
		want string
	}{
		{TwoCaptcha, RecaptchaV2, "RecaptchaV2TaskProxyless"},
		{TwoCaptcha, RecaptchaV3, "RecaptchaV3TaskProxyless"},
		{TwoCaptcha, HCaptcha, "HCaptchaTaskProxyless"},
		{TwoCaptcha, Turnstile, "TurnstileTaskProxyless"},
		{CapSolver, RecaptchaV2, "ReCaptchaV2TaskProxyLess"},
		{CapSolver, RecaptchaV3, "ReCaptchaV3TaskProxyLess"},
		{CapSolver, HCaptcha, "HCaptchaTaskProxyLess"},
		{CapSolver, Turnstile, "AntiTurnstileTaskProxyLess"},
	}
	for _, c := range cases {
		if got := nativeTaskType(c.p, c.tt); got != c.want {
			t.Fatalf("nativeTaskType(%s, %s) = %q, want %q", c.p, c.tt, got, c.want)
		}
	}
}
