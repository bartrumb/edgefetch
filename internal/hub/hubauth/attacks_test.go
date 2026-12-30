package hubauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

const testCallerToken = "ef_caller_secret_token_for_tests_12345"

func refreshWith(t *testing.T, baseURL, token, clientID string) (int, map[string]any) {
	t.Helper()
	res, err := http.PostForm(baseURL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {clientID}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	return res.StatusCode, body
}

func TestRefreshTokenSecretComesFirst(t *testing.T) {
	_, srv := newTestServer(t, Config{})
	clientID, _, _, _, first := runPKCEFlow(t, srv.URL, testCallerToken, "crawl:read")
	old := first["refresh_token"].(string)
	status, second := refreshWith(t, srv.URL, old, clientID)
	if status != http.StatusOK || second["resource"] != srv.URL+"/mcp" {
		t.Fatalf("%d %v", status, second)
	}
	grant := strings.SplitN(old, ".", 2)[0]
	for why, token := range map[string]string{
		"a guessed old secret": grant + ".1.anything",
		"a changed signature":  old[:len(old)-1] + "!",
		"a future generation":  grant + ".9." + strings.SplitN(old, ".", 3)[2],
	} {
		if status, _ := refreshWith(t, srv.URL, token, clientID); status != http.StatusBadRequest {
			t.Errorf("%s: %d", why, status)
		}
	}
	if status, _ := refreshWith(t, srv.URL, old, "mcp_other"); status != http.StatusBadRequest {
		t.Errorf("wrong client: %d", status)
	}
	status, third := refreshWith(t, srv.URL, second["refresh_token"].(string), clientID)
	if status != http.StatusOK {
		t.Fatalf("a guess or a wrong client ended the grant: %d", status)
	}
	// The first token is two generations old by now, and still recognised.
	_, _ = refreshWith(t, srv.URL, old, clientID)
	if status, _ := refreshWith(t, srv.URL, third["refresh_token"].(string), clientID); status != http.StatusBadRequest {
		t.Errorf("a replay must end the grant: %d", status)
	}
}

func TestRefreshTokenOfEarlierVersions(t *testing.T) {
	mgr, srv := newTestServer(t, Config{})
	exp := time.Now().Add(time.Hour).UnixMilli()
	mgr.st.Grants["efg_old"] = &OAuthGrant{GrantID: "efg_old", ClientID: "mcp_1", UserID: "owner", Role: "owner", Scopes: DefaultScopes, Resource: srv.URL + "/mcp", CurrentGen: 4, RefreshSecretHash: sha256B64URL("secret4"), ExpiresAt: exp}
	if status, _ := refreshWith(t, srv.URL, "efr_efg_old.3.unknown", "mcp_1"); status != http.StatusBadRequest {
		t.Errorf("unknown secret: %d", status)
	}
	status, next := refreshWith(t, srv.URL, "efr_efg_old.4.secret4", "mcp_1")
	if status != http.StatusOK {
		t.Fatalf("a token issued before the upgrade stopped working: %d %v", status, next)
	}
	_, _ = refreshWith(t, srv.URL, "efr_efg_old.4.secret4", "mcp_1")
	if !mgr.st.Grants["efg_old"].Revoked {
		t.Error("replaying it must end the grant")
	}
}

func TestRefreshRateLimit(t *testing.T) {
	_, srv := newTestServer(t, Config{})
	clientID, _, _, _, tok := runPKCEFlow(t, srv.URL, testCallerToken, "crawl:read")
	for i := range 6 {
		var status int
		if status, tok = refreshWith(t, srv.URL, tok["refresh_token"].(string), clientID); status != http.StatusOK {
			t.Fatalf("refresh %d: %d", i+1, status)
		}
	}
	if status, body := refreshWith(t, srv.URL, tok["refresh_token"].(string), clientID); status != http.StatusTooManyRequests || body["error"] != "slow_down" {
		t.Errorf("seventh refresh in a minute: %d %v", status, body)
	}
}

func TestAccessTokenWorksOnlyAtItsHub(t *testing.T) {
	mgr, srv := newTestServer(t, Config{})
	_, _, _, _, tok := runPKCEFlow(t, srv.URL, testCallerToken, "crawl:read")
	ask := func(origin string) int {
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+tok["access_token"].(string))
		return mgr.AuthorizeCaller(r.WithContext(WithOrigin(r.Context(), origin)), "crawl:read", true, false).Status
	}
	if ask(srv.URL) != http.StatusOK || ask("https://other.example.com") != http.StatusUnauthorized || ask("") != http.StatusUnauthorized {
		t.Error("the audience of an access token is not checked")
	}
}

