package extract

import (
	"cmp"
	"net/url"
	"strings"
)

const (
	// FrameworkDetectWindowChars bounds framework/platform detection to the first 64 KiB (65,536 UTF-16 code units).
	FrameworkDetectWindowChars = 65_536
)

// SafeResponseHeaderAllowlist lists response headers safe for framework/platform detection without leaking secrets like set-cookie.
// Nodes report exactly these (internal/crawl), plus CartCurrencyHeader.
var SafeResponseHeaderAllowlist = []string{
	"server",
	"powered-by",
	"x-powered-by",
	"x-generator",
	"x-shopid",
	"x-shopify-stage",
	"x-wix-request-id",
	"x-drupal-cache",
	"x-drupal-dynamic-cache",
	"x-nextjs-cache",
	"x-vercel-cache",
	"x-fastly-cache-status",
	"x-cache",
	"x-cache-status",
	"x-remix-response",
	"x-vercel-id",
	"x-nf-request-id",
	"x-github-request-id",
	"x-hs-hub-id",
	"x-typo3-parsetime",
	"cf-ray",
	"cf-cache-status",
	"cf-mitigated",
	"x-datadome",
	"x-dd-b",
	"x-kpsdk-ct",
	"x-px-blocked",
	"x-amzn-waf-action",
	"x-vercel-mitigated",
	"via",
	"vary",
	"link",
	"x-robots-tag",
	"content-signal",
	"x-markdown-tokens",
	"cache-control",
	"age",
	"content-language",
}

// BrowserFrameworkGlobals captures optional client-side framework globals observed during CDP browser rendering.
type BrowserFrameworkGlobals struct {
	Next        bool `json:"next,omitempty"`
	Nuxt        bool `json:"nuxt,omitempty"`
	Remix       bool `json:"remix,omitempty"`
	ReactRouter bool `json:"reactRouter,omitempty"`
	SvelteKit   bool `json:"sveltekit,omitempty"`
	Angular     bool `json:"angular,omitempty"`
	Qwik        bool `json:"qwik,omitempty"`
	Solid       bool `json:"solid,omitempty"`
	Shopify     bool `json:"shopify,omitempty"`
	WP          bool `json:"wp,omitempty"`
	Webflow     bool `json:"webflow,omitempty"`
	Squarespace bool `json:"squarespace,omitempty"`
	Wix         bool `json:"wix,omitempty"`
}

// DetectedSiteStack summarizes the detected CMS/commerce/docs platform and frontend framework for a response.
type DetectedSiteStack struct {
	Source       string   `json:"source"`
	Platform     string   `json:"platform,omitempty"`
	Framework    string   `json:"framework,omitempty"`
	Generators   []string `json:"generators"`
	Signals      []string `json:"signals"`
	ContentFlags []string `json:"contentFlags,omitempty"`
}

// DetectSiteFrameworkParams configures bounded 64 KiB framework and platform detection.
type DetectSiteFrameworkParams struct {
	URL           string                   `json:"url,omitempty"`
	Body          string                   `json:"body,omitempty"`
	ContentSource string                   `json:"contentSource,omitempty"`
	Headers       map[string]string        `json:"headers,omitempty"`
	Globals       *BrowserFrameworkGlobals `json:"globals,omitempty"`
}

var (
	reEntityQuotFW = newLazyRegexp(`(?i)&quot;`)
	reEntityAposFW = newLazyRegexp(`(?i)&apos;`)
	reEntityLtFW   = newLazyRegexp(`(?i)&lt;`)
	reEntityGtFW   = newLazyRegexp(`(?i)&gt;`)
	reEntityAmpFW  = newLazyRegexp(`(?i)&amp;`)
)

func isAsciiWsFW(c byte) bool {
	return c == 0x20 || c == 0x09 || c == 0x0a || c == 0x0c || c == 0x0d
}

func isAttrNameCharFW(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '-' || c == '_' || c == ':'
}

