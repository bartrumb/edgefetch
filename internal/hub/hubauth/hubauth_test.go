package hubauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func pkcePair(verifier string) (string, string) {
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func newTestServer(t *testing.T, cfg Config) (*Manager, *httptest.Server) {
	t.Helper()
	if cfg.CallerToken == "" && cfg.McpToken == "" && cfg.GitHub.ClientID == "" {
		cfg.CallerToken = "ef_caller_secret_token_for_tests_12345"
	}
	mgr, err := NewManager(cfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		orig, ok := ResolveRequestPublicOrigin(r, cfg.PublicOrigin, srv.URL, cfg.TrustProxy)
		if !ok {
			http.Error(w, "bad host", http.StatusBadRequest)
			return
		}
		rootTC := otel.ExtractOrNew(r.Header)
		r = r.WithContext(WithOrigin(otel.WithTraceContext(r.Context(), rootTC), orig))
		if mgr.HandleOAuthOrWellKnown(w, r, orig) || mgr.HandleAdmin(w, r, orig) {
			return
		}
		switch r.URL.Path {
		case "/mcp":
			wantScope := "crawl:read"
			if r.URL.Query().Get("op") == "scrape" {
				wantScope = "crawl:fetch"
			}
			dec := mgr.AuthorizeCaller(r, wantScope, true, false)
			if !dec.Allowed {
				if dec.WWWAuthenticate != "" {
					w.Header().Set("WWW-Authenticate", dec.WWWAuthenticate)
				}
				w.WriteHeader(dec.Status)
				return
			}
			writeJSONResp(w, false, http.StatusOK, map[string]any{"ok": true, "principal": dec.Principal})
		case "/agents":
			dec := mgr.AuthorizeCaller(r, "crawl:read", false, true)
			if !dec.Allowed {
				w.WriteHeader(dec.Status)
				return
			}
			writeJSONResp(w, false, http.StatusOK, map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return mgr, srv
}

func runPKCEFlow(t *testing.T, baseURL, callerToken, scopes string) (clientID, redirectURI, code, verifier string, tokResp map[string]any) {
	t.Helper()
	redirectURI = "http://127.0.0.1:19999/cb"
	regBody, _ := json.Marshal(map[string]any{"client_name": "audit-client", "redirect_uris": []string{redirectURI}})
	res, err := http.Post(baseURL+"/oauth/register", "application/json", bytes.NewReader(regBody))
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("register status=%v err=%v", res, err)
	}
	var reg map[string]any
	_ = json.NewDecoder(res.Body).Decode(&reg)
	_ = res.Body.Close()
	clientID, _ = reg["client_id"].(string)

	verifier, challenge := pkcePair("verifier_secret_string_at_least_43_characters_long_xyz_123")
	authU, _ := url.Parse(baseURL + "/oauth/authorize")
	q := authU.Query()
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("scope", scopes)
	q.Set("state", "st_123")
	q.Set("resource", baseURL+"/mcp")
	authU.RawQuery = q.Encode()

	getRes, err := http.Get(authU.String())
	if err != nil || getRes.StatusCode != http.StatusOK {
		t.Fatalf("GET authorize: %v %v", getRes, err)
	}
	htmlBytes, _ := io.ReadAll(getRes.Body)
	_ = getRes.Body.Close()
	htmlStr := string(htmlBytes)

	csrfCookie := regexp.MustCompile(`ef_oauth_csrf=([^;]+)`).FindStringSubmatch(getRes.Header.Get("Set-Cookie"))
	sealedMatch := regexp.MustCompile(`name="sealed"\s+value="([^"]+)"`).FindStringSubmatch(htmlStr)
	csrfMatch := regexp.MustCompile(`name="csrf"\s+value="([^"]+)"`).FindStringSubmatch(htmlStr)
	if len(csrfCookie) < 2 || len(sealedMatch) < 2 || len(csrfMatch) < 2 {
		t.Fatalf("consent form regex mismatch")
	}

	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := url.Values{"sealed": {sealedMatch[1]}, "csrf": {csrfMatch[1]}, "owner_token": {callerToken}, "decision": {"approve"}}
	postReq, _ := http.NewRequest(http.MethodPost, baseURL+"/oauth/authorize", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Cookie", "ef_oauth_csrf="+csrfCookie[1])
	postRes, err := noRedir.Do(postReq)
	if err != nil || postRes.StatusCode != http.StatusFound {
		t.Fatalf("POST authorize: status=%v err=%v", postRes, err)
	}
	_ = postRes.Body.Close()
	loc, _ := url.Parse(postRes.Header.Get("Location"))
	code = loc.Query().Get("code")
	if !strings.HasPrefix(code, "efc_") || loc.Query().Get("state") != "st_123" {
		t.Fatalf("unexpected callback redirect: %s", loc)
	}

	tokRes, err := http.PostForm(baseURL+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"client_id": {clientID}, "redirect_uri": {redirectURI}, "resource": {baseURL + "/mcp"},
	})
	if err != nil || tokRes.StatusCode != http.StatusOK {
		t.Fatalf("POST token: %v %v", tokRes, err)
	}
	tokResp = make(map[string]any)
	_ = json.NewDecoder(tokRes.Body).Decode(&tokResp)
	_ = tokRes.Body.Close()
	return clientID, redirectURI, code, verifier, tokResp
}

func TestOAuthPKCEFlowRefreshReplayAndScopes(t *testing.T) {
	var otlpMu sync.Mutex
	var otlpBodies []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		otlpMu.Lock()
		otlpBodies = append(otlpBodies, string(b))
		otlpMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	exp := otel.NewExporterFromEnv(func(k string) string {
		if k == "OTEL_EXPORTER_OTLP_ENDPOINT" {
			return collector.URL
		}
		return ""
	}, "edgefetch-hub-test", "2.7.8", nil)

	dataDir := t.TempDir()
	callerTok := "ef_caller_secret_token_t2c1_12345678"
	mcpTok := "ef_mcp_secondary_token_t2c4_12345678"
	_, srv := newTestServer(t, Config{DataDir: dataDir, CallerToken: callerTok, McpToken: mcpTok, OtelExporter: exp})

	for _, ep := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		r, _ := http.Get(srv.URL + ep)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d", ep, r.StatusCode)
		}
		_ = r.Body.Close()
	}

	badReg, _ := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"evil","redirect_uris":["https://evil.example.org/cb"]}`))
	if badReg.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for untrusted redirect_uri, got %d", badReg.StatusCode)
	}
	_ = badReg.Body.Close()

	clientID, redirectURI, code, verifier, tok1 := runPKCEFlow(t, srv.URL, callerTok, "crawl:read")
	access1, _ := tok1["access_token"].(string)
	refresh1, _ := tok1["refresh_token"].(string)
	if _, err := os.Stat(filepath.Join(dataDir, "state", "oauth_state.json")); err != nil {
		t.Fatalf("oauth_state.json missing: %v", err)
	}

	// Step-up scopes
	reqRead, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp?op=read", nil)
	reqRead.Header.Set("Authorization", "Bearer "+access1)
	resRead, _ := http.DefaultClient.Do(reqRead)
	if resRead.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for crawl:read, got %d", resRead.StatusCode)
	}
	_ = resRead.Body.Close()

	reqFetch, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp?op=scrape", nil)
	reqFetch.Header.Set("Authorization", "Bearer "+access1)
	resFetch, _ := http.DefaultClient.Do(reqFetch)
	if resFetch.StatusCode != http.StatusForbidden || !strings.Contains(resFetch.Header.Get("WWW-Authenticate"), "insufficient_scope") {
		t.Fatalf("expected 403 insufficient_scope, got %d", resFetch.StatusCode)
	}
	_ = resFetch.Body.Close()

	for _, nonOwnerTok := range []string{access1, mcpTok} {
		reqOwner, _ := http.NewRequest(http.MethodGet, srv.URL+"/agents", nil)
		reqOwner.Header.Set("Authorization", "Bearer "+nonOwnerTok)
		resOwner, _ := http.DefaultClient.Do(reqOwner)
		if resOwner.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 on ownerOnly route, got %d", resOwner.StatusCode)
		}
		_ = resOwner.Body.Close()
	}

	// Single-use code replay -> 400
	reuseRes, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "client_id": {clientID}, "redirect_uri": {redirectURI},
	})
	if reuseRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on code reuse, got %d", reuseRes.StatusCode)
	}
	_ = reuseRes.Body.Close()

	// Wrong client_id refresh -> 400 without burning grant
	wrongRes, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh1}, "client_id": {"mcp_wrong"}})
	if wrongRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on wrong client_id, got %d", wrongRes.StatusCode)
	}
	_ = wrongRes.Body.Close()

	// Valid refresh succeeds
	rotRes, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh1}, "client_id": {clientID}})
	if rotRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid refresh, got %d", rotRes.StatusCode)
	}
	var rotTok map[string]any
	_ = json.NewDecoder(rotRes.Body).Decode(&rotTok)
	_ = rotRes.Body.Close()
	access2, _ := rotTok["access_token"].(string)

	// Replay old refresh1 -> revokes ENTIRE grant & invalidates access2!
	replayRes, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh1}, "client_id": {clientID}})
	if replayRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on refresh replay, got %d", replayRes.StatusCode)
	}
	_ = replayRes.Body.Close()

	reqAfter, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp?op=read", nil)
	reqAfter.Header.Set("Authorization", "Bearer "+access2)
	resAfter, _ := http.DefaultClient.Do(reqAfter)
	if resAfter.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for access2 after refresh replay revocation, got %d", resAfter.StatusCode)
	}
	_ = resAfter.Body.Close()

	_ = exp.Close()
	otlpMu.Lock()
	joinedSpans := strings.Join(otlpBodies, "\n")
	otlpMu.Unlock()
	for _, secret := range []string{callerTok, code, verifier, access1, refresh1, access2} {
		if strings.Contains(joinedSpans, secret) {
			t.Fatalf("secret leaked into OTLP spans: %s", secret[:8])
		}
	}
	if !strings.Contains(joinedSpans, "edgefetch.oauth.register") || !strings.Contains(joinedSpans, "edgefetch.oauth.token") {
		t.Fatalf("missing expected edgefetch.oauth.* spans")
	}
}

func TestAdminLockoutLogoutCSRFBodyCapVaultAndPersistence(t *testing.T) {
	callerTok := "ef_admin_owner_secret_token_987654321"
	vaultKey := "vkey_super_secret_master_key_32chars!"
	dataDir := t.TempDir()
	dntVal := "0"
	relSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v2.8.0","html_url":"https://github.com/bartrumb/edgefetch/releases/tag/v2.8.0"}`))
	}))
	defer relSrv.Close()

	cfg := Config{
		DataDir:        dataDir,
		CallerToken:    callerTok,
		VaultMasterKey: vaultKey,
		HubVersion:     "2.7.8",
		ReleaseAPIURL:  relSrv.URL,
		Getenv: func(k string) string {
			if k == "DO_NOT_TRACK" {
				return dntVal
			}
			return ""
		},
		Callbacks: Callbacks{
			GetAdminState: func(context.Context) (AdminHubState, error) {
				return AdminHubState{Connected: 1, DistinctPublicIPs: 1, AgentsRaw: []any{"node-1"}}, nil
			},
			ExecuteAdminFetch: func(_ context.Context, req AdminFetchRequest) (int, string, []byte, error) {
				return http.StatusOK, "agent:node-1", []byte(`{"ok":true,"url":` + strconv.Quote(req.URL) + `}`), nil
			},
			ClearAffinities: func(context.Context, string) error { return nil },
			ClearEvents:     func(context.Context) error { return nil },
		},
	}
	mgr, srv := newTestServer(t, cfg)
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	loginRes, err := noRedir.PostForm(srv.URL+"/admin/login", url.Values{"token": {callerTok}})
	if err != nil || loginRes.StatusCode != http.StatusFound {
		t.Fatalf("admin login status=%v err=%v", loginRes, err)
	}
	_ = loginRes.Body.Close()
	cookieVal := regexp.MustCompile(`ef_admin_session=([^;]+)`).FindStringSubmatch(loginRes.Header.Get("Set-Cookie"))[1]
	csrf := strings.Split(cookieVal, ".")[2]
	cookieHdr := "ef_admin_session=" + cookieVal

	// GET /admin + GET /admin/api/state (includes update check v2.8.0 > v2.7.8)
	stReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin/api/state", nil)
	stReq.Header.Set("Cookie", cookieHdr)
	stRes, _ := http.DefaultClient.Do(stReq)
	var stJSON map[string]any
	_ = json.NewDecoder(stRes.Body).Decode(&stJSON)
	_ = stRes.Body.Close()
	updMap, _ := stJSON["updateStatus"].(map[string]any)
	if updMap["pillStatus"] != "update_available" {
		t.Fatalf("expected update_available from release mock, got %+v", updMap)
	}

	// CSRF rejection (403) & 64 KiB body cap on /admin/api/affinity/clear -> 413
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/events/clear", strings.NewReader(`{}`))
	badReq.Header.Set("Cookie", cookieHdr)
	badReq.Header.Set("X-CSRF-Token", "wrong_csrf")
	badRes, _ := http.DefaultClient.Do(badReq)
	if badRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 bad CSRF, got %d", badRes.StatusCode)
	}
	_ = badRes.Body.Close()

	bigReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/affinity/clear", strings.NewReader(`{"pad":"`+strings.Repeat("a", 70000)+`"}`))
	bigReq.Header.Set("Cookie", cookieHdr)
	bigReq.Header.Set("X-CSRF-Token", csrf)
	bigRes, _ := http.DefaultClient.Do(bigReq)
	if bigRes.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on >64KiB affinity/clear, got %d", bigRes.StatusCode)
	}
	_ = bigRes.Body.Close()

	// MCP v2. AES-256-GCM Vault round-trip + SSRF rejection
	ssrfReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/mcp/servers", strings.NewReader(`{"name":"bad","remoteUrl":"http://127.0.0.1:8080/mcp"}`))
	ssrfReq.Header.Set("Cookie", cookieHdr)
	ssrfReq.Header.Set("X-CSRF-Token", csrf)
	ssrfRes, _ := http.DefaultClient.Do(ssrfReq)
	if ssrfRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on loopback MCP URL, got %d", ssrfRes.StatusCode)
	}
	_ = ssrfRes.Body.Close()

	saveReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/mcp/servers",
		strings.NewReader(`{"name":"Linear","slug":"linear","remoteUrl":"https://mcp.linear.app/mcp","bearerToken":"lin_api_secret_token_999","domains":["linear.app"]}`))
	saveReq.Header.Set("Cookie", cookieHdr)
	saveReq.Header.Set("X-CSRF-Token", csrf)
	saveRes, _ := http.DefaultClient.Do(saveReq)
	saveRaw, _ := io.ReadAll(saveRes.Body)
	_ = saveRes.Body.Close()
	if saveRes.StatusCode != http.StatusOK || strings.Contains(string(saveRaw), "lin_api_secret_token_999") {
		t.Fatalf("MCP vault save failed or leaked secret: %d", saveRes.StatusCode)
	}

	decrypted, err := mgr.ListDecryptedMcpServers("owner")
	if err != nil || len(decrypted) != 1 || decrypted[0].Headers["Authorization"] != "Bearer lin_api_secret_token_999" {
		t.Fatalf("ListDecryptedMcpServers mismatch: %+v err=%v", decrypted, err)
	}

	// DO_NOT_TRACK=1 hard disable
	dntVal = "1"
	telReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/telemetry", strings.NewReader(`{"enabled":true}`))
	telReq.Header.Set("Cookie", cookieHdr)
	telReq.Header.Set("X-CSRF-Token", csrf)
	telRes, _ := http.DefaultClient.Do(telReq)
	var telJSON map[string]any
	_ = json.NewDecoder(telRes.Body).Decode(&telJSON)
	_ = telRes.Body.Close()
	if telSub, _ := telJSON["telemetry"].(map[string]any); telSub["enabled"] != false || telSub["doNotTrack"] != true {
		t.Fatalf("DO_NOT_TRACK=1 must force telemetry off: %+v", telJSON)
	}

	// 5 failed logins rotating spoofed X-Forwarded-For with trustProxy=false -> 6th returns 429 Retry-After: 600
	for i := range 5 {
		fReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/login", strings.NewReader("token=wrong_"+strconv.Itoa(i)))
		fReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		fReq.Header.Set("X-Forwarded-For", "198.51.100."+strconv.Itoa(10+i))
		fRes, _ := noRedir.Do(fReq)
		if fRes.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, fRes.StatusCode)
		}
		_ = fRes.Body.Close()
	}
	lockReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/login", strings.NewReader("token=wrong_6"))
	lockReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lockReq.Header.Set("X-Forwarded-For", "203.0.113.99")
	lockRes, _ := noRedir.Do(lockReq)
	if lockRes.StatusCode != http.StatusTooManyRequests || lockRes.Header.Get("Retry-After") != "600" {
		t.Fatalf("expected 429 Retry-After=600, got %d (%q)", lockRes.StatusCode, lockRes.Header.Get("Retry-After"))
	}
	_ = lockRes.Body.Close()

	// Locked-out IP must still receive 429 even when presenting the valid owner token (no oracle/bypass).
	validLockedReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/login", strings.NewReader("token="+url.QueryEscape(cfg.CallerToken)))
	validLockedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	validLockedRes, _ := noRedir.Do(validLockedReq)
	if validLockedRes.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for valid token from locked-out IP, got %d", validLockedRes.StatusCode)
	}
	_ = validLockedRes.Body.Close()

	// Logout revokes cookie immediately -> /admin/api/state returns 401 even after Manager reload from disk!
	outReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/logout", strings.NewReader("csrf="+url.QueryEscape(csrf)))
	outReq.Header.Set("Cookie", cookieHdr)
	outReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	outRes, _ := noRedir.Do(outReq)
	if outRes.StatusCode != http.StatusFound {
		t.Fatalf("logout expected 302, got %d", outRes.StatusCode)
	}
	_ = outRes.Body.Close()

	reloaded, err := NewManager(cfg)
	if err != nil {
		t.Fatalf("reload NewManager: %v", err)
	}
	if _, ok := reloaded.verifySessionToken(cookieVal, time.Now()); ok {
		t.Fatalf("revoked cookie accepted after disk reload!")
	}
	reloadedMCP, err := reloaded.ListDecryptedMcpServers("owner")
	if err != nil || len(reloadedMCP) != 1 || reloadedMCP[0].Headers["Authorization"] != "Bearer lin_api_secret_token_999" {
		t.Fatalf("vault reload failed: %+v err=%v", reloadedMCP, err)
	}
}

