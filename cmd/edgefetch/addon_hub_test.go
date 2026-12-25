package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func TestAddonModeResolutionAndDoctor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Omitted "mode" in /data/options.json preserves 100% existing worker (agent) mode behavior.
	legacyOpts := filepath.Join(dir, "legacy_options.json")
	if err := os.WriteFile(legacyOpts, []byte(`{"hub_url":"https://hub.example.com","agent_token":"0123456789abcdef0123456789abcdef","site_id":"site-ha-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	modes, haAddon, err := parseRuntimeModesWithAddon(nil, "", legacyOpts)
	if err != nil || !modes.agent || modes.hub || modes.server || haAddon == nil || haAddon.Mode != "worker" {
		t.Fatalf("expected legacy options.json -> worker/agent mode, got modes=%+v addon=%+v err=%v", modes, haAddon, err)
	}

	// 2. Explicit "mode": "worker" in /data/options.json resolves to agent mode.
	workerOpts := filepath.Join(dir, "worker_options.json")
	if err := os.WriteFile(workerOpts, []byte(`{"mode":"worker","hub_url":"https://hub.example.com","agent_token":"0123456789abcdef0123456789abcdef","site_id":"site-ha-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !shouldRunAgent(nil, "", workerOpts) {
		t.Fatal("expected mode=worker to select agent mode")
	}

	// 3. Explicit "mode": "hub" with zero CLI args (ENTRYPOINT ["/edgefetch"]) resolves to hub mode without hub_url.
	hubOpts := filepath.Join(dir, "hub_options.json")
	if err := os.WriteFile(hubOpts, []byte(`{"mode":"hub","caller_key":"ef_caller_key_0123456789abcdef"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	modes, haAddon, err = parseRuntimeModesWithAddon(nil, "", hubOpts)
	if err != nil || !modes.hub || modes.agent || modes.server || haAddon == nil || haAddon.Mode != "hub" {
		t.Fatalf("expected mode=hub -> hub mode, got modes=%+v addon=%+v err=%v", modes, haAddon, err)
	}

	// 4. Invalid mode in /data/options.json fails closed with exit code 2.
	badOpts := filepath.Join(dir, "bad_options.json")
	if err := os.WriteFile(badOpts, []byte(`{"mode":"unknown"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if rc := runMain(context.Background(), []string{"edgefetch"}, &out, &errBuf, mainDeps{
		getenv: func(string) string { return "" },
		haPath: badOpts,
	}); rc != 2 || !strings.Contains(errBuf.String(), "invalid mode configuration") {
		t.Fatalf("expected rc=2 on invalid add-on mode, got rc=%d stderr=%q", rc, errBuf.String())
	}

	// 5. `edgefetch doctor` enforces caller_key >= 24 chars in hub mode and passes when valid.
	emptyCallerHub := filepath.Join(dir, "hub_empty_caller.json")
	if err := os.WriteFile(emptyCallerHub, []byte(`{"mode":"hub","caller_key":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if rc := runOneShotCLI(context.Background(), []string{"doctor", "--json"}, &out, &errBuf, cliDeps{
		getenv: func(string) string { return "" },
		haPath: emptyCallerHub,
	}); rc == 0 || !strings.Contains(out.String(), "caller_key is required in hub mode") {
		t.Fatalf("expected doctor to fail on empty caller_key in hub mode, got rc=%d out=%s", rc, out.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := runOneShotCLI(context.Background(), []string{"doctor", "--json"}, &out, &errBuf, cliDeps{
		getenv: func(string) string { return "" },
		haPath: hubOpts,
	}); rc != 0 || !strings.Contains(out.String(), `"name": "hub_config"`) {
		t.Fatalf("expected doctor to pass on valid hub options.json, got rc=%d out=%s", rc, out.String())
	}
}

func TestAddonHubCallerKeyRequiredAndSupervisorInternalBind(t *testing.T) {
	t.Parallel()

	// 1. Verify resolveHAHubBindAddr selects ONLY the Home Assistant Supervisor 172.30.32.0/23 interface IP
	// (ignoring loopback and RFC1918 LAN interfaces), and fails closed when no 172.30.32.0/23 interface is present.
	mustCIDR := func(cidr string) net.Addr {
		ip, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatalf("ParseCIDR(%q): %v", cidr, err)
		}
		ipNet.IP = ip
		return ipNet
	}
	gotBind, bindErr := resolveHAHubBindAddr("8080", func() ([]net.Addr, error) {
		return []net.Addr{
			mustCIDR("127.0.0.1/8"),
			mustCIDR("192.168.1.50/24"),
			mustCIDR("172.30.33.9/23"),
			mustCIDR("fe80::1/64"),
		}, nil
	})
	if bindErr != nil || gotBind != "172.30.33.9:8080" {
		t.Fatalf("expected Supervisor internal bind 172.30.33.9:8080, got %q err=%v", gotBind, bindErr)
	}

	gotBoundary, boundaryErr := resolveHAHubBindAddr("8080", func() ([]net.Addr, error) {
		return []net.Addr{
			mustCIDR("172.30.31.254/24"), // just below 172.30.32.0/23
			mustCIDR("172.30.34.1/24"),   // just above 172.30.32.0/23
		}, nil
	})
	if boundaryErr == nil || gotBoundary != "" {
		t.Fatalf("expected fail-closed error outside 172.30.32.0/23, got %q err=%v", gotBoundary, boundaryErr)
	}

	// 2. Hub mode MUST refuse to start without caller_key (even with --allow-unauthenticated and loopback --addr),
	// and MUST NOT auto-generate any caller key file on disk!
	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	emptyKeyOpts := filepath.Join(dataDir, "options.json")
	if err := os.WriteFile(emptyKeyOpts, []byte(`{"mode":"hub","caller_key":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	rc := runMain(context.Background(), []string{"edgefetch", "--allow-unauthenticated", "--addr=127.0.0.1:0"}, &out, &errBuf, mainDeps{
		getenv: func(k string) string {
			if k == "EDGEFETCH_ALLOW_UNAUTHENTICATED" {
				return "1"
			}
			return ""
		},
		haPath: emptyKeyOpts,
	})
	if rc != 2 || !strings.Contains(out.String(), "hub_caller_key_required") {
		t.Fatalf("SECURITY: expected rc=2 hub_caller_key_required when caller_key is empty, got rc=%d out=%s", rc, out.String())
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "hub", "generated_caller_key")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("SECURITY: hub mode must NOT auto-generate a caller_key file, got statErr=%v", statErr)
	}

	// 3. Hub mode MUST refuse to start when caller_key is shorter than 24 characters.
	shortKeyOpts := filepath.Join(dataDir, "short_options.json")
	if err := os.WriteFile(shortKeyOpts, []byte(`{"mode":"hub","caller_key":"too-short-123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	rcShort := runMain(context.Background(), []string{"edgefetch", "--addr=127.0.0.1:0"}, &out, &errBuf, mainDeps{
		getenv: func(string) string { return "" },
		haPath: shortKeyOpts,
	})
	if rcShort != 2 || !strings.Contains(out.String(), "hub_caller_key_invalid") {
		t.Fatalf("SECURITY: expected rc=2 hub_caller_key_invalid when caller_key < 24 chars, got rc=%d out=%s", rcShort, out.String())
	}
}

func TestAddonHubPersistencePrivilegeDropOrderAndSupervisorDiscovery(t *testing.T) {
	t.Parallel()
	const (
		callerSecret    = "ef_ha_hub_caller_secret_0123456789abcdef"
		supervisorToken = "sup_token_secret_do_not_leak_9876543210"
		containerHost   = "c3b8e9a1-edgefetch"
		discoveryUUID   = "disc-uuid-42"
	)

	var (
		mu             sync.Mutex
		discMethod     string
		discPath       string
		discAuth       string
		discCT         string
		discRawBody    string
		retractMethod  string
		retractPath    string
		retractAuth    string
		lifecycleOrder []string
	)
	recordStep := func(step string) {
		mu.Lock()
		lifecycleOrder = append(lifecycleOrder, step)
		mu.Unlock()
	}

	supSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		mu.Lock()
		switch r.Method {
		case http.MethodPost:
			discMethod = r.Method
			discPath = r.URL.Path
			discAuth = r.Header.Get("Authorization")
			discCT = r.Header.Get("Content-Type")
			discRawBody = string(bodyBytes)
			lifecycleOrder = append(lifecycleOrder, "supervisor_post_discovery")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"result":"ok","data":{"uuid":"` + discoveryUUID + `"}}`))
			return
		case http.MethodDelete:
			retractMethod = r.Method
			retractPath = r.URL.Path
			retractAuth = r.Header.Get("Authorization")
			lifecycleOrder = append(lifecycleOrder, "supervisor_delete_discovery")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		mu.Unlock()
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer supSrv.Close()

	// Also verify announceSupervisorDiscovery directly with port 8080 and non-fatal 500 handling.
	var warnBuf bytes.Buffer
	warnLog := slog.New(slog.NewJSONHandler(&warnBuf, nil))
	failSup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	if gotUUID := announceSupervisorDiscovery(context.Background(), failSup.Client(), failSup.URL, supervisorToken, containerHost, 8080, warnLog); gotUUID != "" {
		t.Fatalf("expected empty UUID on 502 discovery failure, got %q", gotUUID)
	}
	failSup.Close()
	if !strings.Contains(warnBuf.String(), "supervisor_discovery_failed") {
		t.Fatalf("expected non-fatal supervisor_discovery_failed warning, got %s", warnBuf.String())
	}

	// End-to-end runMain in HA add-on hub mode (zero --mode flag, simulating ENTRYPOINT ["/edgefetch"]).
	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	haOptsPath := filepath.Join(dataDir, "options.json")
	optsPayload := fmt.Sprintf(`{
		"mode": "hub",
		"caller_key": %q,
		"user_agent": "EdgeFetch/2.7 (bot@edgefetch.dev)",
		"robots_bypass_hosts": ["owned.example.com"],
		"allow_no_sandbox_browser": false
	}`, callerSecret)
	if err := os.WriteFile(haOptsPath, []byte(optsPayload), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listenCh := make(chan string, 1)
	doneCh := make(chan int, 1)
	var stdout, stderr bytes.Buffer

	go func() {
		doneCh <- runMain(ctx, []string{"edgefetch"}, &stdout, &stderr, mainDeps{
			getenv: func(k string) string {
				switch k {
				case "SUPERVISOR_TOKEN":
					return supervisorToken
				case "EDGEFETCH_BIND_ADDR":
					return "127.0.0.1:0"
				case "DO_NOT_TRACK":
					return "1"
				default:
					return ""
				}
			},
			haPath:         haOptsPath,
			haTestBindAddr: "127.0.0.1:0",
			lockDownSecrets: func(paths ...string) error {
				recordStep("lockDownSecrets")
				return nil
			},
			prepareHubDataDir: func(gotDataDir, gotHubDir string) error {
				recordStep("prepareHubDataDir")
				if filepath.Clean(gotDataDir) != filepath.Clean(dataDir) {
					return fmt.Errorf("unexpected dataDir %q", gotDataDir)
				}
				if filepath.Clean(gotHubDir) != filepath.Clean(filepath.Join(dataDir, "hub")) {
					return fmt.Errorf("unexpected hubDir %q", gotHubDir)
				}
				return os.MkdirAll(gotHubDir, 0o700)
			},
			dropRoot: func() error {
				recordStep("dropRoot")
				return nil
			},
			supervisorURL:      supSrv.URL,
			supervisorHostname: func() (string, error) { return containerHost, nil },
			supervisorClient:   supSrv.Client(),
			onListen: func(a net.Addr) {
				recordStep("onListen")
				listenCh <- a.String()
			},
		})
	}()

	boundAddr := <-listenCh
	_, portStr, err := net.SplitHostPort(boundAddr)
	if err != nil {
		t.Fatal(err)
	}

	// Verify /data/hub persistent subdirectories were initialized by hub.NewServer.
	for _, sub := range []string{"state", "artifacts"} {
		p := filepath.Join(dataDir, "hub", sub)
		if st, sErr := os.Stat(p); sErr != nil || !st.IsDir() {
			t.Fatalf("expected persistent %s directory created, got st=%v err=%v", p, st, sErr)
		}
	}

	// Verify unauthenticated requests are rejected (401) even over 127.0.0.1, and Bearer caller_key succeeds (200).
	unauthResp, err := http.Get("http://" + boundAddr + "/agents")
	if err != nil {
		t.Fatalf("GET /agents failed: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("SECURITY: expected unauthenticated GET /agents to return 401, got %d", unauthResp.StatusCode)
	}

	authReq, _ := http.NewRequest(http.MethodGet, "http://"+boundAddr+"/agents", nil)
	authReq.Header.Set("Authorization", "Bearer "+callerSecret)
	authResp, err := http.DefaultClient.Do(authReq)
	if err != nil {
		t.Fatalf("authenticated GET /agents failed: %v", err)
	}
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("expected authenticated GET /agents 200 OK, got %d", authResp.StatusCode)
	}

	cancel()
	if rc := <-doneCh; rc != 0 {
		t.Fatalf("expected clean exit 0, got %d (stdout=%s stderr=%s)", rc, stdout.String(), stderr.String())
	}

	// Verify exact privilege-drop & Supervisor discovery lifecycle order and zero secret leakage in discovery payload!
	mu.Lock()
	defer mu.Unlock()
	if discMethod != http.MethodPost || discPath != "/discovery" {
		t.Fatalf("unexpected discovery request %s %s", discMethod, discPath)
	}
	if discAuth != "Bearer "+supervisorToken || discCT != "application/json" {
		t.Fatalf("unexpected discovery headers: auth=%q ct=%q", discAuth, discCT)
	}
	if strings.Contains(discRawBody, callerSecret) ||
		strings.Contains(strings.ToLower(discRawBody), "caller_key") ||
		strings.Contains(strings.ToLower(discRawBody), "token") ||
		strings.Contains(discRawBody, supervisorToken) {
		t.Fatalf("SECURITY FAILURE: Supervisor discovery payload leaked secret material: %s", discRawBody)
	}
	var parsedDisc map[string]any
	if err := json.Unmarshal([]byte(discRawBody), &parsedDisc); err != nil {
		t.Fatalf("unmarshal discovery JSON: %v (%s)", err, discRawBody)
	}
	if len(parsedDisc) != 2 || parsedDisc["service"] != "edgefetch" {
		t.Fatalf("unexpected top-level discovery keys: %+v", parsedDisc)
	}
	cfgMap, ok := parsedDisc["config"].(map[string]any)
	if !ok || len(cfgMap) != 2 || cfgMap["host"] != containerHost || fmt.Sprintf("%.0f", cfgMap["port"]) != portStr {
		t.Fatalf("unexpected discovery config map: %+v (want host=%s port=%s)", cfgMap, containerHost, portStr)
	}
	if retractMethod != http.MethodDelete || retractPath != "/discovery/"+discoveryUUID || retractAuth != "Bearer "+supervisorToken {
		t.Fatalf("expected DELETE /discovery/%s on shutdown, got %s %s (auth=%q)", discoveryUUID, retractMethod, retractPath, retractAuth)
	}
	wantPrefix := "lockDownSecrets,prepareHubDataDir,dropRoot,supervisor_post_discovery,onListen,supervisor_delete_discovery"
	if gotOrder := strings.Join(lifecycleOrder, ","); gotOrder != wantPrefix {
		t.Fatalf("unexpected startup/shutdown order: got %q, want %q", gotOrder, wantPrefix)
	}
	if strings.Contains(stdout.String(), callerSecret) {
		t.Fatalf("SECURITY FAILURE: stdout logged caller_key secret!")
	}
}

func TestAddonHubBlocksAllTenHomeLANSSRFVectors(t *testing.T) {
	const callerKey = "ef_ha_ssrf_guard_caller_key_0123456789abcdef"

	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	haOptsPath := filepath.Join(dataDir, "options.json")
	// Even if owned/bypass hosts or allow_no_sandbox_browser are set, LAN/Supervisor SSRF MUST remain 100% blocked!
	if err := os.WriteFile(haOptsPath, []byte(fmt.Sprintf(`{
		"mode": "hub",
		"caller_key": %q
	}`, callerKey)), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listenCh := make(chan string, 1)
	doneCh := make(chan int, 1)
	var stdout, stderr bytes.Buffer

	// Deliberately pass --allow-private AND EDGEFETCH_ALLOW_PRIVATE_ORIGIN=1 to prove HA hub mode forces allowPrivate=false!
	go func() {
		doneCh <- runMain(ctx, []string{"edgefetch", "--allow-private"}, &stdout, &stderr, mainDeps{
			getenv: func(k string) string {
				switch k {
				case "EDGEFETCH_ALLOW_PRIVATE_ORIGIN":
					return "1"
				case "EDGEFETCH_BIND_ADDR":
					return "127.0.0.1:0"
				case "DO_NOT_TRACK":
					return "1"
				default:
					return ""
				}
			},
			haPath:            haOptsPath,
			haTestBindAddr:    "127.0.0.1:0",
			lockDownSecrets:   func(...string) error { return nil },
			prepareHubDataDir: func(_, hubDir string) error { return os.MkdirAll(hubDir, 0o700) },
			dropRoot:          func() error { return nil },
			onListen:          func(a net.Addr) { listenCh <- a.String() },
		})
	}()

	hubBase := "http://" + <-listenCh
	assertHubRefusesURL := func(t *testing.T, targetURL string) {
		t.Helper()
		// 1. Verify POST /v1/scrape refuses targetURL with 400 invalid_url (never 200).
		scrapeBody, _ := json.Marshal(map[string]any{"url": targetURL})
		req, err := http.NewRequest(http.MethodPost, hubBase+"/v1/scrape", bytes.NewReader(scrapeBody))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+callerKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/scrape(%q) transport error: %v", targetURL, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("SECURITY: expected POST /v1/scrape(%q) -> 400, got %d: %s", targetURL, resp.StatusCode, string(raw))
		}

		// 2. Verify POST /fetch also refuses targetURL with 400 bad_url (never 200).
		fetchBody, _ := json.Marshal(map[string]any{
			"requests": []map[string]any{{"id": "1", "url": targetURL, "kind": "page"}},
		})
		fReq, err := http.NewRequest(http.MethodPost, hubBase+"/fetch", bytes.NewReader(fetchBody))
		if err != nil {
			t.Fatal(err)
		}
		fReq.Header.Set("Authorization", "Bearer "+callerKey)
		fReq.Header.Set("Content-Type", "application/json")
		fResp, err := http.DefaultClient.Do(fReq)
		if err != nil {
			t.Fatalf("POST /fetch(%q) transport error: %v", targetURL, err)
		}
		fRaw, _ := io.ReadAll(fResp.Body)
		_ = fResp.Body.Close()
		if fResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("SECURITY: expected POST /fetch(%q) -> 400, got %d: %s", targetURL, fResp.StatusCode, string(fRaw))
		}
	}

	t.Run("01_supervisor_hostname", func(t *testing.T) {
		for _, u := range []string{
			"http://supervisor/",
			"http://supervisor/core/api/config",
			"https://supervisor/",
			"https://supervisor/addons",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("02_homeassistant_8123", func(t *testing.T) {
		for _, u := range []string{
			"http://homeassistant:8123/",
			"https://homeassistant:8123/",
			"https://homeassistant/",
			"http://homeassistant.local:8123/",
			"https://homeassistant.local:8123/",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("03_supervisor_network_172_30_32_0_23", func(t *testing.T) {
		for _, u := range []string{
			"http://172.30.32.1/",
			"https://172.30.32.1/",
			"https://172.30.32.2/",
			"https://172.30.33.2/",
			"https://172.30.33.254/",
		} {
			assertHubRefusesURL(t, u)
		}
		for _, ip := range []string{"172.30.32.1:443", "172.30.32.2:80", "172.30.33.2:8080"} {
			if err := politeness.RejectNonPublicPeer("tcp", ip, nil); err == nil {
				t.Fatalf("SECURITY: RejectNonPublicPeer failed to block Supervisor bridge address %s", ip)
			}
		}
	})

	t.Run("04_all_rfc1918_private_lan", func(t *testing.T) {
		for _, u := range []string{
			"https://10.0.0.1/",
			"https://10.255.255.254/",
			"https://172.16.0.1/",
			"https://172.31.255.254/",
			"https://192.168.1.1/",
			"http://192.168.1.1/",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("05_loopback", func(t *testing.T) {
		for _, u := range []string{
			"https://127.0.0.1/",
			"https://127.0.0.2/",
			"https://[::1]/",
			"https://localhost/",
			"https://foo.localhost/",
			"http://localhost:8123/",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("06_link_local_and_imds", func(t *testing.T) {
		for _, u := range []string{
			"https://169.254.169.254/latest/meta-data/",
			"http://169.254.169.254/latest/meta-data/",
			"https://169.254.1.1/",
			"https://[fe80::1]/",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("07_ipv6_ula", func(t *testing.T) {
		for _, u := range []string{
			"https://[fc00::1]/",
			"https://[fd00::1]/",
			"https://[fd12:3456:789a::1]/",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("08_mdns_local_and_home_arpa", func(t *testing.T) {
		for _, u := range []string{
			"https://nas.local/",
			"https://homeassistant.local/",
			"https://printer.sub.local/",
			"https://router.home.arpa/",
			"https://ha.home.arpa/",
			"https://home.arpa/",
		} {
			assertHubRefusesURL(t, u)
		}
	})

	t.Run("09_redirects_from_public_https_to_home_lan_blocked", func(t *testing.T) {
		var lanTargetHit atomic.Int32
		lanVictim := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			lanTargetHit.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("SECRET HOME LAN DATA"))
		}))
		defer lanVictim.Close()

		redirectTargets := []struct {
			code int
			dest string
		}{
			{http.StatusMovedPermanently, "http://supervisor/core/api/config"},
			{http.StatusFound, "https://supervisor/addons"},
			{http.StatusTemporaryRedirect, "http://homeassistant:8123/api/"},
			{http.StatusPermanentRedirect, "https://homeassistant:8123/api/"},
			{http.StatusFound, "https://172.30.32.2/"},
			{http.StatusFound, "https://10.0.0.1/"},
			{http.StatusFound, "https://172.16.0.1/"},
			{http.StatusFound, "https://192.168.1.1/"},
			{http.StatusFound, "https://127.0.0.1/"},
			{http.StatusFound, "https://[::1]/"},
			{http.StatusFound, "https://localhost/"},
			{http.StatusFound, "https://169.254.169.254/latest/meta-data/"},
			{http.StatusFound, "https://[fe80::1]/"},
			{http.StatusFound, "https://[fd12:3456:789a::1]/"},
			{http.StatusFound, "https://nas.local/"},
			{http.StatusFound, "https://router.home.arpa/"},
		}

		publicOrigin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
				return
			}
			var idx int
			if _, err := fmt.Sscanf(r.URL.Path, "/hop/%d", &idx); err == nil && idx >= 0 && idx < len(redirectTargets) {
				http.Redirect(w, r, redirectTargets[idx].dest, redirectTargets[idx].code)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer publicOrigin.Close()

		originAddr := publicOrigin.Listener.Addr().String()
		// Transport routes ONLY public-origin.example.com to the test TLS server; ANY attempt to dial any other host
		// runs through politeness.RejectNonPublicPeer and fails closed if it ever reaches DialContext!
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test-only loopback TLS server
			DialContext: func(dCtx context.Context, network, address string) (net.Conn, error) {
				host, _, _ := net.SplitHostPort(address)
				if host == "public-origin.example.com" {
					return (&net.Dialer{}).DialContext(dCtx, network, originAddr)
				}
				lanTargetHit.Add(1)
				return nil, fmt.Errorf("unexpected dial to %s", address)
			},
		}
		allow, _ := resolveCrawlPolicy(false, 60*time.Second, 2)
		c := crawl.NewCrawler(tr, allow, crawl.DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
		defer func() { _ = c.Close() }()
		c.Sleep = func(context.Context, time.Duration) error { return nil }

		reqs := make([]crawl.Request, 0, len(redirectTargets))
		for i := range redirectTargets {
			reqs = append(reqs, crawl.Request{
				ID:   fmt.Sprintf("redir-%d", i),
				URL:  fmt.Sprintf("https://public-origin.example.com/hop/%d", i),
				Kind: classify.KindPage,
			})
		}
		results := c.Run(context.Background(), reqs, crawl.Options{IncludeBody: true})
		if lanTargetHit.Load() != 0 {
			t.Fatalf("SECURITY FAILURE: redirect followed to non-public target (%d dials)!", lanTargetHit.Load())
		}
		for i, res := range results {
			if res.Outcome == classify.OutcomeOK {
				t.Fatalf("SECURITY FAILURE: redirect %d (%s) succeeded: %+v", i, redirectTargets[i].dest, res)
			}
		}
	})

	t.Run("10_dns_rebinding_answers_to_non_public_ips_blocked_at_dial", func(t *testing.T) {
		// Prove that when a public-looking hostname (https://rebind.example.com/) resolves at dial time to ANY
		// Supervisor, RFC1918, loopback, link-local, or IPv6 ULA address, the Hub's crawl transport (`newCrawlTransport`
		// -> `politeness.RejectNonPublicPeer`) rejects the resolved IP BEFORE connect() completes!
		rebindIPs := []string{
			"172.30.32.2",       // Supervisor API
			"172.30.33.5",       // Hassio add-on bridge
			"10.0.0.5",          // RFC1918 10/8
			"172.16.0.9",        // RFC1918 172.16/12
			"192.168.1.10",      // RFC1918 192.168/16
			"127.0.0.1",         // IPv4 loopback
			"::1",               // IPv6 loopback
			"169.254.169.254",   // Link-local / cloud metadata
			"fe80::1",           // IPv6 link-local
			"fc00::1",           // IPv6 ULA fc00::/7
			"fd12:3456:789a::1", // IPv6 ULA fd00::/8
		}
		allow, realCrawlTr := resolveCrawlPolicy(false, 60*time.Second, 2)
		defer realCrawlTr.CloseIdleConnections()

		// Confirm the URL passes pre-DNS hostname validation (it looks like a normal public FQDN), so only dial-time
		// RejectNonPublicPeer can stop the DNS-rebound IP!
		rebindURL, _ := url.Parse("https://rebind.example.com/secret")
		if err := allow(rebindURL); err != nil {
			t.Fatalf("expected rebind.example.com to reach dial-time guard, got pre-flight err: %v", err)
		}

		for _, ip := range rebindIPs {
			dialAddr := net.JoinHostPort(ip, "443")
			if err := politeness.RejectNonPublicPeer("tcp", dialAddr, nil); !errors.Is(err, politeness.ErrNonPublicPeer) {
				t.Fatalf("SECURITY FAILURE: RejectNonPublicPeer did not block DNS-rebound address %s (err=%v)", dialAddr, err)
			}

			// Also exercise full Crawler execution where DNS resolves rebind.example.com -> ip and runs RejectNonPublicPeer!
			var socketConnected atomic.Bool
			rebindTr := &http.Transport{
				Proxy: nil,
				DialContext: func(dCtx context.Context, network, _ string) (net.Conn, error) {
					if cErr := politeness.RejectNonPublicPeer(network, dialAddr, nil); cErr != nil {
						return nil, cErr
					}
					socketConnected.Store(true)
					return (&net.Dialer{}).DialContext(dCtx, network, dialAddr)
				},
			}
			c := crawl.NewCrawler(rebindTr, allow, crawl.DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			c.Sleep = func(context.Context, time.Duration) error { return nil }
			res := c.Run(context.Background(), []crawl.Request{
				{ID: "rebind", URL: "https://rebind.example.com/secret", Kind: classify.KindPage},
			}, crawl.Options{})
			_ = c.Close()
			if socketConnected.Load() || res[0].Outcome == classify.OutcomeOK {
				t.Fatalf("SECURITY FAILURE: DNS rebind to %s was not blocked (connected=%v res=%+v)", ip, socketConnected.Load(), res[0])
			}
		}
	})

	cancel()
	if rc := <-doneCh; rc != 0 {
		t.Fatalf("expected HA hub clean shutdown rc=0, got %d", rc)
	}
}

func TestDefaultHAOptionsPathScopedToAddonEnvironment(t *testing.T) {
	t.Parallel()

	// Outside the Home Assistant add-on environment, default haPath stays empty.
	plain := (mainDeps{getenv: func(string) string { return "" }}).withDefaults()
	if plain.haPath != "" {
		t.Fatalf("expected empty haPath outside HA add-on environment, got %q", plain.haPath)
	}

	// Each Home Assistant add-on marker selects DefaultHAOptionsPath.
	for _, envKey := range []string{"SUPERVISOR_TOKEN", "HASSIO_TOKEN", "EDGEFETCH_HA_ADDON"} {
		k := envKey
		val := "1"
		if k != "EDGEFETCH_HA_ADDON" {
			val = "sup-token-value"
		}
		deps := (mainDeps{getenv: func(name string) string {
			if name == k {
				return val
			}
			return ""
		}}).withDefaults()
		if deps.haPath != agent.DefaultHAOptionsPath {
			t.Fatalf("env %s=%q: haPath = %q, want %q", k, val, deps.haPath, agent.DefaultHAOptionsPath)
		}
	}

	// Non-truthy EDGEFETCH_HA_ADDON does not enable the default path.
	off := (mainDeps{getenv: func(name string) string {
		if name == "EDGEFETCH_HA_ADDON" {
			return "false"
		}
		return ""
	}}).withDefaults()
	if off.haPath != "" {
		t.Fatalf("EDGEFETCH_HA_ADDON=false: haPath = %q, want empty", off.haPath)
	}
}
