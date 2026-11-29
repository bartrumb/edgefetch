package classify

import (
	"net/http"
	"strings"
	"testing"
)

func TestWAFSignatureCatalogAndAntiFalsePositiveGuardrails(t *testing.T) {
	t.Run("detects all 7 WAF vendors accurately", func(t *testing.T) {
		vendors := []struct {
			name       string
			status     int
			headers    map[string]string
			body       string
			wantVendor string
		}{
			{
				name:       "cloudflare header",
				status:     403,
				headers:    map[string]string{"cf-mitigated": "challenge"},
				body:       "<html><body>Just a moment...</body></html>",
				wantVendor: "cloudflare",
			},
			{
				name:       "akamai reference 18",
				status:     403,
				headers:    map[string]string{"server": "AkamaiGHost"},
				body:       "<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1>Reference #18.4f2a1002.1763599000.abcdef</body></html>",
				wantVendor: "akamai",
			},
			{
				name:       "datadome interstitial",
				status:     403,
				headers:    map[string]string{"x-datadome": "protected"},
				body:       `<html><body><iframe src="https://geo.captcha-delivery.com/captcha/?initialCid=123"></iframe></body></html>`,
				wantVendor: "datadome",
			},
			{
				name:       "perimeterx human challenge",
				status:     403,
				headers:    map[string]string{"set-cookie": "_pxhd=abc123; Path=/"},
				body:       `<html><body><div id="px-captcha"></div><script>window._pxAppId='PX12345';</script></body></html>`,
				wantVendor: "perimeterx",
			},
			{
				name:       "aws waf captcha",
				status:     202,
				headers:    map[string]string{"x-amzn-waf-action": "captcha"},
				body:       `<html><body><div id="awswaf-captcha"></div></body></html>`,
				wantVendor: "aws-waf",
			},
			{
				name:       "imperva incapsula",
				status:     200,
				headers:    map[string]string{"set-cookie": "visid_incap_999=xyz"},
				body:       `<html><body><iframe src="/_Incapsula_Resource?SWJIYLWA=719d34d31c8e3a6e6fffd425f7e032f3"></iframe></body></html>`,
				wantVendor: "imperva",
			},
			{
				name:       "vercel firewall",
				status:     403,
				headers:    map[string]string{"x-vercel-mitigated": "challenge"},
				body:       `<html><body>Security Checkpoint</body></html>`,
				wantVendor: "vercel",
			},
		}

		for _, tc := range vendors {
			h := http.Header{}
			for k, v := range tc.headers {
				h.Set(k, v)
			}
			m := ClassifyWAF(tc.status, h, []byte(tc.body))
			if m == nil {
				t.Fatalf("%s: expected WAFMatch, got nil", tc.name)
			}
			if m.Vendor != tc.wantVendor {
				t.Fatalf("%s: got vendor %q, want %q", tc.name, m.Vendor, tc.wantVendor)
			}
			out, _ := Classify(KindScrape, tc.status, h, []byte(tc.body))
			if out != OutcomeChallenge {
				t.Fatalf("%s: expected OutcomeChallenge from Classify, got %q", tc.name, out)
			}
		}
	})

	t.Run("anti-false-positive guardrails never trigger on Turnstile docs, footer CAPTCHA blogs, or Schema.org articles", func(t *testing.T) {
		// 1. Documentation page quoting Turnstile / _cf_chl_opt / Verify you are human inside <pre><code> + >250 words
		turnstileDocs := `<!doctype html><html><head><title>Cloudflare Turnstile Integration Guide</title></head><body>` +
			`<main><h1>Turnstile Server-Side Validation</h1>` +
			`<p>` + strings.Repeat("Turnstile replaces intrusive CAPTCHAs with cryptographic proof and privacy-preserving widget tokens. ", 25) + `</p>` +
			`<pre><code>&lt;div class="cf-turnstile" data-sitekey="1x00000000000000000000AA"&gt;&lt;/div&gt;
&lt;script src="https://challenges.cloudflare.com/turnstile/v0/api.js"&gt;&lt;/script&gt;
window._cf_chl_opt = { chlPageData: "demo" }; // Verify you are human</code></pre>` +
			`</main></body></html>`
		if got := ClassifyWAF(200, http.Header{"Content-Type": []string{"text/html"}}, []byte(turnstileDocs)); got != nil {
			t.Fatalf("Turnstile documentation page must NOT false-positive as a challenge, got: %+v", got)
		}

		// 2. Short job posting (<150 words) with valid Schema.org JobPosting JSON-LD AND a footer g-recaptcha newsletter form!
		jobWithFooterCaptcha := `<!doctype html><html><head><title>Staff Engineer</title>` +
			`<script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Staff Engineer"}</script>` +
			`</head><body><main><h1>Staff Engineer</h1><p>Build distributed consensus systems in Go.</p></main>` +
			`<footer><form><div class="g-recaptcha" data-sitekey="abc"></div></form></footer></body></html>`
		if got := ClassifyWAF(200, http.Header{"Content-Type": []string{"text/html"}}, []byte(jobWithFooterCaptcha)); got != nil {
			t.Fatalf("JobPosting JSON-LD page with footer reCAPTCHA must NOT false-positive, got: %+v", got)
		}

		// 3. Site page with rich <nav> (>=4 links) + >=120 words and h-captcha contact widget
		navSite := `<!doctype html><html><head><title>Contact Support</title></head><body>` +
			`<nav><a href="/docs">Docs</a><a href="/pricing">Pricing</a><a href="/blog">Blog</a><a href="/careers">Careers</a></nav>` +
			`<main><h1>Contact Support</h1><p>` + strings.Repeat("Reach out to our platform engineering support team for architecture reviews. ", 15) + `</p>` +
			`<div class="h-captcha"></div></main></body></html>`
		if got := ClassifyWAF(200, http.Header{"Content-Type": []string{"text/html"}}, []byte(navSite)); got != nil {
			t.Fatalf("Page with rich <nav> and >=120 words must NOT false-positive, got: %+v", got)
		}
	})
}

