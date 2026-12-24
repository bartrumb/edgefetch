package hub

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// scrapePipelineVersion must equal SCRAPE_PIPELINE_VERSION in hub/src/storage.ts
// (TestPipelineVersionIsTheHubs).
const scrapePipelineVersion = 52

var reWord = regexp.MustCompile(`[\p{L}\p{N}_'-]+`)

func countWords(s string) int { return len(reWord.FindAllStringIndex(s, -1)) }

type scrapeEnvelopeInput struct {
	URL, FinalURL, Via         string
	Status                     int
	Title, Description         string
	Markdown, Text             string
	RawBody, ContentType       string
	Favicon, Language          string
	CanonicalURL               string
	ContentSource, RenderedVia string
	Rendered, IncludeHTML      bool
	InteractNavigated          bool
	Author, SiteName           string
	PublishedTime              string
	ModifiedTime, ValidThrough string
	AlternateURL               string // where the content was read, when that was not the page
	SourceUsed, SourceURL      string
	OriginSHA256               string
	CompanionSHA256            string
	OriginContentType          string
	ETag, LastModified         string
	CacheControl               string
	UpstreamCacheStatus        string
	Age                        string
	OriginETag                 string
	OriginLastModified         string
	Links                      []string
	Images                     []extract.ImageInfo
}

type scrapeFreshness struct {
	etag                string
	lastModified        string
	cacheControl        string
	upstreamCacheStatus string
	age                 string
}

func freshnessFromHeaders(etag, lastModified string, headers map[string]string) scrapeFreshness {
	hdrs := lowerHeadersMap(headers)
	return scrapeFreshness{
		etag:         extract.SanitizeScrapedMetadataField(firstNonEmpty(etag, hdrs["etag"]), 256),
		lastModified: extract.SanitizeScrapedMetadataField(firstNonEmpty(lastModified, hdrs["last-modified"]), 256),
		cacheControl: extract.SanitizeScrapedMetadataField(hdrs["cache-control"], 256),
		upstreamCacheStatus: extract.SanitizeScrapedMetadataField(firstNonEmpty(
			hdrs["cf-cache-status"],
			hdrs["x-vercel-cache"],
			hdrs["x-nextjs-cache"],
			hdrs["x-fastly-cache-status"],
			hdrs["x-cache"],
			hdrs["x-cache-status"],
		), 256),
		age: extract.SanitizeScrapedMetadataField(hdrs["age"], 64),
	}
}

func applyFreshnessMeta(meta map[string]any, f scrapeFreshness) {
	for name, val := range map[string]string{
		"etag":                f.etag,
		"lastModified":        f.lastModified,
		"cacheControl":        f.cacheControl,
		"upstreamCacheStatus": f.upstreamCacheStatus,
		"age":                 f.age,
	} {
		if val != "" {
			meta[name] = val
		}
	}
}

