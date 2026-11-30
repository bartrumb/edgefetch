package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3PRIRMaxHTMLBytes = 2 * 1024 * 1024
	wave3PRIRMaxJSONBytes = 4 * 1024 * 1024
	wave3PRIRMaxTextBytes = 2 * 1024 * 1024
	wave3PRIRMaxRecords   = 30
)

var (
	wave3PRIRRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|listing\s+not\s+found|property\s+not\s+found|menu\s+not\s+found|press\s+release\s+not\s+found)(?:\b|$)`)
	wave3PRIRRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3PRIRRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3PRIRRxLoginTitle    = newLazyRegexp(`(?i)^(?:log\s*in|sign\s+in|login|authentication\s+required|sso\s+login|single\s+sign[- ]on|web\s+login|resident\s+portal\s+login)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave3PRIRRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3PRIRRxRent          = newLazyRegexp(`\$\s*([0-9][0-9,]*(?:\.[0-9]{2})?)(?:\s*(?:-|to|\x{2013})\s*\$?\s*([0-9][0-9,]*(?:\.[0-9]{2})?))?(?:\s*/\s*(?:mo|month))?`)
	wave3PRIRRxBeds          = newLazyRegexp(`(?i)\b(studio|\d+(?:\.\d+)?)\s*(?:bd|bed|beds|br|bedroom|bedrooms)\b`)
	wave3PRIRRxBaths         = newLazyRegexp(`(?i)\b(\d+(?:\.\d+)?)\s*(?:ba|bath|baths|bathroom|bathrooms)\b`)
	wave3PRIRRxSqft          = newLazyRegexp(`(?i)\b([0-9][0-9,]*(?:\s*-\s*[0-9][0-9,]*)?)\s*(?:sq\.?\s*ft\.?|sqft|sf)\b`)
	wave3PRIRRxBootstrap     = newLazyRegexp(`__BOOTSTRAP_STATE__\s*=`)
	wave3PRIRRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3PRIRRxApolloState   = newLazyRegexp(`__APOLLO_STATE__\s*=`)
	wave3PRIRRxQ4Date        = newLazyRegexp(`(\d{1,2}/\d{1,2}/\d{4}|\d{4}-\d{2}-\d{2}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+\d{1,2},\s+\d{4})`)
)

// registerBuiltinHTMLModesWave3PropRestIr registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3PropRestIr() {
	for _, mode := range []string{
		"appfolio_listings_html",
		"pm_listing_widgets_html",
		"multifamily_portals_html",
		"idx_broker_showcase_html",
		"popmenu_html",
		"bentobox_html",
		"square_toast_menu_html",
		"schema_menu_html",
		"q4_ir_html",
		"ir_portal_pack_html",
		"company_newsrooms_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3PropRestIRRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3PropRestIRHTMLMode reports whether mode is handled by Categories F/G/H HTML extractors (#251-#261).
func IsWave3PropRestIRHTMLMode(mode string) bool {
	switch mode {
	case "appfolio_listings_html",
		"pm_listing_widgets_html",
		"multifamily_portals_html",
		"idx_broker_showcase_html",
		"popmenu_html",
		"bentobox_html",
		"square_toast_menu_html",
		"schema_menu_html",
		"q4_ir_html",
		"ir_portal_pack_html",
		"company_newsrooms_html":
		return true
	default:
		return false
	}
}

// IsWave3PropRestIRJSONMode reports whether mode is handled by Categories F/G/H JSON formatters (#259).
func IsWave3PropRestIRJSONMode(mode string) bool {
	return mode == "q4_ir_json"
}

// IsWave3PropRestIRTextMode reports whether mode is handled by Categories F/G/H text/RSS XML formatters (#260-#261).
func IsWave3PropRestIRTextMode(mode string) bool {
	return mode == "ir_portal_rss_xml" || mode == "company_newsroom_rss_xml"
}

func wave3PRIRDefaultExtractorID(mode string) string {
	switch mode {
	case "appfolio_listings_html":
		return "appfolio-listings"
	case "pm_listing_widgets_html":
		return "pm-listing-widgets"
	case "multifamily_portals_html":
		return "multifamily-portals"
	case "idx_broker_showcase_html":
		return "idx-broker-showcase"
	case "popmenu_html":
		return "popmenu"
	case "bentobox_html":
		return "bentobox"
	case "square_toast_menu_html":
		return "square-toast-menu"
	case "schema_menu_html":
		return "schema-menu"
	case "q4_ir_html", "q4_ir_json":
		return "q4-ir"
	case "ir_portal_pack_html", "ir_portal_rss_xml":
		return "ir-portal-pack"
	case "company_newsrooms_html", "company_newsroom_rss_xml":
		return "company-newsrooms"
	default:
		return ""
	}
}

func wave3PRIRMatchesModePrefilter(mode, rawHTML, baseURL string) bool {
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "appfolio_listings_html":
		return containsAnyFoldASCIIExtract(probe256K, "js-listing-item", "listing-item__", "appfolio", "detail-box__value")
	case "pm_listing_widgets_html":
		return containsAnyFoldASCIIExtract(probe256K, "managebuilding.com", "rentals-filter", "resident/public/rentals", "propertyware", "rentmanager", "featured-listing", "pw-listing", "rm-unit")
	case "multifamily_portals_html":
		return containsAnyFoldASCIIExtract(probe256K, "floorplan", "lease-term-wrap", "rentcafe", "entrata", "realpage", "activebuilding", "jonah systems", "apartmentcomplex")
	case "idx_broker_showcase_html":
		return containsAnyFoldASCIIExtract(baseURL, "idxbroker", "showcaseidx") ||
			containsAnyFoldASCIIExtract(probe256K, "showcaseidx", "idxbroker", "idx-results", "idx-details", "idx-listing", "idx-main", `id="idx-`, `id='idx-`, "sidx-", "data-mls", ".idx-")
	case "popmenu_html":
		return containsAnyFoldASCIIExtract(probe256K, "popmenu", "pop-menu", "pm-menu", "__apollo_state__")
	case "bentobox_html":
		return containsAnyFoldASCIIExtract(probe256K, "getbento.com", "bentobox", "bento-analytics", "bento-menu", "menu-section__header")
	case "square_toast_menu_html":
		return containsAnyFoldASCIIExtract(baseURL, ".square.site", "order.toasttab.com") ||
			containsAnyFoldASCIIExtract(probe256K, "__bootstrap_state__", "square-online-featureflags", "toasttab", "toast-menu")
	case "schema_menu_html":
		if !hasJSONLDScriptToken(rawHTML) {
			return false
		}
		probe512K := rawHTML
		if len(probe512K) > 512*1024 {
			probe512K = probe512K[:512*1024]
		}
		return containsAnyFoldASCIIExtract(probe512K, `"menu"`, `"menusection"`, `"menuitem"`, `"hasmenu"`, `"hasmenusection"`, `"hasmenuitem"`)
	case "q4_ir_html":
		return containsAnyFoldASCIIExtract(probe256K, "q4cdn.com", "q4web.com", "pressrelease.svc", "event.svc", "q4-ir", "module-news", "module-event", "irw-")
	case "ir_portal_pack_html":
		return containsAnyFoldASCIIExtract(probe256K, "wd_newsfeed", "wd_item_", "wd_script_id", "equisolve", "irwebsites", "nir-widget", "ir-news")
	case "company_newsrooms_html":
		return containsAnyFoldASCIIExtract(baseURL, "cision.com", "prowly.com", "prezly.com") ||
			containsAnyFoldASCIIExtract(probe256K, "prowly", "pr-story", "prezly", "cision", "prnewswire")
	default:
		return true
	}
}

