package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	wave2dLocalMaxRecords   = 25
	wave2dLocalMaxJSONBytes = 4 * 1024 * 1024
	wave2dLocalMaxCSVBytes  = 4 * 1024 * 1024
	wave2dLocalMaxHTMLBytes = 1024 * 1024
)

var (
	wave2dLocalRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|missing\s+key|invalid\s+(?:api\s+)?key|unauthorized|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+check|verify\s+you\s+are\s+human)(?:\b|$)`)
	wave2dLocalRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance|system\s+maintenance)`)
	wave2dLocalRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|402|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|402|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|402|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2dLocalRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|please\s+wait\.{0,3}|redirecting\.{0,3}|home|welcome|search|sign\s+in|log\s+in|event\s+details|business\s+profile|property\s+search|parcel\s+details)$`)
	wave2dLocalRxISODate       = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?$)`)
	wave2dLocalRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2dLocalRxPriceNum      = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave2dLocalRxCurrencyCode  = newLazyRegexp(`^[A-Za-z]{3}$`)
	wave2dLocalRxBBBRating     = newLazyRegexp(`(?i)\bBBB\s+Rating:\s*([A-F][+-]?|NR)(?:\s|$|[|,.;)])`)
	wave2dLocalRxBBBYears      = newLazyRegexp(`(?i)\bYears\s+in\s+Business:\s*(\d{1,3})\b`)
	wave2dLocalRxBBBStarted    = newLazyRegexp(`(?i)\bBusiness\s+Started:\s*([0-9]{1,2}/[0-9]{1,2}/[0-9]{4}|[0-9]{4}-[0-9]{2}-[0-9]{2}|[A-Za-z]+\s+\d{4})\b`)
	wave2dLocalRxDivSMaintOpen = newLazyRegexp(`(?i)<div\b[^>]*\bid\s*=\s*['"]?divSMaint['"]?([^>]*)>`)
)

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dLocalJSONMode reports whether mode is handled by Wave 2D Category U (Local & Events) JSON formatters (#183-187, #192).
func IsWave2dLocalJSONMode(mode string) bool {
	switch mode {
	case "yelp_fusion_json",
		"google_places_json",
		"foursquare_places_json",
		"eventbrite_json",
		"ticketmaster_json",
		"hud_user_json",
		"fhfa_hpi_json":
		return true
	default:
		return false
	}
}

// FormatWave2dLocalJSONDoc formats a Category U local/events/housing API JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dLocalJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dLocalJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dLocalMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "yelp_fusion_json":
		doc, handled = wave2dLocalFormatYelpFusionJSON(parsed, origURL)
	case "google_places_json":
		doc, handled = wave2dLocalFormatGooglePlacesJSON(parsed, origURL)
	case "foursquare_places_json":
		doc, handled = wave2dLocalFormatFoursquarePlacesJSON(parsed, origURL)
	case "eventbrite_json":
		doc, handled = wave2dLocalFormatEventbriteJSON(parsed, origURL)
	case "ticketmaster_json":
		doc, handled = wave2dLocalFormatTicketmasterJSON(parsed, origURL)
	case "hud_user_json":
		doc, handled = wave2dLocalFormatHUDUserJSON(parsed, origURL)
	case "fhfa_hpi_json":
		doc, handled = wave2dLocalFormatFHFAHPIJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dLocalFinalizeDoc(doc), true
}

// FormatWave2dLocalJSONMode formats a Category U JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dLocalJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dLocalJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dLocalTextMode reports whether mode is handled by Wave 2D Category U text/CSV formatters (#192).
func IsWave2dLocalTextMode(mode string) bool {
	return mode == "fhfa_hpi_csv"
}

// FormatWave2dLocalTextDoc formats a Category U text/CSV payload into a DeclarativeFormattedDoc.
func FormatWave2dLocalTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dLocalTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2dLocalMaxCSVBytes {
		return nil, false
	}
	doc, handled := wave2dLocalFormatFHFAHPICSV(rawBody, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dLocalFinalizeDoc(doc), true
}

// FormatWave2dLocalTextMode formats a Category U text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dLocalTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dLocalTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dLocalHTMLMode reports whether mode is handled by Wave 2D Category U HTML extractors (#186-189, #191-192).
func IsWave2dLocalHTMLMode(mode string) bool {
	switch mode {
	case "eventbrite_html",
		"ticketmaster_html",
		"meetup_luma_html",
		"bbb_html",
		"county_assessor_html",
		"hud_fhfa_html":
		return true
	default:
		return false
	}
}

// Wave2dLocalRunHTML executes a Category U post-fetch HTML extractor and returns DeclarativePostFetchResult.
func Wave2dLocalRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dLocalHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	rawHTML := ctx.rawHTML
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dLocalMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dLocalMaxHTMLBytes]
	}
	var isVision, isIasWorld, isQPublic bool
	if mode == "county_assessor_html" {
		isVision, isIasWorld, isQPublic = wave2dLocalDetectCountyAssessorPlatform(rawHTML, ctx.baseURL)
		if !isVision && !isIasWorld && !isQPublic {
			return nil
		}
	}
	if wave2dLocalHasNegativeShell(mode, rawHTML, ctx.baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dLocalDefaultExtractorID(mode)
	}

	var out *DeclarativePostFetchResult
	switch mode {
	case "eventbrite_html":
		out = wave2dLocalRunEventHTML(rawHTML, ctx.baseURL, extractorID, "eventbrite")
	case "ticketmaster_html":
		out = wave2dLocalRunEventHTML(rawHTML, ctx.baseURL, extractorID, "ticketmaster-discovery")
	case "meetup_luma_html":
		out = wave2dLocalRunMeetupLumaHTML(rawHTML, ctx.baseURL, extractorID)
	case "bbb_html":
		out = wave2dLocalRunBBBHTML(rawHTML, ctx.baseURL, extractorID)
	case "county_assessor_html":
		out = wave2dLocalRunCountyAssessorHTMLWithPlatforms(rawHTML, ctx.baseURL, extractorID, isVision, isIasWorld, isQPublic)
	case "hud_fhfa_html":
		out = wave2dLocalRunHUDFHFAHTML(rawHTML, ctx.baseURL, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return out
}

// RunWave2dLocalHTMLMode executes a Category U HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dLocalHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2dLocalHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	res := Wave2dLocalRunHTML(mode, ctx, wave2dLocalDefaultExtractorID(mode))
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave2dLocalDefaultExtractorID(mode string) string {
	switch mode {
	case "eventbrite_html":
		return "eventbrite"
	case "ticketmaster_html":
		return "ticketmaster-discovery"
	case "meetup_luma_html":
		return "meetup-luma"
	case "bbb_html":
		return "bbb"
	case "county_assessor_html":
		return "county-assessor"
	case "hud_fhfa_html":
		return "hud-fhfa"
	default:
		return ""
	}
}

// ── Shared Sanitizers & Validators ────────────────────────────────────────────────────────────────

func wave2dLocalIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dLocalBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dLocalPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dLocalFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dLocalMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave2dLocalSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave2dLocalParseFloat(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2dLocalNormalizeCurrency(raw any, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if wave2dLocalRxCurrencyCode.MatchString(s) {
		return s
	}
	return fallback
}

func wave2dLocalFormatPrice(raw any, defaultCurrency string) (string, string) {
	if f, ok := jsonValueToFloat(raw); ok {
		if f >= 0 && f <= 100_000_000 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'f', 2, 64), defaultCurrency
		}
		return "", ""
	}
	cleaned := strings.TrimSpace(jsonScalarToString(raw))
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	cur := defaultCurrency
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		cur = "USD"
	case strings.Contains(upper, "CAD"):
		cur = "CAD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		cur = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		cur = "GBP"
	case strings.Contains(upper, "AUD"):
		cur = "AUD"
	}
	m := wave2dLocalRxPriceNum.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return "", ""
	}
	numStr := strings.ReplaceAll(m[1], ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val < 0 || val > 100_000_000 || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), cur
}

func wave2dLocalNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2dLocalRxISODate.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if m := wave2dLocalRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dLocalIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave2dLocalRxNotFoundTitle.MatchString(t) ||
		wave2dLocalRxMaintTitle.MatchString(t) ||
		wave2dLocalRxErrorTitle.MatchString(t)
}

func wave2dLocalIsGenericTitle(title string) bool {
	return wave2dLocalRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave2dLocalIsNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") {
		return true
	}
	pathOnly := uLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/")
}

func wave2dLocalHasVisibleMaintenanceDiv(probe string) bool {
	m := wave2dLocalRxDivSMaintOpen.FindStringSubmatch(probe)
	if len(m) == 0 {
		return false
	}
	attrsLower := asciiLowerExtractString(m[1])
	return !strings.Contains(attrsLower, "display:none") && !strings.Contains(attrsLower, "display: none")
}

func wave2dLocalHasNegativeShell(mode, rawHTML, baseURL string) bool {
	if strings.TrimSpace(rawHTML) == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return true
	}
	if wave2dLocalIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-turnstile",
		"challenge-platform",
		"attention required! | cloudflare",
		"just a moment...",
		"errors.edgesuite.net",
		"<title>access denied</title>",
		"<title>access restricted</title>",
		"<h1>access denied</h1>",
		"you don't have permission to access",
		"geo.captcha-delivery.com",
		"px-captcha",
		"x-amzn-waf-action",
		"awswaf",
	} {
		if indexFoldASCIIExtract(probe, marker) >= 0 {
			return true
		}
	}
	if mode == "county_assessor_html" && indexFoldASCIIExtract(probe, "divsmaint") >= 0 && wave2dLocalHasVisibleMaintenanceDiv(probe) {
		return true
	}
	title := extractTitleLinearQuick(probe)
	if wave2dLocalIsNegativeTitle(title) {
		return true
	}
	if mode == "county_assessor_html" && indexFoldASCIIExtract(baseURL, "usesearch=no") >= 0 {
		hasData := indexFoldASCIIExtract(probe, "dataletdata") >= 0 || indexFoldASCIIExtract(probe, "maincontent_lbl") >= 0
		if !hasData {
			return true
		}
	}
	if len(rawHTML) < 4096 &&
		(indexFoldASCIIExtract(probe, `<div id="root"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="app"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="__next"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<app-root></app-root>`) >= 0) &&
		indexFoldASCIIExtract(probe, "<article") < 0 &&
		indexFoldASCIIExtract(probe, "<table") < 0 &&
		indexFoldASCIIExtract(probe, "<h1") < 0 &&
		indexFoldASCIIExtract(probe, "application/ld+json") < 0 &&
		indexFoldASCIIExtract(probe, "__next_data__") < 0 {
		return true
	}
	return false
}

