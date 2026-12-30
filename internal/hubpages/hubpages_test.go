package hubpages

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

const hostile = `a&b<c>"d'e</script>{{csrf}}` + "\u2028"

func dashboard(role string, features ...string) string {
	return Dashboard(DashboardParams{
		ServiceName: "Hub", McpSlug: "edgefetch", SampleURL: "https://example.com/", Origin: "https://hub.example.com", CSRF: "token-1",
		UserID: "gh_1", GitHubLogin: "bob", Role: role, Targets: []string{"auto", "agent"}, DefaultTarget: "agent", Features: features,
	})
}

func TestPagesAreComplete(t *testing.T) {
	icon := `<link rel="icon" type="image/png" href="/favicon.png">`
	touchIcon := `<link rel="apple-touch-icon" href="/apple-touch-icon.png">`
	pages := map[string]string{
		"dashboard, Worker":      dashboard("owner", WorkerFeatures()...),
		"dashboard, self-hosted": dashboard("owner"),
		"dashboard, member":      dashboard("member"),
		"login":                  Login(LoginParams{ServiceName: "Hub", Error: "no", GitHub: true, OwnerToken: true}),
		"sign-in error":          SignInError(SignInErrorParams{ServiceName: "Hub", Title: "T", Message: "M"}),
		"consent":                Consent(ConsentParams{ServiceName: "Hub", Scopes: []string{"mcp:call"}, GitHubLoginURL: "/x", OwnerToken: true, Error: "no"}),
	}
	for name, page := range pages {
		head, _, hasHead := strings.Cut(page, "</head>")
		if !hasHead || !strings.Contains(head, icon) || !strings.Contains(head, touchIcon) {
			t.Errorf("%s: icon links missing from <head>", name)
		}
		if strings.Contains(page, "{{") {
			t.Errorf("%s: a placeholder is left in the page", name)
		}
		if !strings.HasPrefix(strings.ToLower(page), "<!doctype html>") || !strings.HasSuffix(page, "</html>") {
			t.Errorf("%s: not a whole page", name)
		}
	}
}

func TestEveryFileIsUsed(t *testing.T) {
	whole := read("dashboard/page.html")
	entries, _ := fs.ReadDir(files, "dashboard")
	for _, e := range entries {
		used := e.Name() == "page.html" || strings.Contains(whole, "{{file "+e.Name()+"}}")
		for _, part := range scripts {
			used = used || part.file == e.Name()
		}
		if !used {
			t.Errorf("dashboard/%s is in no page", e.Name())
		}
	}
}

func TestHostileValuesStayText(t *testing.T) {
	page := Dashboard(DashboardParams{
		ServiceName: hostile, McpSlug: hostile, SampleURL: hostile, Origin: hostile, CSRF: hostile, UserID: hostile, Role: "owner",
		Targets: []string{hostile}, DefaultTarget: hostile, Features: WorkerFeatures(),
	})
	pages := []string{
		page,
		Login(LoginParams{ServiceName: hostile, Error: hostile}),
		SignInError(SignInErrorParams{ServiceName: hostile, Title: hostile, Message: hostile}),
		Consent(ConsentParams{
			ServiceName: hostile, ClientName: hostile, RedirectURI: hostile, Scopes: []string{hostile}, Sealed: hostile, CSRF: hostile,
			SignedIn: true, SignedInLabel: hostile, GitHubLoginURL: hostile, Error: hostile,
		}),
	}
	for i, page := range pages {
		if strings.Contains(page, "b<c>") || strings.Contains(page, `"d'e`) && i > 0 || strings.Contains(page, "e</script>") {
			t.Errorf("page %d holds an unescaped value", i)
		}
		if !strings.Contains(page, "{{csrf}}") {
			t.Errorf("page %d replaced a placeholder inside a value", i)
		}
	}
	if strings.Count(page, "</script>") != 1 {
		t.Error("a value ended the script")
	}
	for _, name := range []string{"CSRF", "HUB_ORIGIN", "MCP_SLUG"} {
		m := regexp.MustCompile(`(?m)^\s*const ` + name + ` = (".*");$`).FindStringSubmatch(page)
		var got string
		if m == nil || json.Unmarshal([]byte(m[1]), &got) != nil || got != hostile {
			t.Errorf("%s does not read back as the value that went in: %q", name, m)
		}
	}
}

func TestDashboardShowsOnlyWhatTheHubOffers(t *testing.T) {
	// A card (or row) and a piece of its script, for each feature.
	parts := map[string][]string{
		MCPClients:           {`id="mcp-clients-tbody"`, `id="kpi-mcp"`},
		HostGaps:             {`id="gap-radar-card"`},
		ConnectorOAuth:       {`id="mcp-oauth-banner"`, "/admin/mcp/oauth/start"},
		CallerKeys:           {`id="caller-keys-card"`, "function loadCallerKeysCard"},
		NodeTokens:           {`id="node-tokens-card"`, "function loadNodeTokensCard"},
		Secrets:              {`id="secrets-card"`, "function loadSecretsCard"},
		AccessPolicy:         {`id="policy-card"`, "function loadPolicyCard("},
		Sharing:              {`id="sharing-card"`, "function loadSharingCard", "Share it below"},
		WorkersObservability: {"Cloudflare Workers Observability"},
	}
	for _, feature := range WorkerFeatures() {
		if len(parts[feature]) == 0 {
			t.Errorf("%s is not tested", feature)
		}
		with, without := dashboard("owner", feature), dashboard("owner")
		for _, part := range parts[feature] {
			if !strings.Contains(with, part) {
				t.Errorf("%s: %q is missing", feature, part)
			}
			if strings.Contains(without, part) {
				t.Errorf("%s: %q is shown by a hub without it", feature, part)
			}
		}
	}
	for _, id := range []string{`id="robots-bypass-card"`, `id="tracker-list-card"`} {
		if !strings.Contains(dashboard("owner"), id) || strings.Contains(dashboard("member"), id) {
			t.Errorf("%s must be there for the owner only", id)
		}
	}
}

