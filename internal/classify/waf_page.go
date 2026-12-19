package classify

import "strings"

// wafMatch builds a match that rests on one signal.
func wafMatch(vendor, category string, confidence float64, signal, summary string) *WAFMatch {
	return &WAFMatch{Vendor: vendor, Category: category, Confidence: confidence, Signals: []string{signal}, Summary: summary}
}

// ClassifyWAFAndChallengeFull names the vendor of a block or challenge page (`cloudflare`, `akamai`, `datadome`,
// `perimeterx`, `aws-waf`, `imperva`, `vercel`, `fastly`, `kasada`, `generic`), or returns nil. Response headers decide
// first. After that, a page with real content is never a match, and markers inside code samples, quotations and data
// scripts do not count: articles about these products quote the same strings.
func ClassifyWAFAndChallengeFull(in WAFChallengeInput) *WAFMatch {
	if m := matchWAFHeaders(in.Status, in.Headers); m != nil {
		return m
	}
	rawBody := in.RawHTML
	if rawBody == "" {
		rawBody = in.Markdown
	}
	if rawBody == "" {
		rawBody = in.VisibleText
	}
	if rawBody == "" && strings.TrimSpace(in.Title) == "" {
		return nil
	}
	is2xx := in.Status >= 200 && in.Status < 300
	if (is2xx || in.Status == 406) && len(rawBody) > 49_152 {
		return nil
	}

	sample := capStringBytesUTF8CSGo(rawBody, 98_304)
	noComments := stripHTMLCommentsLinearCSGo(sample)
	visibleClean := stripWafDropBlocksLinearCSGo(noComments, true, false)
	visibleWords := countWordsFromHTMLCSGo(visibleClean)
	if in.RawHTML == "" && in.VisibleText != "" {
		visibleWords = max(visibleWords, countWordsFromTextCSGo(in.VisibleText))
	}
	if is2xx && hasArticleStructure(sample, noComments, visibleClean, visibleWords) {
		return nil
	}

	checkTitle := extractRawTitle(sample)
	if checkTitle == "" {
		checkTitle = in.Title
	}
	browserCheck := detectBrowserCheckPage(in.RawHTML, checkTitle, visibleWords)
	if is2xx && visibleWords >= 120 {
		return browserCheck
	}

	p := newWAFPage(in, noComments, visibleWords)
	for _, check := range wafVendorChecks {
		if m := check(p); m != nil {
			return m
		}
	}
	if browserCheck != nil {
		return browserCheck
	}
	if in.Status == 406 {
		hasAzureHdr := readHeaderCaseInsensitiveCSGo(in.Headers, "x-azure-ref") != "" ||
			readHeaderCaseInsensitiveCSGo(in.Headers, "x-fd-healthprobe") != ""
		return detectAzure406WafBlockCSGo(rawBody, visibleClean, hasAzureHdr)
	}
	return nil
}

