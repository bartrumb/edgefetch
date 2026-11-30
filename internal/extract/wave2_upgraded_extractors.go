package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	wave2UpgradedMaxHTMLBytes = 2 * 1024 * 1024
	wave2UpgradedMaxJSONBytes = 4 * 1024 * 1024
	wave2UpgradedMaxRecords   = 25
)

var (
	wave2UpgradedRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|uh-oh|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden)(?:\b|$)`)
	wave2UpgradedRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave2UpgradedRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2UpgradedRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|product\s+details|item\s+details|target|costco|sam'?s\s+club|opentable|resy(?:\s*\|\s*right\s+this\s+way)?|toast|brokercheck|pacer(?:\s+case\s+locator)?|espn|ncaa)$`)
	wave2UpgradedRxTargetTCIN    = newLazyRegexp(`(?i)/-/A-(\d{5,12})(?:[/?#]|$)`)
	wave2UpgradedRxTargetBrand   = newLazyRegexp(`"primary_brand"\s*:\s*\{\s*"name"\s*:\s*"([^"]{1,120})"`)
	wave2UpgradedRxTargetPrice   = newLazyRegexp(`"formatted_current_price"\s*:\s*"([^"]{1,40})"`)
	wave2UpgradedRxTargetRetail  = newLazyRegexp(`"current_retail"\s*:\s*([0-9]+(?:\.[0-9]{1,2})?)`)
	wave2UpgradedRxPriceNum      = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|CHF|JPY|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave2UpgradedRxCurrency3     = newLazyRegexp(`^[A-Z]{3}$`)
	wave2UpgradedRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave2UpgradedRxLoginHeading  = newLazyRegexp(`(?i)^(?:log\s*in|sign\s+in|pacer:\s*login|authentication\s+required)(?:\b|$)`)
	wave2UpgradedRxHeaderStrip   = newLazyRegexp(`(?is)<header\b[^>]*>.*?</header>|<nav\b[^>]*>.*?</nav>|<footer\b[^>]*>.*?</footer>`)
	wave2UpgradedRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
)

// registerBuiltinHTMLModesWave2UpgradedExtractors registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave2UpgradedExtractors() {
	for _, mode := range []string{
		"costco_sams_club_html",
		"dining_reservations_html",
		"target_html",
		"ncaa_espn_html",
		"finra_brokercheck_html",
		"pacer_case_locator_html",
		"state_court_portals_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave2UpgradedRunHTMLModeCore(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave2UpgradedHTMLMode reports whether mode is one of the 7 upgraded Wave 2 HTML extractors.
func IsWave2UpgradedHTMLMode(mode string) bool {
	switch mode {
	case "costco_sams_club_html",
		"dining_reservations_html",
		"target_html",
		"ncaa_espn_html",
		"finra_brokercheck_html",
		"pacer_case_locator_html",
		"state_court_portals_html":
		return true
	default:
		return false
	}
}

// RunWave2UpgradedHTMLMode executes one of the 7 upgraded Wave 2 HTML modes and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2UpgradedHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave2UpgradedHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave2UpgradedRunHTMLModeCore(mode, rawHTML, baseURL, wave2UpgradedDefaultExtractorID(mode))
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

// IsWave2UpgradedJSONMode reports whether mode is handled by the upgraded Wave 2 JSON formatters (`finra_brokercheck_json`, `ncaa_espn_json`).
func IsWave2UpgradedJSONMode(mode string) bool {
	switch mode {
	case "finra_brokercheck_json", "ncaa_espn_json":
		return true
	default:
		return false
	}
}

// FormatWave2UpgradedJSONDoc formats a JSON twin payload for `finra_brokercheck_json` or `ncaa_espn_json`.
func FormatWave2UpgradedJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2UpgradedJSONMode(mode) || len(raw) == 0 || len(raw) > wave2UpgradedMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "finra_brokercheck_json":
		doc, handled = wave2UpgradedFormatFinraJSON(parsed, params, origURL)
	case "ncaa_espn_json":
		doc, handled = wave2UpgradedFormatNcaaEspnJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = escapeDangerousRawHTMLOutsideFencesDeclGo(doc.Markdown)
	return doc, true
}

// FormatWave2UpgradedJSONMode formats a JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2UpgradedJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2UpgradedJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave2UpgradedDefaultExtractorID(mode string) string {
	switch mode {
	case "costco_sams_club_html":
		return "costco-sams-club"
	case "dining_reservations_html":
		return "dining-reservations"
	case "target_html":
		return "target"
	case "ncaa_espn_html":
		return "ncaa-espn"
	case "finra_brokercheck_html":
		return "finra-brokercheck"
	case "pacer_case_locator_html":
		return "pacer-case-locator"
	case "state_court_portals_html":
		return "state-court-portals"
	default:
		return ""
	}
}

func wave2UpgradedRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave2UpgradedMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave2UpgradedMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2UpgradedDefaultExtractorID(mode)
	}
	if wave2UpgradedHasCommonNegativeShell(rawHTML, baseURL) {
		return nil
	}
	switch mode {
	case "costco_sams_club_html":
		return wave2UpgradedExtractCostcoSamsClubHTML(rawHTML, baseURL, extractorID)
	case "dining_reservations_html":
		return wave2UpgradedExtractDiningReservationsHTML(rawHTML, baseURL, extractorID)
	case "target_html":
		return wave2UpgradedExtractTargetHTML(rawHTML, baseURL, extractorID)
	case "ncaa_espn_html":
		return wave2UpgradedExtractNcaaEspnHTML(rawHTML, baseURL, extractorID)
	case "finra_brokercheck_html":
		return wave2UpgradedExtractFinraBrokerCheckHTML(rawHTML, baseURL, extractorID)
	case "pacer_case_locator_html":
		return wave2UpgradedExtractPacerHTML(rawHTML, baseURL, extractorID)
	case "state_court_portals_html":
		return wave2UpgradedExtractStateCourtPortalsHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

// ── Shared Negative-Shell & Normalization Helpers ────────────────────────────────────────────────

func wave2UpgradedIsNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "productnotfoundview") ||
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
		strings.HasSuffix(pathOnly, "/error.aspx")
}

func wave2UpgradedIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave2UpgradedRxNotFoundTitle.MatchString(t) ||
		wave2UpgradedRxMaintTitle.MatchString(t) ||
		wave2UpgradedRxErrorTitle.MatchString(t)
}

func wave2UpgradedHasCommonNegativeShell(rawHTML, baseURL string) bool {
	if wave2UpgradedIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	hasRealBodyMarkers := hasJSONLDScriptToken(probe) ||
		strings.Contains(lower, "<h1") ||
		strings.Contains(lower, "<article") ||
		strings.Contains(lower, "<table") ||
		strings.Contains(lower, "<main") ||
		strings.Contains(lower, "__next_data__") ||
		strings.Contains(lower, "__nuxt__")
	if !hasRealBodyMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRealBodyMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<article") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0
	}
	// WAF / Bot-defense / Challenge gates (Rule 3 & Red Lines)
	if (strings.Contains(lower, "challenge-platform") && len(rawHTML) < 16384 && !hasRealBodyMarkers) ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "_cf_chl_opt") ||
		strings.Contains(lower, "cf_chl_opt") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "errors.edgesuite.net") ||
		strings.Contains(lower, "you don't have permission to access") ||
		strings.Contains(lower, "<title>access denied</title>") ||
		strings.Contains(lower, "<title>403 forbidden</title>") ||
		strings.Contains(lower, "window.kpsdk") ||
		strings.Contains(lower, "kp_uidz") ||
		strings.Contains(lower, "_incapsula_resource") ||
		strings.Contains(lower, "incapsula incident") {
		return true
	}
	title := extractTitleLinearQuick(probe)
	if wave2UpgradedIsNegativeTitle(title) {
		return true
	}
	// Thin empty SPA shell without JSON-LD, <h1>, <article>, or <table>
	if len(rawHTML) < 8192 &&
		(strings.Contains(lower, `<div id="root"></div>`) ||
			strings.Contains(lower, `<div id="app"></div>`) ||
			strings.Contains(lower, `<div id="__next"></div>`) ||
			strings.Contains(lower, `<app-root></app-root>`)) &&
		!hasJSONLDScriptToken(probe) &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") {
		return true
	}
	return false
}

