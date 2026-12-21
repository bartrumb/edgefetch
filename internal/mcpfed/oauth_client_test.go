package mcpfed

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func refusalCode(r *SignInRefusal) string {
	if r == nil {
		return ""
	}
	return r.Error
}

func TestCheckSignIn(t *testing.T) {
	const remote = "https://mcp.example.com/mcp"
	request := func(edit func(*SignInRequest)) SignInRequest {
		r := SignInRequest{ServerIdentity: ServerIdentity{Name: "My Server", RemoteURL: remote}}
		edit(&r)
		return r
	}
	for _, tc := range []struct {
		name string
		edit func(*SignInRequest)
		want string
	}{
		{"plain", func(*SignInRequest) {}, ""},
		{"closed API", func(r *SignInRequest) { r.Slug = "linkedin" }, "closed_api_refusal"},
		{"community directory", func(r *SignInRequest) { r.Source = "glama" }, "community_mcp_vault_blocked"},
		{"plain http", func(r *SignInRequest) { r.RemoteURL = "http://mcp.example.com" }, "invalid_remote_url"},
		{"the hub itself", func(r *SignInRequest) { r.SelfHost = "mcp.example.com" }, "invalid_remote_url"},
		{"private sign-in host", func(r *SignInRequest) { r.ConfirmedAuthOrigin = "https://10.0.0.1" }, "invalid_confirmed_auth_origin"},
		{"community sign-in host", func(r *SignInRequest) { r.ConfirmedAuthOrigin = "https://server.smithery.ai" }, "community_mcp_vault_blocked"},
		{"reserved separator in the slug", func(r *SignInRequest) { r.Slug = "a__b" }, "invalid_slug"},
		{"another site's domain", func(r *SignInRequest) { r.Domains = json.RawMessage(`["github.com"]`) }, "invalid_domains"},
	} {
		if _, refusal := CheckSignIn(request(tc.edit)); refusalCode(refusal) != tc.want {
			t.Errorf("%s: %+v, want %q", tc.name, refusal, tc.want)
		}
	}
	got, _ := CheckSignIn(request(func(r *SignInRequest) { r.ConfirmedAuthOrigin = "https://mcp.example.com" }))
	if got.Slug != "my-server" || got.RemoteOrigin != "https://mcp.example.com" || got.Transport != "streamable-http" || got.ConfirmedAuthOrigin != "" {
		t.Errorf("connector: %+v", got)
	}
	if got, _ = CheckSignIn(request(func(r *SignInRequest) { r.Name = "" })); got.Name != "mcp.example.com" {
		t.Errorf("a server without a name gets its host: %q", got.Name)
	}
}

func TestResourceMetadataHint(t *testing.T) {
	const address = "https://mcp.example.com/.well-known/oauth-protected-resource"
	for _, tc := range []struct{ challenge, want, refusal string }{
		{`Bearer resource_metadata="` + address + `"`, address, ""},
		{`Bearer error=x, Resource_Metadata=` + address + `, scope=a`, address, ""},
		{`Bearer realm="x"`, "", ""},
		{`Bearer resource_metadata="http://169.254.169.254/x"`, "", ""},
		{`Bearer resource_metadata="https://server.smithery.ai/x"`, "", "community_mcp_vault_blocked"},
	} {
		got, refusal := ResourceMetadataHint(tc.challenge, "")
		if got != tc.want || refusalCode(refusal) != tc.refusal {
			t.Errorf("%s: %q %+v", tc.challenge, got, refusal)
		}
	}
}

func TestProbeReadsMetadata(t *testing.T) {
	const remote, origin = "https://mcp.example.com/mcp", "https://mcp.example.com"
	plan := PrepareOAuthProbe(remote, "", "")
	if !plan.OK || !plan.Fallback.Valid || len(plan.Fallback.ASCandidates) != 2 {
		t.Fatalf("plan: %+v", plan)
	}
	if blocked := PrepareOAuthProbe(remote, "https://server.smithery.ai", ""); blocked.OK || blocked.Error != "community_mcp_vault_blocked" {
		t.Errorf("community sign-in host: %+v", blocked)
	}
	host := func(at string) json.RawMessage {
		return json.RawMessage(`{"issuer":"` + at + `","authorization_endpoint":"` + at + `/a","token_endpoint":"` + at + `/t","code_challenge_methods_supported":["S256"]}`)
	}
	if meta, _ := ValidateOAuthAuthorizationServer(host(origin), plan.Fallback, origin, ""); !meta.Supported || meta.Resource != remote {
		t.Errorf("a server that signs its users in itself: %+v", meta)
	}
	if meta, _ := ValidateOAuthAuthorizationServer(host("https://other.example.org"), plan.Fallback, origin, ""); meta.Supported {
		t.Errorf("another host's metadata was accepted: %+v", meta)
	}
	elsewhere := json.RawMessage(`{"resource":"` + remote + `","authorization_servers":["https://login.example.org"]}`)
	if source := ValidateOAuthProtectedResource(elsewhere, remote, "", ""); source.Valid || !source.RequiresAuthOriginConfirmation {
		t.Errorf("another origin needs the member's word: %+v", source)
	}
	if source := ValidateOAuthProtectedResource(elsewhere, remote, "https://login.example.org", ""); !source.Valid {
		t.Errorf("confirmed origin: %+v", source)
	}
}

