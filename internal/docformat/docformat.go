// Package docformat turns a fetched non-HTML document into Markdown by choosing the right formatter for it: vCard,
// iCalendar, RSS/Atom, JSON (record arrays, Jupyter notebooks, OpenAPI specs, generic documents), CSV/TSV, Git
// patches and source files.
//
// The formatters live in internal/extract; this package owns the choice between them, so every caller picks the
// same formatter for the same body. The order and the checks follow the Cloudflare hub's scrape path
// (hub/src/scrape.ts), which the hub parity test (cmd/edgefetch/hub_parity_test.go) holds the node to until the
// hub stops processing pages (docs/HUB-NODE-PROCESSING-PLAN.md).
package docformat

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// Kinds of document Render recognizes.
const (
	KindVCard       = "vcard"
	KindICalendar   = "icalendar"
	KindFeed        = "feed"
	KindJSONRecords = "json-records"
	KindJSON        = "json"
	KindCSV         = "csv"
	KindPatch       = "patch"
	KindSource      = "source"
)

// Input is one fetched document. Body must not be HTML; callers send HTML to the HTML extractor instead.
type Input struct {
	Body        string
	ContentType string
	URL         string
	// ChunkRecords splits a JSON array of records into one chunk per record (filtered by JSONFilter), as the scrape
	// and extract paths do. Without it, record arrays get the generic JSON formatter.
	ChunkRecords bool
	JSONFilter   string
}

// Doc is a formatted document.
type Doc struct {
	Kind        string
	Title       string
	Description string
	Markdown    string
	// Links are the item links of a feed.
	Links []string
	// Records is set for KindJSONRecords.
	Records *jobs.ChunkedJSONRecordsResult
}

const (
	// Larger JSON bodies are not parsed whole; OpenAPI specs and notebooks among them are recognized by sniffing.
	maxJSONParseBytes = 2 << 20
	jsonSniffBytes    = 64 << 10
)

var (
	reVCard           = regexp.MustCompile(`(?im)^BEGIN:VCARD\b`)
	reVCalendar       = regexp.MustCompile(`(?im)^BEGIN:VCALENDAR\b`)
	reMarkupStart     = regexp.MustCompile(`^\x{feff}?\s*<`)
	reJSONURL         = regexp.MustCompile(`(?i)\.(?:json|ipynb)(?:$|[?#])`)
	reIpynbURL        = regexp.MustCompile(`(?i)\.ipynb(?:$|[?#])`)
	reCSVURL          = regexp.MustCompile(`(?i)\.csv(?:$|[?#])`)
	reTSVURL          = regexp.MustCompile(`(?i)\.tsv(?:$|[?#])`)
	rePatchURL        = regexp.MustCompile(`(?i)\.(?:patch|diff)(?:$|[?#])`)
	reOpenAPIHead     = regexp.MustCompile(`^\{\s*"(?:openapi|swagger)"\s*:\s*"`)
	reOpenAPIKey      = regexp.MustCompile(`[{,]\s*"(?:openapi|swagger)"\s*:\s*"\d`)
	reNotebookKey     = regexp.MustCompile(`[{,]\s*"nbformat"\s*:\s*\d`)
	reNotebookCells   = regexp.MustCompile(`"cells"\s*:\s*\[`)
	reFormatPatchFrom = regexp.MustCompile(`(?m)^From [0-9a-f]{40} `)
	reSubjectLine     = regexp.MustCompile(`(?m)^Subject:`)
	reDiffGitAnywhere = regexp.MustCompile(`\ndiff --git `)
	reDiffGitLine     = regexp.MustCompile(`(?m)^diff --git a/`)
	reUnifiedOld      = regexp.MustCompile(`(?m)^---\s+\S+`)
	reUnifiedNew      = regexp.MustCompile(`(?m)^\+\+\+\s+\S+`)
	reUnifiedHunk     = regexp.MustCompile(`(?m)^@@\s+-`)
)

// reHTMLBody matches an HTML document: a doctype or <html> at the start, or a <head>, <body>, <main> or <article>
// tag anywhere.
var reHTMLBody = regexp.MustCompile(`(?i)^\s*<!doctype\s+html|^\s*<html|<(?:head|body|main|article)\b`)

// LooksLikeHTML reports whether a body goes to the HTML extractor rather than to Render.
func LooksLikeHTML(body, contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "html") || reHTMLBody.MatchString(body)
}

// Render picks a formatter for in.Body and returns the formatted document, or nil when none applies (the caller
// then treats the body as Markdown or plain text). The first match wins, in this order: vCard, iCalendar, feed,
// JSON records, JSON, CSV/TSV, Git patch, source code.
func Render(in Input) *Doc {
	body := in.Body
	if body == "" {
		return nil
	}
	ct := strings.ToLower(in.ContentType)

	if strings.Contains(ct, "vcard") || reVCard.MatchString(strings.TrimSpace(body)) {
		d := extract.FormatVCardToMarkdown(body)
		out := &Doc{Kind: KindVCard, Markdown: "# Contact Card (vCard)"}
		if d != nil {
			out.Title = d.Title
			if d.Markdown != "" {
				out.Markdown = d.Markdown
			}
		}
		return out
	}
	if reVCalendar.MatchString(prefix(body, 512)) {
		if d := extract.FormatICalendarToMarkdown(body); d != nil && d.Markdown != "" {
			return fromPayload(KindICalendar, d)
		}
	}
	if reMarkupStart.MatchString(body) {
		if d, links := extract.FormatFeedXMLToMarkdown(body, in.URL); d != nil && d.Markdown != "" {
			out := fromPayload(KindFeed, d)
			out.Links = links
			return out
		}
	}

	jsonDoc, structured := formatJSON(body, ct, in.URL)
	if in.ChunkRecords && !structured {
		if rec := jobs.ChunkJSONRecords(jobs.ChunkJSONRecordsParams{
			RawBody: body, ContentType: in.ContentType, URL: in.URL, JSONFilter: in.JSONFilter, HTMLToMD: jobs.DefaultHTMLToMD,
		}); rec != nil {
			return &Doc{Kind: KindJSONRecords, Title: rec.Title, Markdown: rec.Markdown, Records: rec}
		}
	}
	if jsonDoc != nil {
		return jsonDoc
	}
	if d := formatDelimited(body, ct, in.URL); d != nil {
		return d
	}
	if d := formatPatch(body, ct, in.URL); d != nil {
		return d
	}
	if in.URL != "" {
		if d := extract.FormatSourceCodeURLToMarkdown(body, in.URL, in.ContentType); d != nil && d.Markdown != "" {
			out := fromPayload(KindSource, d)
			if out.Title == "" {
				out.Title = "Source Code"
			}
			return out
		}
	}
	return nil
}