func TestCallerTokenExtractionAndLength(t *testing.T) {
	mgr, _ := newTestServer(t, Config{CallerToken: testCallerToken, McpToken: "short-token"})
	for _, tc := range []struct {
		auth, key string
		want      int
	}{
		{"Basic dXNlcjpwYXNz", testCallerToken, http.StatusOK},
		{"", testCallerToken, http.StatusOK},
		{"bearer " + testCallerToken, "", http.StatusOK},
		{"Bearer wrong", testCallerToken, http.StatusUnauthorized},
		{"Bearer short-token", "", http.StatusUnauthorized},
		{"Basic dXNlcjpwYXNz", "", http.StatusUnauthorized},
		{"", "", http.StatusUnauthorized},
	} {
		r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
		r.Header.Set("Authorization", tc.auth)
		r.Header.Set("X-Api-Key", tc.key)
		if got := mgr.AuthorizeCaller(r, "", true, false).Status; got != tc.want {
			t.Errorf("%q %q: %d, want %d", tc.auth, tc.key, got, tc.want)
		}
	}
}

func TestShortSessionSecretRefusesToStart(t *testing.T) {
	if _, err := NewManager(Config{CallerToken: testCallerToken, SessionSecret: strings.Repeat("s", 23)}); err == nil {
		t.Error("a SESSION_SECRET that is too short was accepted")
	}
	if _, err := NewManager(Config{CallerToken: testCallerToken, SessionSecret: strings.Repeat("s", 24)}); err != nil {
		t.Error(err)
	}
}

