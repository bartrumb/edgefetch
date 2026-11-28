package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	wave2dSportsMaxRecords   = 25
	wave2dSportsMaxJSONBytes = 4 * 1024 * 1024
	wave2dSportsMaxTextBytes = 2 * 1024 * 1024
	wave2dSportsMaxHTMLBytes = 1024 * 1024
)

var (
	wave2dSportsRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|deck\s+not\s+found|form\s+not\s+found|file\s+not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+check|verify\s+you\s+are\s+human)(?:\b|$)`)
	wave2dSportsRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|temporarily\s+down|form\s+over\s+quota)`)
	wave2dSportsRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|402|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave2dSportsRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|please\s+wait\.{0,3}|redirecting\.{0,3}|just\s+a\s+moment\.{0,3}|sign\s+in|log\s+in|sign\s+up|register(?:\s+for\s+free)?|explore\s+typeform|typeform|jotform|calendly|acuity\s+scheduling|strava|slideshare|speaker\s*deck|google\s+(?:docs|sheets)|dropbox|box|onedrive|home)$`)
	wave2dSportsRxISODate       = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?$)`)
	wave2dSportsRxYear4         = newLazyRegexp(`^(18\d{2}|19\d{2}|20\d{2}|2100)$`)
	wave2dSportsRxStravaTitle   = newLazyRegexp(`(?i)\s*\|\s*Strava(?:\s+[\w\s]+Segment(?:\s+in\s+.*)?)?$`)
	wave2dSportsRxGoogleSuffix  = newLazyRegexp(`(?i)\s*[-\x{2013}|]\s*Google\s+(?:Docs|Sheets|Drive|Slides)$`)
	wave2dSportsRxIframeSrc     = newLazyRegexp(`(?i)<iframe\b[^>]*\bsrc\s*=\s*["'](https://[^"']+)["']`)
)

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dSportsMiscJSONMode reports whether mode is handled by Category V Sports & Misc JSON formatters (#193-#200).
func IsWave2dSportsMiscJSONMode(mode string) bool {
	switch mode {
	case "mlb_statsapi_json",
		"nhl_api_json",
		"strava_segments_json",
		"speakerdeck_oembed_json",
		"typeform_json",
		"calendly_booking_json":
		return true
	default:
		return false
	}
}

// FormatWave2dSportsMiscJSONDoc formats a Category V Sports & Misc JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dSportsMiscJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dSportsMiscJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dSportsMaxJSONBytes {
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
	case "mlb_statsapi_json":
		doc, handled = wave2dSportsFormatMLBJSON(parsed, origURL)
	case "nhl_api_json":
		doc, handled = wave2dSportsFormatNHLJSON(parsed, origURL)
	case "strava_segments_json":
		doc, handled = wave2dSportsFormatStravaJSON(parsed, origURL)
	case "speakerdeck_oembed_json":
		doc, handled = wave2dSportsFormatSpeakerDeckOEmbedJSON(parsed, origURL)
	case "typeform_json":
		doc, handled = wave2dSportsFormatTypeformJSON(parsed, origURL)
	case "calendly_booking_json":
		doc, handled = wave2dSportsFormatCalendlyJSON(parsed, params, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dSportsFinalizeDoc(doc), true
}

// FormatWave2dSportsMiscJSONMode formats a Category V JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dSportsMiscJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dSportsMiscJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dSportsMiscTextMode reports whether mode is handled by Category V Sports & Misc text/CSV formatters (#198).
func IsWave2dSportsMiscTextMode(mode string) bool {
	return mode == "public_share_csv"
}

// FormatWave2dSportsMiscTextDoc formats a Category V text/CSV payload into a DeclarativeFormattedDoc.
func FormatWave2dSportsMiscTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dSportsMiscTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2dSportsMaxTextBytes {
		return nil, false
	}
	doc, handled := wave2dSportsFormatPublicShareCSV(rawBody, params, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dSportsFinalizeDoc(doc), true
}

// FormatWave2dSportsMiscTextMode formats a Category V text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dSportsMiscTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dSportsMiscTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dSportsMiscHTMLMode reports whether mode is handled by Category V Sports & Misc HTML extractors (#193-#200).
func IsWave2dSportsMiscHTMLMode(mode string) bool {
	switch mode {
	case "mlb_statsapi_html",
		"nhl_api_html",
		"strava_segments_html",
		"slideshare_html",
		"speakerdeck_html",
		"public_share_html",
		"typeform_html",
		"jotform_html",
		"booking_html":
		return true
	default:
		return false
	}
}

// Wave2dSportsMiscRunHTML executes a Category V Sports & Misc HTML extractor and returns a DeclarativePostFetchResult.
func Wave2dSportsMiscRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dSportsMiscHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dSportsMaxHTMLBytes*2 {
		rawHTML = rawHTML[:wave2dSportsMaxHTMLBytes*2]
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if wave2dSportsHasNegativeHTMLShell(rawHTML, trimmedBase) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dSportsDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "mlb_statsapi_html":
		res = wave2dSportsExtractGenericNewsSportsHTML(rawHTML, trimmedBase, extractorID, "MLB")
	case "nhl_api_html":
		res = wave2dSportsExtractGenericNewsSportsHTML(rawHTML, trimmedBase, extractorID, "NHL")
	case "strava_segments_html":
		res = wave2dSportsExtractStravaHTML(rawHTML, trimmedBase, extractorID)
	case "slideshare_html":
		res = wave2dSportsExtractSlideShareHTML(rawHTML, trimmedBase, extractorID)
	case "speakerdeck_html":
		res = wave2dSportsExtractSpeakerDeckHTML(rawHTML, trimmedBase, extractorID)
	case "public_share_html":
		res = wave2dSportsExtractPublicShareHTML(rawHTML, trimmedBase, extractorID)
	case "typeform_html":
		res = wave2dSportsExtractTypeformHTML(rawHTML, trimmedBase, extractorID)
	case "jotform_html":
		res = wave2dSportsExtractJotformHTML(rawHTML, trimmedBase, extractorID)
	case "booking_html":
		res = wave2dSportsExtractBookingHTML(rawHTML, trimmedBase, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave2dSportsFinalizeHTML(res)
}

// RunWave2dSportsMiscHTMLMode executes a Category V HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dSportsMiscHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave2dSportsMiscRunHTML(mode, rawHTML, baseURL, wave2dSportsDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave2dSportsDefaultExtractorID(mode string) string {
	switch mode {
	case "mlb_statsapi_html":
		return "mlb-statsapi"
	case "nhl_api_html":
		return "nhl-api"
	case "strava_segments_html":
		return "strava-segments"
	case "slideshare_html", "speakerdeck_html":
		return "slide-decks"
	case "public_share_html":
		return "public-share-links"
	case "typeform_html", "jotform_html":
		return "public-forms"
	case "booking_html":
		return "public-booking"
	default:
		return ""
	}
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func wave2dSportsIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dSportsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dSportsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dSportsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dSportsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave2dSportsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func wave2dSportsIntFromAny(v any) (int, bool) {
	switch tv := v.(type) {
	case json.Number:
		if i, err := tv.Int64(); err == nil {
			return int(i), true
		}
		if f, err := tv.Float64(); err == nil {
			return int(f), true
		}
	case float64:
		return int(tv), true
	case int:
		return tv, true
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func wave2dSportsFloatFromAny(v any) (float64, bool) {
	switch tv := v.(type) {
	case json.Number:
		if f, err := tv.Float64(); err == nil {
			return f, true
		}
	case float64:
		return tv, true
	case int:
		return float64(tv), true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func wave2dSportsValidHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if isSafePublicHTTPSFeedURL(s) {
		return s
	}
	return ""
}

func wave2dSportsNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if m := wave2dSportsRxISODate.FindStringSubmatch(s); len(m) == 2 {
		if _, err := time.Parse("2006-01-02", m[1]); err == nil {
			return m[1]
		}
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("2006-01-02")
		}
	}
	return ""
}

func wave2dSportsValidYear4(raw string) string {
	s := strings.TrimSpace(raw)
	if wave2dSportsRxYear4.MatchString(s) {
		return s
	}
	return ""
}

func wave2dSportsIsGenericTitle(raw string) bool {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" {
		return true
	}
	return wave2dSportsRxGenericTitle.MatchString(clean)
}

func wave2dSportsIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	if _, hasMsgNum := obj["messageNumber"]; hasMsgNum {
		return true
	}
	for _, k := range []string{"error", "errors", "error_code", "errorMessage", "error_message", "fault"} {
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
	if st, ok := wave2dSportsIntFromAny(obj["status"]); ok && st >= 400 {
		return true
	}
	if code, ok := wave2dSportsIntFromAny(obj["code"]); ok && code >= 400 {
		return true
	}
	return false
}

func wave2dSportsEscapeCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func wave2dSportsFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Records) > wave2dSportsMaxRecords {
		if doc.Total == nil {
			doc.Total = wave2dSportsIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave2dSportsMaxRecords]
		doc.Returned = wave2dSportsIntPtr(len(doc.Records))
		doc.Truncated = wave2dSportsBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return doc
}

func wave2dSportsFinalizeHTML(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	if len(res.Records) > wave2dSportsMaxRecords {
		if res.Total == nil {
			res.Total = wave2dSportsIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave2dSportsMaxRecords]
		res.Returned = wave2dSportsIntPtr(len(res.Records))
		res.Truncated = wave2dSportsBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	if res.Title != "" && wave2dSportsIsGenericTitle(res.Title) {
		res.Title = ""
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func wave2dSportsHasNegativeHTMLShell(rawHTML string, baseURL string) bool {
	uLow := strings.ToLower(strings.TrimSpace(baseURL))
	if uLow != "" {
		if strings.Contains(uLow, "/register/free") ||
			strings.Contains(uLow, "/login") ||
			strings.Contains(uLow, "/signin") ||
			strings.Contains(uLow, "typeform-incorrecturl") ||
			strings.Contains(uLow, "/error") ||
			strings.Contains(uLow, "/404") ||
			strings.Contains(uLow, "/not-found") ||
			strings.Contains(uLow, "/notfound") ||
			strings.Contains(uLow, "/maintenance") ||
			strings.Contains(uLow, "/cdn-cgi/") {
			return true
		}
		if parsed, err := url.Parse(baseURL); err == nil {
			pLow := strings.ToLower(parsed.Path)
			qLow := strings.ToLower(parsed.RawQuery)
			hLow := strings.ToLower(parsed.Hostname())
			if strings.Contains(hLow, "typeform.com") && strings.HasPrefix(pLow, "/explore") {
				return true
			}
			if strings.Contains(hLow, "onedrive.live.com") && strings.Contains(qLow, "authkey=") {
				return true
			}
			if strings.Contains(hLow, "acuityscheduling.com") && strings.Contains(qLow, "action=appt") {
				return true
			}
		}
	}

	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	low := asciiLowerExtractString(probe)
	for _, marker := range []string{
		"just a moment...",
		"attention required! | cloudflare",
		"cf-browser-verification",
		"cf-turnstile",
		"challenges.cloudflare.com/turnstile",
		"_cf_chl_opt",
		"geo.captcha-delivery.com",
		"enable javascript and cookies to continue",
		"checking your browser before accessing",
		"typeform-incorrecturl",
		"that typeform doesn't exist",
		"that typeform doesn&#x27;t exist",
		"this typeform isn't accepting",
		"sign in - google accounts",
		"you need permission",
		"sorry, this file is unavailable",
		"deck not found - speaker deck",
		"sign up | strava",
		"log in | strava",
		"profile_no_active",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}

	doc := ParseHTMLDoc(probe, 65536)
	if doc != nil {
		title := strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("title"), 220))
		if title != "" && (wave2dSportsRxNotFoundTitle.MatchString(title) || wave2dSportsRxMaintTitle.MatchString(title) || wave2dSportsRxErrorTitle.MatchString(title)) {
			return true
		}
		for _, h := range doc.Select("h1", 3) {
			ht := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
			if ht != "" && (wave2dSportsRxNotFoundTitle.MatchString(ht) || wave2dSportsRxMaintTitle.MatchString(ht) || wave2dSportsRxErrorTitle.MatchString(ht)) {
				return true
			}
		}
		// Empty SPA shell check
		if !strings.Contains(low, "application/ld+json") &&
			!strings.Contains(low, "__next_data__") &&
			!strings.Contains(low, "rendererdata") {
			bodyText := strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("body"), 400))
			hasSPA := strings.Contains(low, `id="root"`) ||
				strings.Contains(low, `id="app"`) ||
				strings.Contains(low, `id="__next"`)
			if hasSPA && len(bodyText) < 40 {
				return true
			}
			if len(bodyText) < 20 && wave2dSportsRxGenericTitle.MatchString(title) {
				return true
			}
		}
	}
	return false
}