func wave2UpgradedCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave2UpgradedRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave2UpgradedRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave2UpgradedFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2UpgradedStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave2UpgradedFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.ReplaceAll(strings.TrimSpace(tv), ",", "")
		if m := wave2UpgradedRxPriceNum.FindStringSubmatch(s); len(m) == 2 {
			clean := strings.ReplaceAll(m[1], ",", "")
			f, err := strconv.ParseFloat(clean, 64)
			if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f, true
			}
		}
	}
	return 0, false
}

func wave2UpgradedFormatPrice(v any) string {
	f, ok := wave2UpgradedFloatVal(v)
	if !ok || f <= 0 {
		return ""
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

func wave2UpgradedNormalizeCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if wave2UpgradedRxCurrency3.MatchString(c) {
		return c
	}
	return ""
}

func wave2UpgradedNormalizeAvailability(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "instock") || strings.Contains(s, "in_stock") || s == "available" {
		return "InStock"
	}
	if strings.Contains(s, "outofstock") || strings.Contains(s, "out_of_stock") || strings.Contains(s, "soldout") {
		return "OutOfStock"
	}
	if strings.Contains(s, "preorder") {
		return "PreOrder"
	}
	if strings.Contains(s, "backorder") {
		return "BackOrder"
	}
	return strings.TrimSpace(raw)
}

func wave2UpgradedHasType(obj map[string]any, wanted ...string) bool {
	ts := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
	if ts == "" {
		return false
	}
	for _, part := range strings.Split(ts, ",") {
		p := strings.TrimSpace(part)
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			p = p[idx+1:]
		}
		for _, w := range wanted {
			if p == strings.ToLower(w) {
				return true
			}
		}
	}
	return false
}

func wave2UpgradedExtractNameField(v any) string {
	switch tv := v.(type) {
	case string:
		return wave2UpgradedCleanText(tv)
	case map[string]any:
		return wave2UpgradedCleanText(wave2UpgradedStringVal(tv["name"]))
	case []any:
		var names []string
		for _, el := range tv {
			if n := wave2UpgradedExtractNameField(el); n != "" {
				names = append(names, n)
			}
		}
		return strings.Join(names, ", ")
	default:
		return ""
	}
}

func wave2UpgradedExtractH1(rawHTML string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "h1", nil, 0)
	if !ok {
		return ""
	}
	return wave2UpgradedCleanText(inner)
}

func wave2UpgradedExtractMeta(rawHTML, key string) string {
	target := strings.ToLower(strings.TrimSpace(key))
	pos := 0
	for i := 0; i < 64 && pos < len(rawHTML); i++ {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "meta", nil, pos)
		if !ok {
			break
		}
		pos = open.openEnd
		nameVal, _ := getAttrValueLinearDeclHTML(open.attrStr, "name")
		propVal, _ := getAttrValueLinearDeclHTML(open.attrStr, "property")
		if strings.EqualFold(strings.TrimSpace(nameVal), target) || strings.EqualFold(strings.TrimSpace(propVal), target) {
			if content, okC := getAttrValueLinearDeclHTML(open.attrStr, "content"); okC {
				return wave2UpgradedCleanText(content)
			}
		}
	}
	return ""
}

func wave2UpgradedExtractCanonical(rawHTML string) string {
	pos := 0
	for i := 0; i < 64 && pos < len(rawHTML); i++ {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "link", nil, pos)
		if !ok {
			break
		}
		pos = open.openEnd
		rel, _ := getAttrValueLinearDeclHTML(open.attrStr, "rel")
		if strings.EqualFold(strings.TrimSpace(rel), "canonical") {
			if href, okH := getAttrValueLinearDeclHTML(open.attrStr, "href"); okH && strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "https://") {
				return strings.TrimSpace(href)
			}
		}
	}
	return ""
}

func wave2UpgradedExtractScriptByID(rawHTML, id string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "script", func(attrStr string) bool {
		v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
		return okID && strings.EqualFold(strings.TrimSpace(v), id)
	}, 0)
	if !ok {
		return ""
	}
	return strings.TrimSpace(inner)
}

func wave2UpgradedExtractBalancedJSONAfterNeedle(src, needle string, maxScan int) map[string]any {
	idx := strings.Index(src, needle)
	if idx < 0 {
		return nil
	}
	after := idx + len(needle)
	openRel := strings.IndexByte(src[after:], '{')
	if openRel < 0 {
		return nil
	}
	openIdx := after + openRel
	depth := 0
	inStr := false
	esc := false
	endCap := openIdx + maxScan
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := openIdx; i < endCap; i++ {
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
				parsed, ok := decodeJSONWithNumbers([]byte(src[openIdx : i+1]))
				if !ok {
					return nil
				}
				obj, _ := parsed.(map[string]any)
				return obj
			}
		}
	}
	return nil
}

func wave2UpgradedStrictGTINFromObj(obj map[string]any) string {
	for _, k := range []string{"gtin14", "gtin13", "gtin12", "gtin8", "gtin", "upc"} {
		if raw := wave2UpgradedStringVal(obj[k]); raw != "" {
			if g := NormalizeStrictGTIN(raw); g != "" {
				return g
			}
		}
	}
	return ""
}

func wave2UpgradedExtractOffer(offersRaw any) (price, currency, availability string) {
	pick := func(m map[string]any) {
		if price == "" {
			price = wave2UpgradedFormatPrice(m["price"])
			if price == "" {
				price = wave2UpgradedFormatPrice(m["lowPrice"])
			}
		}
		if currency == "" {
			currency = wave2UpgradedNormalizeCurrency(wave2UpgradedStringVal(m["priceCurrency"]))
		}
		if availability == "" {
			availability = wave2UpgradedNormalizeAvailability(wave2UpgradedStringVal(m["availability"]))
		}
	}
	switch tv := offersRaw.(type) {
	case map[string]any:
		pick(tv)
		if nested, ok := tv["offers"].([]any); ok {
			for _, el := range nested {
				if sub, okM := el.(map[string]any); okM {
					pick(sub)
				}
			}
		}
	case []any:
		for _, el := range tv {
			if sub, okM := el.(map[string]any); okM {
				pick(sub)
			}
		}
	}
	return price, currency, availability
}

func wave2UpgradedFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave2UpgradedIntPtr(n int) *int {
	v := n
	return &v
}

func wave2UpgradedBoolPtr(b bool) *bool {
	v := b
	return &v
}

// ── 1. Costco & Sam's Club (`costco_sams_club_html`) ─────────────────────────────────────────────