// matchWAFHeaders reads the response headers with which a vendor itself declares a block or a challenge.
func matchWAFHeaders(status int, headers map[string]string) *WAFMatch {
	if cfMit := strings.ToLower(readHeaderCaseInsensitiveCSGo(headers, "cf-mitigated")); cfMit != "" {
		category := "challenge"
		if cfMit == "block" {
			category = "waf_block"
		} else if cfMit == "rate_limit" {
			category = "rate_limit"
		}
		return wafMatch("cloudflare", category, 1.0, "header:cf-mitigated="+cfMit, "Cloudflare "+category+" (cf-mitigated)")
	}

	if amzWaf := strings.ToLower(readHeaderCaseInsensitiveCSGo(headers, "x-amzn-waf-action")); amzWaf == "challenge" || amzWaf == "captcha" || amzWaf == "block" {
		category := "challenge"
		if amzWaf == "block" {
			category = "waf_block"
		}
		return wafMatch("aws-waf", category, 1.0, "header:x-amzn-waf-action="+amzWaf, "AWS WAF "+amzWaf+" (x-amzn-waf-action)")
	}

	if vercelMit := strings.ToLower(readHeaderCaseInsensitiveCSGo(headers, "x-vercel-mitigated")); vercelMit != "" {
		category := "challenge"
		if vercelMit == "deny" || vercelMit == "block" {
			category = "waf_block"
		} else if vercelMit == "rate_limit" {
			category = "rate_limit"
		}
		return wafMatch("vercel", category, 1.0, "header:x-vercel-mitigated="+vercelMit, "Vercel Firewall mitigation ("+vercelMit+")")
	}

	ddHdr := strings.ToLower(readHeaderCaseInsensitiveCSGo(headers, "x-datadome"))
	ddB := readHeaderCaseInsensitiveCSGo(headers, "x-dd-b")
	if (status == 403 || status == 401 || status == 429) && (ddHdr == "protected" || ddB != "") {
		return wafMatch("datadome", "challenge", 1.0, "header:x-datadome", "DataDome anti-bot interstitial")
	}

	if kasadaHdr := readHeaderCaseInsensitiveCSGo(headers, "x-kpsdk-ct"); kasadaHdr != "" && (status == 429 || status == 403) {
		return wafMatch("kasada", "challenge", 1.0, "header:x-kpsdk-ct", "Kasada anti-bot challenge")
	}

	if readHeaderCaseInsensitiveCSGo(headers, "x-px-blocked") == "1" {
		return wafMatch("perimeterx", "challenge", 1.0, "header:x-px-blocked=1", "PerimeterX / HUMAN block interstitial")
	}
	return nil
}

// hasArticleStructure reports rich structured data, a long article, several subheadings or a populated navigation: signs
// of a real page that may well discuss bot protection.
func hasArticleStructure(sample, noComments, visibleClean string, visibleWords int) bool {
	if hasRichSchemaJSONLDCSGo(sample) {
		return true
	}
	for _, mm := range reWafMainOrArticle.FindAllStringSubmatch(visibleClean, 4) {
		if len(mm) == 2 && countWordsFromHTMLCSGo(mm[1]) >= 250 {
			return true
		}
	}
	if len(reWafSubheadings.FindAllStringIndex(visibleClean, 3)) >= 2 && visibleWords >= 100 {
		return true
	}
	for _, nm := range reWafNavBlock.FindAllStringSubmatch(noComments, 4) {
		if len(nm) == 2 && visibleWords >= 120 && len(reWafNavAnchor.FindAllStringIndex(nm[1], 5)) >= 4 {
			return true
		}
	}
	return false
}

// wafPage is a response body prepared for the vendor checks.
type wafPage struct {
	status       int
	headers      map[string]string
	server       string // lower-case Server header
	setCookie    string // lower-case Set-Cookie header
	scrubbed     string // body without comments, code samples, quotations and data scripts
	lower        string // scrubbed, in lower case
	visibleWords int
	title        string // <title>, or the title the caller gave
	heading      string // title, or the first heading of a short page without one
	genericTitle bool   // heading is one that many vendors share, such as "Security check"
}

func newWAFPage(in WAFChallengeInput, noComments string, visibleWords int) *wafPage {
	noDataScripts := stripWafDropBlocksLinearCSGo(noComments, false, true)
	scrubbed := stripMarkdownFencesAndBlockquotesCSGo(stripWafDropBlocksLinearCSGo(noDataScripts, false, false))
	p := &wafPage{
		status:       in.Status,
		headers:      in.Headers,
		server:       strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "server")),
		setCookie:    strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "set-cookie")),
		scrubbed:     scrubbed,
		lower:        strings.ToLower(scrubbed),
		visibleWords: visibleWords,
	}
	if strings.Contains(p.lower, "<title") {
		p.title = extractRawTitle(scrubbed)
	}
	if p.title == "" {
		p.title = strings.TrimSpace(in.Title)
	}
	p.heading = p.title
	if p.heading == "" && visibleWords < 80 {
		p.heading = p.firstHeading()
	}
	p.genericTitle = p.heading != "" && reGenericChallengeTitleFullCSGo.MatchString(p.heading)
	return p
}