func wave2dSportsExtractNextData(rawHTML string) map[string]any {
	pos := 0
	for pos < len(rawHTML) {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "script", func(attr string) bool {
			return strings.Contains(strings.ToLower(attr), "__next_data__")
		}, pos)
		if !ok {
			return nil
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, _, okClose := findCloseTagLinearDeclHTML(rawHTML, "script", open.openEnd)
		if !okClose {
			return nil
		}
		raw := strings.TrimSpace(rawHTML[open.openEnd:closeStart])
		if raw == "" || len(raw) > 2*1024*1024 {
			return nil
		}
		parsed, okP := decodeJSONWithNumbers([]byte(raw))
		if !okP {
			return nil
		}
		return wave2dSportsMap(parsed)
	}
	return nil
}

func wave2dSportsExtractMeta(doc *HTMLDoc) (title, desc, siteName string) {
	if doc == nil {
		return "", "", ""
	}
	for _, m := range doc.Select("meta", 64) {
		name := strings.ToLower(strings.TrimSpace(m.AttrOrEmpty("name")))
		prop := strings.ToLower(strings.TrimSpace(m.AttrOrEmpty("property")))
		content := strings.TrimSpace(SanitizeSchemaPlainField(m.AttrOrEmpty("content"), 400))
		if content == "" {
			continue
		}
		switch {
		case prop == "og:title" && title == "":
			title = content
		case name == "title" && title == "":
			title = content
		case prop == "og:description" && desc == "":
			desc = content
		case name == "description" && desc == "":
			desc = content
		case prop == "og:site_name" && siteName == "":
			siteName = content
		}
	}
	return title, desc, siteName
}

func wave2dSportsExtractBalancedJSObj(src, marker string) map[string]any {
	idx := strings.Index(src, marker)
	if idx < 0 {
		return nil
	}
	pos := idx + len(marker)
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || (src[pos] != '=' && src[pos] != ':') {
		return nil
	}
	pos++
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || src[pos] != '{' {
		return nil
	}
	depth := 0
	inStr := false
	esc := false
	endCap := pos + 350_000
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := pos; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[pos : i+1]))
				if ok {
					return wave2dSportsMap(parsed)
				}
				return nil
			}
		}
	}
	return nil
}

func wave2dSportsExtractBalancedJSArrayAfter(src, marker string) []any {
	idx := strings.Index(src, marker)
	if idx < 0 {
		return nil
	}
	pos := idx + len(marker)
	for pos < len(src) && pos < idx+len(marker)+16 && src[pos] != '[' {
		pos++
	}
	if pos >= len(src) || src[pos] != '[' {
		return nil
	}
	depth := 0
	inStr := false
	esc := false
	endCap := pos + 250_000
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := pos; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[pos : i+1]))
				if ok {
					return wave2dSportsSlice(parsed)
				}
				return nil
			}
		}
	}
	return nil
}

func wave2dSportsExtractJSONLD(rawHTML string) []map[string]any {
	if rawHTML == "" || (indexFoldASCIIExtract(rawHTML, "ld+json") < 0 && indexFoldASCIIExtract(rawHTML, "ld&#x2b;json") < 0) {
		return nil
	}
	var out []map[string]any
	var push func(item any, depth int)
	push = func(item any, depth int) {
		if item == nil || depth > 12 || len(out) >= 40 {
			return
		}
		switch tv := item.(type) {
		case []any:
			for _, el := range tv {
				push(el, depth+1)
			}
		case map[string]any:
			out = append(out, tv)
			if graph, ok := tv["@graph"].([]any); ok {
				for _, g := range graph {
					push(g, depth+1)
				}
			}
		}
	}
	pos := 0
	for pos < len(rawHTML) && len(out) < 40 {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "script", func(attr string) bool {
			return IsJSONLDScriptAttr(attr) || (strings.IndexByte(attr, '&') >= 0 && IsJSONLDScriptAttr(stdhtml.UnescapeString(attr)))
		}, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		cs, ce, okC := findCloseTagLinearDeclHTML(rawHTML, "script", open.openEnd)
		if !okC {
			break
		}
		raw := strings.TrimSpace(rawHTML[open.openEnd:cs])
		pos = ce
		if raw != "" && len(raw) <= 1024*1024 {
			if p, okP := decodeJSONWithNumbers([]byte(raw)); okP {
				push(p, 0)
			}
		}
	}
	return out
}

// ── #193 MLB Stats API ──────────────────────────────────────────────────────────────────────────