func TestClassifyWAFLayer1HeadersAndBodyCaps(t *testing.T) {
	t.Run("layer 1 header variants and negative cases", func(t *testing.T) {
		cases := []struct {
			name     string
			status   int
			headers  http.Header
			body     string
			wantNil  bool
			wantVend string
			wantCat  string
		}{
			{
				name:     "cf-mitigated whitespace defaults to challenge",
				status:   403,
				headers:  http.Header{"Cf-Mitigated": []string{"   "}},
				wantVend: "cloudflare",
				wantCat:  "challenge",
			},
			{
				name:     "cf-mitigated block",
				status:   403,
				headers:  http.Header{"Cf-Mitigated": []string{"block"}},
				wantVend: "cloudflare",
				wantCat:  "waf_block",
			},
			{
				name:     "aws-waf challenge",
				status:   403,
				headers:  http.Header{"X-Amzn-Waf-Action": []string{"challenge"}},
				wantVend: "aws-waf",
				wantCat:  "challenge",
			},
			{
				name:     "aws-waf block",
				status:   403,
				headers:  http.Header{"X-Amzn-Waf-Action": []string{"block"}},
				wantVend: "aws-waf",
				wantCat:  "waf_block",
			},
			{
				name:    "aws-waf allow does not match",
				status:  200,
				headers: http.Header{"X-Amzn-Waf-Action": []string{"allow"}},
				wantNil: true,
			},
			{
				name:     "vercel deny",
				status:   403,
				headers:  http.Header{"X-Vercel-Mitigated": []string{"deny"}},
				wantVend: "vercel",
				wantCat:  "waf_block",
			},
			{
				name:     "vercel block",
				status:   403,
				headers:  http.Header{"X-Vercel-Mitigated": []string{"block"}},
				wantVend: "vercel",
				wantCat:  "waf_block",
			},
			{
				name:     "datadome x-dd-b on 401",
				status:   401,
				headers:  http.Header{"X-Dd-B": []string{"1"}},
				wantVend: "datadome",
				wantCat:  "challenge",
			},
			{
				name:    "datadome header ignored on 200",
				status:  200,
				headers: http.Header{"X-Datadome": []string{"protected"}},
				wantNil: true,
			},
			{
				name:     "kasada 429",
				status:   429,
				headers:  http.Header{"X-Kpsdk-Ct": []string{"token-abc"}},
				wantVend: "kasada",
				wantCat:  "challenge",
			},
			{
				name:     "kasada 403",
				status:   403,
				headers:  http.Header{"X-Kpsdk-Ct": []string{"token-abc"}},
				wantVend: "kasada",
				wantCat:  "challenge",
			},
			{
				name:    "kasada ignored on 200",
				status:  200,
				headers: http.Header{"X-Kpsdk-Ct": []string{"token-abc"}},
				wantNil: true,
			},
			{
				name:     "perimeterx x-px-blocked",
				status:   403,
				headers:  http.Header{"X-Px-Blocked": []string{"1"}},
				wantVend: "perimeterx",
				wantCat:  "challenge",
			},
			{
				name:    "nil headers and empty body",
				status:  403,
				headers: nil,
				body:    "",
				wantNil: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := ClassifyWAF(tc.status, tc.headers, []byte(tc.body))
				if tc.wantNil {
					if got != nil {
						t.Fatalf("expected nil, got %+v", got)
					}
					return
				}
				if got == nil || got.Vendor != tc.wantVend || got.Category != tc.wantCat {
					t.Fatalf("got %+v, want vendor=%q category=%q", got, tc.wantVend, tc.wantCat)
				}
			})
		}
	})

	t.Run("body length caps and structural content vetos", func(t *testing.T) {
		// 200 OK > 49,152 bytes exits before Layer 3 scan
		big200 := "<title>Just a moment...</title>" + strings.Repeat("a", 50_000)
		if got := ClassifyWAF(200, http.Header{}, []byte(big200)); got != nil {
			t.Fatalf("expected 200 >48KiB body to skip WAF DOM scan, got %+v", got)
		}

		// Non-2xx > 98,304 bytes caps sample at 98,304 bytes
		cleanPrefix := strings.Repeat("word ", 19_800) // 99,000 bytes
		if got := ClassifyWAF(403, http.Header{}, []byte(cleanPrefix+"<title>Just a moment...</title>")); got != nil {
			t.Fatalf("expected signature past 96KiB cap to be ignored, got %+v", got)
		}
		if got := ClassifyWAF(403, http.Header{}, []byte("<title>Just a moment...</title>"+cleanPrefix)); got == nil || got.Vendor != "cloudflare" {
			t.Fatalf("expected signature within first 96KiB of large 403 to match cloudflare, got %+v", got)
		}

		// >= 250 plain words without <main>/<article>/<h2>/<nav>/JSON-LD triggers hasStructuralContentVeto line 73
		prose250 := "<html><head><title>Verify you are human</title></head><body><p>" +
			strings.Repeat("documentation ", 255) +
			`</p><div class="cf-turnstile"></div></body></html>`
		if got := ClassifyWAF(200, http.Header{}, []byte(prose250)); got != nil {
			t.Fatalf("expected >=250 visibleWords veto on 200 OK, got %+v", got)
		}

		// >= 2 <h2>/<h3> subheadings and >= 100 visible words (< 250) triggers veto line 76
		subheadingsVeto := "<html><head><title>Verify you are human</title></head><body>" +
			"<h2>Overview</h2><h3>Details</h3><p>" + strings.Repeat("guide ", 105) +
			`</p><div class="cf-turnstile"></div></body></html>`
		if got := ClassifyWAF(200, http.Header{}, []byte(subheadingsVeto)); got != nil {
			t.Fatalf("expected >=2 subheadings + >=100 words veto on 200 OK, got %+v", got)
		}

		// 120..249 plain words on 200 OK without structural vetos triggers visibleWords >= 120 guard line 184
		words130 := "<html><head><title>Verify you are human</title></head><body><p>" +
			strings.Repeat("article ", 130) +
			`</p><div class="cf-turnstile"></div></body></html>`
		if got := ClassifyWAF(200, http.Header{}, []byte(words130)); got != nil {
			t.Fatalf("expected >=120 visibleWords on 200 OK to suppress WAF match, got %+v", got)
		}
	})
}