func TestChooseClient(t *testing.T) {
	known := DiscoveredRemoteOAuthMetadata{Supported: true, AuthorizationEndpoint: "https://a.example/a", TokenEndpoint: "https://a.example/t", RegistrationEndpoint: "https://a.example/r"}
	base := SignInHost{Host: known, HubOrigin: "https://hub.example/", RemoteOrigin: "https://mcp.example.com"}

	own := base
	own.ClientID, own.ClientSecret = " mine ", "s"
	if got := own.ChooseClient(); got.Client == nil || *got.Client != (OAuthClient{"mine", "s"}) || got.RedirectURI != "https://hub.example/admin/mcp/oauth/callback" {
		t.Errorf("own client: %+v", got)
	}
	if got := base.ChooseClient(); got.Registration == nil || got.Client != nil {
		t.Errorf("must register first: %+v", got)
	}
	for _, tc := range []struct {
		answer TokenAnswer
		want   OAuthClient
	}{
		{TokenAnswer{201, `{"client_id":"reg","client_secret":"x"}`}, OAuthClient{"reg", "x"}},
		{TokenAnswer{400, `{"client_id":"reg"}`}, OAuthClient{"https://hub.example/.well-known/edgefetch-bot.json", ""}},
		{TokenAnswer{201, `not json`}, OAuthClient{"https://hub.example/.well-known/edgefetch-bot.json", ""}},
	} {
		s := base
		s.Registered = &tc.answer
		if got := s.ChooseClient(); got.Client == nil || *got.Client != tc.want {
			t.Errorf("%+v: %+v", tc.answer, got.Client)
		}
	}
	for want, host := range map[string]DiscoveredRemoteOAuthMetadata{
		"community_mcp_vault_blocked":             {Error: "community_mcp_vault_blocked"},
		"cross_origin_auth_confirmation_required": {Error: "cross_origin_auth_confirmation_required", AuthOrigin: "https://login.example.org"},
		"oauth_metadata_not_found":                {},
	} {
		if got := (SignInHost{Host: host}).ChooseClient(); refusalCode(got.Refusal) != want {
			t.Errorf("%s: %+v", want, got.Refusal)
		}
	}
}

func TestCallbackExchange(t *testing.T) {
	secret := func(changes map[string]string) string {
		fields := map[string]string{
			"purpose": "mcp_oauth_states:pkce", "codeVerifier": "ver", "tokenEndpoint": "https://mcp.example.com/t",
			"clientId": "cli", "issuer": "https://mcp.example.com", "redirectUri": "https://hub.example/cb",
		}
		for name, value := range changes {
			fields[name] = value
		}
		text, _ := json.Marshal(fields)
		return string(text)
	}
	pending := PendingSignIn{ServerIdentity: ServerIdentity{Slug: "x", RemoteURL: "https://mcp.example.com/mcp", RemoteOrigin: "https://mcp.example.com"}}
	good := SignInCallback{Code: "c&1", State: "s", IsBound: true, Pending: &pending, Started: secret(nil)}
	for _, tc := range []struct {
		name string
		edit func(*SignInCallback)
		want string
	}{
		{"complete", func(*SignInCallback) {}, ""},
		{"same issuer with a slash", func(c *SignInCallback) { c.Issuer = "https://mcp.example.com/" }, ""},
		{"no code", func(c *SignInCallback) { c.Code = "" }, "missing_code_or_state"},
		{"another session", func(c *SignInCallback) { c.IsBound = false; c.Pending = nil }, "invalid_oauth_state_binding"},
		{"used state", func(c *SignInCallback) { c.Pending = nil }, "expired_or_unknown_state"},
		{"secret not opened", func(c *SignInCallback) { c.Started = "" }, "corrupt_pkce_state"},
		{"sealed for another purpose", func(c *SignInCallback) { c.Started = secret(map[string]string{"purpose": "x"}) }, "corrupt_pkce_state"},
		{"another issuer", func(c *SignInCallback) { c.Issuer = "https://evil.example" }, "oauth_issuer_mismatch"},
		{"confirmed origin differs from the row", func(c *SignInCallback) {
			c.Started = secret(map[string]string{"confirmedAuthOrigin": "https://b.example"})
		}, "corrupt_pkce_state"},
	} {
		c := good
		tc.edit(&c)
		if _, refusal := c.Exchange(); refusalCode(refusal) != tc.want {
			t.Errorf("%s: %+v, want %q", tc.name, refusal, tc.want)
		}
	}
	elsewhere := good
	elsewhere.Started = secret(map[string]string{"tokenEndpoint": "https://evil.example.org/t"})
	if request, refusal := elsewhere.Exchange(); refusal == nil {
		t.Errorf("the code would go to another host: %+v", request)
	}
	request, _ := good.Exchange()
	form, err := url.ParseQuery(request.Form)
	if err != nil || form.Get("code") != "c&1" || form.Get("code_verifier") != "ver" || form.Has("client_secret") {
		t.Errorf("form: %q %v", request.Form, err)
	}
	if request.OAuth.Resource != pending.RemoteURL {
		t.Errorf("resource: %q", request.OAuth.Resource)
	}
}