func wave2UpgradedExtractCostcoSamsClubHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave2UpgradedExtractH1(rawHTML)
	if strings.HasPrefix(strings.ToLower(h1), "uh-oh") || wave2UpgradedIsNegativeTitle(h1) {
		return nil
	}

	var prodObj map[string]any
	var breadcrumbs []string
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 40) {
		if prodObj == nil && wave2UpgradedHasType(obj, "Product", "ProductGroup") {
			prodObj = obj
		} else if len(breadcrumbs) == 0 && wave2UpgradedHasType(obj, "BreadcrumbList") {
			if els, ok := obj["itemListElement"].([]any); ok {
				for _, el := range els {
					if m, okM := el.(map[string]any); okM {
						name := wave2UpgradedExtractNameField(m["name"])
						if name == "" {
							if itm, okI := m["item"].(map[string]any); okI {
								name = wave2UpgradedExtractNameField(itm["name"])
							}
						}
						if name != "" {
							breadcrumbs = append(breadcrumbs, name)
						}
					}
				}
			}
		}
	}

	var nextProd map[string]any
	if strings.Contains(rawHTML, "__NEXT_DATA__") {
		if rawNext := wave2UpgradedExtractScriptByID(rawHTML, "__NEXT_DATA__"); rawNext != "" {
			if parsed, ok := decodeJSONWithNumbers([]byte(rawNext)); ok {
				if root, okM := parsed.(map[string]any); okM {
					if p, okP := getByDotPath(root, "props.pageProps.initialData.data.product").(map[string]any); okP && len(p) > 0 {
						nextProd = p
					}
				}
			}
		}
	}

	if prodObj == nil && nextProd == nil {
		return nil
	}

	var name, sku, gtin, brand, price, currency, availability, desc, ratingVal, reviewCount, model string
	if prodObj != nil {
		name = wave2UpgradedCleanText(wave2UpgradedStringVal(prodObj["name"]))
		sku = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(prodObj["sku"]), wave2UpgradedStringVal(prodObj["productID"]))
		gtin = wave2UpgradedStrictGTINFromObj(prodObj)
		brand = wave2UpgradedExtractNameField(prodObj["brand"])
		price, currency, availability = wave2UpgradedExtractOffer(prodObj["offers"])
		desc = wave2UpgradedCleanText(wave2UpgradedStringVal(prodObj["description"]))
		model = wave2UpgradedCleanText(wave2UpgradedStringVal(prodObj["mpn"]))
		if ar, ok := prodObj["aggregateRating"].(map[string]any); ok {
			if rf, okF := wave2UpgradedFloatVal(ar["ratingValue"]); okF && rf > 0 {
				ratingVal = strconv.FormatFloat(rf, 'f', 2, 64)
			}
			if rc, okC := wave2UpgradedFloatVal(ar["reviewCount"]); okC && rc > 0 {
				reviewCount = strconv.FormatInt(int64(rc), 10)
			} else if rc, okC := wave2UpgradedFloatVal(ar["ratingCount"]); okC && rc > 0 {
				reviewCount = strconv.FormatInt(int64(rc), 10)
			}
		}
	}

	if nextProd != nil {
		name = wave2UpgradedFirstNonEmpty(name, wave2UpgradedCleanText(wave2UpgradedStringVal(nextProd["name"])))
		sku = wave2UpgradedFirstNonEmpty(sku, wave2UpgradedStringVal(nextProd["usItemId"]), wave2UpgradedStringVal(nextProd["id"]))
		if gtin == "" {
			gtin = NormalizeStrictGTIN(wave2UpgradedStringVal(nextProd["upc"]))
		}
		brand = wave2UpgradedFirstNonEmpty(brand, wave2UpgradedCleanText(wave2UpgradedStringVal(nextProd["brand"])))
		model = wave2UpgradedFirstNonEmpty(model, wave2UpgradedCleanText(wave2UpgradedStringVal(nextProd["model"])))
		desc = wave2UpgradedFirstNonEmpty(desc, wave2UpgradedCleanText(wave2UpgradedStringVal(nextProd["shortDescription"])))
		availability = wave2UpgradedFirstNonEmpty(availability, wave2UpgradedNormalizeAvailability(wave2UpgradedStringVal(nextProd["availabilityStatus"])))
		if price == "" {
			if pInfo, okP := nextProd["priceInfo"].(map[string]any); okP {
				if curP, okC := pInfo["currentPrice"].(map[string]any); okC {
					price = wave2UpgradedFormatPrice(curP["price"])
					if currency == "" {
						currency = wave2UpgradedNormalizeCurrency(wave2UpgradedStringVal(curP["currencyUnit"]))
					}
				}
			}
		}
		if ratingVal == "" {
			if rf, okF := wave2UpgradedFloatVal(nextProd["averageRating"]); okF && rf > 0 {
				ratingVal = strconv.FormatFloat(rf, 'f', 2, 64)
			}
		}
	}

	name = wave2UpgradedFirstNonEmpty(name, h1)
	if name == "" || wave2UpgradedIsNegativeTitle(name) || wave2UpgradedRxGenericTitle.MatchString(name) {
		return nil
	}
	if price != "" && currency == "" {
		if strings.Contains(strings.ToLower(baseURL), "costco.ca") {
			currency = "CAD"
		} else {
			currency = "USD"
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(name)
	md.WriteString("\n\n")
	if brand != "" {
		md.WriteString("- **Brand**: ")
		md.WriteString(brand)
		md.WriteByte('\n')
	}
	if sku != "" {
		md.WriteString("- **SKU**: ")
		md.WriteString(sku)
		md.WriteByte('\n')
	}
	if gtin != "" {
		md.WriteString("- **GTIN**: ")
		md.WriteString(gtin)
		md.WriteByte('\n')
	}
	if model != "" {
		md.WriteString("- **Model**: ")
		md.WriteString(model)
		md.WriteByte('\n')
	}
	if price != "" {
		md.WriteString("- **Price**: ")
		md.WriteString(price)
		if currency != "" {
			md.WriteByte(' ')
			md.WriteString(currency)
		}
		md.WriteByte('\n')
	}
	if availability != "" {
		md.WriteString("- **Availability**: ")
		md.WriteString(availability)
		md.WriteByte('\n')
	}
	if ratingVal != "" {
		md.WriteString("- **Rating**: ")
		md.WriteString(ratingVal)
		if reviewCount != "" {
			md.WriteString(" (")
			md.WriteString(reviewCount)
			md.WriteString(" reviews)")
		}
		md.WriteByte('\n')
	}
	if len(breadcrumbs) > 0 {
		md.WriteString("- **Category**: ")
		md.WriteString(strings.Join(breadcrumbs, " > "))
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"title": name,
		"url":   baseURL,
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if sku != "" {
		rec["sku"] = sku
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if price != "" {
		rec["price"] = price
		if currency != "" {
			rec["currency"] = currency
		}
	}
	if availability != "" {
		rec["availability"] = availability
	}
	if ratingVal != "" {
		rec["rating"] = ratingVal
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{rec},
	}
}

// ── 2. Dining Reservations (`dining_reservations_html`) ──────────────────────────────────────────

func wave2UpgradedExtractDiningReservationsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := asciiLowerExtractString(truncateUTF8SafeFullDocGo(rawHTML, 32768))
	// Reject Resy unhydrated Angular SPA shell (`ng-app="resyApp"` with `{{metadata.` placeholders and no JSON-LD)
	if (strings.Contains(lowerProbe, `ng-app="resyapp"`) || strings.Contains(lowerProbe, "{{metadata.")) &&
		!hasJSONLDScriptToken(rawHTML) {
		return nil
	}

	var venueObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 30) {
		if wave2UpgradedHasType(obj, "Restaurant", "FoodEstablishment", "LocalBusiness", "Bakery", "BarOrPub", "CafeOrCoffeeShop") {
			venueObj = obj
			break
		}
	}

	h1 := wave2UpgradedExtractH1(rawHTML)
	metaDesc := wave2UpgradedFirstNonEmpty(wave2UpgradedExtractMeta(rawHTML, "description"), wave2UpgradedExtractMeta(rawHTML, "og:description"))
	ogTitle := wave2UpgradedExtractMeta(rawHTML, "og:title")

	var name, cuisine, priceRange, phone, addr, ratingVal, reviewCount, acceptsRes, menuURL, desc string
	if venueObj != nil {
		name = wave2UpgradedCleanText(wave2UpgradedStringVal(venueObj["name"]))
		desc = wave2UpgradedCleanText(wave2UpgradedStringVal(venueObj["description"]))
		cuisine = wave2UpgradedExtractNameField(venueObj["servesCuisine"])
		priceRange = wave2UpgradedCleanText(wave2UpgradedStringVal(venueObj["priceRange"]))
		phone = wave2UpgradedCleanText(wave2UpgradedStringVal(venueObj["telephone"]))
		acceptsRes = wave2UpgradedStringVal(venueObj["acceptsReservations"])
		menuURL = wave2UpgradedStringVal(venueObj["hasMenu"])
		if aMap, ok := venueObj["address"].(map[string]any); ok {
			var parts []string
			for _, k := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode"} {
				if p := wave2UpgradedCleanText(wave2UpgradedStringVal(aMap[k])); p != "" {
					parts = append(parts, p)
				}
			}
			addr = strings.Join(parts, ", ")
		} else if aStr := wave2UpgradedCleanText(wave2UpgradedStringVal(venueObj["address"])); aStr != "" {
			addr = aStr
		}
		if ar, ok := venueObj["aggregateRating"].(map[string]any); ok {
			if rf, okF := wave2UpgradedFloatVal(ar["ratingValue"]); okF && rf > 0 {
				ratingVal = strconv.FormatFloat(rf, 'f', 2, 64)
			}
			if rc, okC := wave2UpgradedFloatVal(ar["reviewCount"]); okC && rc > 0 {
				reviewCount = strconv.FormatInt(int64(rc), 10)
			}
		}
	}

	name = wave2UpgradedFirstNonEmpty(name, h1, ogTitle)
	desc = wave2UpgradedFirstNonEmpty(desc, metaDesc)
	if name == "" || wave2UpgradedIsNegativeTitle(name) || wave2UpgradedRxGenericTitle.MatchString(name) || strings.Contains(name, "{{") {
		return nil
	}
	if venueObj == nil {
		// Without Restaurant JSON-LD, require both non-placeholder H1 and substantive description
		if h1 == "" || len(desc) < 20 || strings.Contains(desc, "{{") {
			return nil
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(name)
	md.WriteString("\n\n")
	if cuisine != "" {
		md.WriteString("- **Cuisine**: ")
		md.WriteString(cuisine)
		md.WriteByte('\n')
	}
	if priceRange != "" {
		md.WriteString("- **Price Range**: ")
		md.WriteString(priceRange)
		md.WriteByte('\n')
	}
	if addr != "" {
		md.WriteString("- **Address**: ")
		md.WriteString(addr)
		md.WriteByte('\n')
	}
	if phone != "" {
		md.WriteString("- **Phone**: ")
		md.WriteString(phone)
		md.WriteByte('\n')
	}
	if ratingVal != "" {
		md.WriteString("- **Rating**: ")
		md.WriteString(ratingVal)
		if reviewCount != "" {
			md.WriteString(" (")
			md.WriteString(reviewCount)
			md.WriteString(" reviews)")
		}
		md.WriteByte('\n')
	}
	if acceptsRes != "" {
		md.WriteString("- **Accepts Reservations**: ")
		md.WriteString(acceptsRes)
		md.WriteByte('\n')
	}
	if strings.HasPrefix(menuURL, "https://") {
		md.WriteString("- **Menu**: ")
		md.WriteString(menuURL)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n## Overview\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"name": name,
		"url":  baseURL,
	}
	if cuisine != "" {
		rec["cuisine"] = cuisine
	}
	if priceRange != "" {
		rec["priceRange"] = priceRange
	}
	if addr != "" {
		rec["address"] = addr
	}
	if phone != "" {
		rec["telephone"] = phone
	}
	if ratingVal != "" {
		rec["rating"] = ratingVal
	}
	if acceptsRes != "" {
		rec["acceptsReservations"] = acceptsRes
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{rec},
	}
}

// ── 3. Target (`target_html`) ────────────────────────────────────────────────────────────────────

func wave2UpgradedExtractTargetHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var prodObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 30) {
		if wave2UpgradedHasType(obj, "Product", "ProductGroup") {
			prodObj = obj
			break
		}
	}

	h1 := wave2UpgradedExtractH1(rawHTML)
	titleTag := wave2UpgradedCleanText(extractTitleLinearQuick(truncateUTF8SafeFullDocGo(rawHTML, 32768)))
	titleTag = strings.TrimSpace(strings.TrimSuffix(titleTag, ": Target"))
	canonical := wave2UpgradedExtractCanonical(rawHTML)
	metaDesc := wave2UpgradedFirstNonEmpty(wave2UpgradedExtractMeta(rawHTML, "description"), wave2UpgradedExtractMeta(rawHTML, "og:description"))

	tcin := ""
	if m := wave2UpgradedRxTargetTCIN.FindStringSubmatch(baseURL); len(m) == 2 {
		tcin = m[1]
	} else if canonical != "" {
		if m := wave2UpgradedRxTargetTCIN.FindStringSubmatch(canonical); len(m) == 2 {
			tcin = m[1]
		}
	}

	var name, sku, gtin, brand, price, currency, availability, desc string
	if prodObj != nil {
		name = wave2UpgradedCleanText(wave2UpgradedStringVal(prodObj["name"]))
		sku = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(prodObj["sku"]), tcin)
		gtin = wave2UpgradedStrictGTINFromObj(prodObj)
		brand = wave2UpgradedExtractNameField(prodObj["brand"])
		price, currency, availability = wave2UpgradedExtractOffer(prodObj["offers"])
		desc = wave2UpgradedCleanText(wave2UpgradedStringVal(prodObj["description"]))
	} else {
		// Tier 2: Live Target SSR HTML without JSON-LD (verified on A-1000000076)
		if h1 == "" || wave2UpgradedIsNegativeTitle(h1) || wave2UpgradedRxGenericTitle.MatchString(h1) {
			return nil
		}
		if tcin == "" && metaDesc == "" && canonical == "" {
			return nil
		}
		name = h1
		sku = tcin
		desc = metaDesc
		if bm := wave2UpgradedRxTargetBrand.FindStringSubmatch(rawHTML); len(bm) == 2 {
			brand = wave2UpgradedCleanText(bm[1])
		}
		if pm := wave2UpgradedRxTargetPrice.FindStringSubmatch(rawHTML); len(pm) == 2 {
			price = wave2UpgradedFormatPrice(pm[1])
		} else if rm := wave2UpgradedRxTargetRetail.FindStringSubmatch(rawHTML); len(rm) == 2 {
			price = wave2UpgradedFormatPrice(rm[1])
		}
		if price != "" {
			currency = "USD"
		}
	}

	name = wave2UpgradedFirstNonEmpty(name, h1, titleTag)
	if name == "" || wave2UpgradedIsNegativeTitle(name) || wave2UpgradedRxGenericTitle.MatchString(name) {
		return nil
	}
	if price != "" && currency == "" {
		currency = "USD"
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(name)
	md.WriteString("\n\n")
	if brand != "" {
		md.WriteString("- **Brand**: ")
		md.WriteString(brand)
		md.WriteByte('\n')
	}
	if sku != "" {
		md.WriteString("- **TCIN**: ")
		md.WriteString(sku)
		md.WriteByte('\n')
	}
	if gtin != "" {
		md.WriteString("- **GTIN**: ")
		md.WriteString(gtin)
		md.WriteByte('\n')
	}
	if price != "" {
		md.WriteString("- **Price**: ")
		md.WriteString(price)
		if currency != "" {
			md.WriteByte(' ')
			md.WriteString(currency)
		}
		md.WriteByte('\n')
	}
	if availability != "" {
		md.WriteString("- **Availability**: ")
		md.WriteString(availability)
		md.WriteByte('\n')
	}
	if canonical != "" {
		md.WriteString("- **Canonical**: ")
		md.WriteString(canonical)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"title": name,
		"url":   wave2UpgradedFirstNonEmpty(canonical, baseURL),
	}
	if sku != "" {
		rec["tcin"] = sku
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if price != "" {
		rec["price"] = price
		if currency != "" {
			rec["currency"] = currency
		}
	}
	if availability != "" {
		rec["availability"] = availability
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{rec},
	}
}

// ── 4. NCAA & ESPN (`ncaa_espn_html` + `ncaa_espn_json`) ─────────────────────────────────────────

func wave2UpgradedExtractNcaaEspnHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave2UpgradedExtractH1(rawHTML)
	if wave2UpgradedIsNegativeTitle(h1) {
		return nil
	}

	// 1. ESPN scoreboard hydration (`window['__espnfitt__']`)
	if strings.Contains(rawHTML, "__espnfitt__") {
		fitt := wave2UpgradedExtractBalancedJSONAfterNeedle(rawHTML, "__espnfitt__", 512*1024)
		if fitt != nil {
			if evts, ok := getByDotPath(fitt, "page.content.scoreboard.evts").([]any); ok && len(evts) > 0 {
				title := wave2UpgradedFirstNonEmpty(h1, wave2UpgradedCleanText(extractTitleLinearQuick(truncateUTF8SafeFullDocGo(rawHTML, 32768))), "ESPN Scoreboard")
				var records []map[string]any
				var md strings.Builder
				md.WriteString("# ")
				md.WriteString(title)
				md.WriteString("\n\n| Matchup | Score | Status | Date |\n|---|---|---|---|\n")
				total := len(evts)
				for _, rawEvt := range evts {
					if len(records) >= wave2UpgradedMaxRecords {
						break
					}
					evt, okM := rawEvt.(map[string]any)
					if !okM {
						continue
					}
					shortName := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(evt["shortName"]), wave2UpgradedStringVal(evt["name"]))
					dateStr := wave2UpgradedStringVal(evt["date"])
					statusStr := ""
					if st, okS := evt["status"].(map[string]any); okS {
						statusStr = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(st["detail"]), wave2UpgradedStringVal(st["description"]), wave2UpgradedStringVal(st["desc"]))
					}
					var scores []string
					if comps, okC := evt["competitors"].([]any); okC {
						for _, rc := range comps {
							if cm, okCM := rc.(map[string]any); okCM {
								abbr := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(cm["abbrev"]), wave2UpgradedStringVal(cm["displayName"]), wave2UpgradedStringVal(cm["shortDisplayName"]))
								sc := wave2UpgradedStringVal(cm["score"])
								if abbr != "" && sc != "" {
									scores = append(scores, abbr+" "+sc)
								} else if abbr != "" {
									scores = append(scores, abbr)
								}
							}
						}
					}
					scoreCol := strings.Join(scores, " - ")
					if shortName == "" && scoreCol == "" {
						continue
					}
					md.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n",
						strings.ReplaceAll(shortName, "|", "/"),
						strings.ReplaceAll(scoreCol, "|", "/"),
						strings.ReplaceAll(statusStr, "|", "/"),
						strings.ReplaceAll(dateStr, "|", "/")))
					rec := map[string]any{
						"matchup": shortName,
						"score":   scoreCol,
						"status":  statusStr,
						"date":    dateStr,
					}
					if id := wave2UpgradedStringVal(evt["id"]); id != "" {
						rec["id"] = id
					}
					records = append(records, rec)
				}
				if len(records) > 0 {
					trunc := total > len(records)
					return &DeclarativePostFetchResult{
						ExtractorID: extractorID,
						Title:       title,
						Markdown:    strings.TrimSpace(md.String()),
						Records:     records,
						Total:       wave2UpgradedIntPtr(total),
						Returned:    wave2UpgradedIntPtr(len(records)),
						Truncated:   wave2UpgradedBoolPtr(trunc),
					}
				}
			}
		}
	}

	// 2. JSON-LD (`NewsArticle` / `Article` / `SportsEvent` / `WebPage`) + `turner_metadata` + article DOM
	var articleObj, eventObj, webPageObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 30) {
		if articleObj == nil && wave2UpgradedHasType(obj, "NewsArticle", "Article", "ReportageNewsArticle", "BlogPosting") {
			articleObj = obj
		} else if eventObj == nil && wave2UpgradedHasType(obj, "SportsEvent", "Event") {
			eventObj = obj
		} else if webPageObj == nil && wave2UpgradedHasType(obj, "WebPage") {
			webPageObj = obj
		}
	}

	var turnerMeta map[string]any
	if strings.Contains(rawHTML, "turner_metadata") {
		turnerMeta = wave2UpgradedExtractBalancedJSONAfterNeedle(rawHTML, "turner_metadata", 32*1024)
	}

	var title, desc, author, pubTime, publisher string
	if articleObj != nil {
		title = wave2UpgradedCleanText(wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(articleObj["headline"]), wave2UpgradedStringVal(articleObj["name"])))
		desc = wave2UpgradedCleanText(wave2UpgradedStringVal(articleObj["description"]))
		author = wave2UpgradedExtractNameField(articleObj["author"])
		pubTime = wave2UpgradedStringVal(articleObj["datePublished"])
		publisher = wave2UpgradedExtractNameField(articleObj["publisher"])
	} else if eventObj != nil {
		title = wave2UpgradedCleanText(wave2UpgradedStringVal(eventObj["name"]))
		desc = wave2UpgradedCleanText(wave2UpgradedStringVal(eventObj["description"]))
		pubTime = wave2UpgradedStringVal(eventObj["startDate"])
	} else if webPageObj != nil {
		title = wave2UpgradedCleanText(wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(webPageObj["name"]), wave2UpgradedStringVal(webPageObj["headline"])))
		desc = wave2UpgradedCleanText(wave2UpgradedStringVal(webPageObj["description"]))
	}

	if turnerMeta != nil {
		title = wave2UpgradedFirstNonEmpty(title, wave2UpgradedCleanText(wave2UpgradedStringVal(turnerMeta["title"])))
		if pubTime == "" {
			pubTime = wave2UpgradedStringVal(turnerMeta["publishDate"])
		}
	}

	bodyMD := ""
	if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		cls, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(cls, "article-body")
	}, 0); ok {
		bodyMD = wave2UpgradedFragToMD(frag, baseURL)
	}
	if bodyMD == "" {
		if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
			bodyMD = wave2UpgradedFragToMD(frag, baseURL)
		}
	}
	if bodyMD == "" {
		if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
			bodyMD = wave2UpgradedFragToMD(frag, baseURL)
		}
	}

	title = wave2UpgradedFirstNonEmpty(title, h1, wave2UpgradedExtractMeta(rawHTML, "og:title"))
	desc = wave2UpgradedFirstNonEmpty(desc, wave2UpgradedExtractMeta(rawHTML, "description"), wave2UpgradedExtractMeta(rawHTML, "og:description"))
	if title == "" || wave2UpgradedIsNegativeTitle(title) || wave2UpgradedRxGenericTitle.MatchString(title) {
		return nil
	}
	if articleObj == nil && eventObj == nil && len(bodyMD) < 40 && len(desc) < 20 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n")
	if publisher != "" {
		md.WriteString("- **Publisher**: ")
		md.WriteString(publisher)
		md.WriteByte('\n')
	}
	if author != "" {
		md.WriteString("- **Author**: ")
		md.WriteString(author)
		md.WriteByte('\n')
	}
	if pubTime != "" {
		md.WriteString("- **Published**: ")
		md.WriteString(pubTime)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.TrimSpace(md.String()),
		Records: []map[string]any{{
			"title":         title,
			"publisher":     publisher,
			"author":        author,
			"publishedTime": pubTime,
			"url":           baseURL,
		}},
	}
}

func wave2UpgradedFormatNcaaEspnJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || len(obj) == 0 {
		return nil, false
	}
	// Reject error payloads
	if _, hasErr := obj["error"]; hasErr {
		return nil, false
	}
	if st, okS := wave2UpgradedFloatVal(obj["status"]); okS && st >= 400 {
		return nil, false
	}
	if code, okC := wave2UpgradedFloatVal(obj["code"]); okC && code >= 400 {
		return nil, false
	}
	if msg := wave2UpgradedStringVal(obj["message"]); msg != "" && len(obj) <= 3 && obj["events"] == nil && obj["name"] == nil {
		return nil, false
	}

	// 1. ESPN Scoreboard (`events[]`)
	if evts, okE := obj["events"].([]any); okE {
		if len(evts) == 0 {
			return nil, false
		}
		leagueName := wave2UpgradedFirstNonEmpty(
			wave2UpgradedStringVal(getByDotPath(obj, "leagues.0.name")),
			wave2UpgradedStringVal(getByDotPath(obj, "leagues.0.abbreviation")),
			"ESPN Scoreboard",
		)
		var records []map[string]any
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(leagueName)
		md.WriteString("\n\n| Game | Date | Status |\n|---|---|---|\n")
		for _, re := range evts {
			if len(records) >= wave2UpgradedMaxRecords {
				break
			}
			em, okM := re.(map[string]any)
			if !okM {
				continue
			}
			name := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(em["shortName"]), wave2UpgradedStringVal(em["name"]))
			date := wave2UpgradedStringVal(em["date"])
			status := wave2UpgradedStringVal(getByDotPath(em, "status.type.description"))
			if name == "" {
				continue
			}
			md.WriteString(fmt.Sprintf("| %s | %s | %s |\n",
				strings.ReplaceAll(name, "|", "/"),
				strings.ReplaceAll(date, "|", "/"),
				strings.ReplaceAll(status, "|", "/")))
			records = append(records, map[string]any{
				"id":     wave2UpgradedStringVal(em["id"]),
				"name":   name,
				"date":   date,
				"status": status,
			})
		}
		if len(records) == 0 {
			return nil, false
		}
		total := len(evts)
		return &DeclarativeFormattedDoc{
			Title:     leagueName,
			Markdown:  strings.TrimSpace(md.String()),
			Records:   records,
			Total:     wave2UpgradedIntPtr(total),
			Returned:  wave2UpgradedIntPtr(len(records)),
			Truncated: wave2UpgradedBoolPtr(total > len(records)),
		}, true
	}

	// 2. ESPN Standings (`children[]` or `standings.entries[]`)
	if children, okC := obj["children"].([]any); okC && len(children) > 0 {
		title := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(obj["name"]), wave2UpgradedStringVal(obj["abbreviation"]), "ESPN Standings")
		var records []map[string]any
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(title)
		md.WriteString("\n\n| Conference | Team |\n|---|---|\n")
		total := 0
		for _, ch := range children {
			cm, okCM := ch.(map[string]any)
			if !okCM {
				continue
			}
			confName := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(cm["name"]), wave2UpgradedStringVal(cm["abbreviation"]))
			entries, _ := getByDotPath(cm, "standings.entries").([]any)
			for _, ent := range entries {
				em, okEM := ent.(map[string]any)
				if !okEM {
					continue
				}
				teamName := wave2UpgradedFirstNonEmpty(
					wave2UpgradedStringVal(getByDotPath(em, "team.displayName")),
					wave2UpgradedStringVal(getByDotPath(em, "team.name")),
				)
				if teamName == "" {
					continue
				}
				total++
				if len(records) < wave2UpgradedMaxRecords {
					md.WriteString(fmt.Sprintf("| %s | %s |\n",
						strings.ReplaceAll(confName, "|", "/"),
						strings.ReplaceAll(teamName, "|", "/")))
					records = append(records, map[string]any{
						"conference": confName,
						"team":       teamName,
					})
				}
			}
		}
		if len(records) > 0 {
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  strings.TrimSpace(md.String()),
				Records:   records,
				Total:     wave2UpgradedIntPtr(total),
				Returned:  wave2UpgradedIntPtr(len(records)),
				Truncated: wave2UpgradedBoolPtr(total > len(records)),
			}, true
		}
	}

	// 3. ESPN Core API League/Team/Entity (`displayName` / `name` / `abbreviation`)
	name := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(obj["displayName"]), wave2UpgradedStringVal(obj["name"]), wave2UpgradedStringVal(obj["shortName"]))
	if name == "" {
		return nil, false
	}
	id := wave2UpgradedStringVal(obj["id"])
	abbr := wave2UpgradedStringVal(obj["abbreviation"])
	slug := wave2UpgradedStringVal(obj["slug"])
	seasonYear := wave2UpgradedStringVal(getByDotPath(obj, "season.year"))
	seasonName := wave2UpgradedStringVal(getByDotPath(obj, "season.displayName"))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(name)
	md.WriteString("\n\n")
	if abbr != "" {
		md.WriteString("- **Abbreviation**: ")
		md.WriteString(abbr)
		md.WriteByte('\n')
	}
	if id != "" {
		md.WriteString("- **ID**: ")
		md.WriteString(id)
		md.WriteByte('\n')
	}
	if slug != "" {
		md.WriteString("- **Slug**: ")
		md.WriteString(slug)
		md.WriteByte('\n')
	}
	if seasonYear != "" || seasonName != "" {
		md.WriteString("- **Season**: ")
		md.WriteString(wave2UpgradedFirstNonEmpty(seasonName, seasonYear))
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"name": name,
		"url":  origURL,
	}
	if id != "" {
		rec["id"] = id
	}
	if abbr != "" {
		rec["abbreviation"] = abbr
	}
	if seasonYear != "" {
		rec["season"] = seasonYear
	}

	return &DeclarativeFormattedDoc{
		Title:    name,
		Markdown: strings.TrimSpace(md.String()),
		Records:  []map[string]any{rec},
	}, true
}