func TestClassifyWAFLayer3DOMDetectors(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		headers  http.Header
		body     string
		wantNil  bool
		wantVend string
		wantCat  string
	}{
		{
			name:     "cloudflare title just a moment",
			status:   403,
			body:     `<html><head><title>Just a moment...</title></head><body>Loading</body></html>`,
			wantVend: "cloudflare",
			wantCat:  "challenge",
		},
		{
			name:     "cloudflare _cf_chl_opt + challenge-platform",
			status:   403,
			body:     `<html><body><script>window._cf_chl_opt={};</script><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1"></script></body></html>`,
			wantVend: "cloudflare",
			wantCat:  "challenge",
		},
		{
			name:     "cloudflare generic title + turnstile",
			status:   403,
			body:     `<html><head><title>Verify you are human</title></head><body><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></body></html>`,
			wantVend: "cloudflare",
			wantCat:  "challenge",
		},
		{
			name:     "datadome geo.captcha-delivery.com without header",
			status:   403,
			body:     `<html><body><iframe src="https://geo.captcha-delivery.com/captcha/"></iframe></body></html>`,
			wantVend: "datadome",
			wantCat:  "challenge",
		},
		{
			name:     "datadome ct.captcha-delivery.com without header",
			status:   200,
			body:     `<html><body><script src="https://ct.captcha-delivery.com/c.js"></script></body></html>`,
			wantVend: "datadome",
			wantCat:  "challenge",
		},
		{
			name:     "perimeterx appId + blockScript",
			status:   403,
			body:     `<html><body><script>window.px={"appId":"PX12345","blockScript":"/abc/captcha.js"};</script></body></html>`,
			wantVend: "perimeterx",
			wantCat:  "challenge",
		},
		{
			name:     "akamai _abck cookie + 403 + edgesuite.net",
			status:   403,
			headers:  http.Header{"Set-Cookie": []string{"_abck=xyz; Path=/"}},
			body:     `<html><body>Access Denied via a123.edgesuite.net</body></html>`,
			wantVend: "akamai",
			wantCat:  "waf_block",
		},
		{
			name:     "aws-waf awswafintegration DOM without header",
			status:   202,
			body:     `<html><body><script>AwsWafIntegration.forceRefreshToken()</script></body></html>`,
			wantVend: "aws-waf",
			wantCat:  "challenge",
		},
		{
			name:     "aws-waf aws-waf-token DOM without header",
			status:   405,
			body:     `<html><body><div data-token="aws-waf-token"></div></body></html>`,
			wantVend: "aws-waf",
			wantCat:  "challenge",
		},
		{
			name:     "imperva visid_incap + incident id",
			status:   200,
			headers:  http.Header{"Set-Cookie": []string{"visid_incap_1=abc"}},
			body:     `<html><body>Incapsula incident ID: 12345-67890</body></html>`,
			wantVend: "imperva",
			wantCat:  "challenge",
		},
		{
			name:     "fastly 403 block page with server fastly",
			status:   403,
			headers:  http.Header{"Server": []string{"fastly"}},
			body:     `<html><body>Request blocked by edge policy.</body></html>`,
			wantVend: "fastly",
			wantCat:  "waf_block",
		},
		{
			name:     "fastly 403 block page with x-served-by",
			status:   403,
			headers:  http.Header{"X-Served-By": []string{"cache-iad-kiad70001"}},
			body:     `<html><body>Request blocked.</body></html>`,
			wantVend: "fastly",
			wantCat:  "waf_block",
		},
		{
			name:    "fastly unknown domain is not WAF block",
			status:  403,
			headers: http.Header{"Server": []string{"fastly"}},
			body:    `<html><body>Fastly error: unknown domain example.com. Request blocked.</body></html>`,
			wantNil: true,
		},
		{
			name:    "fastly 200 is not fastly 403 block",
			status:  200,
			headers: http.Header{"Server": []string{"fastly"}},
			body:    `<html><body>Request blocked.</body></html>`,
			wantNil: true,
		},
		{
			name:     "fastly 200 client-side js challenge with _fs_ch_st_ cookie",
			status:   200,
			headers:  http.Header{"Set-Cookie": []string{"_fs_ch_st_FSBmUei20MqUiJb9=abc; Max-Age=10; HttpOnly; Path=/"}},
			body:     `<!DOCTYPE html><html lang="en"><head><link href="/_fs-ch-1T1wmsGaOgGaSxcX/assets/styles.css" rel="stylesheet" /><title>Client Challenge</title></head><body><noscript><p>Please enable JavaScript to proceed.</p></noscript><script>loadScript('/_fs-ch-1T1wmsGaOgGaSxcX/errors.js');</script></body></html>`,
			wantVend: "fastly",
			wantCat:  "challenge",
		},
		{
			name:     "fastly 200 client-side js challenge without headers",
			status:   200,
			body:     `<!DOCTYPE html><html lang="en"><head><title>Client Challenge</title></head><body><noscript><p>Please enable JavaScript to proceed.</p></noscript><script src="/_fs-ch-1T1wmsGaOgGaSxcX/errors.js"></script></body></html>`,
			wantVend: "fastly",
			wantCat:  "challenge",
		},
		{
			name:    "fastly client challenge >= 120 words documentation page does not false-positive",
			status:  200,
			body:    `<!DOCTYPE html><html><head><title>Client Challenge</title></head><body><main><p>` + strings.Repeat("Explaining how edge JS challenges use /_fs-ch- loader paths safely in documentation. ", 15) + `</p></main></body></html>`,
			wantNil: true,
		},
		{
			name:     "generic title + g-recaptcha",
			status:   403,
			body:     `<html><head><title>Verify you are human</title></head><body><div class="g-recaptcha"></div></body></html>`,
			wantVend: "generic",
			wantCat:  "challenge",
		},
		{
			name:     "generic title + h-captcha",
			status:   200,
			body:     `<html><head><title>Human Verification</title></head><body><div class="h-captcha"></div></body></html>`,
			wantVend: "generic",
			wantCat:  "challenge",
		},
		{
			name:     "generic title + cf-turnstile",
			status:   403,
			body:     `<html><head><title>Security Check</title></head><body><div class="cf-turnstile"></div></body></html>`,
			wantVend: "generic",
			wantCat:  "challenge",
		},
		{
			name:    "generic title + captcha >= 80 words suppressed",
			status:  403,
			body:    `<html><head><title>Security Check</title></head><body><p>` + strings.Repeat("word ", 85) + `</p><div class="g-recaptcha"></div></body></html>`,
			wantNil: true,
		},
		{
			name:     "generic js check checking your browser before accessing",
			status:   200,
			body:     `<html><body>Checking your browser before accessing example.com</body></html>`,
			wantVend: "generic",
			wantCat:  "challenge",
		},
		{
			name:     "generic js check please wait while we check your browser",
			status:   200,
			body:     `<html><body>Please wait while we check your browser...</body></html>`,
			wantVend: "generic",
			wantCat:  "challenge",
		},
		{
			name:     "generic anubis pow interstitial",
			status:   200,
			body:     `<html><body>Making sure you're not a bot! Powered by Anubis.</body></html>`,
			wantVend: "generic",
			wantCat:  "challenge",
		},
		{
			name:    "anubis mention alone does not trigger",
			status:  200,
			body:    `<html><body>Anubis documentation page</body></html>`,
			wantNil: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyWAF(tc.status, tc.headers, []byte(tc.body))
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil || got.Vendor != tc.wantVend || got.Category != tc.wantCat {
				t.Fatalf("got %+v, want vendor=%q category=%q", got, tc.wantVend, tc.wantCat)
			}
		})
	}
}

