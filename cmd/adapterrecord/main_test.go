package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type site map[string]string

func (s site) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := s[r.URL.Path]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

const crate = `{"crate":{"id":"itoa","name":"itoa","max_version":"1.0.19","max_stable_version":"1.0.19","description":"Fast integer conversion"},"versions":[{"num":"1.0.19","created_at":"2026-11-09T01:42:29Z"}]}`

func TestRecordWritesWhatTheAdapterRead(t *testing.T) {
	const page = "https://crates.io/crates/itoa"
	fx, markdown, err := record(t.Context(), site{"/api/v1/crates/itoa": crate}, "crates-io", page)
	if err != nil {
		t.Fatal(err)
	}
	if fx.AdapterID != "crates-io" || fx.Mode != "twin" || fx.InputURL != page || fx.ExpectedFetchURL != "https://crates.io/api/v1/crates/itoa" || fx.MockPayload != crate {
		t.Errorf("fixture %+v", fx)
	}
	if len(fx.ExpectMarkdownIncludes) != 1 || !strings.Contains(markdown, fx.ExpectMarkdownIncludes[0]) {
		t.Errorf("expects %q in %q", fx.ExpectMarkdownIncludes, markdown)
	}
}

func TestRecordRefuses(t *testing.T) {
	const page = "https://crates.io/crates/itoa"
	for name, c := range map[string]struct {
		site site
		id   string
		want string
	}{
		"robots.txt":      {site{"/robots.txt": "User-agent: *\nDisallow: /", "/api/v1/crates/itoa": crate}, "crates-io", "robots"},
		"another adapter": {site{"/api/v1/crates/itoa": crate}, "npm", "adapter crates-io reads this page"},
		"a missing page":  {site{}, "crates-io", "HTTP 404"},
		"other content":   {site{"/api/v1/crates/itoa": `{"a":1}`}, "crates-io", "reads nothing"},
	} {
		if _, _, err := record(t.Context(), c.site, c.id, page); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRecordScrubsSecretsFromFixture(t *testing.T) {
	const page = "https://crates.io/crates/itoa?api_key=supersecretkey123"                                                                                                                                                                                                                                 // gitleaks:allow
	secretCrate := `{"crate":{"id":"itoa","name":"itoa","max_version":"1.0.19","max_stable_version":"1.0.19","description":"Uses Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature12345 and sk-live-abcdef1234567890"},"versions":[{"num":"1.0.19","created_at":"2026-11-09T01:42:29Z"}]}` // gitleaks:allow
	fx, markdown, err := record(t.Context(), site{"/api/v1/crates/itoa": secretCrate}, "crates-io", page)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"supersecretkey123", "eyJhbGciOiJIUzI1NiJ9", "sk-live-abcdef1234567890"} { // gitleaks:allow
		if strings.Contains(fx.InputURL, leaked) || strings.Contains(fx.MockPayload, leaked) || strings.Contains(markdown, leaked) {
			t.Fatalf("expected %q to be scrubbed from fixture and markdown; fx=%+v md=%q", leaked, fx, markdown)
		}
	}
	if !strings.Contains(fx.MockPayload, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in scrubbed MockPayload: %s", fx.MockPayload)
	}
}