func wave2dSportsFormatMLBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || wave2dSportsIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. Schedule: dates[].games[]
	if dates := wave2dSportsSlice(obj["dates"]); dates != nil {
		var games []map[string]any
		for _, dEl := range dates {
			dm := wave2dSportsMap(dEl)
			if dm == nil {
				continue
			}
			dateStr := wave2dSportsNormalizeDate(wave2dSportsPlain(dm["date"], 32))
			for _, gEl := range wave2dSportsSlice(dm["games"]) {
				gm := wave2dSportsMap(gEl)
				if gm == nil {
					continue
				}
				gmCopy := make(map[string]any, len(gm)+1)
				for k, v := range gm {
					gmCopy[k] = v
				}
				if dateStr != "" {
					gmCopy["_date"] = dateStr
				}
				games = append(games, gmCopy)
			}
		}
		if len(games) == 0 {
			return nil, false
		}
		total := len(games)
		var recs []map[string]any
		var rows [][]string
		for _, g := range games {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			gamePk := wave2dSportsPlain(g["gamePk"], 24)
			dateVal := wave2dSportsFirstNonEmpty(
				wave2dSportsNormalizeDate(wave2dSportsPlain(g["officialDate"], 32)),
				wave2dSportsPlain(g["_date"], 32),
			)
			status := ""
			if sm := wave2dSportsMap(g["status"]); sm != nil {
				status = wave2dSportsPlain(sm["detailedState"], 64)
			}
			venueName := ""
			if vm := wave2dSportsMap(g["venue"]); vm != nil {
				venueName = wave2dSportsPlain(vm["name"], 120)
			}
			teamsM := wave2dSportsMap(g["teams"])
			awayName, awayScore := wave2dSportsMLBTeamSide(wave2dSportsMap(teamsM["away"]))
			homeName, homeScore := wave2dSportsMLBTeamSide(wave2dSportsMap(teamsM["home"]))
			matchup := strings.TrimSpace(awayName + " @ " + homeName)
			if matchup == "@" {
				continue
			}
			scoreStr := "-"
			if awayScore != "" && homeScore != "" {
				scoreStr = awayScore + " - " + homeScore
			}
			rec := map[string]any{
				"source":  "mlb-statsapi",
				"matchup": matchup,
			}
			if gamePk != "" {
				rec["gamePk"] = gamePk
			}
			if dateVal != "" {
				rec["date"] = dateVal
			}
			if awayName != "" {
				rec["awayTeam"] = awayName
			}
			if awayScore != "" {
				rec["awayScore"] = awayScore
			}
			if homeName != "" {
				rec["homeTeam"] = homeName
			}
			if homeScore != "" {
				rec["homeScore"] = homeScore
			}
			if status != "" {
				rec["status"] = status
			}
			if venueName != "" {
				rec["venue"] = venueName
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dSportsFirstNonEmpty(dateVal, "-"),
				matchup,
				scoreStr,
				wave2dSportsFirstNonEmpty(status, "-"),
				wave2dSportsFirstNonEmpty(venueName, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		title := "MLB Schedule"
		if firstDate, ok := recs[0]["date"].(string); ok && firstDate != "" {
			title = "MLB Schedule — " + firstDate
		}
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Date", "Matchup", "Score", "Status", "Venue"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. Teams: teams[]
	if teams := wave2dSportsSlice(obj["teams"]); len(teams) > 0 {
		total := len(teams)
		var recs []map[string]any
		var rows [][]string
		for _, el := range teams {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			tm := wave2dSportsMap(el)
			if tm == nil {
				continue
			}
			name := wave2dSportsPlain(tm["name"], 140)
			if name == "" {
				continue
			}
			abbr := wave2dSportsPlain(tm["abbreviation"], 16)
			id := wave2dSportsPlain(tm["id"], 24)
			venue := ""
			if vm := wave2dSportsMap(tm["venue"]); vm != nil {
				venue = wave2dSportsPlain(vm["name"], 120)
			}
			league := ""
			if lm := wave2dSportsMap(tm["league"]); lm != nil {
				league = wave2dSportsPlain(lm["name"], 80)
			}
			division := ""
			if dm := wave2dSportsMap(tm["division"]); dm != nil {
				division = wave2dSportsPlain(dm["name"], 80)
			}
			firstYear := wave2dSportsValidYear4(wave2dSportsPlain(tm["firstYearOfPlay"], 16))
			rec := map[string]any{
				"source": "mlb-statsapi",
				"name":   name,
			}
			if id != "" {
				rec["id"] = id
			}
			if abbr != "" {
				rec["abbreviation"] = abbr
			}
			if league != "" {
				rec["league"] = league
			}
			if division != "" {
				rec["division"] = division
			}
			if venue != "" {
				rec["venue"] = venue
			}
			if firstYear != "" {
				rec["firstYearOfPlay"] = firstYear
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				name,
				wave2dSportsFirstNonEmpty(abbr, "-"),
				wave2dSportsFirstNonEmpty(division, league, "-"),
				wave2dSportsFirstNonEmpty(venue, "-"),
				wave2dSportsFirstNonEmpty(firstYear, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "MLB Teams"
		if len(recs) == 1 {
			if n, ok := recs[0]["name"].(string); ok && n != "" {
				title = n
			}
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Team", "Abbr", "Division", "Venue", "Est."}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Game Linescore: innings[] + teams.away/home
	if innings := wave2dSportsSlice(obj["innings"]); innings != nil {
		teamsM := wave2dSportsMap(obj["teams"])
		awayM := wave2dSportsMap(teamsM["away"])
		homeM := wave2dSportsMap(teamsM["home"])
		if awayM == nil && homeM == nil && len(innings) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, el := range innings {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			im := wave2dSportsMap(el)
			if im == nil {
				continue
			}
			num := wave2dSportsPlain(im["num"], 12)
			awayIn := wave2dSportsMap(im["away"])
			homeIn := wave2dSportsMap(im["home"])
			ar := wave2dSportsFirstNonEmpty(wave2dSportsPlain(awayIn["runs"], 8), "-")
			hr := wave2dSportsFirstNonEmpty(wave2dSportsPlain(homeIn["runs"], 8), "-")
			rec := map[string]any{
				"source": "mlb-statsapi",
				"inning": num,
				"away":   ar,
				"home":   hr,
			}
			recs = append(recs, rec)
			rows = append(rows, []string{num, ar, hr})
		}
		awayRuns := wave2dSportsPlain(awayM["runs"], 12)
		homeRuns := wave2dSportsPlain(homeM["runs"], 12)
		awayHits := wave2dSportsPlain(awayM["hits"], 12)
		homeHits := wave2dSportsPlain(homeM["hits"], 12)
		awayErr := wave2dSportsPlain(awayM["errors"], 12)
		homeErr := wave2dSportsPlain(homeM["errors"], 12)
		curInning := wave2dSportsPlain(obj["currentInningOrdinal"], 24)
		inningState := wave2dSportsPlain(obj["inningState"], 24)

		var blocks []string
		title := "MLB Game Linescore"
		blocks = append(blocks, "# "+title)
		var bullets []string
		if curInning != "" || inningState != "" {
			bullets = append(bullets, "- **Status**: "+strings.TrimSpace(inningState+" "+curInning))
		}
		if awayRuns != "" || homeRuns != "" {
			bullets = append(bullets, fmt.Sprintf("- **Totals**: Away %s R / %s H / %s E — Home %s R / %s H / %s E",
				wave2dSportsFirstNonEmpty(awayRuns, "0"),
				wave2dSportsFirstNonEmpty(awayHits, "0"),
				wave2dSportsFirstNonEmpty(awayErr, "0"),
				wave2dSportsFirstNonEmpty(homeRuns, "0"),
				wave2dSportsFirstNonEmpty(homeHits, "0"),
				wave2dSportsFirstNonEmpty(homeErr, "0")))
		}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(rows) > 0 {
			blocks = append(blocks, formatDeclarativeGFMTable([]string{"Inning", "Away", "Home"}, rows))
		}
		if len(recs) == 0 && len(bullets) == 0 {
			return nil, false
		}
		total := len(innings)
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(total > len(recs)),
		}, true
	}

	// 4. Standings: records[].teamRecords[]
	if recordsArr := wave2dSportsSlice(obj["records"]); len(recordsArr) > 0 {
		var allRows []map[string]any
		for _, rEl := range recordsArr {
			rm := wave2dSportsMap(rEl)
			if rm == nil {
				continue
			}
			divName := ""
			if dm := wave2dSportsMap(rm["division"]); dm != nil {
				divName = wave2dSportsPlain(dm["name"], 80)
			}
			for _, trEl := range wave2dSportsSlice(rm["teamRecords"]) {
				tr := wave2dSportsMap(trEl)
				if tr == nil {
					continue
				}
				clone := make(map[string]any, len(tr)+1)
				for k, v := range tr {
					clone[k] = v
				}
				if divName != "" {
					clone["_division"] = divName
				}
				allRows = append(allRows, clone)
			}
		}
		if len(allRows) == 0 {
			return nil, false
		}
		total := len(allRows)
		var recs []map[string]any
		var rows [][]string
		for _, tr := range allRows {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			teamName := ""
			if tm := wave2dSportsMap(tr["team"]); tm != nil {
				teamName = wave2dSportsPlain(tm["name"], 120)
			}
			if teamName == "" {
				continue
			}
			wins := wave2dSportsPlain(tr["wins"], 12)
			losses := wave2dSportsPlain(tr["losses"], 12)
			pct := wave2dSportsPlain(tr["winningPercentage"], 16)
			gb := wave2dSportsPlain(tr["gamesBack"], 16)
			div := wave2dSportsPlain(tr["_division"], 80)
			rec := map[string]any{
				"source": "mlb-statsapi",
				"team":   teamName,
				"wins":   wins,
				"losses": losses,
			}
			if div != "" {
				rec["division"] = div
			}
			if pct != "" {
				rec["pct"] = pct
			}
			if gb != "" {
				rec["gamesBack"] = gb
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				teamName,
				wave2dSportsFirstNonEmpty(div, "-"),
				wins,
				losses,
				wave2dSportsFirstNonEmpty(pct, "-"),
				wave2dSportsFirstNonEmpty(gb, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "MLB Standings",
			Markdown:  "# MLB Standings\n\n" + formatDeclarativeGFMTable([]string{"Team", "Division", "W", "L", "PCT", "GB"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 5. People / Players: people[]
	if people := wave2dSportsSlice(obj["people"]); len(people) > 0 {
		total := len(people)
		var recs []map[string]any
		var rows [][]string
		for _, el := range people {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			pm := wave2dSportsMap(el)
			if pm == nil {
				continue
			}
			name := wave2dSportsPlain(pm["fullName"], 140)
			if name == "" {
				continue
			}
			pos := ""
			if posM := wave2dSportsMap(pm["primaryPosition"]); posM != nil {
				pos = wave2dSportsPlain(posM["abbreviation"], 16)
			}
			team := ""
			if tm := wave2dSportsMap(pm["currentTeam"]); tm != nil {
				team = wave2dSportsPlain(tm["name"], 120)
			}
			num := wave2dSportsPlain(pm["primaryNumber"], 12)
			bdate := wave2dSportsNormalizeDate(wave2dSportsPlain(pm["birthDate"], 32))
			rec := map[string]any{
				"source": "mlb-statsapi",
				"name":   name,
			}
			if pos != "" {
				rec["position"] = pos
			}
			if team != "" {
				rec["team"] = team
			}
			if num != "" {
				rec["number"] = num
			}
			if bdate != "" {
				rec["birthDate"] = bdate
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				name,
				wave2dSportsFirstNonEmpty(num, "-"),
				wave2dSportsFirstNonEmpty(pos, "-"),
				wave2dSportsFirstNonEmpty(team, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "MLB Players"
		if len(recs) == 1 {
			if n, ok := recs[0]["name"].(string); ok && n != "" {
				title = n
			}
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Player", "#", "Pos", "Team"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(total > len(recs)),
		}, true
	}

	_ = origURL
	return nil, false
}

func wave2dSportsMLBTeamSide(side map[string]any) (name, score string) {
	if side == nil {
		return "", ""
	}
	if tm := wave2dSportsMap(side["team"]); tm != nil {
		name = wave2dSportsPlain(tm["name"], 120)
	}
	score = wave2dSportsPlain(side["score"], 12)
	return name, score
}

// ── #194 NHL Web API ────────────────────────────────────────────────────────────────────────────

func wave2dSportsFormatNHLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || wave2dSportsIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. Standings: standings[]
	if standings := wave2dSportsSlice(obj["standings"]); len(standings) > 0 {
		total := len(standings)
		var recs []map[string]any
		var rows [][]string
		for _, el := range standings {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			sm := wave2dSportsMap(el)
			if sm == nil {
				continue
			}
			teamName := wave2dSportsNHLDefaultText(sm["teamName"])
			placeName := wave2dSportsNHLDefaultText(sm["placeName"])
			abbrev := wave2dSportsNHLDefaultText(sm["teamAbbrev"])
			if teamName == "" {
				teamName = strings.TrimSpace(placeName)
			}
			if teamName == "" {
				continue
			}
			div := wave2dSportsPlain(sm["divisionName"], 64)
			gp := wave2dSportsPlain(sm["gamesPlayed"], 12)
			wins := wave2dSportsPlain(sm["wins"], 12)
			losses := wave2dSportsPlain(sm["losses"], 12)
			otl := wave2dSportsPlain(sm["otLosses"], 12)
			pts := wave2dSportsPlain(sm["points"], 12)
			gd := wave2dSportsPlain(sm["goalDifferential"], 12)
			rec := map[string]any{
				"source": "nhl-api",
				"team":   teamName,
			}
			if abbrev != "" {
				rec["abbrev"] = abbrev
			}
			if div != "" {
				rec["division"] = div
			}
			if gp != "" {
				rec["gamesPlayed"] = gp
			}
			if wins != "" {
				rec["wins"] = wins
			}
			if losses != "" {
				rec["losses"] = losses
			}
			if otl != "" {
				rec["otLosses"] = otl
			}
			if pts != "" {
				rec["points"] = pts
			}
			if gd != "" {
				rec["goalDiff"] = gd
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dSportsFirstNonEmpty(abbrev, teamName),
				teamName,
				wave2dSportsFirstNonEmpty(div, "-"),
				wave2dSportsFirstNonEmpty(gp, "-"),
				wave2dSportsFirstNonEmpty(wins, "-"),
				wave2dSportsFirstNonEmpty(losses, "-"),
				wave2dSportsFirstNonEmpty(otl, "-"),
				wave2dSportsFirstNonEmpty(pts, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		title := "NHL Standings"
		if dt := wave2dSportsNormalizeDate(wave2dSportsPlain(obj["standingsDateTimeUtc"], 48)); dt != "" {
			title = "NHL Standings — " + dt
		}
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Abbr", "Team", "Division", "GP", "W", "L", "OTL", "PTS"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. Schedule: gameWeek[].games[]
	if gameWeek := wave2dSportsSlice(obj["gameWeek"]); len(gameWeek) > 0 {
		var games []map[string]any
		for _, wEl := range gameWeek {
			wm := wave2dSportsMap(wEl)
			if wm == nil {
				continue
			}
			dayDate := wave2dSportsNormalizeDate(wave2dSportsPlain(wm["date"], 32))
			for _, gEl := range wave2dSportsSlice(wm["games"]) {
				gm := wave2dSportsMap(gEl)
				if gm == nil {
					continue
				}
				clone := make(map[string]any, len(gm)+1)
				for k, v := range gm {
					clone[k] = v
				}
				if dayDate != "" {
					clone["_date"] = dayDate
				}
				games = append(games, clone)
			}
		}
		if len(games) == 0 {
			return nil, false
		}
		total := len(games)
		var recs []map[string]any
		var rows [][]string
		for _, g := range games {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			awayM := wave2dSportsMap(g["awayTeam"])
			homeM := wave2dSportsMap(g["homeTeam"])
			awayAbbr := wave2dSportsFirstNonEmpty(wave2dSportsPlain(awayM["abbrev"], 16), wave2dSportsNHLDefaultText(awayM["placeName"]))
			homeAbbr := wave2dSportsFirstNonEmpty(wave2dSportsPlain(homeM["abbrev"], 16), wave2dSportsNHLDefaultText(homeM["placeName"]))
			if awayAbbr == "" && homeAbbr == "" {
				continue
			}
			awayScore := wave2dSportsPlain(awayM["score"], 12)
			homeScore := wave2dSportsPlain(homeM["score"], 12)
			state := wave2dSportsPlain(g["gameState"], 24)
			venue := wave2dSportsNHLDefaultText(g["venue"])
			dateVal := wave2dSportsFirstNonEmpty(wave2dSportsPlain(g["_date"], 32), wave2dSportsNormalizeDate(wave2dSportsPlain(g["startTimeUTC"], 48)))
			matchup := strings.TrimSpace(awayAbbr + " @ " + homeAbbr)
			score := "-"
			if awayScore != "" && homeScore != "" {
				score = awayScore + " - " + homeScore
			}
			rec := map[string]any{
				"source":  "nhl-api",
				"matchup": matchup,
			}
			if id := wave2dSportsPlain(g["id"], 24); id != "" {
				rec["id"] = id
			}
			if dateVal != "" {
				rec["date"] = dateVal
			}
			if state != "" {
				rec["gameState"] = state
			}
			if venue != "" {
				rec["venue"] = venue
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dSportsFirstNonEmpty(dateVal, "-"),
				matchup,
				score,
				wave2dSportsFirstNonEmpty(state, "-"),
				wave2dSportsFirstNonEmpty(venue, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "NHL Schedule",
			Markdown:  "# NHL Schedule\n\n" + formatDeclarativeGFMTable([]string{"Date", "Matchup", "Score", "State", "Venue"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Club Stats: skaters[] / goalies[]
	skaters := wave2dSportsSlice(obj["skaters"])
	goalies := wave2dSportsSlice(obj["goalies"])
	if len(skaters) > 0 || len(goalies) > 0 {
		total := len(skaters) + len(goalies)
		var recs []map[string]any
		var rows [][]string
		for _, el := range skaters {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			sm := wave2dSportsMap(el)
			if sm == nil {
				continue
			}
			fullName := strings.TrimSpace(wave2dSportsNHLDefaultText(sm["firstName"]) + " " + wave2dSportsNHLDefaultText(sm["lastName"]))
			if fullName == "" {
				continue
			}
			pos := wave2dSportsPlain(sm["positionCode"], 12)
			gp := wave2dSportsPlain(sm["gamesPlayed"], 12)
			g := wave2dSportsPlain(sm["goals"], 12)
			a := wave2dSportsPlain(sm["assists"], 12)
			pts := wave2dSportsPlain(sm["points"], 12)
			recs = append(recs, map[string]any{
				"source":      "nhl-api",
				"player":      fullName,
				"position":    pos,
				"gamesPlayed": gp,
				"goals":       g,
				"assists":     a,
				"points":      pts,
			})
			rows = append(rows, []string{fullName, wave2dSportsFirstNonEmpty(pos, "-"), wave2dSportsFirstNonEmpty(gp, "-"), wave2dSportsFirstNonEmpty(g, "0"), wave2dSportsFirstNonEmpty(a, "0"), wave2dSportsFirstNonEmpty(pts, "0")})
		}
		for _, el := range goalies {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			gm := wave2dSportsMap(el)
			if gm == nil {
				continue
			}
			fullName := strings.TrimSpace(wave2dSportsNHLDefaultText(gm["firstName"]) + " " + wave2dSportsNHLDefaultText(gm["lastName"]))
			if fullName == "" {
				continue
			}
			gp := wave2dSportsPlain(gm["gamesPlayed"], 12)
			wins := wave2dSportsPlain(gm["wins"], 12)
			sv := wave2dSportsPlain(gm["savePercentage"], 16)
			recs = append(recs, map[string]any{
				"source":         "nhl-api",
				"player":         fullName,
				"position":       "G",
				"gamesPlayed":    gp,
				"wins":           wins,
				"savePercentage": sv,
			})
			rows = append(rows, []string{fullName, "G", wave2dSportsFirstNonEmpty(gp, "-"), wave2dSportsFirstNonEmpty(wins, "0") + "W", "-", wave2dSportsFirstNonEmpty(sv, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		season := wave2dSportsPlain(obj["season"], 16)
		title := "NHL Club Stats"
		if season != "" {
			title = "NHL Club Stats (" + season + ")"
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Player", "Pos", "GP", "G", "A", "PTS / SV%"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 4. Gamecenter Landing: awayTeam + homeTeam + gameDate
	awayM := wave2dSportsMap(obj["awayTeam"])
	homeM := wave2dSportsMap(obj["homeTeam"])
	if awayM != nil && homeM != nil {
		awayName := strings.TrimSpace(wave2dSportsNHLDefaultText(awayM["placeName"]) + " " + wave2dSportsNHLDefaultText(awayM["name"]))
		homeName := strings.TrimSpace(wave2dSportsNHLDefaultText(homeM["placeName"]) + " " + wave2dSportsNHLDefaultText(homeM["name"]))
		awayAbbr := wave2dSportsPlain(awayM["abbrev"], 16)
		homeAbbr := wave2dSportsPlain(homeM["abbrev"], 16)
		if awayName == "" {
			awayName = awayAbbr
		}
		if homeName == "" {
			homeName = homeAbbr
		}
		if awayName == "" || homeName == "" {
			return nil, false
		}
		awayScore := wave2dSportsPlain(awayM["score"], 12)
		homeScore := wave2dSportsPlain(homeM["score"], 12)
		gameDate := wave2dSportsNormalizeDate(wave2dSportsPlain(obj["gameDate"], 32))
		venue := wave2dSportsNHLDefaultText(obj["venue"])
		state := wave2dSportsPlain(obj["gameState"], 24)
		title := awayName + " @ " + homeName
		if awayScore != "" && homeScore != "" {
			title = fmt.Sprintf("%s %s - %s %s", awayName, awayScore, homeScore, homeName)
		}
		var bullets []string
		if gameDate != "" {
			bullets = append(bullets, "- **Date**: "+gameDate)
		}
		if venue != "" {
			bullets = append(bullets, "- **Venue**: "+escapeDeclMarkdownBrackets(venue))
		}
		if state != "" {
			bullets = append(bullets, "- **State**: "+escapeDeclMarkdownBrackets(state))
		}
		md := "# " + escapeDeclMarkdownBrackets(title)
		if len(bullets) > 0 {
			md += "\n\n" + strings.Join(bullets, "\n")
		}
		rec := map[string]any{
			"source":    "nhl-api",
			"awayTeam":  awayName,
			"homeTeam":  homeName,
			"awayScore": awayScore,
			"homeScore": homeScore,
		}
		if gameDate != "" {
			rec["date"] = gameDate
		}
		if venue != "" {
			rec["venue"] = venue
		}
		if state != "" {
			rec["gameState"] = state
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: gameDate,
			Markdown:      md,
			Records:       []map[string]any{rec},
			Total:         wave2dSportsIntPtr(1),
			Returned:      wave2dSportsIntPtr(1),
			Truncated:     wave2dSportsBoolPtr(false),
		}, true
	}

	_ = origURL
	return nil, false
}

func wave2dSportsNHLDefaultText(v any) string {
	if s := wave2dSportsPlain(v, 140); s != "" {
		return s
	}
	if m := wave2dSportsMap(v); m != nil {
		return wave2dSportsPlain(m["default"], 140)
	}
	return ""
}

// ── #196 Strava Segments ────────────────────────────────────────────────────────────────────────

func wave2dSportsFormatStravaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || wave2dSportsIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave2dSportsPlain(obj["name"], 200)
	if name == "" || wave2dSportsIsGenericTitle(name) {
		return nil, false
	}
	id := wave2dSportsPlain(obj["id"], 32)
	actType := wave2dSportsPlain(obj["activity_type"], 40)
	city := wave2dSportsPlain(obj["city"], 80)
	state := wave2dSportsPlain(obj["state"], 80)
	country := wave2dSportsPlain(obj["country"], 80)
	created := wave2dSportsNormalizeDate(wave2dSportsPlain(obj["created_at"], 48))

	distStr := ""
	if d, ok := wave2dSportsFloatFromAny(obj["distance"]); ok && d > 0 {
		distStr = fmt.Sprintf("%.2f km (%.0f m)", d/1000.0, d)
	}
	avgGrade := ""
	if g, ok := wave2dSportsFloatFromAny(obj["average_grade"]); ok {
		avgGrade = fmt.Sprintf("%.1f%%", g)
	}
	maxGrade := ""
	if g, ok := wave2dSportsFloatFromAny(obj["maximum_grade"]); ok {
		maxGrade = fmt.Sprintf("%.1f%%", g)
	}
	elevGain := ""
	if eg, ok := wave2dSportsFloatFromAny(obj["total_elevation_gain"]); ok && eg >= 0 {
		elevGain = fmt.Sprintf("%.1f m", eg)
	}
	climbCat := wave2dSportsPlain(obj["climb_category"], 16)
	effortCount := wave2dSportsPlain(obj["effort_count"], 24)
	athleteCount := wave2dSportsPlain(obj["athlete_count"], 24)

	var locParts []string
	for _, p := range []string{city, state, country} {
		if p != "" {
			locParts = append(locParts, p)
		}
	}
	location := strings.Join(locParts, ", ")

	var bullets []string
	if actType != "" {
		bullets = append(bullets, "- **Activity Type**: "+escapeDeclMarkdownBrackets(actType))
	}
	if location != "" {
		bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(location))
	}
	if distStr != "" {
		bullets = append(bullets, "- **Distance**: "+distStr)
	}
	if avgGrade != "" {
		bullets = append(bullets, "- **Average Grade**: "+avgGrade)
	}
	if maxGrade != "" {
		bullets = append(bullets, "- **Max Grade**: "+maxGrade)
	}
	if elevGain != "" {
		bullets = append(bullets, "- **Elevation Gain**: "+elevGain)
	}
	if climbCat != "" {
		bullets = append(bullets, "- **Climb Category**: "+climbCat)
	}
	if effortCount != "" || athleteCount != "" {
		bullets = append(bullets, fmt.Sprintf("- **Community**: %s efforts by %s athletes",
			wave2dSportsFirstNonEmpty(effortCount, "0"),
			wave2dSportsFirstNonEmpty(athleteCount, "0")))
	}

	rec := map[string]any{
		"source": "strava-segments",
		"name":   name,
	}
	if id != "" {
		rec["id"] = id
	}
	if actType != "" {
		rec["activityType"] = actType
	}
	if location != "" {
		rec["location"] = location
	}
	if distStr != "" {
		rec["distance"] = distStr
	}
	if avgGrade != "" {
		rec["averageGrade"] = avgGrade
	}
	if elevGain != "" {
		rec["elevationGain"] = elevGain
	}
	if created != "" {
		rec["createdAt"] = created
	}

	md := "# " + escapeDeclMarkdownBrackets(name)
	if len(bullets) > 0 {
		md += "\n\n" + strings.Join(bullets, "\n")
	}
	_ = origURL
	return &DeclarativeFormattedDoc{
		Title:         name,
		Description:   location,
		PublishedTime: created,
		Markdown:      md,
		Records:       []map[string]any{rec},
		Total:         wave2dSportsIntPtr(1),
		Returned:      wave2dSportsIntPtr(1),
		Truncated:     wave2dSportsBoolPtr(false),
	}, true
}

func wave2dSportsExtractStravaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)

	nextData := wave2dSportsExtractNextData(rawHTML)
	var seg map[string]any
	if nextData != nil {
		if props := wave2dSportsMap(nextData["props"]); props != nil {
			if pp := wave2dSportsMap(props["pageProps"]); pp != nil {
				seg = wave2dSportsMap(pp["segment"])
			}
		}
	}

	name := ""
	actType := ""
	location := ""
	segID := ""
	distStr := ""
	avgGrade := ""
	elevGain := ""

	if seg != nil {
		segID = wave2dSportsPlain(seg["id"], 32)
		if meta := wave2dSportsMap(seg["metadata"]); meta != nil {
			name = wave2dSportsPlain(meta["name"], 200)
			actType = wave2dSportsPlain(meta["activityType"], 40)
		}
		if name == "" {
			name = wave2dSportsPlain(seg["name"], 200)
		}
		if sl := wave2dSportsMap(seg["startLocation"]); sl != nil {
			location = wave2dSportsPlain(sl["displayLocation"], 180)
		}
		if d, ok := wave2dSportsFloatFromAny(seg["distance"]); ok && d > 0 {
			distStr = fmt.Sprintf("%.2f km (%.0f m)", d/1000.0, d)
		}
		if g, ok := wave2dSportsFloatFromAny(wave2dSportsFirstNonEmpty(wave2dSportsPlain(seg["averageGrade"], 16), wave2dSportsPlain(seg["avgGrade"], 16))); ok {
			avgGrade = fmt.Sprintf("%.1f%%", g)
		}
		if eg, ok := wave2dSportsFloatFromAny(seg["elevationGain"]); ok && eg >= 0 {
			elevGain = fmt.Sprintf("%.1f m", eg)
		}
	}

	if name == "" && metaTitle != "" {
		cleaned := strings.TrimSpace(wave2dSportsRxStravaTitle.ReplaceAllString(metaTitle, ""))
		if cleaned != "" && !wave2dSportsIsGenericTitle(cleaned) {
			name = cleaned
		}
	}
	if name == "" && doc != nil {
		h1 := strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("h1"), 200))
		if h1 != "" && !wave2dSportsIsGenericTitle(h1) {
			name = h1
		}
	}
	if name == "" {
		return nil
	}

	var bullets []string
	if actType != "" {
		bullets = append(bullets, "- **Activity Type**: "+escapeDeclMarkdownBrackets(actType))
	}
	if location != "" {
		bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(location))
	}
	if distStr != "" {
		bullets = append(bullets, "- **Distance**: "+distStr)
	}
	if avgGrade != "" {
		bullets = append(bullets, "- **Average Grade**: "+avgGrade)
	}
	if elevGain != "" {
		bullets = append(bullets, "- **Elevation Gain**: "+elevGain)
	}
	if metaDesc != "" && len(bullets) == 0 {
		bullets = append(bullets, "- **Summary**: "+escapeDeclMarkdownBrackets(metaDesc))
	}

	rec := map[string]any{
		"source": "strava-segments",
		"name":   name,
	}
	if segID != "" {
		rec["id"] = segID
	}
	if actType != "" {
		rec["activityType"] = actType
	}
	if location != "" {
		rec["location"] = location
	}
	if distStr != "" {
		rec["distance"] = distStr
	}
	if avgGrade != "" {
		rec["averageGrade"] = avgGrade
	}

	md := "# " + escapeDeclMarkdownBrackets(name)
	if len(bullets) > 0 {
		md += "\n\n" + strings.Join(bullets, "\n")
	}
	canonURL := wave2dSportsValidHTTPS(baseURL)
	var links []string
	if canonURL != "" {
		links = []string{canonURL}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: wave2dSportsFirstNonEmpty(location, metaDesc),
		Markdown:    md,
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dSportsIntPtr(1),
		Returned:    wave2dSportsIntPtr(1),
		Truncated:   wave2dSportsBoolPtr(false),
	}
}

// ── #197 Slide Decks (SlideShare & SpeakerDeck) ─────────────────────────────────────────────────

func wave2dSportsFormatSpeakerDeckOEmbedJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || wave2dSportsIsGenericJSONError(obj) {
		return nil, false
	}
	title := wave2dSportsPlain(obj["title"], 240)
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil, false
	}
	author := wave2dSportsPlain(obj["author_name"], 140)
	authorURL := wave2dSportsValidHTTPS(wave2dSportsPlain(obj["author_url"], 400))
	provider := wave2dSportsFirstNonEmpty(wave2dSportsPlain(obj["provider_name"], 64), "Speaker Deck")
	width := wave2dSportsPlain(obj["width"], 16)
	height := wave2dSportsPlain(obj["height"], 16)
	ratio := wave2dSportsPlain(obj["ratio"], 24)

	playerURL := ""
	if htmlEmbed := jsonScalarToString(obj["html"]); htmlEmbed != "" {
		if m := wave2dSportsRxIframeSrc.FindStringSubmatch(htmlEmbed); len(m) == 2 {
			playerURL = wave2dSportsValidHTTPS(m[1])
		}
	}

	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if authorURL != "" {
		bullets = append(bullets, "- **Author URL**: "+authorURL)
	}
	bullets = append(bullets, "- **Provider**: "+escapeDeclMarkdownBrackets(provider))
	if width != "" && height != "" {
		bullets = append(bullets, fmt.Sprintf("- **Dimensions**: %sx%s", width, height))
	}
	if ratio != "" {
		bullets = append(bullets, "- **Aspect Ratio**: "+ratio)
	}
	if playerURL != "" {
		bullets = append(bullets, "- **Player Embed**: "+playerURL)
	}

	rec := map[string]any{
		"source":   "slide-decks",
		"platform": "speakerdeck",
		"title":    title,
	}
	if author != "" {
		rec["author"] = author
	}
	if authorURL != "" {
		rec["authorUrl"] = authorURL
	}
	if playerURL != "" {
		rec["playerUrl"] = playerURL
	}

	var links []string
	for _, lk := range []string{wave2dSportsValidHTTPS(origURL), authorURL, playerURL} {
		if lk != "" {
			links = append(links, lk)
		}
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Author:    author,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dSportsIntPtr(1),
		Returned:  wave2dSportsIntPtr(1),
		Truncated: wave2dSportsBoolPtr(false),
	}, true
}

func wave2dSportsExtractSlideShareHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)

	nextData := wave2dSportsExtractNextData(rawHTML)
	var ss map[string]any
	if nextData != nil {
		if props := wave2dSportsMap(nextData["props"]); props != nil {
			if pp := wave2dSportsMap(props["pageProps"]); pp != nil {
				ss = wave2dSportsMap(pp["slideshow"])
			}
		}
	}

	title := ""
	desc := ""
	author := ""
	totalSlides := ""
	createdAt := ""
	canonURL := ""
	var slideTranscripts []string

	if ss != nil {
		title = wave2dSportsPlain(ss["title"], 240)
		desc = wave2dSportsPlain(ss["description"], 600)
		author = wave2dSportsPlain(ss["username"], 120)
		totalSlides = wave2dSportsPlain(ss["totalSlides"], 16)
		createdAt = wave2dSportsNormalizeDate(wave2dSportsPlain(ss["createdAt"], 48))
		canonURL = wave2dSportsValidHTTPS(wave2dSportsPlain(ss["canonicalUrl"], 400))

		switch tr := ss["transcript"].(type) {
		case string:
			for _, line := range strings.Split(tr, "\n") {
				clean := strings.TrimSpace(SanitizeSchemaPlainField(line, 400))
				if clean != "" {
					slideTranscripts = append(slideTranscripts, clean)
				}
			}
		case []any:
			for _, item := range tr {
				var txt string
				if im := wave2dSportsMap(item); im != nil {
					txt = wave2dSportsFirstNonEmpty(wave2dSportsPlain(im["text"], 400), wave2dSportsPlain(im["content"], 400))
				} else {
					txt = wave2dSportsPlain(item, 400)
				}
				if txt != "" {
					slideTranscripts = append(slideTranscripts, txt)
				}
			}
		}
	}

	if title == "" {
		title = wave2dSportsFirstNonEmpty(metaTitle, SanitizeSchemaPlainField(doc.Text("h1"), 240))
	}
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}
	if desc == "" {
		desc = metaDesc
	}
	if canonURL == "" {
		canonURL = wave2dSportsValidHTTPS(baseURL)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if totalSlides != "" {
		bullets = append(bullets, "- **Total Slides**: "+totalSlides)
	}
	if createdAt != "" {
		bullets = append(bullets, "- **Published**: "+createdAt)
	}
	if canonURL != "" {
		bullets = append(bullets, "- **URL**: "+canonURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var recs []map[string]any
	totalTranscript := len(slideTranscripts)
	if len(slideTranscripts) > 0 {
		var trLines []string
		for i, line := range slideTranscripts {
			if i >= wave2dSportsMaxRecords {
				break
			}
			trLines = append(trLines, fmt.Sprintf("- **Slide %d**: %s", i+1, escapeDeclMarkdownBrackets(line)))
			recs = append(recs, map[string]any{
				"source":   "slide-decks",
				"platform": "slideshare",
				"slide":    i + 1,
				"text":     line,
			})
		}
		blocks = append(blocks, "## Transcript\n\n"+strings.Join(trLines, "\n"))
	} else {
		recs = append(recs, map[string]any{
			"source":   "slide-decks",
			"platform": "slideshare",
			"title":    title,
			"author":   author,
		})
		totalTranscript = 1
	}

	var links []string
	if canonURL != "" {
		links = []string{canonURL}
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: createdAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dSportsIntPtr(totalTranscript),
		Returned:      wave2dSportsIntPtr(len(recs)),
		Truncated:     wave2dSportsBoolPtr(totalTranscript > len(recs)),
	}
}

func wave2dSportsExtractSpeakerDeckHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)
	title := wave2dSportsFirstNonEmpty(
		metaTitle,
		SanitizeSchemaPlainField(doc.Text("h1"), 240),
		SanitizeSchemaPlainField(doc.Text("title"), 240),
	)
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}

	oembedURL := ""
	if doc != nil {
		for _, lk := range doc.Select("link", 48) {
			if strings.Contains(strings.ToLower(lk.AttrOrEmpty("type")), "oembed") {
				if u := wave2dSportsValidHTTPS(lk.AttrOrEmpty("href")); u != "" {
					oembedURL = u
					break
				}
			}
		}
	}

	var transcripts []string
	if doc != nil {
		for _, el := range doc.Select("[class*=\"transcript\"] li, [class*=\"transcript\"] p, .transcript-slide", 60) {
			txt := strings.TrimSpace(SanitizeSchemaPlainField(el.Text(), 400))
			if txt != "" {
				transcripts = append(transcripts, txt)
			}
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if oembedURL != "" {
		bullets = append(bullets, "- **oEmbed**: "+oembedURL)
	}
	if canon := wave2dSportsValidHTTPS(baseURL); canon != "" {
		bullets = append(bullets, "- **URL**: "+canon)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}

	var recs []map[string]any
	total := len(transcripts)
	if len(transcripts) > 0 {
		var trLines []string
		for i, t := range transcripts {
			if i >= wave2dSportsMaxRecords {
				break
			}
			trLines = append(trLines, fmt.Sprintf("- **Slide %d**: %s", i+1, escapeDeclMarkdownBrackets(t)))
			recs = append(recs, map[string]any{
				"source":   "slide-decks",
				"platform": "speakerdeck",
				"slide":    i + 1,
				"text":     t,
			})
		}
		blocks = append(blocks, "## Transcript\n\n"+strings.Join(trLines, "\n"))
	} else {
		if metaDesc == "" && oembedURL == "" {
			return nil
		}
		recs = append(recs, map[string]any{
			"source":    "slide-decks",
			"platform":  "speakerdeck",
			"title":     title,
			"oembedUrl": oembedURL,
		})
		total = 1
	}

	var links []string
	for _, lk := range []string{wave2dSportsValidHTTPS(baseURL), oembedURL} {
		if lk != "" {
			links = append(links, lk)
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(total),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(total > len(recs)),
	}
}

// ── #198 Public Share Links ─────────────────────────────────────────────────────────────────────

func wave2dSportsFormatPublicShareCSV(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if trimmed == "" {
		return nil, false
	}
	lowProbe := strings.ToLower(sliceRunesMax(trimmed, 1024))
	if strings.HasPrefix(lowProbe, "<!doctype") ||
		strings.HasPrefix(lowProbe, "<html") ||
		strings.HasPrefix(lowProbe, "{") ||
		strings.HasPrefix(lowProbe, "[") ||
		strings.Contains(lowProbe, "<title>sign in") ||
		strings.Contains(lowProbe, "you need permission") {
		return nil, false
	}

	reader := csv.NewReader(strings.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	var headers []string
	var dataRows [][]string
	totalDataRows := 0

	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(headers) == 0 {
				return nil, false
			}
			break
		}
		nonEmpty := false
		for _, cell := range rec {
			if strings.TrimSpace(cell) != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			continue
		}
		if len(headers) == 0 {
			for i, h := range rec {
				if i >= 20 {
					break
				}
				clean := wave2dSportsEscapeCell(h)
				if clean == "" {
					clean = fmt.Sprintf("col_%d", i+1)
				}
				headers = append(headers, clean)
			}
			continue
		}
		totalDataRows++
		if len(dataRows) < wave2dSportsMaxRecords {
			row := make([]string, len(headers))
			for i := range headers {
				if i < len(rec) {
					row[i] = wave2dSportsEscapeCell(rec[i])
				}
			}
			dataRows = append(dataRows, row)
		}
	}
	if len(headers) == 0 || totalDataRows == 0 {
		return nil, false
	}

	var recs []map[string]any
	for _, row := range dataRows {
		m := make(map[string]any, len(headers)+1)
		m["source"] = "public-share-links"
		for i, h := range headers {
			if row[i] != "" {
				m[h] = row[i]
			}
		}
		recs = append(recs, m)
	}

	title := "Google Sheets CSV"
	if sid := strings.TrimSpace(params["sheetId"]); sid != "" {
		title = "Google Sheet " + sid
	}
	truncated := totalDataRows > len(recs)
	var links []string
	if u := wave2dSportsValidHTTPS(origURL); u != "" {
		links = []string{u}
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable(headers, dataRows),
		Links:     links,
		Records:   recs,
		Total:     wave2dSportsIntPtr(totalDataRows),
		Returned:  wave2dSportsIntPtr(len(recs)),
		Truncated: wave2dSportsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dSportsTransformShareURL(rawURL string) (canonical string, platform string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	switch {
	case host == "docs.google.com":
		platform = "google-docs"
		if strings.HasPrefix(u.Path, "/spreadsheets/d/") {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 3 && parts[2] != "" && parts[2] != "e" {
				return "https://docs.google.com/spreadsheets/d/" + parts[2] + "/gviz/tq?tqx=out:csv", "google-sheets"
			}
		}
		return wave2dSportsValidHTTPS(rawURL), platform
	case host == "dropbox.com" || host == "www.dropbox.com":
		q := u.Query()
		q.Set("dl", "1")
		u.RawQuery = q.Encode()
		u.Fragment = ""
		return wave2dSportsValidHTTPS(u.String()), "dropbox"
	case host == "box.com" || host == "app.box.com":
		return wave2dSportsValidHTTPS(rawURL), "box"
	case host == "onedrive.live.com" || host == "1drv.ms":
		return wave2dSportsValidHTTPS(rawURL), "onedrive"
	default:
		return wave2dSportsValidHTTPS(rawURL), "share"
	}
}

func wave2dSportsExtractPublicShareHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)

	rawTitle := wave2dSportsFirstNonEmpty(metaTitle, SanitizeSchemaPlainField(doc.Text("title"), 240))
	cleanTitle := strings.TrimSpace(wave2dSportsRxGoogleSuffix.ReplaceAllString(rawTitle, ""))
	if cleanTitle == "" || wave2dSportsIsGenericTitle(cleanTitle) {
		if doc != nil {
			h1 := strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("h1"), 240))
			if h1 != "" && !wave2dSportsIsGenericTitle(h1) {
				cleanTitle = h1
			}
		}
	}

	canonURL, platform := wave2dSportsTransformShareURL(baseURL)
	extractInput := rawHTML
	if doc != nil {
		if mainHTML := doc.HTML("main"); len(mainHTML) > 120 {
			extractInput = mainHTML
		} else if artHTML := doc.HTML("article"); len(artHTML) > 120 {
			extractInput = artHTML
		}
	}
	if len(extractInput) > 256*1024 {
		extractInput = extractInput[:256*1024]
	}
	ext := ExtractHTMLDocumentFull(extractInput, FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: true,
		IncludeImages:   false,
		IsFragment:      true,
	})
	bodyMD := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))

	// Also extract bounded table rows if present (e.g. Google Sheets /htmlview)
	var recs []map[string]any
	if doc != nil {
		if tbl := doc.First("table"); tbl != nil {
			tRows := tbl.TableRows()
			if len(tRows) > 1 {
				hdrs := tRows[0]
				for rIdx := 1; rIdx < len(tRows) && len(recs) < wave2dSportsMaxRecords; rIdx++ {
					m := map[string]any{
						"source":   "public-share-links",
						"platform": platform,
					}
					for cIdx, h := range hdrs {
						if cIdx < len(tRows[rIdx]) && strings.TrimSpace(tRows[rIdx][cIdx]) != "" {
							key := wave2dSportsFirstNonEmpty(wave2dSportsPlain(h, 48), fmt.Sprintf("col_%d", cIdx+1))
							m[key] = wave2dSportsPlain(tRows[rIdx][cIdx], 180)
						}
					}
					recs = append(recs, m)
				}
			}
		}
	}

	if cleanTitle == "" && bodyMD == "" && metaDesc == "" {
		return nil
	}
	if cleanTitle == "" {
		cleanTitle = "Shared Document"
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(cleanTitle))
	var bullets []string
	if platform != "" {
		bullets = append(bullets, "- **Platform**: "+platform)
	}
	if canonURL != "" {
		bullets = append(bullets, "- **Share URL**: "+canonURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		blocks = append(blocks, sliceRunesMax(bodyMD, 12000))
	} else if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}

	if len(recs) == 0 {
		recs = []map[string]any{
			{
				"source":   "public-share-links",
				"platform": platform,
				"title":    cleanTitle,
				"shareUrl": canonURL,
			},
		}
	}
	var links []string
	if canonURL != "" {
		links = []string{canonURL}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(len(recs)),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(false),
	}
}

// ── #199 Public Forms (Typeform & Jotform) ──────────────────────────────────────────────────────

func wave2dSportsFormatTypeformJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || wave2dSportsIsGenericJSONError(obj) {
		return nil, false
	}
	// Typeform API errors often use {"code":"FORM_NOT_FOUND","description":"..."} without title/fields.
	if _, hasCode := obj["code"]; hasCode && obj["fields"] == nil && obj["title"] == nil {
		return nil, false
	}
	title := wave2dSportsPlain(obj["title"], 240)
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil, false
	}
	formID := wave2dSportsPlain(obj["id"], 48)
	formType := wave2dSportsPlain(obj["type"], 32)
	lang := ""
	if settings := wave2dSportsMap(obj["settings"]); settings != nil {
		lang = wave2dSportsPlain(settings["language"], 16)
	}
	fields := wave2dSportsSlice(obj["fields"])
	total := len(fields)
	var recs []map[string]any
	var rows [][]string

	for _, fEl := range fields {
		if len(recs) >= wave2dSportsMaxRecords {
			break
		}
		fm := wave2dSportsMap(fEl)
		if fm == nil {
			continue
		}
		fid := wave2dSportsPlain(fm["id"], 48)
		ftitle := wave2dSportsPlain(fm["title"], 200)
		ftype := wave2dSportsPlain(fm["type"], 48)
		if ftitle == "" {
			continue
		}
		required := false
		if valM := wave2dSportsMap(fm["validations"]); valM != nil {
			if req, ok := valM["required"].(bool); ok {
				required = req
			}
		}
		var choices []string
		if props := wave2dSportsMap(fm["properties"]); props != nil {
			for _, cEl := range wave2dSportsSlice(props["choices"]) {
				if cm := wave2dSportsMap(cEl); cm != nil {
					if lbl := wave2dSportsPlain(cm["label"], 80); lbl != "" {
						choices = append(choices, lbl)
					}
				}
			}
		}
		rec := map[string]any{
			"source":   "public-forms",
			"platform": "typeform",
			"title":    ftitle,
			"type":     ftype,
			"required": required,
		}
		if fid != "" {
			rec["id"] = fid
		}
		if len(choices) > 0 {
			rec["choices"] = choices
		}
		recs = append(recs, rec)
		reqCell := "no"
		if required {
			reqCell = "yes"
		}
		rows = append(rows, []string{
			ftitle,
			wave2dSportsFirstNonEmpty(ftype, "-"),
			reqCell,
			wave2dSportsFirstNonEmpty(strings.Join(choices, ", "), "-"),
		})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if formID != "" {
		bullets = append(bullets, "- **Form ID**: "+formID)
	}
	if formType != "" {
		bullets = append(bullets, "- **Type**: "+formType)
	}
	if lang != "" {
		bullets = append(bullets, "- **Language**: "+lang)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Fields\n\n"+formatDeclarativeGFMTable([]string{"Question", "Type", "Required", "Choices"}, rows))
	} else {
		recs = []map[string]any{
			{
				"source":   "public-forms",
				"platform": "typeform",
				"id":       formID,
				"title":    title,
			},
		}
		total = 1
	}

	truncated := total > len(recs)
	var links []string
	if u := wave2dSportsValidHTTPS(origURL); u != "" {
		links = []string{u}
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2dSportsIntPtr(total),
		Returned:  wave2dSportsIntPtr(len(recs)),
		Truncated: wave2dSportsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dSportsExtractTypeformHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if rd := wave2dSportsExtractBalancedJSObj(rawHTML, "rendererData"); rd != nil {
		if form := wave2dSportsMap(rd["form"]); form != nil {
			if doc, ok := wave2dSportsFormatTypeformJSON(form, baseURL); ok && doc != nil {
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       doc.Title,
					Markdown:    doc.Markdown,
					Links:       doc.Links,
					Records:     doc.Records,
					Total:       doc.Total,
					Returned:    doc.Returned,
					Truncated:   doc.Truncated,
					NextCursor:  doc.NextCursor,
				}
			}
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)
	title := wave2dSportsFirstNonEmpty(metaTitle, SanitizeSchemaPlainField(doc.Text("title"), 220))
	if title == "" || wave2dSportsIsGenericTitle(title) || metaDesc == "" {
		return nil
	}
	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + metaDesc,
		Links:       links,
		Records: []map[string]any{
			{"source": "public-forms", "platform": "typeform", "title": title},
		},
		Total:     wave2dSportsIntPtr(1),
		Returned:  wave2dSportsIntPtr(1),
		Truncated: wave2dSportsBoolPtr(false),
	}
}

func wave2dSportsExtractJotformHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)
	h1 := ""
	if doc != nil {
		if h := doc.First("h1.form-header, h1"); h != nil {
			h1 = strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
		}
	}
	title := wave2dSportsFirstNonEmpty(h1, metaTitle, SanitizeSchemaPlainField(doc.Text("title"), 220))
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	seenLabel := make(map[string]bool)

	// 1. Try JotForm.paymentExtrasOnTheFly([...]) JSON definitions
	if arr := wave2dSportsExtractBalancedJSArrayAfter(rawHTML, "JotForm.paymentExtrasOnTheFly"); len(arr) > 0 {
		for _, el := range arr {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			fm := wave2dSportsMap(el)
			if fm == nil {
				continue
			}
			lbl := wave2dSportsFirstNonEmpty(wave2dSportsPlain(fm["text"], 180), wave2dSportsPlain(fm["name"], 120))
			if lbl == "" || seenLabel[lbl] {
				continue
			}
			seenLabel[lbl] = true
			ftype := wave2dSportsPlain(fm["type"], 64)
			req := strings.EqualFold(wave2dSportsPlain(fm["required"], 16), "Yes")
			recs = append(recs, map[string]any{
				"source":   "public-forms",
				"platform": "jotform",
				"label":    lbl,
				"type":     ftype,
				"required": req,
			})
			reqStr := "no"
			if req {
				reqStr = "yes"
			}
			rows = append(rows, []string{lbl, wave2dSportsFirstNonEmpty(ftype, "-"), reqStr})
		}
	}

	// 2. Supplement or fallback to <label class="form-label"> DOM nodes
	if len(recs) == 0 && doc != nil {
		for _, lblNode := range doc.Select("label.form-label", 60) {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			txt := strings.TrimSpace(strings.TrimSuffix(SanitizeSchemaPlainField(lblNode.Text(), 180), "*"))
			if txt == "" || seenLabel[txt] {
				continue
			}
			seenLabel[txt] = true
			recs = append(recs, map[string]any{
				"source":   "public-forms",
				"platform": "jotform",
				"label":    txt,
			})
			rows = append(rows, []string{txt, "field", "-"})
		}
	}

	if len(recs) == 0 {
		return nil
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}
	blocks = append(blocks, "## Fields\n\n"+formatDeclarativeGFMTable([]string{"Field", "Type", "Required"}, rows))

	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(len(recs)),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(false),
	}
}

// ── #200 Public Booking (Calendly & Acuity Scheduling) ──────────────────────────────────────────

func wave2dSportsFormatCalendlyJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	if arr := wave2dSportsSlice(parsed); arr != nil {
		items = arr
	} else if obj := wave2dSportsMap(parsed); obj != nil {
		if wave2dSportsIsGenericJSONError(obj) {
			return nil, false
		}
		if msg := wave2dSportsPlain(obj["message"], 80); strings.EqualFold(msg, "not found") {
			return nil, false
		}
		// Reject unavailability_reason error-only JSON (e.g. profile_no_active).
		if ur, hasUR := obj["unavailability_reason"]; hasUR && ur != nil {
			return nil, false
		}
		if et := wave2dSportsSlice(obj["event_types"]); et != nil {
			items = et
		} else if name := wave2dSportsPlain(obj["name"], 160); name != "" {
			// Single profile payload
			slug := wave2dSportsPlain(obj["slug"], 120)
			tz := wave2dSportsPlain(obj["timezone"], 64)
			desc := wave2dSportsPlain(obj["description"], 400)
			ownerType := wave2dSportsPlain(obj["owner_type"], 40)
			var bullets []string
			if slug != "" {
				bullets = append(bullets, "- **Profile Slug**: "+escapeDeclMarkdownBrackets(slug))
			}
			if tz != "" {
				bullets = append(bullets, "- **Timezone**: "+escapeDeclMarkdownBrackets(tz))
			}
			if ownerType != "" {
				bullets = append(bullets, "- **Owner Type**: "+escapeDeclMarkdownBrackets(ownerType))
			}
			md := "# " + escapeDeclMarkdownBrackets(name)
			if len(bullets) > 0 {
				md += "\n\n" + strings.Join(bullets, "\n")
			}
			if desc != "" {
				md += "\n\n" + desc
			}
			return &DeclarativeFormattedDoc{
				Title:       name,
				Description: desc,
				Markdown:    md,
				Records: []map[string]any{
					{
						"source":   "public-booking",
						"platform": "calendly",
						"name":     name,
						"slug":     slug,
						"timezone": tz,
					},
				},
				Total:     wave2dSportsIntPtr(1),
				Returned:  wave2dSportsIntPtr(1),
				Truncated: wave2dSportsBoolPtr(false),
			}, true
		}
	}

	if len(items) == 0 {
		return nil, false
	}
	total := len(items)
	var recs []map[string]any
	var rows [][]string
	for _, el := range items {
		if len(recs) >= wave2dSportsMaxRecords {
			break
		}
		em := wave2dSportsMap(el)
		if em == nil {
			continue
		}
		if ur, hasUR := em["unavailability_reason"]; hasUR && ur != nil {
			continue
		}
		name := wave2dSportsPlain(em["name"], 160)
		if name == "" {
			continue
		}
		slug := wave2dSportsPlain(em["slug"], 120)
		uuid := wave2dSportsPlain(em["uuid"], 64)
		desc := wave2dSportsPlain(em["description"], 240)
		dur := wave2dSportsPlain(em["duration"], 16)
		rec := map[string]any{
			"source":   "public-booking",
			"platform": "calendly",
			"name":     name,
		}
		if slug != "" {
			rec["slug"] = slug
		}
		if uuid != "" {
			rec["uuid"] = uuid
		}
		if dur != "" {
			rec["duration"] = dur
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			name,
			wave2dSportsFirstNonEmpty(slug, "-"),
			wave2dSportsFirstNonEmpty(dur, "-"),
			wave2dSportsFirstNonEmpty(desc, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	profile := strings.TrimSpace(params["profile"])
	title := "Calendly Event Types"
	if profile != "" {
		title = "Calendly — " + profile
	}
	truncated := total > len(recs)
	var links []string
	if u := wave2dSportsValidHTTPS(origURL); u != "" {
		links = []string{u}
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Event Type", "Slug", "Duration", "Description"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dSportsIntPtr(total),
		Returned:  wave2dSportsIntPtr(len(recs)),
		Truncated: wave2dSportsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dSportsExtractBookingHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)

	h1 := ""
	if doc != nil {
		h1 = strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("h1"), 200))
	}
	title := wave2dSportsFirstNonEmpty(metaTitle, h1, SanitizeSchemaPlainField(doc.Text("title"), 200))
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	if doc != nil {
		for _, el := range doc.Select(".select-item, .appointment-type-name, [data-testid=\"event-type\"]", 40) {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			txt := strings.TrimSpace(SanitizeSchemaPlainField(el.Text(), 180))
			if txt == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "public-booking",
				"name":   txt,
			})
			rows = append(rows, []string{txt})
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if metaDesc != "" {
		blocks = append(blocks, metaDesc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Available Booking Types\n\n"+formatDeclarativeGFMTable([]string{"Service"}, rows))
	} else if metaDesc == "" {
		return nil
	}
	if len(recs) == 0 {
		recs = []map[string]any{
			{
				"source": "public-booking",
				"title":  title,
			},
		}
	}
	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: metaDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dSportsIntPtr(len(recs)),
		Returned:    wave2dSportsIntPtr(len(recs)),
		Truncated:   wave2dSportsBoolPtr(false),
	}
}

// ── Shared News/Sports HTML Fallback (#193 MLB, #194 NHL) ───────────────────────────────────────

func wave2dSportsExtractGenericNewsSportsHTML(rawHTML, baseURL, extractorID, league string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dSportsMaxHTMLBytes)
	metaTitle, metaDesc, _ := wave2dSportsExtractMeta(doc)
	lds := wave2dSportsExtractJSONLD(rawHTML)

	ldTitle := ""
	ldDesc := ""
	ldDate := ""
	for _, ld := range lds {
		t := strings.ToLower(jsonLDTypeStringDeclHTML(ld))
		if strings.Contains(t, "article") || strings.Contains(t, "sportsevent") || strings.Contains(t, "sportsteam") {
			ldTitle = wave2dSportsFirstNonEmpty(wave2dSportsPlain(ld["headline"], 220), wave2dSportsPlain(ld["name"], 220))
			ldDesc = wave2dSportsPlain(ld["description"], 400)
			ldDate = wave2dSportsNormalizeDate(wave2dSportsFirstNonEmpty(wave2dSportsPlain(ld["datePublished"], 48), wave2dSportsPlain(ld["startDate"], 48)))
			if ldTitle != "" {
				break
			}
		}
	}

	h1 := ""
	if doc != nil {
		h1 = strings.TrimSpace(SanitizeSchemaPlainField(doc.Text("h1"), 220))
	}
	title := wave2dSportsFirstNonEmpty(ldTitle, metaTitle, h1, SanitizeSchemaPlainField(doc.Text("title"), 220))
	if title == "" || wave2dSportsIsGenericTitle(title) {
		return nil
	}
	desc := wave2dSportsFirstNonEmpty(ldDesc, metaDesc)

	extractInput := rawHTML
	if doc != nil {
		if mainHTML := doc.HTML("main"); len(mainHTML) > 120 {
			extractInput = mainHTML
		} else if artHTML := doc.HTML("article"); len(artHTML) > 120 {
			extractInput = artHTML
		}
	}
	if len(extractInput) > 256*1024 {
		extractInput = extractInput[:256*1024]
	}
	ext := ExtractHTMLDocumentFull(extractInput, FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: true,
		IncludeImages:   false,
		IsFragment:      true,
	})
	bodyMD := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))
	if bodyMD == "" && desc == "" {
		return nil
	}
	md := "# " + escapeDeclMarkdownBrackets(title)
	if desc != "" {
		md += "\n\n" + desc
	}
	if bodyMD != "" {
		md += "\n\n" + sliceRunesMax(bodyMD, 12000)
	}
	var links []string
	if u := wave2dSportsValidHTTPS(baseURL); u != "" {
		links = []string{u}
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		PublishedTime: ldDate,
		Markdown:      md,
		Links:         links,
		Records: []map[string]any{
			{
				"source": extractorID,
				"league": league,
				"title":  title,
			},
		},
		Total:     wave2dSportsIntPtr(1),
		Returned:  wave2dSportsIntPtr(1),
		Truncated: wave2dSportsBoolPtr(false),
	}
}