func TestClassifyContentStateLocalizedRedirectsAndErrorTitle(t *testing.T) {
	// 1. Localized, nested, 404-page, and ?error=1 redirects -> soft_404
	longBody := strings.Repeat("Navigation link item in site header and footer. ", 40)
	for _, finURL := range []string{
		"https://site.example/en-us/error/",
		"https://site.example/error/404",
		"https://site.example/errors/not-found",
		"https://site.example/not-found/item",
		"https://site.example/404-page.html",
		"https://site.example/catalog?error=1",
	} {
		res := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://site.example/products/widget",
			FinalURL: finURL,
			Markdown: longBody,
		})
		if res.State != "soft_404" {
			t.Fatalf("expected redirect to %q to classify soft_404, got %+v", finURL, res)
		}
	}

	// 2. Non-redirected 180-word nav-chrome HTML with unambiguous <title>404 Page Not Found</title> -> soft_404
	navChrome180 := strings.Repeat("navitem ", 180)
	titleSoft404 := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://site.example/missing-item",
		FinalURL: "https://site.example/missing-item",
		RawHTML:  "<html><head><title>404 Page Not Found</title></head><body><nav>" + navChrome180 + "</nav><h1>Page Not Found</h1></body></html>",
		Markdown: navChrome180,
	})
	if titleSoft404.State != "soft_404" {
		t.Fatalf("expected 180-word <title>404 Page Not Found</title> to classify soft_404, got %+v", titleSoft404)
	}

	// 3. Technical article discussing HTTP 404 Not Found with >= 120 words must stay active
	techDoc := strings.Repeat("Detailed HTTP status code documentation explaining server routing and client handling. ", 25)
	techActive := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example/http-status-codes",
		FinalURL: "https://docs.example/http-status-codes",
		RawHTML:  "<html><head><title>How to Handle HTTP 404 Not Found Errors in Go</title></head><body><main><p>" + techDoc + "</p></main></body></html>",
		Markdown: techDoc,
	})
	if techActive.State != "active" {
		t.Fatalf("expected technical article discussing 404 to stay active, got %+v", techActive)
	}
}

