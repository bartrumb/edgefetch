package hub

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	htmlPageAccept       = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"
	maxScrapeTags        = 25
	defaultScrapeSeconds = 45
)

var (
	reHeaderName  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	reLanguageTag = regexp.MustCompile(`^[A-Za-z]{2}(?:-[A-Za-z0-9]{2,8})?$`)
)

// scrapeOptions are a request's options after their types and limits are checked.
type scrapeOptions struct {
	onlyMain, includeImages  bool
	includeTags, excludeTags []string
	headers                  map[string]string
	acceptLanguage           string
	waitMs                   int
	waitSelector             string
	timeoutMs                int
	maxPages                 int
	jsonFilter               string
	attributes               []extract.AttrSelectorSpec
	formats                  []string
	wantScreenshot           bool
}

func (req ScrapeRequest) options() scrapeOptions {
	o := scrapeOptions{
		onlyMain:       req.OnlyMainContent == nil || *req.OnlyMainContent,
		includeImages:  req.IncludeImages == nil || *req.IncludeImages,
		includeTags:    firstTags(req.IncludeTags),
		excludeTags:    firstTags(req.ExcludeTags),
		headers:        callerHeaders(req.Headers),
		acceptLanguage: callerLanguages(req.Location),
		waitMs:         req.WaitForMs,
		waitSelector:   truncateUTF8(strings.TrimSpace(req.WaitSelector), 200),
		jsonFilter:     strings.TrimSpace(req.JSONFilter),
	}
	if o.waitMs <= 0 && req.WaitFor > 0 {
		o.waitMs = req.WaitFor
	}
	if req.Timeout > 0 {
		o.timeoutMs = int(math.Min(120_000, math.Max(1_000, req.Timeout)))
	}
	if req.MaxPages > 0 {
		o.maxPages = min(500, req.MaxPages)
	}
	o.formats, o.wantScreenshot = normalizeScrapeFormats(req.Formats)
	for _, f := range req.Formats {
		spec, ok := f.(map[string]any)
		if !ok || spec["type"] != "attributes" {
			continue
		}
		selectors, _ := spec["selectors"].([]any)
		for _, s := range selectors {
			if m, ok := s.(map[string]any); ok && len(o.attributes) < maxScrapeTags {
				o.attributes = append(o.attributes, extract.AttrSelectorSpec{Selector: strField(m["selector"]), Attribute: strField(m["attribute"])})
			}
		}
	}
	return o
}

// extractPageRequest is the scrape that `extract` runs for each of its pages, with the page options of its own payload.
func extractPageRequest(payload map[string]any) ScrapeRequest {
	opts := map[string]any{}
	for _, k := range []string{
		"jsonFilter", "renderMode", "blockTrackers", "maxAgeMs", "maxAge", "redactPii", "spaFallback", "noCache", "visibility", "headers", "ephemeral",
	} {
		if v, ok := payload[k]; ok {
			opts[k] = v
		}
	}
	var req ScrapeRequest
	raw, _ := json.Marshal(opts)
	_ = json.Unmarshal(raw, &req) // an option of the wrong type is ignored, the others are read
	req.Formats, req.skipRouteSpan = []any{"markdown"}, true
	return req
}

func (req ScrapeRequest) forURL(u string) ScrapeRequest {
	req.URL = u
	return req
}

func firstTags(raw any) []string {
	tags := stringSliceField(raw)
	return tags[:min(len(tags), maxScrapeTags)]
}

// callerHeaders reads the request headers a caller wants sent to the page, from an object or a list of pairs.
// Names and values that are not valid in HTTP are dropped.
func callerHeaders(raw any) map[string]string {
	out := map[string]string{}
	set := func(k, v any) {
		name, value := strings.TrimSpace(headerScalar(k)), strings.TrimSpace(headerScalar(v))
		if value == "" || !reHeaderName.MatchString(name) || strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) {
			return
		}
		for have := range out {
			if strings.EqualFold(have, name) {
				delete(out, have)
			}
		}
		out[name] = value
	}
	switch h := raw.(type) {
	case map[string]any:
		names := make([]string, 0, len(h))
		for k := range h {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			set(k, h[k])
		}
	case []any:
		for _, entry := range h {
			if pair, ok := entry.([]any); ok && len(pair) >= 2 {
				set(pair[0], pair[1])
			}
		}
	}
	return out
}

