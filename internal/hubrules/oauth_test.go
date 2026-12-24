package hubrules

import (
	"encoding/base64"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const (
	challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	loopback  = "http://127.0.0.1/cb"
)

func TestParseScopesAndResource(t *testing.T) {
	for raw, want := range map[string][]string{
		"":                                DefaultScopes,
		"offline_access":                  DefaultScopes,
		"openid":                          DefaultScopes,
		"openid offline_access":           DefaultScopes,
		"openid profile email crawl:read": {"crawl:read"},
		"mcp:call mcp:call crawl:read":    {"mcp:call", "crawl:read"},
	} {
		if got, ok := ParseScopes(raw); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v %v", raw, got, ok)
		}
	}
	for _, bad := range []string{"crawl:read admin", "openid root", "crawl:admin"} {
		if _, ok := ParseScopes(bad); ok {
			t.Errorf("unknown scope %q was accepted", bad)
		}
	}
	for raw, want := range map[string]bool{
		"": true, hubOrigin: true, hubOrigin + "/": true, hubOrigin + "/mcp": true, "https://HUB.example.com:443/mcp": true,
		hubOrigin + "/admin": false, "https://other.example.com/mcp": false, "http://hub.example.com/mcp": false, "x": false,
	} {
		if got, ok := ParseResource(raw, hubOrigin); ok != want || ok && got != hubOrigin+"/mcp" {
			t.Errorf("%q: %q %v", raw, got, ok)
		}
	}
	if !TokenIsFor("https://HUB.example.com/mcp", hubOrigin) || TokenIsFor("https://twin.example.com/mcp", hubOrigin) || TokenIsFor("", hubOrigin) {
		t.Error("an access token works only at the hub it was issued for")
	}
}

func TestReadRegistration(t *testing.T) {
	long := strings.Repeat("é", 100)
	c, refused := ReadRegistration(`{"client_name":" `+long+`","redirect_uris":["http://localhost/cb"],"application_type":"native"}`, hubOrigin, nil)
	if refused != nil || c.ClientName != long[:160] || c.ApplicationType != "native" {
		t.Fatalf("%+v %+v", c, refused)
	}
	if c, _ = ReadRegistration(`{"client_name":5,"redirect_uris":["http://localhost/cb"],"application_type":"evil"}`, hubOrigin, nil); c.ClientName != "MCP Client" || c.ApplicationType != "" {
		t.Errorf("%+v", c)
	}
	for body, want := range map[string]string{
		``:                                     "invalid_client_metadata",
		`{`:                                    "invalid_client_metadata",
		`[]`:                                   "invalid_client_metadata",
		`null`:                                 "invalid_client_metadata",
		`{}`:                                   "invalid_redirect_uri",
		`{"redirect_uris":[]}`:                 "invalid_redirect_uri",
		`{"redirect_uris":"http://localhost"}`: "invalid_redirect_uri",
		`{"redirect_uris":["http://localhost/cb",null]}`:                                            "invalid_redirect_uri",
		`{"redirect_uris":["http://localhost/cb","https://e.org"]}`:                                 "invalid_redirect_uri",
		`{"redirect_uris":["` + strings.Repeat(`http://localhost/","`, 10) + `http://localhost/"]}`: "invalid_redirect_uri",
	} {
		if _, refused := ReadRegistration(body, hubOrigin, nil); refused == nil || refused.Code != want || refused.Status != 400 {
			t.Errorf("%.60s: %+v, want %s", body, refused, want)
		}
	}
}

