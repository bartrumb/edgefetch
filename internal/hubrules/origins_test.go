package hubrules

import "testing"

const hubOrigin = "https://hub.example.com"

func TestTrustedBrowserOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin string
		want   bool
	}{
		{"", true},
		{"https://claude.ai", true},
		{"https://app.claude.ai", true},
		{"https://grok.com", true},
		{"https://x.ai", true},
		{"https://console.x.ai", true},
		{"https://gemini.google.com", true},
		{"https://aistudio.google.com", true},
		{"https://www.perplexity.ai", true},
		{"https://chat.mistral.ai", true},
		{"https://smithery.ai", true},
		{"https://HUB.example.com:8443", true},
		{"https://tools.partner.org", true},
		{"http://localhost:5173", true},
		{"http://[::1]:5173", true},
		{"vscode-webview://abc123", true},
		{"vscode-webview://", false},
		{"vscode-webview://a.evil.com/x", false},
		{"http://claude.ai", false},
		{"http://grok.com", false},
		{"https://grok.com.evil.com", false},
		{"https://claude.ai.evil.com", false},
		{"https://notclaude.ai", false},
		{"https://evil.com#https://claude.ai", false},
		{"https://claude.ai@evil.com", false},
		{"https://evil.com\\.claude.ai", false},
		{"https://localhost.evil.com", false},
		{"null", false},
		{"not-a-url", false},
		{"file:///etc/passwd", false},
	} {
		if got := TrustedBrowserOrigin(tc.origin, hubOrigin, []string{"*.partner.org"}); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.origin, got, tc.want)
		}
	}

	trusted, cors := OAuthBrowserOrigin("https://grok.com", hubOrigin, nil)
	if !trusted || cors["access-control-allow-origin"] != "https://grok.com" {
		t.Fatalf("expected https://grok.com trusted with matching CORS origin, got trusted=%v cors=%+v", trusted, cors)
	}
	allowHeaders := cors["access-control-allow-headers"]
	for _, h := range []string{"mcp-session-id", "traceparent", "mcp-protocol-version"} {
		if !containsFoldToken(allowHeaders, h) {
			t.Errorf("OAuthBrowserOrigin access-control-allow-headers %q missing %q", allowHeaders, h)
		}
	}
}

func containsFoldToken(csv, want string) bool {
	for start := 0; start < len(csv); {
		end := start
		for end < len(csv) && csv[end] != ',' {
			end++
		}
		tok := csv[start:end]
		for len(tok) > 0 && tok[0] == ' ' {
			tok = tok[1:]
		}
		for len(tok) > 0 && tok[len(tok)-1] == ' ' {
			tok = tok[:len(tok)-1]
		}
		if tok == want {
			return true
		}
		start = end + 1
	}
	return false
}

func TestSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		site, origin string
		want         bool
	}{
		{"", "", true},
		{"same-origin", "https://hub.example.com", true},
		{"", "https://HUB.example.com:443", true},
		{"same-origin", "null", true},
		{"", "null", false},
		{"none", "null", false},
		{"cross-site", "https://hub.example.com", false},
		{"same-site", "", false},
		{"", "https://evil.example.com", false},
		{"", "http://hub.example.com", false},
		{"", "https://hub.example.com:8443", false},
		{"", "http://localhost:8787", false},
		{"", "https://hub.example.com.evil.org", false},
		{"", "garbage", false},
	} {
		if got := SameOrigin(tc.site, tc.origin, hubOrigin, "", "http://127.0.0.1:8787"); got != tc.want {
			t.Errorf("%q %q: %v, want %v", tc.site, tc.origin, got, tc.want)
		}
	}
}

func TestHostCookie(t *testing.T) {
	const name = "ef_admin_session"
	for _, tc := range []struct {
		header string
		secure bool
		want   string
	}{
		{"a=1; __Host-ef_admin_session=good", true, "good"},
		{"ef_admin_session=tossed", true, ""},
		{"ef_admin_session=tossed; __Host-ef_admin_session=good", true, "good"},
		{"ef_admin_session=dev", false, "dev"},
		{"ef_admin_session=dev; __Host-ef_admin_session=good", false, "good"},
		{"__Host-ef_admin_session=; ef_admin_session=dev", false, ""},
		{"xef_admin_session=1", false, ""},
		{"ef_admin_session=a%20b+c", false, "a b+c"},
		{"ef_admin_session=%zz", false, "%zz"},
		{"", false, ""},
	} {
		if got := HostCookie(tc.header, name, tc.secure); got != tc.want {
			t.Errorf("%q secure=%v: %q, want %q", tc.header, tc.secure, got, tc.want)
		}
	}
	if !SecureCookies("http://127.0.0.1:8787", " HTTPS://hub.example.com") || SecureCookies("http://127.0.0.1:8787", "") {
		t.Error("cookies are secure if either address is https")
	}
}

