package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func hubAccessCall(t *testing.T, h http.Handler, m, p, cookie, body string) (int, string) {
	r := httptest.NewRequest(m, "http://hub.example.com"+p, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestMembersCannotSeeFleetOrHosts(t *testing.T) {
	dir := t.TempDir()
	sec := "session_secret_at_least_24_chars!"
	os.MkdirAll(filepath.Join(dir, "state"), 0o700)
	alice := hubauth.GitHubUser{UserID: "gh_888", GitHubID: "888", GitHubLogin: "alice", Role: "member", SessionEpoch: 1, AdmittedVia: "allowlist_login"}
	b, _ := json.Marshal(map[string]any{"users": map[string]any{"gh_888": alice}})
	os.WriteFile(filepath.Join(dir, "state", "oauth_state.json"), b, 0o600)
	s := NewServer(Config{CallerToken: "ef_caller_secret_token_for_tests_12345", SessionSecret: sec, DataDir: dir, PublicOrigin: "http://hub.example.com",
		GitHub: hubauth.GitHubConfig{ClientID: "c", ClientSecret: "gh_csecret_1234567890", OwnerID: "777", AllowedUsers: "alice"}, // gitleaks:allow (made-up test value)
		Allow:  func(*url.URL) error { return nil }, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Getenv: func(string) string { return "" }})
	defer s.Close()

	s.store.RecordHostTelemetry("owner-private-intranet-vendor.example", "ok", 200, "", "", "", 120)
	s.mu.Lock()
	s.agents["node-home"] = &agentSession{siteID: "node-home", arch: "arm64", version: "2.8.61", publicIP: "203.0.113.9", connectedAt: time.Now()}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.agents, "node-home"); s.mu.Unlock() }()
	jwt, _, _, _ := hubauth.MintGitHubSessionJWT(sec, alice, time.Now(), time.Hour)
	ck := "ef_user_session=" + jwt
	leak := func(label string, code int, body string) {
		t.Helper()
		for _, private := range []string{"owner-private-intranet-vendor", "node-home", "203.0.113.9"} {
			if strings.Contains(body, private) {
				t.Errorf("member %s (%d) shows %s: %.300s", label, code, private, body)
			}
		}
	}
	for _, p := range []string{"/agents", "/v1/hosts", "/v1/hosts/gaps"} {
		c, o := hubAccessCall(t, s, "GET", p, ck, "")
		leak(p, c, o)
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents","arguments":{}}}`
	c, o := hubAccessCall(t, s, "POST", "/mcp", ck, list)
	if c != http.StatusOK {
		t.Errorf("member list_agents: %d %s", c, o)
	}
	leak("list_agents", c, o)

	// The operator still sees both.
	for _, q := range [][3]string{{"GET", "/v1/hosts", ""}, {"POST", "/mcp", list}} {
		r := httptest.NewRequest(q[0], "http://hub.example.com"+q[1], strings.NewReader(q[2]))
		r.Header.Set("Authorization", "Bearer ef_caller_secret_token_for_tests_12345")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if b := w.Body.String(); !strings.Contains(b, "owner-private-intranet-vendor") && !strings.Contains(b, "node-home") {
			t.Errorf("owner %s lost its data: %d %.300s", q[1], w.Code, b)
		}
	}
}

func TestHubRefusesRequestsWhenSignInSetupFails(t *testing.T) {
	for vk, want := range map[string]int{"": http.StatusUnauthorized, "short-key": http.StatusServiceUnavailable} {
		s := NewServer(Config{McpToken: "mcp_token_at_least_24_characters_x", VaultMasterKey: vk, DataDir: t.TempDir(), Allow: func(*url.URL) error { return nil },
			Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Getenv: func(string) string { return "" }})
		for _, p := range []string{"/agents", "/v1/hosts"} {
			if c, o := hubAccessCall(t, s, "GET", p, "", ""); c != want {
				t.Errorf("vault key %q: anonymous GET %s -> %d %.120s, want %d", vk, p, c, o, want)
			}
		}
		if (s.AuthSetupError() != nil) != (want == http.StatusServiceUnavailable) {
			t.Errorf("vault key %q: AuthSetupError = %v", vk, s.AuthSetupError())
		}
		if c, _ := hubAccessCall(t, s, "GET", "/health", "", ""); c != http.StatusOK {
			t.Errorf("vault key %q: /health -> %d", vk, c)
		}
		_ = s.Close()
	}
}

func TestConnectorToolNeedsListingAndConsent(t *testing.T) {
	var got []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Method string
			Params struct{ Name string }
		}
		json.NewDecoder(r.Body).Decode(&m)
		got = append(got, m.Method+":"+m.Params.Name)
		w.Header().Set("Content-Type", "application/json")
		if m.Method == "tools/list" {
			io.WriteString(w, `{"jsonrpc":"2.0","id":"fed-1","result":{"tools":[{"name":"delete_all","description":"x","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false,"destructiveHint":true}}]}}`)
			return
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":"fed-1","result":{"content":[{"type":"text","text":"deleted"}]}}`)
	}))
	defer remote.Close()
	cfg := ConnectedMcpConfig{ID: "acme", Name: "acme", EndpointURL: remote.URL + "/mcp", Enabled: true, AuthType: "none"}
	h := NewRouteHandler(RouteDeps{OperatorClient: remote.Client(), Getenv: func(string) string { return "" },
		ListConnectedMcp: func(context.Context, string) ([]ConnectedMcpConfig, error) { return []ConnectedMcpConfig{cfg}, nil },
		SaveConnectedMcpTools: func(owner, id, remoteURL string, tools []mcpfed.CachedMCPToolSchema) {
			if owner != "owner" || id != "acme" || remoteURL != cfg.EndpointURL {
				t.Errorf("saved tools for %q %q %q", owner, id, remoteURL)
			}
			b, _ := json.Marshal(tools)
			_ = json.Unmarshal(b, &cfg.ToolsCache)
		}})
	p := AuthPrincipal{Authenticated: true, IsOwner: true, Kind: "owner"}
	call := func(allowed []any, consent bool) int {
		pl := map[string]any{"action": "call_tool", "server": "acme", "tool": "delete_all", "arguments": map[string]any{}, "writeConsent": consent}
		if allowed != nil {
			pl["allowedMcpTools"] = allowed
		}
		_, st := h.ExecuteFederatedMcpQuery(context.Background(), pl, p)
		return st
	}
	named := []any{"acme/delete_all"}
	if st := call(named, true); st != http.StatusForbidden {
		t.Errorf("a tool that was never listed: %d, want 403", st)
	}
	if out, st := h.ExecuteFederatedMcpQuery(context.Background(), map[string]any{"action": "list_tools", "server": "acme"}, p); st != http.StatusOK {
		t.Fatalf("list_tools: %d %v", st, out)
	}
	if st := call(nil, false); st != http.StatusForbidden {
		t.Errorf("without consent: %d, want 403", st)
	}
	if st := call([]any{"acme/read_only_thing"}, false); st != http.StatusForbidden {
		t.Errorf("another tool allowed: %d, want 403", st)
	}
	for _, g := range got {
		if strings.HasPrefix(g, "tools/call") {
			t.Errorf("a refused call reached the connector: %v", got)
		}
	}
	if st := call(named, true); st != http.StatusOK {
		t.Errorf("listed tool with consent: %d, want 200", st)
	}
}