func headerScalar(v any) string {
	switch v.(type) {
	case string, float64, bool:
		if s, ok := v.(string); ok {
			return s
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	return ""
}

func callerLanguages(location any) string {
	loc, _ := location.(map[string]any)
	var langs []string
	for _, l := range stringSliceField(loc["languages"]) {
		if reLanguageTag.MatchString(l) {
			langs = append(langs, l)
		}
	}
	return strings.Join(langs, ", ")
}

func (o scrapeOptions) wants(formats ...string) bool {
	for _, have := range o.formats {
		for _, f := range formats {
			if have == f {
				return true
			}
		}
	}
	return false
}

// scoped reports that the caller chose which parts of the page to read.
func (o scrapeOptions) scoped() bool {
	return !o.onlyMain || len(o.includeTags) > 0 || len(o.excludeTags) > 0
}

// needsPage reports that only the page itself can answer: an adapter's API has no HTML, tags or screenshots.
func (o scrapeOptions) needsPage() bool {
	return o.scoped() || len(o.attributes) > 0 || o.wants("html", "rawHtml", "images", "branding", "screenshot")
}

// wantsHTMLBody reports that Markdown in place of the HTML page, sent by the site or found beside it, will not do.
func (req ScrapeRequest) wantsHTMLBody(o scrapeOptions) bool {
	return o.needsPage() || o.wants("links") || req.CheckPromptInjection || (req.PreferOriginMarkdown != nil && !*req.PreferOriginMarkdown)
}

// applyTo sets the options on the fetch a node runs.
func (o scrapeOptions) applyTo(call *crawl.FetchCall, req ScrapeRequest) {
	r := &call.Requests[0]
	r.Formats, r.OnlyMainContent, r.IncludeImages = o.formats, crawl.Bool(o.onlyMain), req.IncludeImages
	r.IncludeTags, r.ExcludeTags, r.JSONFilter = o.includeTags, o.excludeTags, o.jsonFilter
	r.RedactPII, r.BlockTrackers, r.MaxPages = req.RedactPII, req.BlockTrackers, o.maxPages
	r.WaitForMs, r.WaitSelector, r.AcceptLanguage = o.waitMs, o.waitSelector, o.acceptLanguage
	if len(o.headers) > 0 {
		r.Headers = o.headers
	}
	if req.wantsHTMLBody(o) {
		r.PreferLlmsMarkdown = crawl.Bool(false)
		if o.needsPage() || req.PreferOriginMarkdown != nil {
			r.Accept = htmlPageAccept
		}
	}
	if req.DiscoverLlmsTxt != nil {
		r.DiscoverLlms, call.Options.DiscoverLlms = req.DiscoverLlmsTxt, req.DiscoverLlmsTxt
	}
	if o.timeoutMs > 0 {
		call.Options.TimeoutMs = o.timeoutMs
		call.MaxSeconds = max(30, (o.timeoutMs+999)/1000+15)
	}
	// A large body is stored as it is, so it can be neither redacted nor checked.
	if req.RedactPII || req.CheckPromptInjection || req.Ephemeral {
		r.StoreLarge = false
	}
}

// mayCache reports whether the answer can be kept for, or read from, the scrape cache.
func (req ScrapeRequest) mayCache(o scrapeOptions) bool {
	return len(o.headers) == 0 && !req.CheckPromptInjection && !req.Ephemeral && req.interactSpec == nil && len(req.Actions) == 0
}

// cacheURL is the cache key for u: the URL, the pipeline version, and a hash of every option that changes the content.
// maxChars is not part of it, because the cache holds the whole page.
func (req ScrapeRequest) cacheURL(u string, o scrapeOptions) string {
	opts := map[string]any{}
	add := func(name string, set bool, v any) {
		if set {
			opts[name] = v
		}
	}
	formats := append([]string(nil), o.formats...)
	sort.Strings(formats)
	mode := strings.ToLower(strings.TrimSpace(req.RenderMode))
	add("formats", strings.Join(formats, ",") != "markdown", formats)
	add("attributes", len(o.attributes) > 0, o.attributes)
	add("wholePage", !o.onlyMain, true)
	add("noImages", !o.includeImages, true)
	add("includeTags", len(o.includeTags) > 0, o.includeTags)
	add("excludeTags", len(o.excludeTags) > 0, o.excludeTags)
	add("redactPii", req.RedactPII, true)
	add("query", strings.TrimSpace(req.Query) != "", strings.TrimSpace(req.Query))
	add("jsonFilter", o.jsonFilter != "", o.jsonFilter)
	add("renderMode", mode != "" && mode != "auto", mode)
	add("mobile", req.Mobile, true)
	add("trackers", req.BlockTrackers != nil && !*req.BlockTrackers, true)
	add("languages", o.acceptLanguage != "", o.acceptLanguage)
	add("waitMs", o.waitMs > 0, o.waitMs)
	add("waitSelector", o.waitSelector != "", o.waitSelector)
	add("maxPages", o.maxPages > 0, o.maxPages)
	add("htmlOnly", req.PreferOriginMarkdown != nil && !*req.PreferOriginMarkdown, true)
	key := u + "#v" + strconv.Itoa(scrapePipelineVersion)
	if len(opts) == 0 {
		return key
	}
	raw, _ := json.Marshal(opts)
	return key + "#" + sha256HexStr(string(raw))[:32]
}

// Fields that identify the answer. Redaction leaves them alone.
var notRedacted = map[string]bool{
	"url": true, "finalUrl": true, "via": true, "artifactId": true, "artifactSet": true, "contentSha256": true,
	"markdownArtifactId": true, "extractorId": true, "contentSource": true, "contentType": true, "timing": true, "trace": true,
}

// redactScrape removes email addresses, phone, card and social security numbers from every content field.
func redactScrape(out map[string]any) {
	for k, v := range out {
		if !notRedacted[k] {
			out[k] = redactValue(v)
		}
	}
}

func redactValue(v any) any {
	switch x := v.(type) {
	case nil, bool, int, int64, float64:
		return v
	case string:
		return extract.RedactPIIMarkdownSafe(x)
	case []string:
		redacted := make([]string, len(x))
		for i, s := range x {
			redacted[i] = extract.RedactPIIMarkdownSafe(s)
		}
		return redacted
	case map[string]any:
		redacted := make(map[string]any, len(x))
		for k, item := range x {
			redacted[k] = redactValue(item)
		}
		return redacted
	case []any:
		redacted := make([]any, len(x))
		for i, item := range x {
			redacted[i] = redactValue(item)
		}
		return redacted
	}
	// Any other type is redacted in its JSON form. One that has none is dropped rather than returned unredacted.
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var plain any
	if json.Unmarshal(raw, &plain) != nil {
		return nil
	}
	return redactValue(plain)
}

// promptInjectionRefusal returns the 403 body when the page tries to give instructions to an AI reader.
func promptInjectionRefusal(out map[string]any, rawHTML string) map[string]any {
	parts := []string{strField(out["title"]), strField(out["description"]), strField(out["markdown"])}
	for _, k := range []string{"metadata", "records", "hydration", "schemaOrg", "attributes"} {
		if v := out[k]; v != nil {
			raw, _ := json.Marshal(v)
			parts = append(parts, string(raw))
		}
	}
	found := extract.DetectPromptInjection(strings.Join(parts, "\n\n"), rawHTML)
	if !found.Detected {
		return nil
	}
	return map[string]any{
		"ok": false, "url": out["url"], "finalUrl": out["finalUrl"], "via": out["via"],
		"error":    "SCRAPE_PROMPT_INJECTION_DETECTED",
		"message":  "Prompt injection guard blocked page content (" + strings.Join(found.Triggers, ", ") + ")",
		"triggers": found.Triggers,
	}
}
