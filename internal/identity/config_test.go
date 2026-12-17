package identity

import (
	"strings"
	"testing"
)

func getenvMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadEvasionConfigOffByDefault(t *testing.T) {
	for _, m := range []map[string]string{
		nil,
		{},
		{"EDGEFETCH_EVASION": "0"},
		{"EDGEFETCH_EVASION": "false"},
		{"EDGEFETCH_EVASION": ""},
	} {
		if cfg := LoadEvasionConfig(getenvMap(m)); cfg.Enabled {
			t.Fatalf("evasion must be off by default, got enabled for %v", m)
		}
	}
	if cfg := LoadEvasionConfig(nil); cfg.Enabled {
		t.Fatalf("nil getenv must yield disabled config")
	}
}

func TestLoadEvasionConfigEnabled(t *testing.T) {
	cfg := LoadEvasionConfig(getenvMap(map[string]string{
		"EDGEFETCH_EVASION":              "1",
		"EDGEFETCH_EVASION_PROXIES":      "http://user:pass@a:8000,http://b:8000",
		"EDGEFETCH_EVASION_MAX_ATTEMPTS": "3",
	}))
	if !cfg.Enabled {
		t.Fatalf("expected enabled config")
	}
	if cfg.MaxAttempts != 3 {
		t.Fatalf("expected MaxAttempts 3, got %d", cfg.MaxAttempts)
	}
	if cfg.Pool == nil || cfg.Pool.Len() != len(BuiltinIdentities()) {
		t.Fatalf("expected builtin identity pool, got len=%d", cfg.Pool.Len())
	}
	if cfg.ProxyPool == nil || cfg.ProxyPool.Len() != 2 {
		t.Fatalf("expected 2 proxies, got %d", cfg.ProxyPool.Len())
	}
	// First identity must carry the first proxy (round-robin pairing).
	first := cfg.Pool.Next()
	if first.Proxy.URL != "http://a:8000" || first.Proxy.User != "user" || first.Proxy.Pass != "pass" {
		t.Fatalf("expected first identity pinned to proxy a with creds, got %+v", first.Proxy)
	}
}

func TestBuildEvasionConfig(t *testing.T) {
	// Admin toggle enables evasion even when EDGEFETCH_EVASION is unset, still reading proxies/max-attempts.
	cfg := BuildEvasionConfig(getenvMap(map[string]string{
		"EDGEFETCH_EVASION_MAX_ATTEMPTS": "3",
		"EDGEFETCH_EVASION_PROXIES":      "http://a:8000",
	}), true)
	if !cfg.Enabled {
		t.Fatal("BuildEvasionConfig(enabled=true) must be enabled")
	}
	if cfg.MaxAttempts != 3 {
		t.Fatalf("expected MaxAttempts 3, got %d", cfg.MaxAttempts)
	}
	if cfg.ProxyPool == nil || cfg.ProxyPool.Len() != 1 {
		t.Fatalf("expected 1 proxy, got %+v", cfg.ProxyPool)
	}
	if cfg.Pool == nil || cfg.Pool.Len() == 0 {
		t.Fatal("expected builtin identity pool")
	}
	if cfg := BuildEvasionConfig(getenvMap(map[string]string{}), false); cfg.Enabled {
		t.Fatal("BuildEvasionConfig(enabled=false) must be disabled")
	}
	if cfg := BuildEvasionConfig(nil, true); cfg.Enabled {
		t.Fatal("BuildEvasionConfig(nil, true) must be disabled")
	}
}

func TestParseProxies(t *testing.T) {
	got := parseProxies("http://u:p@host:8000, socks5://host2:1080, ,bad://")
	if len(got) != 2 {
		t.Fatalf("expected 2 valid proxies, got %d: %+v", len(got), got)
	}
	if got[0].URL != "http://host:8000" || got[0].User != "u" || got[0].Pass != "p" {
		t.Fatalf("creds not stripped from proxy 0: %+v", got[0])
	}
	if got[1].URL != "socks5://host2:1080" {
		t.Fatalf("proxy 1 URL mismatch: %+v", got[1])
	}
	if got := parseProxies(""); got != nil {
		t.Fatalf("empty csv must return nil, got %v", got)
	}
}

func TestParseMaxAttempts(t *testing.T) {
	cases := map[string]int{"": 4, "abc": 4, "0": 4, "1": 1, "4": 4, "9": 8, "100": 8}
	for in, want := range cases {
		if got := parseMaxAttempts(in); got != want {
			t.Fatalf("parseMaxAttempts(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestTruthy(t *testing.T) {
	for _, s := range []string{"1", "true", "TRUE", "yes", "on", " On "} {
		if !truthy(s) {
			t.Fatalf("truthy(%q) should be true", s)
		}
	}
	for _, s := range []string{"", "0", "false", "no", "off", "2", "enabled"} {
		if truthy(s) {
			t.Fatalf("truthy(%q) should be false", s)
		}
	}
}

func TestBuiltinIdentitiesCoherent(t *testing.T) {
	ids := BuiltinIdentities()
	if len(ids) == 0 {
		t.Fatal("expected non-empty builtin identities")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id.Name == "" || id.UserAgent == "" || id.Platform == "" || id.TLSProfile == "" || id.CanvasSeed == "" {
			t.Fatalf("builtin identity missing fields: %+v", id)
		}
		if seen[id.Name] {
			t.Fatalf("duplicate builtin identity name %q", id.Name)
		}
		seen[id.Name] = true
		if strings.TrimSpace(id.Defaults().UserAgent) == "" {
			t.Fatalf("identity %q has empty UA after Defaults", id.Name)
		}
	}
}
