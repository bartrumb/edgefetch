package classify

import (
	"strings"
	"testing"
)

// TestRobotsUnreachableTLSSuggestion: a certificate that does not verify is the site's fault, so the suggestion must
// not tell the caller to retry shortly.
func TestRobotsUnreachableTLSSuggestion(t *testing.T) {
	diag := "robots_unreachable: fetching /robots.txt: tls: failed to verify certificate: x509: certificate is valid for other.example, not ir.example.com"
	got := robotsUnreachableSuggestion("ir.example.com", diag)
	if !strings.Contains(got, "TLS certificate") || strings.Contains(got, "Retry shortly") {
		t.Fatalf("certificate failure suggestion = %q", got)
	}
	if got := robotsUnreachableSuggestion("example.com", "timed out fetching /robots.txt"); !strings.Contains(got, "Retry shortly") {
		t.Fatalf("a timeout keeps the retry hint: %q", got)
	}
}
