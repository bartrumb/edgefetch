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
	maxViewportPixels    = 1 << 14 // the node has its own, lower limit
	htmlPageAccept       = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"
	maxScrapeTags        = 25
	defaultScrapeSeconds = 45
	maxRawBodyBytes      = 16 << 20
	// maxRelayedRawBytes limits the base64 of a page for another hub, whose whole answer may have agent.MaxRelayResponseBytes.
	maxRelayedRawBytes = 13 << 20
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
	screenshot               screenshotOptions
	json                     *jsonFormat
	pdf                      pdfOptions
	waybackFallback          bool
	atsLiteBoard             bool
	pageKeyTwins             *bool // nil is the hub's own setting
}

// screenshotOptions are the fields of the format {type: "screenshot"}. Zero is the browser's default.
type screenshotOptions struct {
	FullPage               bool
	Quality, Width, Height int
}

// jsonFormat is the format {type: "json"}: fields to find on the page, named by a JSON schema.
type jsonFormat struct {
	Prompt string
	Schema map[string]any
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
	o.pdf = readPDFOptions(req.Parsers, req.OCR)
	if o.pdf.maxPages > 0 {
		o.maxPages = o.pdf.maxPages
	}
	o.waybackFallback = truthyJSON(req.WaybackFallback)
	o.atsLiteBoard = req.AtsLiteBoard == true
	if allow, ok := req.AllowPageKeyTwins.(bool); ok {
		o.pageKeyTwins = &allow
	}
	o.readFormats(req.Formats)
	return o
}

// readFormats reads the formats a caller asked for: names, and objects with options. Objects of an unknown type are
// ignored. Without any format the answer is Markdown.
func (o *scrapeOptions) readFormats(raw []any) {
	add := func(name string) {
		if !o.wants(name) {
			o.formats = append(o.formats, name)
		}
	}
	for _, f := range raw {
		if name, ok := f.(string); ok {
			add(name)
			continue
		}
		spec, _ := f.(map[string]any)
		switch spec["type"] {
		case "json":
			schema, _ := spec["schema"].(map[string]any)
			o.json = &jsonFormat{Prompt: strings.TrimSpace(strField(spec["prompt"])), Schema: schema}
		case "attributes":
			selectors, _ := spec["selectors"].([]any)
			for _, s := range selectors {
				if m, ok := s.(map[string]any); ok && len(o.attributes) < maxScrapeTags {
					o.attributes = append(o.attributes, extract.AttrSelectorSpec{Selector: strField(m["selector"]), Attribute: strField(m["attribute"])})
				}
			}
		case "screenshot":
			add("screenshot")
			viewport, _ := spec["viewport"].(map[string]any)
			o.screenshot = screenshotOptions{
				FullPage: boolField(spec["fullPage"]), Quality: jsonNumber(spec["quality"], 1, 100),
				Width: jsonNumber(viewport["width"], 0, maxViewportPixels), Height: jsonNumber(viewport["height"], 0, maxViewportPixels),
			}
		}
	}
	o.wantScreenshot = o.wants("screenshot")
	if len(o.formats) == 0 && o.json == nil && o.attributes == nil {
		o.formats = []string{"markdown"}
	}
}

// jsonNumber returns a JSON number rounded down and kept within low and high, or 0 for anything else.
func jsonNumber(v any, low, high int) int {
	n, ok := v.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return int(math.Min(float64(high), math.Max(float64(low), math.Floor(n))))
}

// truthyJSON reports whether JavaScript would take a JSON value as true.
func truthyJSON(v any) bool {
	return v != nil && v != false && v != "" && v != float64(0)
}

// pageKeyTwinsAllowed is the hub's own setting for adapters that use the key a site puts in its public pages.
func (h *RouteHandler) pageKeyTwinsAllowed() bool {
	v := strings.ToLower(strings.TrimSpace(h.getenv("EDGEFETCH_ALLOW_PAGE_KEY_TWINS")))
	return v != "false" && v != "0"
}