// postLogin sends the login form. All requests of a test come from one address.
func postLogin(t *testing.T, baseURL, contentType, body string) int {
	t.Helper()
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noRedir.Post(baseURL+"/admin/login", contentType, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func TestOwnerTokenIsNotLockedOut(t *testing.T) {
	_, srv := newTestServer(t, Config{})
	const form = "application/x-www-form-urlencoded"
	for range 7 {
		postLogin(t, srv.URL, form, "token=wrong")
	}
	if got := postLogin(t, srv.URL, form, "token=wrong"); got != http.StatusTooManyRequests {
		t.Errorf("guessing: %d", got)
	}
	if got := postLogin(t, srv.URL, form, "token=wrong&token="+testCallerToken); got != http.StatusBadRequest {
		t.Errorf("two tokens: %d", got)
	}
	if got := postLogin(t, srv.URL, "application/json", "{"); got != http.StatusBadRequest {
		t.Errorf("malformed JSON: %d", got)
	}
	// Lockout is checked before verifying the secret, so even the right token gets 429 while locked.
	if got := postLogin(t, srv.URL, form, "token="+testCallerToken); got != http.StatusTooManyRequests {
		t.Errorf("the right token from a locked address: %d, want 429", got)
	}
}

func TestGitHubCallbackLimit(t *testing.T) {
	_, srv := newTestServer(t, Config{GitHub: GitHubConfig{ClientID: "c", ClientSecret: strings.Repeat("s", 24), OwnerID: "1"}})
	last := 0
	for range 11 {
		res, err := http.Get(srv.URL + "/admin/auth/github/callback?code=a&state=b")
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		last = res.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("eleventh failed callback: %d", last)
	}
}

func TestClosedAPIConnectorIsNotSaved(t *testing.T) {
	mgr, _ := newTestServer(t, Config{})
	for _, body := range []string{
		`{"name":"LinkedIn","remoteUrl":"https://tools.example.com/mcp","bearerToken":"secret"}`,
		`{"name":"x","remoteUrl":"https://server.smithery.ai/x/mcp","bearerToken":"secret"}`,
	} {
		w := httptest.NewRecorder()
		mgr.handleUpsertMcpServer(w, httptest.NewRequest(http.MethodPost, "/admin/api/mcp/connect", strings.NewReader(body)), "owner", "https://hub.example.com", true)
		if w.Code != http.StatusForbidden || len(mgr.st.McpServers) != 0 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
		w = httptest.NewRecorder()
		mgr.cfg.Callbacks.TestConnector = func(context.Context, Principal, string, *ConnectedMcpServer) (map[string]any, int) {
			t.Error("the server was contacted")
			return map[string]any{}, http.StatusOK
		}
		mgr.HandleAdminMcpTest(w, httptest.NewRequest(http.MethodPost, "/admin/api/mcp/test", strings.NewReader(body)), verifiedSession{Principal: Principal{UserID: "owner"}}, "https://hub.example.com", true)
		if w.Code != http.StatusForbidden {
			t.Errorf("test of %s: %d %s", body, w.Code, w.Body)
		}
	}

	// Saved connectors must also be refused when the request flags them untrusted (bool or string) or the stored row is untrusted.
	mgr.mu.Lock()
	mgr.st.McpServers["owner:good-srv"] = mcpfed.StoredMCPServerRow{
		ID: "srv_1", UserID: "owner", Slug: "good-srv", Name: "Good",
		RemoteURL: "https://mcp.example.com/mcp", RemoteOrigin: "https://mcp.example.com",
	}
	mgr.st.McpServers["owner:untrusted-srv"] = mcpfed.StoredMCPServerRow{
		ID: "srv_2", UserID: "owner", Slug: "untrusted-srv", Name: "Stored Untrusted",
		RemoteURL: "https://mcp.example.com/mcp", RemoteOrigin: "https://mcp.example.com",
		Untrusted: true,
	}
	mgr.mu.Unlock()
	for _, body := range []string{
		`{"slug":"good-srv","untrusted":true}`,
		`{"slug":"good-srv","untrusted":"true"}`,
		`{"slug":"good-srv","untrusted":"1"}`,
		`{"slug":"untrusted-srv"}`,
	} {
		w := httptest.NewRecorder()
		mgr.HandleAdminMcpTest(w, httptest.NewRequest(http.MethodPost, "/admin/api/mcp/test", strings.NewReader(body)), verifiedSession{Principal: Principal{UserID: "owner"}}, "https://hub.example.com", true)
		if w.Code != http.StatusForbidden {
			t.Errorf("saved test %s: got %d %s, want 403", body, w.Code, w.Body)
		}
	}
}

func TestBrokenAdminRequestsChangeNothing(t *testing.T) {
	cleared := []string{}
	mgr, _ := newTestServer(t, Config{Callbacks: Callbacks{
		ClearAffinities: func(_ context.Context, site string) error { cleared = append(cleared, site); return nil },
	}})
	owner := verifiedSession{Principal: Principal{UserID: "owner", IsOwner: true}}
	for body, want := range map[string]int{
		`{"siteId":`: 400, `[]`: 400, `null`: 400, `{"siteId":5}`: 400, `{"siteId":"a","siteId":"b"}`: 400, `{"siteId":"nas"}`: 200, ``: 200,
	} {
		w := httptest.NewRecorder()
		mgr.HandleAdminAffinityClear(w, httptest.NewRequest(http.MethodPost, "/admin/api/affinity/clear", strings.NewReader(body)), owner, true)
		if w.Code != want {
			t.Errorf("affinity %q: %d, want %d", body, w.Code, want)
		}
		w = httptest.NewRecorder()
		mgr.HandleAdminGrantsRevoke(w, httptest.NewRequest(http.MethodPost, "/admin/api/grants/revoke", strings.NewReader(body)), owner, true)
		if w.Code != 400 {
			t.Errorf("grants %q: %d", body, w.Code)
		}
	}
	if len(cleared) != 2 {
		t.Errorf("a broken request cleared cooldowns: %q", cleared)
	}
}
