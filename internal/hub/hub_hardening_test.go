package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
)

func TestTokenlessModeDisabledForGitHubOnlyAndMcpTokenEnv(t *testing.T) {
	// 1. GitHub-only hub (no CallerToken, no McpToken) is NOT tokenless.
	sGH := NewServer(Config{
		SessionSecret: "github-only-session-secret-1234", // gitleaks:allow
		PublicOrigin:  "https://hub.example.com",
		GitHub: hubauth.GitHubConfig{
			ClientID:     "gh-client",
			ClientSecret: "gh-client-secret-0123456789", // gitleaks:allow
			OwnerID:      "42",
		},
	})
	defer sGH.Close()

	recRoot := httptest.NewRecorder()
	reqRoot := httptest.NewRequest(http.MethodGet, "https://hub.example.com/", nil)
	reqRoot.Host = "hub.example.com"
	sGH.ServeHTTP(recRoot, reqRoot)
	if recRoot.Code != http.StatusUnauthorized {
		t.Fatalf("GitHub-only hub root GET: status=%d, want 401 (must not serve tokenless launchpad or reject non-loopback host with 403)", recRoot.Code)
	}

	// 2. MCP_TOKEN resolved via Getenv persists to s.cfg.McpToken and disables tokenless mode.
	mcpSecret := "ef_mcp_env_secret_token_987654321" // gitleaks:allow
	sMCP := NewServer(Config{
		Getenv: func(k string) string {
			if k == "MCP_TOKEN" {
				return mcpSecret
			}
			return ""
		},
	})
	defer sMCP.Close()

	if sMCP.cfg.McpToken != mcpSecret {
		t.Fatalf("expected s.cfg.McpToken persisted from Getenv, got %q", sMCP.cfg.McpToken)
	}
	recUnauth := httptest.NewRecorder()
	reqUnauth := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	reqUnauth.Header.Set("Content-Type", "application/json")
	sMCP.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("MCP_TOKEN-only hub unauthenticated /mcp: status=%d, want 401", recUnauth.Code)
	}

	recAuth := httptest.NewRecorder()
	reqAuth := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	reqAuth.Header.Set("Content-Type", "application/json")
	reqAuth.Header.Set("Authorization", "Bearer "+mcpSecret)
	sMCP.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusOK {
		t.Fatalf("MCP_TOKEN-only hub authenticated /mcp: status=%d body=%s", recAuth.Code, recAuth.Body.String())
	}
}