func TestGoogleOAuthRelayPathRestriction(t *testing.T) {
	allowed := []string{
		"claude.ai",
		"chatgpt.com",
		"oauth-redirect.googleusercontent.com",
		"oauth-redirect-sandbox.googleusercontent.com",
		"oauth-redirect-test.googleusercontent.com",
	}

	// Gemini's exact 6-URI RFC 7591 registration body (including client_secret_post) must be accepted.
	geminiBody := `{
		"client_name": "Gemini",
		"token_endpoint_auth_method": "client_secret_post",
		"grant_types": ["authorization_code", "refresh_token"],
		"response_types": ["code"],
		"redirect_uris": [
			"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-abc_123",
			"https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-abc_123",
			"https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-abc_123",
			"https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-abc_123",
			"https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-abc_123",
			"https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-abc_123"
		]
	}`
	client, refused := ReadRegistration(geminiBody, hubOrigin, allowed)
	if refused != nil || len(client.RedirectURIs) != 6 {
		t.Fatalf("expected Gemini 6-URI registration accepted, got client=%+v refused=%+v", client, refused)
	}

	// Non-Gemini paths, relay subdomains, dot segments, percent-encoded slashes/dots, queries, fragments, and non-443/empty ports must be rejected on all 3 relay hosts.
	for _, bad := range []string{
		"https://oauth-redirect.googleusercontent.com/r/my-gcp-project",
		"https://oauth-redirect-sandbox.googleusercontent.com/r/my-gcp-project",
		"https://oauth-redirect-test.googleusercontent.com/a/my-gcp-project",
		"https://evil.oauth-redirect.googleusercontent.com/r/my-gcp-project?q=1",
		"https://sub.oauth-redirect-sandbox.googleusercontent.com:8443/anything",
		"https://sub.oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-abc",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-",
		"https://oauth-redirect.googleusercontent.com/x/user_bound_custom-mcp-abc",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x/../evil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x/./evil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x/%2e%2e/evil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x%2Fevil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x%2fevil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x%252fevil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x%5Cevil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x%5cevil",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x?q=1",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x?",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x#frag",
		"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-x#",
		"https://oauth-redirect.googleusercontent.com:8443/r/user_bound_custom-mcp-x",
		"https://oauth-redirect.googleusercontent.com:/r/user_bound_custom-mcp-x",
		"https://oauth-redirect.googleusercontent.com//r/user_bound_custom-mcp-x",
	} {
		if ValidRedirectURI(bad, hubOrigin, allowed) {
			t.Errorf("Google relay URI %q was accepted, want rejected", bad)
		}
		if ValidRedirectURI(bad, hubOrigin, []string{"*.googleusercontent.com", "googleusercontent.com"}) {
			t.Errorf("Google relay URI %q was accepted under broad googleusercontent.com allowlist, want rejected", bad)
		}
	}

	// Uppercase relay host and explicit :443 on valid Gemini path still pass; other allowed hosts keep whole-host matching.
	for _, good := range []string{
		"https://OAUTH-REDIRECT.GOOGLEUSERCONTENT.COM/r/user_bound_custom-mcp-abc_123",
		"https://oauth-redirect.googleusercontent.com:443/a/user_bound_custom-mcp-abc_123",
		"https://claude.ai/api/mcp/auth_callback",
		"https://chatgpt.com/connector_platform_oauth_redirect",
		"https://chatgpt.com/connector/oauth/123?state=ok",
	} {
		if !ValidRedirectURI(good, hubOrigin, allowed) {
			t.Errorf("allowed URI %q was rejected, want accepted", good)
		}
	}
}