func wave2dLocalIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, k := range []string{"error_code", "statusCode", "status_code", "code", "status"} {
		if ec, ok := wave2dLocalParseFloat(obj[k]); ok && ec >= 400 {
			return true
		}
	}
	if st := strings.ToUpper(wave2dLocalPlain(obj["status"], 48)); st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "INVALID_ARGUMENT" || st == "NOT_FOUND" || st == "ERROR" {
		return true
	}
	if title := wave2dLocalPlain(obj["title"], 200); wave2dLocalIsNegativeTitle(title) {
		return true
	}
	if msg := wave2dLocalPlain(obj["message"], 200); msg != "" && len(obj) <= 3 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") || strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") || strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "error") || strings.Contains(lm, "missing") {
			return true
		}
	}
	return false
}

func wave2dLocalAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave2dLocalFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		cleanLinks := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, lk := range doc.Links {
			if u := SanitizeSchemaHTTPSURL(lk, ""); u != "" && !seen[u] {
				seen[u] = true
				cleanLinks = append(cleanLinks, u)
			}
		}
		doc.Links = cleanLinks
	}
	if len(doc.Records) > wave2dLocalMaxRecords {
		total := len(doc.Records)
		if doc.Total != nil && *doc.Total > total {
			total = *doc.Total
		}
		doc.Records = doc.Records[:wave2dLocalMaxRecords]
		doc.Total = wave2dLocalIntPtr(total)
		doc.Returned = wave2dLocalIntPtr(len(doc.Records))
		doc.Truncated = wave2dLocalBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	return doc
}

func wave2dLocalHTMLToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(stdhtml.UnescapeString(clean), maxLen)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+clean+"</body></html>", FullExtractOptions{
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	txt := strings.TrimSpace(ext.Markdown)
	if txt == "" {
		txt = SanitizeSchemaPlainField(stdhtml.UnescapeString(stripTagsInlineLinear(clean)), maxLen)
	}
	if maxLen > 0 && len(txt) > maxLen {
		txt = sliceRunesMax(txt, maxLen)
	}
	return txt
}

func wave2dLocalFallbackTitle(rawTitle, rawURL string) string {
	t := SanitizeSchemaPlainField(rawTitle, 220)
	if t != "" && !wave2dLocalIsNegativeTitle(t) && !wave2dLocalIsGenericTitle(t) {
		return t
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	parts := splitNonEmptyEscapedSegments(u.EscapedPath())
	for i := len(parts) - 1; i >= 0; i-- {
		seg, decErr := url.PathUnescape(parts[i])
		if decErr != nil {
			seg = parts[i]
		}
		seg = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " "))
		if seg != "" && !wave2dLocalIsGenericTitle(seg) {
			return SanitizeSchemaPlainField(seg, 160)
		}
	}
	return SanitizeSchemaPlainField(u.Hostname(), 120)
}

// ── #183 Yelp Fusion API v3 JSON Formatter ────────────────────────────────────────────────────────

func wave2dLocalFormatYelpAddress(locObj map[string]any) (fullAddr, city, state, postal string) {
	if locObj == nil {
		return "", "", "", ""
	}
	city = wave2dLocalPlain(locObj["city"], 80)
	state = wave2dLocalPlain(locObj["state"], 40)
	postal = wave2dLocalPlain(locObj["zip_code"], 24)
	if da := wave2dLocalSlice(locObj["display_address"]); len(da) > 0 {
		var parts []string
		for _, el := range da {
			if p := wave2dLocalPlain(el, 120); p != "" {
				parts = append(parts, p)
			}
		}
		fullAddr = strings.Join(parts, ", ")
	}
	if fullAddr == "" {
		addr1 := wave2dLocalPlain(locObj["address1"], 120)
		var parts []string
		for _, p := range []string{addr1, city, state, postal} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		fullAddr = strings.Join(parts, ", ")
	}
	return fullAddr, city, state, postal
}

func wave2dLocalFormatYelpCategories(raw any) string {
	arr := wave2dLocalSlice(raw)
	if len(arr) == 0 {
		return ""
	}
	var cats []string
	for _, el := range arr {
		if m := wave2dLocalMap(el); m != nil {
			if t := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["title"], 64), wave2dLocalPlain(m["alias"], 64)); t != "" {
				cats = append(cats, t)
			}
		}
	}
	return strings.Join(cats, ", ")
}

func wave2dLocalYelpBusinessRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 96)
	name := wave2dLocalPlain(m["name"], 220)
	if name == "" || wave2dLocalIsNegativeTitle(name) || id == "" {
		return nil, nil, ""
	}
	alias := wave2dLocalPlain(m["alias"], 160)
	cats := wave2dLocalFormatYelpCategories(m["categories"])
	price := wave2dLocalPlain(m["price"], 16)
	phone := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["display_phone"], 48), wave2dLocalPlain(m["phone"], 48))
	bizURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	addr, city, state, postal := wave2dLocalFormatYelpAddress(wave2dLocalMap(m["location"]))

	rec := map[string]any{
		"source": "yelp-fusion",
		"id":     id,
		"name":   name,
	}
	if alias != "" {
		rec["alias"] = alias
	}
	if rating, okR := wave2dLocalParseFloat(m["rating"]); okR && rating >= 0 && rating <= 5 {
		rec["rating"] = rating
	}
	if rc, okRC := wave2dLocalParseFloat(m["review_count"]); okRC && rc >= 0 {
		rec["reviewCount"] = int(rc)
	}
	if price != "" {
		rec["price"] = price
	}
	if cats != "" {
		rec["categories"] = cats
	}
	if addr != "" {
		rec["address"] = addr
	}
	if city != "" {
		rec["city"] = city
	}
	if state != "" {
		rec["state"] = state
	}
	if postal != "" {
		rec["postalCode"] = postal
	}
	if phone != "" {
		rec["phone"] = phone
	}
	if closed, okC := m["is_closed"].(bool); okC {
		rec["isClosed"] = closed
	}
	if bizURL != "" {
		rec["url"] = bizURL
	}

	ratingCell := "-"
	if r, ok := rec["rating"].(float64); ok {
		ratingCell = strconv.FormatFloat(r, 'f', 1, 64)
	}
	reviewsCell := "-"
	if rc, ok := rec["reviewCount"].(int); ok {
		reviewsCell = strconv.Itoa(rc)
	}
	row := []string{
		name,
		ratingCell,
		reviewsCell,
		wave2dLocalFirstNonEmpty(price, "-"),
		wave2dLocalFirstNonEmpty(cats, "-"),
		wave2dLocalFirstNonEmpty(addr, city, "-"),
	}
	return rec, row, bizURL
}

func wave2dLocalFormatYelpFusionJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || wave2dLocalIsGenericJSONError(obj) {
		return nil, false
	}

	if businesses := wave2dLocalSlice(obj["businesses"]); businesses != nil {
		if len(businesses) == 0 {
			return nil, false
		}
		totalCount := len(businesses)
		if t, okT := wave2dLocalParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range businesses {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			bm := wave2dLocalMap(el)
			if bm == nil {
				continue
			}
			rec, row, u := wave2dLocalYelpBusinessRecord(bm, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("Yelp Fusion Businesses (%d of %d)", len(recs), totalCount)
		blocks := []string{
			"# " + title,
			formatDeclarativeGFMTable([]string{"Business", "Rating", "Reviews", "Price", "Categories", "Location"}, rows),
		}
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	if reviews := wave2dLocalSlice(obj["reviews"]); reviews != nil {
		if len(reviews) == 0 {
			return nil, false
		}
		totalCount := len(reviews)
		if t, okT := wave2dLocalParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range reviews {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			rm := wave2dLocalMap(el)
			if rm == nil {
				continue
			}
			id := wave2dLocalPlain(rm["id"], 64)
			text := wave2dLocalPlain(rm["text"], 600)
			if id == "" && text == "" {
				continue
			}
			userName := ""
			if uObj := wave2dLocalMap(rm["user"]); uObj != nil {
				userName = wave2dLocalPlain(uObj["name"], 120)
			}
			created := wave2dLocalNormalizeDate(jsonScalarToString(rm["time_created"]))
			revURL := SanitizeSchemaHTTPSURL(jsonScalarToString(rm["url"]), origURL)
			rec := map[string]any{"source": "yelp-fusion"}
			if id != "" {
				rec["id"] = id
			}
			if userName != "" {
				rec["author"] = userName
			}
			if rating, okR := wave2dLocalParseFloat(rm["rating"]); okR && rating >= 0 && rating <= 5 {
				rec["rating"] = rating
			}
			if created != "" {
				rec["createdAt"] = created
			}
			if text != "" {
				rec["text"] = text
			}
			if revURL != "" {
				rec["url"] = revURL
				wave2dLocalAddLink(&links, seen, revURL, origURL)
			}
			recs = append(recs, rec)
			rStr := "-"
			if r, ok := rec["rating"].(float64); ok {
				rStr = strconv.FormatFloat(r, 'f', 1, 64)
			}
			rows = append(rows, []string{
				wave2dLocalFirstNonEmpty(userName, "-"),
				rStr,
				wave2dLocalFirstNonEmpty(created, "-"),
				wave2dLocalFirstNonEmpty(text, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("Yelp Business Reviews (%d of %d)", len(recs), totalCount)
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Author", "Rating", "Created", "Excerpt"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, bizURL := wave2dLocalYelpBusinessRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	var bullets []string
	bullets = append(bullets, "- **Yelp ID**: `"+fmt.Sprint(rec["id"])+"`")
	if r, ok := rec["rating"].(float64); ok {
		rcStr := ""
		if rc, okRC := rec["reviewCount"].(int); okRC {
			rcStr = fmt.Sprintf(" (%d reviews)", rc)
		}
		bullets = append(bullets, fmt.Sprintf("- **Rating**: %.1f%s", r, rcStr))
	}
	if p, _ := rec["price"].(string); p != "" {
		bullets = append(bullets, "- **Price**: "+p)
	}
	if c, _ := rec["categories"].(string); c != "" {
		bullets = append(bullets, "- **Categories**: "+c)
	}
	if a, _ := rec["address"].(string); a != "" {
		bullets = append(bullets, "- **Address**: "+a)
	}
	if ph, _ := rec["phone"].(string); ph != "" {
		bullets = append(bullets, "- **Phone**: "+ph)
	}
	if closed, ok := rec["isClosed"].(bool); ok {
		status := "Open"
		if closed {
			status = "Closed"
		}
		bullets = append(bullets, "- **Status**: "+status)
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, bizURL, origURL)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true
}

// ── #184 Google Places API (New) JSON Formatter ───────────────────────────────────────────────────

func wave2dLocalGooglePlaceRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 120)
	if id == "" {
		rawName := wave2dLocalPlain(m["name"], 160)
		if strings.HasPrefix(rawName, "places/") {
			id = strings.TrimPrefix(rawName, "places/")
		}
	}
	displayName := ""
	if dn := wave2dLocalMap(m["displayName"]); dn != nil {
		displayName = wave2dLocalPlain(dn["text"], 220)
	}
	if displayName == "" {
		displayName = wave2dLocalPlain(m["formattedAddress"], 220)
	}
	if displayName == "" || wave2dLocalIsNegativeTitle(displayName) || (id == "" && m["formattedAddress"] == nil && m["rating"] == nil) {
		return nil, nil, ""
	}

	addr := wave2dLocalPlain(m["formattedAddress"], 260)
	primaryType := wave2dLocalPlain(m["primaryType"], 80)
	phone := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["nationalPhoneNumber"], 48), wave2dLocalPlain(m["internationalPhoneNumber"], 48))
	website := SanitizeSchemaHTTPSURL(jsonScalarToString(m["websiteUri"]), origURL)
	mapsURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["googleMapsUri"]), origURL)
	bizStatus := wave2dLocalPlain(m["businessStatus"], 48)
	priceLevel := wave2dLocalPlain(m["priceLevel"], 48)

	rec := map[string]any{
		"source": "google-places",
		"name":   displayName,
	}
	if id != "" {
		rec["id"] = id
	}
	if primaryType != "" {
		rec["primaryType"] = primaryType
	}
	if rating, okR := wave2dLocalParseFloat(m["rating"]); okR && rating >= 0 && rating <= 5 {
		rec["rating"] = rating
	}
	if rc, okRC := wave2dLocalParseFloat(m["userRatingCount"]); okRC && rc >= 0 {
		rec["userRatingCount"] = int(rc)
	}
	if addr != "" {
		rec["address"] = addr
	}
	if phone != "" {
		rec["phone"] = phone
	}
	if website != "" {
		rec["website"] = website
	}
	if mapsURL != "" {
		rec["googleMapsUri"] = mapsURL
	}
	if bizStatus != "" {
		rec["businessStatus"] = bizStatus
	}
	if priceLevel != "" {
		rec["priceLevel"] = priceLevel
	}

	ratingCell := "-"
	if r, ok := rec["rating"].(float64); ok {
		ratingCell = strconv.FormatFloat(r, 'f', 1, 64)
	}
	reviewsCell := "-"
	if rc, ok := rec["userRatingCount"].(int); ok {
		reviewsCell = strconv.Itoa(rc)
	}
	row := []string{
		displayName,
		wave2dLocalFirstNonEmpty(primaryType, "-"),
		ratingCell,
		reviewsCell,
		wave2dLocalFirstNonEmpty(addr, "-"),
		wave2dLocalFirstNonEmpty(website, mapsURL, "-"),
	}
	return rec, row, wave2dLocalFirstNonEmpty(website, mapsURL)
}

func wave2dLocalFormatGooglePlacesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || wave2dLocalIsGenericJSONError(obj) {
		return nil, false
	}

	if places := wave2dLocalSlice(obj["places"]); places != nil {
		if len(places) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range places {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			pm := wave2dLocalMap(el)
			if pm == nil {
				continue
			}
			rec, row, u := wave2dLocalGooglePlaceRecord(pm, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(places)
		trunc := total > len(recs)
		title := fmt.Sprintf("Google Places Search (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Type", "Rating", "Reviews", "Address", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, linkURL := wave2dLocalGooglePlaceRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	var bullets []string
	if id, _ := rec["id"].(string); id != "" {
		bullets = append(bullets, "- **Place ID**: `"+id+"`")
	}
	if pt, _ := rec["primaryType"].(string); pt != "" {
		bullets = append(bullets, "- **Type**: "+pt)
	}
	if r, ok := rec["rating"].(float64); ok {
		rcStr := ""
		if rc, okRC := rec["userRatingCount"].(int); okRC {
			rcStr = fmt.Sprintf(" (%d ratings)", rc)
		}
		bullets = append(bullets, fmt.Sprintf("- **Rating**: %.1f%s", r, rcStr))
	}
	if addr, _ := rec["address"].(string); addr != "" {
		bullets = append(bullets, "- **Address**: "+addr)
	}
	if ph, _ := rec["phone"].(string); ph != "" {
		bullets = append(bullets, "- **Phone**: "+ph)
	}
	if ws, _ := rec["website"].(string); ws != "" {
		bullets = append(bullets, "- **Website**: "+ws)
	}
	if st, _ := rec["businessStatus"].(string); st != "" {
		bullets = append(bullets, "- **Status**: "+st)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if hours := wave2dLocalMap(obj["regularOpeningHours"]); hours != nil {
		if wd := wave2dLocalSlice(hours["weekdayDescriptions"]); len(wd) > 0 {
			var hLines []string
			for _, d := range wd {
				if ds := wave2dLocalPlain(d, 120); ds != "" {
					hLines = append(hLines, "- "+escapeDeclMarkdownBlock(ds))
				}
			}
			if len(hLines) > 0 {
				blocks = append(blocks, "## Opening Hours\n\n"+strings.Join(hLines, "\n"))
			}
		}
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, linkURL, origURL)
	if gm, _ := rec["googleMapsUri"].(string); gm != "" {
		wave2dLocalAddLink(&links, seen, gm, origURL)
	}
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true
}

// ── #185 Foursquare Places API v3 JSON Formatter ──────────────────────────────────────────────────

func wave2dLocalFoursquarePlaceRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	fsqID := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["fsq_id"], 96), wave2dLocalPlain(m["fsq_place_id"], 96))
	name := wave2dLocalPlain(m["name"], 220)
	if name == "" || wave2dLocalIsNegativeTitle(name) || fsqID == "" {
		return nil, nil, ""
	}
	var cats []string
	for _, el := range wave2dLocalSlice(m["categories"]) {
		if cm := wave2dLocalMap(el); cm != nil {
			if cn := wave2dLocalPlain(cm["name"], 64); cn != "" {
				cats = append(cats, cn)
			}
		}
	}
	catStr := strings.Join(cats, ", ")
	addr := ""
	if loc := wave2dLocalMap(m["location"]); loc != nil {
		addr = wave2dLocalFirstNonEmpty(
			wave2dLocalPlain(loc["formatted_address"], 240),
			strings.Join([]string{
				wave2dLocalPlain(loc["address"], 120),
				wave2dLocalPlain(loc["locality"], 80),
				wave2dLocalPlain(loc["region"], 40),
			}, ", "),
		)
		addr = strings.Trim(addr, ", ")
	}
	website := SanitizeSchemaHTTPSURL(jsonScalarToString(m["website"]), origURL)
	tel := wave2dLocalPlain(m["tel"], 48)
	link := SanitizeSchemaHTTPSURL(jsonScalarToString(m["link"]), origURL)

	rec := map[string]any{
		"source": "foursquare-places",
		"fsqId":  fsqID,
		"name":   name,
	}
	if catStr != "" {
		rec["categories"] = catStr
	}
	if addr != "" {
		rec["address"] = addr
	}
	if dist, okD := wave2dLocalParseFloat(m["distance"]); okD && dist >= 0 {
		rec["distanceMeters"] = int(dist)
	}
	if rating, okR := wave2dLocalParseFloat(m["rating"]); okR && rating >= 0 && rating <= 10 {
		rec["rating"] = rating
	}
	if tel != "" {
		rec["phone"] = tel
	}
	if website != "" {
		rec["website"] = website
	}
	if link != "" {
		rec["url"] = link
	}

	ratingCell := "-"
	if r, ok := rec["rating"].(float64); ok {
		ratingCell = strconv.FormatFloat(r, 'f', 1, 64)
	}
	row := []string{
		name,
		wave2dLocalFirstNonEmpty(catStr, "-"),
		ratingCell,
		wave2dLocalFirstNonEmpty(addr, "-"),
		wave2dLocalFirstNonEmpty(website, link, "-"),
	}
	return rec, row, wave2dLocalFirstNonEmpty(website, link)
}

func wave2dLocalFormatFoursquarePlacesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr := wave2dLocalSlice(parsed); arr != nil {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, el := range arr {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			tm := wave2dLocalMap(el)
			if tm == nil {
				continue
			}
			id := wave2dLocalPlain(tm["id"], 64)
			text := wave2dLocalPlain(tm["text"], 500)
			if id == "" || text == "" {
				continue
			}
			created := wave2dLocalNormalizeDate(jsonScalarToString(tm["created_at"]))
			rec := map[string]any{
				"source": "foursquare-places",
				"id":     id,
				"text":   text,
			}
			if created != "" {
				rec["createdAt"] = created
			}
			recs = append(recs, rec)
			rows = append(rows, []string{id, wave2dLocalFirstNonEmpty(created, "-"), text})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		trunc := total > len(recs)
		title := fmt.Sprintf("Foursquare Place Tips (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Created", "Tip"}, rows),
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj := wave2dLocalMap(parsed)
	if obj == nil || wave2dLocalIsGenericJSONError(obj) {
		return nil, false
	}
	if results := wave2dLocalSlice(obj["results"]); results != nil {
		if len(results) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range results {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			pm := wave2dLocalMap(el)
			if pm == nil {
				continue
			}
			rec, row, u := wave2dLocalFoursquarePlaceRecord(pm, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(results)
		trunc := total > len(recs)
		title := fmt.Sprintf("Foursquare Places (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Categories", "Rating", "Address", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, u := wave2dLocalFoursquarePlaceRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	var bullets []string
	bullets = append(bullets, "- **FSQ ID**: `"+fmt.Sprint(rec["fsqId"])+"`")
	if c, _ := rec["categories"].(string); c != "" {
		bullets = append(bullets, "- **Categories**: "+c)
	}
	if r, ok := rec["rating"].(float64); ok {
		bullets = append(bullets, fmt.Sprintf("- **Rating**: %.1f", r))
	}
	if a, _ := rec["address"].(string); a != "" {
		bullets = append(bullets, "- **Address**: "+a)
	}
	if ph, _ := rec["phone"].(string); ph != "" {
		bullets = append(bullets, "- **Phone**: "+ph)
	}
	if ws, _ := rec["website"].(string); ws != "" {
		bullets = append(bullets, "- **Website**: "+ws)
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, u, origURL)
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true
}

// ── #186 Eventbrite API v3 JSON Formatter ─────────────────────────────────────────────────────────

func wave2dLocalEventbriteRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 64)
	name := ""
	if nm := wave2dLocalMap(m["name"]); nm != nil {
		name = wave2dLocalFirstNonEmpty(wave2dLocalPlain(nm["text"], 240), wave2dLocalHTMLToPlain(jsonScalarToString(nm["html"]), 240))
	} else {
		name = wave2dLocalPlain(m["name"], 240)
	}
	if name == "" || wave2dLocalIsNegativeTitle(name) || id == "" {
		return nil, nil, ""
	}
	startDate := ""
	if st := wave2dLocalMap(m["start"]); st != nil {
		startDate = wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(st["utc"]), jsonScalarToString(st["local"])))
	}
	endDate := ""
	if en := wave2dLocalMap(m["end"]); en != nil {
		endDate = wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(en["utc"]), jsonScalarToString(en["local"])))
	}
	desc := ""
	if dm := wave2dLocalMap(m["description"]); dm != nil {
		desc = wave2dLocalFirstNonEmpty(wave2dLocalPlain(dm["text"], 800), wave2dLocalHTMLToPlain(jsonScalarToString(dm["html"]), 800))
	}
	evURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	status := wave2dLocalPlain(m["status"], 40)
	venueName := ""
	if vm := wave2dLocalMap(m["venue"]); vm != nil {
		venueName = wave2dLocalPlain(vm["name"], 160)
	}
	orgName := ""
	if om := wave2dLocalMap(m["organizer"]); om != nil {
		orgName = wave2dLocalPlain(om["name"], 160)
	}

	rec := map[string]any{
		"source": "eventbrite",
		"id":     id,
		"name":   name,
	}
	if startDate != "" {
		rec["startDate"] = startDate
	}
	if endDate != "" {
		rec["endDate"] = endDate
	}
	if status != "" {
		rec["status"] = status
	}
	if online, okO := m["online_event"].(bool); okO {
		rec["onlineEvent"] = online
	}
	if isFree, okF := m["is_free"].(bool); okF {
		rec["isFree"] = isFree
	}
	if venueName != "" {
		rec["venue"] = venueName
	}
	if orgName != "" {
		rec["organizer"] = orgName
	}
	if evURL != "" {
		rec["url"] = evURL
	}
	if desc != "" {
		rec["description"] = desc
	}

	row := []string{
		name,
		wave2dLocalFirstNonEmpty(startDate, "-"),
		wave2dLocalFirstNonEmpty(venueName, "-"),
		wave2dLocalFirstNonEmpty(status, "-"),
		wave2dLocalFirstNonEmpty(evURL, "-"),
	}
	return rec, row, evURL
}

func wave2dLocalFormatEventbriteJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || wave2dLocalIsGenericJSONError(obj) {
		return nil, false
	}

	if events := wave2dLocalSlice(obj["events"]); events != nil {
		if len(events) == 0 {
			return nil, false
		}
		totalCount := len(events)
		if pg := wave2dLocalMap(obj["pagination"]); pg != nil {
			if tc, okTC := wave2dLocalParseFloat(pg["object_count"]); okTC && int(tc) > totalCount {
				totalCount = int(tc)
			}
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range events {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			em := wave2dLocalMap(el)
			if em == nil {
				continue
			}
			rec, row, u := wave2dLocalEventbriteRecord(em, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		trunc := totalCount > len(recs)
		title := fmt.Sprintf("Eventbrite Events (%d of %d)", len(recs), totalCount)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Event", "Start", "Venue", "Status", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, evURL := wave2dLocalEventbriteRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	desc, _ := rec["description"].(string)
	startDate, _ := rec["startDate"].(string)
	var bullets []string
	bullets = append(bullets, "- **Event ID**: `"+fmt.Sprint(rec["id"])+"`")
	if startDate != "" {
		bullets = append(bullets, "- **Start**: "+startDate)
	}
	if endDate, _ := rec["endDate"].(string); endDate != "" {
		bullets = append(bullets, "- **End**: "+endDate)
	}
	if v, _ := rec["venue"].(string); v != "" {
		bullets = append(bullets, "- **Venue**: "+v)
	}
	if o, _ := rec["organizer"].(string); o != "" {
		bullets = append(bullets, "- **Organizer**: "+o)
	}
	if st, _ := rec["status"].(string); st != "" {
		bullets = append(bullets, "- **Status**: "+st)
	}
	if isFree, ok := rec["isFree"].(bool); ok {
		if isFree {
			bullets = append(bullets, "- **Admission**: Free")
		} else {
			bullets = append(bullets, "- **Admission**: Paid")
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(name),
		strings.Join(bullets, "\n"),
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, evURL, origURL)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:         name,
		Description:   desc,
		PublishedTime: startDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dLocalIntPtr(1),
		Returned:      wave2dLocalIntPtr(1),
		Truncated:     wave2dLocalBoolPtr(false),
	}, true
}

// ── #187 Ticketmaster Discovery API v2 JSON Formatter ─────────────────────────────────────────────

func wave2dLocalTicketmasterEventRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 64)
	name := wave2dLocalPlain(m["name"], 240)
	if name == "" || wave2dLocalIsNegativeTitle(name) || id == "" {
		return nil, nil, ""
	}
	startDate := ""
	statusCode := ""
	if dates := wave2dLocalMap(m["dates"]); dates != nil {
		if start := wave2dLocalMap(dates["start"]); start != nil {
			startDate = wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(
				jsonScalarToString(start["dateTime"]),
				jsonScalarToString(start["localDate"]),
			))
		}
		if st := wave2dLocalMap(dates["status"]); st != nil {
			statusCode = wave2dLocalPlain(st["code"], 40)
		}
	}

	venueName := ""
	cityState := ""
	if emb := wave2dLocalMap(m["_embedded"]); emb != nil {
		if venues := wave2dLocalSlice(emb["venues"]); len(venues) > 0 {
			if vm := wave2dLocalMap(venues[0]); vm != nil {
				venueName = wave2dLocalPlain(vm["name"], 160)
				city := ""
				if cm := wave2dLocalMap(vm["city"]); cm != nil {
					city = wave2dLocalPlain(cm["name"], 80)
				}
				state := ""
				if sm := wave2dLocalMap(vm["state"]); sm != nil {
					state = wave2dLocalFirstNonEmpty(wave2dLocalPlain(sm["stateCode"], 20), wave2dLocalPlain(sm["name"], 40))
				}
				cityState = strings.Trim(strings.Join([]string{city, state}, ", "), ", ")
			}
		}
	}

	priceRangeStr := ""
	minPrice := ""
	maxPrice := ""
	cur := ""
	if prs := wave2dLocalSlice(m["priceRanges"]); len(prs) > 0 {
		if pr := wave2dLocalMap(prs[0]); pr != nil {
			cur = wave2dLocalNormalizeCurrency(pr["currency"], "USD")
			minPrice, _ = wave2dLocalFormatPrice(pr["min"], cur)
			maxPrice, _ = wave2dLocalFormatPrice(pr["max"], cur)
			if minPrice != "" && maxPrice != "" {
				priceRangeStr = minPrice + "-" + maxPrice + " " + cur
			} else if minPrice != "" {
				priceRangeStr = minPrice + " " + cur
			}
		}
	}

	evURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	rec := map[string]any{
		"source": "ticketmaster-discovery",
		"id":     id,
		"name":   name,
	}
	if startDate != "" {
		rec["startDate"] = startDate
	}
	if statusCode != "" {
		rec["status"] = statusCode
	}
	if venueName != "" {
		rec["venue"] = venueName
	}
	if cityState != "" {
		rec["location"] = cityState
	}
	if minPrice != "" {
		rec["minPrice"] = minPrice
		rec["currency"] = cur
	}
	if maxPrice != "" {
		rec["maxPrice"] = maxPrice
	}
	if evURL != "" {
		rec["url"] = evURL
	}

	locCell := wave2dLocalFirstNonEmpty(venueName, cityState, "-")
	if venueName != "" && cityState != "" {
		locCell = venueName + " (" + cityState + ")"
	}
	row := []string{
		name,
		wave2dLocalFirstNonEmpty(startDate, "-"),
		locCell,
		wave2dLocalFirstNonEmpty(priceRangeStr, "-"),
		wave2dLocalFirstNonEmpty(statusCode, "-"),
	}
	return rec, row, evURL
}

func wave2dLocalFormatTicketmasterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || wave2dLocalIsGenericJSONError(obj) {
		return nil, false
	}

	if emb := wave2dLocalMap(obj["_embedded"]); emb != nil {
		rawItems := wave2dLocalSlice(emb["events"])
		itemType := "Events"
		if len(rawItems) == 0 {
			rawItems = wave2dLocalSlice(emb["venues"])
			itemType = "Venues"
		}
		if len(rawItems) == 0 {
			rawItems = wave2dLocalSlice(emb["attractions"])
			itemType = "Attractions"
		}
		if len(rawItems) == 0 {
			return nil, false
		}
		totalCount := len(rawItems)
		if page := wave2dLocalMap(obj["page"]); page != nil {
			if te, okTE := wave2dLocalParseFloat(page["totalElements"]); okTE && int(te) > totalCount {
				totalCount = int(te)
			}
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range rawItems {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			em := wave2dLocalMap(el)
			if em == nil {
				continue
			}
			rec, row, u := wave2dLocalTicketmasterEventRecord(em, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		trunc := totalCount > len(recs)
		title := fmt.Sprintf("Ticketmaster %s (%d of %d)", itemType, len(recs), totalCount)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "Start", "Venue / Location", "Price Range", "Status"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, evURL := wave2dLocalTicketmasterEventRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	startDate, _ := rec["startDate"].(string)
	var bullets []string
	bullets = append(bullets, "- **Ticketmaster ID**: `"+fmt.Sprint(rec["id"])+"`")
	if startDate != "" {
		bullets = append(bullets, "- **Start**: "+startDate)
	}
	if v, _ := rec["venue"].(string); v != "" {
		bullets = append(bullets, "- **Venue**: "+v)
	}
	if loc, _ := rec["location"].(string); loc != "" {
		bullets = append(bullets, "- **Location**: "+loc)
	}
	if minP, _ := rec["minPrice"].(string); minP != "" {
		cur, _ := rec["currency"].(string)
		if maxP, _ := rec["maxPrice"].(string); maxP != "" {
			bullets = append(bullets, "- **Price Range**: "+minP+" - "+maxP+" "+cur)
		} else {
			bullets = append(bullets, "- **Price**: "+minP+" "+cur)
		}
	}
	if st, _ := rec["status"].(string); st != "" {
		bullets = append(bullets, "- **Status**: "+st)
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, evURL, origURL)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:         name,
		PublishedTime: startDate,
		Markdown:      "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dLocalIntPtr(1),
		Returned:      wave2dLocalIntPtr(1),
		Truncated:     wave2dLocalBoolPtr(false),
	}, true
}

// ── #192 HUD User & FHFA HPI JSON/CSV Formatters ──────────────────────────────────────────────────

func wave2dLocalFormatHUDUserJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr := wave2dLocalSlice(parsed); arr != nil {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, el := range arr {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			m := wave2dLocalMap(el)
			if m == nil {
				continue
			}
			stateName := wave2dLocalPlain(m["state_name"], 80)
			stateCode := wave2dLocalPlain(m["state_code"], 16)
			stateNum := wave2dLocalPlain(m["state_num"], 16)
			category := wave2dLocalPlain(m["category"], 64)
			if stateName == "" && stateCode == "" {
				continue
			}
			rec := map[string]any{"source": "hud-fhfa"}
			if stateCode != "" {
				rec["stateCode"] = stateCode
			}
			if stateName != "" {
				rec["stateName"] = stateName
			}
			if stateNum != "" {
				rec["stateNum"] = stateNum
			}
			if category != "" {
				rec["category"] = category
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dLocalFirstNonEmpty(stateCode, "-"),
				wave2dLocalFirstNonEmpty(stateName, "-"),
				wave2dLocalFirstNonEmpty(stateNum, "-"),
				wave2dLocalFirstNonEmpty(category, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		trunc := total > len(recs)
		title := fmt.Sprintf("HUD User States (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"State Code", "State Name", "State Num", "Category"}, rows),
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj := wave2dLocalMap(parsed)
	if obj == nil || wave2dLocalIsGenericJSONError(obj) {
		return nil, false
	}
	dataVal := obj["data"]
	if dataObj := wave2dLocalMap(dataVal); dataObj != nil {
		if bd := wave2dLocalSlice(dataObj["basicdata"]); len(bd) > 0 {
			return wave2dLocalFormatHUDFMRSeries(dataObj, bd, origURL)
		}
		return wave2dLocalFormatHUDSingleDataObj(dataObj, origURL)
	}
	if dataArr := wave2dLocalSlice(dataVal); len(dataArr) > 0 {
		return wave2dLocalFormatHUDFMRSeries(obj, dataArr, origURL)
	}
	if _, hasFMR := obj["Two-Bedroom"]; hasFMR {
		return wave2dLocalFormatHUDSingleDataObj(obj, origURL)
	}
	return nil, false
}

func wave2dLocalFormatHUDSingleDataObj(m map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	areaName := wave2dLocalFirstNonEmpty(
		wave2dLocalPlain(m["metro_name"], 180),
		wave2dLocalPlain(m["area_name"], 180),
		wave2dLocalPlain(m["county_name"], 180),
		wave2dLocalPlain(m["state_name"], 120),
	)
	if areaName == "" {
		return nil, false
	}
	year := wave2dLocalPlain(m["year"], 16)
	rec := map[string]any{
		"source": "hud-fhfa",
		"area":   areaName,
	}
	if year != "" {
		rec["year"] = year
	}
	var bullets []string
	if year != "" {
		bullets = append(bullets, "- **Year**: "+year)
	}
	for _, field := range []struct {
		keys  []string
		label string
		recK  string
	}{
		{[]string{"Efficiency", "fmr_0"}, "Efficiency", "efficiency"},
		{[]string{"One-Bedroom", "fmr_1"}, "1-Bedroom", "oneBedroom"},
		{[]string{"Two-Bedroom", "fmr_2"}, "2-Bedroom", "twoBedroom"},
		{[]string{"Three-Bedroom", "fmr_3"}, "3-Bedroom", "threeBedroom"},
		{[]string{"Four-Bedroom", "fmr_4"}, "4-Bedroom", "fourBedroom"},
	} {
		for _, k := range field.keys {
			if p, cur := wave2dLocalFormatPrice(m[k], "USD"); p != "" {
				rec[field.recK] = p
				bullets = append(bullets, "- **"+field.label+"**: "+p+" "+cur)
				break
			}
		}
	}
	if len(bullets) == 0 {
		return nil, false
	}
	title := "HUD Fair Market Rents — " + areaName
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true
}

func wave2dLocalFormatHUDFMRSeries(parent map[string]any, items []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	areaTitle := wave2dLocalFirstNonEmpty(
		wave2dLocalPlain(parent["metro_name"], 160),
		wave2dLocalPlain(parent["area_name"], 160),
		wave2dLocalPlain(parent["county_name"], 160),
		wave2dLocalPlain(parent["state_name"], 120),
	)
	var recs []map[string]any
	var rows [][]string
	for _, el := range items {
		if len(recs) >= wave2dLocalMaxRecords {
			break
		}
		m := wave2dLocalMap(el)
		if m == nil {
			continue
		}
		name := wave2dLocalFirstNonEmpty(
			wave2dLocalPlain(m["county_name"], 120),
			wave2dLocalPlain(m["town_name"], 120),
			wave2dLocalPlain(m["metro_name"], 120),
			wave2dLocalPlain(m["zip_code"], 32),
			areaTitle,
		)
		eff, _ := wave2dLocalFormatPrice(m["Efficiency"], "USD")
		one, _ := wave2dLocalFormatPrice(m["One-Bedroom"], "USD")
		two, _ := wave2dLocalFormatPrice(m["Two-Bedroom"], "USD")
		three, _ := wave2dLocalFormatPrice(m["Three-Bedroom"], "USD")
		four, _ := wave2dLocalFormatPrice(m["Four-Bedroom"], "USD")
		if name == "" && two == "" && one == "" {
			continue
		}
		rec := map[string]any{
			"source": "hud-fhfa",
			"area":   name,
		}
		if fips := wave2dLocalPlain(m["fips_code"], 32); fips != "" {
			rec["fipsCode"] = fips
		}
		if eff != "" {
			rec["efficiency"] = eff
		}
		if one != "" {
			rec["oneBedroom"] = one
		}
		if two != "" {
			rec["twoBedroom"] = two
		}
		if three != "" {
			rec["threeBedroom"] = three
		}
		if four != "" {
			rec["fourBedroom"] = four
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2dLocalFirstNonEmpty(name, "-"),
			wave2dLocalFirstNonEmpty(eff, "-"),
			wave2dLocalFirstNonEmpty(one, "-"),
			wave2dLocalFirstNonEmpty(two, "-"),
			wave2dLocalFirstNonEmpty(three, "-"),
			wave2dLocalFirstNonEmpty(four, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	total := len(items)
	trunc := total > len(recs)
	title := "HUD User Dataset"
	if areaTitle != "" {
		title = "HUD Fair Market Rents — " + areaTitle
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Area", "Efficiency", "1-BR", "2-BR", "3-BR", "4-BR"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dLocalIntPtr(total),
		Returned:  wave2dLocalIntPtr(len(recs)),
		Truncated: wave2dLocalBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dLocalFormatFHFAHPIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var arr []any
	if a := wave2dLocalSlice(parsed); a != nil {
		arr = a
	} else if obj := wave2dLocalMap(parsed); obj != nil {
		if wave2dLocalIsGenericJSONError(obj) {
			return nil, false
		}
		arr = wave2dLocalSlice(obj["data"])
	}
	if len(arr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	for _, el := range arr {
		if len(recs) >= wave2dLocalMaxRecords {
			break
		}
		m := wave2dLocalMap(el)
		if m == nil {
			continue
		}
		placeID := wave2dLocalPlain(m["place_id"], 48)
		placeName := wave2dLocalPlain(m["place_name"], 160)
		yr := wave2dLocalPlain(m["yr"], 12)
		period := wave2dLocalPlain(m["period"], 12)
		if placeID == "" && placeName == "" {
			continue
		}
		rec := map[string]any{
			"source": "hud-fhfa",
		}
		if placeID != "" {
			rec["placeId"] = placeID
		}
		if placeName != "" {
			rec["placeName"] = placeName
		}
		if yr != "" {
			rec["year"] = yr
		}
		if period != "" {
			rec["period"] = period
		}
		if hpiType := wave2dLocalPlain(m["hpi_type"], 48); hpiType != "" {
			rec["hpiType"] = hpiType
		}
		if flavor := wave2dLocalPlain(m["hpi_flavor"], 48); flavor != "" {
			rec["hpiFlavor"] = flavor
		}
		if freq := wave2dLocalPlain(m["frequency"], 32); freq != "" {
			rec["frequency"] = freq
		}
		nsaStr := "-"
		if nsa, okN := wave2dLocalParseFloat(m["index_nsa"]); okN {
			rec["indexNsa"] = nsa
			nsaStr = strconv.FormatFloat(nsa, 'f', 2, 64)
		}
		saStr := "-"
		if sa, okS := wave2dLocalParseFloat(m["index_sa"]); okS {
			rec["indexSa"] = sa
			saStr = strconv.FormatFloat(sa, 'f', 2, 64)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2dLocalFirstNonEmpty(placeName, placeID, "-"),
			wave2dLocalFirstNonEmpty(placeID, "-"),
			wave2dLocalFirstNonEmpty(yr, "-"),
			wave2dLocalFirstNonEmpty(period, "-"),
			nsaStr,
			saStr,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	total := len(arr)
	trunc := total > len(recs)
	title := fmt.Sprintf("FHFA House Price Index (%d of %d)", len(recs), total)
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Place ID", "Year", "Period", "Index NSA", "Index SA"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dLocalIntPtr(total),
		Returned:  wave2dLocalIntPtr(len(recs)),
		Truncated: wave2dLocalBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dLocalFormatFHFAHPICSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	lowerHead := asciiLowerExtractString(sliceRunesMax(trimmed, 512))
	if strings.HasPrefix(lowerHead, "<") || strings.Contains(lowerHead, "<!doctype html") || strings.Contains(lowerHead, "<html") {
		return nil, false
	}

	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	var allRows [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		if len(rec) < 4 {
			continue
		}
		allRows = append(allRows, rec)
		if len(allRows) >= 50000 {
			break
		}
	}
	if len(allRows) == 0 {
		return nil, false
	}

	// Detect headered (`hpi_master.csv`: hpi_type,hpi_flavor,...) vs 4-col headerless quarterly CSV (`AK,1975,1,69.39`).
	firstLower := strings.ToLower(strings.TrimSpace(allRows[0][0]))
	hasHeader := firstLower == "hpi_type" || firstLower == "place_id" || firstLower == "state" || firstLower == "yr"

	var colIdx map[string]int
	dataRows := allRows
	if hasHeader {
		colIdx = make(map[string]int, len(allRows[0]))
		for i, col := range allRows[0] {
			colIdx[strings.ToLower(strings.TrimSpace(col))] = i
		}
		dataRows = allRows[1:]
	}
	if len(dataRows) == 0 {
		return nil, false
	}

	cellAt := func(row []string, key string, fallbackIdx int) string {
		if colIdx != nil {
			if idx, ok := colIdx[key]; ok && idx >= 0 && idx < len(row) {
				return SanitizeSchemaPlainField(row[idx], 160)
			}
			return ""
		}
		if fallbackIdx >= 0 && fallbackIdx < len(row) {
			return SanitizeSchemaPlainField(row[fallbackIdx], 160)
		}
		return ""
	}

	var recs []map[string]any
	var mdRows [][]string
	validCount := 0
	for _, row := range dataRows {
		var placeID, placeName, yr, period, nsaRaw, saRaw, hpiType, flavor, freq string
		if hasHeader {
			placeID = cellAt(row, "place_id", -1)
			placeName = cellAt(row, "place_name", -1)
			yr = cellAt(row, "yr", -1)
			period = cellAt(row, "period", -1)
			nsaRaw = cellAt(row, "index_nsa", -1)
			saRaw = cellAt(row, "index_sa", -1)
			hpiType = cellAt(row, "hpi_type", -1)
			flavor = cellAt(row, "hpi_flavor", -1)
			freq = cellAt(row, "frequency", -1)
		} else {
			placeID = cellAt(row, "", 0)
			yr = cellAt(row, "", 1)
			period = cellAt(row, "", 2)
			nsaRaw = cellAt(row, "", 3)
		}
		if placeID == "" && placeName == "" {
			continue
		}
		if _, err := strconv.Atoi(yr); err != nil {
			continue
		}
		validCount++
		if len(recs) >= wave2dLocalMaxRecords {
			continue
		}
		rec := map[string]any{
			"source": "hud-fhfa",
		}
		if placeID != "" {
			rec["placeId"] = placeID
		}
		if placeName != "" {
			rec["placeName"] = placeName
		}
		rec["year"] = yr
		if period != "" {
			rec["period"] = period
		}
		if hpiType != "" {
			rec["hpiType"] = hpiType
		}
		if flavor != "" {
			rec["hpiFlavor"] = flavor
		}
		if freq != "" {
			rec["frequency"] = freq
		}
		nsaCell := "-"
		if nsa, okN := wave2dLocalParseFloat(nsaRaw); okN {
			rec["indexNsa"] = nsa
			nsaCell = strconv.FormatFloat(nsa, 'f', 2, 64)
		}
		saCell := "-"
		if sa, okS := wave2dLocalParseFloat(saRaw); okS {
			rec["indexSa"] = sa
			saCell = strconv.FormatFloat(sa, 'f', 2, 64)
		}
		recs = append(recs, rec)
		mdRows = append(mdRows, []string{
			wave2dLocalFirstNonEmpty(placeName, placeID, "-"),
			wave2dLocalFirstNonEmpty(placeID, "-"),
			yr,
			wave2dLocalFirstNonEmpty(period, "-"),
			nsaCell,
			saCell,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	trunc := validCount > len(recs)
	title := fmt.Sprintf("FHFA House Price Index CSV (%d of %d)", len(recs), validCount)
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Place ID", "Year", "Period", "Index NSA", "Index SA"}, mdRows),
		Links:     links,
		Records:   recs,
		Total:     wave2dLocalIntPtr(validCount),
		Returned:  wave2dLocalIntPtr(len(recs)),
		Truncated: wave2dLocalBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #186 / #187 / #188 Event JSON-LD & __NEXT_DATA__ HTML Extractors ─────────────────────────────

func wave2dLocalIsSchemaEventType(t string) bool {
	low := strings.ToLower(strings.TrimSpace(stripSchemaOrgURLPrefixSchemaGo(t)))
	if low == "" {
		return false
	}
	return low == "event" || strings.HasSuffix(low, "event") || low == "festival" || low == "courseinstance"
}

type wave2dLocalEventNorm struct {
	Name        string
	EventType   string
	Description string
	StartDate   string
	EndDate     string
	Venue       string
	Address     string
	Organizer   string
	Price       string
	Currency    string
	Status      string
	URL         string
}

func wave2dLocalExtractEventFromJSONLD(rawHTML, baseURL string) *wave2dLocalEventNorm {
	objs := ExtractJSONLDObjects(rawHTML, 20)
	for _, obj := range objs {
		types := normalizeSchemaTypesSchemaGo(obj["@type"])
		matchedType := ""
		for _, t := range types {
			if wave2dLocalIsSchemaEventType(t) {
				matchedType = stripSchemaOrgURLPrefixSchemaGo(t)
				break
			}
		}
		if matchedType == "" {
			continue
		}
		name := SanitizeSchemaPlainField(obj["name"], 240)
		if name == "" || wave2dLocalIsNegativeTitle(name) {
			continue
		}
		ev := &wave2dLocalEventNorm{
			Name:        name,
			EventType:   matchedType,
			Description: wave2dLocalHTMLToPlain(jsonScalarToString(obj["description"]), 1500),
			StartDate:   wave2dLocalNormalizeDate(jsonScalarToString(obj["startDate"])),
			EndDate:     wave2dLocalNormalizeDate(jsonScalarToString(obj["endDate"])),
			Status:      stripSchemaOrgURLPrefixSchemaGo(SanitizeSchemaPlainField(obj["eventStatus"], 80)),
			URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(obj["url"]), baseURL),
		}
		if loc := wave2dLocalMap(obj["location"]); loc != nil {
			ev.Venue = SanitizeSchemaPlainField(loc["name"], 160)
			ev.Address = formatPostalAddressSchemaGo(loc["address"])
			if ev.Venue == "" {
				ev.Venue = ev.Address
			}
		} else if locArr := wave2dLocalSlice(obj["location"]); len(locArr) > 0 {
			if lm := wave2dLocalMap(locArr[0]); lm != nil {
				ev.Venue = SanitizeSchemaPlainField(lm["name"], 160)
				ev.Address = formatPostalAddressSchemaGo(lm["address"])
			}
		}
		if org := wave2dLocalMap(obj["organizer"]); org != nil {
			ev.Organizer = SanitizeSchemaPlainField(org["name"], 160)
		} else if orgStr := SanitizeSchemaPlainField(obj["organizer"], 160); orgStr != "" {
			ev.Organizer = orgStr
		}
		var offerMap map[string]any
		if om := wave2dLocalMap(obj["offers"]); om != nil {
			offerMap = om
		} else if oArr := wave2dLocalSlice(obj["offers"]); len(oArr) > 0 {
			offerMap = wave2dLocalMap(oArr[0])
		}
		if offerMap != nil {
			cur := wave2dLocalNormalizeCurrency(offerMap["priceCurrency"], "USD")
			if p, c := wave2dLocalFormatPrice(firstNonNilSchemaGo(offerMap["price"], offerMap["lowPrice"]), cur); p != "" {
				ev.Price = p
				ev.Currency = c
			}
		}
		return ev
	}
	return nil
}

func wave2dLocalExtractEventFromNextData(rawHTML, baseURL string) *wave2dLocalEventNorm {
	inner, okInner := findElementInnerLinearDeclHTML(rawHTML, "script", func(a string) bool {
		id, _ := getAttrValueLinearDeclHTML(a, "id")
		return id == "__NEXT_DATA__"
	}, 0)
	if !okInner || strings.TrimSpace(inner) == "" {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(inner)))
	if !ok {
		return nil
	}
	root := wave2dLocalMap(parsed)
	props := wave2dLocalMap(root["props"])
	pp := wave2dLocalMap(props["pageProps"])
	if pp == nil {
		return nil
	}

	// Meetup: pageProps.event
	if evObj := wave2dLocalMap(pp["event"]); evObj != nil {
		name := wave2dLocalFirstNonEmpty(wave2dLocalPlain(evObj["title"], 240), wave2dLocalPlain(evObj["name"], 240))
		if name != "" && !wave2dLocalIsNegativeTitle(name) {
			ev := &wave2dLocalEventNorm{
				Name:        name,
				EventType:   "Event",
				Description: wave2dLocalHTMLToPlain(jsonScalarToString(evObj["description"]), 1500),
				StartDate:   wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(evObj["dateTime"]), jsonScalarToString(evObj["startDate"]))),
				EndDate:     wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(evObj["endTime"]), jsonScalarToString(evObj["endDate"]))),
				Status:      wave2dLocalPlain(evObj["status"], 40),
				URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(evObj["eventUrl"]), baseURL),
			}
			if venue := wave2dLocalMap(evObj["venue"]); venue != nil {
				ev.Venue = wave2dLocalPlain(venue["name"], 160)
				ev.Address = strings.Trim(strings.Join([]string{
					wave2dLocalPlain(venue["address"], 120),
					wave2dLocalPlain(venue["city"], 60),
					wave2dLocalPlain(venue["state"], 30),
				}, ", "), ", ")
			}
			if grp := wave2dLocalMap(evObj["group"]); grp != nil {
				ev.Organizer = wave2dLocalPlain(grp["name"], 160)
			}
			return ev
		}
	}

	// Luma: pageProps.initialData.data.event (or initialData.data)
	if initData := wave2dLocalMap(pp["initialData"]); initData != nil {
		dataObj := wave2dLocalMap(initData["data"])
		evObj := wave2dLocalMap(dataObj["event"])
		if evObj == nil {
			evObj = dataObj
		}
		if evObj != nil {
			name := wave2dLocalPlain(evObj["name"], 240)
			if name != "" && !wave2dLocalIsNegativeTitle(name) {
				ev := &wave2dLocalEventNorm{
					Name:        name,
					EventType:   "Event",
					Description: wave2dLocalHTMLToPlain(jsonScalarToString(evObj["description"]), 1500),
					StartDate:   wave2dLocalNormalizeDate(jsonScalarToString(evObj["start_at"])),
					EndDate:     wave2dLocalNormalizeDate(jsonScalarToString(evObj["end_at"])),
					URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(evObj["url"]), baseURL),
				}
				if geo := wave2dLocalMap(evObj["geo_address_info"]); geo != nil {
					ev.Venue = wave2dLocalFirstNonEmpty(wave2dLocalPlain(geo["place_name"], 160), wave2dLocalPlain(geo["full_address"], 180))
					ev.Address = wave2dLocalPlain(geo["full_address"], 200)
				}
				if cal := wave2dLocalMap(dataObj["calendar"]); cal != nil {
					ev.Organizer = wave2dLocalPlain(cal["name"], 160)
				}
				return ev
			}
		}
	}

	// Eventbrite / generic Next.js event pageProps
	if evObj := wave2dLocalMap(pp["eventData"]); evObj != nil {
		name := wave2dLocalFirstNonEmpty(wave2dLocalPlain(evObj["name"], 240), wave2dLocalPlain(evObj["title"], 240))
		if name != "" && !wave2dLocalIsNegativeTitle(name) {
			return &wave2dLocalEventNorm{
				Name:        name,
				EventType:   "Event",
				Description: wave2dLocalHTMLToPlain(jsonScalarToString(evObj["description"]), 1500),
				StartDate:   wave2dLocalNormalizeDate(jsonScalarToString(evObj["startDate"])),
				EndDate:     wave2dLocalNormalizeDate(jsonScalarToString(evObj["endDate"])),
				URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(evObj["url"]), baseURL),
			}
		}
	}
	return nil
}

func wave2dLocalBuildEventResult(ev *wave2dLocalEventNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
	if ev == nil || strings.TrimSpace(ev.Name) == "" {
		return nil
	}
	rec := map[string]any{
		"source": extractorID,
		"name":   ev.Name,
	}
	if ev.EventType != "" {
		rec["eventType"] = ev.EventType
	}
	if ev.StartDate != "" {
		rec["startDate"] = ev.StartDate
	}
	if ev.EndDate != "" {
		rec["endDate"] = ev.EndDate
	}
	if ev.Venue != "" {
		rec["venue"] = ev.Venue
	}
	if ev.Address != "" {
		rec["address"] = ev.Address
	}
	if ev.Organizer != "" {
		rec["organizer"] = ev.Organizer
	}
	if ev.Price != "" {
		rec["price"] = ev.Price
		rec["currency"] = ev.Currency
	}
	if ev.Status != "" {
		rec["status"] = ev.Status
	}
	evURL := wave2dLocalFirstNonEmpty(ev.URL, baseURL)
	if evURL != "" {
		rec["url"] = evURL
	}

	var bullets []string
	if ev.EventType != "" {
		bullets = append(bullets, "- **Type**: "+ev.EventType)
	}
	if ev.StartDate != "" {
		bullets = append(bullets, "- **Start**: "+ev.StartDate)
	}
	if ev.EndDate != "" {
		bullets = append(bullets, "- **End**: "+ev.EndDate)
	}
	if ev.Venue != "" {
		bullets = append(bullets, "- **Venue**: "+ev.Venue)
	}
	if ev.Address != "" && ev.Address != ev.Venue {
		bullets = append(bullets, "- **Address**: "+ev.Address)
	}
	if ev.Organizer != "" {
		bullets = append(bullets, "- **Organizer**: "+ev.Organizer)
	}
	if ev.Price != "" {
		bullets = append(bullets, "- **Price**: "+ev.Price+" "+ev.Currency)
	}
	if ev.Status != "" {
		bullets = append(bullets, "- **Status**: "+ev.Status)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(ev.Name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if ev.Description != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ev.Description))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, evURL, baseURL)
	wave2dLocalAddLink(&links, seen, baseURL, "")
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         ev.Name,
		Description:   sliceRunesMax(ev.Description, 280),
		Author:        ev.Organizer,
		PublishedTime: ev.StartDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dLocalIntPtr(1),
		Returned:      wave2dLocalIntPtr(1),
		Truncated:     wave2dLocalBoolPtr(false),
	}
}

func wave2dLocalRunEventHTML(rawHTML, baseURL, extractorID, defaultID string) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = defaultID
	}
	if ev := wave2dLocalExtractEventFromJSONLD(rawHTML, baseURL); ev != nil {
		return wave2dLocalBuildEventResult(ev, baseURL, extractorID)
	}
	if ev := wave2dLocalExtractEventFromNextData(rawHTML, baseURL); ev != nil {
		return wave2dLocalBuildEventResult(ev, baseURL, extractorID)
	}
	return nil
}

func wave2dLocalRunMeetupLumaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = "meetup-luma"
	}
	ldEv := wave2dLocalExtractEventFromJSONLD(rawHTML, baseURL)
	ndEv := wave2dLocalExtractEventFromNextData(rawHTML, baseURL)
	if ldEv != nil && ndEv != nil {
		if ldEv.Description == "" {
			ldEv.Description = ndEv.Description
		}
		if ldEv.StartDate == "" {
			ldEv.StartDate = ndEv.StartDate
		}
		if ldEv.EndDate == "" {
			ldEv.EndDate = ndEv.EndDate
		}
		if ldEv.Venue == "" {
			ldEv.Venue = ndEv.Venue
		}
		if ldEv.Address == "" {
			ldEv.Address = ndEv.Address
		}
		if ldEv.Organizer == "" {
			ldEv.Organizer = ndEv.Organizer
		}
		return wave2dLocalBuildEventResult(ldEv, baseURL, extractorID)
	}
	if ldEv != nil {
		return wave2dLocalBuildEventResult(ldEv, baseURL, extractorID)
	}
	if ndEv != nil {
		return wave2dLocalBuildEventResult(ndEv, baseURL, extractorID)
	}
	return nil
}

// ── #189 BBB HTML Extractor ───────────────────────────────────────────────────────────────────────

func wave2dLocalRunBBBHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = "bbb"
	}
	doc := ParseHTMLDoc(rawHTML, wave2dLocalMaxHTMLBytes)

	var name, phone, address, rating, accredited, yearsInBiz, bizStarted, profURL string
	for _, obj := range ExtractJSONLDObjects(rawHTML, 10) {
		types := normalizeSchemaTypesSchemaGo(obj["@type"])
		isBiz := false
		for _, t := range types {
			low := strings.ToLower(stripSchemaOrgURLPrefixSchemaGo(t))
			if low == "localbusiness" || low == "organization" || strings.HasSuffix(low, "business") {
				isBiz = true
				break
			}
		}
		if !isBiz {
			continue
		}
		name = SanitizeSchemaPlainField(obj["name"], 220)
		phone = SanitizeSchemaPlainField(obj["telephone"], 48)
		address = formatPostalAddressSchemaGo(obj["address"])
		profURL = SanitizeSchemaHTTPSURL(jsonScalarToString(obj["url"]), baseURL)
		break
	}

	if name == "" {
		name = wave2dLocalFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 220),
			wave2dLocalFallbackTitle(doc.Text("title"), baseURL),
		)
	}
	if name == "" || wave2dLocalIsNegativeTitle(name) || wave2dLocalIsGenericTitle(name) {
		return nil
	}

	bodyText := SanitizeSchemaPlainField(doc.Text("body"), 24000)
	if rating == "" {
		rating = SanitizeSchemaPlainField(doc.Text("[data-testid='bbb-rating'], .bbb-rating, span[class*='rating']"), 16)
	}
	if rating == "" {
		if m := wave2dLocalRxBBBRating.FindStringSubmatch(bodyText); len(m) == 2 {
			rating = strings.ToUpper(m[1])
		}
	}
	if m := wave2dLocalRxBBBYears.FindStringSubmatch(bodyText); len(m) == 2 {
		yearsInBiz = m[1]
	}
	if m := wave2dLocalRxBBBStarted.FindStringSubmatch(bodyText); len(m) == 2 {
		bizStarted = wave2dLocalFirstNonEmpty(wave2dLocalNormalizeDate(m[1]), SanitizeSchemaPlainField(m[1], 32))
	}
	lowBody := strings.ToLower(bodyText)
	if strings.Contains(lowBody, "bbb accredited business") || strings.Contains(lowBody, "accredited since") {
		accredited = "Yes"
	} else if strings.Contains(lowBody, "not bbb accredited") {
		accredited = "No"
	}
	if phone == "" {
		phone = SanitizeSchemaPlainField(doc.Text("a[href^='tel:']"), 48)
	}
	if address == "" {
		address = SanitizeSchemaPlainField(doc.Text("address, [data-testid='business-address']"), 240)
	}

	// Must have at least one BBB business signal (JSON-LD business, rating, accreditation, phone, address, or years)
	if rating == "" && accredited == "" && phone == "" && address == "" && yearsInBiz == "" && bizStarted == "" {
		return nil
	}

	rec := map[string]any{
		"source": "bbb",
		"name":   name,
	}
	if rating != "" {
		rec["bbbRating"] = rating
	}
	if accredited != "" {
		rec["accredited"] = accredited
	}
	if yearsInBiz != "" {
		rec["yearsInBusiness"] = yearsInBiz
	}
	if bizStarted != "" {
		rec["businessStarted"] = bizStarted
	}
	if phone != "" {
		rec["phone"] = phone
	}
	if address != "" {
		rec["address"] = address
	}
	finalURL := wave2dLocalFirstNonEmpty(profURL, baseURL)
	if finalURL != "" {
		rec["url"] = finalURL
	}

	var bullets []string
	if rating != "" {
		bullets = append(bullets, "- **BBB Rating**: "+rating)
	}
	if accredited != "" {
		bullets = append(bullets, "- **BBB Accredited**: "+accredited)
	}
	if yearsInBiz != "" {
		bullets = append(bullets, "- **Years in Business**: "+yearsInBiz)
	}
	if bizStarted != "" {
		bullets = append(bullets, "- **Business Started**: "+bizStarted)
	}
	if phone != "" {
		bullets = append(bullets, "- **Phone**: "+phone)
	}
	if address != "" {
		bullets = append(bullets, "- **Address**: "+address)
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, finalURL, baseURL)
	wave2dLocalAddLink(&links, seen, baseURL, "")
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Markdown:    "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dLocalIntPtr(1),
		Returned:    wave2dLocalIntPtr(1),
		Truncated:   wave2dLocalBoolPtr(false),
	}
}

