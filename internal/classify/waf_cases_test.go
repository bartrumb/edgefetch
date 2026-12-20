package classify

import (
	"strings"
	"testing"
	"time"
)

// Each case is a reply of a site. An empty vendor means that it is an ordinary page or error.
func TestClassifyWAFCases(t *testing.T) {
	header := func(name, value string) map[string]string { return map[string]string{name: value} }
	prose := func(n int) string { return strings.Repeat("word ", n) }
	const azure406 = `<!doctype html><html><head><title>406 Not Acceptable</title></head>` +
		`<body><h1>406</h1><p>Bad request. Reference: 0.abc123.1732800000.1234abcd</p></body></html>`
	// Warm up compiled regexes once outside timing measurements.
	_ = ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: 406, RawHTML: "<style>"})

	for _, tc := range []struct {
		name     string
		status   int
		headers  map[string]string
		body     string
		vendor   string
		category string // checked when set
	}{
		{"cloudflare header, challenge", 403, header("cf-mitigated", "challenge"), "<html>Just a moment...</html>", "cloudflare", "challenge"},
		{"cloudflare header, block", 403, header("cf-mitigated", "block"), "", "cloudflare", "waf_block"},
		{"cloudflare header in capitals", 403, header("CF-Mitigated", "managed"), "", "cloudflare", "challenge"},
		{"cloudflare title", 403, nil, "<title>Just a moment...</title>", "cloudflare", ""},
		{"cloudflare scripts", 403, nil, `<title>Verify you are human</title><script>var _cf_chl_opt={};</script><script src="/cdn-cgi/challenge-platform/h/b"></script><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script>`, "cloudflare", ""},
		{"turnstile script on a 200", 200, nil, `<title>Human Verification</title><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script>`, "cloudflare", ""},
		{"aws header, challenge", 403, header("x-amzn-waf-action", "challenge"), "", "aws-waf", "challenge"},
		{"aws header, block", 403, header("x-amzn-waf-action", "block"), "", "aws-waf", "waf_block"},
		{"aws header, captcha", 405, header("x-amzn-waf-action", "captcha"), `<div id="amzn-captcha-modal"></div>`, "aws-waf", ""},
		{"aws header, allow", 403, header("x-amzn-waf-action", "allow"), "ok", "", ""},
		{"aws script", 403, nil, "<script>AwsWafIntegration.getToken()</script>", "aws-waf", ""},
		{"aws token", 403, nil, "<script>window.aws-waf-token = 1;</script>aws-waf-token", "aws-waf", ""},
		{"vercel header, deny", 403, header("x-vercel-mitigated", "deny"), "", "vercel", "waf_block"},
		{"vercel header, challenge", 403, header("x-vercel-mitigated", "challenge"), "", "vercel", "challenge"},
		{"datadome header", 429, header("x-datadome", "protected"), "", "datadome", ""},
		{"datadome second header", 401, header("x-dd-b", "1"), "", "datadome", ""},
		{"datadome script", 403, nil, `<script src="https://geo.captcha-delivery.com/captcha/"></script>`, "datadome", ""},
		{"kasada header", 429, header("x-kpsdk-ct", "tok"), "", "kasada", ""},
		{"kasada header on a good page", 200, header("x-kpsdk-ct", "tok"), "... ...", "", ""},
		{"perimeterx header", 403, header("x-px-blocked", "1"), "", "perimeterx", ""},
		{"perimeterx cookie and element", 403, header("set-cookie", "_pxhd=abc"), `<div id="px-captcha">verify</div>`, "perimeterx", ""},
		{"perimeterx cookie and class", 403, header("set-cookie", "_pxhd=1"), `<div class="px-captcha"></div>`, "perimeterx", ""},
		{"perimeterx class", 403, nil, `<div class="px-captcha">perimeterx</div>`, "perimeterx", ""},
		{"perimeterx script", 403, nil, `<title>Security</title><script>var x={"appId":"PX123","blockScript":"/px.js"};</script>`, "perimeterx", ""},
		{"akamai server", 403, header("server", "AkamaiGHost"), "Access Denied Reference #18.abcd1234.1700000000", "akamai", ""},
		{"akamai reference on a 200", 200, header("server", "akamai"), "<p>Reference #18.abcd.123456</p>", "akamai", ""},
		{"akamai cookie", 403, header("set-cookie", "_abck=123"), "<p>edgesuite.net denied</p>", "akamai", ""},
		{"imperva frame in small letters", 403, nil, `<iframe src="/_incapsula_resource?x=1"></iframe>`, "imperva", ""},
		{"imperva frame on a 200 in mixed case", 200, nil, `<html><body><iframe src="/_Incapsula_Resource?SWJIYLWA=719d34d31c8e3a6e6fffd425f7e032f3"></iframe></body></html>`, "imperva", ""},
		{"imperva cookie", 403, header("set-cookie", "visid_incap_1=abc"), "<p>Incapsula incident ID 99</p>", "imperva", ""},
		{"fastly server", 403, header("server", "fastly"), "<p>Request blocked by security</p>", "fastly", ""},
		{"fastly cache", 403, header("x-served-by", "cache-iad123"), "<p>Request blocked</p>", "fastly", ""},
		{"fastly without a block", 403, header("server", "fastly"), "<p>denied</p>", "", ""},
		{"fastly without such a site", 403, header("x-served-by", "cache-sea"), "<p>Fastly error: unknown domain: x.example</p><p>Request blocked</p>", "", ""},
		{"recaptcha page", 403, nil, `<title>Verify you are human</title><div class="g-recaptcha"></div>`, "generic", ""},
		{"turnstile element", 403, nil, `<title>Human Verification</title><div class="cf-turnstile"></div>`, "generic", ""},
		{"hcaptcha page", 200, nil, `<title>Security Check</title><div class="h-captcha"></div>`, "generic", ""},
		{"checking your browser", 200, nil, "<p>Checking your browser before accessing example.com</p>", "generic", "challenge"},
		{"please wait", 403, nil, "<p>Please wait while we check your browser</p>", "generic", ""},
		{"anubis", 403, nil, "<p>Making sure you're not a bot! Anubis proof-of-work</p>", "generic", ""},
		{"anubis on a 200", 200, nil, "<p>Making sure you're not a bot via Anubis</p>", "generic", ""},
		{"azure 406", 406, nil, azure406, "generic", "waf_block"},
		{"azure 406 as text", 406, nil, "Bad request. Reference: 12345abcde", "generic", "waf_block"},
		{"azure text on a good page", 200, nil, azure406, "", ""},
		{"ordinary 406", 406, nil, "<!doctype html><html><head><title>Not Acceptable</title></head><body><h1>406</h1></body></html>", "", ""},
		{"empty page", 200, nil, "", "", ""},
		{"one long word", 200, nil, strings.Repeat("x", 50_000), "", ""},
		{"one long word, refused", 403, nil, strings.Repeat("a", 99_000), "", ""},
		{"refused with prose", 403, nil, prose(90), "", ""},
		{"two titles", 403, nil, "<title>A</title><title>B</title>" + strings.Repeat("x", 50_000), "", ""},
		{"turnstile address as a class", 403, nil, `<title>Home</title><div class="challenges.cloudflare.com/turnstile"></div>`, "", ""},
		{"documentation in code", 200, nil, "<html><body><main><h1>Bot Docs</h1><code>Checking your browser before accessing example.gov</code></main></body></html>", "", ""},
		{"turnstile migration docs in blockquote and pre code", 200, nil, `<html><head><title>Cloudflare Turnstile Migration Guide</title></head><body><main><h1>Migrating to Turnstile</h1><p>Learn how challenge widgets render inside modern web apps.</p><blockquote>"Just a moment... Verify you are human"</blockquote><pre><code>window._cf_chl_opt = { cType: 'managed' }; const script = "https://challenges.cloudflare.com/turnstile/v0/api.js"; const px = "px-captcha"; const dd = "geo.captcha-delivery.com";</code></pre></main></body></html>`, "", ""},
		{"long article with footer recaptcha and turnstile", 200, nil, `<html><head><title>Just a moment in distributed systems history</title></head><body><article><p>` + prose(280) + `</p></article><footer><div class="g-recaptcha" data-sitekey="abc"></div><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></footer></body></html>`, "", ""},
		{"job posting json-ld with turnstile", 200, nil, `<html><head><title>Principal Systems Engineer</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Principal Systems Engineer"}</script></head><body><main><h1>Principal Systems Engineer</h1><p>Build reliable distributed edge infrastructure in Go and Rust.</p><div class="cf-turnstile" data-sitekey="1x0000"></div></main></body></html>`, "", ""},
		{"news article", 200, nil, `<title>Just a moment...</title><script type="application/ld+json">{"@type":["NewsArticle"]}</script>`, "", ""},
		{"site data", 200, nil, `<script type="text/plain">ld+json</script><script type="application/ld+json">{"@type":"WebSite"}</script><p>hello</p>`, "", ""},
		{"article data twice", 200, nil, strings.Repeat(`<script type="application/ld+json">{"@type":"Article"}</script>`, 2), "", ""},
		{"headings and prose", 200, nil, "<title>Just a moment...</title><h2>One</h2><h2>Two</h2><p>" + prose(105) + "</p>", "", ""},
		{"links and prose with hcaptcha", 200, nil, `<html><body><nav><a href="/a">Docs</a><a href="/b">API</a><a href="/c">Pricing</a><a href="/d">Status</a></nav><main><h1>Security Overview</h1><p>` + prose(140) + `</p><div class="h-captcha"></div></main></body></html>`, "", ""},
		{"unclosed styles", 406, nil, strings.Repeat("<style>", 20_000), "", ""},
		{"unclosed styles after an end tag", 406, nil, "</style>" + strings.Repeat("<style>", 2_000), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Best-of-5 timing keeps the linear-time hostile-page budget at 5ms (20x under -race + covermode=atomic, matching internal/mcpfed).
			budget := 5 * time.Millisecond
			if raceDetectorEnabled {
				budget = 100 * time.Millisecond
			}
			var got *WAFMatch
			best := time.Hour
			for range 5 {
				began := time.Now()
				got = ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: tc.status, Headers: tc.headers, RawHTML: tc.body})
				if took := time.Since(began); took < best {
					best = took
				}
				if best <= budget {
					break
				}
			}
			if best > budget {
				t.Errorf("best of 5 took %v (> %v): a page must not be able to make the check slow", best, budget)
			}
			if got == nil {
				got = &WAFMatch{}
			}
			if got.Vendor != tc.vendor || tc.category != "" && string(got.Category) != tc.category {
				t.Errorf("got %q %q, want %q %q", got.Vendor, got.Category, tc.vendor, tc.category)
			}
		})
	}
}