// firstHeading returns the text of the first HTML or Markdown heading.
func (p *wafPage) firstHeading() string {
	if strings.Contains(p.lower, "<h1") {
		if m := reH1BlockCSGo.FindStringSubmatch(p.scrubbed); len(m) == 2 {
			if text := strings.Join(strings.Fields(plainTextOf(m[1], 1024)), " "); text != "" {
				return text
			}
		}
	}
	if m := reMarkdownH1CSGo.FindStringSubmatch(p.scrubbed); len(m) == 2 {
		return strings.TrimSpace(strings.TrimRight(m[1], " \t#*"))
	}
	return ""
}

// wafVendorChecks run in order: a vendor's own markers come before the wording that many vendors share.
var wafVendorChecks = []func(*wafPage) *WAFMatch{
	(*wafPage).cloudflare,
	(*wafPage).dataDome,
	(*wafPage).perimeterX,
	(*wafPage).akamai,
	(*wafPage).awsWAF,
	(*wafPage).imperva,
	(*wafPage).fastly,
	(*wafPage).kasada,
	(*wafPage).genericInterstitial,
}

func (p *wafPage) cloudflare() *WAFMatch {
	if !p.isCloudflareChallenge() {
		return nil
	}
	signal := "prose:cloudflare-challenge"
	if p.title != "" {
		signal = "dom:cloudflare-challenge"
	}
	return wafMatch("cloudflare", "challenge", 0.95, signal, "Cloudflare anti-bot challenge page")
}

func (p *wafPage) isCloudflareChallenge() bool {
	if p.title != "" && reCloudflareTitleFullCSGo.MatchString(p.title) {
		return true
	}
	has := func(marker string) bool { return strings.Contains(p.lower, marker) }
	if has("_cf_chl_opt") && has("/cdn-cgi/challenge-platform/") {
		return true
	}
	if p.visibleWords >= 80 {
		return false
	}
	if has("challenges.cloudflare.com/turnstile") && p.genericTitle {
		return true
	}
	hasChallengeProse := containsAny(p.lower,
		"enable javascript and cookies to continue",
		"needs to review the security of your connection",
		"verify you are human",
		"why do i have to complete a captcha",
		"performance & security by cloudflare",
		"checking if the site connection is secure")
	if p.heading != "" && reCloudflareTitleFullCSGo.MatchString(p.heading) && (hasChallengeProse || p.visibleWords < 25) {
		return true
	}
	if p.visibleWords >= 60 {
		return false
	}
	return has("enable javascript and cookies to continue") ||
		has("just a moment") && hasChallengeProse ||
		has("verify you are human") && has("needs to review the security of your connection") ||
		has("attention required") && has("cloudflare") && (has("security check") || has("captcha"))
}

func (p *wafPage) dataDome() *WAFMatch {
	if strings.Contains(p.lower, "geo.captcha-delivery.com") ||
		strings.Contains(p.lower, "ct.captcha-delivery.com") ||
		(p.visibleWords < 60 && strings.Contains(p.lower, "please enable js and disable any ad blocker")) {
		return wafMatch("datadome", "challenge", 0.96, "dom:captcha-delivery.com", "DataDome CAPTCHA interstitial")
	}
	return nil
}

func (p *wafPage) perimeterX() *WAFMatch {
	if (strings.Contains(p.lower, "px-captcha") &&
		(strings.Contains(p.lower, "_pxappid") || strings.Contains(p.lower, "perimeterx") || strings.Contains(p.setCookie, "_pxhd="))) ||
		(strings.Contains(p.lower, `"appid":"px`) && strings.Contains(p.lower, `"blockscript"`)) {
		return wafMatch("perimeterx", "challenge", 0.95, "dom:px-captcha", "PerimeterX / HUMAN anti-bot challenge")
	}
	return nil
}

func (p *wafPage) akamai() *WAFMatch {
	if (strings.Contains(p.server, "akamaighost") || strings.Contains(p.server, "akamai") || strings.Contains(p.setCookie, "_abck=") || strings.Contains(p.lower, "edgesuite.net")) &&
		(reAkamaiRefFullCSGo.MatchString(p.scrubbed) || (p.status == 403 && strings.Contains(p.lower, "edgesuite.net"))) {
		return wafMatch("akamai", "waf_block", 0.95, "dom:akamai-reference-18", "Akamai Bot Manager access denied (Reference #18)")
	}
	return nil
}

