package hubauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func TestRemovedGitHubUserLosesAccess(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "access_token") {
			w.Write([]byte(`{"access_token":"tok_x"}`))
			return
		}
		w.Write([]byte(`{"id":888,"login":"alice"}`))
	}))
	defer gh.Close()
	now := time.Now()
	cfg := Config{DataDir: t.TempDir(), CallerToken: "ef_caller_secret_token_for_tests_12345", SessionSecret: "session_secret_at_least_24_chars!", PublicOrigin: "http://127.0.0.1:7777",
		Now: func() time.Time { return now },
		GitHub: GitHubConfig{ClientID: "c", ClientSecret: "gh_csecret_1234567890", OwnerID: "777", OwnerLogin: "founder", SignupMode: "allowlist", AllowedUsers: "alice", // gitleaks:allow (made-up test value)
			TokenURL: gh.URL + "/access_token", APIBaseURL: gh.URL}}
	_, srv := newTestServer(t, cfg)
	nr := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(m, u, cookie, body string) (*http.Response, string) {
		q, _ := http.NewRequest(m, u, strings.NewReader(body))
		if cookie != "" {
			q.Header.Set("Cookie", cookie)
		}
		if body != "" {
			q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := nr.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		b := new(strings.Builder)
		buf := make([]byte, 1<<16)
		for {
			n, e := res.Body.Read(buf)
			b.Write(buf[:n])
			if e != nil {
				break
			}
		}
		res.Body.Close()
		return res, b.String()
	}
	ck := func(r *http.Response, n string) string {
		m := regexp.MustCompile(n + `=([^;]+)`).FindStringSubmatch(strings.Join(r.Header.Values("Set-Cookie"), "; "))
		if m == nil {
			t.Fatalf("no cookie %s: %v %v", n, r.StatusCode, r.Header)
		}
		return n + "=" + m[1]
	}
	r1, _ := do("GET", srv.URL+"/admin/auth/github", "", "")
	l, _ := url.Parse(r1.Header.Get("Location"))
	r2, _ := do("GET", srv.URL+"/admin/auth/github/callback?code=a&state="+url.QueryEscape(l.Query().Get("state")), ck(r1, "ef_gh_oauth"), "")
	sess := ck(r2, "ef_user_session")
	// OAuth client approved with alice's own session
	regRes, err := http.Post(srv.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"x","redirect_uris":["http://127.0.0.1:19999/cb"]}`))
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	json.NewDecoder(regRes.Body).Decode(&reg)
	cid := reg["client_id"].(string)
	ver, ch := pkcePair("verifier_secret_string_at_least_43_characters_long_xyz_123")
	res := cfg.PublicOrigin + "/mcp"
	q := url.Values{"client_id": {cid}, "redirect_uri": {"http://127.0.0.1:19999/cb"}, "response_type": {"code"}, "code_challenge": {ch}, "code_challenge_method": {"S256"}, "scope": {"crawl:read crawl:fetch"}, "state": {"s"}, "resource": {res}}
	r3, h := do("GET", srv.URL+"/oauth/authorize?"+q.Encode(), sess, "")
	f := func(n string) string {
		m := regexp.MustCompile(`name="` + n + `"\s+value="([^"]+)"`).FindStringSubmatch(h)
		if m == nil {
			t.Fatalf("no %s in %d %s", n, r3.StatusCode, h)
		}
		return m[1]
	}
	r4, b4 := do("POST", srv.URL+"/oauth/authorize", sess+"; "+ck(r3, "ef_oauth_csrf"), url.Values{"sealed": {f("sealed")}, "csrf": {f("csrf")}, "decision": {"approve"}}.Encode())
	loc, _ := url.Parse(r4.Header.Get("Location"))
	if loc.Query().Get("code") == "" {
		t.Fatalf("no code %d %s", r4.StatusCode, b4)
	}
	_, b5 := do("POST", srv.URL+"/oauth/token", "", url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "code_verifier": {ver}, "client_id": {cid}, "redirect_uri": {"http://127.0.0.1:19999/cb"}, "resource": {res}}.Encode())
	var tok map[string]any
	json.Unmarshal([]byte(b5), &tok)

	// Operator removes alice, closes signup, restarts.
	cfg.GitHub.AllowedUsers, cfg.GitHub.SignupMode = "", "closed"
	_, srv2 := newTestServer(t, cfg)
	get := func(hk, hv string) int {
		q, _ := http.NewRequest("GET", srv2.URL+"/mcp?op=scrape", nil)
		q.Header.Set(hk, hv)
		r, _ := http.DefaultClient.Do(q)
		r.Body.Close()
		return r.StatusCode
	}
	r6, _ := do("GET", srv2.URL+"/admin/auth/github", "", "")
	l6, _ := url.Parse(r6.Header.Get("Location"))
	r7, _ := do("GET", srv2.URL+"/admin/auth/github/callback?code=a&state="+url.QueryEscape(l6.Query().Get("state")), ck(r6, "ef_gh_oauth"), "")
	if got := get("Cookie", sess); got != http.StatusUnauthorized {
		t.Errorf("old session of a removed user: %d, want 401", got)
	}
	if got := get("Authorization", "Bearer "+tok["access_token"].(string)); got != http.StatusUnauthorized {
		t.Errorf("old access token of a removed user: %d, want 401", got)
	}
	if r7.StatusCode == http.StatusFound && strings.Contains(strings.Join(r7.Header.Values("Set-Cookie"), ";"), "ef_user_session=") {
		t.Error("a removed user could sign in again")
	}
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {cid}, "resource": {res}}.Encode()
	if r8, b8 := do("POST", srv2.URL+"/oauth/token", "", refresh); r8.StatusCode != http.StatusBadRequest || !strings.Contains(b8, "invalid_grant") {
		t.Errorf("refresh for a removed user: %d %s", r8.StatusCode, b8)
	}
	// The grant is revoked for good, even when the user is admitted again later.
	cfg.GitHub.AllowedUsers, cfg.GitHub.SignupMode = "alice", "allowlist"
	_, srv3 := newTestServer(t, cfg)
	if r9, _ := do("POST", srv3.URL+"/oauth/token", "", refresh); r9.StatusCode != http.StatusBadRequest {
		t.Errorf("revoked grant refreshed after re-admission: %d", r9.StatusCode)
	}
}