func TestPublicOriginAndForwardedProtoTrustGating(t *testing.T) {
	h := NewRouteHandler(RouteDeps{})

	// Context origin wins over everything else.
	reqCtx := httptest.NewRequest(http.MethodGet, "http://evil.example/v1/scrape", nil)
	reqCtx.Host = "evil.example"
	reqCtx = reqCtx.WithContext(hubauth.WithOrigin(reqCtx.Context(), "https://trusted.example/"))
	if got := h.publicOriginOf(reqCtx); got != "https://trusted.example" {
		t.Fatalf("publicOriginOf(ctx) = %q, want https://trusted.example", got)
	}

	// Without context or PublicOrigin, non-loopback Host and X-Forwarded-Proto are never reflected.
	reqSpoof := httptest.NewRequest(http.MethodGet, "http://rebind.evil/mcp", nil)
	reqSpoof.Host = "rebind.evil"
	reqSpoof.Header.Set("X-Forwarded-Proto", "https")
	if got := h.publicOriginOf(reqSpoof); got != "http://127.0.0.1" {
		t.Fatalf("publicOriginOf(spoofed) = %q, want http://127.0.0.1", got)
	}

	// Loopback host fallback is allowed, still ignoring untrusted X-Forwarded-Proto.
	reqLoop := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/mcp", nil)
	reqLoop.Host = "127.0.0.1:8787"
	reqLoop.Header.Set("X-Forwarded-Proto", "https")
	if got := h.publicOriginOf(reqLoop); got != "http://127.0.0.1:8787" {
		t.Fatalf("publicOriginOf(loopback) = %q, want http://127.0.0.1:8787", got)
	}

	// requestFullURLWithTrust gates X-Forwarded-Proto on trustProxy.
	reqURL := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil)
	reqURL.Host = "hub.example.com"
	reqURL.Header.Set("X-Forwarded-Proto", "https")
	if got := requestFullURLWithTrust(reqURL, false); got != "http://hub.example.com/v1/capabilities" {
		t.Fatalf("requestFullURLWithTrust(false) = %q", got)
	}
	if got := requestFullURLWithTrust(reqURL, true); got != "https://hub.example.com/v1/capabilities" {
		t.Fatalf("requestFullURLWithTrust(true) = %q", got)
	}

	// /.well-known/edgefetch-bot.json gates X-Forwarded-Proto on s.cfg.TrustProxy.
	testJWKs := []botauth.PublicJWK{{Kid: "k1", Kty: "OKP", Crv: "Ed25519", X: "AAAA"}}
	sUntrusted := NewServer(Config{TrustProxy: false, BotPublicJWKs: testJWKs})
	defer sUntrusted.Close()
	recBot1 := httptest.NewRecorder()
	reqBot1 := httptest.NewRequest(http.MethodGet, "http://hub.example.com/.well-known/edgefetch-bot.json", nil)
	reqBot1.Host = "hub.example.com"
	reqBot1.Header.Set("X-Forwarded-Proto", "https")
	sUntrusted.ServeHTTP(recBot1, reqBot1)
	if !strings.Contains(recBot1.Body.String(), `"http://hub.example.com/.well-known/http-message-signatures-directory"`) {
		t.Fatalf("untrusted proxy should keep http scheme, got: %s", recBot1.Body.String())
	}

	sTrusted := NewServer(Config{TrustProxy: true, BotPublicJWKs: testJWKs})
	defer sTrusted.Close()
	recBot2 := httptest.NewRecorder()
	reqBot2 := httptest.NewRequest(http.MethodGet, "http://hub.example.com/.well-known/edgefetch-bot.json", nil)
	reqBot2.Host = "hub.example.com"
	reqBot2.Header.Set("X-Forwarded-Proto", "https")
	sTrusted.ServeHTTP(recBot2, reqBot2)
	if !strings.Contains(recBot2.Body.String(), `"https://hub.example.com/.well-known/http-message-signatures-directory"`) {
		t.Fatalf("trusted proxy should honor https scheme, got: %s", recBot2.Body.String())
	}
}

func TestOwnerRoleEffectiveOwnerIDAndSearchSpend(t *testing.T) {
	ghOwnerOAuth := AuthPrincipal{
		Authenticated: true,
		Kind:          "oauth",
		UserID:        "gh_42",
		Role:          "owner",
		Scopes:        []string{"crawl:read"},
		IsOwner:       false,
	}
	if got := ghOwnerOAuth.EffectiveOwnerID(); got != "owner" {
		t.Fatalf("AuthPrincipal EffectiveOwnerID = %q, want owner", got)
	}

	h := NewRouteHandler(RouteDeps{})
	reqOwner := httptest.NewRequest(http.MethodGet, "/v1/search/spend?days=7", nil)
	reqOwner = reqOwner.WithContext(WithPrincipal(reqOwner.Context(), ghOwnerOAuth))
	recOwner := httptest.NewRecorder()
	h.HandleSearchSpend(recOwner, reqOwner)
	if recOwner.Code != http.StatusOK {
		t.Fatalf("GitHub owner OAuth /v1/search/spend status=%d body=%s", recOwner.Code, recOwner.Body.String())
	}

	member := AuthPrincipal{
		Authenticated: true,
		Kind:          "oauth",
		UserID:        "gh_99",
		Role:          "member",
		Scopes:        []string{"crawl:read"},
		IsOwner:       false,
	}
	reqMem := httptest.NewRequest(http.MethodGet, "/v1/search/spend?days=7", nil)
	reqMem = reqMem.WithContext(WithPrincipal(reqMem.Context(), member))
	recMem := httptest.NewRecorder()
	h.HandleSearchSpend(recMem, reqMem)
	if recMem.Code != http.StatusForbidden {
		t.Fatalf("member /v1/search/spend status=%d, want 403", recMem.Code)
	}
}