func TestSummarizeRejectedRegistrationAndTruthySwitch(t *testing.T) {
	for raw, want := range map[string]bool{
		"": false, "0": false, "false": false, "off": false, "no": false, "2": false,
		"1": true, "true": true, "TRUE": true, " yes ": true, "On": true,
	} {
		if got := IsTruthySwitch(raw); got != want {
			t.Errorf("IsTruthySwitch(%q) = %v, want %v", raw, got, want)
		}
	}

	rawBody := `{
		"client_name": "Probe",
		"client_secret": "super-secret-value-never-log",
		"initial_access_token": "iat-secret-never-log",
		"software_statement": "eyJhbGciOiJSUzI1NiJ9.secret-jwt",
		"jwks": {"keys":[{"kty":"oct","k":"jwks-secret-material"}]},
		"token_endpoint_auth_method": "client_secret_post",
		"grant_types": ["authorization_code", "refresh_token"],
		"response_types": ["code"],
		"redirect_uris": [
			"https://user:pass@oauth-redirect.googleusercontent.com/r/my-gcp-project?code=leakme&state=s#frag",
			"https://chatgpt.com/connector_platform_oauth_redirect?secret=nope",
			"cursor://user:pass@anysphere.cursor-mcp/oauth/callback?code=cursorleak",
			"javascript:alert(secret)",
			"not a url",
			123
		]
	}`
	refused := &OAuthError{Status: 400, Outcome: "invalid_redirect_uri", Code: "invalid_redirect_uri", Description: "Only loopback http:// or owner-allowlisted external https:// redirect URIs are allowed"}
	diag := SummarizeRejectedRegistration(rawBody, "Gemini-MCP/1.0\r\ninjected", refused)
	if diag.Reason != "invalid_redirect_uri" || diag.TokenEndpointAuthMethod != "client_secret_post" {
		t.Fatalf("unexpected diag summary: %+v", diag)
	}
	if !reflect.DeepEqual(diag.GrantTypes, []string{"authorization_code", "refresh_token"}) {
		t.Errorf("grantTypes = %v", diag.GrantTypes)
	}
	if !reflect.DeepEqual(diag.ResponseTypes, []string{"code"}) {
		t.Errorf("responseTypes = %v", diag.ResponseTypes)
	}
	wantURIs := []string{
		"https://oauth-redirect.googleusercontent.com/r/my-gcp-project",
		"https://chatgpt.com/connector_platform_oauth_redirect",
		"cursor://anysphere.cursor-mcp/oauth/callback",
		"(invalid)",
		"(invalid)",
		"(invalid)",
	}
	if !reflect.DeepEqual(diag.RedirectURIs, wantURIs) {
		t.Fatalf("redirectUris = %v, want %v", diag.RedirectURIs, wantURIs)
	}
	if diag.UserAgent != "Gemini-MCP/1.0injected" {
		t.Errorf("userAgent = %q", diag.UserAgent)
	}
	// Verify zero secrets, userinfo, query params, or fragments survive anywhere in the diagnostic fields.
	joined := strings.Join(append([]string{diag.Reason, diag.Problem, diag.TokenEndpointAuthMethod, diag.UserAgent}, diag.RedirectURIs...), " ")
	for _, secret := range []string{"super-secret", "iat-secret", "secret-jwt", "jwks-secret", "user:pass", "leakme", "cursorleak", "alert(secret)", "frag", "secret=nope"} {
		if strings.Contains(joined, secret) {
			t.Errorf("diagnostic leaked %q: %s", secret, joined)
		}
	}

	// Empty or non-JSON body never panics and returns non-nil slices.
	emptyDiag := SummarizeRejectedRegistration("{broken", "UA/1", OAuthRefused("registration_limit"))
	if emptyDiag.Reason != "rate_limited" || emptyDiag.RedirectURIs == nil || emptyDiag.GrantTypes == nil || emptyDiag.ResponseTypes == nil {
		t.Fatalf("unexpected empty diag: %+v", emptyDiag)
	}
}

func TestReadClientDocument(t *testing.T) {
	const id = "https://claude.ai/oauth/client.json"
	allowed := []string{"claude.ai", "example.com"}
	doc := func(id string) string {
		return `{"client_id":"` + id + `","client_name":"Claude","redirect_uris":["https://claude.ai/cb"]}`
	}
	if c := ReadClientDocument(id, 200, doc(id), hubOrigin, allowed); c == nil || c.ClientName != "Claude" {
		t.Fatalf("%+v", c)
	}
	for why, c := range map[string]*Client{
		"another document": ReadClientDocument(id, 200, doc("https://claude.ai/other"), hubOrigin, allowed),
		"a redirect":       ReadClientDocument(id, 302, doc(id), hubOrigin, allowed),
		"too long":         ReadClientDocument(id, 200, doc(id)+strings.Repeat(" ", 40<<10), hubOrigin, allowed),
		"not JSON":         ReadClientDocument(id, 200, "<html>", hubOrigin, allowed),
		"foreign redirect": ReadClientDocument(id, 200, strings.Replace(doc(id), "claude.ai/cb", "evil.com/cb", 1), hubOrigin, allowed),
	} {
		if c != nil {
			t.Errorf("%s was accepted", why)
		}
	}
	for _, bad := range []string{
		"http://claude.ai/x", "https://claude.ai", "https://claude.ai/", "https://evil.com/x", "https://claude.ai/a/../b",
		"https://claude.ai/a/%2e%2e/b", "https://claude.ai/x#y", "https://u@claude.ai/x", hubOrigin + "/x", "https://claude.ai/" + strings.Repeat("x", 512),
	} {
		if IsClientDocument(bad, hubOrigin, allowed) {
			t.Errorf("%.60s would be fetched", bad)
		}
	}
	if IsClientDocument("https://hub.example.com./x", hubOrigin, []string{"*.example.com"}) {
		t.Error("trailing dot bypassed self-origin exclusion in IsClientDocument")
	}
}