func TestGitHubOAuthAndTokenSealing(t *testing.T) {
	sealed, err := SealGitHubToken("super_secret_session_key_1234", "gh_42", "gho_live_secret_tok")
	if err != nil || !strings.HasPrefix(sealed, "ght1.") {
		t.Fatalf("SealGitHubToken: %q err=%v", sealed, err)
	}
	if opened, err := OpenGitHubToken("super_secret_session_key_1234", "gh_42", sealed); err != nil || opened != "gho_live_secret_tok" {
		t.Fatalf("OpenGitHubToken: %q err=%v", opened, err)
	}
	if _, err := OpenGitHubToken("super_secret_session_key_1234", "gh_99", sealed); err == nil {
		t.Fatalf("expected cross-user AAD failure")
	}

	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login/oauth/access_token" {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok_` + r.Form.Get("code") + `"}`))
			return
		}
		if strings.HasSuffix(r.Header.Get("Authorization"), "tok_founder") {
			_, _ = w.Write([]byte(`{"id":777,"login":"founder"}`))
		} else {
			_, _ = w.Write([]byte(`{"id":888,"login":"outsider"}`))
		}
	}))
	defer ghMock.Close()

	_, srv := newTestServer(t, Config{
		SessionSecret: "session_secret_at_least_24_chars!",
		GitHub: GitHubConfig{
			ClientID: "gh_cid", ClientSecret: "gh_csecret_1234567890", OwnerID: "777", OwnerLogin: "founder",
			SignupMode: "closed", TokenURL: ghMock.URL + "/login/oauth/access_token", APIBaseURL: ghMock.URL,
		},
	})
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	startRes, _ := noRedir.Get(srv.URL + "/admin/auth/github")
	_ = startRes.Body.Close()
	stLoc, _ := url.Parse(startRes.Header.Get("Location"))
	ghCookie := regexp.MustCompile(`ef_gh_oauth=([^;]+)`).FindStringSubmatch(startRes.Header.Get("Set-Cookie"))[1]

	outReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin/auth/github/callback?code=outsider&state="+url.QueryEscape(stLoc.Query().Get("state")), nil)
	outReq.Header.Set("Cookie", "ef_gh_oauth="+ghCookie)
	outRes, _ := noRedir.Do(outReq)
	if outRes.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider in closed mode, got %d", outRes.StatusCode)
	}
	_ = outRes.Body.Close()

	startRes2, _ := noRedir.Get(srv.URL + "/admin/auth/github")
	_ = startRes2.Body.Close()
	loc2, _ := url.Parse(startRes2.Header.Get("Location"))
	ghCookie2 := regexp.MustCompile(`ef_gh_oauth=([^;]+)`).FindStringSubmatch(startRes2.Header.Get("Set-Cookie"))[1]

	cbReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/admin/auth/github/callback?code=founder&state="+url.QueryEscape(loc2.Query().Get("state")), nil)
	cbReq.Header.Set("Cookie", "ef_gh_oauth="+ghCookie2)
	cbRes, _ := noRedir.Do(cbReq)
	if cbRes.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 for pinned founder, got %d", cbRes.StatusCode)
	}
	_ = cbRes.Body.Close()
	userJWT := regexp.MustCompile(`ef_user_session=([^;]+)`).FindStringSubmatch(strings.Join(cbRes.Header.Values("Set-Cookie"), "; "))[1]

	agReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/agents", nil)
	agReq.Header.Set("Cookie", "ef_user_session="+userJWT)
	agRes, _ := http.DefaultClient.Do(agReq)
	if agRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /agents for founder GitHub session, got %d", agRes.StatusCode)
	}
	_ = agRes.Body.Close()
}

type mockAddr string

func (a mockAddr) Network() string { return "tcp" }
func (a mockAddr) String() string  { return string(a) }

type addrConn struct {
	net.Conn
	raddr net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.raddr }

type channelListener struct{ ch chan net.Conn }

func (l *channelListener) Accept() (net.Conn, error) {
	if c, ok := <-l.ch; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}
func (l *channelListener) Close() error   { close(l.ch); return nil }
func (l *channelListener) Addr() net.Addr { return mockAddr("0.0.0.0:8787") }

func TestGuardedListenerOriginsAndHeaders(t *testing.T) {
	rawLn := &channelListener{ch: make(chan net.Conn, 16)}
	gl := WrapListener(rawLn, ConnGuardOptions{MaxTotal: 3, MaxPerIP: 2, LoopbackReserved: 2})
	accepted := make(chan net.Conn, 16)
	go func() {
		for {
			c, err := gl.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	dialMock := func(remote string) net.Conn {
		c1, s1 := net.Pipe()
		rawLn.ch <- addrConn{Conn: s1, raddr: mockAddr(remote)}
		select {
		case acc := <-accepted:
			_ = c1.Close()
			return acc
		case <-time.After(60 * time.Millisecond):
			_ = c1.Close()
			return nil
		}
	}

	a1, a2, a3 := dialMock("203.0.113.10:4001"), dialMock("203.0.113.10:4002"), dialMock("203.0.113.10:4003")
	a4, a5, lb := dialMock("203.0.113.11:4001"), dialMock("203.0.113.12:4001"), dialMock("127.0.0.1:50000")
	if a1 == nil || a2 == nil || a3 != nil || a4 == nil || a5 != nil || lb == nil {
		t.Fatalf("GuardedListener cap/loopback invariant failed")
	}
	for _, c := range []net.Conn{a1, a2, a4, lb} {
		_ = c.Close()
	}
	_ = gl.Close()

	httpSrv := &http.Server{}
	TrackConnState(httpSrv, ConnGuardOptions{MaxTotal: 4, MaxPerIP: 2})
	if httpSrv.ConnState == nil || httpSrv.ReadHeaderTimeout <= 0 {
		t.Fatalf("TrackConnState did not configure http.Server")
	}

	if orig := ResolveConfiguredPublicOrigin(func(k string) string {
		if k == "FLY_APP_NAME" {
			return "My-EdgeFetch"
		}
		return ""
	}); orig != "https://my-edgefetch.fly.dev" {
		t.Fatalf("unexpected Fly origin %q", orig)
	}
	badReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/health", nil)
	badReq.Host = "["
	if _, valid := ResolveRequestPublicOrigin(badReq, "", "http://127.0.0.1:8787", false); valid {
		t.Fatalf("expected malformed Host: [ to return validHost=false")
	}
	xffReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/admin/login", nil)
	xffReq.RemoteAddr = "198.51.100.7:54321"
	xffReq.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.44")
	xffReq.Header.Set("Fly-Client-IP", "203.0.113.88")
	if ResolveClientIP(xffReq, false, false) != "198.51.100.7" || ResolveClientIP(xffReq, true, false) != "203.0.113.44" || ResolveClientIP(xffReq, true, true) != "203.0.113.88" {
		t.Fatalf("ResolveClientIP mismatch")
	}
	v6Req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/admin/login", nil)
	v6Req.RemoteAddr = "[2001:db8:abcd:1234::9]:54321"
	if got := ResolveClientIP(v6Req, false, false); got != "2001:db8:abcd:1234::" {
		t.Fatalf("ResolveClientIP IPv6 = %q, want %q", got, "2001:db8:abcd:1234::")
	}
	loReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/admin/login", nil)
	loReq.RemoteAddr = "[::1]:54321"
	if got := ResolveClientIP(loReq, false, false); got != "::1" {
		t.Fatalf("ResolveClientIP ::1 = %q, want %q", got, "::1")
	}
	rec := httptest.NewRecorder()
	ApplySecurityHeaders(rec, true)
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Strict-Transport-Security"), "max-age=31536000") {
		t.Fatalf("missing security headers")
	}
}

func TestRegisterRateLimitAndPersistedTelemetrySync(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	callerTok := "caller_secret_token_abcdefghijklmnopqrstuvwxyz"
	var toggleCalls []bool
	var clockMu sync.Mutex
	now := time.Unix(1_760_000_000, 0).UTC()
	mgr, srv := newTestServer(t, Config{
		DataDir:     dataDir,
		CallerToken: callerTok,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
		Getenv: func(k string) string {
			if k == "EDGEFETCH_DEV_TELEMETRY" {
				return "1"
			}
			return ""
		},
		Callbacks: Callbacks{
			OnTelemetryToggle: func(enabled bool) {
				toggleCalls = append(toggleCalls, enabled)
			},
		},
	})
	_ = mgr

	// 5 valid dynamic client registrations from the same IP succeed; the 6th returns 429 Retry-After: 600.
	regPayload := `{"client_name":"cli","redirect_uris":["http://127.0.0.1:53123/cb"]}`
	for i := range 5 {
		res, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(regPayload))
		if err != nil {
			t.Fatalf("register %d: %v", i+1, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("register %d expected 201, got %d", i+1, res.StatusCode)
		}
	}
	last, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(regPayload))
	if err != nil {
		t.Fatalf("register 6: %v", err)
	}
	_ = last.Body.Close()
	if last.StatusCode != http.StatusTooManyRequests || last.Header.Get("Retry-After") != "600" {
		t.Fatalf("expected 429 Retry-After=600 on 6th /oauth/register, got %d (%q)", last.StatusCode, last.Header.Get("Retry-After"))
	}
	// Advancing the clock past the 600s window resets the bucket and allows registration again.
	clockMu.Lock()
	now = now.Add(601 * time.Second)
	clockMu.Unlock()
	afterWindow, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(regPayload))
	if err != nil {
		t.Fatalf("register after window: %v", err)
	}
	_ = afterWindow.Body.Close()
	if afterWindow.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 after 600s rate-limit window expires, got %d", afterWindow.StatusCode)
	}

	// Admin opts out of telemetry -> persisted to oauth_state.json -> fresh Manager reload calls OnTelemetryToggle(false).
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loginRes, err := noRedir.PostForm(srv.URL+"/admin/login", url.Values{"token": {callerTok}})
	if err != nil || loginRes.StatusCode != http.StatusFound {
		t.Fatalf("admin login failed: %v status=%v", err, loginRes)
	}
	_ = loginRes.Body.Close()
	cookieVal := regexp.MustCompile(`ef_admin_session=([^;]+)`).FindStringSubmatch(loginRes.Header.Get("Set-Cookie"))[1]
	csrf := strings.Split(cookieVal, ".")[2]
	sessionCookie := "ef_admin_session=" + cookieVal

	optOutReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/api/telemetry", strings.NewReader(`{"enabled":false}`))
	optOutReq.Header.Set("Cookie", sessionCookie)
	optOutReq.Header.Set("X-CSRF-Token", csrf)
	optOutRes, _ := http.DefaultClient.Do(optOutReq)
	_ = optOutRes.Body.Close()
	if optOutRes.StatusCode != http.StatusOK || len(toggleCalls) != 1 || toggleCalls[0] != false {
		t.Fatalf("expected live OnTelemetryToggle(false), got status=%d calls=%v", optOutRes.StatusCode, toggleCalls)
	}

	var startupToggles []bool
	reloaded, rErr := NewManager(Config{
		DataDir:     dataDir,
		CallerToken: callerTok,
		Getenv: func(k string) string {
			if k == "EDGEFETCH_DEV_TELEMETRY" {
				return "1"
			}
			return ""
		},
		Callbacks: Callbacks{
			OnTelemetryToggle: func(enabled bool) {
				startupToggles = append(startupToggles, enabled)
			},
		},
	})
	if rErr != nil || reloaded == nil {
		t.Fatalf("reload NewManager: %v", rErr)
	}
	if len(startupToggles) != 1 || startupToggles[0] != false {
		t.Fatalf("expected persisted TelemetryOptIn=false to sync on Hub startup, got %v", startupToggles)
	}
}

func TestOAuthRegisterDiagnosticsStartupSwitch(t *testing.T) {
	relayHosts := []string{
		"oauth-redirect.googleusercontent.com",
		"oauth-redirect-sandbox.googleusercontent.com",
		"oauth-redirect-test.googleusercontent.com",
	}
	logEnabled := false
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	_, srv := newTestServer(t, Config{
		DataDir:           t.TempDir(),
		CallerToken:       "ef_caller_secret_token_diag_12345678",
		RedirectAllowlist: relayHosts,
		Logger:            logger,
		Getenv: func(k string) string {
			if k == "EDGEFETCH_OAUTH_REGISTER_LOG" && logEnabled {
				return "1"
			}
			return ""
		},
	})

	// 1. Gemini 6-URI registration succeeds.
	geminiBody := `{"client_name":"Gemini","token_endpoint_auth_method":"client_secret_post","redirect_uris":[
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1",
		"https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-1",
		"https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-1",
		"https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-1",
		"https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-1",
		"https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-1"
	]}`
	okRes, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(geminiBody))
	if err != nil || okRes.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for Gemini 6-URI registration, got status=%v err=%v", okRes, err)
	}
	_ = okRes.Body.Close()

	badBody := `{"client_name":"GCP","client_secret":"top-secret-never-log","token_endpoint_auth_method":"client_secret_post","grant_types":["authorization_code"],"response_types":["code"],"redirect_uris":["https://u:p@oauth-redirect.googleusercontent.com/r/my-gcp-project?code=secret#frag"]}`

	// 2. Default (switch OFF): rejected 400 and emits ZERO log lines.
	reqOff, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/register", strings.NewReader(badBody))
	reqOff.Header.Set("Content-Type", "application/json")
	reqOff.Header.Set("User-Agent", "DiagTest/1.0")
	resOff, err := http.DefaultClient.Do(reqOff)
	if err != nil || resOff.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for /r/my-gcp-project, got %v %v", resOff, err)
	}
	_ = resOff.Body.Close()
	if logBuf.Len() != 0 {
		t.Fatalf("expected 0 logs when EDGEFETCH_OAUTH_REGISTER_LOG is unset, got: %s", logBuf.String())
	}

	// 3. Switch ON: logs sanitized fields and zero secrets/query/userinfo.
	logEnabled = true
	reqOn, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/register", strings.NewReader(badBody))
	reqOn.Header.Set("Content-Type", "application/json")
	reqOn.Header.Set("User-Agent", "DiagTest/2.0")
	resOn, err := http.DefaultClient.Do(reqOn)
	if err != nil || resOn.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for /r/my-gcp-project with logging on, got %v %v", resOn, err)
	}
	_ = resOn.Body.Close()
	logged := logBuf.String()
	for _, want := range []string{
		`"msg":"edgefetch.oauth_register_rejected"`,
		`"reason":"invalid_redirect_uri"`,
		`https://oauth-redirect.googleusercontent.com/r/my-gcp-project`,
		`"authorization_code"`,
		`"token_endpoint_auth_method":"client_secret_post"`,
		`"user_agent":"DiagTest/2.0"`,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("expected %s in log output: %s", want, logged)
		}
	}
	for _, secret := range []string{"top-secret-never-log", "code=secret", "u:p@", "#frag"} {
		if strings.Contains(logged, secret) {
			t.Errorf("log leaked %q: %s", secret, logged)
		}
	}
}