// ── #191 County Assessor HTML Extractor (Vision, Tyler iasWorld, qPublic/Beacon) ─────────────────

func wave2dLocalMapAssessorKV(kv map[string]string, k, v string) {
	ck := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(k), ":"))
	cv := SanitizeSchemaPlainField(v, 220)
	if ck == "" || cv == "" || cv == "-" || strings.EqualFold(cv, "n/a") {
		return
	}
	if _, exists := kv[ck]; !exists {
		kv[ck] = cv
	}
}

func wave2dLocalDetectCountyAssessorPlatform(rawHTML, baseURL string) (isVision, isIasWorld, isQPublic bool) {
	probe := rawHTML
	if len(probe) > 256*1024 {
		probe = probe[:256*1024]
	}
	isVision = indexFoldASCIIExtract(probe, "maincontent_lbl") >= 0 || indexFoldASCIIExtract(probe, "vgsi") >= 0
	isIasWorld = indexFoldASCIIExtract(probe, "iasworld") >= 0 || indexFoldASCIIExtract(probe, "dataletheader") >= 0 || indexFoldASCIIExtract(probe, "dataletdata") >= 0
	isQPublic = indexFoldASCIIExtract(probe, "qpublic") >= 0 || indexFoldASCIIExtract(probe, "schneidercorp") >= 0 || indexFoldASCIIExtract(probe, "ctlbodypane_") >= 0 || indexFoldASCIIExtract(baseURL, "keyvalue=") >= 0
	return isVision, isIasWorld, isQPublic
}