func TestCheckAuthorize(t *testing.T) {
	client := &Client{ClientID: "mcp_1", ClientName: "cli", RedirectURIs: []string{loopback, "https://gone.example.org/cb"}}
	good := url.Values{
		"client_id": {"mcp_1"}, "redirect_uri": {"http://127.0.0.1:5000/cb"}, "response_type": {"code"}, "state": {"s t"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	with := func(name, value string) string {
		q := url.Values{}
		for k, v := range good {
			q[k] = v
		}
		q.Set(name, value)
		return q.Encode()
	}
	consent, refused := CheckAuthorize(good.Encode(), client, hubOrigin, nil)
	if refused != nil || consent.State != "s t" || consent.Resource != hubOrigin+"/mcp" || consent.CodeChallenge != challenge {
		t.Fatalf("%+v %+v", consent, refused)
	}
	for _, tc := range []struct {
		query   string
		client  *Client
		status  int
		outcome string
	}{
		{good.Encode(), nil, 400, "unknown_client"},
		{with("client_id", "mcp_2"), client, 400, "unknown_client"},
		{good.Encode() + "&client_id=mcp_2", client, 400, "invalid_request"},
		{good.Encode() + "&redirect_uri=https://evil.com", client, 400, "invalid_request"},
		{with("redirect_uri", "https://evil.com/cb"), client, 400, "invalid_redirect_uri"},
		{with("redirect_uri", "https://gone.example.org/cb"), client, 400, "invalid_redirect_uri"}, // registered, no longer allowed
		{with("redirect_uri", ""), client, 400, "invalid_redirect_uri"},
		{with("response_type", "token"), client, 302, "unsupported_response_type"},
		{with("scope", "root"), client, 302, "invalid_scope"},
		{with("code_challenge_method", "plain"), client, 302, "invalid_request"},
		{with("code_challenge", "short"), client, 302, "invalid_request"},
		{with("code_challenge", ""), client, 302, "invalid_request"},
		{with("resource", "https://other.example.com/mcp"), client, 302, "invalid_target"},
	} {
		_, refused := CheckAuthorize(tc.query, tc.client, hubOrigin, nil)
		if refused == nil || refused.Status != tc.status || refused.Outcome != tc.outcome {
			t.Errorf("want %d %s, got %+v", tc.status, tc.outcome, refused)
			continue
		}
		if tc.status == 302 {
			u, _ := url.Parse(refused.Location)
			if q := u.Query(); u.Host != "127.0.0.1:5000" || q.Get("error") != tc.outcome || q.Get("iss") != hubOrigin || q.Get("state") != "s t" {
				t.Errorf("%s: %s", tc.outcome, refused.Location)
			}
		}
	}
}

func TestCheckConsent(t *testing.T) {
	consent := Consent{ClientID: "mcp_1", RedirectURI: "https://claude.ai/cb", State: "s", CSRF: "csrf-value-1234567890", Exp: 1000}
	allowed := []string{"claude.ai"}
	form := func(decision string) map[string]string {
		return map[string]string{"csrf": consent.CSRF, "decision": decision}
	}
	for _, tc := range []struct {
		why     string
		form    map[string]string
		consent *Consent
		cookie  string
		allowed []string
		now     int64
		outcome string
	}{
		{"approved", form("approve"), &consent, consent.CSRF, allowed, 999, ""},
		{"denied", form("deny"), &consent, consent.CSRF, allowed, 999, "access_denied"},
		{"no decision", form(""), &consent, consent.CSRF, allowed, 999, "access_denied"},
		{"odd decision", form("Approve"), &consent, consent.CSRF, allowed, 999, "access_denied"},
		{"forged", form("approve"), nil, consent.CSRF, allowed, 999, "invalid_csrf"},
		{"too late", form("approve"), &consent, consent.CSRF, allowed, 1000, "invalid_csrf"},
		{"no cookie", form("approve"), &consent, "", allowed, 999, "invalid_csrf"},
		{"other cookie", form("approve"), &consent, "x", allowed, 999, "invalid_csrf"},
		{"no field", map[string]string{"decision": "approve"}, &consent, consent.CSRF, allowed, 999, "invalid_csrf"},
		{"no CSRF at all", map[string]string{"decision": "approve"}, &Consent{RedirectURI: loopback, Exp: 1000}, "", allowed, 999, "invalid_csrf"},
		{"host removed meanwhile", form("approve"), &consent, consent.CSRF, nil, 999, "invalid_redirect_uri"},
	} {
		refused := CheckConsent(tc.form, tc.consent, tc.cookie, hubOrigin, tc.allowed, tc.now)
		got := ""
		if refused != nil {
			got = refused.Outcome
		}
		if got != tc.outcome {
			t.Errorf("%s: %q, want %q", tc.why, got, tc.outcome)
		}
	}
	if !SessionMayConsent(true, true, "https://claude.ai/cb") || !SessionMayConsent(true, false, loopback) ||
		SessionMayConsent(true, false, "https://claude.ai/cb") || SessionMayConsent(false, true, loopback) {
		t.Error("the owner's token session approves only programs on the same computer")
	}
}

func TestCheckCode(t *testing.T) {
	issued := &Consent{ClientID: "mcp_1", RedirectURI: loopback, CodeChallenge: challenge, Resource: hubOrigin + "/mcp"}
	with := func(name, value string) map[string]string {
		p := map[string]string{"code": "c", "code_verifier": strings.Repeat("v", 43), "client_id": "mcp_1", "redirect_uri": loopback}
		p[name] = value
		return p
	}
	for _, tc := range []struct {
		params    map[string]string
		issued    *Consent
		challenge string
		outcome   string
	}{
		{with("", ""), issued, challenge, ""},
		{with("resource", hubOrigin), issued, challenge, ""},
		{with("", ""), nil, challenge, "invalid_grant"},
		{with("client_id", "mcp_2"), issued, challenge, "client_mismatch"},
		{with("redirect_uri", "http://127.0.0.1:5/cb"), issued, challenge, "client_mismatch"},
		{with("", ""), issued, "other", "pkce_failed"},
		{with("", ""), issued, "", "pkce_failed"},
		{with("resource", "https://other.example.com/mcp"), issued, challenge, "invalid_target"},
		{with("code_verifier", "short"), issued, challenge, "invalid_request"},
		{with("code", ""), issued, challenge, "invalid_request"},
	} {
		got := ""
		if refused := CheckCode(tc.params, tc.issued, tc.challenge, hubOrigin); refused != nil {
			got = refused.Outcome
		}
		if got != tc.outcome {
			t.Errorf("%v: %q, want %q", tc.params, got, tc.outcome)
		}
	}
}

func TestCheckRotation(t *testing.T) {
	token := func(used bool) *StoredRefresh { return &StoredRefresh{ClientID: "mcp_1", ExpiresAt: 1000, Used: used} }
	for _, tc := range []struct {
		why  string
		r    RotationRequest
		want string
	}{
		{"genuine", RotationRequest{ClientID: "mcp_1", NowMs: 1, Token: token(false)}, "rotate"},
		{"unknown secret", RotationRequest{ClientID: "mcp_1", NowMs: 1}, "refuse"},
		{"wrong client", RotationRequest{ClientID: "mcp_2", NowMs: 1, Token: token(false)}, "refuse"},
		{"no client", RotationRequest{NowMs: 1, Token: &StoredRefresh{ExpiresAt: 1000}}, "refuse"},
		{"a used token from the wrong client must not end the grant", RotationRequest{ClientID: "mcp_2", NowMs: 1, Token: token(true)}, "refuse"},
		{"replay", RotationRequest{ClientID: "mcp_1", NowMs: 1, Token: token(true)}, "revoke"},
		{"replay is not hidden by the limit", RotationRequest{ClientID: "mcp_1", NowMs: 1, Token: token(true), WindowCount: 9, WindowEndMs: 50}, "revoke"},
		{"expired", RotationRequest{ClientID: "mcp_1", NowMs: 1000, Token: token(false)}, "expire"},
		{"fifth in the window", RotationRequest{ClientID: "mcp_1", NowMs: 1, Token: token(false), WindowCount: 5, WindowEndMs: 50}, "rotate"},
		{"seventh in the window", RotationRequest{ClientID: "mcp_1", NowMs: 1, Token: token(false), WindowCount: 6, WindowEndMs: 50}, "slow_down"},
		{"window over", RotationRequest{ClientID: "mcp_1", NowMs: 51, Token: token(false), WindowCount: 6, WindowEndMs: 50}, "rotate"},
	} {
		if got := CheckRotation(tc.r); got.Action != tc.want || (tc.want == "slow_down") != (got.RetryAfterSec > 0) {
			t.Errorf("%s: %+v, want %s", tc.why, got, tc.want)
		}
	}
}

func TestReadLineage(t *testing.T) {
	rand, sig := strings.Repeat("r", 32), strings.Repeat("s", 22)
	if got := ReadLineage("efr_grant_12345678.7."+rand+"."+sig, "mcp_1"); got != (Lineage{"grant_12345678.7.mcp_1." + rand, "grant_12345678", 7, sig}) {
		t.Errorf("%+v", got)
	}
	for _, token := range []string{"", "efr_" + rand, "efr_grant_12345678.7." + rand, "efr_grant_12345678.-1." + rand + "." + sig,
		"efr_grant_12345678.7." + rand + "." + sig + "\n", "efr_grant_x.7." + rand + "." + sig} {
		if got := ReadLineage(token, "mcp_1"); got != (Lineage{}) {
			t.Errorf("%q: %+v", token, got)
		}
	}
}

func TestApplyBasicClientAuth(t *testing.T) {
	b64 := func(s string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(s)) }

	for _, tc := range []struct {
		name    string
		init    map[string]string
		auth    string
		wantID  string
		wantErr bool
	}{
		{"empty header", map[string]string{}, "", "", false},
		{"bearer ignored", map[string]string{"client_id": "mcp_1"}, "Bearer tok", "mcp_1", false},
		{"basic-like prefix ignored", map[string]string{"client_id": "mcp_1"}, "BasicAuth tok", "mcp_1", false},
		{"bare basic rejected", map[string]string{}, "Basic", "", true},
		{"basic tab separator", map[string]string{}, "Basic\t" + base64.StdEncoding.EncodeToString([]byte("mcp_tab:")), "mcp_tab", false},
		{"basic empty secret", map[string]string{}, b64("mcp_abc123:"), "mcp_abc123", false},
		{"basic with secret", map[string]string{}, "basic " + base64.StdEncoding.EncodeToString([]byte("mcp_abc123:ignored")), "mcp_abc123", false},
		{"basic RFC6749 url-encoded CIMD", map[string]string{}, b64(url.QueryEscape("https://claude.ai/oauth/client.json") + ":"), "https://claude.ai/oauth/client.json", false},
		{"matching body and basic", map[string]string{"client_id": "mcp_abc123"}, b64("mcp_abc123:"), "mcp_abc123", false},
		{"conflicting body and basic", map[string]string{"client_id": "mcp_other"}, b64("mcp_abc123:"), "mcp_other", true},
		{"nil params with basic rejected", nil, b64("mcp_abc123:"), "", true},
		{"oversized basic rejected", map[string]string{}, "Basic " + strings.Repeat("A", maxBasicAuthEncodedBytes+4), "", true},
		{"bad base64", map[string]string{}, "Basic !!!not-base64!!!", "", true},
		{"missing colon", map[string]string{}, b64("mcp_abc123"), "", true},
		{"empty client_id", map[string]string{}, b64(":secret"), "", true},
		{"bad percent escape", map[string]string{}, b64("mcp_%ZZ:"), "", true},
		{"invalid utf8 in id", map[string]string{}, b64("mcp_%FF:"), "", true},
		{"control char in id", map[string]string{}, b64("mcp_a%0Ab:"), "", true},
	} {
		err := ApplyBasicClientAuth(tc.init, tc.auth)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err=%v, wantErr=%v", tc.name, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && tc.init["client_id"] != tc.wantID {
			t.Errorf("%s: client_id=%q, want %q", tc.name, tc.init["client_id"], tc.wantID)
		}
	}
}

