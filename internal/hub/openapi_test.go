package hub

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"
)

func TestSanitizeGoOpenAPIOriginWithConfigured(t *testing.T) {
	req := httptest.NewRequest("GET", "http://untrusted.example/openapi.json", nil)
	req.Host = "untrusted.example"

	if got := sanitizeGoOpenAPIOriginWithConfigured(req, "https://hub.example.org/base/"); got != "https://hub.example.org" {
		t.Fatalf("configured origin = %q, want %q", got, "https://hub.example.org")
	}
	if got := sanitizeGoOpenAPIOriginWithConfigured(req, "https://user:pass@hub.example.org"); got != defaultGoOpenAPIOrigin {
		t.Fatalf("configured origin with userinfo = %q, want default %q", got, defaultGoOpenAPIOrigin)
	}
	if got := sanitizeGoOpenAPIOriginWithConfigured(req, "ftp://hub.example.org"); got != defaultGoOpenAPIOrigin {
		t.Fatalf("non-http configured origin = %q, want default %q", got, defaultGoOpenAPIOrigin)
	}
	if got := sanitizeGoOpenAPIOriginWithConfigured(req, ""); got != defaultGoOpenAPIOrigin {
		t.Fatalf("untrusted plain http host = %q, want default %q", got, defaultGoOpenAPIOrigin)
	}

	loopback := httptest.NewRequest("GET", "http://127.0.0.1:8080/openapi.json", nil)
	loopback.Host = "127.0.0.1:8080"
	if got := sanitizeGoOpenAPIOriginWithConfigured(loopback, ""); got != "http://127.0.0.1:8080" {
		t.Fatalf("loopback origin = %q, want %q", got, "http://127.0.0.1:8080")
	}

	tlsReq := httptest.NewRequest("GET", "https://api.example.org/openapi.json", nil)
	tlsReq.Host = "api.example.org"
	tlsReq.TLS = &tls.ConnectionState{}
	if got := sanitizeGoOpenAPIOriginWithConfigured(tlsReq, ""); got != "https://api.example.org" {
		t.Fatalf("tls origin = %q, want %q", got, "https://api.example.org")
	}
}
