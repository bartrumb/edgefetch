package classify

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestUnclosedTagHelpersRunInLinearTime(t *testing.T) {
	const count = 50_000
	cases := []struct {
		name string
		fn   func()
	}{
		{
			name: "stripVisibleHTMLDropBlocksLinear_unclosed_script",
			fn: func() {
				s := strings.Repeat("<script>", count) + "</svg>"
				_ = stripVisibleHTMLDropBlocksLinear(s)
			},
		},
		{
			name: "splitBalancedTagBlocks_unclosed_nav",
			fn: func() {
				s := strings.Repeat("<nav>", count) + "</nav>"
				_, _, _ = splitBalancedTagBlocks(s, "nav")
			},
		},
		{
			name: "stripDivsWithClassSubstr_unclosed_loginwindow",
			fn: func() {
				s := strings.Repeat(`<div class="loginwindow">`, count) + "</div>"
				_ = stripDivsWithClassSubstr(s, "loginwindow")
			},
		},
		{
			name: "splitMainPrePost_unclosed_main",
			fn: func() {
				s := strings.Repeat("<main>", count) + "</main>"
				_, _, _, _ = splitMainPrePost(s)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			tc.fn()
			elapsed := time.Since(start)
			if elapsed > 50*time.Millisecond {
				t.Fatalf("%s took %v for %d unclosed tags (expected <50ms linear time)", tc.name, elapsed, count)
			}
		})
	}
}

func TestClassifyWAFParityCommentsRateLimitAkamaiAndVercel(t *testing.T) {
	// HTML comments containing WAF markers must not trigger false positives.
	commented := []byte(`<html><head><title>Normal Docs</title></head><body><!-- _cf_chl_opt /cdn-cgi/challenge-platform/ --><p>Hello world.</p></body></html>`)
	if m := ClassifyWAF(200, nil, commented); m != nil {
		t.Fatalf("expected HTML comment markers ignored, got %+v", m)
	}

	// cf-mitigated: rate_limit and x-vercel-mitigated: rate_limit map to category "rate_limit".
	if m := ClassifyWAF(429, map[string][]string{"Cf-Mitigated": {"rate_limit"}}, nil); m == nil || m.Vendor != "cloudflare" || m.Category != "rate_limit" {
		t.Fatalf("expected cloudflare rate_limit, got %+v", m)
	}
	if m := ClassifyWAF(429, map[string][]string{"X-Vercel-Mitigated": {"rate_limit"}}, nil); m == nil || m.Vendor != "vercel" || m.Category != "rate_limit" {
		t.Fatalf("expected vercel rate_limit, got %+v", m)
	}

	// Akamai edgesuite.net on HTTP 403 matches even without an Akamai Server header.
	akamaiBody := []byte(`<html><head><title>Access Denied</title></head><body>Reference #18.abc.123 https://errors.edgesuite.net/18.abc.123</body></html>`)
	if m := ClassifyWAF(403, nil, akamaiBody); m == nil || m.Vendor != "akamai" || m.Category != "waf_block" {
		t.Fatalf("expected akamai edgesuite.net waf_block, got %+v", m)
	}

	// Vercel Security Checkpoint body matches on thin shell.
	vercelBody := []byte(`<html><head><title>Vercel Security Checkpoint</title></head><body>We're verifying your browser on Vercel.</body></html>`)
	if m := ClassifyWAF(429, nil, vercelBody); m == nil || m.Vendor != "vercel" || m.Category != "challenge" {
		t.Fatalf("expected vercel security checkpoint challenge, got %+v", m)
	}
}

func TestLazyVisibleHTMLWorksBetween110And200Words(t *testing.T) {
	filler := strings.Repeat("word ", 125)
	narvarHTML := `<html><head><title>Order Tracking</title></head><body><div>` + filler +
		`</div><div data-brand="narvar">FALLBACK_TRACKING_NUMBER: Your delivery status is temporarily unavailable.</div></body></html>`
	res := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		FinalURL: "https://track.example.com/narvar/123",
		RawHTML:  narvarHTML,
		Markdown: filler + " tracking unavailable",
	})
	if res.State != "empty_shell" {
		t.Fatalf("expected Narvar empty_shell with 125 words via lazy visibleHTML, got %+v", res)
	}

	// Direct check that page.visibleWords() lazily computes visibleHTML when words >= 110.
	p := &page{
		status:           200,
		rawHTML:          `<html><body><script>var ignored = 1;</script><p>` + filler + `</p></body></html>`,
		markdown:         filler,
		visibleWordCount: -1,
	}
	p.readText()
	if p.words < 110 {
		t.Fatalf("expected >=110 words, got %d", p.words)
	}
	if vw := p.visibleWords(); vw < 110 {
		t.Fatalf("expected lazy visibleWords() >= 110, got %d", vw)
	}
}