func TestClassifyWAFAndChallengeFullFastlyJSChallenge(t *testing.T) {
	pypiBody := `<!DOCTYPE html><html lang="en"><head><link href="/_fs-ch-1T1wmsGaOgGaSxcX/assets/styles.css" rel="stylesheet" /><title>Client Challenge</title></head><body><noscript><p>Please enable JavaScript to proceed.</p></noscript><script src="/_fs-ch-1T1wmsGaOgGaSxcX/errors.js"></script></body></html>`
	m := ClassifyWAFAndChallengeFull(WAFChallengeInput{
		Status:  200,
		Headers: map[string]string{"set-cookie": "_fs_ch_st_FSBmUei20MqUiJb9=abc; Path=/"},
		RawHTML: pypiBody,
	})
	if m == nil || m.Vendor != "fastly" || m.Category != "challenge" {
		t.Fatalf("expected fastly challenge with headers, got %+v", m)
	}

	mNoHdr := ClassifyWAFAndChallengeFull(WAFChallengeInput{
		Status:  200,
		RawHTML: pypiBody,
	})
	if mNoHdr == nil || mNoHdr.Vendor != "fastly" || mNoHdr.Category != "challenge" {
		t.Fatalf("expected fastly challenge without headers, got %+v", mNoHdr)
	}

	docPage := `<!DOCTYPE html><html><head><title>Client Challenge</title></head><body><main><p>` +
		strings.Repeat("Documentation explaining Fastly challenge tokens and /_fs-ch- script tags in detail. ", 15) +
		`</p></main></body></html>`
	if got := ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: 200, RawHTML: docPage}); got != nil {
		t.Fatalf("expected >=120-word doc page to veto Fastly challenge, got %+v", got)
	}
}