// scrapeEnvelope builds a successful scrape answer with every content field. projectScrapeFormats later keeps only
// the formats the caller asked for, so the cached copy can answer any later request.
func (h *RouteHandler) scrapeEnvelope(in scrapeEnvelopeInput) map[string]any {
	ct := in.ContentType
	if strings.Contains(strings.ToLower(ct), "application/pdf") {
		ct = "application/pdf"
	}
	in.Title = extract.SanitizeScrapedMetadataField(in.Title, maxTitleChars)
	in.Description = extract.SanitizeScrapedMetadataField(in.Description, maxDescriptionChars)
	meta := map[string]any{}
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion,
		"url": in.URL, "finalUrl": in.FinalURL, "status": in.Status, "via": in.Via,
		"rendered": in.Rendered || in.RenderedVia != "", "metadata": meta,
		"markdown": in.Markdown, "text": in.Text, "links": nonNilStrings(in.Links), "images": in.Images,
	}
	if in.Status > 0 {
		out["originStatus"] = in.Status
	}
	if cleanETag := extract.SanitizeScrapedMetadataField(in.ETag, 256); cleanETag != "" {
		out["etag"] = cleanETag
	}
	if in.Title != "" {
		out["title"] = in.Title
		meta["title"] = in.Title
	}
	if in.Description != "" {
		meta["description"] = in.Description
	}
	for name, text := range map[string]string{
		"author": extract.SanitizeScrapedMetadataField(in.Author, 256), "siteName": extract.SanitizeScrapedMetadataField(in.SiteName, 256),
		"publishedTime": extract.SanitizeScrapedTimestampField(in.PublishedTime, 128), "modifiedTime": extract.SanitizeScrapedTimestampField(in.ModifiedTime, 128),
		"alternateMarkdownUrl": in.AlternateURL,
		"originContentType":    extract.SanitizeScrapedMetadataField(in.OriginContentType, 128),
		"etag":                 extract.SanitizeScrapedMetadataField(in.ETag, 256),
		"lastModified":         extract.SanitizeScrapedMetadataField(in.LastModified, 256),
		"cacheControl":         extract.SanitizeScrapedMetadataField(in.CacheControl, 256),
		"upstreamCacheStatus":  extract.SanitizeScrapedMetadataField(in.UpstreamCacheStatus, 256),
		"age":                  extract.SanitizeScrapedMetadataField(in.Age, 64),
		"originEtag":           extract.SanitizeScrapedMetadataField(in.OriginETag, 256),
		"originLastModified":   extract.SanitizeScrapedMetadataField(in.OriginLastModified, 256),
	} {
		if text != "" {
			meta[name] = text
		}
	}
	if in.SourceUsed != "" {
		out["sourceUsed"] = in.SourceUsed
	}
	if in.SourceURL != "" {
		out["sourceUrl"] = in.SourceURL
	}
	if in.OriginSHA256 != "" {
		out["originSha256"] = in.OriginSHA256
	}
	if in.CompanionSHA256 != "" {
		out["companionSha256"] = in.CompanionSHA256
	}
	if !in.InteractNavigated {
		addRedirect(out, in.URL, in.FinalURL)
	}
	state := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status: in.Status, URL: in.URL, FinalURL: in.FinalURL, Title: in.Title, Markdown: in.Markdown,
		RawHTML: rawBodyForContentState(in.RawBody, in.ContentType), Rendered: in.Rendered || in.RenderedVia != "",
		ValidThrough: in.ValidThrough, NowMs: h.now().UnixMilli(),
	})
	out["contentState"] = state.State
	if state.Reason != "" {
		out["contentStateReason"] = state.Reason
	}
	if in.RenderedVia != "" {
		out["renderedVia"] = in.RenderedVia
	}
	if strings.TrimSpace(in.Markdown) != "" {
		wc := countWords(in.Markdown)
		out["wordCount"] = wc
		meta["wordCount"] = wc
	}
	if in.Language != "" {
		meta["language"] = in.Language
	}
	favicon := in.Favicon
	if favicon == "" {
		if fu, err := url.Parse(in.FinalURL); err == nil && fu.Scheme != "" && fu.Host != "" {
			favicon = fu.Scheme + "://" + fu.Host + "/favicon.ico"
		}
	}
	if favicon != "" {
		out["favicon"] = favicon
		meta["favicon"] = favicon
	}
	if in.CanonicalURL != "" {
		// A canonical URL is shown only once it passes the same checks as a target URL. Like the hub, metadata keeps the
		// page's own value when it does not.
		meta["canonicalUrl"] = in.CanonicalURL
		if reason, _ := validateTargetURL(in.CanonicalURL, h.allowURL); reason == "" {
			if cu, err := url.Parse(in.CanonicalURL); err == nil {
				safe := cu.String()
				meta["canonicalUrl"] = safe
				if safe != in.FinalURL {
					out["canonicalUrl"] = safe
				}
				if fu, err := url.Parse(in.FinalURL); err == nil {
					strip := func(h string) string { return strings.TrimPrefix(strings.ToLower(h), "www.") }
					if strip(cu.Hostname()) != "" && strip(fu.Hostname()) != "" && strip(cu.Hostname()) != strip(fu.Hostname()) {
						out["crossOriginCanonical"] = true
						meta["crossOriginCanonical"] = true
					}
				}
			}
		}
	}
	if in.ContentSource != "" {
		out["contentSource"] = in.ContentSource
		meta["contentSource"] = in.ContentSource
	}
	if ct != "" {
		out["contentType"] = ct
		meta["contentType"] = ct
	}
	if in.IncludeHTML {
		out["rawHtml"] = in.RawBody
		out["html"] = in.RawBody
	}
	return out
}

