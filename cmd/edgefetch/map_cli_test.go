package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type mapRoundTripper func(*http.Request) (*http.Response, error)

func (f mapRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunMapCLIFiltersExternalHostsByDefault(t *testing.T) {
	tr := mapRoundTripper(func(r *http.Request) (*http.Response, error) {
		body := ""
		ct := "text/html"
		switch r.URL.Path {
		case "/robots.txt":
			ct = "text/plain"
			body = "User-agent: *\nAllow: /\n"
		case "/llms.txt":
			ct = "text/plain"
			body = "- [Blog](https://go.dev/blog/intro)\n- [External](https://bitly.com/blog/x)\n"
		case "/sitemap.xml":
			ct = "application/xml"
			body = `<urlset><url><loc>https://sub.go.dev/blog/sub</loc></url><url><loc>https://cockroachlabs.com/blog/y</loc></url></urlset>`
		default:
			body = `<html><body><a href="https://go.dev/blog/go126">Go 1.26</a><a href="https://blog.cloudflare.com/post">CF</a></body></html>`
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{ct}},
			Request:    r,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	deps := cliDeps{
		transport: tr,
		allow:     func(*url.URL) error { return nil },
		getenv:    func(string) string { return "" },
	}

	var out bytes.Buffer
	rc := runMapCLI(context.Background(), []string{"--json", "--search=blog", "https://go.dev/"}, &out, io.Discard, deps)
	if rc != 0 {
		t.Fatalf("runMapCLI default rc=%d", rc)
	}
	var got struct {
		Links []string `json:"links"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode json: %v (%s)", err, out.String())
	}
	for _, u := range got.Links {
		if strings.Contains(u, "bitly.com") || strings.Contains(u, "cockroachlabs.com") || strings.Contains(u, "cloudflare.com") {
			t.Fatalf("default runMapCLI must exclude external host %q, got %v", u, got.Links)
		}
	}
	if len(got.Links) != 3 {
		t.Fatalf("expected 3 same-host/subdomain blog URLs, got %v", got.Links)
	}

	out.Reset()
	rc = runMapCLI(context.Background(), []string{"--json", "--include-external", "--search=blog", "https://go.dev/"}, &out, io.Discard, deps)
	if rc != 0 {
		t.Fatalf("runMapCLI --include-external rc=%d", rc)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode json ext: %v", err)
	}
	if len(got.Links) != 6 {
		t.Fatalf("expected 6 URLs with --include-external, got %v", got.Links)
	}
}
