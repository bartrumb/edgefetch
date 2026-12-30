package weburl

import "testing"

func TestParseRejectsControlCharsAndMalformedPorts(t *testing.T) {
	good := []struct {
		raw, base, want string
	}{
		{"https://Example.COM:443/docs", "", "https://example.com/docs"},
		{"http://example.com:80", "", "http://example.com/"},
		{"https://example.com:8443/a", "", "https://example.com:8443/a"},
		{"https://example.com:/a", "", "https://example.com/a"},
		{"/rel", "https://example.com/base", "https://example.com/rel"},
		{"https://[::1]:443/p", "", "https://[::1]/p"},
	}
	for _, tc := range good {
		u, ok := Parse(tc.raw, tc.base)
		if !ok || u.String() != tc.want {
			t.Errorf("Parse(%q, %q) = (%v, %v), want %q", tc.raw, tc.base, u, ok, tc.want)
		}
	}

	bad := []string{
		"https://example.com/\x00bad",
		"https://example.com/\x1fbad",
		"https://example.com/\x7fbad",
		"https://example.com:0/path",
		"https://example.com:65536/path",
		"https://example.com:99999/path",
		"https://example.com:abc/path",
		"https://example.com:80:80/path",
		"https://:443/path",
	}
	for _, raw := range bad {
		if u, ok := Parse(raw, ""); ok {
			t.Errorf("Parse(%q) unexpectedly succeeded: %v", raw, u)
		}
	}
}