// ── 5. FINRA BrokerCheck (`finra_brokercheck_json` + `finra_brokercheck_html`) ──────────────────

func wave2UpgradedFormatFinraJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || len(obj) == 0 {
		return nil, false
	}
	if _, hasErr := obj["error"]; hasErr {
		return nil, false
	}
	hitsObj, okH := obj["hits"].(map[string]any)
	if !okH {
		return nil, false
	}
	totalVal := 0
	if tv, okT := wave2UpgradedFloatVal(hitsObj["total"]); okT {
		totalVal = int(tv)
	}
	hitsArr, okArr := hitsObj["hits"].([]any)
	if !okArr || len(hitsArr) == 0 || totalVal == 0 {
		return nil, false
	}

	firstHit, okFH := hitsArr[0].(map[string]any)
	if !okFH {
		return nil, false
	}
	srcObj, okS := firstHit["_source"].(map[string]any)
	if !okS || len(srcObj) == 0 {
		return nil, false
	}

	// Detail endpoint: `_source.content` is a stringified JSON payload
	if contentStr, okC := srcObj["content"].(string); okC && strings.TrimSpace(contentStr) != "" {
		innerParsed, okIn := decodeJSONWithNumbers([]byte(strings.TrimSpace(contentStr)))
		if !okIn {
			return nil, false
		}
		inner, okIM := innerParsed.(map[string]any)
		if !okIM || len(inner) == 0 {
			return nil, false
		}
		basic, _ := inner["basicInformation"].(map[string]any)
		if basic == nil {
			return nil, false
		}
		if firmName := wave2UpgradedStringVal(basic["firmName"]); firmName != "" {
			firmID := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(basic["firmId"]), params["crd"])
			bcScope := wave2UpgradedStringVal(basic["bcScope"])
			iaScope := wave2UpgradedStringVal(basic["iaScope"])
			status := wave2UpgradedStringVal(basic["firmStatus"])
			bdSEC := wave2UpgradedStringVal(basic["bdSECNumber"])
			iaSEC := wave2UpgradedStringVal(basic["iaSECNumber"])
			formedState := wave2UpgradedStringVal(basic["formedState"])
			district := wave2UpgradedStringVal(basic["districtName"])

			var md strings.Builder
			md.WriteString("# ")
			md.WriteString(firmName)
			md.WriteString("\n\n")
			if firmID != "" {
				md.WriteString("- **Firm CRD**: ")
				md.WriteString(firmID)
				md.WriteByte('\n')
			}
			if status != "" {
				md.WriteString("- **Status**: ")
				md.WriteString(status)
				md.WriteByte('\n')
			}
			if bcScope != "" {
				md.WriteString("- **BrokerCheck Scope**: ")
				md.WriteString(bcScope)
				md.WriteByte('\n')
			}
			if iaScope != "" {
				md.WriteString("- **IA Scope**: ")
				md.WriteString(iaScope)
				md.WriteByte('\n')
			}
			if bdSEC != "" {
				md.WriteString("- **BD SEC Number**: ")
				md.WriteString(bdSEC)
				md.WriteByte('\n')
			}
			if iaSEC != "" {
				md.WriteString("- **IA SEC Number**: ")
				md.WriteString(iaSEC)
				md.WriteByte('\n')
			}
			if district != "" {
				md.WriteString("- **District**: ")
				md.WriteString(district)
				md.WriteByte('\n')
			}
			if formedState != "" {
				md.WriteString("- **Formed State**: ")
				md.WriteString(formedState)
				md.WriteByte('\n')
			}
			if discl, okD := inner["disclosures"].([]any); okD {
				md.WriteString(fmt.Sprintf("- **Disclosures**: %d\n", len(discl)))
			}
			rec := map[string]any{
				"type":     "firm",
				"firmName": firmName,
				"crd":      firmID,
				"bcScope":  bcScope,
				"iaScope":  iaScope,
				"status":   status,
				"url":      origURL,
			}
			return &DeclarativeFormattedDoc{
				Title:    firmName,
				Markdown: strings.TrimSpace(md.String()),
				Records:  []map[string]any{rec},
			}, true
		}

		// Individual broker detail
		first := wave2UpgradedStringVal(basic["firstName"])
		mid := wave2UpgradedStringVal(basic["middleName"])
		last := wave2UpgradedStringVal(basic["lastName"])
		fullName := strings.TrimSpace(strings.Join([]string{first, mid, last}, " "))
		fullName = wave2UpgradedRxSpaceCollapse.ReplaceAllString(fullName, " ")
		if fullName == "" {
			return nil, false
		}
		indID := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(basic["individualId"]), params["crd"])
		bcScope := wave2UpgradedStringVal(basic["bcScope"])
		iaScope := wave2UpgradedStringVal(basic["iaScope"])
		daysInd := wave2UpgradedStringVal(basic["daysInIndustry"])
		disclFlag := wave2UpgradedStringVal(inner["disclosureFlag"])
		examsCount := wave2UpgradedStringVal(inner["examsCount"])

		var currentFirms []string
		if curEmps, okCE := inner["currentEmployments"].([]any); okCE {
			for _, ce := range curEmps {
				if cm, okCM := ce.(map[string]any); okCM {
					fn := wave2UpgradedStringVal(cm["firmName"])
					fid := wave2UpgradedStringVal(cm["firmId"])
					if fn != "" {
						if fid != "" {
							currentFirms = append(currentFirms, fmt.Sprintf("%s (CRD %s)", fn, fid))
						} else {
							currentFirms = append(currentFirms, fn)
						}
					}
				}
			}
		}

		var states []string
		if regStates, okRS := inner["registeredStates"].([]any); okRS {
			for _, rs := range regStates {
				if rm, okRM := rs.(map[string]any); okRM {
					if st := wave2UpgradedStringVal(rm["state"]); st != "" {
						states = append(states, st)
					}
				}
			}
			sort.Strings(states)
		}

		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(fullName)
		md.WriteString("\n\n")
		if indID != "" {
			md.WriteString("- **CRD Number**: ")
			md.WriteString(indID)
			md.WriteByte('\n')
		}
		if bcScope != "" {
			md.WriteString("- **BrokerCheck Scope**: ")
			md.WriteString(bcScope)
			md.WriteByte('\n')
		}
		if iaScope != "" {
			md.WriteString("- **IA Scope**: ")
			md.WriteString(iaScope)
			md.WriteByte('\n')
		}
		if len(currentFirms) > 0 {
			md.WriteString("- **Current Registrations**: ")
			md.WriteString(strings.Join(currentFirms, "; "))
			md.WriteByte('\n')
		}
		if daysInd != "" {
			md.WriteString("- **Days in Industry**: ")
			md.WriteString(daysInd)
			md.WriteByte('\n')
		}
		if disclFlag != "" {
			md.WriteString("- **Disclosure Flag**: ")
			md.WriteString(disclFlag)
			md.WriteByte('\n')
		}
		if examsCount != "" {
			md.WriteString("- **Exams Passed**: ")
			md.WriteString(examsCount)
			md.WriteByte('\n')
		}
		if len(states) > 0 {
			md.WriteString("- **Registered States**: ")
			md.WriteString(strings.Join(states, ", "))
			md.WriteByte('\n')
		}

		rec := map[string]any{
			"type":    "individual",
			"name":    fullName,
			"crd":     indID,
			"bcScope": bcScope,
			"iaScope": iaScope,
			"url":     origURL,
		}
		if len(currentFirms) > 0 {
			rec["currentEmployments"] = currentFirms
		}
		if disclFlag != "" {
			rec["disclosureFlag"] = disclFlag
		}
		return &DeclarativeFormattedDoc{
			Title:    fullName,
			Markdown: strings.TrimSpace(md.String()),
			Records:  []map[string]any{rec},
		}, true
	}

	// Search results endpoint (`hits.hits[]._source` with `ind_source_id` / `firm_source_id`)
	var records []map[string]any
	var md strings.Builder
	md.WriteString("# FINRA BrokerCheck Search Results\n\n| Name | CRD | Scope |\n|---|---|---|\n")
	for _, h := range hitsArr {
		if len(records) >= wave2UpgradedMaxRecords {
			break
		}
		hm, okHM := h.(map[string]any)
		if !okHM {
			continue
		}
		s, okSM := hm["_source"].(map[string]any)
		if !okSM {
			continue
		}
		var name, crd, scope string
		if fn := wave2UpgradedStringVal(s["firm_name"]); fn != "" {
			name = fn
			crd = wave2UpgradedStringVal(s["firm_source_id"])
			scope = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(s["firm_scope"]), wave2UpgradedStringVal(s["firm_ia_scope"]))
		} else {
			name = strings.TrimSpace(wave2UpgradedRxSpaceCollapse.ReplaceAllString(strings.Join([]string{
				wave2UpgradedStringVal(s["ind_firstname"]),
				wave2UpgradedStringVal(s["ind_middlename"]),
				wave2UpgradedStringVal(s["ind_lastname"]),
			}, " "), " "))
			crd = wave2UpgradedStringVal(s["ind_source_id"])
			scope = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(s["ind_bc_scope"]), wave2UpgradedStringVal(s["ind_ia_scope"]))
		}
		if name == "" && crd == "" {
			continue
		}
		md.WriteString(fmt.Sprintf("| %s | %s | %s |\n",
			strings.ReplaceAll(name, "|", "/"),
			strings.ReplaceAll(crd, "|", "/"),
			strings.ReplaceAll(scope, "|", "/")))
		records = append(records, map[string]any{
			"name":  name,
			"crd":   crd,
			"scope": scope,
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	if totalVal < len(records) {
		totalVal = len(records)
	}
	return &DeclarativeFormattedDoc{
		Title:     "FINRA BrokerCheck Search Results",
		Markdown:  strings.TrimSpace(md.String()),
		Records:   records,
		Total:     wave2UpgradedIntPtr(totalVal),
		Returned:  wave2UpgradedIntPtr(len(records)),
		Truncated: wave2UpgradedBoolPtr(totalVal > len(records)),
	}, true
}

func wave2UpgradedExtractFinraBrokerCheckHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := asciiLowerExtractString(truncateUTF8SafeFullDocGo(rawHTML, 32768))
	if strings.Contains(lowerProbe, "<app-root") && !strings.Contains(lowerProbe, "<main") && !strings.Contains(lowerProbe, "<article") {
		return nil
	}
	h1 := wave2UpgradedExtractH1(rawHTML)
	if h1 == "" || wave2UpgradedIsNegativeTitle(h1) || wave2UpgradedRxGenericTitle.MatchString(h1) {
		return nil
	}
	bodyMD := ""
	if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		bodyMD = wave2UpgradedFragToMD(frag, baseURL)
	}
	if len(bodyMD) < 40 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       h1,
		Markdown:    strings.TrimSpace("# " + h1 + "\n\n" + bodyMD),
		Records:     []map[string]any{{"title": h1, "url": baseURL}},
	}
}