func TestSSRFAddressClassAndSchemeDowngradeHardening(t *testing.T) {
	// Bare "::" and C++ "::" namespace tokens must not trigger false-positive "unspecified".
	for _, msg := range []string{
		"std::runtime_error: connection reset",
		"error :: unexpected token",
		"foo::bar failed",
	} {
		if got := SSRFAddressClass(msg); got != "" {
			t.Errorf("SSRFAddressClass(%q) = %q, want empty", msg, got)
		}
	}
	// Bracketed unspecified IPv6 still classifies as unspecified.
	if got := SSRFAddressClass("dial tcp [::]:80: blocked"); got != "unspecified" {
		t.Errorf("SSRFAddressClass([::]) = %q, want unspecified", got)
	}
	// Public unicast IP is skipped so a subsequent loopback IP is classified properly.
	if got := SSRFAddressClass("redirect from 93.184.216.34 to 127.0.0.1 blocked"); got != "loopback" {
		t.Errorf("SSRFAddressClass(public -> loopback) = %q, want loopback", got)
	}

	// IsSchemeDowngrade unified with reSchemeDowngrade.
	for _, msg := range []string{
		"disallowed_url: only https:// URLs are permitted",
		"redirect blocked: scheme must be https",
		"redirect to http://example.com blocked",
		"redirect downgrade to cleartext http",
	} {
		if !IsSchemeDowngrade("blocked_ssrf", msg) {
			t.Errorf("IsSchemeDowngrade(%q) = false, want true", msg)
		}
		if IsNotPublicTarget("blocked_ssrf", msg) {
			t.Errorf("IsNotPublicTarget(%q) = true, want false for scheme downgrade", msg)
		}
	}
}

func TestWaybackEligibilityRefusalsAndRetryAfterCap(t *testing.T) {
	if IsEligibleForWaybackFallback(503, "not_tried", "", "https://example.com/page", "GET", false) {
		t.Fatal("expected not_tried ineligible for Wayback fallback")
	}
	for _, u := range []string{
		"https://localhost./page",
		"https://sub.localhost/page",
		"https://archive.org./details/x",
		"https://web.archive.org./web/123",
		"https://sub.archive.org/item",
	} {
		if IsEligibleForWaybackFallback(503, "error", "", u, "GET", false) {
			t.Errorf("expected %q ineligible for Wayback fallback", u)
		}
	}

	const wantCap = int64(86400 * 365 * 1000)
	for _, ra := range []string{"9223372036854775807", "99999999999999999999999999999"} {
		info := RefineBlockedInfoMap(RefineBlockedMapInput{
			URL:        "https://api.example.com/v1",
			Status:     429,
			RetryAfter: ra,
			NowMs:      1_700_000_000_000,
		})
		if got := fmt.Sprint(info["retryAfterMs"]); got != fmt.Sprint(wantCap) {
			t.Errorf("Retry-After %q: got retryAfterMs=%s, want %d", ra, got, wantCap)
		}
	}
}

func TestAcceptForTrimsAndValidatesScrapeAndBinary(t *testing.T) {
	if got, err := AcceptFor(KindScrape, "   "); err != nil || got != DefaultAgentPageAccept {
		t.Fatalf("KindScrape whitespace: got (%q, %v), want default", got, err)
	}
	if got, err := AcceptFor(KindBinary, "  \t "); err != nil || got != "*/*" {
		t.Fatalf("KindBinary whitespace: got (%q, %v), want */*", got, err)
	}
	if got, err := AcceptFor(KindScrape, "  text/html  "); err != nil || got != "text/html" {
		t.Fatalf("KindScrape trimmed: got (%q, %v)", got, err)
	}
	for _, kind := range []Kind{KindScrape, KindBinary} {
		for _, bad := range []string{
			"text/html\r\nX-Injected: 1",
			"text/html\x00",
			"text/html\x7f",
			"text/html\u00e9",
			strings.Repeat("a", 600),
		} {
			if got, err := AcceptFor(kind, bad); err == nil {
				t.Errorf("AcceptFor(%q, %q) succeeded with %q, want error", kind, bad, got)
			}
		}
	}
}