func TestV2913ConfidentialClientRulesAndGrace(t *testing.T) {
	hubOrigin := "https://hub.example.com"
	allowed := []string{
		"oauth-redirect.googleusercontent.com",
		"oauth-redirect-sandbox.googleusercontent.com",
		"oauth-redirect-test.googleusercontent.com",
	}

	// ServerMetadata advertises none + client_secret_post + client_secret_basic.
	meta := ServerMetadata(hubOrigin)
	wantMethods := []string{"none", "client_secret_post", "client_secret_basic"}
	if got, _ := meta["token_endpoint_auth_methods_supported"].([]string); !reflect.DeepEqual(got, wantMethods) {
		t.Fatalf("token_endpoint_auth_methods_supported = %v, want %v", got, wantMethods)
	}
	if got, _ := meta["revocation_endpoint_auth_methods_supported"].([]string); !reflect.DeepEqual(got, wantMethods) {
		t.Fatalf("revocation_endpoint_auth_methods_supported = %v, want %v", got, wantMethods)
	}

	// ParseResource accepts trailing slash on /mcp/ and canonicalizes to /mcp.
	if res, ok := ParseResource("https://hub.example.com/mcp/", hubOrigin); !ok || res != "https://hub.example.com/mcp" {
		t.Fatalf("ParseResource(/mcp/) = %q, %v", res, ok)
	}

	// Registration retains client_secret_post and only exposes client_secret when minted.
	geminiBody := `{
		"client_name": "Gemini",
		"token_endpoint_auth_method": "client_secret_post",
		"redirect_uris": ["https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1"]
	}`
	client, refused := ReadRegistration(geminiBody, hubOrigin, allowed)
	if refused != nil || client.EffectiveAuthMethod() != "client_secret_post" || !client.NeedsSecret() {
		t.Fatalf("unexpected confidential client: %+v refused=%+v", client, refused)
	}
	client.ClientID = "mcp_gem1"
	client.ClientSecret = "efs_plain_secret_value"
	client.ClientSecretHash = "hash_abc"
	reply := client.RegistrationReply(1_700_000_000_000)
	if reply["token_endpoint_auth_method"] != "client_secret_post" || reply["client_secret"] != "efs_plain_secret_value" || reply["client_secret_expires_at"] != int64(0) {
		t.Fatalf("unexpected confidential RegistrationReply: %+v", reply)
	}

	// VerifyClientSecret enforces exact clientId + hash match for confidential clients, skips public clients.
	if err := VerifyClientSecret(&client, "mcp_gem1", "hash_abc"); err != nil {
		t.Fatalf("expected valid secret accepted, got %+v", err)
	}
	if err := VerifyClientSecret(&client, "mcp_gem1", ""); err == nil || err.Status != 401 || err.Code != "invalid_client" {
		t.Fatalf("expected 401 invalid_client for missing secret, got %+v", err)
	}
	if err := VerifyClientSecret(&client, "mcp_gem1", "wrong_hash"); err == nil || err.Status != 401 || err.Code != "invalid_client" {
		t.Fatalf("expected 401 invalid_client for wrong secret, got %+v", err)
	}
	pub := Client{ClientID: "mcp_pub", ClientName: "CLI"}
	if err := VerifyClientSecret(&pub, "mcp_pub", ""); err != nil {
		t.Fatalf("expected public client accepted without secret, got %+v", err)
	}

	// ApplyBasicClientAuth extracts and URL-unescapes client_secret and detects conflicts.
	basicParams := map[string]string{}
	basicHdr := "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape("mcp_gem1")+":"+url.QueryEscape("efs_a+b/c=1")))
	if err := ApplyBasicClientAuth(basicParams, basicHdr); err != nil {
		t.Fatalf("ApplyBasicClientAuth failed: %v", err)
	}
	if basicParams["client_id"] != "mcp_gem1" || basicParams["client_secret"] != "efs_a+b/c=1" {
		t.Fatalf("unexpected basicParams: %+v", basicParams)
	}
	conflictParams := map[string]string{"client_secret": "other_secret"}
	if err := ApplyBasicClientAuth(conflictParams, basicHdr); err == nil {
		t.Fatalf("expected conflict error when Basic secret differs from body secret")
	}

	// InspectCallerToken emits error="invalid_token" when a rejected token is presented, and bare BearerChallenge otherwise.
	noTok := InspectCallerToken("POST", "/mcp", "", "", hubOrigin, "", []string{"owner-secret-0123456789abcdef"})
	if strings.Contains(noTok.WWWAuthenticate, "error=") || !strings.Contains(noTok.WWWAuthenticate, "resource_metadata=") {
		t.Fatalf("unauthenticated challenge should omit error=, got %q", noTok.WWWAuthenticate)
	}
	badTok := InspectCallerToken("POST", "/mcp/", "Bearer efa_expired_token", "", hubOrigin, "", []string{"owner-secret-0123456789abcdef"})
	if badTok.KeyScope != "mcp" || !strings.Contains(badTok.WWWAuthenticate, `error="invalid_token"`) || !strings.Contains(badTok.WWWAuthenticate, "resource_metadata=") {
		t.Fatalf("expired bearer challenge should include invalid_token and mcp scope, got %+v", badTok)
	}

	// SummarizeRejectedTokenRequest strips control chars and never leaks secrets.
	diag := SummarizeRejectedTokenRequest("refresh_token", "mcp_gem1", "client_secret_post", "Gemini\r\nAgent", &OAuthError{Status: 401, Outcome: "invalid_client", Code: "invalid_client", Description: "Client authentication failed"})
	if diag["msg"] != "edgefetch.oauth_token_rejected" || diag["reason"] != "invalid_client" || diag["userAgent"] != "GeminiAgent" {
		t.Fatalf("unexpected token rejection diag: %+v", diag)
	}

	// Confidential refresh grace window: accepts R_k inside 30s, rejects public clients and >30s replays.
	usedAt := int64(100_000)
	usedRow := &StoredRefreshRow{
		TokenHash: "h_r0", GrantID: "grant_g1", Kind: "refresh_used", ClientID: "mcp_gem1", ClientName: "Gemini",
		ScopesJSON: `["crawl:read","crawl:fetch"]`, Resource: "https://hub.example.com/mcp", UserID: "owner", UserRole: "owner",
		UsedAt: &usedAt, RotationCounter: 0, CreatedAt: 1_000, ExpiresAt: 9_000_000,
	}
	activeRow := &StoredRefreshRow{
		TokenHash: "h_r1", GrantID: "grant_g1", Kind: "refresh", ClientID: "mcp_gem1", ClientName: "Gemini",
		ScopesJSON: `["crawl:read","crawl:fetch"]`, Resource: "https://hub.example.com/mcp", UserID: "owner", UserRole: "owner",
		RotationCounter: 1, CreatedAt: 1_000, ExpiresAt: 9_000_000,
	}
	hint := CheckActiveRefreshWithGrace(usedRow, activeRow, true, usedAt+5_000, MaxRotations, usedAt+60_000)
	if hint == nil || !hint.GraceHit || hint.Limited || hint.RotationCounter != 0 {
		t.Fatalf("expected non-limited grace hint inside 30s even at MaxRotations for confidential client, got %+v", hint)
	}
	if CheckActiveRefreshWithGrace(usedRow, activeRow, false, usedAt+5_000, 1, usedAt+60_000) != nil {
		t.Fatalf("public client must never receive grace hint")
	}
	if CheckActiveRefreshWithGrace(usedRow, activeRow, true, usedAt+ConfidentialRefreshGraceMs+1, 1, usedAt+60_000) != nil {
		t.Fatalf("expired grace window must return nil hint")
	}
	gracePlan := PrepareRefreshRotation(PrepareRotationInput{
		ClientID: "mcp_gem1", ConfidentialClient: true, NowMs: usedAt + 5_000,
		NextRefreshHash: "h_r1", Row: usedRow, ActiveRefreshRow: activeRow,
		// Even at the 6th rotation/min ceiling, an idempotent 30s grace replay must succeed without 429 slow_down.
		RLRow: &RefreshRateWindow{Count: MaxRotations, ResetAt: usedAt + 60_000},
	})
	if !gracePlan.GraceReplay || gracePlan.Proceed || gracePlan.EndGrantID != "" || gracePlan.Result == nil || !gracePlan.Result.GraceHit {
		t.Fatalf("expected zero-write GraceReplay plan even at MaxRotations, got %+v", gracePlan)
	}
	expiredGrace := PrepareRefreshRotation(PrepareRotationInput{
		ClientID: "mcp_gem1", ConfidentialClient: true, NowMs: usedAt + ConfidentialRefreshGraceMs + 1,
		NextRefreshHash: "h_r1", Row: usedRow, ActiveRefreshRow: activeRow,
	})
	if expiredGrace.GraceReplay || expiredGrace.EndGrantID != "grant_g1" || expiredGrace.Refusal == nil || !expiredGrace.Refusal.ReplayDetected {
		t.Fatalf("expected replay revocation past 30s grace window, got %+v", expiredGrace)
	}
}
