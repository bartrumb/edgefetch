package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	wave3GTINMaxHTMLBytes = 2 * 1024 * 1024
	wave3GTINMaxJSONBytes = 4 * 1024 * 1024
	wave3GTINMaxTextBytes = 2 * 1024 * 1024
	wave3GTINMaxRecords   = 25
	wave3GTINMaxLinks     = 25
)

var (
	wave3GTINRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|forbidden|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|security\s+check|security\s+verification|verifying\s+your\s+browser|upc\s+not\s+found|product\s+not\s+found|chemical\s+not\s+found)(?:\b|$)`)
	wave3GTINRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3GTINRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3GTINRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|log\s*in|sign\s*in|gs1\s*us|icecat|upcitemdb|barcode\s*lookup|energy\s*star|prop\s*65)$`)
	wave3GTINRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3GTINRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3GTINRxTitleTag      = newLazyRegexp(`(?is)<title\b[^>]*>(.*?)</title>`)
	wave3GTINRxMetaTag       = newLazyRegexp(`(?is)<meta\b[^>]*>`)
	wave3GTINRxHref          = newLazyRegexp(`(?is)<a\b[^>]*\bhref\s*=\s*["']([^"'#][^"']*)["'][^>]*>(.*?)</a>`)
	wave3GTINRxFCCIDHeading  = newLazyRegexp(`(?i)\bFCC\s*ID\s*[:#]?\s*([A-Z0-9][A-Z0-9\-]{2,31})\b`)
	wave3GTINRxCASNumber     = newLazyRegexp(`\b(\d{2,7}-\d{2}-\d)\b`)
)

// registerBuiltinHTMLModesWave3GtinIdentity registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3GtinIdentity() {
	registerWave3GTINIdentityHTMLModes()
}

// RegisterWave3GTINIdentityHTMLModes registers all Category Q Product Identity & Data Pools HTML modes lazily.
func RegisterWave3GTINIdentityHTMLModes() {
	registerWave3GTINIdentityHTMLModes()
}

func registerWave3GTINIdentityHTMLModes() {
	for _, mode := range []string{
		"gs1_us_html",
		"open_icecat_html",
		"upcitemdb_barcodelookup_html",
		"open_product_wikidata_html",
		"energy_star_html",
		"fcc_test_report_html",
		"fcc_id_html",
		"prop65_warnings_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3GTINIdentityRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3GTINIdentityHTMLMode reports whether mode is one of the Category Q HTML modes (#368-#374 + fcc-id).
func IsWave3GTINIdentityHTMLMode(mode string) bool {
	switch mode {
	case "gs1_us_html",
		"open_icecat_html",
		"upcitemdb_barcodelookup_html",
		"open_product_wikidata_html",
		"energy_star_html",
		"fcc_test_report_html",
		"fcc_id_html",
		"prop65_warnings_html":
		return true
	default:
		return false
	}
}

// IsWave3GTINIdentityJSONMode reports whether mode is one of the Category Q JSON formatters.
func IsWave3GTINIdentityJSONMode(mode string) bool {
	switch mode {
	case "gs1_us_json",
		"open_icecat_json",
		"upcitemdb_json",
		"barcodelookup_json",
		"wikidata_gtin_sparql_json",
		"energy_star_json",
		"fcc_test_report_json":
		return true
	default:
		return false
	}
}

// IsWave3GTINIdentityTextMode reports whether mode is one of the Category Q text formatters.
func IsWave3GTINIdentityTextMode(mode string) bool {
	return mode == "opengtindb_text"
}

func wave3GTINDefaultExtractorID(mode string) string {
	switch mode {
	case "gs1_us_html", "gs1_us_json":
		return "gs1-us-datahub"
	case "open_icecat_html", "open_icecat_json":
		return "open-icecat"
	case "upcitemdb_barcodelookup_html", "upcitemdb_json", "barcodelookup_json":
		return "upcitemdb-barcodelookup"
	case "open_product_wikidata_html", "wikidata_gtin_sparql_json", "opengtindb_text":
		return "open-product-wikidata-gtin"
	case "energy_star_html", "energy_star_json":
		return "energy-star"
	case "fcc_test_report_html", "fcc_test_report_json":
		return "fcc-test-report"
	case "fcc_id_html":
		return "fcc-id"
	case "prop65_warnings_html":
		return "prop65-warnings"
	default:
		return ""
	}
}

// Wave3GTINIdentityRunHTML executes a Category Q HTML extractor and returns DeclarativePostFetchResult.
func Wave3GTINIdentityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3GTINIdentityHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GTINMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GTINMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE negative-shell checks or DOM parsing.
	if !wave3GTINMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3GTINHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3GTINDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "gs1_us_html":
		res = wave3GTINExtractGS1USHTML(rawHTML, baseURL, extractorID)
	case "open_icecat_html":
		res = wave3GTINExtractOpenIcecatHTML(rawHTML, baseURL, extractorID)
	case "upcitemdb_barcodelookup_html":
		res = wave3GTINExtractUPCItemDBBarcodeLookupHTML(rawHTML, baseURL, extractorID)
	case "open_product_wikidata_html":
		res = wave3GTINExtractOpenProductWikidataHTML(rawHTML, baseURL, extractorID)
	case "energy_star_html":
		res = wave3GTINExtractEnergyStarHTML(rawHTML, probeLower, baseURL, extractorID)
	case "fcc_test_report_html":
		res = wave3GTINExtractFCCTestReportHTML(rawHTML, probeLower, baseURL, extractorID)
	case "fcc_id_html":
		res = wave3GTINExtractFCCIDHTML(rawHTML, baseURL, extractorID)
	case "prop65_warnings_html":
		res = wave3GTINExtractProp65WarningsHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3GTINFinalizePostFetch(res)
}

// RunWave3GTINIdentityHTMLMode executes a Category Q HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3GTINIdentityHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3GTINIdentityRunHTML(mode, rawHTML, baseURL, wave3GTINDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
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

// FormatWave3GTINIdentityJSONDoc formats a Category Q JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3GTINIdentityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GTINIdentityJSONMode(mode) || len(raw) == 0 || len(raw) > wave3GTINMaxJSONBytes {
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
	case "gs1_us_json":
		doc, handled = wave3GTINFormatGS1USJSON(parsed, params, origURL)
	case "open_icecat_json":
		doc, handled = wave3GTINFormatOpenIcecatJSON(parsed, params, origURL)
	case "upcitemdb_json":
		doc, handled = wave3GTINFormatUPCItemDBJSON(parsed, params, origURL)
	case "barcodelookup_json":
		doc, handled = wave3GTINFormatBarcodeLookupJSON(parsed, params, origURL)
	case "wikidata_gtin_sparql_json":
		doc, handled = wave3GTINFormatWikidataSPARQLJSON(parsed, origURL)
	case "energy_star_json":
		doc, handled = wave3GTINFormatEnergyStarJSON(parsed, params, origURL)
	case "fcc_test_report_json":
		doc, handled = wave3GTINFormatFCCTestReportJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3GTINFinalizeDoc(doc), true
}

// FormatWave3GTINIdentityJSONMode formats a Category Q JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GTINIdentityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GTINIdentityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3GTINIdentityTextDoc formats a Category Q text twin payload (`opengtindb_text`) into DeclarativeFormattedDoc.
func FormatWave3GTINIdentityTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GTINIdentityTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3GTINMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3GTINMaxTextBytes)
	}
	trimmed := strings.TrimSpace(rawBody)
	if trimmed == "" || strings.HasPrefix(trimmed, "<") {
		return nil, false
	}
	doc, handled := wave3GTINFormatOpenGTINDBText(trimmed, params, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3GTINFinalizeDoc(doc), true
}

// FormatWave3GTINIdentityTextMode formats a Category Q text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GTINIdentityTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GTINIdentityTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Negative Shell Hygiene ──────────────────────────────────────────────────────────