func decodeBasicHTMLEntitiesFW(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	out := reEntityQuotFW.ReplaceAllString(s, `"`)
	out = strings.ReplaceAll(out, "&#34;", `"`)
	out = reEntityAposFW.ReplaceAllString(out, `'`)
	out = strings.ReplaceAll(out, "&#39;", `'`)
	out = reEntityLtFW.ReplaceAllString(out, `<`)
	out = reEntityGtFW.ReplaceAllString(out, `>`)
	out = reEntityAmpFW.ReplaceAllString(out, `&`)
	return out
}

func sliceUTF16WindowFW(s string, maxUnits int) string {
	if maxUnits <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxUnits {
		return s
	}
	units := 0
	for idx, r := range s {
		step := 1
		if r >= 0x10000 {
			step = 2
		}
		if units+step > maxUnits {
			return s[:idx]
		}
		units += step
	}
	return s
}

func capUTF16UnitsFW(s string, maxUnits int) string {
	return sliceUTF16WindowFW(s, maxUnits)
}

// ScanGeneratorMetaTags linearly scans `<meta ...>` tags inside the first maxChars (default 65,536) and returns
// every `<meta name="generator">` content value in document order, regardless of quote style, case, or attribute order.
func ScanGeneratorMetaTags(htmlStr string, maxChars int) []string {
	if maxChars <= 0 {
		maxChars = FrameworkDetectWindowChars
	}
	win := sliceUTF16WindowFW(htmlStr, maxChars)
	limit := len(win)
	generators := []string{}
	pos := 0

	for pos < limit {
		relLt := strings.IndexByte(win[pos:], '<')
		if relLt < 0 {
			break
		}
		lt := pos + relLt
		if lt+5 >= limit {
			break
		}

		c1 := win[lt+1] | 0x20
		c2 := win[lt+2] | 0x20
		c3 := win[lt+3] | 0x20
		c4 := win[lt+4] | 0x20
		c5 := win[lt+5]
		if c1 != 'm' || c2 != 'e' || c3 != 't' || c4 != 'a' || !(isAsciiWsFW(c5) || c5 == '/' || c5 == '>') {
			pos = lt + 1
			continue
		}

		cur := lt + 5
		metaName := ""
		metaContent := ""
		closed := false

		for cur < limit {
			for cur < limit && (isAsciiWsFW(win[cur]) || win[cur] == '/') {
				cur++
			}
			if cur >= limit {
				break
			}
			if win[cur] == '>' {
				closed = true
				cur++
				break
			}

			nameStart := cur
			for cur < limit && isAttrNameCharFW(win[cur]) {
				cur++
			}
			if cur == nameStart {
				cur++
				continue
			}
			attrName := strings.ToLower(win[nameStart:cur])

			for cur < limit && isAsciiWsFW(win[cur]) {
				cur++
			}
			attrVal := ""
			if cur < limit && win[cur] == '=' {
				cur++
				for cur < limit && isAsciiWsFW(win[cur]) {
					cur++
				}
				if cur < limit {
					q := win[cur]
					if q == '"' || q == '\'' {
						cur++
						valStart := cur
						relClose := strings.IndexByte(win[cur:], q)
						if relClose < 0 {
							cur = limit
							break
						}
						closeQ := cur + relClose
						attrVal = win[valStart:closeQ]
						cur = closeQ + 1
					} else {
						valStart := cur
						for cur < limit && !isAsciiWsFW(win[cur]) && win[cur] != '>' {
							cur++
						}
						valEnd := cur
						if valEnd > valStart && win[valEnd-1] == '/' && cur < limit && win[cur] == '>' {
							valEnd--
						}
						attrVal = win[valStart:valEnd]
					}
				}
			}

			if attrName == "name" {
				metaName = strings.ToLower(strings.TrimSpace(attrVal))
			} else if attrName == "content" {
				metaContent = strings.TrimSpace(decodeBasicHTMLEntitiesFW(attrVal))
			}
		}

		if closed && metaName == "generator" && metaContent != "" {
			generators = append(generators, capUTF16UnitsFW(metaContent, 160))
			if len(generators) >= 8 {
				break
			}
		}
		if cur > lt {
			pos = cur
		} else {
			pos = lt + 1
		}
	}

	return generators
}

