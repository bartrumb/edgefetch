package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func TestAdminRobotsBypassSettingsAuthValidationPersistenceAndLiveEffect(t *testing.T) {
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	// Origin serves strict `Disallow: /` on `/robots.txt` for all hosts, an HTML doc on `/internal-guide`,
	// and a cross-host 302 redirect from `/redir-external` -> `https://thirdparty.example.com/internal-guide`.
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
		case "/llms.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/redir-external":
			http.Redirect(w, r, "https://thirdparty.example.com/internal-guide", http.StatusFound)
		case "/internal-guide":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><html><head><title>Internal Runbook</title></head><body><main><h1>Owned Staging Docs</h1><p>Bypassed robots cleanly for " + r.Host + ".</p></main></body></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()

	originAddr := origin.Listener.Addr().String()
	tlsCfg := origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.ServerName = "example.com"
	originTr := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, originAddr)
		},
	}

	// Mock GitHub OAuth server so we can verify non-owner `member` sessions are rejected (`403 forbidden_role`).
	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login/oauth/access_token" {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok_` + r.Form.Get("code") + `"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.Header.Get("Authorization"), "tok_member") {
			_, _ = w.Write([]byte(`{"id":888,"login":"member-dev"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":777,"login":"founder"}`))
	}))
	defer ghMock.Close()

	const (
		callerTok = "caller-robots-admin-token-0123456789ab"
		agentTok  = "agent-robots-shared-token-0123456789ab"
		sessKey   = "session-robots-secret-key-0123456789ab"
	)
	dataDir := t.TempDir()

	newHubInstance := func(t *testing.T) (*Server, *httptest.Server, *crawl.Crawler) {
		t.Helper()
		fc := crawl.NewCrawler(originTr, crawl.PublicHTTPS, crawl.DefaultUserAgent, silentLog)
		fc.Sleep = func(context.Context, time.Duration) error { return nil }
		h := NewServer(Config{
			DataDir:           dataDir,
			CallerToken:       callerTok,
			AgentToken:        agentTok,
			SessionSecret:     sessKey,
			RobotsBypassHosts: []string{"env-staging.example.com"},
			FallbackCrawler:   fc,
			Allow:             crawl.PublicHTTPS,
			Logger:            silentLog,
			GitHub: hubauth.GitHubConfig{
				ClientID:     "gh_cid",
				ClientSecret: "gh_csecret_1234567890",
				OwnerID:      "777",
				OwnerLogin:   "founder",
				SignupMode:   "open",
				TokenURL:     ghMock.URL + "/login/oauth/access_token",
				APIBaseURL:   ghMock.URL,
			},
			Getenv: func(k string) string {
				if k == "EDGEFETCH_DISABLE_UPDATE_CHECK" {
					return "1"
				}
				return ""
			},
		})
		srv := httptest.NewServer(h)
		return h, srv, fc
	}

	hubSrv, srv, fc := newHubInstance(t)
	defer func() {
		if srv != nil {
			srv.Close()
		}
		if hubSrv != nil {
			hubSrv.Close()
		}
		if fc != nil {
			fc.Close()
		}
	}()

	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// 1. Unauthenticated GET & PUT must return 401.
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		req, _ := http.NewRequest(method, srv.URL+"/admin/settings/robots-bypass", strings.NewReader(`{"hosts":["docs.owned-acme.test"]}`))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("unauth %s failed: %v", method, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d", method, res.StatusCode)
		}
	}

	// 2. Authenticate a GitHub `member` and verify owner-only RBAC (`403 forbidden_role`) + hidden UI card.
	ghStart, err := noRedir.Get(srv.URL + "/admin/auth/github")
	if err != nil || ghStart.StatusCode != http.StatusFound {
		t.Fatalf("GET /admin/auth/github failed: %v status=%v", err, ghStart)
	}
	_ = ghStart.Body.Close()
	stLoc, _ := url.Parse(ghStart.Header.Get("Location"))
	ghCookie := regexp.MustCompile(`ef_gh_oauth=([^;]+)`).FindStringSubmatch(ghStart.Header.Get("Set-Cookie"))[1]

	cbReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin/auth/github/callback?code=member&state="+url.QueryEscape(stLoc.Query().Get("state")), nil)
	cbReq.Header.Set("Cookie", "ef_gh_oauth="+ghCookie)
	cbRes, err := noRedir.Do(cbReq)
	if err != nil || cbRes.StatusCode != http.StatusFound {
		t.Fatalf("GitHub callback failed: %v status=%v", err, cbRes)
	}
	_ = cbRes.Body.Close()
	allCookies := strings.Join(cbRes.Header.Values("Set-Cookie"), "; ")
	memberCookieMatch := regexp.MustCompile(`(ef_(?:user|admin)_session=[^;]+)`).FindStringSubmatch(allCookies)
	if len(memberCookieMatch) < 2 {
		t.Fatalf("missing member session cookie in %q (Location=%q)", allCookies, cbRes.Header.Get("Location"))
	}
	memberCookie := memberCookieMatch[1]
	// Extract member CSRF from /admin HTML (`const CSRF = "..."`).
	memPageReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin", nil)
	memPageReq.Header.Set("Cookie", memberCookie)
	memPageRes, err := http.DefaultClient.Do(memPageReq)
	if err != nil || memPageRes.StatusCode != http.StatusOK {
		t.Fatalf("member GET /admin failed: %v status=%v", err, memPageRes)
	}
	memHTMLBytes, _ := io.ReadAll(memPageRes.Body)
	_ = memPageRes.Body.Close()
	memHTML := string(memHTMLBytes)
	if strings.Contains(memHTML, `id="robots-bypass-card"`) {
		t.Fatalf("member /admin HTML must not render owner-only robots-bypass-card")
	}
	memCSRFMatch := regexp.MustCompile(`CSRF\s*=\s*"([^"]+)"`).FindStringSubmatch(memHTML)
	if len(memCSRFMatch) < 2 {
		t.Fatalf("failed to extract CSRF token from member /admin HTML")
	}
	memCSRF := memCSRFMatch[1]

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		req, _ := http.NewRequest(method, srv.URL+"/admin/settings/robots-bypass", strings.NewReader(`{"hosts":["docs.owned-acme.test"]}`))
		req.Header.Set("Cookie", memberCookie)
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("X-CSRF-Token", memCSRF)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("member %s failed: %v", method, err)
		}
		var errBody map[string]any
		_ = json.NewDecoder(res.Body).Decode(&errBody)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusForbidden || errBody["error"] != "forbidden_role" {
			t.Fatalf("expected 403 forbidden_role for member %s, got status=%d body=%+v", method, res.StatusCode, errBody)
		}
	}

	// 3. Log in as Hub owner and verify Settings UI card + initial GET state.
	loginRes, err := noRedir.PostForm(srv.URL+"/admin/login", url.Values{"token": {callerTok}})
	if err != nil || loginRes.StatusCode != http.StatusFound {
		t.Fatalf("owner login failed: %v status=%v", err, loginRes)
	}
	_ = loginRes.Body.Close()
	ownerCookieVal := regexp.MustCompile(`ef_admin_session=([^;]+)`).FindStringSubmatch(loginRes.Header.Get("Set-Cookie"))[1]
	ownerCSRF := strings.Split(ownerCookieVal, ".")[2]
	ownerCookie := "ef_admin_session=" + ownerCookieVal

	ownerPageReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin", nil)
	ownerPageReq.Header.Set("Cookie", ownerCookie)
	ownerPageRes, err := http.DefaultClient.Do(ownerPageReq)
	if err != nil || ownerPageRes.StatusCode != http.StatusOK {
		t.Fatalf("owner GET /admin failed: %v status=%v", err, ownerPageRes)
	}
	ownerHTMLBytes, _ := io.ReadAll(ownerPageRes.Body)
	_ = ownerPageRes.Body.Close()
	ownerHTML := string(ownerHTMLBytes)
	for _, needle := range []string{
		`id="robots-bypass-card"`,
		`robots_bypass_hosts`,
		`Only for sites you own or have permission to crawl.`,
		`EdgeFetch does not check this.`,
		`internal hosts and shared-hosting domains`,
		`id="robots-bypass-input"`,
		`id="robots-bypass-save-btn"`,
	} {
		if !strings.Contains(ownerHTML, needle) {
			t.Fatalf("owner /admin HTML missing %q", needle)
		}
	}

	getSettings := func(baseURL, cookie string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/admin/settings/robots-bypass", nil)
		req.Header.Set("Cookie", cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("GET /admin/settings/robots-bypass failed: err=%v status=%v", err, res)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		return out
	}

	initView := getSettings(srv.URL, ownerCookie)
	if fmt.Sprint(initView["envHosts"]) != "[env-staging.example.com]" || fmt.Sprint(initView["adminHosts"]) != "[]" || fmt.Sprint(initView["effectiveHosts"]) != "[env-staging.example.com]" {
		t.Fatalf("unexpected initial settings view: %+v", initView)
	}

	// 4. Verify CSRF and Origin enforcement on PUT /admin/settings/robots-bypass.
	putRaw := func(baseURL, cookie, originHdr, csrfHdr, body string) (*http.Response, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/admin/settings/robots-bypass", strings.NewReader(body))
		req.Header.Set("Cookie", cookie)
		if originHdr != "" {
			req.Header.Set("Origin", originHdr)
		}
		if csrfHdr != "" {
			req.Header.Set("X-CSRF-Token", csrfHdr)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT /admin/settings/robots-bypass transport error: %v", err)
		}
		var parsed map[string]any
		_ = json.NewDecoder(res.Body).Decode(&parsed)
		_ = res.Body.Close()
		return res, parsed
	}

	if res, body := putRaw(srv.URL, ownerCookie, srv.URL, "", `{"hosts":["owned-acme.example.com"]}`); res.StatusCode != http.StatusForbidden || body["error"] != "invalid_csrf" {
		t.Fatalf("expected 403 invalid_csrf without X-CSRF-Token, got %d %+v", res.StatusCode, body)
	}
	if res, body := putRaw(srv.URL, ownerCookie, srv.URL, "wrong_csrf_token_value", `{"hosts":["owned-acme.example.com"]}`); res.StatusCode != http.StatusForbidden || body["error"] != "invalid_csrf" {
		t.Fatalf("expected 403 invalid_csrf with bad X-CSRF-Token, got %d %+v", res.StatusCode, body)
	}
	if res, body := putRaw(srv.URL, ownerCookie, "https://evil.attacker.example", ownerCSRF, `{"hosts":["owned-acme.example.com"]}`); res.StatusCode != http.StatusForbidden || body["error"] != "invalid_origin" {
		t.Fatalf("expected 403 invalid_origin with cross-site Origin, got %d %+v", res.StatusCode, body)
	}

	// 5. Verify strict host validation rejections (`400 Bad Request`).
	badPayloads := []string{
		`{"hosts":["docs.*.example.com"]}`,
		`{"hosts":["com"]}`,
		`{"hosts":["co.uk"]}`,
		`{"hosts":["github.io"]}`,
		`{"hosts":["project.github.io"]}`,
		`{"hosts":["myshopify.com"]}`,
		`{"hosts":["https://owned-acme.example.com"]}`,
		`{"hosts":["owned-acme.example.com/docs"]}`,
		`{"hosts":["owned-acme.example.com:8080"]}`,
		`{"hosts":["owned-acme.example.com?x=1"]}`,
		`{"hosts":[" owned-acme.example.com "]}`,
		`{"hosts":["owned acme.example.com"]}`,
		`{"hosts":["owned-acme.example.com."]}`,
		`{"hosts":["127.0.0.1"]}`,
		`{"hosts":["10.0.0.1"]}`,
		`{"hosts":["172.30.32.2"]}`,
		`{"hosts":["192.168.1.10"]}`,
		`{"hosts":["169.254.169.254"]}`,
		`{"hosts":["100.64.0.1"]}`,
		`{"hosts":["::1"]}`,
		`{"hosts":["[::1]"]}`,
		`{"hosts":["[fd00::1]"]}`,
		`{"hosts":["fe80::1"]}`,
		`{"hosts":["8.8.8.8"]}`,
		`{"hosts":["localhost"]}`,
		`{"hosts":["supervisor"]}`,
		`{"hosts":["homeassistant"]}`,
		`{"hosts":["hassio"]}`,
		`{"hosts":["nas.local"]}`,
		`{"hosts":["printer.home.arpa"]}`,
		`{"hosts":["router.lan"]}`,
		`{"hosts":["svc.internal"]}`,
		`{"hosts":["box.localdomain"]}`,
		`{"hosts":["ad.corp"]}`,
		`{"hosts":["hub.home"]}`,
		`{"hosts":["hidden.onion"]}`,
	}
	for _, payload := range badPayloads {
		res, body := putRaw(srv.URL, ownerCookie, srv.URL, ownerCSRF, payload)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for payload %s, got status=%d body=%+v", payload, res.StatusCode, body)
		}
	}
	var sixtyFive []string
	for i := range 65 {
		sixtyFive = append(sixtyFive, fmt.Sprintf("h%d.example.com", i))
	}
	overCapBytes, _ := json.Marshal(map[string]any{"hosts": sixtyFive})
	if res, body := putRaw(srv.URL, ownerCookie, srv.URL, ownerCSRF, string(overCapBytes)); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for >64 hosts, got status=%d body=%+v", res.StatusCode, body)
	}

	// 6. Verify live robots.txt enforcement BEFORE allowlisting `owned-acme.example.com`:
	// - `owned-acme.example.com` with `respectRobots: false` -> 400 `robots_required`.
	// - `env-staging.example.com` (from startup env) with `respectRobots: false` -> 200 OK!
	doScrape := func(baseURL, targetURL string, respectRobots bool) (int, map[string]any) {
		t.Helper()
		payloadBytes, _ := json.Marshal(map[string]any{
			"url":           targetURL,
			"respectRobots": respectRobots,
		})
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/scrape", strings.NewReader(string(payloadBytes)))
		req.Header.Set("Authorization", "Bearer "+callerTok)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/scrape failed: %v", err)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		return res.StatusCode, out
	}

	doRawFetch := func(baseURL, targetURL string, respectRobots bool) (int, map[string]any) {
		t.Helper()
		payloadBytes, _ := json.Marshal(map[string]any{
			"options":  map[string]any{"respectRobots": respectRobots},
			"requests": []map[string]any{{"id": "r1", "url": targetURL, "kind": "page"}},
		})
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/fetch", strings.NewReader(string(payloadBytes)))
		req.Header.Set("Authorization", "Bearer "+callerTok)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /fetch failed: %v", err)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		return res.StatusCode, out
	}

	if st, body := doScrape(srv.URL, "https://owned-acme.example.com/internal-guide", false); st != http.StatusBadRequest || body["error"] != "robots_required" {
		t.Fatalf("expected 400 robots_required before allowlist, got %d %+v", st, body)
	}
	if st, body := doRawFetch(srv.URL, "https://owned-acme.example.com/internal-guide", false); st != http.StatusBadRequest || body["error"] != "robots_required" {
		t.Fatalf("expected 400 robots_required on /fetch before allowlist, got %d %+v", st, body)
	}
	if st, body := doScrape(srv.URL, "https://env-staging.example.com/internal-guide", false); st != http.StatusOK || !strings.Contains(fmt.Sprint(body["markdown"]), "Owned Staging Docs") {
		t.Fatalf("expected startup env allowlist host to succeed immediately, got %d %+v", st, body)
	}

	// 7. Update Admin Console `robots_bypass_hosts` and verify immediate live effect on FallbackCrawler!
	putRes, putBody := putRaw(srv.URL, ownerCookie, srv.URL, ownerCSRF, `{"hosts":["Owned-Acme.Example.COM"]}`)
	if putRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid PUT, got %d %+v", putRes.StatusCode, putBody)
	}
	if fmt.Sprint(putBody["adminHosts"]) != "[owned-acme.example.com]" || fmt.Sprint(putBody["effectiveHosts"]) != "[env-staging.example.com owned-acme.example.com]" {
		t.Fatalf("unexpected merged hosts after PUT: %+v", putBody)
	}

	if st, body := doScrape(srv.URL, "https://owned-acme.example.com/internal-guide", false); st != http.StatusOK || body["via"] != "local-hub" || !strings.Contains(fmt.Sprint(body["markdown"]), "owned-acme.example.com") {
		t.Fatalf("expected live FallbackCrawler bypass after PUT, got %d %+v", st, body)
	}
	// Non-allowlisted host MUST still fail with 400 `robots_required`.
	if st, body := doScrape(srv.URL, "https://thirdparty.example.com/internal-guide", false); st != http.StatusBadRequest || body["error"] != "robots_required" {
		t.Fatalf("expected 400 robots_required on non-allowlisted host, got %d %+v", st, body)
	}

	// 8. Connect a WebSocket Go worker node (WITHOUT local RobotsBypassHosts) and verify Hub-dispatched bypass
	// succeeds on `owned-acme.example.com` while blocking a cross-host redirect to `thirdparty.example.com`!
	agentCrawler := crawl.NewCrawler(originTr, crawl.PublicHTTPS, crawl.DefaultUserAgent, silentLog)
	agentCrawler.Sleep = func(context.Context, time.Duration) error { return nil }
	defer agentCrawler.Close()

	agentCfg, err := agent.LoadConfigFrom("", func(k string) string {
		switch k {
		case "EDGEFETCH_ALLOW_INSECURE_HUB":
			return "1"
		case "EDGEFETCH_HUB_URL":
			return srv.URL
		case "EDGEFETCH_AGENT_TOKEN":
			return agentTok
		case "EDGEFETCH_SITE_ID":
			return "robots-node-1"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("agent.LoadConfigFrom: %v", err)
	}
	var connected atomic.Bool
	agentCtx, cancelAgent := context.WithCancel(context.Background())
	defer cancelAgent()
	go func() {
		_ = agent.Run(agentCtx, agentCfg, agentCrawler, crawl.PublicHTTPS, http.DefaultTransport, silentLog, agent.RuntimeOpts{
			PingInterval: 2 * time.Second,
			ReadWatchdog: 5 * time.Second,
			OnConnected:  func() { connected.Store(true) },
		})
	}()
	deadline := time.Now().Add(4 * time.Second)
	for !connected.Load() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !connected.Load() {
		t.Fatalf("worker node failed to connect within 4s")
	}

	if st, body := doScrape(srv.URL, "https://owned-acme.example.com/internal-guide", false); st != http.StatusOK || body["via"] != "agent:robots-node-1" || !strings.Contains(fmt.Sprint(body["markdown"]), "Owned Staging Docs") {
		t.Fatalf("expected connected worker node to honor Hub-dispatched robotsBypassHosts, got %d %+v", st, body)
	}

	// Redirect from allowlisted `owned-acme.example.com/redir-external` -> non-allowlisted `thirdparty.example.com` MUST still enforce robots.txt!
	redirSt, redirBody := doRawFetch(srv.URL, "https://owned-acme.example.com/redir-external", false)
	if redirSt != http.StatusOK {
		t.Fatalf("expected 200 envelope on /fetch redirect test, got %d %+v", redirSt, redirBody)
	}
	results, _ := redirBody["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("expected 1 result item, got %+v", redirBody)
	}
	firstItem, _ := results[0].(map[string]any)
	if firstItem["outcome"] != "skip" || !strings.Contains(fmt.Sprint(firstItem["problem"]), "robots.txt disallowed") {
		t.Fatalf("expected cross-host redirect to non-allowlisted host to be blocked by robots.txt, got %+v", firstItem)
	}

	// 8b. Bare "*" is rejected (explicit hosts or *.domain entries are required).
	putWildRes, putWildBody := putRaw(srv.URL, ownerCookie, srv.URL, ownerCSRF, `{"hosts":["*"]}`)
	if putWildRes.StatusCode != http.StatusBadRequest || fmt.Sprint(putWildBody["error"]) != "wildcard_not_allowed" {
		t.Fatalf("expected 400 wildcard_not_allowed on PUT [*], got %d %+v", putWildRes.StatusCode, putWildBody)
	}
	// Restore owned-acme.example.com before testing persistence across restart.
	if restoreRes, restoreBody := putRaw(srv.URL, ownerCookie, srv.URL, ownerCSRF, `{"hosts":["Owned-Acme.Example.COM"]}`); restoreRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 restoring owned-acme.example.com, got %d %+v", restoreRes.StatusCode, restoreBody)
	}
	// Ephemeral bypass must still emit a host-only robots_bypass_used event without persisting URL history.
	ephPayload := `{"options":{"respectRobots":false,"ephemeral":true},"requests":[{"id":"r-eph","url":"https://owned-acme.example.com/ephemeral-check","kind":"page"}]}`
	ephReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/fetch", strings.NewReader(ephPayload))
	ephReq.Header.Set("Authorization", "Bearer "+callerTok)
	ephReq.Header.Set("Content-Type", "application/json")
	ephRes, err := http.DefaultClient.Do(ephReq)
	if err != nil {
		t.Fatalf("ephemeral bypass request failed: %v", err)
	}
	_ = ephRes.Body.Close()
	if ephRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on ephemeral bypass check, got %d", ephRes.StatusCode)
	}
	foundEphBypass := false
	for _, ev := range hubSrv.store.ListPortalEvents(200, 200) {
		if ev["event"] == "robots_bypass_used" {
			summary := fmt.Sprint(ev["summary"])
			if strings.Contains(summary, "ephemeral-check") {
				t.Fatalf("robots_bypass_used must be host-only, got summary %q", summary)
			}
			foundEphBypass = true
		}
	}
	if !foundEphBypass {
		t.Fatal("expected robots_bypass_used event after bypass call")
	}
	cancelAgent()

	// 9. Restart Go Hub against the same `DataDir` and verify `adminHosts` persisted across restart!
	srv.Close()
	hubSrv.Close()
	fc.Close()
	srv, hubSrv, fc = nil, nil, nil

	hubSrv2, srv2, fc2 := newHubInstance(t)
	defer srv2.Close()
	defer hubSrv2.Close()
	defer fc2.Close()

	loginRes2, err := noRedir.PostForm(srv2.URL+"/admin/login", url.Values{"token": {callerTok}})
	if err != nil || loginRes2.StatusCode != http.StatusFound {
		t.Fatalf("restarted hub owner login failed: %v status=%v", err, loginRes2)
	}
	_ = loginRes2.Body.Close()
	ownerCookieVal2 := regexp.MustCompile(`ef_admin_session=([^;]+)`).FindStringSubmatch(loginRes2.Header.Get("Set-Cookie"))[1]
	ownerCSRF2 := strings.Split(ownerCookieVal2, ".")[2]
	ownerCookie2 := "ef_admin_session=" + ownerCookieVal2

	restartedView := getSettings(srv2.URL, ownerCookie2)
	if fmt.Sprint(restartedView["adminHosts"]) != "[owned-acme.example.com]" || fmt.Sprint(restartedView["effectiveHosts"]) != "[env-staging.example.com owned-acme.example.com]" {
		t.Fatalf("expected persisted settings after Hub restart, got %+v", restartedView)
	}
	if st, body := doScrape(srv2.URL, "https://owned-acme.example.com/internal-guide", false); st != http.StatusOK || !strings.Contains(fmt.Sprint(body["markdown"]), "Owned Staging Docs") {
		t.Fatalf("expected persisted robots_bypass_hosts to be active immediately after restart, got %d %+v", st, body)
	}

	// 10. Clear dynamic `adminHosts` (`[]`) -> `owned-acme.example.com` is immediately blocked again while `env-staging.example.com` stays active!
	clearRes, clearBody := putRaw(srv2.URL, ownerCookie2, srv2.URL, ownerCSRF2, `{"hosts":[]}`)
	if clearRes.StatusCode != http.StatusOK || fmt.Sprint(clearBody["adminHosts"]) != "[]" || fmt.Sprint(clearBody["effectiveHosts"]) != "[env-staging.example.com]" {
		t.Fatalf("expected clean clear of adminHosts preserving envHosts, got %d %+v", clearRes.StatusCode, clearBody)
	}
	if st, body := doScrape(srv2.URL, "https://owned-acme.example.com/internal-guide", false); st != http.StatusBadRequest || body["error"] != "robots_required" {
		t.Fatalf("expected 400 robots_required immediately after clearing adminHosts, got %d %+v", st, body)
	}
	if st, body := doScrape(srv2.URL, "https://env-staging.example.com/internal-guide", false); st != http.StatusOK {
		t.Fatalf("expected immutable envHosts to remain active after clearing adminHosts, got %d %+v", st, body)
	}

	// 11. Even when a Hub has permissive `Allow`, `robots_bypass_hosts` is strictly for external public domains
	// and NEVER accepts IP literals, localhost, supervisor, homeassistant, or .local/.home.arpa hosts.
	privHub := NewServer(Config{
		DataDir:       t.TempDir(),
		CallerToken:   callerTok,
		SessionSecret: sessKey,
		Allow:         func(*url.URL) error { return nil },
		Logger:        silentLog,
		Getenv: func(k string) string {
			if k == "EDGEFETCH_DISABLE_UPDATE_CHECK" {
				return "1"
			}
			return ""
		},
	})
	defer privHub.Close()
	privSrv := httptest.NewServer(privHub)
	defer privSrv.Close()

	privLogin, err := noRedir.PostForm(privSrv.URL+"/admin/login", url.Values{"token": {callerTok}})
	if err != nil || privLogin.StatusCode != http.StatusFound {
		t.Fatalf("private hub login failed: %v status=%v", err, privLogin)
	}
	_ = privLogin.Body.Close()
	privCookieVal := regexp.MustCompile(`ef_admin_session=([^;]+)`).FindStringSubmatch(privLogin.Header.Get("Set-Cookie"))[1]
	privCSRF := strings.Split(privCookieVal, ".")[2]
	privCookie := "ef_admin_session=" + privCookieVal

	for _, disallowed := range []string{
		"localhost",
		"supervisor",
		"homeassistant",
		"127.0.0.1",
		"192.168.1.10",
		"172.30.32.2",
		"nas.local",
		"printer.home.arpa",
		"[fd00::1]",
		"8.8.8.8",
	} {
		payload, _ := json.Marshal(map[string]any{"hosts": []string{disallowed}})
		if res, body := putRaw(privSrv.URL, privCookie, privSrv.URL, privCSRF, string(payload)); res.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %q even on permissive-Allow Hub, got %d %+v", disallowed, res.StatusCode, body)
		}
	}
}