// Wave3PropRestIRRunHTML executes a Category F/G/H HTML extractor and returns DeclarativePostFetchResult.
func Wave3PropRestIRRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3PropRestIRHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3PRIRMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3PRIRMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3PRIRDefaultExtractorID(mode)
	}
	if !wave3PRIRMatchesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if wave3PRIRHasNegativeShell(rawHTML, baseURL) {
		return nil
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "appfolio_listings_html":
		res = wave3PRIRExtractAppFolioHTML(rawHTML, baseURL, extractorID)
	case "pm_listing_widgets_html":
		res = wave3PRIRExtractPMWidgetsHTML(rawHTML, baseURL, extractorID)
	case "multifamily_portals_html":
		res = wave3PRIRExtractMultifamilyHTML(rawHTML, baseURL, extractorID)
	case "idx_broker_showcase_html":
		res = wave3PRIRExtractIDXShowcaseHTML(rawHTML, baseURL, extractorID)
	case "popmenu_html":
		res = wave3PRIRExtractPopmenuHTML(rawHTML, baseURL, extractorID)
	case "bentobox_html":
		res = wave3PRIRExtractBentoBoxHTML(rawHTML, baseURL, extractorID)
	case "square_toast_menu_html":
		res = wave3PRIRExtractSquareToastMenuHTML(rawHTML, baseURL, extractorID)
	case "schema_menu_html":
		res = wave3PRIRExtractSchemaMenuHTML(rawHTML, baseURL, extractorID)
	case "q4_ir_html":
		res = wave3PRIRExtractQ4IRHTML(rawHTML, baseURL, extractorID)
	case "ir_portal_pack_html":
		res = wave3PRIRExtractIRPortalPackHTML(rawHTML, baseURL, extractorID)
	case "company_newsrooms_html":
		res = wave3PRIRExtractCompanyNewsroomsHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// RunWave3PropRestIRHTMLMode executes a Category F/G/H HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3PropRestIRHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3PropRestIRRunHTML(mode, rawHTML, baseURL, wave3PRIRDefaultExtractorID(mode))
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

// FormatWave3PropRestIRJSONDoc formats a Category H JSON twin payload (`q4_ir_json`) into DeclarativeFormattedDoc.
func FormatWave3PropRestIRJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3PropRestIRJSONMode(mode) || len(raw) == 0 || len(raw) > wave3PRIRMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}
	doc, handled := wave3PRIRFormatQ4IRJSON(parsed, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3PRIRFinalizeDoc(doc), true
}

// FormatWave3PropRestIRJSONMode formats a Category H JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3PropRestIRJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3PropRestIRJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3PropRestIRTextDoc formats Category H RSS/Atom XML feeds (`ir_portal_rss_xml`, `company_newsroom_rss_xml`) into DeclarativeFormattedDoc.
func FormatWave3PropRestIRTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3PropRestIRTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave3PRIRMaxTextBytes {
		return nil, false
	}
	source := wave3PRIRDefaultExtractorID(mode)
	doc, handled := wave3PRIRFormatRSSXML(rawBody, origURL, source)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3PRIRFinalizeDoc(doc), true
}

// FormatWave3PropRestIRTextMode formats Category H RSS/Atom XML feeds and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3PropRestIRTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3PropRestIRTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Shared Hygiene & Parsing Helpers ──────────────────────────────────────────────────────────────

func wave3PRIRIntPtr(v int) *int    { return &v }
func wave3PRIRBoolPtr(v bool) *bool { return &v }

func wave3PRIRFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3PRIRMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3PRIRIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3PRIRMaxRecords]
		doc.Returned = wave3PRIRIntPtr(len(doc.Records))
		doc.Truncated = wave3PRIRBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3PRIRFinalizeResult(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3PRIRMaxRecords {
		if res.Total == nil {
			res.Total = wave3PRIRIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3PRIRMaxRecords]
		res.Returned = wave3PRIRIntPtr(len(res.Records))
		res.Truncated = wave3PRIRBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3PRIRIsNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/page-not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") ||
		strings.Contains(uLower, "error=1") ||
		strings.Contains(uLower, "404.") {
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

func wave3PRIRContainsAny(lower string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func wave3PRIRHasNegativeShell(rawHTML, baseURL string) bool {
	if wave3PRIRIsNegativeURL(baseURL) {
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
	if strings.Contains(lower, "challenge-platform") && len(rawHTML) < 16384 && !hasRealBodyMarkers {
		return true
	}
	if wave3PRIRContainsAny(lower,
		"cf-browser-verification",
		"_cf_chl_opt",
		"cf_chl_opt",
		"cf-turnstile",
		"challenges.cloudflare.com/turnstile",
		"attention required! | cloudflare",
		"errors.edgesuite.net",
		"you don't have permission to access",
		"<title>access denied</title>",
		"<title>403 forbidden</title>",
		"<title>just a moment",
		"page not found | appfolio",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
	) {
		return true
	}
	if !hasJSONLDScriptToken(probe) &&
		wave3PRIRContainsAny(lower, "scheduled maintenance", "down for maintenance", "under maintenance", "temporarily unavailable", "503 service unavailable") &&
		len(rawHTML) < 48*1024 {
		return true
	}
	title := extractTitleLinearQuick(probe)
	if title != "" && (wave3PRIRRxNotFoundTitle.MatchString(title) || wave3PRIRRxMaintTitle.MatchString(title) || wave3PRIRRxErrorTitle.MatchString(title)) {
		return true
	}
	if title != "" && wave3PRIRRxLoginTitle.MatchString(title) && !hasJSONLDScriptToken(probe) && len(rawHTML) < 48*1024 {
		return true
	}
	if len(rawHTML) < 32*1024 && !hasJSONLDScriptToken(probe) &&
		wave3PRIRContainsAny(lower, `name="samlrequest"`, `name="samlresponse"`, `<input type="password"`, `type='password'`) {
		return true
	}
	if len(rawHTML) < 16384 &&
		wave3PRIRContainsAny(lower,
			`<div id="root"></div>`,
			`<div id="app"></div>`,
			`<div id="__next"></div>`,
			`<div id="__nuxt"></div>`,
			`<app-root></app-root>`,
			`<ui-view></ui-view>`,
		) &&
		!hasJSONLDScriptToken(probe) &&
		!strings.Contains(lower, "__bootstrap_state__") &&
		!strings.Contains(lower, "__next_data__") &&
		!strings.Contains(lower, "__nuxt_data__") &&
		!strings.Contains(lower, "__apollo_state__") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") {
		return true
	}
	return false
}

func wave3PRIRCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave3PRIRRxSpace.ReplaceAllString(s, " "))
}

func wave3PRIRFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3PRIRPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3PRIRProbeLower(rawHTML string, maxBytes int) string {
	if len(rawHTML) > maxBytes {
		rawHTML = rawHTML[:maxBytes]
	}
	return asciiLowerExtractString(rawHTML)
}

func wave3PRIRAddLink(links *[]string, seen map[string]bool, raw, baseURL string) string {
	safe := SanitizeSchemaHTTPSURL(raw, baseURL)
	if safe == "" {
		return ""
	}
	if !seen[safe] {
		seen[safe] = true
		*links = append(*links, safe)
	}
	return safe
}

func wave3PRIRPageMeta(doc *HTMLDoc) (title, siteName, desc string) {
	if doc == nil {
		return "", "", ""
	}
	title = SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("h1"),
		doc.Text("title"),
	), 260)
	siteName = SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 180)
	desc = SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 500)
	return title, siteName, desc
}

func wave3PRIRSchemaTypes(obj map[string]any) []string {
	return normalizeSchemaTypesSchemaGo(obj["@type"])
}

func wave3PRIRHasSchemaType(obj map[string]any, targets ...string) bool {
	allowed := make(map[string]bool, len(targets))
	for _, t := range targets {
		allowed[strings.ToLower(t)] = true
	}
	return findMatchingSchemaTypeSchemaGo(wave3PRIRSchemaTypes(obj), allowed) != ""
}

func wave3PRIRNodeAttr(n *HTMLNode, name string) string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.AttrOrEmpty(name))
}

func wave3PRIRExtractBalancedAfterRegex(rawHTML string, rx *lazyRegexp, maxBytes int) (map[string]any, bool) {
	loc := rx.FindStringIndex(rawHTML)
	if loc == nil {
		return nil, false
	}
	tail := rawHTML[loc[1]:]
	brace := strings.IndexByte(tail, '{')
	if brace < 0 || brace > 64 {
		return nil, false
	}
	rawJSON, _, okBal := ExtractBalancedJSONAt(tail, brace, maxBytes)
	if !okBal {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(rawJSON))
	if !ok {
		return nil, false
	}
	m, okM := parsed.(map[string]any)
	return m, okM
}

func wave3PRIRExtractNextData(rawHTML string) (map[string]any, bool) {
	m := wave3PRIRRxNextData.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return nil, false
	}
	body := strings.TrimSpace(m[1])
	if body == "" || body[0] != '{' {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(body))
	if !ok {
		return nil, false
	}
	obj, okObj := parsed.(map[string]any)
	return obj, okObj
}

func wave3PRIRParsePriceSpec(text string) string {
	if m := wave3PRIRRxRent.FindStringSubmatch(text); len(m) >= 2 {
		if m[2] != "" {
			return "$" + m[1] + " - $" + m[2]
		}
		return "$" + m[1]
	}
	return ""
}