func TestOAuthTokenAcceptsBasicAuthClientIDAndRejectsConflict(t *testing.T) {
	callerTok := "ef_caller_secret_token_basic_12345678"
	_, srv := newTestServer(t, Config{DataDir: t.TempDir(), CallerToken: callerTok})

	regRes, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"Basic Client","redirect_uris":["http://127.0.0.1/cb"]}`))
	if err != nil || regRes.StatusCode != http.StatusCreated {
		t.Fatalf("register failed: %v %v", regRes, err)
	}
	var reg map[string]any
	_ = json.NewDecoder(regRes.Body).Decode(&reg)
	_ = regRes.Body.Close()
	clientID := reg["client_id"].(string)
	redirectURI := "http://127.0.0.1:41234/cb"

	issueCode := func() (string, string) {
		verifier, challenge := pkcePair("basic-verifier-abcdefghijklmnopqrstuvwxyz-0123456789")
		q := url.Values{
			"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "scope": {"openid offline_access crawl:read"},
			"state": {"st_basic"}, "resource": {srv.URL + "/mcp"},
		}
		getRes, err := http.Get(srv.URL + "/oauth/authorize?" + q.Encode())
		if err != nil || getRes.StatusCode != http.StatusOK {
			t.Fatalf("GET authorize: %v %v", getRes, err)
		}
		htmlBytes, _ := io.ReadAll(getRes.Body)
		_ = getRes.Body.Close()
		csrfCookie := regexp.MustCompile(`ef_oauth_csrf=([^;]+)`).FindStringSubmatch(getRes.Header.Get("Set-Cookie"))
		sealedMatch := regexp.MustCompile(`name="sealed"\s+value="([^"]+)"`).FindStringSubmatch(string(htmlBytes))
		csrfMatch := regexp.MustCompile(`name="csrf"\s+value="([^"]+)"`).FindStringSubmatch(string(htmlBytes))
		noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		form := url.Values{"sealed": {sealedMatch[1]}, "csrf": {csrfMatch[1]}, "owner_token": {callerTok}, "decision": {"approve"}}
		postReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/authorize", strings.NewReader(form.Encode()))
		postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		postReq.Header.Set("Cookie", "ef_oauth_csrf="+csrfCookie[1])
		postRes, err := noRedir.Do(postReq)
		if err != nil || postRes.StatusCode != http.StatusFound {
			t.Fatalf("POST authorize: %v %v", postRes, err)
		}
		_ = postRes.Body.Close()
		loc, _ := url.Parse(postRes.Header.Get("Location"))
		return loc.Query().Get("code"), verifier
	}

	// 1. authorization_code exchange with client_id ONLY in HTTP Basic header.
	code1, verifier1 := issueCode()
	tokForm := url.Values{
		"grant_type": {"authorization_code"}, "code": {code1}, "code_verifier": {verifier1},
		"redirect_uri": {redirectURI}, "resource": {srv.URL + "/mcp"},
	}
	tokReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(clientID)+":")))
	tokRes, err := http.DefaultClient.Do(tokReq)
	if err != nil || tokRes.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(tokRes.Body)
		t.Fatalf("POST /oauth/token with HTTP Basic client_id failed: status=%d err=%v body=%s", tokRes.StatusCode, err, string(body))
	}
	var tokResp map[string]any
	_ = json.NewDecoder(tokRes.Body).Decode(&tokResp)
	_ = tokRes.Body.Close()
	refreshTok, _ := tokResp["refresh_token"].(string)
	if !strings.HasPrefix(refreshTok, "efr_") {
		t.Fatalf("expected refresh_token, got %+v", tokResp)
	}

	// 2. refresh_token rotation with client_id ONLY in HTTP Basic header.
	refForm := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshTok}}
	refReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(refForm.Encode()))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(clientID)+":ignored")))
	refRes, err := http.DefaultClient.Do(refReq)
	if err != nil || refRes.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(refRes.Body)
		t.Fatalf("refresh with HTTP Basic client_id failed: status=%d err=%v body=%s", refRes.StatusCode, err, string(body))
	}
	_ = refRes.Body.Close()

	// 3. Conflicting Basic client_id vs body client_id must be rejected 400 invalid_request.
	code2, verifier2 := issueCode()
	badForm := url.Values{
		"grant_type": {"authorization_code"}, "code": {code2}, "code_verifier": {verifier2},
		"client_id": {"mcp_other_client"}, "redirect_uri": {redirectURI},
	}
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(clientID)+":")))
	badRes, err := http.DefaultClient.Do(badReq)
	if err != nil || badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for conflicting Basic/body client_id, got %v %v", badRes, err)
	}
	_ = badRes.Body.Close()

	// 4. Duplicate Authorization headers must be rejected 400 invalid_request.
	dupReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(tokForm.Encode()))
	dupReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dupReq.Header.Add("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(clientID)+":")))
	dupReq.Header.Add("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("mcp_other:")))
	dupRes, err := http.DefaultClient.Do(dupReq)
	if err != nil || dupRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate Authorization headers, got %v %v", dupRes, err)
	}
	_ = dupRes.Body.Close()
}

