package hubauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func askAdmin(t *testing.T, m *Manager, sess verifiedSession, serve func(http.ResponseWriter, *http.Request, verifiedSession), body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	serve(rec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/", strings.NewReader(body)), sess)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return rec.Code, out
}

var (
	ownerSession  = verifiedSession{Principal: Principal{Authenticated: true, Role: "owner", IsOwner: true}}
	memberSession = verifiedSession{Principal: Principal{Authenticated: true, Role: "member", UserID: "gh_2", GitHubLogin: "bob"}}
)

func TestAdminStateUsersAndMembers(t *testing.T) {
	m, err := NewManager(Config{CallerToken: "owner-token-0123456789", DisableUpdateCheck: true, Callbacks: Callbacks{
		GetAdminState: func(context.Context) (AdminHubState, error) {
			return AdminHubState{Connected: 1, AgentsRaw: []any{"node-1"}, Events: []any{"event"}}, nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	later := m.cfg.Now().UnixMilli() + 60_000
	m.st.Users["gh_1"] = GitHubUser{UserID: "gh_1", GitHubLogin: "ann", LastLoginAt: 1, SealedToken: "sealed-secret"}
	m.st.Users["gh_2"] = GitHubUser{UserID: "gh_2", GitHubLogin: "bob", LastLoginAt: 2}
	m.st.Users["gh_3"] = GitHubUser{UserID: "gh_3", Disabled: true}
	m.st.Grants["live"] = &OAuthGrant{GrantID: "live", UserID: "gh_1", ExpiresAt: later}
	m.st.Grants["revoked"] = &OAuthGrant{GrantID: "revoked", UserID: "gh_1", ExpiresAt: later, Revoked: true}
	m.st.AccessTokens["a"] = oauthAccessToken{GrantID: "live", UserID: "gh_1", ExpiresAt: later}
	m.st.AccessTokens["b"] = oauthAccessToken{GrantID: "live", UserID: "gh_1", ExpiresAt: 1}
	state := func(w http.ResponseWriter, r *http.Request, s verifiedSession) { m.HandleAdminState(w, r, s, false) }

	_, out := askAdmin(t, m, ownerSession, state, "")
	users, _ := out["users"].([]any)
	if len(users) != 2 || out["totalStoredTokens"] != 4.0 || len(out["agents"].([]any)) != 1 {
		t.Fatalf("owner's state: %v", out)
	}
	ann := users[1].(map[string]any)
	if ann["githubLogin"] != "ann" || ann["tokenCount"] != 4.0 || ann["activeTokenCount"] != 2.0 || ann["grantCount"] != 1.0 || ann["encryptedGhToken"] != nil {
		t.Errorf("user row: %v", ann)
	}
	if viewer := out["viewer"].(map[string]any); viewer["role"] != "owner" || viewer["userId"] != "owner" {
		t.Errorf("viewer: %v", viewer)
	}

	_, out = askAdmin(t, m, memberSession, state, "")
	for _, list := range []string{"agents", "events", "users", "affinities", "grants"} {
		if rows, isList := out[list].([]any); !isList || len(rows) != 0 {
			t.Errorf("a member sees %s: %v", list, out[list])
		}
	}
	if out["devTelemetry"] != nil || out["viewer"].(map[string]any)["githubLogin"] != "bob" {
		t.Errorf("member's state: %v", out)
	}
	code, _ := askAdmin(t, m, memberSession, func(w http.ResponseWriter, _ *http.Request, s verifiedSession) { m.HandleAdminUsers(w, s, false) }, "")
	if code != http.StatusForbidden {
		t.Errorf("a member may list the users: %d", code)
	}
}

func TestFetchPreviewCutsLongBodies(t *testing.T) {
	long, _ := json.Marshal(map[string]any{"results": []any{map[string]any{"body": strings.Repeat("é", adminPreviewChars+1)}, map[string]any{"body": "short"}}})
	results := fetchPreview(200, "agent:n", long)["reply"].(map[string]any)["results"].([]any)
	cut := results[0].(map[string]any)["body"].(string)
	if !strings.HasPrefix(cut, strings.Repeat("é", adminPreviewChars)+"\n") || results[1].(map[string]any)["body"] != "short" {
		t.Error("wrong cut")
	}
	if got := fetchPreview(502, "", []byte("plain text")); got["reply"] != "plain text" || got["status"] != 502 {
		t.Errorf("a reply that is not JSON: %v", got)
	}
}

func TestConnectorTestEndpoint(t *testing.T) {
	var asked []string
	var typed *ConnectedMcpServer
	reply := map[string]any{"ok": true, "toolCount": 3}
	m, err := NewManager(Config{CallerToken: "owner-token-0123456789", Callbacks: Callbacks{
		TestConnector: func(_ context.Context, _ Principal, id string, unsaved *ConnectedMcpServer) (map[string]any, int) {
			asked, typed = append(asked, id), unsaved
			return reply, http.StatusOK
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	m.st.McpServers["owner|linear"] = mcpfed.StoredMCPServerRow{ID: "mcp_1", UserID: "owner", Slug: "linear", RemoteURL: "https://mcp.example.com/mcp"}
	test := func(w http.ResponseWriter, r *http.Request, s verifiedSession) {
		m.HandleAdminMcpTest(w, r, s, "https://hub.example.com", false)
	}

	if code, out := askAdmin(t, m, ownerSession, test, `{"slug":"linear"}`); code != 200 || out["slug"] != "linear" || asked[0] != "mcp_1" {
		t.Fatalf("saved connector: %d %v %v", code, out, asked)
	}
	if row := m.st.McpServers["owner|linear"]; row.LastVerifiedAt == nil || row.LastError != nil {
		t.Errorf("a passed test is not recorded: %+v", row)
	}
	reply = map[string]any{"ok": false, "error": "upstream_unreachable"}
	askAdmin(t, m, ownerSession, test, `{"slug":"linear"}`)
	if row := m.st.McpServers["owner|linear"]; row.LastError == nil || *row.LastError != "upstream_unreachable" {
		t.Errorf("a failed test is not recorded: %+v", row)
	}

	asked = nil
	if code, _ := askAdmin(t, m, memberSession, test, `{"slug":"linear"}`); code != http.StatusNotFound {
		t.Errorf("a member tested the owner's connector: %d", code)
	}
	if code, out := askAdmin(t, m, ownerSession, test, `{"remoteUrl":"https://127.0.0.1/mcp"}`); code != http.StatusBadRequest || out["error"] != "invalid_remote_url" {
		t.Errorf("a private address: %d %v", code, out)
	}
	if code, out := askAdmin(t, m, ownerSession, test, `{"remoteUrl":"https://mcp.example.com/mcp","trustTier":"community","untrusted":true}`); code != http.StatusForbidden || out["error"] != "community_mcp_vault_blocked" {
		t.Errorf("community directory metadata: %d %v", code, out)
	}
	if code, out := askAdmin(t, m, ownerSession, test, `{"remoteUrl":"https://server.smithery.ai/mcp"}`); code != http.StatusForbidden || out["error"] != "community_mcp_vault_blocked" {
		t.Errorf("community directory host: %d %v", code, out)
	}
	if code, out := askAdmin(t, m, ownerSession, test, `{"remoteUrl":"https://api.linkedin.com/mcp"}`); code != http.StatusForbidden || out["error"] != "closed_api_refusal" || out["target"] != "linkedin" {
		t.Errorf("closed API target: %d %v", code, out)
	}
	if code, out := askAdmin(t, m, ownerSession, test, `{"remoteUrl":"https://mcp.example.com/mcp","untrusted":"true"}`); code != http.StatusForbidden || out["error"] != "community_mcp_vault_blocked" {
		t.Errorf("string untrusted flag: %d %v", code, out)
	}
	if code, out := askAdmin(t, m, ownerSession, test, `{"slug":"linear","trustTier":"community"}`); code != http.StatusForbidden || out["error"] != "community_mcp_vault_blocked" {
		t.Errorf("saved connector override metadata: %d %v", code, out)
	}
	if len(asked) != 0 {
		t.Errorf("a refused test still ran: %v", asked)
	}
	reply = nil
	if code, out := askAdmin(t, m, ownerSession, test, `{"slug":"linear"}`); code != http.StatusOK || out["slug"] != "linear" {
		t.Errorf("nil callback reply: %d %v", code, out)
	}
	reply = map[string]any{"ok": true, "toolCount": 3}
	askAdmin(t, m, ownerSession, test, `{"remoteUrl":"https://mcp.example.com/mcp","bearerToken":"secret-1"}`)
	if typed == nil || typed.RemoteURL != "https://mcp.example.com/mcp" || typed.Headers["Authorization"] != "Bearer secret-1" {
		t.Errorf("typed connector: %+v", typed)
	}
}

func TestAdminMcpRegistryEndpoint(t *testing.T) {
	unwired, err := NewManager(Config{CallerToken: "owner-token-0123456789"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	unwired.HandleAdminMcpRegistry(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/admin/api/mcp/registry?q=linear", nil), false)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("unwired registry: %d %s", rec.Code, rec.Body.String())
	}

	var gotQuery string
	var gotRemoteOnly bool
	var gotLimit int
	m, err := NewManager(Config{CallerToken: "owner-token-0123456789", Callbacks: Callbacks{
		SearchMcpRegistry: func(_ context.Context, query string, remoteOnly bool, limit int) (map[string]any, int) {
			gotQuery, gotRemoteOnly, gotLimit = query, remoteOnly, limit
			return map[string]any{"ok": true, "servers": []any{}}, http.StatusOK
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	rec = httptest.NewRecorder()
	m.HandleAdminMcpRegistry(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/admin/api/mcp/registry?q=+linear+&remoteOnly=true&limit=15", nil), false)
	if rec.Code != http.StatusOK || gotQuery != "linear" || !gotRemoteOnly || gotLimit != 15 {
		t.Errorf("q forwarding: code=%d q=%q remoteOnly=%v limit=%d", rec.Code, gotQuery, gotRemoteOnly, gotLimit)
	}

	rec = httptest.NewRecorder()
	m.HandleAdminMcpRegistry(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/admin/api/mcp/registry?query=stripe&remoteOnly=1&limit=not-a-num", nil), false)
	if rec.Code != http.StatusOK || gotQuery != "stripe" || !gotRemoteOnly || gotLimit != 20 {
		t.Errorf("query fallback + default limit: code=%d q=%q remoteOnly=%v limit=%d", rec.Code, gotQuery, gotRemoteOnly, gotLimit)
	}
}

func TestAdminFetchEndpoint(t *testing.T) {
	var gotReq AdminFetchRequest
	m, err := NewManager(Config{CallerToken: "owner-token-0123456789", Callbacks: Callbacks{
		ExecuteAdminFetch: func(_ context.Context, req AdminFetchRequest) (int, string, []byte, error) {
			gotReq = req
			return http.StatusOK, "agent:node-1", []byte(`{"ok":true,"results":[{"body":"hello"}]}`), nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	serve := func(w http.ResponseWriter, r *http.Request, s verifiedSession) { m.HandleAdminFetch(w, r, s, false) }

	if code, out := askAdmin(t, m, memberSession, serve, `{"url":"https://example.com"}`); code != http.StatusForbidden || out["error"] != "forbidden_role" {
		t.Errorf("member fetch: %d %v", code, out)
	}
	if code, out := askAdmin(t, m, ownerSession, serve, `{}`); code != http.StatusBadRequest || out["error"] != "missing_url" {
		t.Errorf("missing url: %d %v", code, out)
	}

	rec := httptest.NewRecorder()
	m.HandleAdminFetch(rec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/admin/api/fetch", strings.NewReader(`{"url":"https://example.com","includeBody":true}`)), ownerSession, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner fetch: %d %s", rec.Code, rec.Body.String())
	}
	if viaHdr := rec.Header().Get("X-Crawler-Via"); viaHdr != "" {
		t.Errorf("unexpected X-Crawler-Via header: %q", viaHdr)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["status"] != 200.0 || out["via"] != "agent:node-1" || gotReq.URL != "https://example.com" || !gotReq.RespectRobots || !gotReq.IncludeBody {
		t.Errorf("fetch response/request: out=%v req=%+v", out, gotReq)
	}
	replyMap, _ := out["reply"].(map[string]any)
	if replyMap["ok"] != true {
		t.Errorf("reply: %v", out["reply"])
	}

	unwired, err := NewManager(Config{CallerToken: "owner-token-0123456789"})
	if err != nil {
		t.Fatal(err)
	}
	if code, out := askAdmin(t, unwired, ownerSession, func(w http.ResponseWriter, r *http.Request, s verifiedSession) {
		unwired.HandleAdminFetch(w, r, s, false)
	}, `{"url":"https://example.com"}`); code != http.StatusNotImplemented || out["error"] != "not_implemented" {
		t.Errorf("unwired fetch: %d %v", code, out)
	}
}

func TestAdminGrantsRevokeReturns500WhenStateSaveFails(t *testing.T) {
	m, err := NewManager(Config{CallerToken: "owner-token-0123456789"})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	// Pointing stateFilePath at an existing directory forces os.Rename to fail inside saveLocked().
	m.stateFilePath = t.TempDir()
	later := m.cfg.Now().UnixMilli() + 60_000
	m.st.Grants["grant-1"] = &OAuthGrant{GrantID: "grant-1", UserID: "owner", ExpiresAt: later}
	code, out := askAdmin(t, m, ownerSession, func(w http.ResponseWriter, r *http.Request, s verifiedSession) {
		m.HandleAdminGrantsRevoke(w, r, s, false)
	}, `{"grantId":"grant-1"}`)
	if code != http.StatusInternalServerError {
		t.Fatalf("HandleAdminGrantsRevoke status = %d, want 500; out=%v", code, out)
	}
	if out["error"] != "state_persist_failed" {
		t.Fatalf("expected state_persist_failed error, got %v", out)
	}
}

func TestAdminMcpTestRequiresOwnerForUnsavedURL(t *testing.T) {
	called := false
	m, err := NewManager(Config{
		CallerToken: "owner-token-0123456789",
		Callbacks: Callbacks{
			TestConnector: func(_ context.Context, _ Principal, _ string, _ *ConnectedMcpServer) (map[string]any, int) {
				called = true
				return map[string]any{"ok": true}, http.StatusOK
			},
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	member := verifiedSession{Principal: Principal{UserID: "member-1", IsOwner: false}}
	code, out := askAdmin(t, m, member, func(w http.ResponseWriter, r *http.Request, s verifiedSession) {
		m.HandleAdminMcpTest(w, r, s, "https://hub.example.com", true)
	}, `{"remoteUrl":"https://remote.example.org/mcp"}`)
	if code != http.StatusForbidden || out["error"] != "forbidden_role" || called {
		t.Fatalf("member unsaved URL test: code=%d out=%v called=%v", code, out, called)
	}
}