func wave3GTINMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "gs1_us_html":
		return strings.Contains(urlLower, "gs1us.org") ||
			strings.Contains(urlLower, "gs1.org") ||
			strings.Contains(probeLower, "gs1") ||
			strings.Contains(probeLower, "gepir") ||
			strings.Contains(probeLower, "gtin") ||
			strings.Contains(probeLower, "company prefix")
	case "open_icecat_html":
		return strings.Contains(urlLower, "icecat.biz") ||
			strings.Contains(urlLower, "icecat.us") ||
			strings.Contains(probeLower, "icecat") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(probeLower, "application/ld+json")
	case "upcitemdb_barcodelookup_html":
		return strings.Contains(urlLower, "upcitemdb.com") ||
			strings.Contains(urlLower, "barcodelookup.com") ||
			strings.Contains(probeLower, "upcitemdb") ||
			strings.Contains(probeLower, "barcodelookup") ||
			strings.Contains(probeLower, "detail-list") ||
			strings.Contains(probeLower, "upc-a:")
	case "open_product_wikidata_html":
		return strings.Contains(urlLower, "opengtindb.org") ||
			strings.Contains(urlLower, "wikidata.org") ||
			strings.Contains(probeLower, "opengtindb") ||
			strings.Contains(probeLower, "wikidata") ||
			strings.Contains(probeLower, "gtin")
	case "energy_star_html":
		return strings.Contains(urlLower, "energystar.gov") ||
			strings.Contains(probeLower, "energystar") ||
			strings.Contains(probeLower, "energy star") ||
			strings.Contains(probeLower, "productfinder")
	case "fcc_test_report_html":
		return strings.Contains(urlLower, "apps.fcc.gov") ||
			strings.Contains(probeLower, "oetcf") ||
			strings.Contains(probeLower, "equipment authorization") ||
			strings.Contains(probeLower, "viewexhibitreport") ||
			strings.Contains(probeLower, "fcc id") ||
			strings.Contains(probeLower, "fcc_id")
	case "fcc_id_html":
		return strings.Contains(urlLower, "fccid.io") ||
			strings.Contains(probeLower, "fcc id") ||
			strings.Contains(probeLower, "fccid.io") ||
			strings.Contains(probeLower, "grantee")
	case "prop65_warnings_html":
		return strings.Contains(urlLower, "oehha.ca.gov") ||
			strings.Contains(urlLower, "p65warnings.ca.gov") ||
			strings.Contains(probeLower, "proposition 65") ||
			strings.Contains(probeLower, "proposition-65") ||
			strings.Contains(probeLower, "p65warnings") ||
			strings.Contains(probeLower, "oehha")
	default:
		return false
	}
}

func wave3GTINIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "error=true") ||
		strings.Contains(urlLower, "error=1") {
		return true
	}
	pathOnly := urlLower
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
		strings.HasSuffix(pathOnly, "/error.aspx") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/")
}

func wave3GTINIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3GTINRxNotFoundTitle.MatchString(t) ||
		wave3GTINRxMaintTitle.MatchString(t) ||
		wave3GTINRxErrorTitle.MatchString(t)
}

func wave3GTINIsGenericTitle(title string) bool {
	return wave3GTINRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3GTINExtractTitleBounded(rawHTML string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	m := wave3GTINRxTitleTag.FindStringSubmatch(head)
	if len(m) < 2 {
		return ""
	}
	return wave3GTINCleanText(m[1])
}

func wave3GTINExtractMetaBounded(rawHTML, targetKey string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	targetLower := strings.ToLower(strings.TrimSpace(targetKey))
	for _, tag := range wave3GTINRxMetaTag.FindAllString(head, 64) {
		nameVal, _ := getAttrValueLinearDeclHTML(tag, "name")
		propVal, _ := getAttrValueLinearDeclHTML(tag, "property")
		if strings.EqualFold(strings.TrimSpace(nameVal), targetLower) || strings.EqualFold(strings.TrimSpace(propVal), targetLower) {
			contentVal, ok := getAttrValueLinearDeclHTML(tag, "content")
			if ok {
				return wave3GTINCleanText(contentVal)
			}
		}
	}
	return ""
}

func wave3GTINVisibleBodyTextLen(rawHTML string) int {
	lower := asciiLowerExtractString(rawHTML)
	bodySrc := rawHTML
	if bIdx := strings.Index(lower, "<body"); bIdx >= 0 {
		if gt := strings.IndexByte(rawHTML[bIdx:], '>'); gt >= 0 {
			bodySrc = rawHTML[bIdx+gt+1:]
		}
	}
	stripped := stripScriptsStylesNoscriptDeclHTML(bodySrc)
	stripped = wave3GTINRxHTMLTag.ReplaceAllString(stripped, " ")
	return len(strings.TrimSpace(wave3GTINCleanText(stripped)))
}

func wave3GTINHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3GTINIsNegativeURL(urlLower) {
		return true
	}
	if mode == "fcc_id_html" && strings.Contains(urlLower, "/viewexhibitreport.cfm") {
		return true
	}
	// Incapsula WAF challenge (Prop65 / OEHHA & general)
	if strings.Contains(probeLower, "/_incapsula_resource") || strings.Contains(probeLower, "incapsula incident id") {
		return true
	}
	// Cloudflare / Akamai / Fastly WAF / PoW challenges
	if strings.Contains(probeLower, "cf-mitigated") ||
		strings.Contains(probeLower, "challenge-platform") ||
		strings.Contains(probeLower, "/_fs-ch-") ||
		strings.Contains(probeLower, "/__meb_verify") ||
		strings.Contains(probeLower, "barcode lookup security verification") ||
		strings.Contains(probeLower, "security check | fcc id") ||
		strings.Contains(probeLower, "you don't have permission to access") ||
		strings.Contains(probeLower, "enable javascript and cookies to continue") ||
		strings.Contains(probeLower, "__next_error__") {
		return true
	}
	if strings.Contains(probeLower, `name="robots"`) && strings.Contains(probeLower, "noindex") && strings.Contains(probeLower, "nofollow") {
		if wave3GTINVisibleBodyTextLen(rawHTML) < 40 {
			return true
		}
	}
	title := wave3GTINExtractTitleBounded(rawHTML)
	if wave3GTINIsNegativeTitle(title) {
		return true
	}
	if strings.Contains(probeLower, "scheduled maintenance") ||
		strings.Contains(probeLower, "down for maintenance") ||
		strings.Contains(probeLower, "this site is undergoing maintenance") ||
		strings.Contains(probeLower, "temporarily unavailable") {
		if wave3GTINVisibleBodyTextLen(rawHTML) < 500 {
			return true
		}
	}
	// Energy Star unhydrated ProductFinder SPA shell
	if mode == "energy_star_html" && strings.Contains(probeLower, `id="main"`) && strings.Contains(probeLower, `data-basepath="/productfinder`) {
		if wave3GTINVisibleBodyTextLen(rawHTML) < 80 {
			return true
		}
	}
	// Empty SPA/CSR shell detection when no SSR hydration script is present
	hasHydration := strings.Contains(probeLower, "application/ld+json") || strings.Contains(probeLower, "__next_data__")
	if !hasHydration {
		isEmptyRoot := strings.Contains(probeLower, `<div id="root"></div>`) ||
			strings.Contains(probeLower, `<div id="__next"></div>`) ||
			strings.Contains(probeLower, `<div id="app"></div>`) ||
			strings.Contains(probeLower, `<app-root></app-root>`)
		if isEmptyRoot && wave3GTINVisibleBodyTextLen(rawHTML) < 80 {
			return true
		}
	}
	return false
}

func wave3GTINIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if errVal, hasErr := obj["error"]; hasErr && errVal != nil {
		switch v := errVal.(type) {
		case bool:
			if v {
				return true
			}
		case string:
			if strings.TrimSpace(v) != "" {
				return true
			}
		case map[string]any:
			if len(v) > 0 {
				return true
			}
		}
	}
	for _, k := range []string{"statusCode", "status_code", "status"} {
		if n, ok := wave3GTINFloatVal(obj[k]); ok && n >= 400 {
			return true
		}
	}
	if msg := strings.ToLower(wave3GTINStringVal(obj["message"])); msg != "" {
		if strings.Contains(msg, "not found") ||
			strings.Contains(msg, "unauthorized") ||
			strings.Contains(msg, "forbidden") ||
			strings.Contains(msg, "invalid key") ||
			strings.Contains(msg, "missing subscription") ||
			strings.Contains(msg, "access denied") {
			if len(obj) <= 4 {
				return true
			}
		}
	}
	return false
}

// ── Strict GTIN & Formatting Helpers ─────────────────────────────────────────────────────────────

// wave3GTINValidStrict validates strictly against NormalizeStrictGTIN (8, 12, 13, or 14 ASCII digits ONLY).
func wave3GTINValidStrict(raw string) string {
	return NormalizeStrictGTIN(raw)
}

// wave3GTINValidStrictFormatted normalizes whitespace/hyphen-grouped barcode strings (e.g. "0 12000 16115 5")
// ONLY if the input contains solely ASCII digits, spaces, and hyphens, then enforces NormalizeStrictGTIN.
// ISBN-10s (10 digits), ASINs, SKUs, hex strings, and 9/11-digit numbers are strictly rejected.
func wave3GTINValidStrictFormatted(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 32 {
		return ""
	}
	var digits strings.Builder
	digits.Grow(16)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits.WriteByte(c)
		} else if c != ' ' && c != '-' {
			return ""
		}
	}
	return NormalizeStrictGTIN(digits.String())
}

func wave3GTINCleanText(s string) string {
	if s == "" {
		return ""
	}
	unesc := stdhtml.UnescapeString(s)
	collapsed := strings.TrimSpace(wave3GTINRxSpace.ReplaceAllString(unesc, " "))
	return collapsed
}

func wave3GTINStripTags(s string) string {
	if s == "" {
		return ""
	}
	return wave3GTINCleanText(wave3GTINRxHTMLTag.ReplaceAllString(s, " "))
}

func wave3GTINStringVal(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3GTINFloatVal(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(t, ",", ""))
		s = strings.TrimPrefix(s, "$")
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func wave3GTINPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3GTINStripTags(wave3GTINStringVal(v)), maxLen)
}

