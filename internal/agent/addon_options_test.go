package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestLoadAddonOptionsWorkerAndHubModes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Empty or missing path returns exists=false with nil error.
	if opts, ok, err := LoadAddonOptions(""); err != nil || ok || opts.Mode != "" {
		t.Fatalf("expected empty path exists=false, got opts=%+v ok=%v err=%v", opts, ok, err)
	}
	if opts, ok, err := LoadAddonOptions(filepath.Join(dir, "missing.json")); err != nil || ok {
		t.Fatalf("expected missing path exists=false, got opts=%+v ok=%v err=%v", opts, ok, err)
	}

	// 2. Legacy options.json without "mode" defaults to "worker" and upgrades stale EdgeFetch/2.7 UA.
	legacyFile := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyFile, []byte(`{
		"hub_url": "https://hub.example.com",
		"agent_token": "0123456789abcdef0123456789abcdef",
		"site_id": "site-ha-1",
		"user_agent": "EdgeFetch/2.7 (bot@edgefetch.dev)"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyOpts, ok, err := LoadAddonOptions(legacyFile)
	if err != nil || !ok {
		t.Fatalf("LoadAddonOptions legacy failed: ok=%v err=%v", ok, err)
	}
	if legacyOpts.Mode != "worker" {
		t.Fatalf("expected default mode=worker, got %q", legacyOpts.Mode)
	}
	if legacyOpts.UserAgent != crawl.DefaultUserAgent || strings.Contains(legacyOpts.UserAgent, "2.7") {
		t.Fatalf("expected stale 2.7 UA upgraded to %q, got %q", crawl.DefaultUserAgent, legacyOpts.UserAgent)
	}

	// Also verify LoadConfigFrom upgrades stale EdgeFetch/2.7 UA in worker mode while preserving custom UA.
	workerCfg, err := LoadConfigFrom(legacyFile, func(string) string { return "" })
	if err != nil {
		t.Fatalf("LoadConfigFrom legacy failed: %v", err)
	}
	if workerCfg.UserAgent != crawl.DefaultUserAgent {
		t.Fatalf("expected workerCfg.UserAgent=%q, got %q", crawl.DefaultUserAgent, workerCfg.UserAgent)
	}

	// 3. Explicit "mode": "hub" parses caller_key, allowed_hosts, robots_bypass_hosts, allow_no_sandbox_browser, and custom UA without requiring hub_url.
	hubFile := filepath.Join(dir, "hub.json")
	if err := os.WriteFile(hubFile, []byte(`{
		"mode": "hub",
		"hub_url": "",
		"agent_token": "",
		"caller_key": "  ef_caller_secret_0123456789abcdef  ",
		"user_agent": "CustomHAHub/1.0 (ops@example.com)",
		"allowed_hosts": ["docs.example.com"],
		"robots_bypass_hosts": ["owned.example.com", "localhost", "supervisor", "homeassistant", "192.168.1.10", "172.30.32.2", "nas.local", "printer.home.arpa", "[fd00::1]"],
		"allow_no_sandbox_browser": true
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	hubOpts, ok, err := LoadAddonOptions(hubFile)
	if err != nil || !ok {
		t.Fatalf("LoadAddonOptions hub failed: ok=%v err=%v", ok, err)
	}
	if hubOpts.Mode != "hub" ||
		hubOpts.CallerKey != "ef_caller_secret_0123456789abcdef" ||
		hubOpts.UserAgent != "CustomHAHub/1.0 (ops@example.com)" ||
		len(hubOpts.AllowedHosts) != 1 ||
		len(hubOpts.RobotsBypassHosts) != 1 ||
		hubOpts.RobotsBypassHosts[0] != "owned.example.com" ||
		!hubOpts.AllowNoSandboxBrowser {
		t.Fatalf("unexpected hub AddonOptions: %+v", hubOpts)
	}

	// 4. Invalid mode or invalid JSON fails closed.
	badModeFile := filepath.Join(dir, "bad_mode.json")
	if err := os.WriteFile(badModeFile, []byte(`{"mode":"invalid-mode"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAddonOptions(badModeFile); err == nil || !strings.Contains(err.Error(), "invalid add-on mode") {
		t.Fatalf("expected invalid add-on mode error, got %v", err)
	}

	badJSONFile := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSONFile, []byte(`{broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAddonOptions(badJSONFile); err == nil || !strings.Contains(err.Error(), "parse ") {
		t.Fatalf("expected JSON parse error, got %v", err)
	}
}