func TestLiveUserFollowsCurrentSettings(t *testing.T) {
	orgs, status, asked := `[{"login":"Acme"}]`, http.StatusOK, 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/user/orgs" || r.Header.Get("Authorization") != "Bearer gho_member" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(orgs))
	}))
	defer gh.Close()
	now := time.Now()
	cfg := Config{DataDir: t.TempDir(), CallerToken: "ef_caller_secret_token_for_tests_12345", SessionSecret: "session_secret_at_least_24_chars!", PublicOrigin: "http://127.0.0.1:7777",
		Now:    func() time.Time { return now },
		GitHub: GitHubConfig{ClientID: "c", ClientSecret: "gh_csecret_1234567890", OwnerID: "777", SignupMode: "allowlist", AllowedUsers: "@acme alice", APIBaseURL: gh.URL}} // gitleaks:allow (made-up test value)
	mgr, _ := newTestServer(t, cfg)
	sealed, err := SealGitHubToken(mgr.signingSecret, "gh_5", "gho_member")
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.st.Users["gh_5"] = GitHubUser{UserID: "gh_5", GitHubID: "5", GitHubLogin: "Bob", Role: "member", SessionEpoch: 1, AdmittedVia: "org", AdmittedOrg: "acme", EncryptedGHToken: sealed}
	mgr.st.Users["gh_6"] = GitHubUser{UserID: "gh_6", GitHubID: "6", GitHubLogin: "Alice", Role: "owner", SessionEpoch: 1, AdmittedVia: "owner"}
	mgr.mu.Unlock()

	if u, check := mgr.liveUser("gh_6", 0, false); check.Status != "ok" || u.Role != "member" {
		t.Errorf("a former owner who is only allowlisted must be a member, got %q %+v", u.Role, check)
	}
	expect := func(why, status string, calls int) {
		t.Helper()
		if _, check := mgr.liveUser("gh_5", 0, false); check.Status != status || asked != calls {
			t.Errorf("%s: %+v after %d calls, want %s after %d", why, check, asked, status, calls)
		}
	}
	expect("a member", "ok", 1)
	expect("a fresh check must be reused", "ok", 1)
	now = now.Add(hubrules.OrgCheckTTLMs*time.Millisecond + time.Second)
	status = http.StatusInternalServerError
	expect("a failed organisation check must refuse", "unavailable", 2)
	orgs, status = strings.Repeat(" ", 300<<10)+orgs, http.StatusOK
	expect("a reply that is too long says nothing", "unavailable", 3)
	orgs = `[{"login":"acme"}]`
	expect("the member must get back in once GitHub answers again", "ok", 4)
	now = now.Add(hubrules.OrgCheckTTLMs*time.Millisecond + time.Second)
	orgs = `[{"login":"other"}]`
	expect("someone who left the organisation", "refused", 5)
	orgs = `[{"login":"acme"}]`
	expect("leaving ends the admission until the next sign-in", "refused", 5)
	if u := mgr.st.Users["gh_5"]; u.SessionEpoch != 2 || u.EncryptedGHToken != "" {
		t.Errorf("the sessions and the GitHub token must be gone: %+v", u)
	}
}