func TestGeminiConfidentialOAuthLifecycle(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	callerTok := "ef_caller_secret_token_gem_123456789"
	relayHosts := []string{
		"oauth-redirect.googleusercontent.com",
		"oauth-redirect-sandbox.googleusercontent.com",
		"oauth-redirect-test.googleusercontent.com",
	}
	var logBuf bytes.Buffer
	mgr, srv := newTestServer(t, Config{
		DataDir:           t.TempDir(),
		CallerToken:       callerTok,
		RedirectAllowlist: relayHosts,
		Now:               func() time.Time { return now },
		Logger:            slog.New(slog.NewJSONHandler(&logBuf, nil)),
		Getenv: func(k string) string {
			if k == "EDGEFETCH_OAUTH_REGISTER_LOG" {
				return "1"
			}
			return ""
		},
	})

	// 1. Discovery metadata paths (/.well-known/oauth-authorization-server/mcp + /mcp/.well-known/openid-configuration).
	for _, path := range []string{
		"/.well-known/oauth-authorization-server",
		"/.well-known/oauth-authorization-server/mcp",
		"/.well-known/openid-configuration/mcp",
		"/mcp/.well-known/openid-configuration",
	} {
		res, err := http.Get(srv.URL + path)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: res=%v err=%v", path, res, err)
		}
		var doc map[string]any
		_ = json.NewDecoder(res.Body).Decode(&doc)
		_ = res.Body.Close()
		rawMethods, _ := json.Marshal(doc["token_endpoint_auth_methods_supported"])
		if string(rawMethods) != `["none","client_secret_post","client_secret_basic"]` {
			t.Fatalf("%s auth methods = %s", path, string(rawMethods))
		}
	}
	corsReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/mcp/.well-known/openid-configuration", nil)
	corsReq.Header.Set("Origin", "https://oauth-redirect.googleusercontent.com")
	corsRes, err := http.DefaultClient.Do(corsReq)
	if err != nil || corsRes.StatusCode != http.StatusOK {
		t.Fatalf("CORS discovery GET failed: res=%v err=%v", corsRes, err)
	}
	_ = corsRes.Body.Close()
	if got := corsRes.Header.Get("Access-Control-Allow-Origin"); got != "https://oauth-redirect.googleusercontent.com" {
		t.Fatalf("Access-Control-Allow-Origin on /mcp/.well-known/openid-configuration = %q", got)
	}

	// 2. Gemini 6-URI client_secret_post DCR returns client_secret + client_secret_expires_at:0, never stored plaintext.
	geminiBody := `{
		"client_name": "Gemini",
		"token_endpoint_auth_method": "client_secret_post",
		"grant_types": ["authorization_code", "refresh_token"],
		"response_types": ["code"],
		"redirect_uris": [
			"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-gem1",
			"https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-gem1",
			"https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-gem1",
			"https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-gem1",
			"https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-gem1",
			"https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-gem1"
		]
	}`
	regRes, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(geminiBody))
	if err != nil || regRes.StatusCode != http.StatusCreated {
		t.Fatalf("register failed: %v %v", regRes, err)
	}
	var reg map[string]any
	_ = json.NewDecoder(regRes.Body).Decode(&reg)
	_ = regRes.Body.Close()
	clientID, _ := reg["client_id"].(string)
	clientSecret, _ := reg["client_secret"].(string)
	if reg["token_endpoint_auth_method"] != "client_secret_post" || !strings.HasPrefix(clientSecret, "efs_") || reg["client_secret_expires_at"] != float64(0) {
		t.Fatalf("unexpected registration reply: %+v", reg)
	}
	mgr.mu.Lock()
	stored := mgr.st.Clients[clientID]
	mgr.mu.Unlock()
	if stored.ClientSecretHash == "" || stored.ClientSecretHash == clientSecret {
		t.Fatalf("expected hashed secret only in store, got %+v", stored)
	}

	// 3. Issue authorization code.
	verifier, challenge := pkcePair("gemini-oauth-verifier-abcdefghijklmnopqrstuvwxyz-012345")
	redir := "https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-gem1"
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redir},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "scope": {"crawl:read crawl:fetch"},
		"state": {"st_gem"}, "resource": {srv.URL + "/mcp/"},
	}
	getRes, err := http.Get(srv.URL + "/oauth/authorize?" + q.Encode())
	if err != nil || getRes.StatusCode != http.StatusOK {
		t.Fatalf("GET authorize failed: %v %v", getRes, err)
	}
	htmlBytes, _ := io.ReadAll(getRes.Body)
	_ = getRes.Body.Close()
	csrfCookie := regexp.MustCompile(`ef_oauth_csrf=([^;]+)`).FindStringSubmatch(getRes.Header.Get("Set-Cookie"))
	sealedMatch := regexp.MustCompile(`name="sealed"\s+value="([^"]+)"`).FindStringSubmatch(string(htmlBytes))
	csrfMatch := regexp.MustCompile(`name="csrf"\s+value="([^"]+)"`).FindStringSubmatch(string(htmlBytes))
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	approveForm := url.Values{"sealed": {sealedMatch[1]}, "csrf": {csrfMatch[1]}, "decision": {"approve"}, "owner_token": {callerTok}}
	approveReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/authorize", strings.NewReader(approveForm.Encode()))
	approveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	approveReq.Header.Set("Cookie", "ef_oauth_csrf="+csrfCookie[1])
	approveReq.Header.Set("Origin", srv.URL)
	approveRes, err := noRedir.Do(approveReq)
	if err != nil || approveRes.StatusCode != http.StatusFound {
		t.Fatalf("POST authorize failed: %v %v", approveRes, err)
	}
	loc, _ := url.Parse(approveRes.Header.Get("Location"))
	_ = approveRes.Body.Close()
	code := loc.Query().Get("code")

	// 4. Wrong client_secret on code exchange returns 401 invalid_client WITHOUT burning code.
	badTokForm := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"client_id": {clientID}, "client_secret": {"efs_wrong_secret"}, "redirect_uri": {redir},
	}
	badTokRes, _ := http.PostForm(srv.URL+"/oauth/token", badTokForm)
	if badTokRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong client_secret, got %d", badTokRes.StatusCode)
	}
	_ = badTokRes.Body.Close()
	if strings.Contains(logBuf.String(), "efs_wrong_secret") || strings.Contains(logBuf.String(), code) || strings.Contains(logBuf.String(), verifier) {
		t.Fatalf("token rejection log leaked secret material: %s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "edgefetch.oauth_token_rejected") {
		t.Fatalf("expected edgefetch.oauth_token_rejected log, got %s", logBuf.String())
	}

	// 5. Valid client_secret_post exchange succeeds with the unburned code.
	tokForm := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"client_id": {clientID}, "client_secret": {clientSecret}, "redirect_uri": {redir},
	}
	tokRes, _ := http.PostForm(srv.URL+"/oauth/token", tokForm)
	if tokRes.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(tokRes.Body)
		t.Fatalf("valid exchange failed: %d %s", tokRes.StatusCode, string(b))
	}
	var tok0 map[string]any
	_ = json.NewDecoder(tokRes.Body).Decode(&tok0)
	_ = tokRes.Body.Close()
	a0, r0 := tok0["access_token"].(string), tok0["refresh_token"].(string)

	// 6. Proactive refresh at +55m rotates R0 -> (A1, R1) and keeps A0 valid for 60s overlap.
	now = now.Add(55 * time.Minute)
	refForm := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r0}, "client_id": {clientID}, "client_secret": {clientSecret}}
	ref1Res, _ := http.PostForm(srv.URL+"/oauth/token", refForm)
	if ref1Res.StatusCode != http.StatusOK {
		t.Fatalf("refresh 1 failed: %d", ref1Res.StatusCode)
	}
	var tok1 map[string]any
	_ = json.NewDecoder(ref1Res.Body).Decode(&tok1)
	_ = ref1Res.Body.Close()
	a1, r1 := tok1["access_token"].(string), tok1["refresh_token"].(string)

	mcpCheck := func(tok string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, _ := http.DefaultClient.Do(req)
		_ = res.Body.Close()
		return res.StatusCode
	}
	if mcpCheck(a0) != http.StatusOK {
		t.Fatalf("expected prior access token A0 valid inside 60s overlap window")
	}

	// 7. Concurrent retry of R0 at +10s with valid client_secret_basic returns identical (A1, R1) idempotently.
	now = now.Add(10 * time.Second)
	graceForm := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r0}}
	graceReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(graceForm.Encode()))
	graceReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	graceReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(clientID)+":"+url.QueryEscape(clientSecret))))
	graceRes, _ := http.DefaultClient.Do(graceReq)
	if graceRes.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(graceRes.Body)
		t.Fatalf("grace retry failed: %d %s", graceRes.StatusCode, string(b))
	}
	var tok1Grace map[string]any
	_ = json.NewDecoder(graceRes.Body).Decode(&tok1Grace)
	_ = graceRes.Body.Close()
	if tok1Grace["access_token"] != a1 || tok1Grace["refresh_token"] != r1 {
		t.Fatalf("grace retry returned different tokens: got (%v,%v) want (%v,%v)", tok1Grace["access_token"], tok1Grace["refresh_token"], a1, r1)
	}

	// 8. Wrong client_secret, omitted client_id, or another client_id on revoke keeps confidential grant alive.
	badRev, _ := http.PostForm(srv.URL+"/oauth/revoke", url.Values{"token": {r1}, "client_id": {clientID}, "client_secret": {"efs_nope"}})
	if badRev.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong secret on revoke, got %d", badRev.StatusCode)
	}
	_ = badRev.Body.Close()
	anonRev, _ := http.PostForm(srv.URL+"/oauth/revoke", url.Values{"token": {r1}})
	if anonRev.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for omitted client_id revoking confidential token, got %d", anonRev.StatusCode)
	}
	_ = anonRev.Body.Close()
	crossRev, _ := http.PostForm(srv.URL+"/oauth/revoke", url.Values{"token": {r1}, "client_id": {"mcp_unrelated_public"}})
	if crossRev.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 no-op for cross-client revoke, got %d", crossRev.StatusCode)
	}
	_ = crossRev.Body.Close()
	if mcpCheck(a1) != http.StatusOK {
		t.Fatalf("A1 should still be valid after rejected/cross-client revokes")
	}

	// 8b. Rapid back-to-back rotation evicts older overlapped token A0 so at most 1 overlap token stays alive,
	// and a 6th-rotation-in-60s grace replay is exempt from 429 slow_down.
	now = now.Add(5 * time.Second)
	ref2Res, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {clientID}, "client_secret": {clientSecret}})
	if ref2Res.StatusCode != http.StatusOK {
		t.Fatalf("rapid refresh 2 failed: %d", ref2Res.StatusCode)
	}
	var tok2 map[string]any
	_ = json.NewDecoder(ref2Res.Body).Decode(&tok2)
	_ = ref2Res.Body.Close()
	a2, r2 := tok2["access_token"].(string), tok2["refresh_token"].(string)
	if mcpCheck(a0) != http.StatusUnauthorized {
		t.Fatalf("expected older overlap token A0 evicted on rapid back-to-back rotation")
	}
	if mcpCheck(a1) != http.StatusOK || mcpCheck(a2) != http.StatusOK {
		t.Fatalf("expected A1 (single overlap) and A2 (current) valid after rapid rotation")
	}
	// Saturate per-grant rotation window to MaxRotations and verify grace replay of r1 still returns 200 (A2, R2).
	mgr.mu.Lock()
	for grantID := range mgr.st.Grants {
		mgr.loginFails[rotationBucket+grantID] = loginBucket{Count: hubrules.MaxRotations, ResetAt: now.UnixMilli() + 60_000}
	}
	mgr.mu.Unlock()
	grace6Res, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {clientID}, "client_secret": {clientSecret}})
	if grace6Res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(grace6Res.Body)
		t.Fatalf("expected 200 grace replay at MaxRotations, got %d %s", grace6Res.StatusCode, string(b))
	}
	var tok2Grace map[string]any
	_ = json.NewDecoder(grace6Res.Body).Decode(&tok2Grace)
	_ = grace6Res.Body.Close()
	if tok2Grace["access_token"] != a2 || tok2Grace["refresh_token"] != r2 {
		t.Fatalf("6th-rotation grace replay returned wrong tokens")
	}

	// 9. After 60s overlap, A1 expires (401); A2 remains valid.
	now = now.Add(61 * time.Second)
	if mcpCheck(a1) != http.StatusUnauthorized {
		t.Fatalf("expected A1 expired after 60s overlap window")
	}
	if mcpCheck(a2) != http.StatusOK {
		t.Fatalf("expected A2 still valid")
	}

	// 10. Replay of R1 past 30s grace window revokes entire grant immediately (A2 -> 401).
	replayRes, _ := http.PostForm(srv.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {clientID}, "client_secret": {clientSecret}})
	if replayRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on out-of-window replay, got %d", replayRes.StatusCode)
	}
	_ = replayRes.Body.Close()
	if mcpCheck(a2) != http.StatusUnauthorized {
		t.Fatalf("expected A2 revoked after out-of-window replay")
	}
}