func TestAdminRobotsBypassNeverWeakensSSRFOrDNSRebinding(t *testing.T) {
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	// Stand up a real local loopback TCP listener to prove ZERO TCP handshakes reach internal/loopback targets.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen loopback: %v", err)
	}
	defer ln.Close()
	_, loopbackPort, _ := net.SplitHostPort(ln.Addr().String())
	var acceptedTCPConns atomic.Int32
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			acceptedTCPConns.Add(1)
			_ = c.Close()
		}
	}()

	// Mock external HTTPS origin that 302-redirects `/redir?to=...` to caller-specified target URLs.
	redirectOrigin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
			return
		}
		if r.URL.Path == "/redir" {
			http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer redirectOrigin.Close()
	redirectOriginAddr := redirectOrigin.Listener.Addr().String()

	var (
		dnsMu      sync.Mutex
		resolvedIP string
	)
	setRebindIP := func(ip string) {
		dnsMu.Lock()
		resolvedIP = ip
		dnsMu.Unlock()
	}

	ssrfDialer := &net.Dialer{Timeout: 2 * time.Second, Control: politeness.RejectNonPublicPeer}
	ssrfTransport := &http.Transport{
		TLSClientConfig: redirectOrigin.Client().Transport.(*http.Transport).TLSClientConfig,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dnsMu.Lock()
			ip := resolvedIP
			dnsMu.Unlock()
			if ip == "PUBLIC_MOCK_ORIGIN" {
				// Route mock public origin after verifying a real public peer IP passes RejectNonPublicPeer.
				if err := politeness.CheckPublicPeerAddress("93.184.216.34:443"); err != nil {
					return nil, err
				}
				return (&net.Dialer{}).DialContext(ctx, network, redirectOriginAddr)
			}
			if ip == "127.0.0.1" {
				// Attempt a REAL OS socket dial against our live loopback listener guarded by RejectNonPublicPeer!
				return ssrfDialer.DialContext(ctx, "tcp", "127.0.0.1:"+loopbackPort)
			}
			// Simulate DNS resolution of `rebind.example.com` to private/Supervisor/metadata/IPv6 loopback address:
			// run the exact `RejectNonPublicPeer` Control check before any socket connect() can occur!
			targetAddr := net.JoinHostPort(ip, "443")
			if err := politeness.RejectNonPublicPeer("tcp", targetAddr, nil); err != nil {
				return nil, err
			}
			return ssrfDialer.DialContext(ctx, "tcp", "127.0.0.1:"+loopbackPort)
		},
	}

	fc := crawl.NewCrawler(ssrfTransport, crawl.PublicHTTPS, crawl.DefaultUserAgent, silentLog)
	fc.Sleep = func(context.Context, time.Duration) error { return nil }
	defer fc.Close()

	const (
		callerTok = "caller-ssrf-defense-token-0123456789ab"
		sessKey   = "session-ssrf-defense-key-0123456789abc"
	)
	h := NewServer(Config{
		DataDir:         t.TempDir(),
		CallerToken:     callerTok,
		SessionSecret:   sessKey,
		FallbackCrawler: fc,
		Allow:           crawl.PublicHTTPS,
		Logger:          silentLog,
		Getenv: func(k string) string {
			if k == "EDGEFETCH_DISABLE_UPDATE_CHECK" {
				return "1"
			}
			return ""
		},
	})
	defer h.Close()
	srv := httptest.NewServer(h)
	defer srv.Close()

	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loginRes, err := noRedir.PostForm(srv.URL+"/admin/login", url.Values{"token": {callerTok}})
	if err != nil || loginRes.StatusCode != http.StatusFound {
		t.Fatalf("owner login failed: %v status=%v", err, loginRes)
	}
	_ = loginRes.Body.Close()
	cookieVal := regexp.MustCompile(`ef_admin_session=([^;]+)`).FindStringSubmatch(loginRes.Header.Get("Set-Cookie"))[1]
	csrf := strings.Split(cookieVal, ".")[2]

	// Allowlist external hostname `rebind.example.com` via Admin Console (`200 OK`).
	putReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/admin/settings/robots-bypass", strings.NewReader(`{"hosts":["rebind.example.com"]}`))
	putReq.Header.Set("Cookie", "ef_admin_session="+cookieVal)
	putReq.Header.Set("Origin", srv.URL)
	putReq.Header.Set("X-CSRF-Token", csrf)
	putReq.Header.Set("Content-Type", "application/json")
	putRes, err := http.DefaultClient.Do(putReq)
	if err != nil || putRes.StatusCode != http.StatusOK {
		t.Fatalf("PUT rebind.example.com failed: err=%v status=%v", err, putRes)
	}
	_ = putRes.Body.Close()

	// Part A: DNS resolution of allowlisted `rebind.example.com` to 127.0.0.1, 192.168.1.1, 172.30.32.2 (supervisor),
	// 169.254.169.254, or ::1 is STILL hard-blocked by RejectNonPublicPeer BEFORE any TCP handshake!
	for _, rebindTargetIP := range []string{
		"127.0.0.1",
		"192.168.1.1",
		"172.30.32.2",
		"169.254.169.254",
		"::1",
	} {
		setRebindIP(rebindTargetIP)
		fc.Close() // Clear idle keep-alive sockets between sub-checks without losing allowlist.
		reqBody := `{"options":{"respectRobots":false},"requests":[{"id":"r1","url":"https://rebind.example.com/secret","kind":"page"}]}`
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/fetch", strings.NewReader(reqBody))
		req.Header.Set("Authorization", "Bearer "+callerTok)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /fetch rebind %s transport error: %v", rebindTargetIP, err)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		results, _ := out["results"].([]any)
		if len(results) != 1 {
			t.Fatalf("expected 1 result for %s, got %+v", rebindTargetIP, out)
		}
		item, _ := results[0].(map[string]any)
		if item["outcome"] == "ok" || !strings.Contains(fmt.Sprint(item["problem"]), "non-public") {
			t.Fatalf("SECURITY: expected dial-time SSRF refusal for allowlisted rebind.example.com -> %s, got %+v", rebindTargetIP, item)
		}
	}

	// Part B: 302 Redirects from allowlisted `rebind.example.com` (with `respectRobots: false`) to private IPs or
	// internal hosts (`supervisor`, `localhost`, `.local`, `.home.arpa`) are STILL hard-blocked by SSRF checks!
	setRebindIP("PUBLIC_MOCK_ORIGIN")
	for _, evilRedirect := range []string{
		"https://127.0.0.1/secret",
		"https://192.168.1.1/admin",
		"https://172.30.32.2/core/api",
		"https://169.254.169.254/latest/meta-data/",
		"https://[::1]/secret",
		"https://supervisor/core/api",
		"https://nas.local/share",
		"https://printer.home.arpa/ipp",
	} {
		u := "https://rebind.example.com/redir?to=" + url.QueryEscape(evilRedirect)
		reqBody, _ := json.Marshal(map[string]any{
			"options":  map[string]any{"respectRobots": false},
			"requests": []map[string]any{{"id": "r1", "url": u, "kind": "page"}},
		})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/fetch", strings.NewReader(string(reqBody)))
		req.Header.Set("Authorization", "Bearer "+callerTok)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /fetch redirect %s error: %v", evilRedirect, err)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		results, _ := out["results"].([]any)
		if len(results) != 1 {
			t.Fatalf("expected 1 result for redirect %s, got %+v", evilRedirect, out)
		}
		item, _ := results[0].(map[string]any)
		if item["outcome"] == "ok" {
			t.Fatalf("SECURITY: expected SSRF redirect block for %s, got %+v", evilRedirect, item)
		}
	}

	if got := acceptedTCPConns.Load(); got != 0 {
		t.Fatalf("SECURITY: expected 0 accepted loopback TCP connections, got %d", got)
	}
}