func TestValidRedirectURI(t *testing.T) {
	allowed := []string{"*.example.com", ".partner.org", "claude.ai."}
	for uri, want := range map[string]bool{
		"http://127.0.0.1:19999/cb":                     true,
		"http://localhost/cb?x=1":                       true,
		"http://[::1]:1/cb":                             true,
		"https://claude.ai/api/mcp/cb":                  true,
		"https://app.partner.org/cb":                    true,
		"https://example.com/cb":                        true,
		"https://hub.example.com/x":                     false, // the hub itself
		"https://hub.example.com:443/x":                 false,
		"https://hub.example.com./x":                    false,
		"https://claude.ai./api/mcp/cb":                 false,
		"http://localhost./cb":                          false,
		"https://evil.com/cb":                           false,
		"https://evil-example.com/cb":                   false,
		"https://claude.ai@evil.com/cb":                 false,
		"https://user:pw@claude.ai/cb":                  false,
		"http://claude.ai/cb":                           false,
		"http://127.0.0.1.evil.com/cb":                  false,
		"http://localhost/#":                            false,
		"http://localhost/cb#x":                         false,
		"http://localhost\\@evil.com/":                  false,
		"http://localhost/a b":                          false,
		"https:claude.ai/cb":                            false,
		"javascript:alert(1)":                           false,
		"ftp://localhost/cb":                            false,
		"//claude.ai/cb":                                false,
		"https://сlaude.ai/cb":                          false, // Cyrillic letter
		"not-a-url":                                     false,
		"":                                              false,
		"http://localhost/" + string(make([]byte, 600)): false,
	} {
		if got := ValidRedirectURI(uri, hubOrigin, allowed); got != want {
			t.Errorf("%.60q: %v, want %v", uri, got, want)
		}
	}
	if ValidRedirectURI("https://app.example.com/cb", hubOrigin, nil) || ValidRedirectURI("https://app.example.com/cb", hubOrigin, []string{"", ".", "*."}) {
		t.Error("an empty allowlist must allow no outside host")
	}
}

func TestMatchesRedirect(t *testing.T) {
	for _, tc := range []struct {
		requested, registered string
		want                  bool
	}{
		{"https://claude.ai/cb", "https://claude.ai/cb", true},
		{"http://localhost:5000/", "http://localhost", true},
		{"http://127.0.0.1:9999/cb", "http://127.0.0.1/cb", true},
		{"http://127.0.0.1:9999/cb", "http://127.0.0.1:1234/cb", false},
		{"http://127.0.0.1:9999/other", "http://127.0.0.1/cb", false},
		{"http://127.0.0.1:9999/cb?x=1", "http://127.0.0.1/cb", false},
		{"http://localhost:9999/cb", "http://127.0.0.1/cb", false},
		{"https://claude.ai:444/cb", "https://claude.ai/cb", false},
		{"https://claude.ai/cb/../x", "https://claude.ai/cb", false},
		{"not-a-url", "http://127.0.0.1/cb", false},
		{"http://127.0.0.1:9999/cb", "not-a-url", false},
	} {
		if got := MatchesRedirect(tc.requested, []string{tc.registered}); got != tc.want {
			t.Errorf("%q for %q: %v, want %v", tc.requested, tc.registered, got, tc.want)
		}
	}
}

func TestRedirectWith(t *testing.T) {
	got := RedirectWith("http://localhost:1?keep=a%20b&code=planted&state", Param{"code", "x&y"}, Param{"state", ""}, Param{"iss", hubOrigin})
	if want := "http://localhost:1/?keep=a%20b&code=x%26y&iss=https%3A%2F%2Fhub.example.com"; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestReadForm(t *testing.T) {
	for _, tc := range []struct{ kind, body, want string }{
		{"", "client_id=a+b&x=1", "a b"},
		{"", "client_id=a&client_id=b", "error"},
		{"", "client_id=%zz", "error"},
		{"application/json; charset=utf-8", `{"client_id":"a","n":1,"z":null}`, "a"},
		{"application/json", "", ""},
		{"application/json", `{"client_id":"a","client_id":"b"}`, "error"},
		{"application/json", `{"client_id":`, "error"},
		{"application/json", `{"client_id":"a"}{"client_id":"b"}`, "error"},
		{"application/json", `["client_id"]`, "error"},
		{"application/json", `null`, "error"},
	} {
		form, err := ReadForm(tc.kind, tc.body)
		got := form["client_id"]
		if err != nil {
			got = "error"
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.body, got, tc.want)
		}
	}
}