func wave2dLocalRunCountyAssessorHTMLWithPlatforms(rawHTML, baseURL, extractorID string, isVision, isIasWorld, isQPublic bool) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = "county-assessor"
	}
	if !isVision && !isIasWorld && !isQPublic {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, wave2dLocalMaxHTMLBytes)
	kv := make(map[string]string)
	platform := "county-assessor"

	switch {
	case isVision:
		platform = "vision-vgsi"
		for _, pair := range []struct {
			key      string
			selector string
		}{
			{"address", "#MainContent_lblLocation"},
			{"mblu", "#MainContent_lblMblu"},
			{"account number", "#MainContent_lblAcctNum"},
			{"parcel id", "#MainContent_lblPid"},
			{"owner", "#MainContent_lblOwner, #MainContent_lblGenOwner"},
			{"co-owner", "#MainContent_lblCoOwner"},
			{"assessed value", "#MainContent_lblGenAssessment"},
			{"appraised value", "#MainContent_lblGenAppraisal"},
			{"zoning", "#MainContent_lblZone"},
			{"land size", "#MainContent_lblLndSize"},
			{"sale price", "#MainContent_lblPrice"},
			{"sale date", "#MainContent_lblSaleDate"},
			{"building count", "#MainContent_lblBldCount"},
		} {
			if val := doc.Text(pair.selector); val != "" {
				wave2dLocalMapAssessorKV(kv, pair.key, val)
			}
		}
	case isIasWorld:
		platform = "tyler-iasworld"
		for _, tbl := range doc.Select("table", 80) {
			for _, row := range tbl.TableRows() {
				if len(row) >= 2 {
					wave2dLocalMapAssessorKV(kv, row[0], row[1])
				}
			}
		}
		for _, sel := range []string{".DataletHeaderBottom", ".DataletHeaderTop"} {
			for _, hdr := range doc.Select(sel, 10) {
				txt := SanitizeSchemaPlainField(hdr.Text(), 220)
				if idx := strings.IndexByte(txt, ':'); idx > 0 && idx < 48 {
					wave2dLocalMapAssessorKV(kv, txt[:idx], txt[idx+1:])
				}
			}
		}
	case isQPublic:
		platform = "qpublic-beacon"
		for _, tbl := range doc.Select("table", 80) {
			for _, row := range tbl.TableRows() {
				if len(row) >= 2 {
					wave2dLocalMapAssessorKV(kv, row[0], row[1])
				}
			}
		}
		for k, v := range doc.DLMap("dl") {
			wave2dLocalMapAssessorKV(kv, k, v)
		}
	}

	pickKV := func(keys ...string) string {
		for _, k := range keys {
			if v := kv[k]; v != "" {
				return v
			}
		}
		return ""
	}

	parcelID := pickKV("parcel id", "parcel number", "parid", "parcel #", "map #", "map number", "pin")
	acctNum := pickKV("account number", "account #", "acct num", "unique id#")
	mblu := pickKV("mblu")
	address := pickKV("address", "property address", "location address", "site address", "location")
	owner := pickKV("owner", "owner name", "owner 1", "primary owner")
	coOwner := pickKV("co-owner")
	assessedRaw := pickKV("assessed value", "total assessed value", "total assessment", "total market value")
	appraisedRaw := pickKV("appraised value", "total appraised value", "total value", "appraisal", "fair market value")
	zoning := pickKV("zoning", "zone", "zoning code")
	landSize := pickKV("land size", "acreage", "acres", "lot size", "land area")
	salePriceRaw := pickKV("sale price", "last sale price")
	saleDateRaw := pickKV("sale date", "last sale date")

	assessedPrice, assessedCur := wave2dLocalFormatPrice(assessedRaw, "USD")
	appraisedPrice, appraisedCur := wave2dLocalFormatPrice(appraisedRaw, "USD")
	salePrice, saleCur := wave2dLocalFormatPrice(salePriceRaw, "USD")
	saleDate := wave2dLocalNormalizeDate(saleDateRaw)

	// Require real parcel/assessment/owner/address fields (reject search-only forms & empty shells).
	if parcelID == "" && acctNum == "" && address == "" && owner == "" && assessedPrice == "" && appraisedPrice == "" {
		return nil
	}

	title := wave2dLocalFirstNonEmpty(
		address,
		func() string {
			if parcelID != "" {
				return "Parcel " + parcelID
			}
			return ""
		}(),
		wave2dLocalFallbackTitle(doc.Text("title"), baseURL),
	)
	if title == "" || wave2dLocalIsNegativeTitle(title) {
		return nil
	}

	rec := map[string]any{
		"source":   "county-assessor",
		"platform": platform,
	}
	if parcelID != "" {
		rec["parcelId"] = parcelID
	}
	if acctNum != "" {
		rec["accountNumber"] = acctNum
	}
	if mblu != "" {
		rec["mblu"] = mblu
	}
	if address != "" {
		rec["address"] = address
	}
	if owner != "" {
		rec["owner"] = owner
	}
	if coOwner != "" {
		rec["coOwner"] = coOwner
	}
	if assessedPrice != "" {
		rec["assessedValue"] = assessedPrice
		rec["currency"] = assessedCur
	}
	if appraisedPrice != "" {
		rec["appraisedValue"] = appraisedPrice
		rec["currency"] = appraisedCur
	}
	if zoning != "" {
		rec["zoning"] = zoning
	}
	if landSize != "" {
		rec["landSize"] = landSize
	}
	if salePrice != "" {
		rec["salePrice"] = salePrice
		rec["saleCurrency"] = saleCur
	}
	if saleDate != "" {
		rec["saleDate"] = saleDate
	}
	if baseURL != "" {
		rec["url"] = baseURL
	}

	var bullets []string
	bullets = append(bullets, "- **Platform**: `"+platform+"`")
	if parcelID != "" {
		bullets = append(bullets, "- **Parcel ID**: `"+parcelID+"`")
	}
	if acctNum != "" {
		bullets = append(bullets, "- **Account Number**: `"+acctNum+"`")
	}
	if mblu != "" {
		bullets = append(bullets, "- **MBLU**: `"+mblu+"`")
	}
	if address != "" {
		bullets = append(bullets, "- **Address**: "+address)
	}
	if owner != "" {
		bullets = append(bullets, "- **Owner**: "+owner)
	}
	if coOwner != "" {
		bullets = append(bullets, "- **Co-Owner**: "+coOwner)
	}
	if assessedPrice != "" {
		bullets = append(bullets, "- **Assessed Value**: "+assessedPrice+" "+assessedCur)
	}
	if appraisedPrice != "" {
		bullets = append(bullets, "- **Appraised Value**: "+appraisedPrice+" "+appraisedCur)
	}
	if zoning != "" {
		bullets = append(bullets, "- **Zoning**: "+zoning)
	}
	if landSize != "" {
		bullets = append(bullets, "- **Land Size**: "+landSize)
	}
	if salePrice != "" {
		bullets = append(bullets, "- **Sale Price**: "+salePrice+" "+saleCur)
	}
	if saleDate != "" {
		bullets = append(bullets, "- **Sale Date**: "+saleDate)
	}

	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, baseURL, "")
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dLocalIntPtr(1),
		Returned:    wave2dLocalIntPtr(1),
		Truncated:   wave2dLocalBoolPtr(false),
	}
}

