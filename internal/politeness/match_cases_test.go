package politeness

import "testing"

func TestRobotsMatchWildcardsAndAnchors(t *testing.T) {
	for _, tc := range []struct {
		pattern, target string
		want            bool
	}{
		{"/docs/*.md$", "/docs/intro.md", true},
		{"/docs/*.md$", "/docs/intro.md/x", false},
		{"/docs/*", "/docs/a/b", true},
		{"/docs/*$", "/docs/a/b", true},
		{"/a*b$", "/a123b", true},
		{"/a*b$", "/x123b", false},
		{"/a*b*c", "/a123", false},
		{"/exact$", "/exact", true},
		{"/exact$", "/exact/more", false},
	} {
		if got := robotsMatch(tc.pattern, tc.target); got != tc.want {
			t.Errorf("robotsMatch(%q, %q) = %v, want %v", tc.pattern, tc.target, got, tc.want)
		}
	}
}

func TestNormalizeRobotsURIPercentEncoding(t *testing.T) {
	for raw, want := range map[string]string{
		"/%70rivate":                   "/private",
		"/a%2fb":                       "/a%2Fb",
		"/café":                        "/caf%C3%A9",
		"/café/%7euser/%2f":            "/caf%C3%A9/~user/%2F",
		"/%41%7A%30%2D%2E%5F%7E%2F%ZZ": "/Az0-._~%2F%ZZ",
	} {
		if got := NormalizeRobotsURI(raw); got != want {
			t.Errorf("NormalizeRobotsURI(%q) = %q, want %q", raw, got, want)
		}
	}
}