func TestLLMTransportRedactsURLSecretInOTLPSpan(t *testing.T) {
	col := newOTLPCollectorStub(t)
	exp := col.newExporter("edgefetch-test")

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer llmSrv.Close()

	h := NewRouteHandler(RouteDeps{
		OperatorClient: llmSrv.Client(),
		OtelExporter:   exp,
	})
	transport := h.llmTransportFor(context.Background(), agentloop.ResolvedLLMConfig{
		BaseURL:            llmSrv.URL,
		Model:              "gemini-2.5-flash",
		UseSafePublicFetch: false,
		IsOfflineLocal:     true,
	})
	secretKey := "AIzaSuperSecretKeyValue999" // gitleaks:allow
	_, err := transport(context.Background(), agentloop.LLMTransportRequest{
		Provider: "gemini",
		Model:    "gemini-2.5-flash",
		HTTP: &agentloop.ProviderHTTPRequest{
			Kind:     "http",
			Method:   http.MethodPost,
			Endpoint: llmSrv.URL + "/v1beta/models/gemini:generateContent?key=" + secretKey,
			Body:     `{}`,
		},
	})
	if err != nil {
		t.Fatalf("llmTransportFor: %v", err)
	}
	_ = exp.Close()

	spans, combined := col.snapshot()
	if strings.Contains(combined, secretKey) {
		t.Fatalf("OTLP span leaked LLM query API key: %s", combined)
	}
	foundSpan := false
	for _, sp := range spans {
		if sp.Name == "edgefetch.llm.turn" {
			foundSpan = true
			if gotURL, _ := sp.Attributes["url.full"].(string); !strings.Contains(gotURL, "/v1beta/models/gemini:generateContent") || strings.Contains(gotURL, secretKey) {
				t.Fatalf("unexpected url.full attribute: %q", gotURL)
			}
		}
	}
	if !foundSpan {
		t.Fatalf("expected edgefetch.llm.turn span in %+v", spans)
	}
}

func TestLockKeyedHostRefCountPreventsEvictionRace(t *testing.T) {
	h := NewRouteHandler(RouteDeps{})
	var inFlight atomic.Int32
	var overlap atomic.Bool

	const targetHost = "target.api.example"
	var wg sync.WaitGroup

	// Concurrent churners exceed maxTrackedKeyedHosts to trigger map eviction continuously.
	stopChurn := make(chan struct{})
	for c := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stopChurn:
					return
				default:
				}
				host := "churn-" + string(rune('a'+worker)) + "-" + string(rune('0'+(i%600))) + ".example"
				u := h.lockKeyedHost(host)
				u()
			}
		}(c)
	}

	// Contenders on targetHost must NEVER execute concurrently even under eviction pressure.
	var contenders sync.WaitGroup
	for range 8 {
		contenders.Add(1)
		go func() {
			defer contenders.Done()
			for range 40 {
				unlock := h.lockKeyedHost(targetHost)
				if inFlight.Add(1) > 1 {
					overlap.Store(true)
				}
				time.Sleep(100 * time.Microsecond)
				inFlight.Add(-1)
				unlock()
			}
		}()
	}
	contenders.Wait()
	close(stopChurn)
	wg.Wait()

	if overlap.Load() {
		t.Fatal("detected concurrent entry into same keyed host lock during eviction")
	}
}

func TestQueryConnectedServersReturns503OnStorageError(t *testing.T) {
	h := NewRouteHandler(RouteDeps{
		ListConnectedMcp: func(context.Context, string) ([]ConnectedMcpConfig, error) {
			return nil, errors.New("vault decrypt failed")
		},
	})
	p := AuthPrincipal{Authenticated: true, Kind: "owner", UserID: "owner", Role: "owner", Scopes: []string{"mcp:call"}, IsOwner: true}
	reply := h.queryConnectedServers(context.Background(), map[string]any{"action": "list_connected"}, p, "")
	if reply == nil || reply.Status != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 storage_unavailable, got %+v", reply)
	}
	errCode, _ := reply.Body.GetString("error")
	if errCode != "storage_unavailable" {
		t.Fatalf("expected error=storage_unavailable, got %q", errCode)
	}
}

