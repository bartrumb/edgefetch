package hub

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

func TestValidateTargetURLGivesTheHubsReasonsAndMessages(t *testing.T) {
	cases := []struct {
		raw, reason, message string
	}{
		{"", publichost.Invalid, "url must be a non-empty https:// string"},
		{"   ", publichost.Invalid, "url must be a non-empty https:// string"},
		{"not a url", publichost.Invalid, "invalid URL: not a url"},
		{"ftp://example.com/f", publichost.Scheme, "only https:// URLs are permitted"},
		{"http://127.0.0.1/admin", publichost.Scheme, "only https:// URLs are permitted"},
		{"https://user:pw@example.com/", publichost.Credentials, "URLs with embedded credentials are not permitted"},
		{"https://example.com:8443/", publichost.Port, "only port 443 is permitted"},
		{"https://8.8.8.8/", publichost.IPLiteral, "IP address literals are not allowed (8.8.8.8); provide a public DNS hostname."},
		{"https://127.0.0.1/", publichost.NotPublic, "disallowed non-public IP address (127.0.0.1): private, loopback, and metadata IPs are blocked"},
		{"https://169.254.169.254/latest", publichost.NotPublic, "disallowed non-public IP address (169.254.169.254): private, loopback, and metadata IPs are blocked"},
		{"https://[::1]/", publichost.NotPublic, "disallowed non-public IP address (::1): private, loopback, and metadata IPs are blocked"},
		{"https://127.1/", publichost.NotPublic, "disallowed non-public IP address (127.1): private, loopback, and metadata IPs are blocked"},
		{"https://localhost/", publichost.NotPublic, "disallowed hostname: localhost"},
		{"https://intranet/", publichost.NotPublic, "disallowed hostname: intranet"},
		{"https://example.com/page", "", ""},
		{"https://example.com:443/page", "", ""},
	}
	for _, c := range cases {
		reason, msg := validateTargetURL(c.raw, crawl.PublicHTTPS)
		if reason != c.reason || msg != c.message {
			t.Errorf("validateTargetURL(%q) = (%q, %q), want (%q, %q)", c.raw, reason, msg, c.reason, c.message)
		}
	}
	// The node's URL policy has the final say on hosts.
	deny := func(u *url.URL) error {
		if u.Hostname() == "blocked.example.com" {
			return http.ErrNotSupported
		}
		return nil
	}
	if reason, _ := validateTargetURL("https://blocked.example.com/", deny); reason != publichost.NotPublic {
		t.Errorf("policy-denied host: reason %q", reason)
	}
	// A hub whose operator allows private addresses (--allow-private) fetches what its policy accepts.
	allowAll := func(*url.URL) error { return nil }
	for _, raw := range []string{"http://127.0.0.1:8080/page", "https://10.0.0.5/"} {
		if reason, msg := validateTargetURL(raw, allowAll); reason != "" {
			t.Errorf("policy accepts %q, got (%q, %q)", raw, reason, msg)
		}
	}
	if reason, _ := validateTargetURL("", allowAll); reason != publichost.Invalid {
		t.Errorf("an empty URL is invalid under any policy, got %q", reason)
	}
}

func TestOriginErrorResponseMatchesTheHub(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	u := "https://example.com/page"
	cases := []struct {
		name    string
		res     crawl.Result
		status  int
		outcome string
		check   func(t *testing.T, body map[string]any)
	}{
		{"origin 404", crawl.Result{Outcome: classify.OutcomeNotFound, Status: 404, Problem: "HTTP 404"}, 422, "not_found", nil},
		{"404 reported as an error", crawl.Result{Outcome: classify.OutcomeError, Status: 404}, 422, "not_found", func(t *testing.T, b map[string]any) {
			if b["problem"] != originErrorDefaultProblem {
				t.Errorf("problem %v", b["problem"])
			}
		}},
		{"origin 500", crawl.Result{Outcome: classify.OutcomeStop, Status: 500, Problem: "HTTP 500"}, 422, "stop", nil},
		{"rate limited", crawl.Result{Outcome: classify.OutcomeRateLimited, Status: 429, Problem: "HTTP 429", RetryAfter: "30"}, 429, "rate_limited", nil},
		{"dns failure", crawl.Result{Outcome: classify.OutcomeError, Problem: "dial tcp: lookup nope.example: no such host on 127.0.0.11:53"}, 422, "dns_not_found", func(t *testing.T, b map[string]any) {
			if b["error"] != "dns_not_found" || strings.Contains(b["problem"].(string), "127.0.0.11") {
				t.Errorf("dns body %v", b)
			}
		}},
		{"body over the cap", crawl.Result{Outcome: classify.OutcomeTooLarge, Status: 200, Problem: "body over 67108864 bytes"}, 413, "too_large", func(t *testing.T, b map[string]any) {
			if b["retryable"] != false || b["problem"] != "body over 67108864 bytes" {
				t.Errorf("too_large body %v", b)
			}
		}},
		{"ssrf block", crawl.Result{Outcome: classify.OutcomeBlockedSSRF, Problem: "redirect resolved to a private IP"}, 403, "blocked", func(t *testing.T, b map[string]any) {
			if b["error"] != "blocked" || b["blocked"] == nil {
				t.Errorf("ssrf body %v", b)
			}
		}},
		{"waf challenge", crawl.Result{Outcome: classify.OutcomeChallenge, Status: 403, WAF: &classify.WAFMatch{Vendor: "cloudflare", Category: "challenge", Summary: "Cloudflare challenge"}}, 403, "challenge", func(t *testing.T, b map[string]any) {
			if b["problem"] != "Cloudflare challenge" || b["waf"] == nil {
				t.Errorf("challenge body %v", b)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, status := originErrorResponse(u, c.res, "", now)
			if status != c.status || body["outcome"] != c.outcome || body["ok"] != false || body["url"] != u {
				t.Fatalf("status %d outcome %v body %v; want %d %s", status, body["outcome"], body, c.status, c.outcome)
			}
			if _, has := body["markdown"]; has {
				t.Error("an error answer carries no page content")
			}
			if c.check != nil {
				c.check(t, body)
			}
		})
	}
}

func TestRobotsAlternativeHint(t *testing.T) {
	for u, want := range map[string]string{
		"https://pypi.org/pypi/requests/json":        "pypi.org disallows /pypi/*/json in robots.txt; scrape https://pypi.org/project/requests/ instead.",
		"https://github.com/acme/tool/tree/main/doc": "github.com disallows /*/tree/ in robots.txt; use map on https://github.com/acme/tool or scrape https://github.com/acme/tool/blob/main/doc/README.md.",
		"https://example.com/robots-blocked":         "",
	} {
		if got := robotsAlternativeHint(u); got != want {
			t.Errorf("robotsAlternativeHint(%q) = %q, want %q", u, got, want)
		}
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"":                              "",
		"30":                            "30",
		"Tue, 01 Dec 2026 00:01:00 GMT": "60",
		"Mon, 30 Nov 2026 00:00:00 GMT": "0",
		"soon":                          "",
	} {
		if got := retryAfterSeconds(in, now); got != want {
			t.Errorf("retryAfterSeconds(%q) = %q, want %q", in, got, want)
		}
	}
}