// extractPageRequest is the scrape that `extract` runs for each of its pages, with the page options of its own payload.
func extractPageRequest(payload map[string]any) ScrapeRequest {
	opts := map[string]any{}
	for _, k := range []string{
		"jsonFilter", "renderMode", "blockTrackers", "maxAgeMs", "maxAge", "redactPii", "spaFallback", "noCache", "visibility", "headers", "ephemeral",
		"waybackFallback", "allowPageKeyTwins",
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
	return o.scoped() || o.attributes != nil || o.pdf.skip || o.wants("html", "rawHtml", "images", "branding", "screenshot", "llmsTxt")
}

// wantsHTMLBody reports that Markdown in place of the HTML page, sent by the site or found beside it, will not do.
func (req ScrapeRequest) wantsHTMLBody(o scrapeOptions) bool {
	return o.needsPage() || o.wants("links") || req.CheckPromptInjection || (req.PreferOriginMarkdown != nil && !*req.PreferOriginMarkdown)
}

// applyTo sets the options on the fetch a node runs.
func (o scrapeOptions) applyTo(call *crawl.FetchCall, req ScrapeRequest) {
	r := &call.Requests[0]
	r.Formats, r.OnlyMainContent, r.IncludeImages = o.nodeFormats(), crawl.Bool(o.onlyMain), req.IncludeImages
	r.PDFPageBreaks = o.pdf.pages || o.pdf.markers
	r.ScreenshotFullPage, r.ScreenshotQuality = o.screenshot.FullPage, o.screenshot.Quality
	r.ViewportWidth, r.ViewportHeight = o.screenshot.Width, o.screenshot.Height
	r.IncludeTags, r.ExcludeTags, r.JSONFilter = o.includeTags, o.excludeTags, o.jsonFilter
	r.RedactPII, r.BlockTrackers, r.MaxPages = req.RedactPII, req.BlockTrackers, o.maxPages
	r.WaitForMs, r.WaitSelector, r.AcceptLanguage = o.waitMs, o.waitSelector, o.acceptLanguage
	if len(o.headers) > 0 {
		r.Headers = o.headers
	}
	if req.wantsHTMLBody(o) {
		r.PreferLlmsMarkdown = crawl.Bool(false)
		if !o.pdf.skip && (o.needsPage() || req.PreferOriginMarkdown != nil) {
			r.Accept = htmlPageAccept
		}
	}
	if req.DiscoverLlmsTxt != nil {
		r.DiscoverLlms, call.Options.DiscoverLlms = req.DiscoverLlmsTxt, req.DiscoverLlmsTxt
	}
	if o.wants("llmsTxt") {
		r.DiscoverLlms, call.Options.DiscoverLlms = crawl.Bool(true), crawl.Bool(true)
	}
	if o.timeoutMs > 0 {
		call.Options.TimeoutMs = o.timeoutMs
		call.MaxSeconds = max(30, (o.timeoutMs+999)/1000+15)
	}
	// A large body is stored as it is, so it can be neither redacted nor checked.
	if req.RedactPII || req.CheckPromptInjection || req.Ephemeral || o.wantsRawBytes() {
		r.StoreLarge = false
	}
	if o.wantsRawBytes() {
		call.Options.MaxBytes, call.Options.MaxTotalBytes = maxRawBodyBytes, crawl.MaxMaxTotalBytes
	}
}

// wantsRawBytes reports whether the answer carries the body itself, in base64.
func (o scrapeOptions) wantsRawBytes() bool { return o.pdf.skip || o.wants("rawBase64") }

// nodeFormats are the formats the fetching node prepares. It returns the bytes for "base64", and then reads a PDF from
// memory. A PDF that is not to be read needs nothing else.
func (o scrapeOptions) nodeFormats() []string {
	if o.pdf.skip {
		return []string{"base64", "rawBase64"}
	}
	out := append([]string(nil), o.formats...)
	if o.wantsRawBytes() {
		out = append(out, "base64")
	}
	if len(out) == 0 {
		out = []string{"markdown"}
	}
	return out
}

// mayCache reports whether the answer can be kept for, or read from, the scrape cache.
func (req ScrapeRequest) mayCache(o scrapeOptions) bool {
	return len(o.headers) == 0 && !req.CheckPromptInjection && !req.Ephemeral && req.interactSpec == nil && len(req.Actions) == 0 &&
		!o.pdf.skip && o.pdf.ocr != ocrAlways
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
	add("json", o.json != nil, o.json)
	add("screenshot", o.screenshot != screenshotOptions{}, o.screenshot)
	add("pdfPages", o.pdf.pages, true)
	add("pdfPageMarkers", o.pdf.markers, true)
	add("ocr", o.pdf.ocr != ocrAuto, o.pdf.ocr)
	add("noPageKeyTwins", o.pageKeyTwins != nil && !*o.pageKeyTwins, true)
	add("atsLiteBoard", o.atsLiteBoard, true)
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
	"rawBase64": true, "screenshot": true, "screenshotBase64": true, "warnings": true, "pdfEngine": true, "ocr": true,
	"jsonExtractionMode": true, "detected": true, "nextCursor": true, "waybackSnapshotUrl": true, "waybackTimestamp": true,
}

// redactScrape removes email addresses, phone, card and social security numbers from every content field.
func redactScrape(out map[string]any) {
	for k, v := range out {
		if !notRedacted[k] {
			out[k] = redactValue(v)
		}
	}
	for _, k := range []string{"records", "structured", "product", "json", "jobPosting", "jobs"} {
		if v, ok := out[k]; ok {
			out[k] = extract.EncodeRecordURLs(v) // the mark that redaction leaves has brackets
		}
	}
}

// recountWords counts the words again once redaction has changed the text.
func recountWords(out map[string]any) {
	md := strField(out["markdown"])
	if _, counted := out["wordCount"]; !counted || md == "" {
		return
	}
	n := countWords(md)
	out["wordCount"] = n
	if meta, ok := out["metadata"].(map[string]any); ok {
		meta["wordCount"] = n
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
func promptInjectionRefusal(out map[string]any, src answerSource) map[string]any {
	parts := []string{strField(out["title"]), strField(out["description"]), strField(out["markdown"])}
	for _, k := range []string{"metadata", "records", "structured", "attributes", "product", "json", "jobPosting", "jobs"} {
		if v := out[k]; v != nil {
			raw, _ := json.Marshal(v)
			parts = append(parts, string(raw))
		}
	}
	found := extract.DetectPromptInjection(strings.Join(append(parts, src.hiddenText...), "\n\n"), src.rawBody)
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