func TestHandleAgentArtifactPutVerifiesBeforeCachingBlob(t *testing.T) {
	const agentTok = "agent-secret-token-0123456789"
	s := NewServer(Config{AgentToken: agentTok})
	defer s.Close()

	s.mu.Lock()
	s.pending["job_art_1"] = &pendingJob{
		jobID:         "job_art_1",
		jobNonce:      "nonce_art_1",
		siteID:        "site-1",
		uploadedBlobs: make(map[string]bool),
		doneCh:        make(chan jobOutcome, 1),
	}
	s.mu.Unlock()

	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	_, _ = zw.Write([]byte("real payload"))
	_ = zw.Close()
	gzBytes := gzBuf.Bytes()
	blobSum := sha256.Sum256(gzBytes)
	blobSHA := hex.EncodeToString(blobSum[:])
	wrongContentSHA := strings.Repeat("a", 64)

	req := httptest.NewRequest(http.MethodPut, "/agent/artifacts/"+blobSHA, bytes.NewReader(gzBytes))
	req.Header.Set("Authorization", "Bearer "+agentTok)
	req.Header.Set("X-Agent-Site", "site-1")
	req.Header.Set("X-Job-Id", "job_art_1")
	req.Header.Set("X-Job-Nonce", "nonce_art_1")
	req.Header.Set("X-Content-Sha256", wrongContentSHA)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on content SHA mismatch, got %d body=%s", rec.Code, rec.Body.String())
	}
	s.mu.Lock()
	_, cached := s.blobs[blobSHA]
	s.mu.Unlock()
	if cached {
		t.Fatal("mismatched artifact must not populate s.blobs")
	}
}

func TestEphemeralWikipediaChildSitemapSkipsCache(t *testing.T) {
	host := "ephemeral-test.wikipedia.org"
	h := NewRouteHandler(RouteDeps{
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:          call.Requests[0].ID,
					URL:         call.Requests[0].URL,
					FinalURL:    call.Requests[0].URL,
					Status:      http.StatusOK,
					Outcome:     classify.OutcomeOK,
					ContentType: "application/xml",
					Body:        `<urlset><url><loc>https://ephemeral-test.wikipedia.org/wiki/Ada_Lovelace</loc></url></urlset>`,
				}},
			}, "hub", http.StatusOK, nil
		},
	})
	rootU, _ := url.Parse("https://" + host + "/")
	m := h.newSiteMap(rootU, mapOptions{limit: 10, ephemeral: true}, nil)
	m.childSitemaps = []string{"https://" + host + "/sitemap-1.xml"}
	m.readChildSitemaps(context.Background())

	if m.found.size() == 0 {
		t.Fatal("expected child sitemap pages to be discovered for the ephemeral response")
	}
	if got := getCachedWikipediaSitemapURLs(host, time.Now()); len(got) != 0 {
		t.Fatalf("ephemeral map populated Wikipedia sitemap cache: %v", got)
	}
}

func TestHandleMCPRecordsEventToStore(t *testing.T) {
	s := NewServer(Config{})
	defer s.Close()

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents","arguments":{}}}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/mcp", strings.NewReader(body))
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("MCP list_agents status=%d body=%s", rec.Code, rec.Body.String())
	}

	events := s.store.ListPortalEvents(50, 50)
	found := false
	for _, ev := range events {
		if ev["event"] == "mcp_tool_call" {
			found = true
			break
		}
	}
	if !found {
		raw, _ := json.Marshal(events)
		t.Fatalf("expected mcp_tool_call recorded in store events, got: %s", raw)
	}
}

func TestServerCloseDisconnectsAgentsConcurrentlyWithBoundedTimeout(t *testing.T) {
	origTimeout := wsCloseGraceTimeout
	wsCloseGraceTimeout = 120 * time.Millisecond
	defer func() { wsCloseGraceTimeout = origTimeout }()

	const agentTok = "agent-secret-close-0123456789"
	s := NewServer(Config{AgentToken: agentTok})
	ts := httptest.NewServer(s)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"
	const numAgents = 4
	conns := make([]*websocket.Conn, 0, numAgents)
	for i := range numAgents {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		hdr := http.Header{
			"Authorization": []string{"Bearer " + agentTok},
			"X-Agent-Site":  []string{"hang-site-" + string(rune('a'+i))},
		}
		c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
		cancel()
		if err != nil {
			t.Fatalf("dial agent %d: %v", i, err)
		}
		// Intentionally do NOT read from c so the peer never completes the close handshake.
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			_ = c.CloseNow()
		}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.agents)
		s.mu.Unlock()
		if n == numAgents {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	if err := s.Close(); err != nil {
		t.Fatalf("Server.Close: %v", err)
	}
	elapsed := time.Since(start)
	// Sequential closing of 4 unresponsive peers would take >= 4 * 120ms = 480ms.
	// Concurrent closing should finish well under 400ms.
	if elapsed >= 450*time.Millisecond {
		t.Fatalf("Server.Close took %v for %d unresponsive agents; expected concurrent bounded close", elapsed, numAgents)
	}
}