func (p *wafPage) awsWAF() *WAFMatch {
	if strings.Contains(p.lower, "awswafintegration") ||
		strings.Contains(p.lower, "aws-waf-token") ||
		strings.Contains(p.lower, "awswaf-captcha") {
		return wafMatch("aws-waf", "challenge", 0.94, "dom:awswaf-captcha", "AWS WAF CAPTCHA interstitial")
	}
	return nil
}

func (p *wafPage) imperva() *WAFMatch {
	if strings.Contains(p.lower, "/_incapsula_resource") ||
		(strings.Contains(p.setCookie, "visid_incap_") && strings.Contains(p.lower, "incapsula incident id")) {
		return wafMatch("imperva", "challenge", 0.96, "dom:_incapsula_resource", "Imperva Incapsula security interstitial")
	}
	return nil
}

// fastly recognises the WAF block page served with HTTP 403 and the JavaScript client challenge.
func (p *wafPage) fastly() *WAFMatch {
	if p.status == 403 &&
		(strings.Contains(p.server, "fastly") || readHeaderCaseInsensitiveCSGo(p.headers, "x-served-by") != "") &&
		!strings.Contains(p.lower, "fastly error: unknown domain") &&
		strings.Contains(p.lower, "request blocked") &&
		p.visibleWords < 80 {
		return wafMatch("fastly", "waf_block", 0.88, "dom:fastly-403-block", "Fastly WAF 403 block page")
	}
	if p.visibleWords < 80 &&
		strings.EqualFold(strings.TrimSpace(p.heading), "client challenge") &&
		(strings.Contains(p.lower, "/_fs-ch-") || strings.Contains(p.setCookie, "_fs_ch_st_")) {
		return wafMatch("fastly", "challenge", 0.95, "dom:fastly-client-challenge", "Fastly client-side JS challenge page")
	}
	return nil
}

// kasada recognises the challenge script when the x-kpsdk-ct header is absent.
func (p *wafPage) kasada() *WAFMatch {
	if (p.status == 403 || p.status == 429) &&
		(strings.Contains(p.lower, "window.kpsdk") ||
			strings.Contains(p.lower, "/ips.js?kp_uidz=") ||
			strings.Contains(p.lower, "kp_uidz")) {
		return wafMatch("kasada", "challenge", 0.95, "dom:kasada-kpsdk", "Kasada anti-bot challenge")
	}
	return nil
}

// genericInterstitial recognises short pages whose wording, rather than a vendor marker, says that a check is running.
func (p *wafPage) genericInterstitial() *WAFMatch {
	if p.visibleWords >= 80 {
		return nil
	}
	if strings.Contains(p.lower, "vercel security checkpoint") ||
		((strings.Contains(p.lower, "we're verifying your browser") || strings.Contains(p.lower, "we are verifying your browser")) &&
			strings.Contains(p.lower, "vercel")) {
		return wafMatch("vercel", "challenge", 0.94, "prose:vercel-security-checkpoint", "Vercel Security Checkpoint challenge page")
	}
	if p.genericTitle &&
		(strings.Contains(p.lower, "g-recaptcha") ||
			strings.Contains(p.lower, "h-captcha") ||
			strings.Contains(p.lower, "cf-turnstile") ||
			strings.Contains(p.lower, "complete the security check") ||
			strings.Contains(p.lower, "why do i have to complete a captcha")) {
		return wafMatch("generic", "challenge", 0.88, "title:"+p.heading, "anti-bot challenge page ("+p.heading+")")
	}
	if strings.Contains(p.lower, "checking your browser before accessing ") ||
		strings.Contains(p.lower, "please wait while we check your browser") {
		return wafMatch("generic", "challenge", 0.90, "dom:js-pow-interstitial", "JavaScript / proof-of-work anti-bot interstitial")
	}
	return nil
}