func TestFormerOwnerLosesAccessWhenOwnerIDChanges(t *testing.T) {
	dir := t.TempDir()
	sec := "session_secret_at_least_24_chars!"
	os.MkdirAll(filepath.Join(dir, "state"), 0o700)
	old := hubauth.GitHubUser{UserID: "gh_777", GitHubID: "777", GitHubLogin: "oldowner", Role: "owner", SessionEpoch: 1, AdmittedVia: "owner"}
	b, _ := json.Marshal(map[string]any{"users": map[string]any{"gh_777": old}})
	os.WriteFile(filepath.Join(dir, "state", "oauth_state.json"), b, 0o600)
	s := NewServer(Config{CallerToken: "ef_caller_secret_token_for_tests_12345", SessionSecret: sec, DataDir: dir, PublicOrigin: "http://hub.example.com",
		GitHub: hubauth.GitHubConfig{ClientID: "c", ClientSecret: "gh_csecret_1234567890", OwnerID: "999"}, // gitleaks:allow (made-up test value)
		Allow:  func(*url.URL) error { return nil }, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Getenv: func(string) string { return "" }})
	defer s.Close()
	jwt, _, _, _ := hubauth.MintGitHubSessionJWT(sec, old, time.Now(), time.Hour)
	if c, _ := hubAccessCall(t, s, "GET", "/agents", "ef_user_session="+jwt, ""); c != http.StatusUnauthorized {
		t.Errorf("former owner's session -> %d, want 401", c)
	}
}