func TestDashboardValues(t *testing.T) {
	page := dashboard("member")
	for _, want := range []string{
		"@bob (member)", `const CSRF = "token-1";`, `const HUB_ORIGIN = "https://hub.example.com";`, `const MCP_SLUG = "edgefetch";`,
		`<option value="auto">`, `<option value="agent" selected>`, `id="clock-fmt-btn"`, `ef_admin_clock`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s", want)
		}
	}
	if page := Dashboard(DashboardParams{UserID: "owner", Role: "owner"}); !strings.Contains(page, ">owner (owner)<") {
		t.Error("an owner without a GitHub login is shown by ID")
	}
}

func TestLogin(t *testing.T) {
	const button, divider, form = `class="gh-btn"`, `class="divider"`, `name="token"`
	for _, tc := range []struct {
		params     LoginParams
		want, gone []string
	}{
		{LoginParams{OwnerToken: true}, []string{form, "autofocus"}, []string{button, divider, `class="err"`}},
		{LoginParams{GitHub: true, OwnerToken: true}, []string{form, button, divider}, []string{"autofocus"}},
		{LoginParams{GitHub: true, Error: "Wrong."}, []string{button, `<div class="err">Wrong.</div>`}, []string{form, divider}},
	} {
		check(t, Login(tc.params), tc.want, tc.gone)
	}
}

func TestConsent(t *testing.T) {
	const github, token, disabled = "/admin/auth/github?return_to=x&y", `name="owner_token"`, `value="approve" disabled`
	for _, tc := range []struct {
		params     ConsentParams
		want, gone []string
	}{
		{ConsentParams{OwnerToken: true}, []string{token}, []string{disabled, `class="gh-btn"`}},
		{ConsentParams{OwnerToken: true, GitHubLoginURL: github}, []string{token, "return_to=x&amp;y", "Sign in with GitHub</a>", "or use owner token"}, []string{disabled}},
		{ConsentParams{GitHubLoginURL: github}, []string{disabled, "Sign in with GitHub above"}, []string{token}},
		{
			ConsentParams{SignedIn: true, SignedInLabel: "GitHub @bob", OwnerToken: true, GitHubLoginURL: github},
			[]string{"Authenticated via GitHub @bob.", "Switch GitHub Account"},
			[]string{disabled, token, "or use owner token"},
		},
		{ConsentParams{RedirectURI: "https://App.example.com:8443/cb?x=1"}, []string{"<code>app.example.com:8443</code>", "App.example.com:8443/cb?x=1"}, nil},
		{ConsentParams{RedirectURI: "not a url"}, []string{"Callback Host:</strong> <code>not a url</code>"}, nil},
	} {
		check(t, Consent(tc.params), tc.want, tc.gone)
	}
}

func check(t *testing.T, page string, want, gone []string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(page, s) {
			t.Errorf("missing %q", s)
		}
	}
	for _, s := range gone {
		if strings.Contains(page, s) {
			t.Errorf("unexpected %q", s)
		}
	}
}

func TestDashboardErrorHandlingAndSecurityContracts(t *testing.T) {
	page := dashboard("owner", WorkerFeatures()...)

	// Only adminApi should call fetch() directly so network failures never reject unhandled.
	if got := strings.Count(page, "await fetch("); got != 1 {
		t.Fatalf("expected exactly 1 raw fetch() call (inside adminApi), got %d", got)
	}
	for _, want := range []string{
		"function apiErr(status, out)",
		"error: 'network_error'",
		"out.authorizationUrl.indexOf('https://') === 0",
		`id="mcp-conn-status"`,
		"adminApi('POST', '/admin/api/grants/revoke'",
		"refreshed = await loadState();",
		"el('kpi-ttfb').textContent = '—';",
		"el('kpi-reuse').textContent = 'Click any log row for phase timing';",
		`<div class="k-sub" id="kpi-sites-sub">Auto (Public-IP split + 30m host-sticky)</div>`,
		`<select id="f-site"><option value="">Auto (Public-IP split + 30m host-sticky)</option></select>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("rendered dashboard missing expected contract %q", want)
		}
	}

	// Table-level connector status must sit outside the hidden #mcp-connect-panel.
	statusIdx := strings.Index(page, `id="mcp-conn-status"`)
	panelIdx := strings.Index(page, `id="mcp-connect-panel"`)
	if statusIdx < 0 || panelIdx < 0 || statusIdx > panelIdx {
		t.Fatalf("expected #mcp-conn-status before #mcp-connect-panel (status=%d panel=%d)", statusIdx, panelIdx)
	}

	// Stale pre-poll LRU labels must not remain.
	for _, stale := range []string{"LRU load-balanced primary", "Load-Balance All Remote Sites (LRU)"} {
		if strings.Contains(page, stale) {
			t.Errorf("stale pre-poll label %q still present", stale)
		}
	}

	// Every dashboard JS file that calls adminApi must handle 401 session expiry.
	for _, name := range []string{
		"access_policy.js",
		"actions.js",
		"caller_keys.js",
		"connector_oauth.js",
		"connectors.js",
		"node_tokens.js",
		"robots_bypass.js",
		"secrets.js",
		"sharing.js",
	} {
		src := read("dashboard/" + name)
		if !strings.Contains(src, "=== 401") {
			t.Errorf("dashboard/%s does not handle 401 session expiry", name)
		}
	}
}