// rawBodyForContentState is the part of the body the content-state classifier reads: the HTML of an HTML page, or
// the head of a JSON or XML body.
func rawBodyForContentState(raw, contentType string) string {
	body := strings.TrimLeft(raw, string(rune(0xFEFF)))
	ct := strings.ToLower(contentType)
	if docformat.LooksLikeHTML(raw, contentType) {
		return body
	}
	if body == "" || strings.Contains(ct, "application/pdf") || strings.Contains(ct, "markdown") {
		return ""
	}
	trimmed := strings.TrimLeft(body, " \t\r\n")
	if strings.Contains(ct, "json") || strings.Contains(ct, "xml") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") ||
		strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "])}while(1);") || strings.HasPrefix(trimmed, ")]}'") {
		if len(trimmed) > 65536 {
			trimmed = truncateUTF8(trimmed, 65536)
		}
		return trimmed
	}
	return ""
}

// A "<" that a browser could read as the start of a tag, or of an address that runs code.
var reOpensMarkup = regexp.MustCompile(`(?i)<([a-z!/?]|[ \t]*(?:javascript|vbscript|data|file|blob):)`)

// plainText makes the text format of a page from its Markdown: entities are decoded, so that "5 < 10" reads as such,
// and whatever that turns back into a tag or an unsafe link is escaped again.
func plainText(md string) string {
	decoded := extract.StripInvisibleSmugglingChars(extract.DecodeHTMLEntities(md))
	return reOpensMarkup.ReplaceAllString(extract.NeutralizeAllUnsafeMarkdownLinks(decoded), "&lt;$1")
}

// projectScrapeFormats keeps only the content the caller asked for: markdown, text, links, images, branding, html and
// rawHtml each require their own format. When both html and rawHtml are asked for and are byte-identical, rawHtml is
// omitted and rawHtmlSameAsHtml is set to avoid serializing the same payload twice.
func projectScrapeFormats(out map[string]any, formats []string) {
	if ok, _ := out["ok"].(bool); !ok {
		return
	}
	want := map[string]bool{}
	for _, f := range formats {
		want[f] = true
	}
	for _, k := range []string{"markdown", "text", "links", "images", "branding"} {
		if !want[k] {
			delete(out, k)
		}
	}
	if text, ok := out["text"].(string); ok {
		out["text"] = plainText(text)
	}
	if !want["html"] {
		delete(out, "html")
		delete(out, "htmlArtifactId")
		delete(out, "htmlTotalChars")
	}
	if !want["rawHtml"] {
		delete(out, "rawHtml")
		delete(out, "rawHtmlArtifactId")
		delete(out, "rawHtmlTotalChars")
	}
	if want["html"] && want["rawHtml"] {
		hStr, okH := out["html"].(string)
		rStr, okR := out["rawHtml"].(string)
		if okH && okR && hStr != "" && hStr == rStr {
			delete(out, "rawHtml")
			delete(out, "rawHtmlArtifactId")
			delete(out, "rawHtmlTotalChars")
			out["rawHtmlSameAsHtml"] = true
		}
	}
}