func TestOrgRemovedFromAllowlistEndsAdmission(t *testing.T) {
	cfg := Config{SessionSecret: "session_secret_at_least_24_chars!", GitHub: GitHubConfig{ClientID: "c", ClientSecret: "gh_csecret_1234567890", AllowedUsers: "@other"}} // gitleaks:allow (made-up test value)
	mgr, _ := newTestServer(t, cfg)
	mgr.st.Users["gh_5"] = GitHubUser{UserID: "gh_5", GitHubID: "5", GitHubLogin: "Bob", Role: "member", AdmittedVia: "org", AdmittedOrg: "acme", EncryptedGHToken: "x", OrgVerifiedAt: time.Now().UnixMilli()}
	if _, check := mgr.liveUser("gh_5", 0, false); check.Status != "refused" || mgr.st.Users["gh_5"].EncryptedGHToken != "" {
		t.Errorf("the organisation was removed from the allowlist: %+v", check)
	}
}

func TestSaveMcpServerTools(t *testing.T) {
	mgr, _ := newTestServer(t, Config{DataDir: t.TempDir(), CallerToken: "ef_caller_secret_token_for_tests_12345", SessionSecret: "session_secret_at_least_24_chars!", PublicOrigin: "http://127.0.0.1:7777"})
	const remote = "https://tools.example.com/mcp"
	mgr.mu.Lock()
	for _, owner := range []string{"owner", "gh_5"} {
		mgr.st.McpServers[owner+":acme"] = mcpfed.StoredMCPServerRow{ID: "acme", UserID: owner, Slug: "acme", Name: "acme", RemoteURL: remote, Transport: "streamable-http", AuthType: "none", Enabled: true}
	}
	mgr.mu.Unlock()
	tools := []mcpfed.CachedMCPToolSchema{{Name: "delete_all"}}
	mgr.SaveMcpServerTools("owner", "acme", "https://old.example.com/mcp", tools)
	count := func(owner string) int {
		list, err := mgr.ListDecryptedMcpServers(owner)
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: %d servers, %v", owner, len(list), err)
		}
		return len(list[0].Tools)
	}
	if n := count("owner"); n != 0 {
		t.Errorf("a list from the connector's previous address was saved: %d tools", n)
	}
	mgr.SaveMcpServerTools("owner", "acme", remote, tools)
	if a, b := count("owner"), count("gh_5"); a != 1 || b != 0 {
		t.Errorf("owner has %d tools (want 1), another user %d (want 0)", a, b)
	}
}