func wave3PRIRParsePropertySpecs(text string) (rent, beds, baths, sqft string) {
	rent = wave3PRIRParsePriceSpec(text)
	if m := wave3PRIRRxBeds.FindStringSubmatch(text); len(m) >= 2 {
		beds = m[1]
	}
	if m := wave3PRIRRxBaths.FindStringSubmatch(text); len(m) >= 2 {
		baths = m[1]
	}
	if m := wave3PRIRRxSqft.FindStringSubmatch(text); len(m) >= 2 {
		sqft = m[1]
	}
	return
}

// ── #251 appfolio-listings ────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractAppFolioHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"js-listing-item",
		"listing-item__",
		"images.cdn.appfolio.com",
		"appfolio.com/listings",
		"detail-box__value",
	) || (strings.Contains(lower, "appfolio") && wave3PRIRContainsAny(lower, "/listings/detail/", "rental listings", "listing-item"))
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "AppFolio Rental Listings"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var itemLines []string

	cards := doc.Select(`.listing-item, .js-listing-item`, 60)
	for _, card := range cards {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		cardText := wave3PRIRCleanText(card.Text())
		if cardText == "" {
			continue
		}
		title := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			card.Text(`.listing-item__title`),
			card.Text(`.js-listing-address`),
			card.Text(`h2, h3`),
		), 200)
		detailHref := ""
		if a := card.First(`a[href*="/listings/detail/"], a.js-link-to-detail, .listing-item__title a`); a != nil {
			detailHref = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
			if title == "" {
				title = SanitizeSchemaPlainField(a.Text(), 200)
			}
		}
		rent, beds, baths, sqft := wave3PRIRParsePropertySpecs(cardText)
		if title == "" {
			title = SanitizeSchemaPlainField(cardText, 120)
		}
		if title == "" {
			continue
		}
		rec := map[string]any{
			"title":  title,
			"source": "appfolio",
		}
		if rent != "" {
			rec["rent"] = rent
		}
		if beds != "" {
			rec["beds"] = beds
		}
		if baths != "" {
			rec["baths"] = baths
		}
		if sqft != "" {
			rec["sqft"] = sqft
		}
		if detailHref != "" {
			rec["url"] = detailHref
		}
		records = append(records, rec)

		var parts []string
		if detailHref != "" {
			parts = append(parts, fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), detailHref))
		} else {
			parts = append(parts, "### "+escapeDeclMarkdownBrackets(title))
		}
		var meta []string
		if rent != "" {
			meta = append(meta, "Rent: "+rent)
		}
		if beds != "" {
			meta = append(meta, "Beds: "+beds)
		}
		if baths != "" {
			meta = append(meta, "Baths: "+baths)
		}
		if sqft != "" {
			meta = append(meta, "Sq Ft: "+sqft)
		}
		if len(meta) > 0 {
			parts = append(parts, "- "+strings.Join(meta, " | "))
		}
		itemLines = append(itemLines, strings.Join(parts, "\n"))
	}

	// Single-listing detail page fallback (`/listings/detail/<uuid>`)
	if len(records) == 0 && wave3PRIRContainsAny(lower, "listing-detail", "detail-box__value", "/listings/detail/") {
		bodyText := wave3PRIRCleanText(doc.Text(`main, .listing-detail, body`))
		rent, beds, baths, sqft := wave3PRIRParsePropertySpecs(bodyText)
		addr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			doc.Text(`.listing-detail__title, h1`),
			pageTitle,
		), 200)
		if addr != "" && (rent != "" || beds != "" || baths != "" || sqft != "") {
			rec := map[string]any{"title": addr, "source": "appfolio"}
			if rent != "" {
				rec["rent"] = rent
			}
			if beds != "" {
				rec["beds"] = beds
			}
			if baths != "" {
				rec["baths"] = baths
			}
			if sqft != "" {
				rec["sqft"] = sqft
			}
			if safeURL := wave3PRIRAddLink(&links, seenLinks, baseURL, baseURL); safeURL != "" {
				rec["url"] = safeURL
			}
			records = append(records, rec)
			itemLines = append(itemLines, fmt.Sprintf("- **Address**: %s\n- **Rent**: %s | **Beds**: %s | **Baths**: %s | **Sq Ft**: %s",
				escapeDeclMarkdownBlock(addr), wave3PRIRFirstNonEmpty(rent, "-"), wave3PRIRFirstNonEmpty(beds, "-"), wave3PRIRFirstNonEmpty(baths, "-"), wave3PRIRFirstNonEmpty(sqft, "-")))
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Property Manager**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Rental Listings\n\n"+strings.Join(itemLines, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #252 pm-listing-widgets ───────────────────────────────────────────────────────────────────────

func wave3PRIRExtractPMWidgetsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"managebuilding.com",
		"rentals-filter",
		"resident/public/rentals",
		"propertyware",
		"rentmanager",
		"featured-listing",
		"pw-listing",
		"rm-unit",
	)
	if !hasMarker {
		return nil
	}

	baseLower := strings.ToLower(baseURL)
	platform := "Property Management Portal"
	switch {
	case strings.Contains(lower, "managebuilding") || strings.Contains(baseLower, "managebuilding") || strings.Contains(lower, "rentals-filter") || strings.Contains(lower, "resident/public/rentals"):
		platform = "Buildium"
	case strings.Contains(lower, "propertyware") || strings.Contains(baseLower, "propertyware") || strings.Contains(lower, "pw-listing"):
		platform = "Propertyware"
	case strings.Contains(lower, "rentmanager") || strings.Contains(baseLower, "rentmanager") || strings.Contains(lower, "rm-unit"):
		platform = "RentManager"
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = platform + " Rental Listings"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	cards := doc.Select(`.featured-listing, .rentals-list-item, .rental-card, .pw-listing, .property-card, .rm-unit, .unit-listing, tr.rental-row, a[href*="/Resident/public/rentals/"]`, 60)
	seenTitle := map[string]bool{}
	for _, card := range cards {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		cardText := wave3PRIRCleanText(card.Text())
		if cardText == "" {
			continue
		}
		href := ""
		if strings.EqualFold(card.Tag(), "a") {
			href = wave3PRIRNodeAttr(card, "href")
		} else if a := card.First(`a[href*="/Resident/public/rentals/"], a[href]`); a != nil {
			href = wave3PRIRNodeAttr(a, "href")
		}
		safeURL := wave3PRIRAddLink(&links, seenLinks, href, baseURL)

		title := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			card.Text(`.featured-listing__title, .listing-title, h2, h3, .property-address`),
			card.AttrOrEmpty("title"),
		), 200)
		rent, beds, baths, sqft := wave3PRIRParsePropertySpecs(cardText)
		if title == "" {
			title = SanitizeSchemaPlainField(cardText, 120)
		}
		if title == "" || (rent == "" && beds == "" && baths == "" && safeURL == "") {
			continue
		}
		key := title + "|" + safeURL
		if seenTitle[key] {
			continue
		}
		seenTitle[key] = true

		rec := map[string]any{
			"title":    title,
			"platform": platform,
		}
		if rent != "" {
			rec["rent"] = rent
		}
		if beds != "" {
			rec["beds"] = beds
		}
		if baths != "" {
			rec["baths"] = baths
		}
		if sqft != "" {
			rec["sqft"] = sqft
		}
		if safeURL != "" {
			rec["url"] = safeURL
		}
		records = append(records, rec)

		header := "### " + escapeDeclMarkdownBrackets(title)
		if safeURL != "" {
			header = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), safeURL)
		}
		var meta []string
		if rent != "" {
			meta = append(meta, "Rent: "+rent)
		}
		if beds != "" {
			meta = append(meta, "Beds: "+beds)
		}
		if baths != "" {
			meta = append(meta, "Baths: "+baths)
		}
		if sqft != "" {
			meta = append(meta, "Sq Ft: "+sqft)
		}
		if len(meta) > 0 {
			blocks = append(blocks, header+"\n- "+strings.Join(meta, " | "))
		} else {
			blocks = append(blocks, header)
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	metaLine := "- **Platform**: " + platform
	if siteName != "" {
		metaLine += " | **Manager**: " + escapeDeclMarkdownBlock(siteName)
	}
	md = append(md, metaLine)
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Available Rentals\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #253 multifamily-portals ──────────────────────────────────────────────────────────────────────

func wave3PRIRExtractMultifamilyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if strings.Contains(strings.ToLower(baseURL), ".ashx") {
		return nil
	}
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"floorplan-details",
		"lease-term-wrap",
		"rentcafe",
		"entrata",
		"realpage",
		"activebuilding",
		"jonah systems",
		"apartmentcomplex",
	) || (strings.Contains(lower, "floorplan") && wave3PRIRContainsAny(lower, "bed", "bath", "sq ft", "sqft", "$"))
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Multifamily Floor Plans & Availability"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Parse JSON-LD ApartmentComplex / Apartment / FloorPlan if present
	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !wave3PRIRHasSchemaType(obj, "ApartmentComplex", "Apartment", "FloorPlan", "Residence") {
				continue
			}
			name := wave3PRIRPlain(obj["name"], 200)
			if name == "" {
				continue
			}
			rec := map[string]any{"name": name, "source": "schema-multifamily"}
			if beds := wave3PRIRPlain(obj["numberOfBedrooms"], 32); beds != "" {
				rec["beds"] = beds
			}
			if baths := wave3PRIRPlain(obj["numberOfBathroomsTotal"], 32); baths != "" {
				rec["baths"] = baths
			}
			if u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL); u != "" {
				rec["url"] = u
			}
			records = append(records, rec)
			blocks = append(blocks, "### "+escapeDeclMarkdownBrackets(name))
		}
	}

	fpNodes := doc.Select(`.floorplan-details__toggle, .floorplan-card, .fp-card, .fp-row, [class*="floorplan-item"], .unit-card, .lease-term-wrap__item`, 60)
	seenFP := map[string]bool{}
	for _, node := range fpNodes {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		txt := wave3PRIRCleanText(node.Text())
		if txt == "" {
			continue
		}
		name := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			node.Text(`.floorplan-name, .fp-name, h2, h3, h4, .title`),
			node.AttrOrEmpty("data-floorplan-name"),
		), 180)
		rent, beds, baths, sqft := wave3PRIRParsePropertySpecs(txt)
		if name == "" {
			name = SanitizeSchemaPlainField(txt, 100)
		}
		if name == "" || seenFP[name] || (rent == "" && beds == "" && baths == "" && sqft == "") {
			continue
		}
		seenFP[name] = true
		var href string
		if a := node.First(`a[href]`); a != nil {
			href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
		}
		rec := map[string]any{"name": name, "source": "multifamily-dom"}
		if rent != "" {
			rec["rent"] = rent
		}
		if beds != "" {
			rec["beds"] = beds
		}
		if baths != "" {
			rec["baths"] = baths
		}
		if sqft != "" {
			rec["sqft"] = sqft
		}
		if href != "" {
			rec["url"] = href
		}
		records = append(records, rec)

		var meta []string
		if rent != "" {
			meta = append(meta, "Rent: "+rent)
		}
		if beds != "" {
			meta = append(meta, "Beds: "+beds)
		}
		if baths != "" {
			meta = append(meta, "Baths: "+baths)
		}
		if sqft != "" {
			meta = append(meta, "Sq Ft: "+sqft)
		}
		blocks = append(blocks, "### "+escapeDeclMarkdownBrackets(name)+"\n- "+strings.Join(meta, " | "))
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Community**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Floor Plans & Pricing\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #254 idx-broker-showcase ──────────────────────────────────────────────────────────────────────

func wave3PRIRExtractIDXShowcaseHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hostLower := ""
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		hostLower = strings.ToLower(u.Hostname())
	}
	hasIDXHost := strings.Contains(hostLower, "idxbroker") || strings.Contains(hostLower, "showcaseidx")
	hasMarker := hasIDXHost || wave3PRIRContainsAny(lower,
		"showcaseidx",
		"idxbroker",
		"idx-results",
		"idx-details",
		"idx-listing",
		"idx-main",
		`id="idx-`,
		`id='idx-`,
		"sidx-",
		"data-mls",
		".idx-",
	)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "IDX Real Estate Listings"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string
	var agentBullets []string

	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if wave3PRIRHasSchemaType(obj, "RealEstateAgent", "Organization") {
				name := wave3PRIRPlain(obj["name"], 180)
				tel := wave3PRIRPlain(obj["telephone"], 60)
				if name != "" {
					agentBullets = append(agentBullets, "- **Brokerage / Agent**: "+escapeDeclMarkdownBlock(name))
				}
				if tel != "" {
					agentBullets = append(agentBullets, "- **Phone**: "+escapeDeclMarkdownBlock(tel))
				}
				if u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL); u != "" && len(records) == 0 {
					records = append(records, map[string]any{"name": wave3PRIRFirstNonEmpty(name, pageTitle), "telephone": tel, "url": u, "kind": "brokerage"})
				}
			}
			if wave3PRIRHasSchemaType(obj, "RealEstateListing", "SingleFamilyResidence", "Product") && len(records) < wave3PRIRMaxRecords {
				name := wave3PRIRPlain(obj["name"], 200)
				price := ""
				if offers, ok := obj["offers"].(map[string]any); ok {
					price = wave3PRIRPlain(offers["price"], 40)
				}
				u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
				if name != "" {
					rec := map[string]any{"title": name, "kind": "listing"}
					if price != "" {
						rec["price"] = price
					}
					if u != "" {
						rec["url"] = u
					}
					records = append(records, rec)
					line := "### " + escapeDeclMarkdownBrackets(name)
					if u != "" {
						line = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(name), u)
					}
					if price != "" {
						line += "\n- Price: $" + price
					}
					blocks = append(blocks, line)
				}
			}
		}
	}

	cards := doc.Select(`.IDX-resultsCell, .idx-listing, .sidx-listing, .sidx-card, .property-listing, [data-mls]`, 60)
	for _, card := range cards {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		txt := wave3PRIRCleanText(card.Text())
		if txt == "" {
			continue
		}
		addr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			card.Text(`.IDX-resultsAddress, .idx-address, .sidx-address, h2, h3`),
			card.AttrOrEmpty("data-address"),
		), 200)
		price, beds, baths, sqft := wave3PRIRParsePropertySpecs(txt)
		mls := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(card.AttrOrEmpty("data-mls"), card.Text(`.IDX-resultsMLS, .mls-number`)), 64)
		var href string
		if a := card.First(`a[href]`); a != nil {
			href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
		}
		if addr == "" {
			addr = SanitizeSchemaPlainField(txt, 120)
		}
		if addr == "" || (price == "" && beds == "" && mls == "" && href == "") {
			continue
		}
		rec := map[string]any{"title": addr, "kind": "listing"}
		if price != "" {
			rec["price"] = price
		}
		if beds != "" {
			rec["beds"] = beds
		}
		if baths != "" {
			rec["baths"] = baths
		}
		if sqft != "" {
			rec["sqft"] = sqft
		}
		if mls != "" {
			rec["mls"] = mls
		}
		if href != "" {
			rec["url"] = href
		}
		records = append(records, rec)

		hdr := "### " + escapeDeclMarkdownBrackets(addr)
		if href != "" {
			hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(addr), href)
		}
		var meta []string
		if price != "" {
			meta = append(meta, "Price: "+price)
		}
		if beds != "" {
			meta = append(meta, "Beds: "+beds)
		}
		if baths != "" {
			meta = append(meta, "Baths: "+baths)
		}
		if sqft != "" {
			meta = append(meta, "Sq Ft: "+sqft)
		}
		if mls != "" {
			meta = append(meta, "MLS: "+mls)
		}
		if len(meta) > 0 {
			blocks = append(blocks, hdr+"\n- "+strings.Join(meta, " | "))
		} else {
			blocks = append(blocks, hdr)
		}
	}

	if len(records) == 0 && len(agentBullets) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Site**: "+escapeDeclMarkdownBlock(siteName))
	}
	if len(agentBullets) > 0 {
		md = append(md, strings.Join(agentBullets, "\n"))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	if len(blocks) > 0 {
		md = append(md, "## Property Listings\n\n"+strings.Join(blocks, "\n\n"))
	}

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #255 popmenu ──────────────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractPopmenuHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower, "popmenu", "pop-menu", "pm-menu") ||
		(strings.Contains(lower, "__apollo_state__") && wave3PRIRContainsAny(lower, "menuitem", "menusection"))
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Popmenu Restaurant Menu"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Apollo State extraction if present
	if apollo, ok := wave3PRIRExtractBalancedAfterRegex(rawHTML, wave3PRIRRxApolloState, 512_000); ok {
		for k, v := range apollo {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			m, okM := v.(map[string]any)
			if !okM {
				continue
			}
			if !strings.Contains(strings.ToLower(k), "menuitem") && !strings.EqualFold(jsonScalarToString(m["__typename"]), "MenuItem") {
				continue
			}
			name := wave3PRIRPlain(m["name"], 180)
			if name == "" {
				continue
			}
			price := wave3PRIRPlain(m["price"], 40)
			desc := wave3PRIRPlain(m["description"], 300)
			rec := map[string]any{"name": name, "source": "popmenu-apollo"}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			blocks = append(blocks, line)
		}
	}

	// Popmenu DOM items
	if len(records) == 0 {
		items := doc.Select(`.pm-menu-item, .menu-item, [data-menu-item], [class*="MenuItem"]`, 60)
		for _, item := range items {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.item-title, .menu-item-title, h3, h4, .name`),
				item.AttrOrEmpty("data-item-name"),
			), 180)
			if name == "" {
				continue
			}
			price := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.item-price, .menu-item-price, .price`),
				wave3PRIRParsePriceSpec(item.Text()),
			), 40)
			desc := SanitizeSchemaPlainField(item.Text(`.item-description, .menu-item-description, p`), 300)
			rec := map[string]any{"name": name, "source": "popmenu-dom"}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			blocks = append(blocks, line)
		}
	}

	// JSON-LD Menu / Restaurant fallback on Popmenu pages
	if len(records) == 0 && hasJSONLDScriptToken(rawHTML) {
		wave3PRIRCollectMenuJSONLD(rawHTML, baseURL, &records, &links, seenLinks, &blocks)
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Menu\n\n"+strings.Join(blocks, "\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #256 bentobox ─────────────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractBentoBoxHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"getbento.com",
		"bentobox",
		"bento-analytics",
		"bento-menu",
	) || (strings.Contains(lower, "menu-section__header") && strings.Contains(lower, "menu-item__heading"))
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "BentoBox Restaurant Menu"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var sectionBlocks []string

	sections := doc.Select(`.menu-section`, 30)
	for _, sec := range sections {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		secName := SanitizeSchemaPlainField(sec.Text(`.menu-section__header, h2, h3`), 160)
		var itemLines []string
		for _, item := range sec.Select(`.menu-item`, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(item.Text(`.menu-item__heading--name, .menu-item__heading, h3, h4`), 180)
			if name == "" {
				continue
			}
			desc := SanitizeSchemaPlainField(item.Text(`.menu-item__details--description, .menu-description`), 300)
			price := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.menu-item__details--price`),
				wave3PRIRParsePriceSpec(item.Text()),
			), 40)
			rec := map[string]any{"name": name, "source": "bentobox"}
			if secName != "" {
				rec["section"] = secName
			}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			itemLines = append(itemLines, line)
		}
		if len(itemLines) > 0 {
			if secName != "" {
				sectionBlocks = append(sectionBlocks, "### "+escapeDeclMarkdownBlock(secName)+"\n"+strings.Join(itemLines, "\n"))
			} else {
				sectionBlocks = append(sectionBlocks, strings.Join(itemLines, "\n"))
			}
		}
	}

	// Orphan .menu-item fallback (without .menu-section wrapper)
	if len(records) == 0 {
		var itemLines []string
		for _, item := range doc.Select(`.menu-item`, 60) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(item.Text(`.menu-item__heading--name, .menu-item__heading`), 180)
			if name == "" {
				continue
			}
			desc := SanitizeSchemaPlainField(item.Text(`.menu-item__details--description`), 300)
			price := SanitizeSchemaPlainField(item.Text(`.menu-item__details--price`), 40)
			rec := map[string]any{"name": name, "source": "bentobox"}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			itemLines = append(itemLines, line)
		}
		if len(itemLines) > 0 {
			sectionBlocks = append(sectionBlocks, strings.Join(itemLines, "\n"))
		}
	}

	// JSON-LD FoodEstablishment / Restaurant fallback when on getbento.com marketing or restaurant homepage
	var venueBullets []string
	if len(records) == 0 && hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 32) {
			if wave3PRIRHasSchemaType(obj, "FoodEstablishment", "Restaurant", "Organization") {
				vName := wave3PRIRPlain(obj["name"], 180)
				vType := wave3PRIRFirstNonEmpty(wave3PRIRSchemaTypes(obj)...)
				if vName != "" {
					venueBullets = append(venueBullets, "- **Venue**: "+escapeDeclMarkdownBlock(vName))
					if u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL); u != "" {
						records = append(records, map[string]any{"name": vName, "type": vType, "url": u, "source": "bentobox"})
					} else {
						records = append(records, map[string]any{"name": vName, "type": vType, "source": "bentobox"})
					}
				}
			}
		}
	}

	// BentoBox platform homepage / content fallback (e.g. getbento.com)
	if len(records) == 0 && strings.Contains(lower, "getbento.com") {
		mainText := wave3PRIRCleanText(doc.Text(`main, h1, h2`))
		if len(mainText) >= 40 {
			records = append(records, map[string]any{"name": pageTitle, "source": "bentobox"})
			sectionBlocks = append(sectionBlocks, SanitizeSchemaPlainField(mainText, 800))
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant / Site**: "+escapeDeclMarkdownBlock(siteName))
	}
	if len(venueBullets) > 0 {
		md = append(md, strings.Join(venueBullets, "\n"))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	if len(sectionBlocks) > 0 {
		md = append(md, "## Menu & Details\n\n"+strings.Join(sectionBlocks, "\n\n"))
	}

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #257 square-toast-menu ────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractSquareToastMenuHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	baseLower := strings.ToLower(baseURL)

	isSquareRestaurant := (strings.Contains(rawHTML, "__BOOTSTRAP_STATE__") || strings.Contains(lower, "square-online-featureflags") || strings.Contains(baseLower, ".square.site")) &&
		(strings.Contains(rawHTML, `"selectedVertical":"restaurant"`) ||
			strings.Contains(rawHTML, `"selectedVertical": "restaurant"`) ||
			strings.Contains(rawHTML, `"quick-serve-restaurant"`) ||
			strings.Contains(rawHTML, "/shop/online-menu/") ||
			strings.Contains(baseLower, "/shop/online-menu/") ||
			strings.Contains(rawHTML, `"Online Menu"`))

	isToastMenu := (strings.Contains(baseLower, "order.toasttab.com") || strings.Contains(lower, "toasttab") || strings.Contains(lower, "toast-menu")) &&
		wave3PRIRContainsAny(lower, "menuitem", "menu-item", "menugroup", "menu-group", "ld+json", "__next_data__", `data-testid="menu`)

	if !isSquareRestaurant && !isToastMenu {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var bullets []string
	var sections []string

	if isSquareRestaurant {
		if boot, ok := wave3PRIRExtractBalancedAfterRegex(rawHTML, wave3PRIRRxBootstrap, 512_000); ok {
			if merchantID := wave3PRIRPlain(boot["squareMerchantId"], 120); merchantID != "" {
				bullets = append(bullets, "- **Square Merchant ID**: `"+merchantID+"`")
			}
			if vert := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(boot["verticalV4"]), jsonScalarToString(boot["selectedVertical"])), 80); vert != "" {
				bullets = append(bullets, "- **Vertical**: `"+vert+"`")
			}
			if storeInfo, okSI := boot["storeInfo"].(map[string]any); okSI {
				if sn := wave3PRIRPlain(storeInfo["name"], 180); sn != "" && siteName == "" {
					siteName = sn
				}
				if cur := wave3PRIRPlain(storeInfo["currency"], 16); cur != "" {
					bullets = append(bullets, "- **Currency**: `"+cur+"`")
				}
				if sm := wave3PRIRPlain(storeInfo["store_mode"], 64); sm != "" {
					bullets = append(bullets, "- **Order Mode**: "+escapeDeclMarkdownBlock(sm))
				}
			}
			if cl, okCL := boot["commerceLinks"].(map[string]any); okCL {
				if cats, okCats := cl["categories"].(map[string]any); okCats {
					var catLines []string
					for _, rawCat := range cats {
						if len(records) >= wave3PRIRMaxRecords {
							break
						}
						cm, okCM := rawCat.(map[string]any)
						if !okCM {
							continue
						}
						cn := wave3PRIRPlain(cm["name"], 160)
						cu := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(cm["site_link"]), baseURL)
						if cn == "" {
							continue
						}
						rec := map[string]any{"name": cn, "platform": "square-online-restaurant", "kind": "menu-category"}
						if cu != "" {
							rec["url"] = cu
							catLines = append(catLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(cn), cu))
						} else {
							catLines = append(catLines, "- "+escapeDeclMarkdownBlock(cn))
						}
						records = append(records, rec)
					}
					if len(catLines) > 0 {
						sections = append(sections, "## Menu Categories\n\n"+strings.Join(catLines, "\n"))
					}
				}
			}
		}
	}

	// Toast / Square DOM menu items & JSON-LD Menu/Product fallback
	if hasJSONLDScriptToken(rawHTML) {
		var ldBlocks []string
		wave3PRIRCollectMenuJSONLD(rawHTML, baseURL, &records, &links, seenLinks, &ldBlocks)
		if len(ldBlocks) > 0 {
			sections = append(sections, "## Menu Items\n\n"+strings.Join(ldBlocks, "\n"))
		}
	}

	if isToastMenu {
		var toastLines []string
		for _, item := range doc.Select(`[data-testid*="menu-item"], .menu-item, .item-card, [class*="menuItem"]`, 60) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			name := SanitizeSchemaPlainField(item.Text(`h3, h4, .item-name, [data-testid*="item-name"]`), 180)
			if name == "" {
				continue
			}
			price := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.price, [data-testid*="price"]`),
				wave3PRIRParsePriceSpec(item.Text()),
			), 40)
			desc := SanitizeSchemaPlainField(item.Text(`.description, p`), 300)
			rec := map[string]any{"name": name, "platform": "toast", "kind": "menu-item"}
			if price != "" {
				rec["price"] = price
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if price != "" {
				line += " (" + price + ")"
			}
			if desc != "" {
				line += " — " + escapeDeclMarkdownBlock(desc)
			}
			toastLines = append(toastLines, line)
		}
		if len(toastLines) > 0 {
			sections = append(sections, "## Toast Online Menu\n\n"+strings.Join(toastLines, "\n"))
		}
	}

	if len(records) == 0 {
		return nil
	}
	if pageTitle == "" {
		pageTitle = wave3PRIRFirstNonEmpty(siteName, "Restaurant Online Menu")
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant**: "+escapeDeclMarkdownBlock(siteName))
	}
	if len(bullets) > 0 {
		md = append(md, strings.Join(bullets, "\n"))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, sections...)

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #258 schema-menu ──────────────────────────────────────────────────────────────────────────────

func wave3PRIRCollectMenuJSONLD(rawHTML, baseURL string, records *[]map[string]any, links *[]string, seenLinks map[string]bool, lines *[]string) bool {
	foundMenu := false
	objs := ExtractJSONLDObjects(rawHTML, 80)

	var visitMenuSection func(sec map[string]any, menuName string)
	var visitMenu func(menu map[string]any)

	addMenuItem := func(item map[string]any, sectionName string) {
		if len(*records) >= wave3PRIRMaxRecords {
			return
		}
		name := wave3PRIRPlain(item["name"], 180)
		if name == "" {
			return
		}
		desc := wave3PRIRPlain(item["description"], 300)
		price := ""
		currency := ""
		if offers, ok := item["offers"].(map[string]any); ok {
			price = wave3PRIRPlain(offers["price"], 40)
			currency = wave3PRIRPlain(offers["priceCurrency"], 16)
		}
		diet := wave3PRIRPlain(item["suitableForDiet"], 80)
		u := wave3PRIRAddLink(links, seenLinks, jsonScalarToString(item["url"]), baseURL)

		rec := map[string]any{"name": name, "kind": "MenuItem"}
		if sectionName != "" {
			rec["section"] = sectionName
		}
		if price != "" {
			rec["price"] = price
		}
		if currency != "" {
			rec["priceCurrency"] = currency
		}
		if desc != "" {
			rec["description"] = desc
		}
		if diet != "" {
			rec["diet"] = diet
		}
		if u != "" {
			rec["url"] = u
		}
		*records = append(*records, rec)

		line := "- **" + escapeDeclMarkdownBlock(name) + "**"
		if price != "" {
			if currency != "" {
				line += " (" + currency + " " + price + ")"
			} else {
				line += " ($" + price + ")"
			}
		}
		if desc != "" {
			line += " — " + escapeDeclMarkdownBlock(desc)
		}
		*lines = append(*lines, line)
	}

	visitMenuSection = func(sec map[string]any, menuName string) {
		foundMenu = true
		secName := wave3PRIRPlain(sec["name"], 160)
		secURL := wave3PRIRAddLink(links, seenLinks, jsonScalarToString(sec["url"]), baseURL)
		itemCount := 0
		if rawItems, ok := sec["hasMenuItem"]; ok {
			for _, it := range wave3PRIRAsSlice(rawItems) {
				if im, okIM := it.(map[string]any); okIM {
					addMenuItem(im, secName)
					itemCount++
				}
			}
		}
		if itemCount == 0 && secName != "" && len(*records) < wave3PRIRMaxRecords {
			rec := map[string]any{"name": secName, "kind": "MenuSection"}
			if menuName != "" {
				rec["menu"] = menuName
			}
			if secURL != "" {
				rec["url"] = secURL
			}
			*records = append(*records, rec)
			if secURL != "" {
				*lines = append(*lines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(secName), secURL))
			} else {
				*lines = append(*lines, "- "+escapeDeclMarkdownBlock(secName))
			}
		}
		if rawSubSecs, ok := sec["hasMenuSection"]; ok {
			for _, sub := range wave3PRIRAsSlice(rawSubSecs) {
				if sm, okSM := sub.(map[string]any); okSM {
					visitMenuSection(sm, menuName)
				}
			}
		}
	}

	visitMenu = func(menu map[string]any) {
		foundMenu = true
		menuName := wave3PRIRPlain(menu["name"], 160)
		if rawSecs, ok := menu["hasMenuSection"]; ok {
			for _, s := range wave3PRIRAsSlice(rawSecs) {
				if sm, okSM := s.(map[string]any); okSM {
					visitMenuSection(sm, menuName)
				}
			}
		}
		if rawItems, ok := menu["hasMenuItem"]; ok {
			for _, it := range wave3PRIRAsSlice(rawItems) {
				if im, okIM := it.(map[string]any); okIM {
					addMenuItem(im, menuName)
				}
			}
		}
		if len(*records) == 0 && menuName != "" {
			rec := map[string]any{"name": menuName, "kind": "Menu"}
			if u := wave3PRIRAddLink(links, seenLinks, jsonScalarToString(menu["url"]), baseURL); u != "" {
				rec["url"] = u
			}
			*records = append(*records, rec)
			*lines = append(*lines, "- "+escapeDeclMarkdownBlock(menuName))
		}
	}

	for _, obj := range objs {
		if wave3PRIRHasSchemaType(obj, "Menu") {
			visitMenu(obj)
		} else if wave3PRIRHasSchemaType(obj, "MenuSection") {
			visitMenuSection(obj, "")
		} else if wave3PRIRHasSchemaType(obj, "MenuItem") {
			foundMenu = true
			addMenuItem(obj, "")
		} else if hm, ok := obj["hasMenu"]; ok && hm != nil {
			for _, entry := range wave3PRIRAsSlice(hm) {
				if mm, okMM := entry.(map[string]any); okMM {
					visitMenu(mm)
				}
			}
		}
	}
	return foundMenu && len(*records) > 0
}

func wave3PRIRAsSlice(v any) []any {
	if v == nil {
		return nil
	}
	if s, ok := v.([]any); ok {
		return s
	}
	return []any{v}
}

func wave3PRIRExtractSchemaMenuHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	lower := wave3PRIRProbeLower(rawHTML, 512*1024)
	if !wave3PRIRContainsAny(lower, `"menu"`, `"menusection"`, `"menuitem"`, `"hasmenu"`, `"hasmenusection"`, `"hasmenuitem"`) {
		return nil
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var lines []string
	if !wave3PRIRCollectMenuJSONLD(rawHTML, baseURL, &records, &links, seenLinks, &lines) {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Restaurant Menu"
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Restaurant**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Menu\n\n"+strings.Join(lines, "\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #259 q4-ir ────────────────────────────────────────────────────────────────────────────────────

func wave3PRIRFormatQ4IRJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	root, ok := parsed.(map[string]any)
	if !ok || root == nil {
		return nil, false
	}

	var items []any
	modeKind := ""
	if arr, okA := root["GetPressReleaseListResult"].([]any); okA {
		items = arr
		modeKind = "press-releases"
	} else if arr, okA := root["GetNewsReleaseListResult"].([]any); okA {
		items = arr
		modeKind = "press-releases"
	} else if arr, okA := root["GetEventListResult"].([]any); okA {
		items = arr
		modeKind = "events"
	} else if det, okD := root["GetPressReleaseDetailResult"].(map[string]any); okD {
		items = []any{det}
		modeKind = "press-release-detail"
	} else if det, okD := root["GetEventDetailResult"].(map[string]any); okD {
		items = []any{det}
		modeKind = "event-detail"
	}

	if len(items) == 0 {
		return nil, false
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	for _, rawItem := range items {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		m, okM := rawItem.(map[string]any)
		if !okM {
			continue
		}
		title := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(m["Headline"]), jsonScalarToString(m["Title"])), 240)
		if title == "" {
			continue
		}
		dateStr := wave3PRIRPlain(wave3PRIRFirstNonEmpty(
			jsonScalarToString(m["PressReleaseDate"]),
			jsonScalarToString(m["StartDate"]),
			jsonScalarToString(m["Date"]),
		), 64)
		detailURL := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(m["LinkToDetailPage"]), origURL)
		webcastURL := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(m["WebcastLink"]), origURL)
		summary := wave3PRIRPlain(wave3PRIRFirstNonEmpty(
			wave3PRIRCleanText(jsonScalarToString(m["ShortBody"])),
			wave3PRIRCleanText(jsonScalarToString(m["Body"])),
		), 360)

		rec := map[string]any{
			"title":  title,
			"kind":   modeKind,
			"source": "q4-ir",
		}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if detailURL != "" {
			rec["url"] = detailURL
		}
		if webcastURL != "" {
			rec["webcastUrl"] = webcastURL
		}
		if summary != "" {
			rec["summary"] = summary
		}
		records = append(records, rec)

		hdr := "### " + escapeDeclMarkdownBrackets(title)
		if detailURL != "" {
			hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), detailURL)
		}
		var meta []string
		if dateStr != "" {
			meta = append(meta, "Date: "+dateStr)
		}
		if webcastURL != "" {
			meta = append(meta, "[Webcast]("+webcastURL+")")
		}
		var part []string
		part = append(part, hdr)
		if len(meta) > 0 {
			part = append(part, "- "+strings.Join(meta, " | "))
		}
		if summary != "" {
			part = append(part, escapeDeclMarkdownBlock(summary))
		}
		blocks = append(blocks, strings.Join(part, "\n"))
	}

	if len(records) == 0 {
		return nil, false
	}

	docTitle := "Investor Relations Press Releases"
	if modeKind == "events" || modeKind == "event-detail" {
		docTitle = "Investor Relations Events"
	}
	if u, err := url.Parse(origURL); err == nil && u.Hostname() != "" {
		docTitle = u.Hostname() + " — " + docTitle
	}
	md := "# " + escapeDeclMarkdownBlock(docTitle) + "\n\n" + strings.Join(blocks, "\n\n")
	return &DeclarativeFormattedDoc{
		Title:    docTitle,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func wave3PRIRExtractQ4IRHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"q4cdn.com",
		"q4web.com",
		"pressrelease.svc",
		"event.svc",
		"q4-ir",
		"module-news",
		"module-event",
		"irw-",
	)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Investor Relations"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !wave3PRIRHasSchemaType(obj, "NewsArticle", "Article", "Event", "Report") {
				continue
			}
			title := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["headline"]), jsonScalarToString(obj["name"])), 240)
			if title == "" {
				continue
			}
			dateStr := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["datePublished"]), jsonScalarToString(obj["startDate"])), 64)
			u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
			rec := map[string]any{"title": title, "source": "q4-ir"}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			if u != "" {
				rec["url"] = u
			}
			records = append(records, rec)
			hdr := "### " + escapeDeclMarkdownBrackets(title)
			if u != "" {
				hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), u)
			}
			if dateStr != "" {
				hdr += "\n- Date: " + dateStr
			}
			blocks = append(blocks, hdr)
		}
	}

	if len(records) == 0 {
		for _, item := range doc.Select(`.module_item, .module-news_item, .module-event_item, .irw-news-item, article`, 60) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			title := SanitizeSchemaPlainField(item.Text(`.module_headline, .module-news_title, .module-event_title, h2, h3, a`), 240)
			if title == "" {
				continue
			}
			dateStr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
				item.Text(`.module_date-text, .module-news_date, time`),
				wave3PRIRRxQ4Date.FindString(item.Text()),
			), 64)
			href := ""
			if a := item.First(`a[href]`); a != nil {
				href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
			}
			rec := map[string]any{"title": title, "source": "q4-ir"}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			if href != "" {
				rec["url"] = href
			}
			records = append(records, rec)
			hdr := "### " + escapeDeclMarkdownBrackets(title)
			if href != "" {
				hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), href)
			}
			if dateStr != "" {
				hdr += "\n- Date: " + dateStr
			}
			blocks = append(blocks, hdr)
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Company**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Investor Releases & Events\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #260 ir-portal-pack & #261 company-newsrooms Shared RSS Formatter ─────────────────────────────

func wave3PRIRFormatRSSXML(rawBody, origURL, source string) (*DeclarativeFormattedDoc, bool) {
	lowerHead := asciiLowerExtractString(rawBody[:minInt(len(rawBody), 1200)])
	if !strings.Contains(lowerHead, "<rss") && !strings.Contains(lowerHead, "<feed") && !strings.Contains(lowerHead, "<rdf:rdf") {
		return nil, false
	}
	feedDoc, feedLinks := FormatFeedXMLToMarkdown(rawBody, origURL)
	if feedDoc == nil || strings.TrimSpace(feedDoc.Markdown) == "" {
		return nil, false
	}

	var records []map[string]any
	lowerXML := asciiLowerExtractString(rawBody)
	openTag, closeTag := "<item", "</item>"
	if !strings.Contains(lowerXML, "<item") && strings.Contains(lowerXML, "<entry") {
		openTag, closeTag = "<entry", "</entry>"
	}
	pos := 0
	for len(records) < wave3PRIRMaxRecords {
		rel := strings.Index(lowerXML[pos:], openTag)
		if rel < 0 {
			break
		}
		start := pos + rel
		gt := strings.IndexByte(lowerXML[start:], '>')
		if gt < 0 {
			break
		}
		bodyStart := start + gt + 1
		endRel := strings.Index(lowerXML[bodyStart:], closeTag)
		if endRel < 0 {
			break
		}
		block := rawBody[bodyStart : bodyStart+endRel]
		pos = bodyStart + endRel + len(closeTag)

		itTitle := SanitizeSchemaPlainField(wave3PRIRCleanText(matchFirstXMLTagFmtGo(block, []string{"title"})), 240)
		itLink := SanitizeSchemaHTTPSURL(matchFirstXMLTagFmtGo(block, []string{"link", "guid"}), origURL)
		itDate := SanitizeSchemaPlainField(matchFirstXMLTagFmtGo(block, []string{"pubDate", "published", "updated", "dc:date"}), 64)
		itDesc := SanitizeSchemaPlainField(wave3PRIRCleanText(matchFirstXMLTagFmtGo(block, []string{"description", "summary"})), 300)
		if itTitle == "" {
			continue
		}
		rec := map[string]any{"title": itTitle, "source": source}
		if itLink != "" {
			rec["url"] = itLink
		}
		if itDate != "" {
			rec["publishedAt"] = itDate
		}
		if itDesc != "" {
			rec["description"] = itDesc
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil, false
	}

	title := feedDoc.Title
	if title == "" {
		title = "Press Releases Feed"
	}
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: feedDoc.Description,
		Markdown:    feedDoc.Markdown,
		Links:       feedLinks,
		Records:     records,
	}, true
}

// ── #260 ir-portal-pack ───────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractIRPortalPackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hasMarker := wave3PRIRContainsAny(lower,
		"wd_newsfeed",
		"wd_item_",
		"wd_script_id",
		"equisolve",
		"irwebsites",
		"nir-widget",
		"ir-news",
	)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Investor Relations Portal"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Discover RSS feed links
	for _, linkEl := range doc.Select(`link[type="application/rss+xml"], link[type="application/atom+xml"]`, 10) {
		wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(linkEl, "href"), baseURL)
	}

	// Notified / Intrado (`wd_item`), Nasdaq IR (`nir-news`), Equisolve release rows
	for _, item := range doc.Select(`.wd_item, .wd_newsfeed_releases .wd_item, .nir-widget--news .nir-widget--list .nir-widget--item, .press-release-item, article`, 60) {
		if len(records) >= wave3PRIRMaxRecords {
			break
		}
		title := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			item.Text(`.wd_title, .nir-widget--news--headline, h2, h3`),
			item.Text(`a`),
		), 240)
		if title == "" {
			continue
		}
		dateStr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
			item.Text(`.wd_date, .nir-widget--news--date-time, time`),
			wave3PRIRRxQ4Date.FindString(item.Text()),
		), 64)
		summary := SanitizeSchemaPlainField(item.Text(`.wd_subtitle, .wd_summary, p`), 300)
		href := ""
		if a := item.First(`.wd_title a, a[href]`); a != nil {
			href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
		}
		rec := map[string]any{"title": title, "source": "ir-portal-pack"}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if href != "" {
			rec["url"] = href
		}
		if summary != "" {
			rec["summary"] = summary
		}
		records = append(records, rec)

		hdr := "### " + escapeDeclMarkdownBrackets(title)
		if href != "" {
			hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), href)
		}
		if dateStr != "" {
			hdr += "\n- Date: " + dateStr
		}
		if summary != "" {
			hdr += "\n" + escapeDeclMarkdownBlock(summary)
		}
		blocks = append(blocks, hdr)
	}

	// JSON-LD Corporation / NewsArticle fallback (e.g. Equisolve IR homepages)
	if len(records) == 0 && hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 32) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !wave3PRIRHasSchemaType(obj, "Corporation", "Organization", "NewsArticle", "WebSite") {
				continue
			}
			name := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["headline"]), jsonScalarToString(obj["name"])), 240)
			if name == "" {
				continue
			}
			u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
			ticker := wave3PRIRPlain(obj["tickerSymbol"], 32)
			rec := map[string]any{"name": name, "source": "ir-portal-pack"}
			if ticker != "" {
				rec["ticker"] = ticker
			}
			if u != "" {
				rec["url"] = u
			}
			records = append(records, rec)
			line := "- **" + escapeDeclMarkdownBlock(name) + "**"
			if ticker != "" {
				line += " (`" + ticker + "`)"
			}
			if u != "" {
				line += " — " + u
			}
			blocks = append(blocks, line)
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Company**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Investor News & Releases\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}

// ── #261 company-newsrooms ────────────────────────────────────────────────────────────────────────

func wave3PRIRExtractCompanyNewsroomsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := wave3PRIRProbeLower(rawHTML, 256*1024)
	hostLower := ""
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		hostLower = strings.ToLower(u.Hostname())
	}
	hasMarker := strings.Contains(hostLower, "cision.com") ||
		strings.Contains(hostLower, "prowly.com") ||
		strings.Contains(hostLower, "prezly.com") ||
		wave3PRIRContainsAny(lower,
			"prowly",
			"pr-story",
			"prezly",
			"theme-assets.prezly.com",
			"news.cision.com",
			"multimedia.cision.com",
			"cision.com",
			"cision-",
			"cision_",
			"cisionweb",
			"prnewswire",
			"powered by cision",
		)
	if !hasMarker {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	pageTitle, siteName, pageDesc := wave3PRIRPageMeta(doc)
	if pageTitle == "" {
		pageTitle = "Company Newsroom"
	}

	var records []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	var blocks []string

	// Discover RSS/Atom feed links
	for _, linkEl := range doc.Select(`link[type="application/rss+xml"], link[type="application/atom+xml"]`, 10) {
		wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(linkEl, "href"), baseURL)
	}

	// JSON-LD NewsArticle / Article
	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			if len(records) >= wave3PRIRMaxRecords {
				break
			}
			if !wave3PRIRHasSchemaType(obj, "NewsArticle", "Article", "BlogPosting") {
				continue
			}
			title := wave3PRIRPlain(wave3PRIRFirstNonEmpty(jsonScalarToString(obj["headline"]), jsonScalarToString(obj["name"])), 240)
			if title == "" {
				continue
			}
			dateStr := wave3PRIRPlain(obj["datePublished"], 64)
			desc := wave3PRIRPlain(obj["description"], 300)
			u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(obj["url"]), baseURL)
			rec := map[string]any{"title": title, "source": "company-newsrooms"}
			if dateStr != "" {
				rec["publishedAt"] = dateStr
			}
			if u != "" {
				rec["url"] = u
			}
			if desc != "" {
				rec["description"] = desc
			}
			records = append(records, rec)
			hdr := "### " + escapeDeclMarkdownBrackets(title)
			if u != "" {
				hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), u)
			}
			if dateStr != "" {
				hdr += "\n- Published: " + dateStr
			}
			if desc != "" {
				hdr += "\n" + escapeDeclMarkdownBlock(desc)
			}
			blocks = append(blocks, hdr)
		}
	}

	// Prowly (.pr-story), Prezly (story-card), Cision (.release-item / .container-card / .card-information / article)
	if len(records) == 0 {
		extractCardItems := func(selector string) {
			for _, item := range doc.Select(selector, 60) {
				if len(records) >= wave3PRIRMaxRecords {
					break
				}
				title := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
					item.Text(`.pr-story-title, .pr-story__header, .card-information h2, .card-information h3, .card-information h4, .card-information h5, .card-information .title, .card-information .headline, h2, h3, h4, h5`),
					item.Text(`.card-information a, a`),
				), 240)
				if title == "" {
					continue
				}
				dateStr := SanitizeSchemaPlainField(wave3PRIRFirstNonEmpty(
					item.Text(`time, .date, .published-at, .card-information time, .card-information .date`),
					wave3PRIRRxQ4Date.FindString(item.Text()),
				), 64)
				summary := SanitizeSchemaPlainField(item.Text(`p, .summary, .pr-story-lead, .pr-story__lead, .card-information p`), 300)
				href := ""
				if a := item.First(`a[href]`); a != nil {
					href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(a, "href"), baseURL)
				} else if item.Tag() == "a" {
					href = wave3PRIRAddLink(&links, seenLinks, wave3PRIRNodeAttr(item, "href"), baseURL)
				}
				rec := map[string]any{"title": title, "source": "company-newsrooms"}
				if dateStr != "" {
					rec["publishedAt"] = dateStr
				}
				if href != "" {
					rec["url"] = href
				}
				if summary != "" {
					rec["description"] = summary
				}
				records = append(records, rec)
				hdr := "### " + escapeDeclMarkdownBrackets(title)
				if href != "" {
					hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), href)
				}
				if dateStr != "" {
					hdr += "\n- Published: " + dateStr
				}
				if summary != "" {
					hdr += "\n" + escapeDeclMarkdownBlock(summary)
				}
				blocks = append(blocks, hdr)
			}
		}
		extractCardItems(`.pr-story, .story-card, [class*="StoryCard"], .release-item, .cision-article, .container-card, article`)
		if len(records) == 0 {
			extractCardItems(`.card-information`)
		}
	}

	// Prezly Next.js __NEXT_DATA__ stories fallback
	if len(records) == 0 && strings.Contains(rawHTML, "__NEXT_DATA__") {
		if nd, ok := wave3PRIRExtractNextData(rawHTML); ok {
			if props, okP := nd["props"].(map[string]any); okP {
				if pageProps, okPP := props["pageProps"].(map[string]any); okPP {
					if stories, okS := pageProps["stories"].([]any); okS {
						for _, st := range stories {
							if len(records) >= wave3PRIRMaxRecords {
								break
							}
							sm, okSM := st.(map[string]any)
							if !okSM {
								continue
							}
							title := wave3PRIRPlain(sm["title"], 240)
							if title == "" {
								continue
							}
							dateStr := wave3PRIRPlain(sm["published_at"], 64)
							sub := wave3PRIRPlain(sm["subtitle"], 300)
							u := wave3PRIRAddLink(&links, seenLinks, jsonScalarToString(sm["url"]), baseURL)
							rec := map[string]any{"title": title, "source": "company-newsrooms"}
							if dateStr != "" {
								rec["publishedAt"] = dateStr
							}
							if u != "" {
								rec["url"] = u
							}
							if sub != "" {
								rec["description"] = sub
							}
							records = append(records, rec)
							hdr := "### " + escapeDeclMarkdownBrackets(title)
							if u != "" {
								hdr = fmt.Sprintf("### [%s](%s)", escapeDeclMarkdownBrackets(title), u)
							}
							blocks = append(blocks, hdr)
						}
					}
				}
			}
		}
	}

	if len(records) == 0 {
		return nil
	}
	var md []string
	md = append(md, "# "+escapeDeclMarkdownBlock(pageTitle))
	if siteName != "" {
		md = append(md, "- **Newsroom**: "+escapeDeclMarkdownBlock(siteName))
	}
	if pageDesc != "" {
		md = append(md, escapeDeclMarkdownBlock(pageDesc))
	}
	md = append(md, "## Stories & Press Releases\n\n"+strings.Join(blocks, "\n\n"))

	return wave3PRIRFinalizeResult(&DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: pageDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     records,
	})
}
