package hubrules

import "testing"

func TestValidateTokenlessRequestLoopbackMode(t *testing.T) {
	t.Parallel()
	pinned := TokenlessGuardOptions{AllowedLoopbackPort: "8787"}
	pinnedExt := TokenlessGuardOptions{AllowedLoopbackPort: "8787", AllowBrowserExtensionOrigin: true}
	unpinned := TokenlessGuardOptions{}

	cases := []struct {
		name        string
		method      string
		host        string
		origin      string
		secFetch    string
		contentType string
		opts        TokenlessGuardOptions
		wantCode    int
	}{
		{"ok_ipv4_pinned", "POST", "127.0.0.1:8787", "", "", "application/json; charset=utf-8", pinned, 0},
		{"ok_localhost_unpinned", "GET", "localhost", "", "", "", unpinned, 0},
		{"ok_ipv6_bare", "GET", "[::1]", "", "", "", unpinned, 0},
		{"ok_ipv6_pinned", "POST", "[::1]:8787", "http://[::1]:8787", "same-origin", "application/json", pinned, 0},
		{"ok_chrome_extension_opt_in", "POST", "127.0.0.1:8787", "chrome-extension://abcdefghijklmnopabcdefghijklmnop", "cross-site", "application/json", pinnedExt, 0},
		{"ok_moz_extension_opt_in", "POST", "127.0.0.1:8787", "moz-extension://12345678-1234-1234-1234-1234567890ab", "none", "application/json", pinnedExt, 0},
		{"reject_chrome_extension_without_opt_in", "POST", "127.0.0.1:8787", "chrome-extension://abcdefghijklmnopabcdefghijklmnop", "cross-site", "application/json", pinned, 403},
		{"reject_web_origin_even_with_ext_opt_in", "POST", "127.0.0.1:8787", "https://evil.example", "cross-site", "application/json", pinnedExt, 403},
		{"reject_ext_origin_with_path", "POST", "127.0.0.1:8787", "chrome-extension://abcdefghijklmnopabcdefghijklmnop/page", "cross-site", "application/json", pinnedExt, 403},
		{"reject_empty_host", "GET", "", "", "", "", unpinned, 403},
		{"reject_non_loopback_host", "POST", "rebind.example:8787", "", "", "application/json", pinned, 403},
		{"reject_bracketed_ipv4", "GET", "[127.0.0.1]", "", "", "", unpinned, 403},
		{"reject_port_mismatch", "POST", "127.0.0.1:9999", "", "", "application/json", pinned, 403},
		{"reject_missing_port_when_pinned", "GET", "localhost", "", "", "", pinned, 403},
		{"reject_cross_site", "POST", "127.0.0.1:8787", "", "cross-site", "application/json", pinned, 403},
		{"reject_cross_origin", "POST", "127.0.0.1:8787", "https://site.example", "", "application/json", pinned, 403},
		{"reject_origin_port_mismatch", "POST", "127.0.0.1:8787", "http://127.0.0.1:9000", "", "application/json", pinned, 403},
		{"reject_non_json_post", "POST", "127.0.0.1:8787", "", "", "text/plain", pinned, 415},
		{"reject_missing_ct_post", "POST", "127.0.0.1:8787", "", "", "", pinned, 415},
		{"reject_non_json_patch", "PATCH", "127.0.0.1:8787", "", "", "text/plain", pinned, 415},
		{"ok_json_patch", "PATCH", "127.0.0.1:8787", "", "", "application/json", pinned, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := ValidateTokenlessRequest(tc.method, tc.host, tc.origin, tc.secFetch, tc.contentType, tc.opts)
			if code != tc.wantCode {
				t.Fatalf("ValidateTokenlessRequest = (%d, %q), want %d", code, msg, tc.wantCode)
			}
		})
	}
}

func TestValidateTokenlessRequestContainerHostMode(t *testing.T) {
	t.Parallel()
	opts := TokenlessGuardOptions{AllowContainerHost: true}

	cases := []struct {
		name        string
		method      string
		host        string
		origin      string
		secFetch    string
		contentType string
		wantCode    int
	}{
		{"ok_service_host_json", "POST", "edgefetch:8080", "", "", "application/json", 0},
		{"ok_bridge_ip_json", "POST", "172.18.0.3:8080", "", "none", "application/json; charset=utf-8", 0},
		{"reject_empty_host", "POST", "", "", "", "application/json", 403},
		{"reject_host_with_space", "POST", "edgefetch :8080", "", "", "application/json", 403},
		{"reject_any_origin", "POST", "edgefetch:8080", "http://localhost:3000", "", "application/json", 403},
		{"reject_sec_fetch_cross_site", "POST", "edgefetch:8080", "", "cross-site", "application/json", 403},
		{"reject_sec_fetch_same_origin", "POST", "edgefetch:8080", "", "same-origin", "application/json", 403},
		{"reject_non_json_post", "POST", "edgefetch:8080", "", "", "text/plain", 415},
		{"reject_non_json_patch", "PATCH", "edgefetch:8080", "", "", "text/plain", 415},
		{"ok_json_patch", "PATCH", "edgefetch:8080", "", "", "application/json", 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := ValidateTokenlessRequest(tc.method, tc.host, tc.origin, tc.secFetch, tc.contentType, opts)
			if code != tc.wantCode {
				t.Fatalf("ValidateTokenlessRequest(container) = (%d, %q), want %d", code, msg, tc.wantCode)
			}
		})
	}
}