// ── 6. PACER Case Locator (`pacer_case_locator_html`) ────────────────────────────────────────────

func wave2UpgradedExtractPacerHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	if strings.Contains(lowURL, "pacer.login.uscourts.gov") || strings.Contains(lowURL, "csologin/login") || strings.Contains(lowURL, "/cgi-bin/login") {
		return nil
	}
	probe := truncateUTF8SafeFullDocGo(rawHTML, 65536)
	lowProbe := asciiLowerExtractString(probe)
	// Login-gated JSF / CM-ECF / SSO portals must return nil so ClassifyContentState reports login_wall
	if strings.Contains(lowProbe, `type="password"`) ||
		strings.Contains(lowProbe, `type='password'`) ||
		strings.Contains(lowProbe, "log in to pacer systems") ||
		strings.Contains(lowProbe, "log in to pcl") ||
		wave2UpgradedRxLoginHeading.MatchString(strings.TrimSpace(extractTitleLinearQuick(probe))) {
		return nil
	}

	h1 := wave2UpgradedExtractH1(rawHTML)
	if h1 == "" || wave2UpgradedIsNegativeTitle(h1) || wave2UpgradedRxGenericTitle.MatchString(h1) || wave2UpgradedRxLoginHeading.MatchString(h1) {
		return nil
	}
	desc := wave2UpgradedExtractMeta(rawHTML, "description")

	// Extract <main> or <article> and strip Drupal header/nav/footer chrome ("Log In" link in header)
	frag := ""
	if mainInner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		frag = mainInner
	} else if artInner, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
		frag = artInner
	}
	if frag != "" {
		frag = wave2UpgradedRxHeaderStrip.ReplaceAllString(frag, " ")
	}
	bodyMD := wave2UpgradedFragToMD(frag, baseURL)
	if bodyMD == "" && desc == "" {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(h1)
	md.WriteString("\n\n")
	if desc != "" {
		md.WriteString(desc)
		md.WriteString("\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       h1,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{{"title": h1, "url": baseURL}},
	}
}

// ── 7. State Court Portals (`state_court_portals_html`) ──────────────────────────────────────────

func wave2UpgradedExtractStateCourtPortalsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := truncateUTF8SafeFullDocGo(rawHTML, 65536)
	lowProbe := asciiLowerExtractString(probe)
	// Reject login gates and re:SearchTX / Odyssey auth portals
	if strings.Contains(lowProbe, `type="password"`) ||
		strings.Contains(lowProbe, `type='password'`) ||
		strings.Contains(lowProbe, "sign in to continue") ||
		strings.Contains(lowProbe, "log in to continue") ||
		wave2UpgradedRxLoginHeading.MatchString(strings.TrimSpace(extractTitleLinearQuick(probe))) {
		return nil
	}

	h1 := wave2UpgradedExtractH1(rawHTML)
	titleTag := wave2UpgradedCleanText(extractTitleLinearQuick(probe))
	title := wave2UpgradedFirstNonEmpty(h1, titleTag)
	if title == "" || wave2UpgradedIsNegativeTitle(title) || wave2UpgradedRxGenericTitle.MatchString(title) {
		return nil
	}
	desc := wave2UpgradedExtractMeta(rawHTML, "description")

	frag := ""
	if mainInner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		frag = mainInner
	} else if open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		idVal, _ := getAttrValueLinearDeclHTML(attrStr, "id")
		clsVal, _ := getAttrValueLinearDeclHTML(attrStr, "class")
		idLow := strings.ToLower(idVal)
		clsLow := strings.ToLower(clsVal)
		return idLow == "main" || idLow == "content" || strings.Contains(clsLow, "main-content")
	}, 0); ok {
		if divMain, okBal := extractBalancedDivAtDeclHTML(rawHTML, open.index); okBal {
			frag = divMain
		}
	}
	if frag != "" {
		frag = wave2UpgradedRxHeaderStrip.ReplaceAllString(frag, " ")
	}
	bodyMD := wave2UpgradedFragToMD(frag, baseURL)
	if len(bodyMD) < 25 && len(desc) < 20 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n")
	if desc != "" {
		md.WriteString(desc)
		md.WriteString("\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{{"title": title, "url": baseURL}},
	}
}
