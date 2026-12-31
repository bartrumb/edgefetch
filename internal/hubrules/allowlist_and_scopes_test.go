package hubrules

import (
	"slices"
	"testing"
)

func TestCallerKeyScopeAndOAuthMapping(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/mcp", "mcp"},
		{"/mcp/", "mcp"},
		{"/mcp/sse", "mcp"},
		{"/v1/mcp", "mcp"},
		{"/v1/mcp/", "mcp"},
		{"/v1/mcp/servers", "mcp"},
		{"/agents", "admin-read"},
		{"/v1/scrape", "fetch"},
	}
	for _, tc := range cases {
		if got := CallerKeyScope(tc.path); got != tc.want {
			t.Errorf("CallerKeyScope(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}

	if got := CallerKeyOAuthScopes([]string{"fetch"}); !slices.Equal(got, []string{"crawl:read", "crawl:fetch"}) {
		t.Errorf("fetch scopes = %v", got)
	}
	if got := CallerKeyOAuthScopes([]string{"mcp"}); !slices.Equal(got, []string{"crawl:read", "mcp:call"}) {
		t.Errorf("mcp scopes = %v", got)
	}
	if got := CallerKeyOAuthScopes([]string{"admin-read"}); !slices.Equal(got, []string{"crawl:read"}) {
		t.Errorf("admin-read scopes = %v", got)
	}
	if got := CallerKeyOAuthScopes([]string{"fetch", "mcp"}); !slices.Equal(got, SupportedScopes) {
		t.Errorf("combined scopes = %v", got)
	}
}

func TestAllowlistExactHostAndPathMatching(t *testing.T) {
	const self = "https://hub.example.com"
	allow := []string{"partner.example", "*.wild.example", ".dot.example", "app.example/oauth/callback"}

	if TrustedBrowserOrigin("https://partner.example", self, allow) != true {
		t.Fatal("exact host origin should be trusted")
	}
	if TrustedBrowserOrigin("https://sub.partner.example", self, allow) != false {
		t.Fatal("subdomain of exact host entry should not be trusted")
	}
	if TrustedBrowserOrigin("https://sub.wild.example", self, allow) != true {
		t.Fatal("subdomain of wildcard entry should be trusted")
	}
	if TrustedBrowserOrigin("https://sub.dot.example", self, allow) != true {
		t.Fatal("subdomain of leading-dot entry should be trusted")
	}
	if TrustedBrowserOrigin("https://app.example", self, allow) != true {
		t.Fatal("origin matching host of path-scoped entry should be trusted")
	}

	for _, tc := range []struct {
		uri  string
		want bool
	}{
		{"https://partner.example/cb", true},
		{"https://sub.partner.example/cb", false},
		{"https://sub.wild.example/cb", true},
		{"https://sub.dot.example/cb", true},
		{"https://app.example/oauth/callback", true},
		{"https://app.example/oauth/callback/done", true},
		{"https://app.example/oauth/other", false},
		{"https://app.example/oauth/callback/../other", false},
		{"https://app.example/oauth/callback%2Fother", false},
	} {
		if got := ValidRedirectURI(tc.uri, self, allow); got != tc.want {
			t.Errorf("ValidRedirectURI(%q) = %v, want %v", tc.uri, got, tc.want)
		}
	}

	if !IsClientDocument("https://app.example/oauth/callback/meta.json", self, allow) {
		t.Fatal("client document under allowed path prefix should pass")
	}
	if IsClientDocument("https://app.example/other/meta.json", self, allow) {
		t.Fatal("client document outside allowed path prefix should fail")
	}
	if IsClientDocument("https://sub.partner.example/meta.json", self, allow) {
		t.Fatal("client document on unlisted subdomain should fail")
	}
}

func TestTokenlessAllowedExtensionIDs(t *testing.T) {
	opts := TokenlessGuardOptions{
		AllowedLoopbackPort:         "8787",
		AllowBrowserExtensionOrigin: true,
		AllowedExtensionIDs:         ParseAllowedExtensionIDs("AbCdEfGhIjKlMnOp, zyxwvutsrqponmlk"),
	}
	if status, msg := ValidateTokenlessRequest("POST", "127.0.0.1:8787", "chrome-extension://abcdefghijklmnop", "cross-site", "application/json", opts); status != 0 {
		t.Fatalf("allowed extension id rejected: %d %s", status, msg)
	}
	if status, _ := ValidateTokenlessRequest("POST", "127.0.0.1:8787", "chrome-extension://otherextensionid", "cross-site", "application/json", opts); status != 403 {
		t.Fatalf("unlisted extension id should be 403, got %d", status)
	}
	if status, _ := ValidateTokenlessRequest("POST", "127.0.0.1:8787", "moz-extension://zyxwvutsrqponmlk", "cross-site", "application/json", opts); status != 0 {
		t.Fatalf("second allowed extension id rejected: %d", status)
	}
}