func wave3GTINFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave3GTINNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func wave3GTINAddLink(links *[]string, seen map[string]bool, raw, base string) {
	if len(*links) >= wave3GTINMaxLinks {
		return
	}
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3GTINExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3GTINCleanText(doc.Text("h1")), 240); h1 != "" && !wave3GTINIsGenericTitle(h1) && !wave3GTINIsNegativeTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(wave3GTINExtractMetaBounded(rawHTML, "og:title"), 240); og != "" && !wave3GTINIsGenericTitle(og) && !wave3GTINIsNegativeTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(wave3GTINExtractTitleBounded(rawHTML), 240); t != "" && !wave3GTINIsGenericTitle(t) && !wave3GTINIsNegativeTitle(t) {
		return t
	}
	return ""
}

func wave3GTINExtractMetaDesc(rawHTML string) string {
	return wave3GTINFirstNonEmpty(
		SanitizeSchemaPlainField(wave3GTINExtractMetaBounded(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(wave3GTINExtractMetaBounded(rawHTML, "description"), 600),
	)
}

func wave3GTINFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeSchemaPlainField(doc.Title, 240)
	doc.Description = SanitizeSchemaPlainField(doc.Description, 600)
	doc.Author = SanitizeSchemaPlainField(doc.Author, 160)
	doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
	if len(doc.Records) > wave3GTINMaxRecords {
		doc.Records = doc.Records[:wave3GTINMaxRecords]
	}
	if len(doc.Links) > wave3GTINMaxLinks {
		doc.Links = doc.Links[:wave3GTINMaxLinks]
	}
	return doc
}

func wave3GTINFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	res.Title = SanitizeSchemaPlainField(res.Title, 240)
	res.Description = SanitizeSchemaPlainField(res.Description, 600)
	res.Author = SanitizeSchemaPlainField(res.Author, 160)
	res.PublishedTime = SanitizeSchemaPlainField(res.PublishedTime, 64)
	if len(res.Records) > wave3GTINMaxRecords {
		res.Records = res.Records[:wave3GTINMaxRecords]
	}
	if len(res.Links) > wave3GTINMaxLinks {
		res.Links = res.Links[:wave3GTINMaxLinks]
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func wave3GTINExtractQueryParam(origURL string, keys ...string) string {
	u, err := url.Parse(origURL)
	if err != nil {
		return ""
	}
	q := u.Query()
	for qk, qvals := range q {
		for _, k := range keys {
			if strings.EqualFold(qk, k) && len(qvals) > 0 {
				return strings.TrimSpace(qvals[0])
			}
		}
	}
	return ""
}

func wave3GTINCollectStrictGTINs(vals ...any) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		g := wave3GTINValidStrictFormatted(raw)
		if g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	for _, v := range vals {
		switch t := v.(type) {
		case string:
			add(t)
		case json.Number:
			add(t.String())
		case []any:
			for _, el := range t {
				add(wave3GTINStringVal(el))
			}
		case []string:
			for _, el := range t {
				add(el)
			}
		}
	}
	return out
}

// ── #368 GS1 US Data Hub (`gs1_us_json` + `gs1_us_html`) ─────────────────────────────────────────

func wave3GTINFormatGS1USJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	var rootObj map[string]any
	switch t := parsed.(type) {
	case map[string]any:
		if wave3GTINIsGenericJSONError(t) {
			return nil, false
		}
		rootObj = t
		for _, k := range []string{"gtins", "items", "results", "data", "records"} {
			if arr, ok := t[k].([]any); ok && len(arr) > 0 {
				rawItems = arr
				break
			}
		}
		if len(rawItems) == 0 {
			rawItems = []any{t}
		}
	case []any:
		if len(t) == 0 {
			return nil, false
		}
		rawItems = t
	default:
		return nil, false
	}

	reqGTIN := wave3GTINValidStrict(wave3GTINFirstNonEmpty(params["gtin"], wave3GTINExtractQueryParam(origURL, "gtin", "GTIN")))
	var records []map[string]any
	var rows [][]string

	for _, item := range rawItems {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		gtinList := wave3GTINCollectStrictGTINs(m["gtin"], m["gtin14"], m["gtin13"], m["gtin12"], m["gtin8"], m["upc"], m["ean"])
		gtin := ""
		if len(gtinList) > 0 {
			gtin = gtinList[0]
		} else if reqGTIN != "" {
			gtin = reqGTIN
		}

		company := wave3GTINFirstNonEmpty(
			wave3GTINPlain(m["companyName"], 180),
			wave3GTINPlain(m["licenseeName"], 180),
			wave3GTINPlain(m["brandOwner"], 180),
			wave3GTINPlain(m["partyName"], 180),
			wave3GTINPlain(wave3GTINNestedMap(m, "licensee")["name"], 180),
		)
		gln := wave3GTINValidStrict(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gln"]), wave3GTINStringVal(m["informationProviderGln"])))
		prefix := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gs1CompanyPrefix"]), wave3GTINStringVal(m["companyPrefix"])), 40)
		brand := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["brandName"]), wave3GTINStringVal(m["brand"])), 140)
		desc := wave3GTINPlain(wave3GTINFirstNonEmpty(
			wave3GTINStringVal(m["productDescription"]),
			wave3GTINStringVal(m["gtinName"]),
			wave3GTINStringVal(m["description"]),
			wave3GTINStringVal(m["title"]),
		), 260)
		status := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gtinStatus"]), wave3GTINStringVal(m["status"])), 64)
		gpc := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gpcCategoryName"]), wave3GTINStringVal(m["gpcCategoryCode"])), 120)
		country := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["targetMarket"]), wave3GTINStringVal(m["countryCode"])), 48)

		if gtin == "" && company == "" && gln == "" && desc == "" {
			continue
		}

		rec := map[string]any{}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if company != "" {
			rec["companyName"] = company
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if gln != "" {
			rec["gln"] = gln
		}
		if prefix != "" {
			rec["companyPrefix"] = prefix
		}
		if status != "" {
			rec["status"] = status
		}
		if gpc != "" {
			rec["gpcCategory"] = gpc
		}
		if desc != "" {
			rec["description"] = desc
		}
		if country != "" {
			rec["country"] = country
		}
		records = append(records, rec)
		rows = append(rows, []string{
			wave3GTINFirstNonEmpty(gtin, "-"),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(company, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(brand, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(status, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(desc, gpc, "-")),
		})
	}

	if len(records) == 0 {
		return nil, false
	}

	first := records[0]
	title := "GS1 US Data Hub"
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		title = "GS1 US Data Hub: GTIN " + g
	} else if c := wave3GTINStringVal(first["companyName"]); c != "" {
		title = "GS1 US Data Hub: " + c
	}

	var bullets []string
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if c := wave3GTINStringVal(first["companyName"]); c != "" {
		bullets = append(bullets, "- **Company / Licensee**: "+escapeDeclMarkdownBrackets(c))
	}
	if b := wave3GTINStringVal(first["brand"]); b != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(b))
	}
	if gln := wave3GTINStringVal(first["gln"]); gln != "" {
		bullets = append(bullets, "- **GLN**: `"+gln+"`")
	}
	if p := wave3GTINStringVal(first["companyPrefix"]); p != "" {
		bullets = append(bullets, "- **GS1 Company Prefix**: `"+sanitizeDeclInlineCodeVal(p)+"`")
	}
	if st := wave3GTINStringVal(first["status"]); st != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(st))
	}
	if gpc := wave3GTINStringVal(first["gpcCategory"]); gpc != "" {
		bullets = append(bullets, "- **GPC Category**: "+escapeDeclMarkdownBrackets(gpc))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 1 || (rootObj != nil && len(rawItems) > 1) {
		blocks = append(blocks, "## GS1 Records\n\n"+formatDeclarativeGFMTable([]string{"GTIN", "Licensee", "Brand", "Status", "Description"}, rows))
	} else if d := wave3GTINStringVal(first["description"]); d != "" {
		blocks = append(blocks, "## Product Description\n\n"+escapeDeclMarkdownBlock(d))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: wave3GTINPlain(first["description"], 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
	}, true
}

func wave3GTINExtractGS1USHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3GTINExtractMetaDesc(rawHTML)

	kv := make(map[string]string)
	var kvOrder []string
	addKV := func(k, v string) {
		ck := SanitizeSchemaPlainField(k, 80)
		cv := SanitizeSchemaPlainField(v, 240)
		if ck == "" || cv == "" {
			return
		}
		lk := strings.ToLower(ck)
		if _, exists := kv[lk]; !exists {
			kv[lk] = cv
			kvOrder = append(kvOrder, ck)
		}
	}

	var gtin string
	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			v := dl[k]
			if strings.Contains(k, "gtin") || strings.Contains(k, "upc") || strings.Contains(k, "ean") {
				if g := wave3GTINValidStrictFormatted(v); g != "" {
					if gtin == "" {
						gtin = g
					}
					addKV(k, g)
				}
				continue
			}
			addKV(k, v)
		}
		for _, row := range doc.TableRows("table") {
			if len(row) >= 2 {
				lk := strings.ToLower(row[0])
				if strings.Contains(lk, "gtin") || strings.Contains(lk, "upc") || strings.Contains(lk, "ean") {
					if g := wave3GTINValidStrictFormatted(row[1]); g != "" {
						if gtin == "" {
							gtin = g
						}
						addKV(row[0], g)
					}
					continue
				}
				addKV(row[0], row[1])
			}
		}
	}

	var paras []string
	if doc != nil {
		for _, pNode := range doc.Select("main p, article p, .cmp-text p, .text p", 8) {
			pt := SanitizeSchemaPlainField(wave3GTINCleanText(pNode.Text()), 500)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}
	if len(paras) == 0 && len(kvOrder) == 0 && desc == "" {
		return nil
	}

	rec := map[string]any{"title": title}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	var bullets []string
	if gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	for _, k := range kvOrder {
		v := kv[strings.ToLower(k)]
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)))
		if len(bullets) >= 12 {
			break
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GTINFirstNonEmpty(desc, sliceRunesMax(strings.Join(paras, " "), 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #369 Open Icecat (`open_icecat_json` + `open_icecat_html`) ───────────────────────────────────

func wave3GTINFormatOpenIcecatJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3GTINIsGenericJSONError(obj) {
		return nil, false
	}
	if sc, okSC := wave3GTINFloatVal(obj["StatusCode"]); okSC && sc != 0 {
		return nil, false
	}
	if msg := strings.TrimSpace(wave3GTINStringVal(obj["msg"])); msg != "" && !strings.EqualFold(msg, "OK") {
		return nil, false
	}
	data := wave3GTINNestedMap(obj, "data")
	if data == nil {
		return nil, false
	}
	gi := wave3GTINNestedMap(data, "GeneralInfo")
	if gi == nil {
		return nil, false
	}

	icecatID := wave3GTINPlain(gi["IcecatId"], 32)
	titleInfo := wave3GTINNestedMap(gi, "TitleInfo")
	title := wave3GTINFirstNonEmpty(
		wave3GTINPlain(gi["Title"], 240),
		wave3GTINPlain(titleInfo["GeneratedIntTitle"], 240),
		wave3GTINPlain(gi["ProductName"], 240),
	)
	if title == "" {
		return nil, false
	}

	brandInfo := wave3GTINNestedMap(gi, "BrandInfo")
	brand := wave3GTINFirstNonEmpty(
		wave3GTINPlain(gi["Brand"], 140),
		wave3GTINPlain(brandInfo["BrandName"], 140),
	)
	mpn := wave3GTINPlain(gi["BrandPartCode"], 120)
	catObj := wave3GTINNestedMap(gi, "Category", "Name")
	category := wave3GTINPlain(catObj["Value"], 120)
	releaseDate := wave3GTINPlain(gi["ReleaseDate"], 32)

	gtins := wave3GTINCollectStrictGTINs(gi["GTIN"], params["gtin"], wave3GTINExtractQueryParam(origURL, "GTIN", "gtin"))
	primaryGTIN := ""
	if len(gtins) > 0 {
		primaryGTIN = gtins[0]
	}

	sumDescObj := wave3GTINNestedMap(gi, "SummaryDescription")
	descObj := wave3GTINNestedMap(gi, "Description")
	shortDesc := wave3GTINFirstNonEmpty(
		wave3GTINPlain(sumDescObj["ShortSummaryDescription"], 600),
		wave3GTINPlain(descObj["ShortDesc"], 600),
	)
	longDesc := wave3GTINFirstNonEmpty(
		wave3GTINPlain(sumDescObj["LongSummaryDescription"], 1600),
		wave3GTINPlain(descObj["LongDesc"], 1600),
		shortDesc,
	)

	var specRows [][]string
	if fGroups, okFG := data["FeaturesGroups"].([]any); okFG {
		for _, fgAny := range fGroups {
			if len(specRows) >= 25 {
				break
			}
			fg, okFGMap := fgAny.(map[string]any)
			if !okFGMap {
				continue
			}
			groupName := wave3GTINPlain(wave3GTINNestedMap(fg, "FeatureGroup", "Name")["Value"], 80)
			feats, okFeats := fg["Features"].([]any)
			if !okFeats {
				continue
			}
			for _, fAny := range feats {
				if len(specRows) >= 25 {
					break
				}
				fMap, okF := fAny.(map[string]any)
				if !okF {
					continue
				}
				fname := wave3GTINPlain(wave3GTINNestedMap(fMap, "Feature", "Name")["Value"], 100)
				fval := wave3GTINFirstNonEmpty(
					wave3GTINPlain(fMap["PresentationValue"], 140),
					wave3GTINPlain(fMap["Value"], 140),
				)
				if fname != "" && fval != "" {
					specRows = append(specRows, []string{
						escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(groupName, "-")),
						escapeDeclMarkdownBrackets(fname),
						escapeDeclMarkdownBrackets(fval),
					})
				}
			}
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	if pic := wave3GTINNestedMap(gi, "ProductPicture"); pic != nil {
		wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(pic["HighPic"]), origURL)
	}
	if descObj != nil {
		wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(descObj["URL"]), origURL)
		wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(descObj["PDFURL"]), origURL)
	}

	rec := map[string]any{"title": title}
	var bullets []string
	if icecatID != "" {
		rec["icecatId"] = icecatID
		bullets = append(bullets, "- **Icecat ID**: `"+sanitizeDeclInlineCodeVal(icecatID)+"`")
	}
	if primaryGTIN != "" {
		rec["gtin"] = primaryGTIN
		bullets = append(bullets, "- **GTIN**: `"+strings.Join(gtins, "`, `")+"`")
	}
	if brand != "" {
		rec["brand"] = brand
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if mpn != "" {
		rec["mpn"] = mpn
		bullets = append(bullets, "- **Part Code (MPN)**: `"+sanitizeDeclInlineCodeVal(mpn)+"`")
	}
	if category != "" {
		rec["category"] = category
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(category))
	}
	if releaseDate != "" {
		rec["releaseDate"] = releaseDate
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(releaseDate))
	}
	if shortDesc != "" {
		rec["description"] = shortDesc
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if longDesc != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclMarkdownBlock(longDesc))
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Group", "Feature", "Value"}, specRows))
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(shortDesc, 260),
		Author:        brand,
		PublishedTime: releaseDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3GTINExtractOpenIcecatHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var prod map[string]any
	for _, o := range ldObjs {
		if t, _ := o["@type"].(string); strings.EqualFold(t, "Product") {
			prod = o
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if prod != nil {
		if n := wave3GTINPlain(prod["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}

	var gtin, brand, mpn, desc string
	if prod != nil {
		gtins := wave3GTINCollectStrictGTINs(prod["gtin14"], prod["gtin13"], prod["gtin12"], prod["gtin8"], prod["gtin"])
		if len(gtins) > 0 {
			gtin = gtins[0]
		}
		if bm, ok := prod["brand"].(map[string]any); ok {
			brand = wave3GTINPlain(bm["name"], 120)
		} else {
			brand = wave3GTINPlain(prod["brand"], 120)
		}
		mpn = wave3GTINPlain(prod["mpn"], 120)
		desc = wave3GTINPlain(prod["description"], 1200)
	}
	if desc == "" {
		desc = wave3GTINExtractMetaDesc(rawHTML)
	}

	var rows [][]string
	if doc != nil {
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				if gtin == "" && (strings.Contains(strings.ToLower(r[0]), "gtin") || strings.Contains(strings.ToLower(r[0]), "ean") || strings.Contains(strings.ToLower(r[0]), "upc")) {
					gtin = wave3GTINValidStrictFormatted(r[1])
				}
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[0], 100)),
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[1], 180)),
				})
				if len(rows) >= 25 {
					break
				}
			}
		}
	}
	if prod == nil && len(rows) == 0 && desc == "" {
		return nil
	}

	rec := map[string]any{"title": title}
	var bullets []string
	if gtin != "" {
		rec["gtin"] = gtin
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if brand != "" {
		rec["brand"] = brand
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if mpn != "" {
		rec["mpn"] = mpn
		bullets = append(bullets, "- **MPN**: `"+sanitizeDeclInlineCodeVal(mpn)+"`")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Datasheet\n\n"+formatDeclarativeGFMTable([]string{"Attribute", "Value"}, rows))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #370 UPCitemdb & Barcode Lookup (`upcitemdb_json`, `barcodelookup_json`, HTML) ───────────────

func wave3GTINFormatUPCItemDBJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3GTINIsGenericJSONError(obj) {
		return nil, false
	}
	code := strings.ToUpper(wave3GTINStringVal(obj["code"]))
	if code != "" && code != "OK" {
		return nil, false
	}
	items, okItems := obj["items"].([]any)
	if !okItems || len(items) == 0 {
		return nil, false
	}

	reqUPC := wave3GTINValidStrict(wave3GTINFirstNonEmpty(params["upc"], wave3GTINExtractQueryParam(origURL, "upc", "ean", "gtin")))
	var records []map[string]any
	var offerRows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, itAny := range items {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		it, okIt := itAny.(map[string]any)
		if !okIt {
			continue
		}
		gtins := wave3GTINCollectStrictGTINs(it["ean"], it["upc"], it["gtin"], reqUPC)
		gtin := ""
		if len(gtins) > 0 {
			gtin = gtins[0]
		}
		title := wave3GTINPlain(it["title"], 240)
		brand := wave3GTINPlain(it["brand"], 140)
		model := wave3GTINPlain(it["model"], 120)
		category := wave3GTINPlain(it["category"], 180)
		desc := wave3GTINPlain(it["description"], 1200)
		asin := wave3GTINPlain(it["asin"], 32)
		if title == "" && gtin == "" {
			continue
		}

		rec := map[string]any{}
		if title != "" {
			rec["title"] = title
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if model != "" {
			rec["model"] = model
		}
		if category != "" {
			rec["category"] = category
		}
		if asin != "" {
			rec["asin"] = asin
		}
		if desc != "" {
			rec["description"] = sliceRunesMax(desc, 260)
		}
		if lowP, okLow := wave3GTINFloatVal(it["lowest_recorded_price"]); okLow && lowP > 0 {
			rec["lowestPrice"] = fmt.Sprintf("%.2f", lowP)
		}
		if highP, okHigh := wave3GTINFloatVal(it["highest_recorded_price"]); okHigh && highP > 0 {
			rec["highestPrice"] = fmt.Sprintf("%.2f", highP)
		}
		records = append(records, rec)

		if offers, okOff := it["offers"].([]any); okOff {
			for _, offAny := range offers {
				if len(offerRows) >= 15 {
					break
				}
				off, okO := offAny.(map[string]any)
				if !okO {
					continue
				}
				merchant := wave3GTINPlain(off["merchant"], 100)
				cur := wave3GTINPlain(off["currency"], 8)
				if cur == "" {
					cur = "USD"
				}
				priceStr := "-"
				if p, okP := wave3GTINFloatVal(off["price"]); okP && p > 0 {
					priceStr = fmt.Sprintf("%.2f %s", p, cur)
				}
				cond := wave3GTINPlain(off["condition"], 48)
				wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(off["link"]), origURL)
				if merchant != "" {
					offerRows = append(offerRows, []string{
						escapeDeclMarkdownBrackets(merchant),
						escapeDeclMarkdownBrackets(priceStr),
						escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(cond, "-")),
					})
				}
			}
		}
	}

	if len(records) == 0 {
		return nil, false
	}

	first := records[0]
	title := wave3GTINFirstNonEmpty(wave3GTINStringVal(first["title"]), "UPCitemdb Product")
	var bullets []string
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if b := wave3GTINStringVal(first["brand"]); b != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(b))
	}
	if m := wave3GTINStringVal(first["model"]); m != "" {
		bullets = append(bullets, "- **Model**: "+escapeDeclMarkdownBrackets(m))
	}
	if c := wave3GTINStringVal(first["category"]); c != "" {
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(c))
	}
	if lp := wave3GTINStringVal(first["lowestPrice"]); lp != "" {
		hp := wave3GTINStringVal(first["highestPrice"])
		if hp != "" && hp != lp {
			bullets = append(bullets, fmt.Sprintf("- **Recorded Price Range**: $%s - $%s", lp, hp))
		} else {
			bullets = append(bullets, fmt.Sprintf("- **Lowest Recorded Price**: $%s", lp))
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	firstItemDesc := ""
	if firstMap, okFM := items[0].(map[string]any); okFM {
		firstItemDesc = wave3GTINPlain(firstMap["description"], 1200)
	}
	if firstItemDesc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(firstItemDesc))
	}
	if len(offerRows) > 0 {
		blocks = append(blocks, "## Merchant Offers\n\n"+formatDeclarativeGFMTable([]string{"Merchant", "Price", "Condition"}, offerRows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(firstItemDesc, 260),
		Author:      wave3GTINStringVal(first["brand"]),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     records,
	}, true
}

func wave3GTINFormatBarcodeLookupJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3GTINIsGenericJSONError(obj) {
		return nil, false
	}
	prods, okProds := obj["products"].([]any)
	if !okProds || len(prods) == 0 {
		return nil, false
	}

	reqBarcode := wave3GTINValidStrict(wave3GTINFirstNonEmpty(params["barcode"], wave3GTINExtractQueryParam(origURL, "barcode", "upc", "gtin")))
	var records []map[string]any
	var storeRows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, pAny := range prods {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		p, okP := pAny.(map[string]any)
		if !okP {
			continue
		}
		gtins := wave3GTINCollectStrictGTINs(p["barcode_number"], reqBarcode)
		gtin := ""
		if len(gtins) > 0 {
			gtin = gtins[0]
		}
		title := wave3GTINFirstNonEmpty(wave3GTINPlain(p["title"], 240), wave3GTINPlain(p["product_name"], 240))
		brand := wave3GTINFirstNonEmpty(wave3GTINPlain(p["brand"], 140), wave3GTINPlain(p["manufacturer"], 140))
		mpn := wave3GTINPlain(p["mpn"], 120)
		model := wave3GTINPlain(p["model"], 120)
		category := wave3GTINPlain(p["category"], 180)
		formats := wave3GTINPlain(p["barcode_formats"], 160)
		if title == "" && gtin == "" {
			continue
		}

		rec := map[string]any{}
		if title != "" {
			rec["title"] = title
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if mpn != "" {
			rec["mpn"] = mpn
		}
		if model != "" {
			rec["model"] = model
		}
		if category != "" {
			rec["category"] = category
		}
		if formats != "" {
			rec["barcodeFormats"] = formats
		}
		records = append(records, rec)

		if stores, okSt := p["stores"].([]any); okSt {
			for _, stAny := range stores {
				if len(storeRows) >= 15 {
					break
				}
				st, okS := stAny.(map[string]any)
				if !okS {
					continue
				}
				stName := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(st["name"]), wave3GTINStringVal(st["store_name"])), 100)
				cur := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(st["currency"]), wave3GTINStringVal(st["currency_symbol"])), 8)
				price := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(st["price"]), wave3GTINStringVal(st["store_price"])), 32)
				wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(st["link"]), origURL)
				if stName != "" {
					storeRows = append(storeRows, []string{
						escapeDeclMarkdownBrackets(stName),
						escapeDeclMarkdownBrackets(strings.TrimSpace(price + " " + cur)),
					})
				}
			}
		}
	}

	if len(records) == 0 {
		return nil, false
	}

	first := records[0]
	title := wave3GTINFirstNonEmpty(wave3GTINStringVal(first["title"]), "Barcode Lookup Product")
	var bullets []string
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if f := wave3GTINStringVal(first["barcodeFormats"]); f != "" {
		bullets = append(bullets, "- **Barcode Formats**: "+escapeDeclMarkdownBrackets(f))
	}
	if b := wave3GTINStringVal(first["brand"]); b != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(b))
	}
	if mpn := wave3GTINStringVal(first["mpn"]); mpn != "" {
		bullets = append(bullets, "- **MPN**: `"+sanitizeDeclInlineCodeVal(mpn)+"`")
	}
	if c := wave3GTINStringVal(first["category"]); c != "" {
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(c))
	}

	firstDesc := ""
	if p0, ok0 := prods[0].(map[string]any); ok0 {
		firstDesc = wave3GTINPlain(p0["description"], 1200)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if firstDesc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(firstDesc))
	}
	if len(storeRows) > 0 {
		blocks = append(blocks, "## Store Pricing\n\n"+formatDeclarativeGFMTable([]string{"Store", "Price"}, storeRows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(firstDesc, 260),
		Author:      wave3GTINStringVal(first["brand"]),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     records,
	}, true
}

func wave3GTINExtractUPCItemDBBarcodeLookupHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}

	var gtin, brand, model, category string
	var detailRows [][]string
	if doc != nil {
		for _, row := range doc.TableRows("table.detail-list, table") {
			if len(row) < 2 {
				continue
			}
			label := strings.TrimSuffix(SanitizeSchemaPlainField(row[0], 80), ":")
			val := SanitizeSchemaPlainField(row[1], 180)
			if label == "" || val == "" {
				continue
			}
			ll := strings.ToLower(label)
			if strings.Contains(ll, "upc") || strings.Contains(ll, "ean") || strings.Contains(ll, "gtin") {
				if g := wave3GTINValidStrictFormatted(val); g != "" {
					if gtin == "" {
						gtin = g
					}
					detailRows = append(detailRows, []string{escapeDeclMarkdownBrackets(label), g})
				}
				continue
			}
			if strings.Contains(ll, "brand") && brand == "" {
				brand = val
			}
			if strings.Contains(ll, "model") && model == "" {
				model = val
			}
			if strings.Contains(ll, "category") && category == "" {
				category = val
			}
			detailRows = append(detailRows, []string{escapeDeclMarkdownBrackets(label), escapeDeclMarkdownBrackets(val)})
			if len(detailRows) >= 20 {
				break
			}
		}
	}
	desc := wave3GTINExtractMetaDesc(rawHTML)
	if len(detailRows) == 0 && gtin == "" && desc == "" {
		return nil
	}

	rec := map[string]any{"title": title}
	var bullets []string
	if gtin != "" {
		rec["gtin"] = gtin
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if brand != "" {
		rec["brand"] = brand
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if model != "" {
		rec["model"] = model
		bullets = append(bullets, "- **Model**: "+escapeDeclMarkdownBrackets(model))
	}
	if category != "" {
		rec["category"] = category
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(category))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(detailRows) > 0 {
		blocks = append(blocks, "## Product Details\n\n"+formatDeclarativeGFMTable([]string{"Field", "Value"}, detailRows))
	} else if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #371 Open Product Data & Wikidata GTIN (`opengtindb_text`, `wikidata_gtin_sparql_json`, HTML) ─

func wave3GTINFormatOpenGTINDBText(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	lines := strings.Split(strings.ReplaceAll(rawBody, "\r\n", "\n"), "\n")
	fields := make(map[string]string)
	sawErrorLine := false
	errCode := ""

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || line == "---" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:eq]))
		v := SanitizeSchemaPlainField(strings.TrimSpace(line[eq+1:]), 280)
		if k == "error" {
			sawErrorLine = true
			errCode = v
			continue
		}
		if v != "" {
			if _, exists := fields[k]; !exists {
				fields[k] = v
			}
		}
	}

	if !sawErrorLine || errCode != "0" {
		return nil, false
	}

	gtin := wave3GTINValidStrict(wave3GTINFirstNonEmpty(
		fields["ean"],
		fields["gtin"],
		params["ean"],
		wave3GTINExtractQueryParam(origURL, "ean", "gtin"),
	))
	name := wave3GTINFirstNonEmpty(fields["detailname"], fields["name"])
	if name == "" && gtin == "" {
		return nil, false
	}

	vendor := fields["vendor"]
	mainCat := fields["maincat"]
	subCat := fields["subcat"]
	origin := fields["origin"]
	descr := fields["descr"]

	title := wave3GTINFirstNonEmpty(name, "OpenGTINdb Product")
	if gtin != "" && name != "" {
		title = fmt.Sprintf("%s (GTIN %s)", name, gtin)
	}

	rec := map[string]any{}
	var bullets []string
	if gtin != "" {
		rec["gtin"] = gtin
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if name != "" {
		rec["title"] = name
	}
	if vendor != "" {
		rec["brand"] = vendor
		bullets = append(bullets, "- **Vendor / Brand**: "+escapeDeclMarkdownBrackets(vendor))
	}
	if mainCat != "" || subCat != "" {
		cat := strings.TrimSpace(mainCat)
		if subCat != "" {
			if cat != "" {
				cat += " / " + subCat
			} else {
				cat = subCat
			}
		}
		rec["category"] = cat
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(cat))
	}
	if origin != "" {
		rec["origin"] = origin
		bullets = append(bullets, "- **Origin**: "+escapeDeclMarkdownBrackets(origin))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if descr != "" {
		rec["description"] = descr
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(descr))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(descr, 260),
		Author:      vendor,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}, true
}

func wave3GTINFormatWikidataSPARQLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3GTINIsGenericJSONError(obj) {
		return nil, false
	}
	resObj := wave3GTINNestedMap(obj, "results")
	if resObj == nil {
		return nil, false
	}
	bindings, okB := resObj["bindings"].([]any)
	if !okB || len(bindings) == 0 {
		return nil, false
	}

	readBindingVal := func(b map[string]any, keys ...string) string {
		for _, k := range keys {
			if cell, okC := b[k].(map[string]any); okC {
				if v := wave3GTINPlain(cell["value"], 240); v != "" {
					return v
				}
			}
		}
		return ""
	}

	var records []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, bAny := range bindings {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		b, okMap := bAny.(map[string]any)
		if !okMap {
			continue
		}
		itemURI := readBindingVal(b, "item", "entity", "product")
		label := readBindingVal(b, "itemLabel", "label", "productLabel", "name")
		gtin := wave3GTINValidStrictFormatted(readBindingVal(b, "gtin", "ean", "upc", "p3962"))
		brand := readBindingVal(b, "brandLabel", "manufacturerLabel", "brand")
		desc := readBindingVal(b, "itemDescription", "description")

		if label == "" && gtin == "" && itemURI == "" {
			continue
		}
		if itemURI != "" {
			wave3GTINAddLink(&links, seenLinks, itemURI, origURL)
		}

		rec := map[string]any{}
		if label != "" {
			rec["title"] = label
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if itemURI != "" {
			rec["url"] = itemURI
		}
		if desc != "" {
			rec["description"] = desc
		}
		records = append(records, rec)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(label, itemURI, "-")),
			wave3GTINFirstNonEmpty(gtin, "-"),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(brand, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(desc, "-")),
		})
	}

	if len(records) == 0 {
		return nil, false
	}

	title := "Wikidata GTIN Query Results"
	if len(records) == 1 {
		if l := wave3GTINStringVal(records[0]["title"]); l != "" {
			title = l + " — Wikidata GTIN"
		}
	}
	md := fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), formatDeclarativeGFMTable([]string{"Item", "GTIN", "Brand", "Description"}, rows))
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func wave3GTINExtractOpenProductWikidataHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	var rows [][]string
	var gtin string
	if doc != nil {
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				k := SanitizeSchemaPlainField(r[0], 80)
				v := SanitizeSchemaPlainField(r[1], 180)
				lk := strings.ToLower(k)
				if strings.Contains(lk, "gtin") || strings.Contains(lk, "ean") || strings.Contains(lk, "upc") {
					if g := wave3GTINValidStrictFormatted(v); g != "" {
						if gtin == "" {
							gtin = g
						}
						rows = append(rows, []string{escapeDeclMarkdownBrackets(k), g})
					}
					continue
				}
				if k != "" && v != "" {
					rows = append(rows, []string{escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)})
				}
				if len(rows) >= 20 {
					break
				}
			}
		}
	}
	desc := wave3GTINExtractMetaDesc(rawHTML)
	if len(rows) == 0 && desc == "" {
		return nil
	}
	rec := map[string]any{"title": title}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if gtin != "" {
		blocks = append(blocks, "- **GTIN**: `"+gtin+"`")
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Attributes\n\n"+formatDeclarativeGFMTable([]string{"Field", "Value"}, rows))
	} else if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclMarkdownBlock(desc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #372 ENERGY STAR (`energy_star_json` + `energy_star_html`) ───────────────────────────────────

func wave3GTINFormatEnergyStarJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch t := parsed.(type) {
	case []any:
		// Socrata /resource/<id>.json array of certified product rows
		if len(t) == 0 {
			return nil, false
		}
		var records []map[string]any
		var rows [][]string
		for _, el := range t {
			if len(records) >= wave3GTINMaxRecords {
				break
			}
			m, ok := el.(map[string]any)
			if !ok {
				continue
			}
			pdID := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["pd_id"]), wave3GTINStringVal(m["id"])), 40)
			partner := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["energy_star_partner"]), wave3GTINStringVal(m["partner_name"])), 140)
			brand := wave3GTINPlain(m["brand_name"], 120)
			modelName := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["model_name"]), wave3GTINStringVal(m["product_type"])), 140)
			modelNum := wave3GTINPlain(m["model_number"], 120)
			upc := wave3GTINValidStrictFormatted(wave3GTINStringVal(m["upc"]))
			certDate := wave3GTINPlain(m["date_certified"], 32)
			energyUse := wave3GTINPlain(wave3GTINFirstNonEmpty(
				wave3GTINStringVal(m["annual_energy_use_kwh_yr"]),
				wave3GTINStringVal(m["energy_consumption"]),
			), 48)

			if pdID == "" && brand == "" && modelName == "" && modelNum == "" {
				continue
			}
			rec := map[string]any{}
			if pdID != "" {
				rec["pdId"] = pdID
			}
			if partner != "" {
				rec["partner"] = partner
			}
			if brand != "" {
				rec["brand"] = brand
			}
			if modelName != "" {
				rec["modelName"] = modelName
			}
			if modelNum != "" {
				rec["modelNumber"] = modelNum
			}
			if upc != "" {
				rec["gtin"] = upc
			}
			if certDate != "" {
				rec["dateCertified"] = certDate
			}
			if energyUse != "" {
				rec["annualEnergyUse"] = energyUse
			}
			records = append(records, rec)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(pdID, "-")),
				escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(brand, "-")),
				escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(partner, "-")),
				escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(modelName, modelNum, "-")),
				escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(modelNum, "-")),
				escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(certDate, "-")),
			})
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "ENERGY STAR Certified Products"
		if len(records) == 1 {
			b := wave3GTINStringVal(records[0]["brand"])
			m := wave3GTINFirstNonEmpty(wave3GTINStringVal(records[0]["modelName"]), wave3GTINStringVal(records[0]["modelNumber"]))
			if b != "" || m != "" {
				title = strings.TrimSpace("ENERGY STAR: " + b + " " + m)
			}
		}
		md := fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), formatDeclarativeGFMTable([]string{"PD ID", "Brand", "Partner", "Model", "Model Number", "Date Certified"}, rows))
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  records,
		}, true

	case map[string]any:
		if wave3GTINIsGenericJSONError(t) {
			return nil, false
		}
		// Socrata /api/catalog/v1
		if resArr, okCat := t["results"].([]any); okCat {
			if len(resArr) == 0 {
				return nil, false
			}
			var records []map[string]any
			var rows [][]string
			var links []string
			seenLinks := make(map[string]bool)
			for _, el := range resArr {
				if len(records) >= wave3GTINMaxRecords {
					break
				}
				entry, okE := el.(map[string]any)
				if !okE {
					continue
				}
				resMap := wave3GTINNestedMap(entry, "resource")
				if resMap == nil {
					continue
				}
				dsID := wave3GTINPlain(resMap["id"], 32)
				dsName := wave3GTINPlain(resMap["name"], 180)
				dsDesc := wave3GTINPlain(resMap["description"], 260)
				updated := wave3GTINPlain(resMap["updatedAt"], 32)
				perma := wave3GTINStringVal(entry["permalink"])
				wave3GTINAddLink(&links, seenLinks, perma, origURL)
				if dsName == "" && dsID == "" {
					continue
				}
				records = append(records, map[string]any{
					"id":          dsID,
					"name":        dsName,
					"description": dsDesc,
					"updatedAt":   updated,
					"url":         perma,
				})
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(dsID, "-")),
					escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(dsName, "-")),
					escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(updated, "-")),
				})
			}
			if len(records) == 0 {
				return nil, false
			}
			title := "ENERGY STAR Open Data Catalog"
			md := fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), formatDeclarativeGFMTable([]string{"Dataset ID", "Name", "Updated"}, rows))
			return &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: md,
				Links:    links,
				Records:  records,
			}, true
		}

		// Socrata /api/views/<4x4>.json metadata
		viewID := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(t["id"]), params["viewId"]), 32)
		name := wave3GTINPlain(t["name"], 220)
		if viewID == "" || name == "" {
			return nil, false
		}
		attribution := wave3GTINPlain(t["attribution"], 160)
		category := wave3GTINPlain(t["category"], 120)
		desc := wave3GTINPlain(t["description"], 1200)
		sodaURL := fmt.Sprintf("https://data.energystar.gov/resource/%s.json?$limit=50", viewID)
		csvURL := fmt.Sprintf("https://data.energystar.gov/api/views/%s/rows.csv?accessType=DOWNLOAD", viewID)

		var colRows [][]string
		if cols, okCols := t["columns"].([]any); okCols {
			for _, cAny := range cols {
				if len(colRows) >= 40 {
					break
				}
				cm, okC := cAny.(map[string]any)
				if !okC {
					continue
				}
				fn := wave3GTINPlain(cm["fieldName"], 80)
				if fn == "" || strings.HasPrefix(fn, ":@") {
					continue
				}
				colRows = append(colRows, []string{
					"`" + sanitizeDeclInlineCodeVal(fn) + "`",
					escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(wave3GTINPlain(cm["name"], 100), fn)),
					escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(wave3GTINPlain(cm["dataTypeName"], 48), "-")),
				})
			}
		}

		var bullets []string
		bullets = append(bullets, "- **Dataset ID**: `"+sanitizeDeclInlineCodeVal(viewID)+"`")
		bullets = append(bullets, "- **SODA JSON API**: `"+sanitizeDeclInlineCodeVal(sodaURL)+"`")
		if attribution != "" {
			bullets = append(bullets, "- **Attribution**: "+escapeDeclMarkdownBrackets(attribution))
		}
		if category != "" {
			bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(category))
		}

		blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
		}
		if len(colRows) > 0 {
			blocks = append(blocks, "## Schema\n\n"+formatDeclarativeGFMTable([]string{"Field Name", "Label", "Type"}, colRows))
		}

		return &DeclarativeFormattedDoc{
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      attribution,
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       []string{sodaURL, csvURL},
			Records: []map[string]any{{
				"id":          viewID,
				"name":        name,
				"category":    category,
				"attribution": attribution,
			}},
		}, true
	default:
		return nil, false
	}
}

func wave3GTINExtractEnergyStarHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3GTINExtractMetaDesc(rawHTML)

	var kvRows [][]string
	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			kvRows = append(kvRows, []string{
				escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(k, 80)),
				escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(dl[k], 180)),
			})
			if len(kvRows) >= 20 {
				break
			}
		}
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				kvRows = append(kvRows, []string{
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[0], 80)),
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[1], 180)),
				})
				if len(kvRows) >= 25 {
					break
				}
			}
		}
	}
	var paras []string
	if doc != nil {
		for _, pNode := range doc.Select("main p, article p", 8) {
			pt := SanitizeSchemaPlainField(wave3GTINCleanText(pNode.Text()), 500)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}
	if len(kvRows) == 0 && len(paras) == 0 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(kvRows) > 0 {
		blocks = append(blocks, "## Certified Specifications\n\n"+formatDeclarativeGFMTable([]string{"Attribute", "Value"}, kvRows))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GTINFirstNonEmpty(desc, sliceRunesMax(strings.Join(paras, " "), 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

// ── #373 FCC Test Report & FCC ID (`fcc_test_report_json`, `fcc_test_report_html`, `fcc_id_html`) ─

func wave3GTINFormatFCCTestReportJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	switch t := parsed.(type) {
	case map[string]any:
		if wave3GTINIsGenericJSONError(t) {
			return nil, false
		}
		for _, k := range []string{"results", "grants", "applications", "exhibits", "items"} {
			if arr, ok := t[k].([]any); ok && len(arr) > 0 {
				rawItems = arr
				break
			}
		}
		if len(rawItems) == 0 {
			rawItems = []any{t}
		}
	case []any:
		if len(t) == 0 {
			return nil, false
		}
		rawItems = t
	default:
		return nil, false
	}

	var records []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, item := range rawItems {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fccID := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["fcc_id"]), wave3GTINStringVal(m["fccId"])), 64)
		applicant := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["applicant"]), wave3GTINStringVal(m["grantee_name"]), wave3GTINStringVal(m["granteeName"])), 160)
		eqClass := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["equipment_class"]), wave3GTINStringVal(m["equipmentClass"])), 64)
		grantDate := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["grant_date"]), wave3GTINStringVal(m["grantDate"])), 32)
		freq := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["frequency_range"]), wave3GTINStringVal(m["frequencyRange"])), 80)
		if fccID == "" && applicant == "" {
			continue
		}
		rec := map[string]any{}
		if fccID != "" {
			rec["fccId"] = fccID
		}
		if applicant != "" {
			rec["applicant"] = applicant
		}
		if eqClass != "" {
			rec["equipmentClass"] = eqClass
		}
		if grantDate != "" {
			rec["grantDate"] = grantDate
		}
		if freq != "" {
			rec["frequencyRange"] = freq
		}
		if exArr, okEx := m["exhibits"].([]any); okEx {
			for _, exAny := range exArr {
				if exM, okM := exAny.(map[string]any); okM {
					wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(exM["url"]), origURL)
				}
			}
		}
		records = append(records, rec)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(fccID, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(applicant, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(eqClass, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(freq, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(grantDate, "-")),
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := "FCC OET Equipment Authorization"
	if f := wave3GTINStringVal(records[0]["fccId"]); f != "" {
		title = "FCC OET Equipment Authorization: " + f
	}
	md := fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), formatDeclarativeGFMTable([]string{"FCC ID", "Applicant", "Class", "Frequency", "Grant Date"}, rows))
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func wave3GTINIsFCCExhibitLink(href, label string) bool {
	lh := strings.ToLower(href)
	ll := strings.ToLower(label)
	if strings.Contains(lh, "/viewexhibitreport.cfm") || strings.Contains(lh, "subscribe.php") || strings.Contains(lh, "/frequency") {
		return false
	}
	if strings.HasSuffix(lh, ".pdf") || strings.Contains(lh, ".pdf?") {
		return true
	}
	for _, kw := range []string{"test-report", "test report", "rf-exposure", "rf exposure", "user-manual", "user manual", "internal-photos", "external-photos", "block-diagram", "schematics", "exhibit", "eas/reports/getapplication"} {
		if strings.Contains(lh, kw) || strings.Contains(ll, kw) {
			return true
		}
	}
	return false
}

func wave3GTINExtractFCCTestReportHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}

	var tableRows [][]string
	if doc != nil {
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				k := SanitizeSchemaPlainField(r[0], 90)
				v := SanitizeSchemaPlainField(r[1], 180)
				if k != "" && v != "" {
					tableRows = append(tableRows, []string{escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)})
				}
				if len(tableRows) >= 25 {
					break
				}
			}
		}
	}

	var exhibitRows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, m := range wave3GTINRxHref.FindAllStringSubmatch(rawHTML, 250) {
		if len(m) < 3 {
			continue
		}
		rawHref := strings.TrimSpace(m[1])
		label := SanitizeSchemaPlainField(wave3GTINStripTags(m[2]), 140)
		if !wave3GTINIsFCCExhibitLink(rawHref, label) {
			continue
		}
		abs := SanitizeSchemaHTTPSURL(rawHref, baseURL)
		if abs == "" {
			continue
		}
		if !seenLinks[abs] && len(links) < wave3GTINMaxLinks {
			seenLinks[abs] = true
			links = append(links, abs)
			exhibitRows = append(exhibitRows, []string{escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(label, "Exhibit")), abs})
		}
	}

	// Reject bare empty search form shells (e.g. GenericSearch.cfm without grant/exhibit data)
	if len(tableRows) == 0 && len(exhibitRows) == 0 {
		return nil
	}

	fccID := wave3GTINExtractQueryParam(baseURL, "fcc_id", "fccId")
	if fccID == "" {
		if m := wave3GTINRxFCCIDHeading.FindStringSubmatch(title); len(m) >= 2 {
			fccID = m[1]
		}
	}

	rec := map[string]any{"title": title}
	if fccID != "" {
		rec["fccId"] = fccID
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if fccID != "" {
		blocks = append(blocks, "- **FCC ID**: `"+sanitizeDeclInlineCodeVal(fccID)+"`")
	}
	if len(tableRows) > 0 {
		blocks = append(blocks, "## Equipment Authorization Details\n\n"+formatDeclarativeGFMTable([]string{"Field", "Value"}, tableRows))
	}
	if len(exhibitRows) > 0 {
		blocks = append(blocks, "## Test Reports & Exhibits\n\n"+formatDeclarativeGFMTable([]string{"Exhibit", "URL"}, exhibitRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Markdown:     strings.Join(blocks, "\n\n"),
		Links:        links,
		ReplaceLinks: true,
		Records:      []map[string]any{rec},
	}
}

func wave3GTINExtractFCCIDHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}

	fccID := ""
	if u, err := url.Parse(baseURL); err == nil {
		segs := splitNonEmptyEscapedSegments(u.EscapedPath())
		if len(segs) > 0 {
			cand, errUnesc := url.PathUnescape(segs[0])
			if errUnesc == nil && cand != "" && !strings.EqualFold(cand, "ViewExhibitReport.cfm") {
				fccID = SanitizeSchemaPlainField(cand, 64)
			}
		}
	}
	if fccID == "" {
		if m := wave3GTINRxFCCIDHeading.FindStringSubmatch(title); len(m) >= 2 {
			fccID = m[1]
		}
	}

	var paras []string
	var tableRows [][]string
	if doc != nil {
		for _, pNode := range doc.Select("main p, article p", 6) {
			pt := SanitizeSchemaPlainField(wave3GTINCleanText(pNode.Text()), 400)
			if len(pt) >= 12 {
				paras = append(paras, pt)
			}
		}
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				k := SanitizeSchemaPlainField(r[0], 90)
				v := SanitizeSchemaPlainField(r[1], 180)
				if k != "" && v != "" {
					tableRows = append(tableRows, []string{escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)})
				}
				if len(tableRows) >= 25 {
					break
				}
			}
		}
	}

	var exhibitRows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, m := range wave3GTINRxHref.FindAllStringSubmatch(rawHTML, 300) {
		if len(m) < 3 {
			continue
		}
		rawHref := strings.TrimSpace(m[1])
		label := SanitizeSchemaPlainField(wave3GTINStripTags(m[2]), 140)
		if !wave3GTINIsFCCExhibitLink(rawHref, label) {
			continue
		}
		abs := SanitizeSchemaHTTPSURL(rawHref, baseURL)
		if abs == "" {
			continue
		}
		if !seenLinks[abs] && len(links) < wave3GTINMaxLinks {
			seenLinks[abs] = true
			links = append(links, abs)
			exhibitRows = append(exhibitRows, []string{escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(label, "Exhibit")), abs})
		}
	}

	rec := map[string]any{"title": title}
	if fccID != "" {
		rec["fccId"] = fccID
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if fccID != "" {
		blocks = append(blocks, "- **FCC ID**: `"+sanitizeDeclInlineCodeVal(fccID)+"`")
	}
	desc := ""
	if len(paras) > 0 {
		desc = sliceRunesMax(paras[0], 260)
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else {
		desc = wave3GTINExtractMetaDesc(rawHTML)
		if desc != "" {
			blocks = append(blocks, escapeDeclMarkdownBlock(desc))
		}
	}
	if len(tableRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Parameter", "Value"}, tableRows))
	}
	if len(exhibitRows) > 0 {
		blocks = append(blocks, "## Exhibit & Test Report Links\n\n"+formatDeclarativeGFMTable([]string{"Document", "URL"}, exhibitRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Description:  desc,
		Markdown:     strings.Join(blocks, "\n\n"),
		Links:        links,
		ReplaceLinks: true,
		Records:      []map[string]any{rec},
	}
}

// ── #374 Prop 65 Warnings (`prop65_warnings_html`) ───────────────────────────────────────────────

func wave3GTINExtractProp65WarningsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := wave3GTINExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3GTINExtractMetaDesc(rawHTML)

	var tableHeaders []string
	var tableRows [][]string
	var dlRows [][]string
	var paras []string

	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			dlRows = append(dlRows, []string{SanitizeSchemaPlainField(k, 80), SanitizeSchemaPlainField(dl[k], 200)})
			if len(dlRows) >= 15 {
				break
			}
		}
		rawTable := doc.TableRows("table")
		for idx, r := range rawTable {
			if idx == 0 && len(r) >= 2 {
				for _, h := range r {
					tableHeaders = append(tableHeaders, wave3GTINFirstNonEmpty(SanitizeSchemaPlainField(h, 60), "Column"))
				}
				continue
			}
			if len(r) >= 2 {
				var cleanRow []string
				for _, c := range r {
					cleanRow = append(cleanRow, wave3GTINFirstNonEmpty(SanitizeSchemaPlainField(c, 160), "-"))
				}
				tableRows = append(tableRows, cleanRow)
				if len(tableRows) >= wave3GTINMaxRecords {
					break
				}
			}
		}
		for _, pNode := range doc.Select("main p, article p, .field--name-body p", 10) {
			pt := SanitizeSchemaPlainField(wave3GTINCleanText(pNode.Text()), 600)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}

	if len(tableRows) == 0 && len(dlRows) == 0 && len(paras) == 0 {
		return nil
	}

	fullText := strings.Join(paras, " ")
	cas := ""
	if m := wave3GTINRxCASNumber.FindStringSubmatch(fullText + " " + title); len(m) >= 2 {
		cas = m[1]
	}
	if cas == "" {
		for _, dr := range dlRows {
			if strings.Contains(strings.ToLower(dr[0]), "cas") {
				if m := wave3GTINRxCASNumber.FindStringSubmatch(dr[1]); len(m) >= 2 {
					cas = m[1]
					break
				}
			}
		}
	}

	var records []map[string]any
	if len(tableRows) > 0 && len(tableHeaders) >= 2 {
		for _, row := range tableRows {
			rec := map[string]any{}
			for ci, val := range row {
				if ci >= len(tableHeaders) {
					break
				}
				hk := strings.ToLower(tableHeaders[ci])
				switch {
				case strings.Contains(hk, "chemical"):
					rec["chemical"] = val
				case strings.Contains(hk, "cas"):
					rec["casNumber"] = val
				case strings.Contains(hk, "toxicity") || strings.Contains(hk, "endpoint"):
					rec["toxicity"] = val
				case strings.Contains(hk, "date"):
					rec["dateListed"] = val
				case strings.Contains(hk, "mechanism"):
					rec["listingMechanism"] = val
				}
			}
			if len(rec) > 0 {
				records = append(records, rec)
			}
		}
	} else {
		rec := map[string]any{"title": title}
		if cas != "" {
			rec["casNumber"] = cas
		}
		for _, dr := range dlRows {
			lk := strings.ToLower(dr[0])
			if strings.Contains(lk, "toxicity") {
				rec["toxicity"] = dr[1]
			} else if strings.Contains(lk, "date") {
				rec["dateListed"] = dr[1]
			}
		}
		records = append(records, rec)
	}

	var bullets []string
	if cas != "" {
		bullets = append(bullets, "- **CAS Number**: `"+cas+"`")
	}
	for _, dr := range dlRows {
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(dr[0]), escapeDeclMarkdownBrackets(dr[1])))
		if len(bullets) >= 8 {
			break
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(tableRows) > 0 && len(tableHeaders) >= 2 {
		escapedHeaders := make([]string, len(tableHeaders))
		for i, h := range tableHeaders {
			escapedHeaders[i] = escapeDeclMarkdownBrackets(h)
		}
		// Pad or trim rows to match header count
		normRows := make([][]string, 0, len(tableRows))
		for _, r := range tableRows {
			nr := make([]string, len(tableHeaders))
			for i := 0; i < len(tableHeaders); i++ {
				if i < len(r) {
					nr[i] = escapeDeclMarkdownBrackets(r[i])
				} else {
					nr[i] = "-"
				}
			}
			normRows = append(normRows, nr)
		}
		blocks = append(blocks, "## Proposition 65 Chemical Data\n\n"+formatDeclarativeGFMTable(escapedHeaders, normRows))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else if desc != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GTINFirstNonEmpty(desc, sliceRunesMax(fullText, 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
	}
}