// ── #192 HUD / FHFA HTML Extractor ────────────────────────────────────────────────────────────────

func wave2dLocalRunHUDFHFAHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = "hud-fhfa"
	}
	doc := ParseHTMLDoc(rawHTML, wave2dLocalMaxHTMLBytes)
	title := wave2dLocalFirstNonEmpty(
		SanitizeSchemaPlainField(doc.Text("h1"), 220),
		wave2dLocalFallbackTitle(doc.Text("title"), baseURL),
	)
	if title == "" || wave2dLocalIsNegativeTitle(title) || wave2dLocalIsGenericTitle(title) {
		return nil
	}

	var dsLinks []string
	seen := make(map[string]bool)
	var rows [][]string
	var recs []map[string]any
	for _, a := range doc.Select("a[href]", 200) {
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		low := strings.ToLower(href)
		if !strings.Contains(low, ".csv") && !strings.Contains(low, ".json") && !strings.Contains(low, "/hpi/download/") && !strings.Contains(low, "/hudapi/") {
			continue
		}
		abs := SanitizeSchemaHTTPSURL(href, baseURL)
		if abs == "" || seen[abs] {
			continue
		}
		seen[abs] = true
		dsLinks = append(dsLinks, abs)
		label := wave2dLocalFirstNonEmpty(SanitizeSchemaPlainField(a.Text(), 140), abs)
		if len(recs) < wave2dLocalMaxRecords {
			recs = append(recs, map[string]any{
				"source": "hud-fhfa",
				"label":  label,
				"url":    abs,
			})
			rows = append(rows, []string{label, abs})
		}
	}

	ext := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: true,
		IncludeImages:   false,
		IsFragment:      true,
	})
	bodyMD := strings.TrimSpace(ext.Markdown)
	if len(recs) == 0 && len(bodyMD) < 40 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(rows) > 0 {
		blocks = append(blocks, "## Datasets & Downloads\n\n"+formatDeclarativeGFMTable([]string{"Dataset", "URL"}, rows))
	}
	if bodyMD != "" {
		blocks = append(blocks, sliceRunesMax(bodyMD, 6000))
	}
	var links []string
	linkSeen := make(map[string]bool)
	wave2dLocalAddLink(&links, linkSeen, baseURL, "")
	for _, u := range dsLinks {
		wave2dLocalAddLink(&links, linkSeen, u, baseURL)
	}
	total := len(recs)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: SanitizeSchemaPlainField(ext.Description, 280),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dLocalIntPtr(total),
		Returned:    wave2dLocalIntPtr(len(recs)),
		Truncated:   wave2dLocalBoolPtr(false),
	}
}