func TestCIMDRefusesLoopbackAndRedirects(t *testing.T) {
	hits := 0
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/redirect.json" {
			http.Redirect(w, r, "https://other.example/client.json", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"client_id":"https://client.example/client.json","client_name":"Test","redirect_uris":["https://client.example/cb"]}`))
	}))
	defer target.Close()

	mgr, err := NewManager(Config{CallerToken: "ef_caller_secret_token_for_tests_12345"})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	// Default CIMD dialer must reject loopback even if called directly.
	if _, err := mgr.cimdClient.Get(target.URL + "/client.json"); err == nil {
		t.Fatalf("expected default cimdClient to reject loopback target")
	}
	if got := mgr.findClient(context.Background(), "https://127.0.0.1/client.json", "https://hub.example"); got != nil {
		t.Fatalf("expected loopback client_id literal to be rejected, got %+v", got)
	}
	if got := mgr.findClient(context.Background(), "https://10.0.0.1/client.json", "https://hub.example"); got != nil {
		t.Fatalf("expected private client_id literal to be rejected, got %+v", got)
	}
	if hits != 0 {
		t.Fatalf("expected zero loopback requests, got %d", hits)
	}

	// Custom test CIMDHTTPClient must not follow redirects.
	redirectHits := 0
	rt := func(r *http.Request) (*http.Response, error) {
		redirectHits++
		if r.URL.Host == "client.example" && r.URL.Path == "/redirect.json" {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://other.example/client.json"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"client_id":"https://client.example/redirect.json","client_name":"Test","redirect_uris":["https://client.example/cb"]}`)),
			Request:    r,
		}, nil
	}
	redirectMgr, err := NewManager(Config{
		CallerToken:       "ef_caller_secret_token_for_tests_12345",
		RedirectAllowlist: []string{"client.example"},
		CIMDHTTPClient:    &http.Client{Transport: roundTripFunc(rt)},
	})
	if err != nil {
		t.Fatalf("NewManager redirect: %v", err)
	}
	if got := redirectMgr.findClient(context.Background(), "https://client.example/redirect.json", "https://hub.example"); got != nil {
		t.Fatalf("expected redirected CIMD fetch to be rejected, got %+v", got)
	}
	if redirectHits != 1 {
		t.Fatalf("expected exactly 1 HTTP request without following redirect, got %d", redirectHits)
	}
	// Verify default cimdClient sets Proxy: nil.
	if tr, ok := mgr.cimdClient.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("expected default cimdClient transport to disable Proxy")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