// formatJSON formats a JSON document. structured reports an OpenAPI spec or Jupyter notebook, which keep their own
// formatters and are never split into records.
func formatJSON(body, ct, pageURL string) (doc *Doc, structured bool) {
	if !strings.Contains(ct, "json") && !reJSONURL.MatchString(pageURL) {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(body, string(rune(0xFEFF))))
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	if len(trimmed) <= maxJSONParseBytes {
		if !json.Valid([]byte(trimmed)) {
			return nil, false
		}
		structured = hasTopLevelKey(trimmed, "openapi", "swagger", "nbformat")
	} else if kind := sniffStructuredJSON(trimmed, pageURL); kind != "" {
		structured = true
		var d *extract.FormattedPayloadDoc
		if kind == "ipynb" {
			d = extract.FormatJupyterNotebookToMarkdown(trimmed, pageURL)
		} else {
			d = extract.FormatOpenAPISpecToMarkdown(trimmed, pageURL)
		}
		if d != nil && d.Markdown != "" {
			out := fromPayload(KindJSON, d)
			if kind == "ipynb" && d.Title != "" && !strings.HasPrefix(d.Markdown, "# ") {
				out.Markdown = "# " + d.Title + "\n\n" + d.Markdown
			}
			return out, true
		}
	}
	if d := extract.TryParseJSONPayloadForScrape(trimmed, pageURL); d != nil && d.Markdown != "" {
		return fromPayload(KindJSON, d), structured
	}
	return nil, structured
}

// sniffStructuredJSON recognizes an OpenAPI spec or notebook too large to parse whole.
func sniffStructuredJSON(trimmed, pageURL string) string {
	if !strings.HasPrefix(trimmed, "{") {
		return ""
	}
	head := prefix(trimmed, jsonSniffBytes)
	if reOpenAPIHead.MatchString(head) || reOpenAPIKey.MatchString(head) {
		return "openapi"
	}
	tail := ""
	if len(trimmed) > jsonSniffBytes {
		tail = trimmed[len(trimmed)-jsonSniffBytes:]
	}
	if reNotebookKey.MatchString(head) || reNotebookKey.MatchString(tail) || (reIpynbURL.MatchString(pageURL) && reNotebookCells.MatchString(head)) {
		return "ipynb"
	}
	return ""
}

func hasTopLevelKey(trimmed string, keys ...string) bool {
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(trimmed), &obj) != nil {
		return false
	}
	for _, k := range keys {
		if _, ok := obj[k]; ok {
			return true
		}
	}
	return false
}

func formatDelimited(body, ct, pageURL string) *Doc {
	isTSV := strings.Contains(ct, "tab-separated-values") || strings.Contains(ct, "text/tsv") || reTSVURL.MatchString(pageURL)
	isCSV := strings.Contains(ct, "text/csv") || strings.Contains(ct, "application/csv") || reCSVURL.MatchString(pageURL)
	if !isTSV && !isCSV {
		return nil
	}
	sep := ","
	if isTSV {
		sep = "\t"
	}
	if d := extract.FormatDelimitedTableToMarkdown(body, sep, lastPathSegment(pageURL)); d != nil && d.Markdown != "" {
		return fromPayload(KindCSV, d)
	}
	return nil
}

func formatPatch(body, ct, pageURL string) *Doc {
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	head := prefix(normalized, 2048)
	isPatchCT := strings.Contains(ct, "x-patch") || strings.Contains(ct, "x-diff")
	isFormatPatch := reFormatPatchFrom.MatchString(head) && reSubjectLine.MatchString(head) && reDiffGitAnywhere.MatchString(normalized)
	isUnifiedDiff := reDiffGitLine.MatchString(head) || (reUnifiedOld.MatchString(head) && reUnifiedNew.MatchString(head) && reUnifiedHunk.MatchString(head))
	if !isPatchCT && !rePatchURL.MatchString(pageURL) && !isFormatPatch && !isUnifiedDiff {
		return nil
	}
	if d := extract.FormatGitPatchToMarkdown(body, pageURL); d != nil && d.Markdown != "" {
		return fromPayload(KindPatch, d)
	}
	return nil
}

func fromPayload(kind string, d *extract.FormattedPayloadDoc) *Doc {
	return &Doc{Kind: kind, Title: d.Title, Description: d.Description, Markdown: d.Markdown}
}

// prefix returns at most n bytes of s, cut back to a UTF-8 boundary.
func prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

func lastPathSegment(pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	segs := strings.Split(u.EscapedPath(), "/")
	for i := len(segs) - 1; i >= 0; i-- {
		if segs[i] != "" {
			if dec, err := url.PathUnescape(segs[i]); err == nil {
				return dec
			}
			return segs[i]
		}
	}
	return ""
}