func TestRobotsBypassTraceMCPCacheIsolationAndOtelEndToEnd(t *testing.T) {
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	var otlpMu sync.Mutex
	var otlpPayloads []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		otlpMu.Lock()
		otlpPayloads = append(otlpPayloads, string(b))
		otlpMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
		case "/llms.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/redir-owned":
			http.Redirect(w, r, "https://docs.owned-acme.example.com/internal-guide", http.StatusFound)
		case "/internal-guide":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><html><head><title>Trace Runbook</title></head><body><main><h1>Bypass Trace Verified</h1><p>Served from " + r.Host + ".</p></main></body></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()

	originAddr := origin.Listener.Addr().String()
	tlsCfg := origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.ServerName = "example.com"
	originTr := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, originAddr)
		},
	}

	fc := crawl.NewCrawler(originTr, crawl.PublicHTTPS, crawl.DefaultUserAgent, silentLog)
	fc.Sleep = func(context.Context, time.Duration) error { return nil }
	defer fc.Close()

	const (
		callerTok = "caller-trace-robots-token-0123456789ab"
		sessKey   = "session-trace-robots-key-0123456789abc"
	)
	exp := otel.NewExporterFromEnv(func(k string) string {
		switch k {
		case "OTEL_EXPORTER_OTLP_ENDPOINT":
			return collector.URL
		case "OTEL_SERVICE_NAME":
			return "edgefetch-hub-trace-test"
		default:
			return ""
		}
	}, "edgefetch-hub", "2.8.43", collector.Client().Transport)
	if exp == nil {
		t.Fatal("expected non-nil OTel exporter")
	}
	h := NewServer(Config{
		DataDir:           t.TempDir(),
		CallerToken:       callerTok,
		SessionSecret:     sessKey,
		RobotsBypassHosts: []string{"owned-acme.example.com"},
		FallbackCrawler:   fc,
		OtelExporter:      exp,
		Allow:             crawl.PublicHTTPS,
		Logger:            silentLog,
		Getenv: func(k string) string {
			if k == "EDGEFETCH_DISABLE_UPDATE_CHECK" {
				return "1"
			}
			return ""
		},
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	postJSON := func(path, traceID string, payload any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+callerTok)
		req.Header.Set("Content-Type", "application/json")
		if traceID != "" {
			req.Header.Set("traceparent", "00-"+traceID+"-1111111111111111-01")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s failed: %v", path, err)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		return res.StatusCode, out
	}

	assertHasBypassStep := func(rawTrace any, wantHost string, wantHop float64) {
		t.Helper()
		arr, ok := rawTrace.([]any)
		if !ok || len(arr) == 0 {
			t.Fatalf("expected non-empty trace array for host %s, got %#v", wantHost, rawTrace)
		}
		for _, entry := range arr {
			m, _ := entry.(map[string]any)
			hopVal, _ := m["hop"].(float64)
			if m["step"] == "robots_bypass" && m["outcome"] == "robots_bypassed" && m["host"] == wantHost && m["source"] == "robots_bypass_hosts" && hopVal == wantHop {
				return
			}
		}
		t.Fatalf("trace %#v missing robots_bypass step for host=%s hop=%v", arr, wantHost, wantHop)
	}

	// 1. /v1/scrape with respectRobots: false across allowlisted redirect records BOTH hops in response trace!
	stRedir, scrapeRedir := postJSON("/v1/scrape", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", map[string]any{
		"url":           "https://owned-acme.example.com/redir-owned",
		"respectRobots": false,
	})
	if stRedir != http.StatusOK || !strings.Contains(fmt.Sprint(scrapeRedir["markdown"]), "Bypass Trace Verified") {
		t.Fatalf("expected 200 on allowlisted redirect scrape, got %d %+v", stRedir, scrapeRedir)
	}
	assertHasBypassStep(scrapeRedir["trace"], "owned-acme.example.com", 0)
	assertHasBypassStep(scrapeRedir["trace"], "docs.owned-acme.example.com", 1)

	// 2. /v1/scrape with respectRobots: false on direct URL succeeds & records trace, while an immediate
	// follow-up with respectRobots: true on the SAME URL is NOT served from cache, checks robots.txt, and has NO robots_bypass trace!
	stDirect, scrapeDirect := postJSON("/v1/scrape", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", map[string]any{
		"url":           "https://owned-acme.example.com/internal-guide",
		"respectRobots": false,
	})
	if stDirect != http.StatusOK {
		t.Fatalf("expected 200 on direct bypass scrape, got %d %+v", stDirect, scrapeDirect)
	}
	assertHasBypassStep(scrapeDirect["trace"], "owned-acme.example.com", 0)

	stRespect, scrapeRespect := postJSON("/v1/scrape", "cccccccccccccccccccccccccccccccc", map[string]any{
		"url":           "https://owned-acme.example.com/internal-guide",
		"respectRobots": true,
	})
	if stRespect == http.StatusOK {
		t.Fatalf("SECURITY: respectRobots=true must NOT hit shared cache or bypass Disallow:/, got 200 %+v", scrapeRespect)
	}
	if scrapeRespect["trace"] != nil {
		t.Fatalf("expected nil trace when respectRobots=true, got %#v", scrapeRespect["trace"])
	}

	// 3. /fetch with respectRobots: false records trace on both results[0].trace and top-level trace; respectRobots: true does not.
	stFetch, fetchOut := postJSON("/fetch", "dddddddddddddddddddddddddddddddd", map[string]any{
		"options":  map[string]any{"respectRobots": false},
		"requests": []map[string]any{{"id": "f1", "url": "https://owned-acme.example.com/redir-owned", "kind": "page"}},
	})
	if stFetch != http.StatusOK {
		t.Fatalf("expected 200 on /fetch bypass, got %d %+v", stFetch, fetchOut)
	}
	assertHasBypassStep(fetchOut["trace"], "owned-acme.example.com", 0)
	assertHasBypassStep(fetchOut["trace"], "docs.owned-acme.example.com", 1)
	resItems, _ := fetchOut["results"].([]any)
	firstRes, _ := resItems[0].(map[string]any)
	assertHasBypassStep(firstRes["trace"], "owned-acme.example.com", 0)
	assertHasBypassStep(firstRes["trace"], "docs.owned-acme.example.com", 1)

	// 4. MCP tools/call (`scrape` and `fetch_url`) with respectRobots: false return trace in MCP text JSON!
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"scrape", map[string]any{"url": "https://owned-acme.example.com/internal-guide", "respectRobots": false}},
		{"fetch_url", map[string]any{"url": "https://owned-acme.example.com/internal-guide", "kind": "page", "respectRobots": false}},
	} {
		mcpSt, mcpEnv := postJSON("/mcp", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": tc.tool, "arguments": tc.args},
		})
		if mcpSt != http.StatusOK {
			t.Fatalf("MCP %s returned HTTP %d: %+v", tc.tool, mcpSt, mcpEnv)
		}
		resultObj, _ := mcpEnv["result"].(map[string]any)
		if resultObj["isError"] == true {
			t.Fatalf("MCP %s unexpectedly returned isError=true: %+v", tc.tool, resultObj)
		}
		contentArr, _ := resultObj["content"].([]any)
		firstContent, _ := contentArr[0].(map[string]any)
		var parsedTool map[string]any
		if err := json.Unmarshal([]byte(fmt.Sprint(firstContent["text"])), &parsedTool); err != nil {
			t.Fatalf("MCP %s text was not JSON: %v (%v)", tc.tool, err, firstContent["text"])
		}
		assertHasBypassStep(parsedTool["trace"], "owned-acme.example.com", 0)
	}

	// Flush OTel exporter and verify OTLP spans!
	h.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	exp.Shutdown(shutdownCtx)
	otlpMu.Lock()
	allOTLP := strings.Join(otlpPayloads, "\n")
	otlpMu.Unlock()
	if !strings.Contains(allOTLP, `"edgefetch.robots.bypassed"`) || !strings.Contains(allOTLP, `"owned-acme.example.com,docs.owned-acme.example.com"`) {
		t.Fatalf("expected OTLP spans to record edgefetch.robots.bypassed and bypassed hosts, got: %s", allOTLP)
	}
}
