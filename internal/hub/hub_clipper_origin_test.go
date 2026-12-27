package hub

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTokenlessLoopbackClipperExtensionOrigin(t *testing.T) {
	srv := NewServer(Config{AllowedLoopbackPort: "8787"})
	defer func() { _ = srv.Close() }()

	post := func(path, origin, clipperHdr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"url":"https://example.com/a","markdown":"# Hello"}`))
		req.Host = "127.0.0.1:8787"
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if clipperHdr != "" {
			req.Header.Set("X-EdgeFetch-Clipper", clipperHdr)
		}
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Extension origin with clipper header on /v1/ingest-tab is allowed (passes loopback guard -> reaches route handler).
	if rec := post("/v1/ingest-tab", "chrome-extension://abcdefghijklmnopabcdefghijklmnop", "1"); rec.Code == http.StatusForbidden {
		t.Fatalf("expected extension clipper ingest-tab to pass loopback guard, got %d %s", rec.Code, rec.Body.String())
	}
	// Extension origin without clipper header is still refused.
	if rec := post("/v1/ingest-tab", "chrome-extension://abcdefghijklmnopabcdefghijklmnop", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected missing clipper header to be rejected with 403, got %d %s", rec.Code, rec.Body.String())
	}
	// Regular website origin on /v1/ingest-tab is still refused even with clipper header.
	if rec := post("/v1/ingest-tab", "https://evil.example", "1"); rec.Code != http.StatusForbidden {
		t.Fatalf("expected web origin on ingest-tab to be rejected with 403, got %d %s", rec.Code, rec.Body.String())
	}
	// Extension origin on any other endpoint (/v1/scrape) is still refused.
	if rec := post("/v1/scrape", "chrome-extension://abcdefghijklmnopabcdefghijklmnop", "1"); rec.Code != http.StatusForbidden {
		t.Fatalf("expected extension origin on /v1/scrape to be rejected with 403, got %d %s", rec.Code, rec.Body.String())
	}
}
