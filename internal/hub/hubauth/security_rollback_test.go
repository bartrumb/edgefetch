package hubauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func TestIsTokenlessAndOriginContext(t *testing.T) {
	mTokenless, err := NewManager(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !mTokenless.IsTokenless() {
		t.Fatal("expected empty Manager to be tokenless")
	}
	var nilMgr *Manager
	if !nilMgr.IsTokenless() {
		t.Fatal("expected nil Manager to be tokenless")
	}

	mCaller, err := NewManager(Config{CallerToken: "secret-caller-token-1234"}) // gitleaks:allow
	if err != nil {
		t.Fatal(err)
	}
	if mCaller.IsTokenless() {
		t.Fatal("Manager with CallerToken must not be tokenless")
	}

	mMCP, err := NewManager(Config{McpToken: "secret-mcp-token-123456"}) // gitleaks:allow
	if err != nil {
		t.Fatal(err)
	}
	if mMCP.IsTokenless() {
		t.Fatal("Manager with McpToken must not be tokenless")
	}

	mGH, err := NewManager(Config{
		SessionSecret: "session-secret-at-least-16-chars",
		GitHub: GitHubConfig{
			ClientID:     "gh-client-id",
			ClientSecret: "gh-client-secret",
			OwnerID:      "42",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mGH.IsTokenless() {
		t.Fatal("Manager with GitHub OAuth configured must not be tokenless")
	}

	var nilCtx context.Context
	if got := OriginFromContext(nilCtx); got != "" {
		t.Fatalf("OriginFromContext(nil) = %q, want empty", got)
	}
	ctx := WithOrigin(context.Background(), "https://hub.example.com/")
	if got := OriginFromContext(ctx); got != "https://hub.example.com" {
		t.Fatalf("OriginFromContext = %q, want https://hub.example.com", got)
	}
}

func TestPrincipalEffectiveOwnerIDIncludesOwnerRole(t *testing.T) {
	ghOwnerOAuth := Principal{Authenticated: true, Kind: "oauth", UserID: "gh_42", Role: "owner", IsOwner: false}
	if got := ghOwnerOAuth.EffectiveOwnerID(); got != "owner" {
		t.Fatalf("GitHub owner OAuth EffectiveOwnerID = %q, want owner", got)
	}
	ghMember := Principal{Authenticated: true, Kind: "oauth", UserID: "gh_99", Role: "member", IsOwner: false}
	if got := ghMember.EffectiveOwnerID(); got != "gh_99" {
		t.Fatalf("GitHub member EffectiveOwnerID = %q, want gh_99", got)
	}
}

func TestAuthorizeCallerUsesProxyResolvedHTTPSOrigin(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m, err := NewManager(Config{
		SessionSecret: "proxy-https-session-secret-1234", // gitleaks:allow
		GitHub: GitHubConfig{
			ClientID:     "gh-client",
			ClientSecret: "gh-client-secret-0123456789", // gitleaks:allow
			OwnerID:      "77",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	user := GitHubUser{UserID: "gh_77", GitHubID: "77", GitHubLogin: "alice", Role: "owner", SessionEpoch: 1}
	m.st.Users[user.UserID] = user

	jwtTok, _, _, err := MintGitHubSessionJWT(m.signingSecret, user, now, adminSessionTTL)
	if err != nil {
		t.Fatal(err)
	}

	makeReq := func(method, originHdr string) *http.Request {
		req := httptest.NewRequest(method, "http://127.0.0.1:8787/v1/scrape", nil)
		req.Host = "hub.example.com"
		req.Header.Set("Cookie", CookieUserSecure+"="+jwtTok)
		if originHdr != "" {
			req.Header.Set("Origin", originHdr)
		}
		return req.WithContext(WithOrigin(req.Context(), "https://hub.example.com"))
	}

	decOK := m.AuthorizeCaller(makeReq(http.MethodPost, "https://hub.example.com"), "crawl:fetch", true, false)
	if !decOK.Allowed || decOK.Principal.Kind != "github" {
		t.Fatalf("expected proxied HTTPS same-origin GitHub POST allowed, got %+v", decOK)
	}

	decCross := m.AuthorizeCaller(makeReq(http.MethodPost, "https://evil.example.com"), "crawl:fetch", true, false)
	if decCross.Allowed || decCross.Status != http.StatusForbidden {
		t.Fatalf("expected cross-origin GitHub POST forbidden, got %+v", decCross)
	}
}

func TestSignInWithGitHubHandlesSaveFailureAndRollsBack(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ghAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":42,"login":"alice","avatar_url":"https://avatars.example/42"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ghAPI.Close()

	m, err := NewManager(Config{
		SessionSecret: "github-save-fail-secret-123456", // gitleaks:allow
		GitHub: GitHubConfig{
			ClientID:     "gh-id",
			ClientSecret: "gh-client-secret-0123456789", // gitleaks:allow
			OwnerID:      "42",
			APIBaseURL:   ghAPI.URL,
		},
		HTTPClient: ghAPI.Client(),
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	// Existing grant/user that must remain untouched on save failure.
	m.st.Users["gh_old"] = GitHubUser{UserID: "gh_old", GitHubID: "1", GitHubLogin: "old", Role: "member"}
	m.st.Grants["efg_keep"] = &OAuthGrant{GrantID: "efg_keep", UserID: "gh_old", ExpiresAt: now.Add(time.Hour).UnixMilli()}
	m.st.AccessTokens["tok_keep"] = oauthAccessToken{TokenHash: "tok_keep", GrantID: "efg_keep", UserID: "gh_old", ExpiresAt: now.Add(time.Hour).UnixMilli()}

	// Force os.Rename to fail inside saveLocked().
	m.stateFilePath = t.TempDir()

	_, refusal := m.signInWithGitHub(context.Background(), "gho_test_token", now) // gitleaks:allow
	if refusal == nil || refusal.Status != http.StatusInternalServerError || refusal.Outcome != "state_save_failed" {
		t.Fatalf("expected 500 state_save_failed refusal, got %+v", refusal)
	}
	if _, exists := m.st.Users["gh_42"]; exists {
		t.Fatal("failed save must roll back newly inserted GitHub user")
	}
	if g := m.st.Grants["efg_keep"]; g == nil || g.Revoked {
		t.Fatalf("failed save must preserve existing grants, got %+v", g)
	}
	if _, ok := m.st.AccessTokens["tok_keep"]; !ok {
		t.Fatal("failed save must preserve existing access tokens")
	}
}

func TestCheckGitHubStatePrunesAndPersistsRevokedSessions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	dir := t.TempDir()
	m, err := NewManager(Config{
		DataDir:       dir,
		SessionSecret: "github-state-persist-secret-1234", // gitleaks:allow
		GitHub: GitHubConfig{
			ClientID:     "gh-id",
			ClientSecret: "gh-client-secret-0123456789", // gitleaks:allow
			OwnerID:      "42",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	m.st.RevokedSessions["expired_entry"] = now.Add(-time.Minute).UnixMilli()
	m.st.RevokedSessions["live_entry"] = now.Add(time.Hour).UnixMilli()

	rawState, _ := json.Marshal(sealedGHState{
		State: "st-123", Nonce: "nonce-456", CodeVerifier: "verifier", ReturnTo: "/admin", Exp: now.Add(5 * time.Minute).UnixMilli(),
	})
	payloadB64 := base64.RawURLEncoding.EncodeToString(rawState)
	cookie := payloadB64 + "." + hmacB64URL("gh-oauth-state:"+m.signingSecret, payloadB64)

	req := httptest.NewRequest(http.MethodGet, "https://hub.example.com/admin/auth/github/callback?state=st-123&code=abc", nil)
	if _, refusal := m.checkGitHubState(req, cookie, now); refusal != nil {
		t.Fatalf("checkGitHubState unexpectedly refused: %+v", refusal)
	}
	if _, stillThere := m.st.RevokedSessions["expired_entry"]; stillThere {
		t.Fatal("expected expired RevokedSessions entry pruned")
	}
	if _, ok := m.st.RevokedSessions["live_entry"]; !ok {
		t.Fatal("expected live RevokedSessions entry preserved")
	}
	// Reload from disk to verify the used state nonce persisted across restarts.
	reloaded, err := NewManager(Config{
		DataDir:       dir,
		SessionSecret: "github-state-persist-secret-1234", // gitleaks:allow
		GitHub:        GitHubConfig{ClientID: "gh-id", ClientSecret: "gh-secret", OwnerID: "42"},
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, refusal := reloaded.checkGitHubState(req, cookie, now); refusal == nil || refusal.Outcome != "replayed_state_cookie" {
		t.Fatalf("expected replayed_state_cookie after restart, got %+v", refusal)
	}
}

func TestSaveLockedPrunesExpiredAndStaleRevokedGrants(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	dir := t.TempDir()
	m, err := NewManager(Config{
		DataDir:     dir,
		CallerToken: "owner-secret-token-0123456789", // gitleaks:allow
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	m.st.Grants["active"] = &OAuthGrant{GrantID: "active", UserID: "owner", ExpiresAt: now.Add(time.Hour).UnixMilli()}
	m.st.Grants["expired"] = &OAuthGrant{GrantID: "expired", UserID: "owner", ExpiresAt: now.Add(-time.Second).UnixMilli()}
	m.st.Grants["revoked_old"] = &OAuthGrant{GrantID: "revoked_old", UserID: "owner", ExpiresAt: now.Add(time.Hour).UnixMilli(), Revoked: true, RevokedAt: now.Add(-time.Minute).UnixMilli()}
	m.st.Grants["revoked_legacy"] = &OAuthGrant{GrantID: "revoked_legacy", UserID: "owner", ExpiresAt: now.Add(time.Hour).UnixMilli(), Revoked: true}
	m.st.AccessTokens["tok_expired"] = oauthAccessToken{TokenHash: "tok_expired", GrantID: "expired", ExpiresAt: now.Add(time.Hour).UnixMilli()}
	m.st.AccessTokens["tok_active"] = oauthAccessToken{TokenHash: "tok_active", GrantID: "active", ExpiresAt: now.Add(time.Hour).UnixMilli()}

	m.mu.Lock()
	if err := m.saveLocked(); err != nil {
		m.mu.Unlock()
		t.Fatalf("saveLocked: %v", err)
	}
	m.mu.Unlock()

	if _, ok := m.st.Grants["active"]; !ok {
		t.Fatal("active grant was pruned")
	}
	for _, gone := range []string{"expired", "revoked_old", "revoked_legacy"} {
		if _, ok := m.st.Grants[gone]; ok {
			t.Fatalf("expected grant %q pruned on saveLocked", gone)
		}
	}
	if _, ok := m.st.AccessTokens["tok_expired"]; ok {
		t.Fatal("expected dangling access token pruned")
	}
	if _, ok := m.st.AccessTokens["tok_active"]; !ok {
		t.Fatal("active access token was pruned")
	}
	if _, err := os.Stat(filepath.Join(dir, "state", "oauth_state.json")); err != nil {
		t.Fatalf("expected oauth_state.json written: %v", err)
	}
}

func TestRotateTokensConcurrentGraceAndSaveRollback(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m, err := NewManager(Config{
		CallerToken:  "owner-secret-token-0123456789", // gitleaks:allow
		PublicOrigin: "https://hub.example.com",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	clientID := "mcp_conf_1"
	clientSecret := "efs_super_secret_client_value_123456" // gitleaks:allow
	m.st.Clients[clientID] = OAuthClient{
		ClientID:                clientID,
		ClientName:              "ConfClient",
		RedirectURIs:            []string{"https://app.example.com/cb"},
		TokenEndpointAuthMethod: "client_secret_post",
		ClientSecretHash:        sha256B64URL(clientSecret),
		CreatedAt:               now.UnixMilli(),
	}
	g := &OAuthGrant{
		GrantID: "efg_conf_1", ClientID: clientID, ClientName: "ConfClient", UserID: "owner", Role: "owner",
		Scopes: []string{"crawl:read"}, Resource: "https://hub.example.com/mcp", CreatedAt: now.UnixMilli(),
	}
	m.mu.Lock()
	r1 := m.issueRefreshTokenLocked(g, now.UnixMilli(), "")
	a1 := m.issueAccessTokenLocked(g, now.UnixMilli(), "")
	m.st.Grants[g.GrantID] = g
	m.mu.Unlock()

	// 1. Save failure rolls back grant & access token state completely.
	m.stateFilePath = t.TempDir()
	origGen := g.CurrentGen
	origHash := g.RefreshSecretHash
	origATCount := len(m.st.AccessTokens)
	_, rotErr := m.rotateTokens(map[string]string{
		"refresh_token": r1, "client_id": clientID, "client_secret": clientSecret,
	})
	if rotErr == nil || rotErr.Status != http.StatusInternalServerError {
		t.Fatalf("expected 500 on save failure, got %+v", rotErr)
	}
	m.mu.Lock()
	afterFail := m.st.Grants[g.GrantID]
	if afterFail.CurrentGen != origGen || afterFail.RefreshSecretHash != origHash {
		m.mu.Unlock()
		t.Fatalf("grant mutated on save failure: gen=%d want %d", afterFail.CurrentGen, origGen)
	}
	if _, ok := m.st.AccessTokens[sha256B64URL(a1)]; !ok || len(m.st.AccessTokens) != origATCount {
		m.mu.Unlock()
		t.Fatalf("access tokens mutated on save failure: count=%d want %d", len(m.st.AccessTokens), origATCount)
	}
	m.mu.Unlock()

	// 2. Concurrent refresh race for confidential client: both succeed with identical tokens!
	m.stateFilePath = ""
	const workers = 6
	results := make([]issuedTokens, workers)
	errs := make([]*hubrules.OAuthError, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = m.rotateTokens(map[string]string{
				"refresh_token": r1, "client_id": clientID, "client_secret": clientSecret,
			})
		}(i)
	}
	close(start)
	wg.Wait()

	rotatedCount, graceCount := 0, 0
	var wantAccess, wantRefresh string
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d failed concurrent confidential refresh: %+v", i, errs[i])
		}
		if results[i].outcome == "rotated" {
			rotatedCount++
		} else if results[i].outcome == "rotated_grace" {
			graceCount++
		}
		if wantAccess == "" {
			wantAccess, wantRefresh = results[i].access, results[i].refresh
		} else if results[i].access != wantAccess || results[i].refresh != wantRefresh {
			t.Fatalf("worker %d got mismatched tokens: (%q, %q) != (%q, %q)", i, results[i].access, results[i].refresh, wantAccess, wantRefresh)
		}
	}
	if rotatedCount != 1 || graceCount != workers-1 {
		t.Fatalf("expected 1 rotated and %d rotated_grace, got %d and %d", workers-1, rotatedCount, graceCount)
	}
}

func TestAdminGrantRevokeAndMcpDeleteRollbackOnSaveError(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m, err := NewManager(Config{
		CallerToken: "owner-token-0123456789", // gitleaks:allow
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	m.stateFilePath = t.TempDir()
	later := now.Add(time.Hour).UnixMilli()

	// Grant + access token rollback on HandleAdminGrantsRevoke failure.
	m.st.Grants["grant-rb"] = &OAuthGrant{GrantID: "grant-rb", UserID: "owner", ExpiresAt: later}
	m.st.AccessTokens["at-rb"] = oauthAccessToken{TokenHash: "at-rb", GrantID: "grant-rb", UserID: "owner", ExpiresAt: later}
	code, out := askAdmin(t, m, ownerSession, func(w http.ResponseWriter, r *http.Request, s verifiedSession) {
		m.HandleAdminGrantsRevoke(w, r, s, false)
	}, `{"grantId":"grant-rb"}`)
	if code != http.StatusInternalServerError || out["error"] != "state_persist_failed" {
		t.Fatalf("HandleAdminGrantsRevoke: code=%d out=%v", code, out)
	}
	if m.st.Grants["grant-rb"].Revoked {
		t.Fatal("grant remained revoked after saveLocked error")
	}
	if _, ok := m.st.AccessTokens["at-rb"]; !ok {
		t.Fatal("access token was not restored after saveLocked error")
	}

	// Connected MCP server rollback on DELETE failure.
	m.st.McpServers["owner|linear"] = mcpfed.StoredMCPServerRow{ID: "mcp_1", UserID: "owner", Slug: "linear", RemoteURL: "https://mcp.example.com/mcp"}
	rec := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "http://127.0.0.1/admin/api/mcp/servers/linear", nil)
	m.HandleAdminMcpServers(rec, delReq, ownerSession, "http://127.0.0.1", false)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("DELETE mcp server status=%d, want 500", rec.Code)
	}
	if _, ok := m.st.McpServers["owner|linear"]; !ok {
		t.Fatal("MCP server row was not restored after saveLocked error")
	}

	// OAuth /oauth/revoke rollback on save failure.
	rawAT := "efa_revoke_rollback_token_123456" // gitleaks:allow
	m.st.AccessTokens[sha256B64URL(rawAT)] = oauthAccessToken{TokenHash: sha256B64URL(rawAT), GrantID: "grant-rb", UserID: "owner", ExpiresAt: later}
	revRec := httptest.NewRecorder()
	form := url.Values{"token": {rawAT}}
	revReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/oauth/revoke", strings.NewReader(form.Encode()))
	revReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	m.HandleRevoke(revRec, revReq)
	if revRec.Code != http.StatusInternalServerError {
		t.Fatalf("HandleRevoke status=%d, want 500", revRec.Code)
	}
	if m.st.Grants["grant-rb"].Revoked {
		t.Fatal("HandleRevoke left grant revoked after saveLocked error")
	}
	if _, ok := m.st.AccessTokens[sha256B64URL(rawAT)]; !ok {
		t.Fatal("HandleRevoke did not restore access token after saveLocked error")
	}
}
