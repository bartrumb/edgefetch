package hub

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIngestTabOriginReflectionAndExtensionAllowlist(t *testing.T) {
	const allowedID = "abcdefghijklmnopabcdefghijklmnop"
	const otherID = "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
	srv := NewServer(Config{
		AllowedLoopbackPort: "8787",
		Getenv: func(k string) string {
			if k == "EDGEFETCH_CLIPPER_EXTENSION_IDS" {
				return allowedID
			}
			return ""
		},
	})
	defer func() { _ = srv.Close() }()

	post := func(origin, clipperHdr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/ingest-tab", bytes.NewBufferString(`{"url":"https://example.com/a","markdown":"# Hello"}`))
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

	okRec := post("chrome-extension://"+allowedID, "1")
	if okRec.Code == http.StatusForbidden {
		t.Fatalf("allowed extension id rejected: %d %s", okRec.Code, okRec.Body.String())
	}
	if acao := okRec.Header().Get("Access-Control-Allow-Origin"); acao != "chrome-extension://"+allowedID {
		t.Fatalf("expected reflected origin header, got %q", acao)
	}
	if vary := okRec.Header().Get("Vary"); vary != "Origin" {
		t.Fatalf("expected Vary: Origin, got %q", vary)
	}

	blockedRec := post("chrome-extension://"+otherID, "1")
	if blockedRec.Code != http.StatusForbidden {
		t.Fatalf("unlisted extension id should be 403, got %d %s", blockedRec.Code, blockedRec.Body.String())
	}

	optReq := httptest.NewRequest(http.MethodOptions, "/v1/ingest-tab", nil)
	optReq.Host = "127.0.0.1:8787"
	optReq.Header.Set("Origin", "https://example.org")
	optRec := httptest.NewRecorder()
	srv.ServeHTTP(optRec, optReq)
	if acao := optRec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("expected no ACAO for disallowed web origin, got %q", acao)
	}

	// Per-caller rate limit on /v1/ingest-tab returns 429 user_quota_exceeded past 30/min.
	saw429 := false
	for i := 0; i < 35; i++ {
		rec := post("chrome-extension://"+allowedID, "1")
		if rec.Code == http.StatusTooManyRequests {
			saw429 = true
			break
		}
	}
	if !saw429 {
		t.Fatal("expected 429 user_quota_exceeded after exceeding per-caller ingest-tab rate limit")
	}
}