// FilterSafeResponseHeaders filters rawHeaders down to SafeResponseHeaderAllowlist (case-insensitively),
// trimming values to 512 chars and returning nil when no allowlisted headers are present.
func FilterSafeResponseHeaders(rawHeaders map[string]string) map[string]string {
	if len(rawHeaders) == 0 {
		return nil
	}
	var lowerMap map[string]string
	for k, v := range rawHeaders {
		lk := strings.ToLower(k)
		if lk != k {
			if lowerMap == nil {
				lowerMap = make(map[string]string, len(rawHeaders))
			}
			if _, exists := lowerMap[lk]; !exists {
				lowerMap[lk] = v
			}
		}
	}

	out := make(map[string]string)
	for _, key := range SafeResponseHeaderAllowlist {
		val, ok := rawHeaders[key]
		if !ok && lowerMap != nil {
			val, ok = lowerMap[key]
		}
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(val)
		if trimmed != "" {
			out[key] = capUTF16UnitsFW(trimmed, 512)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DetectSiteFramework detects the site platform and frontend framework from bounded 64 KiB HTML or origin-markdown text,
// allowlisted response headers, hostname suffixes, and optional CDP browser globals.
func DetectSiteFramework(p DetectSiteFrameworkParams) DetectedSiteStack {
	win := sliceUTF16WindowFW(p.Body, FrameworkDetectWindowChars)
	d := DetectedSiteStack{Source: "html", Generators: []string{}, Signals: []string{}}
	d.readHeaders(FilterSafeResponseHeaders(p.Headers))
	d.readHost(p.URL)
	if p.ContentSource == "origin-markdown" {
		d.Source = "origin-markdown"
		d.readMarkdown(win)
		return d
	}
	if win == "" {
		d.Source = "headers-only"
		return d
	}
	d.Generators = ScanGeneratorMetaTags(win, FrameworkDetectWindowChars)
	d.readGenerators()
	d.readMarkup(win)
	if p.Globals != nil {
		d.readGlobals(p.Globals)
	}
	return d
}

func (d *DetectedSiteStack) foundPlatform(name, signal string) {
	d.Platform = name
	d.Signals = append(d.Signals, signal)
}

func (d *DetectedSiteStack) foundFramework(name, signal string) {
	d.Framework = name
	d.Signals = append(d.Signals, signal)
}

func (d *DetectedSiteStack) readHeaders(safeHeaders map[string]string) {
	poweredBy := strings.ToLower(safeHeaders["powered-by"] + " " + safeHeaders["x-powered-by"])
	linkHdr := strings.ToLower(safeHeaders["link"])
	switch {
	case safeHeaders["x-shopid"] != "" || safeHeaders["x-shopify-stage"] != "" || strings.Contains(poweredBy, "shopify"):
		d.foundPlatform("shopify", "header:shopify")
	case safeHeaders["x-wix-request-id"] != "":
		d.foundPlatform("wix", "header:x-wix-request-id")
	case safeHeaders["x-drupal-cache"] != "" || safeHeaders["x-drupal-dynamic-cache"] != "" ||
		strings.HasPrefix(strings.ToLower(safeHeaders["x-generator"]), "drupal"):
		d.foundPlatform("drupal", "header:drupal")
	case strings.Contains(linkHdr, "https://api.w.org/"):
		d.foundPlatform("wordpress", "header:api.w.org")
	case strings.Contains(poweredBy, "craft cms"):
		d.foundPlatform("craft-cms", "header:craft-cms")
	case safeHeaders["x-typo3-parsetime"] != "":
		d.foundPlatform("typo3", "header:typo3")
	}
	if strings.Contains(linkHdr, `rel="ucp"`) || strings.Contains(linkHdr, "/.well-known/ucp") {
		d.ContentFlags = append(d.ContentFlags, "ucp")
	}
	if strings.Contains(poweredBy, "next.js") || safeHeaders["x-nextjs-cache"] != "" {
		d.foundFramework("nextjs", "header:nextjs")
	} else if safeHeaders["x-remix-response"] != "" {
		d.foundFramework("remix", "header:remix")
	}
}

func (d *DetectedSiteStack) readHost(rawURL string) {
	if d.Platform != "" || rawURL == "" {
		return
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return
	}
	host := strings.ToLower(parsedURL.Hostname())
	for _, known := range platformHostSuffixes {
		if strings.HasSuffix(host, known.suffix) {
			d.foundPlatform(known.platform, "host:"+known.suffix[1:])
			return
		}
	}
}

func (d *DetectedSiteStack) readMarkdown(win string) {
	if m := findSiteMarker(win, markdownPlatformMarkers); m != nil {
		d.foundPlatform(cmp.Or(d.Platform, m.name), m.signal)
	}
	if d.Framework == "" {
		if m := findSiteMarker(win, markdownFrameworkMarkers); m != nil {
			d.foundFramework(m.name, m.signal)
		}
	}
	if strings.Contains(win, "Documentation Index") && strings.Contains(win, "/llms.txt") {
		d.ContentFlags = append(d.ContentFlags, "llms-index")
	}
	if strings.Contains(win, "## Agent Instructions") || strings.Contains(win, "?ask=<question>&goal=") {
		d.ContentFlags = append(d.ContentFlags, "agent-instructions")
	}
}

func (d *DetectedSiteStack) readGenerators() {
	for _, generator := range d.Generators {
		g := strings.ToLower(generator)
		for i := range generatorRules {
			rule := &generatorRules[i]
			if !rule.match(g) {
				continue
			}
			if rule.platform != "" && (d.Platform == "" || d.Platform == rule.replaces || rule.replaces == anyPlatform) {
				d.Platform = rule.platform
			}
			d.Framework = cmp.Or(d.Framework, rule.framework)
			d.Signals = append(d.Signals, rule.signal)
			break
		}
	}
}

func (d *DetectedSiteStack) readMarkup(win string) {
	if (d.Platform == "" || d.Platform == "wordpress") && findSiteMarker(win, wooCommerceMarker) != nil {
		d.Framework = cmp.Or(d.Framework, "wordpress")
		d.foundPlatform("woocommerce", "html:woocommerce")
	}
	if d.Platform == "" {
		if m := findSiteMarker(win, htmlPlatformMarkers); m != nil {
			d.foundPlatform(m.name, m.signal)
		}
	}
	if d.Framework == "" {
		if m := findSiteMarker(win, htmlFrameworkMarkers); m != nil {
			d.foundFramework(m.name, m.signal)
		}
	}
	if strings.HasPrefix(d.Framework, "nextjs") && d.Platform == "" && strings.Contains(win, "--nextra-primary-hue") {
		d.foundPlatform("nextra", "html:nextra")
	}
}

// readGlobals uses the JavaScript globals of a rendered page when the markup gave no answer.
func (d *DetectedSiteStack) readGlobals(g *BrowserFrameworkGlobals) {
	if d.Platform == "" {
		switch {
		case g.Shopify:
			d.foundPlatform("shopify", "global:Shopify")
		case g.WP:
			d.foundPlatform("wordpress", "global:wp")
		case g.Squarespace:
			d.foundPlatform("squarespace", "global:Squarespace")
		case g.Webflow:
			d.foundPlatform("webflow", "global:Webflow")
		case g.Wix:
			d.foundPlatform("wix", "global:wix")
		}
	}
	if d.Framework == "" {
		switch {
		case g.Next:
			d.foundFramework("nextjs", "global:__NEXT_DATA__")
		case g.Nuxt:
			d.foundFramework("nuxt", "global:__NUXT__")
		case g.Remix:
			d.foundFramework("remix", "global:__remixContext")
		case g.ReactRouter:
			d.foundFramework("react-router", "global:__reactRouterContext")
		case g.Angular:
			d.foundFramework("angular", "global:ng")
		}
	}
}