func TestKasada403And429AndTurnstile403Classification(t *testing.T) {
	kasada403 := `<html><head><title>Costco Wholesale</title><script>window.KPSDK={};</script><script src="/149e9513/ips.js?KP_UIDz=xyz"></script></head><body></body></html>`
	kasada429Words45 := `<html><head><title>Storefront</title><script>window.KPSDK={};</script><script src="/149e9513/ips.js?KP_UIDz=xyz"></script></head><body><p>` +
		strings.Repeat("Please wait while your browser request is verified automatically. ", 5) +
		`</p></body></html>`
	kasada429Md45 := strings.Repeat("Please wait while your browser request is verified automatically. ", 5)

	// 1. ClassifyWAF & ClassifyWAFAndChallengeFull detect Kasada DOM/script markers on 403 and 429 without x-kpsdk-ct header
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"kasada 403 DOM", 403, kasada403},
		{"kasada 429 45-word DOM", 429, kasada429Words45},
	} {
		if m := ClassifyWAF(tc.status, http.Header{}, []byte(tc.body)); m == nil || m.Vendor != "kasada" || m.Category != "challenge" {
			t.Fatalf("%s: ClassifyWAF got %+v, want kasada/challenge", tc.name, m)
		}
		if mFull := ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: tc.status, RawHTML: tc.body}); mFull == nil || mFull.Vendor != "kasada" || mFull.Category != "challenge" {
			t.Fatalf("%s: ClassifyWAFAndChallengeFull got %+v, want kasada/challenge", tc.name, mFull)
		}
	}

	// Non-403/429 200 OK docs mentioning window.KPSDK with >=120 words must NOT false-positive
	kasadaDocs200 := `<!doctype html><html><head><title>Bot Mitigation Analysis</title></head><body><main><p>` +
		strings.Repeat("Technical analysis of client-side telemetry scripts including window.KPSDK and KP_UIDz script parameters. ", 15) +
		`</p></main></body></html>`
	if m := ClassifyWAF(200, http.Header{}, []byte(kasadaDocs200)); m != nil {
		t.Fatalf("expected 200 OK docs mentioning KPSDK to return nil, got %+v", m)
	}

	// 2. ClassifyContentState / ClassifyContentStateFull classify Kasada 403/429 and Cloudflare Turnstile 403 (without "403"/"forbidden") as temporarily_unavailable
	turnstile403 := `<html><head><title>Just a moment...</title><script>window._cf_chl_opt={};</script><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1"></script></head><body><div class="cf-turnstile"></div></body></html>`
	turnstileWidget403 := `<html><head><title>Verification</title><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></head><body><div class="cf-turnstile"></div><p>Complete the check to proceed.</p></body></html>`

	for _, tc := range []struct {
		name string
		in   ContentStateInput
	}{
		{
			name: "kasada 403 no 403 word",
			in: ContentStateInput{
				Status:   403,
				URL:      "https://www.costco.com/p/123",
				FinalURL: "https://www.costco.com/p/123",
				RawHTML:  kasada403,
				Markdown: "",
			},
		},
		{
			name: "kasada 429 45 words",
			in: ContentStateInput{
				Status:   429,
				URL:      "https://www.target.com/p/-/A-123",
				FinalURL: "https://www.target.com/p/-/A-123",
				RawHTML:  kasada429Words45,
				Markdown: kasada429Md45,
			},
		},
		{
			name: "cloudflare turnstile 403 _cf_chl_opt no 403 word",
			in: ContentStateInput{
				Status:   403,
				URL:      "https://www.samsclub.com/p/123",
				FinalURL: "https://www.samsclub.com/p/123",
				RawHTML:  turnstile403,
				Markdown: "",
			},
		},
		{
			name: "cloudflare turnstile 403 widget no 403 word",
			in: ContentStateInput{
				Status:   403,
				URL:      "https://www.samsclub.com/p/456",
				FinalURL: "https://www.samsclub.com/p/456",
				RawHTML:  turnstileWidget403,
				Markdown: "Complete the check to proceed.",
			},
		},
		{
			name: "empty 403 without 403/forbidden words",
			in: ContentStateInput{
				Status:   403,
				URL:      "https://shop.example/item",
				FinalURL: "https://shop.example/item",
				RawHTML:  `<html><head><title>Storefront</title></head><body></body></html>`,
				Markdown: "",
			},
		},
		{
			name: "403 empty rawHTML and empty markdown",
			in: ContentStateInput{
				Status:   403,
				URL:      "https://shop.example/empty",
				FinalURL: "https://shop.example/empty",
				RawHTML:  "",
				Markdown: "",
			},
		},
	} {
		got := ClassifyContentStateFull(tc.in)
		if got.State != "temporarily_unavailable" {
			t.Fatalf("%s: got state=%q (%+v), want temporarily_unavailable", tc.name, got.State, got)
		}
	}

	// Non-regression: 403 login wall still classifies as login_wall
	login403 := ClassifyContentStateFull(ContentStateInput{
		Status:   403,
		URL:      "https://portal.example/case",
		FinalURL: "https://portal.example/case",
		RawHTML:  `<html><head><title>Sign In</title></head><body><form><input type="password" name="pw"></form></body></html>`,
		Markdown: "Sign In",
	})
	if login403.State != "login_wall" {
		t.Fatalf("expected 403 login form to classify login_wall, got %+v", login403)
	}
}

