package hub

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	maxSummaryInputRunes = 32_768

	notJSONWarning      = `formats ["json"] applies to JSON responses only; this response is not JSON. Use { type: "json", schema } to extract JSON from a page.`
	unfilteredWarning   = "jsonFilter applies to JSON record arrays only; returned the JSON body unfiltered."
	unmatchedJSONFields = "Keyless heuristic schema extraction could not match [%s] from page structure; use the 'agent' tool (BYO-LLM) or configure an LLM provider for semantic JSON-Schema extraction."
)

// pageContent is the whole page, before a query or maxChars cuts it, that the derived formats are made from.
type pageContent struct {
	rawBody string
	doc     extract.ExtractedDocumentFull
	// liveRecords: the records are newer than the page, such as a store API's reply.
	liveRecords bool
	// jsonObject is the body of a JSON response that is one object.
	jsonObject map[string]any
}

// addDerivedFormats adds the formats product, json (with a schema) and summary. They are made without a language model.
func addDerivedFormats(out map[string]any, page pageContent, opts scrapeOptions) {
	doc := page.doc
	if opts.wants("product") {
		product := extract.ProductFromPageAndRecord(page.rawBody, doc.Records, extract.ProductRecordContext{
			FinalURL: strField(out["finalUrl"]), Title: doc.Title, Description: doc.Description, PreferRecordAvailability: page.liveRecords,
		})
		if product != nil {
			out["product"] = extract.EncodeRecordURLs(product)
		}
	}
	if opts.json != nil {
		doc.PreferRecordAvailability = page.liveRecords
		found, _, unfilled := extract.ExtractStructuredJSONFromPageWithDiagnostics(page.rawBody, doc, opts.json.Schema, opts.json.Prompt)
		found, unfilled = takeJSONFields(found, unfilled, page.jsonObject, opts.json.Schema)
		out["json"], out["jsonExtractionMode"] = extract.EncodeRecordURLs(found), "heuristic"
		if len(unfilled) > 0 {
			addScrapeWarnings(out, fmt.Sprintf(unmatchedJSONFields, strings.Join(unfilled, ", ")))
		}
	}
	if opts.wants("summary") {
		out["summary"] = agentloop.BuildDeterministicSummary(firstRunes(doc.Markdown, maxSummaryInputRunes), doc.Title)
	}
}

// takeJSONFields copies the fields the schema names, or every field without a schema, from a JSON response.
func takeJSONFields(found map[string]any, unfilled []string, body, schema map[string]any) (map[string]any, []string) {
	if body == nil {
		return found, unfilled
	}
	if found == nil {
		found = map[string]any{}
	}
	names, ok := schema["properties"].(map[string]any)
	if !ok {
		names = body
	}
	for name := range names {
		if v, has := body[name]; has {
			found[name] = v
		}
	}
	var left []string
	for _, name := range unfilled {
		if _, has := body[name]; !has {
			left = append(left, name)
		}
	}
	return found, left
}

// addJSONText answers the format "json": the JSON body itself, with only the matching records when there is a filter.
func addJSONText(out map[string]any, rawBody, contentType string, isJSON bool, opts scrapeOptions) {
	var res *jobs.JSONRecordsRawResult
	if rawBody != "" && (isJSON || strings.Contains(strings.ToLower(contentType), "json")) {
		res = jobs.FilterJSONRecordsRaw(rawBody, opts.jsonFilter)
	}
	if res == nil {
		addScrapeWarnings(out, notJSONWarning)
		return
	}
	if opts.jsonFilter != "" && !res.FilterApplied {
		addScrapeWarnings(out, unfilteredWarning)
	}
	delete(out, "chunks")
	delete(out, "recordCount")
	delete(out, "totalRecords")
	out["jsonText"] = res.JSON
	if res.TotalRecords > 0 {
		out["recordCount"], out["totalRecords"] = res.MatchedRecords, res.TotalRecords
	}
}

// addSourceCut tells the caller that only the start of a page was read.
func addSourceCut(out map[string]any, size int) {
	out["sourceTruncated"] = true
	addScrapeWarnings(out, fmt.Sprintf("The page has %.1f MiB, and only its first 2 MiB were read. The format rawBase64 returns larger pages whole.", float64(size)/(1<<20)))
}

// addRawBase64 answers the format "rawBase64".
func addRawBase64(out map[string]any, res crawl.Result, relayed bool) {
	if raw := replyRawBase64(res, relayed); raw != "" {
		out["rawBase64"] = raw
	} else if res.BodyBase64Omitted || res.BodyOmitted || res.BodyBase64 != "" || res.Body != "" {
		addScrapeWarnings(out, rawBase64NotReturned)
	}
}

func addScreenshot(out map[string]any, res crawl.Result) {
	if res.ScreenshotBase64 != "" {
		out["screenshotBase64"] = res.ScreenshotBase64
		out["screenshot"] = "data:image/png;base64," + res.ScreenshotBase64
	}
}

// readDataDocument formats a body that is not HTML: JSON, a feed, a table and so on. It returns nil for any other.
func readDataDocument(rawBody, contentType, finalURL string, opts scrapeOptions) *docformat.Doc {
	if docformat.LooksLikeHTML(rawBody, contentType) {
		return nil
	}
	return docformat.Render(docformat.Input{
		Body: rawBody, ContentType: contentType, URL: finalURL, ChunkRecords: true, JSONFilter: opts.jsonFilter,
	})
}

// jsonObjectOf returns the fields of a JSON document that is one object.
func jsonObjectOf(doc *docformat.Doc, rawBody string) map[string]any {
	if doc == nil || doc.Kind != docformat.KindJSON {
		return nil
	}
	trimmed := strings.TrimPrefix(rawBody, "\ufeff")
	if len(trimmed) > jobs.MaxChunkJSONBytes {
		return nil
	}
	var obj map[string]any
	_ = json.Unmarshal([]byte(trimmed), &obj)
	return obj
}

// detectedSite names the software a page was made with, and the adapter that read it. It is nil when nothing is known.
func detectedSite(p extract.DetectSiteFrameworkParams, adapterID string, always bool) map[string]any {
	stack := extract.DetectSiteFramework(p)
	if !always && adapterID == "" && stack.Platform == "" && stack.Framework == "" && len(stack.Generators) == 0 && len(stack.ContentFlags) == 0 {
		return nil
	}
	raw, _ := json.Marshal(stack)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if adapterID != "" {
		out["adapter"] = adapterID
	}
	return out
}

// scrapeTitle is the title of a scrape answer. An adapter's answer has it in the metadata only.
func scrapeTitle(out map[string]any) string {
	meta, _ := out["metadata"].(map[string]any)
	return firstNonEmpty(strField(out["title"]), strField(meta["title"]))
}

func firstRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// reFontKeyword matches CSS words that stand where a font name can.
var reFontKeyword = regexp.MustCompile(`(?i)^(?:var\s*\(.*|sans-serif|serif|monospace|cursive|fantasy|inherit|initial|unset|revert|system-ui|ui-sans-serif|ui-serif|ui-monospace|-apple-system|blinkmacsystemfont)$`)

// withNamedFonts keeps only the names of real fonts in a branding profile, each one once.
func withNamedFonts(b extract.BrandingProfile) extract.BrandingProfile {
	var fonts []string
	for _, f := range b.Fonts {
		f = strings.TrimSpace(f)
		f = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(f, `"`), "'"), `"`), "'")
		if f != "" && !reFontKeyword.MatchString(f) && !slices.Contains(fonts, f) {
			fonts = append(fonts, f)
		}
	}
	b.Fonts = fonts
	return b
}
