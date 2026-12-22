package hubrules

import (
	"slices"
	"testing"
)

func TestParsePublicOrigin(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		origin   string
		protocol string
		host     string
	}{
		{"https standard", "https://hub.example.com/path?q=1", "https://hub.example.com", "https:", "hub.example.com"},
		{"https default port stripped", "https://hub.example.com:443", "https://hub.example.com", "https:", "hub.example.com"},
		{"https trailing newline and leading-zero default port", "  https://hub.example.com:0443\r\n", "https://hub.example.com", "https:", "hub.example.com"},
		{"https trailing newline and leading-zero custom port", "https://hub.example.com:08443\n", "https://hub.example.com:8443", "https:", "hub.example.com:8443"},
		{"https custom port", "https://hub.example.com:8443/", "https://hub.example.com:8443", "https:", "hub.example.com:8443"},
		{"http loopback", "http://127.0.0.1:8787/mcp", "http://127.0.0.1:8787", "http:", "127.0.0.1:8787"},
		{"http default port stripped", "http://localhost:80", "http://localhost", "http:", "localhost"},
		{"ipv6 loopback", "http://[::1]:8787", "http://[::1]:8787", "http:", "[::1]:8787"},
		{"reject userinfo", "https://user:pass@hub.example.com", "", "", ""},
		{"reject bare user", "https://user@hub.example.com", "", "", ""},
		{"reject ftp scheme", "ftp://hub.example.com", "", "", ""},
		{"reject backslash", "https://hub.example.com\\evil.com", "", "", ""},
		{"reject interior control char", "https://hub.example.com\r\n/evil", "", "", ""},
		{"reject invalid port", "https://hub.example.com:99999", "", "", ""},
		{"reject empty", "   ", "", "", ""},
		{"reject double dot", "https://a..b.example.com", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig, proto, host := ParsePublicOrigin(tc.raw)
			if orig != tc.origin || proto != tc.protocol || host != tc.host {
				t.Fatalf("ParsePublicOrigin(%q) = (%q, %q, %q), want (%q, %q, %q)",
					tc.raw, orig, proto, host, tc.origin, tc.protocol, tc.host)
			}
		})
	}
}

func TestBuildCapabilities(t *testing.T) {
	empty := BuildCapabilities(CapabilitiesInput{Version: "2.9.4"})
	if empty.Version != "2.9.4" {
		t.Fatalf("version = %q, want 2.9.4", empty.Version)
	}
	if !empty.Capabilities.Fetch || !empty.Capabilities.Scrape || !empty.Capabilities.MCP || !empty.Capabilities.OAuth {
		t.Fatalf("expected core capabilities true: %+v", empty.Capabilities)
	}
	if empty.Capabilities.Crawl || empty.Capabilities.Artifacts || empty.Capabilities.Tracking ||
		empty.Capabilities.IngestWorkflow || empty.Capabilities.Search || empty.Capabilities.WebSearch || empty.Capabilities.WebBotAuth {
		t.Fatalf("expected optional capabilities false on empty env: %+v", empty.Capabilities)
	}
	if !slices.Equal(empty.SearchProviders, []string{"edge-map"}) {
		t.Fatalf("searchProviders = %v, want [edge-map]", empty.SearchProviders)
	}

	full := BuildCapabilities(CapabilitiesInput{
		Version:           "2.9.4",
		HasMeta:           true,
		HasArtifacts:      true,
		HasIngest:         true,
		HasSearch:         true,
		Serper:            true,
		Brave:             true,
		Tavily:            true,
		Searxng:           true,
		CloudflareAccount: true,
		CloudflareToken:   true,
		Ceramic:           true,
		BotPublicKey:      true,
	})
	if !full.Capabilities.Crawl || !full.Capabilities.Tracking || !full.Capabilities.Artifacts ||
		!full.Capabilities.IngestWorkflow || !full.Capabilities.Search || !full.Capabilities.WebSearch || !full.Capabilities.WebBotAuth {
		t.Fatalf("expected all capabilities true: %+v", full.Capabilities)
	}
	wantProviders := []string{"edge-map", "d1-fts5", "serper", "brave", "tavily", "searxng", "cloudflare", "ceramic"}
	if !slices.Equal(full.SearchProviders, wantProviders) {
		t.Fatalf("searchProviders = %v, want %v", full.SearchProviders, wantProviders)
	}

	aiOnly := BuildCapabilities(CapabilitiesInput{HasAIWebsearch: true})
	if !aiOnly.Capabilities.WebSearch || !aiOnly.Capabilities.Search || !slices.Equal(aiOnly.SearchProviders, []string{"edge-map", "cloudflare"}) {
		t.Fatalf("AI websearch binding did not enable cloudflare provider: %+v", aiOnly)
	}

	halfCF := BuildCapabilities(CapabilitiesInput{CloudflareAccount: true, CloudflareToken: false})
	if halfCF.Capabilities.WebSearch || slices.Contains(halfCF.SearchProviders, "cloudflare") {
		t.Fatalf("account ID alone must not enable cloudflare search: %+v", halfCF)
	}
}