func TestClassifyWAFHashcashPoWInterstitialsAndAntiFP(t *testing.T) {
	// Positive PoW cases on HTTP 200
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "window.HASHCASH_CONFIG",
			body: `<!doctype html><html><head><title>Patreon</title><script>window.HASHCASH_CONFIG = { difficulty: 4 };</script></head><body><p>Verifying your browser before redirecting...</p></body></html>`,
		},
		{
			name: "/__challenge/challenge.js",
			body: `<!doctype html><html><head><title>Verification</title><script src="/__challenge/challenge.js"></script></head><body><p>Please wait while we verify your request.</p></body></html>`,
		},
	} {
		m := ClassifyWAF(200, http.Header{"Content-Type": []string{"text/html"}}, []byte(tc.body))
		if m == nil || m.Vendor != "generic" || m.Category != "challenge" {
			t.Fatalf("%s: ClassifyWAF got %+v, want vendor=generic category=challenge", tc.name, m)
		}
	}

	// Negative anti-FP controls
	shortProse := `<!doctype html><html><head><title>PoW Note</title></head><body><p>Tumblr uses HASHCASH_CONFIG for rate limiting.</p><script src="/app.js"></script></body></html>`
	if got := ClassifyWAF(200, http.Header{"Content-Type": []string{"text/html"}}, []byte(shortProse)); got != nil {
		t.Fatalf("short prose HASHCASH_CONFIG mention must NOT trigger ClassifyWAF, got %+v", got)
	}

	longBlog := `<!doctype html><html><head><title>Hashcash Guide</title></head><body><article><h1>Hashcash Guide</h1><p>` +
		strings.Repeat("Hashcash proof-of-work challenges protect public endpoints without tracking cookies or visual captchas. ", 16) +
		`</p><pre><code>window.HASHCASH_CONFIG = { difficulty: 4 };</code></pre></article></body></html>`
	if got := ClassifyWAF(200, http.Header{"Content-Type": []string{"text/html"}}, []byte(longBlog)); got != nil {
		t.Fatalf(">=120-word blog with <pre><code> HASHCASH_CONFIG must NOT trigger ClassifyWAF, got %+v", got)
	}
}