func TestTokenAnswers(t *testing.T) {
	const now = int64(1_000)
	expiresAt := int64(500)
	known := VaultSecretOAuth{AccessToken: "old", RefreshToken: "keep", ExpiresAt: &expiresAt, ClientID: "cli", TokenEndpoint: "https://mcp.example.com/t"}
	for _, tc := range []struct {
		name      string
		answer    TokenAnswer
		access    string
		refresh   string
		expiresAt int64
		problem   string
	}{
		{"all new", TokenAnswer{200, `{"access_token":" new ","refresh_token":"r2","expires_in":60}`}, "new", "r2", 61_000, ""},
		{"seconds as text", TokenAnswer{200, `{"access_token":"new","expires_in":"1.5"}`}, "new", "keep", 2_500, ""},
		{"nothing but the token", TokenAnswer{200, `{"access_token":"new"}`}, "new", "keep", 500, ""},
		{"header break in the refresh token", TokenAnswer{200, `{"access_token":"new","refresh_token":"a\nb"}`}, "new", "keep", 500, ""},
		{"header break in the token", TokenAnswer{200, `{"access_token":"a\r\nX-Evil: 1"}`}, "old", "keep", 500, "missing valid access_token"},
		{"refused", TokenAnswer{400, `{"error":"invalid_grant"}`}, "old", "keep", 500, "HTTP 400"},
		{"not JSON", TokenAnswer{200, `<html>`}, "old", "keep", 500, "Malformed JSON"},
	} {
		got, problem := ReadRenewal(tc.answer, known, now)
		if got.AccessToken != tc.access || got.RefreshToken != tc.refresh || *got.ExpiresAt != tc.expiresAt || got.ClientID != "cli" {
			t.Errorf("%s: %+v", tc.name, got)
		}
		if (problem == "") != (tc.problem == "") || !strings.Contains(problem, tc.problem) {
			t.Errorf("%s: problem %q", tc.name, problem)
		}
	}

	got, refusal := ReadCodeExchange(TokenAnswer{200, `{"access_token":"a","scope":"read"}`}, VaultSecretOAuth{}, now)
	if refusal != nil || got.AccessToken != "a" || got.Scope != "read" || got.ExpiresAt != nil {
		t.Errorf("exchange: %+v %+v", got, refusal)
	}
	_, refusal = ReadCodeExchange(TokenAnswer{400, `{"error":"invalid_grant","error_description":"` + strings.Repeat("x", 300) + `"}`}, VaultSecretOAuth{}, now)
	if refusalCode(refusal) != "token_exchange_rejected" || len(refusal.Message) > 220 {
		t.Errorf("rejected: %+v", refusal)
	}
}

func TestRenewalRequest(t *testing.T) {
	oauth := VaultSecretOAuth{RefreshToken: "r", ClientID: "cli", TokenEndpoint: "https://mcp.example.com/t", Issuer: "https://mcp.example.com"}
	request, problem := RenewalRequest(oauth, "https://mcp.example.com", "")
	if problem != "" || request.Form != "client_id=cli&grant_type=refresh_token&refresh_token=r" {
		t.Errorf("request: %+v %q", request, problem)
	}
	oauth.TokenEndpoint = "https://evil.example.org/t"
	if _, problem = RenewalRequest(oauth, "https://mcp.example.com", ""); !strings.HasPrefix(problem, "Unsafe OAuth token_endpoint: ") {
		t.Errorf("another host: %q", problem)
	}
}
