package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3StoreMaxHTMLBytes = 2 * 1024 * 1024
	wave3StoreMaxJSONBytes = 4 * 1024 * 1024
	wave3StoreMaxRecords   = 30
)

var (
	wave3StoreRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|tracking\s+not\s+found|shipment\s+not\s+found|article\s+not\s+found|product\s+not\s+found)(?:\b|$)`)
	wave3StoreRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3StoreRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3StoreRxGenericHead   = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|menu|navigation|route\s+tracking)$`)
	wave3StoreRxCurrency3     = newLazyRegexp(`^[A-Z]{3}$`)
	wave3StoreRxISODate       = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave3StoreRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3StoreRxKlaviyoCID    = newLazyRegexp(`(?i)(?:static\.klaviyo\.com/onsite/js/(?:([A-Za-z0-9]{4,16})/klaviyo\.js|klaviyo\.js\?company_id=([A-Za-z0-9]{4,16}))|[?&]company_id=([A-Za-z0-9]{4,16})|_learnq\.push\(\s*\[\s*['"]account['"]\s*,\s*['"]([A-Za-z0-9]{4,16})['"])`)
	wave3StoreRxKlaviyoFormID = newLazyRegexp(`(?i)(?:data-klaviyo-form-id\s*=\s*["']([A-Za-z0-9]{4,16})["']|klaviyo-form-([A-Za-z0-9]{4,16}))`)
	wave3StoreRxAttentiveTag  = newLazyRegexp(`(?i)https?://cdn\.attn\.tv/([a-z0-9_-]{2,64})/dtag\.js`)
	wave3StoreRxSellingSize   = newLazyRegexp(`(?i)selling_plans_size\s*[:=]\s*["']?(\d+)["']?`)
	wave3StoreRxRechargeShop  = newLazyRegexp(`(?i)rechargecdn\.com/[^\s"'<>]*[?&]shop=([a-z0-9.-]+)`)
	wave3StoreRxProductJSONLD = newLazyRegexp(`(?i)"@type"\s*:\s*(?:"(?:https?://schema\.org/)?(?:Product|ProductGroup|Article|NewsArticle|BlogPosting|Recipe|Event|Course|JobPosting)"|\[[^\]]{0,240}"(?:https?://schema\.org/)?(?:Product|ProductGroup|Article|NewsArticle|BlogPosting|Recipe|Event|Course|JobPosting)")`)
	wave3StoreRxOGTypeProduct = newLazyRegexp(`(?is)<meta\b[^>]*(?:property\s*=\s*["']og:type["'][^>]*content\s*=\s*["']product["']|content\s*=\s*["']product["'][^>]*property\s*=\s*["']og:type["'])`)
	wave3StoreRxHydratedTrack = newLazyRegexp(`(?i)(?:"trackingNumber"|"tracking_number"|"checkpoints"|"trackingStatus"|"deliveryStatus"|"orderNumber"|"order_number"|"courierSlug"|"slug"\s*:\s*"(?:ups|usps|fedex|dhl|ontrac|lasership|dpd|royal-mail))`)
)

// registerBuiltinHTMLModesWave3StoreAddons registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3StoreAddons() {
	for _, mode := range []string{
		"shopify_hydrogen_html",
		"recharge_bold_subscriptions_html",
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
		"klaviyo_attentive_forms_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3StoreAddonsRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3StoreAddonsHTMLMode reports whether mode is handled by Category I Store Add-Ons HTML extractors (#263-#270).
func IsWave3StoreAddonsHTMLMode(mode string) bool {
	switch mode {
	case "shopify_hydrogen_html",
		"recharge_bold_subscriptions_html",
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
		"klaviyo_attentive_forms_html":
		return true
	default:
		return false
	}
}

// IsWave3StoreAddonsJSONMode reports whether mode is handled by Category I Store Add-Ons JSON formatters (#265, #266).
func IsWave3StoreAddonsJSONMode(mode string) bool {
	switch mode {
	case "shopify_filter_apps_json",
		"rebuy_searchanise_json":
		return true
	default:
		return false
	}
}

func wave3StoreDefaultExtractorID(mode string) string {
	switch mode {
	case "shopify_hydrogen_html":
		return "shopify-hydrogen"
	case "recharge_bold_subscriptions_html":
		return "recharge-bold-subscriptions"
	case "shopify_filter_apps_html", "shopify_filter_apps_json":
		return "shopify-filter-apps"
	case "rebuy_searchanise_html", "rebuy_searchanise_json":
		return "rebuy-searchanise"
	case "aftership_tracking_html":
		return "aftership-tracking-page"
	case "branded_tracking_pack_html":
		return "branded-tracking-pack"
	case "gorgias_reamaze_html":
		return "gorgias-reamaze"
	case "klaviyo_attentive_forms_html":
		return "klaviyo-attentive-forms"
	default:
		return ""
	}
}

func wave3StoreMatchesModePrefilter(mode, rawHTML string) bool {
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "shopify_hydrogen_html":
		return containsAnyFoldASCIIExtract(probe256K, "__remixcontext")
	case "recharge_bold_subscriptions_html":
		return containsAnyFoldASCIIExtract(rawHTML,
			"rechargecdn.com", "rechargepayments.com", "rc-widget", "rc-selling-plans",
			"variant-purchase-selector", "selling_plans_size", "selling_plan_groups",
			"boldapps.net", "bold-subscriptions", "bold_subscriptions", "bold-ro__", "bsub-widget",
		)
	case "aftership_tracking_html":
		if containsAnyFoldASCIIExtract(probe256K, "aftership") {
			return true
		}
		return containsAnyFoldASCIIExtract(rawHTML, "__next_data__") && containsAnyFoldASCIIExtract(probe256K, "tracking", "checkpoint")
	case "branded_tracking_pack_html":
		return containsAnyFoldASCIIExtract(probe256K, "narvar", "parcelpanel", "routeapp.io", "tracking.route.com", "route tracking", "malomo", "wonderment")
	case "gorgias_reamaze_html":
		return containsAnyFoldASCIIExtract(rawHTML, "gorgias.help", "gorgias-help", "reamaze.com") || containsAnyFoldASCIIExtract(probe256K, "reamaze")
	case "klaviyo_attentive_forms_html":
		return containsAnyFoldASCIIExtract(rawHTML, "static.klaviyo.com", "klaviyo.js", "klaviyo-form", "_learnq", "cdn.attn.tv", "attn.tv")
	default:
		return true
	}
}

// Wave3StoreAddonsRunHTML executes a Category I Store Add-Ons HTML extractor (#263-#270).
// Companion-only modes (#265, #266) always return nil so they never preempt shopify_html.
func Wave3StoreAddonsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	switch mode {
	case "shopify_filter_apps_html", "rebuy_searchanise_html":
		// Companion-only page-key modes return nil in HTML extraction so they never preempt
		// shopify_html in alphabetical reg.universal order or block Tier 1A/1B auto-twins.
		return nil
	}
	if !IsWave3StoreAddonsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3StoreMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3StoreMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if !wave3StoreMatchesModePrefilter(mode, rawHTML) {
		return nil
	}
	if wave3StoreHasNegativeShell(rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3StoreDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "shopify_hydrogen_html":
		res = wave3StoreExtractHydrogenHTML(rawHTML, baseURL, extractorID)
	case "recharge_bold_subscriptions_html":
		res = wave3StoreExtractRechargeBoldHTML(rawHTML, baseURL, extractorID)
	case "aftership_tracking_html":
		res = wave3StoreExtractAfterShipHTML(rawHTML, baseURL, extractorID)
	case "branded_tracking_pack_html":
		res = wave3StoreExtractBrandedTrackingHTML(rawHTML, baseURL, extractorID)
	case "gorgias_reamaze_html":
		res = wave3StoreExtractGorgiasReamazeHTML(rawHTML, baseURL, extractorID)
	case "klaviyo_attentive_forms_html":
		res = wave3StoreExtractKlaviyoAttentiveHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// RunWave3StoreAddonsHTMLMode executes a Category I HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3StoreAddonsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3StoreAddonsRunHTML(mode, rawHTML, baseURL, wave3StoreDefaultExtractorID(mode))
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

// FormatWave3StoreAddonsJSONDoc formats a Category I Store Add-Ons JSON payload into DeclarativeFormattedDoc.
func FormatWave3StoreAddonsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3StoreAddonsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3StoreMaxJSONBytes {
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
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "shopify_filter_apps_json":
		doc, handled = wave3StoreFormatFilterAppsJSON(parsed, origURL)
	case "rebuy_searchanise_json":
		doc, handled = wave3StoreFormatRebuySearchaniseJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3StoreFinalizeDoc(doc), true
}

// FormatWave3StoreAddonsJSONMode formats a Category I JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3StoreAddonsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3StoreAddonsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Shared Hygiene & Validation Helpers ─────────────────────────────────────────────────────────

func wave3StoreIntPtr(v int) *int    { return &v }
func wave3StoreBoolPtr(v bool) *bool { return &v }

func wave3StoreFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3StoreMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3StoreIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3StoreMaxRecords]
		doc.Returned = wave3StoreIntPtr(len(doc.Records))
		doc.Truncated = wave3StoreBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3StoreCleanText(s string) string {
	if s == "" {
		return ""
	}
	s = stdhtml.UnescapeString(s)
	s = stripTagsInlineLinear(s)
	s = wave3StoreRxSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func wave3StorePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(v, maxLen)
}

func wave3StoreFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave3StoreLowerProbe(rawHTML string, maxBytes int) string {
	return strings.ToLower(truncateUTF8SafeFullDocGo(rawHTML, maxBytes))
}

func wave3StoreCollectWindows(rawHTML string, anchors []string, back, fwd, maxHits int) string {
	if rawHTML == "" || len(anchors) == 0 || maxHits <= 0 {
		return ""
	}
	var sb strings.Builder
	hits := 0
	for _, anchor := range anchors {
		pos := 0
		for pos < len(rawHTML) && hits < maxHits {
			rel := indexFoldASCIIExtract(rawHTML[pos:], anchor)
			if rel < 0 {
				break
			}
			hit := pos + rel
			start := hit - back
			if start < 0 {
				start = 0
			}
			end := hit + fwd
			if end > len(rawHTML) {
				end = len(rawHTML)
			}
			sb.WriteString(rawHTML[start:end])
			sb.WriteByte('\n')
			hits++
			pos = hit + len(anchor)
		}
		if hits >= maxHits {
			break
		}
	}
	return sb.String()
}

func wave3StoreValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if wave3StoreRxCurrency3.MatchString(c) {
		return c
	}
	return ""
}

func wave3StoreValidatePrice(v any) (string, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return "", false
		}
		return strconv.FormatFloat(f, 'f', 2, 64), true
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 {
			return "", false
		}
		return strconv.FormatFloat(t, 'f', 2, 64), true
	case int:
		if t < 0 {
			return "", false
		}
		return strconv.Itoa(t) + ".00", true
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return "", false
		}
		clean := strings.TrimSpace(strings.TrimLeft(s, "$€£¥"))
		clean = strings.ReplaceAll(clean, ",", "")
		f, err := strconv.ParseFloat(clean, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return "", false
		}
		return strconv.FormatFloat(f, 'f', 2, 64), true
	default:
		return "", false
	}
}

func wave3StoreValidateISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if m := wave3StoreRxISODate.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	return ""
}

func wave3StoreResolveURL(rawRef, baseURL string) string {
	ref := strings.TrimSpace(stdhtml.UnescapeString(rawRef))
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(strings.ToLower(ref), "javascript:") || strings.HasPrefix(strings.ToLower(ref), "mailto:") {
		return ""
	}
	if strings.HasPrefix(ref, "//") {
		ref = "https:" + ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if !u.IsAbs() && baseURL != "" {
		if bu, bErr := url.Parse(baseURL); bErr == nil {
			u = bu.ResolveReference(u)
		}
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return u.String()
}

func wave3StoreHTMLToMD(frag, baseURL string) (string, []string) {
	trimmed := strings.TrimSpace(frag)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "<") {
		return SanitizeSchemaPlainField(trimmed, 8000), nil
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           true,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return ext.Markdown, ext.Links
}

func wave3StoreIsNegativeURL(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "error", "404", "403", "500", "502", "503", "not-found", "page-not-found", "maintenance", "unavailable", "cdn-cgi":
			return true
		}
	}
	return strings.Contains(p, "/cdn-cgi/challenge")
}

func wave3StoreHasNegativeShell(rawHTML, baseURL string) bool {
	if wave3StoreIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 64*1024 {
		probe = probe[:64*1024]
	}
	low := strings.ToLower(probe)

	// Cloudflare / WAF / anti-bot challenges (must reject honestly without bypass)
	if strings.Contains(low, "cf-mitigated") ||
		strings.Contains(low, "cf-turnstile") ||
		strings.Contains(low, "cdn-cgi/challenge-platform") ||
		strings.Contains(low, "checking your browser before accessing") ||
		strings.Contains(low, "enable javascript and cookies to continue") ||
		strings.Contains(low, "attention required! | cloudflare") ||
		strings.Contains(low, "ddos-guard") ||
		strings.Contains(low, "px-captcha") {
		return true
	}

	doc := ParseHTMLDoc(probe, 64*1024)
	title := strings.TrimSpace(doc.Text("title"))
	h1 := strings.TrimSpace(doc.Text("h1"))
	if wave3StoreRxNotFoundTitle.MatchString(title) || wave3StoreRxMaintTitle.MatchString(title) || wave3StoreRxErrorTitle.MatchString(title) {
		return true
	}
	if wave3StoreRxNotFoundTitle.MatchString(h1) || wave3StoreRxMaintTitle.MatchString(h1) || wave3StoreRxErrorTitle.MatchString(h1) {
		return true
	}
	if strings.Contains(low, "scheduled maintenance") || strings.Contains(low, "down for maintenance") || strings.Contains(low, "temporarily unavailable") {
		if len(wave3StoreCleanText(doc.Text("body"))) < 800 {
			return true
		}
	}

	// Empty SPA/CSR shell check (when no hydration payloads with data exist)
	bodyText := wave3StoreCleanText(doc.Text("body"))
	if len(bodyText) < 120 &&
		!strings.Contains(low, "__next_data__") &&
		!strings.Contains(low, "__remixcontext") &&
		!strings.Contains(low, "selling_plan") &&
		!strings.Contains(low, "ld+json") &&
		!strings.Contains(low, "klaviyo") &&
		!strings.Contains(low, "attn.tv") {
		if strings.Contains(low, `id="root"`) || strings.Contains(low, `id='root'`) ||
			strings.Contains(low, `id="app"`) || strings.Contains(low, `id='app'`) ||
			strings.Contains(low, `id="__next"`) || strings.Contains(low, `id="__nuxt"`) ||
			wave3StoreRxGenericHead.MatchString(title) {
			return true
		}
	}
	return false
}

func wave3StoreExtractScriptJSONByID(rawHTML, scriptID string) (any, bool) {
	marker := fmt.Sprintf(`id="%s"`, scriptID)
	idx := indexFoldASCIIExtract(rawHTML, strings.ToLower(marker))
	if idx < 0 {
		markerSQ := fmt.Sprintf(`id='%s'`, scriptID)
		idx = indexFoldASCIIExtract(rawHTML, strings.ToLower(markerSQ))
	}
	if idx < 0 {
		return nil, false
	}
	gt := strings.IndexByte(rawHTML[idx:], '>')
	if gt < 0 {
		return nil, false
	}
	start := idx + gt + 1
	endRel := indexFoldASCIIExtract(rawHTML[start:], "</script>")
	if endRel < 0 || endRel > 1024*1024 {
		return nil, false
	}
	rawJSON := strings.TrimSpace(rawHTML[start : start+endRel])
	if rawJSON == "" || (rawJSON[0] != '{' && rawJSON[0] != '[') {
		return nil, false
	}
	return decodeJSONWithNumbers([]byte(rawJSON))
}

func wave3StoreAppendLink(links *[]string, seen map[string]bool, rawURL string) {
	if rawURL == "" || seen[rawURL] || len(*links) >= 40 {
		return
	}
	seen[rawURL] = true
	*links = append(*links, rawURL)
}

func wave3StoreAsMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func wave3StoreAsSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func wave3StoreIsJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if errVal, ok := obj["error"]; ok && errVal != nil && errVal != false && errVal != "" {
		return true
	}
	if st := strings.ToLower(wave3StorePlain(obj["status"], 40)); st == "error" || st == "fail" || st == "failed" || st == "forbidden" || st == "unauthorized" {
		return true
	}
	if code, ok := obj["statusCode"]; ok {
		if f, okF := jsonValueToFloat(code); okF && f >= 400 {
			return true
		}
	}
	if code, ok := obj["status_code"]; ok {
		if f, okF := jsonValueToFloat(code); okF && f >= 400 {
			return true
		}
	}
	return false
}

// ── #262: Shopify Storefront GraphQL JSON Formatter ─────────────────────────────────────────────

func wave3StoreExtractGraphQLNodes(conn map[string]any) []map[string]any {
	if conn == nil {
		return nil
	}
	var out []map[string]any
	if edges := wave3StoreAsSlice(conn["edges"]); len(edges) > 0 {
		for _, e := range edges {
			if em := wave3StoreAsMap(e); em != nil {
				if node := wave3StoreAsMap(em["node"]); node != nil {
					out = append(out, node)
				}
			}
		}
		return out
	}
	if nodes := wave3StoreAsSlice(conn["nodes"]); len(nodes) > 0 {
		for _, n := range nodes {
			if nm := wave3StoreAsMap(n); nm != nil {
				out = append(out, nm)
			}
		}
	}
	return out
}

func wave3StoreFormatMoneyV2(m map[string]any) string {
	if m == nil {
		return ""
	}
	priceStr, okP := wave3StoreValidatePrice(m["amount"])
	if !okP {
		return ""
	}
	cur := wave3StoreValidateCurrency(wave3StorePlain(m["currencyCode"], 10))
	if cur != "" {
		return cur + " " + priceStr
	}
	return priceStr
}

// ── #263: Shopify Hydrogen (__remixContext) HTML Extractor ──────────────────────────────────────

func wave3StoreContainsShopifyHydrogenToken(s string) bool {
	return strings.Contains(s, "gid://shopify/") ||
		strings.Contains(s, "checkout.hydrogen.shop") ||
		strings.Contains(s, "cdn.shopify.com") ||
		strings.Contains(s, "myshopify.com") ||
		strings.Contains(s, "shopify.com")
}

func wave3StoreWalkHydrogenData(val any, shopInfo *map[string]any, products *[]map[string]any, collections *[]map[string]any, depth int) {
	if depth > 6 || val == nil {
		return
	}
	switch t := val.(type) {
	case map[string]any:
		if s := wave3StoreAsMap(t["shop"]); s != nil && wave3StorePlain(s["name"], 120) != "" && *shopInfo == nil {
			*shopInfo = s
		}
		if p := wave3StoreAsMap(t["product"]); p != nil && wave3StorePlain(p["title"], 200) != "" {
			*products = append(*products, p)
		}
		for _, arrKey := range []string{"products", "recommendedProducts", "featuredProducts", "items"} {
			if conn := wave3StoreAsMap(t[arrKey]); conn != nil {
				*products = append(*products, wave3StoreExtractGraphQLNodes(conn)...)
			} else if arr := wave3StoreAsSlice(t[arrKey]); len(arr) > 0 {
				for _, it := range arr {
					if m := wave3StoreAsMap(it); m != nil && wave3StorePlain(m["title"], 200) != "" {
						*products = append(*products, m)
					}
				}
			}
		}
		for _, colKey := range []string{"collections", "featuredCollections"} {
			if colConn := wave3StoreAsMap(t[colKey]); colConn != nil {
				*collections = append(*collections, wave3StoreExtractGraphQLNodes(colConn)...)
			} else if colArr := wave3StoreAsSlice(t[colKey]); len(colArr) > 0 {
				for _, it := range colArr {
					if m := wave3StoreAsMap(it); m != nil && wave3StorePlain(m["title"], 160) != "" {
						*collections = append(*collections, m)
					}
				}
			}
		}
		for k, v := range t {
			if k == "shop" || k == "product" || k == "products" || k == "recommendedProducts" || k == "featuredProducts" || k == "items" || k == "collections" || k == "featuredCollections" {
				continue
			}
			wave3StoreWalkHydrogenData(v, shopInfo, products, collections, depth+1)
		}
	case []any:
		for i, it := range t {
			if i >= 20 {
				break
			}
			wave3StoreWalkHydrogenData(it, shopInfo, products, collections, depth+1)
		}
	}
}

func wave3StoreExtractHydrogenHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	slice := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	if !strings.Contains(slice, "__remixContext") {
		return nil
	}
	idx := strings.Index(slice, "__remixContext")
	if idx < 0 {
		return nil
	}
	tail := rawHTML[idx:]
	if !wave3StoreContainsShopifyHydrogenToken(truncateUTF8SafeFullDocGo(tail, 1024*1024)) {
		return nil
	}
	braceRel := strings.IndexByte(tail, '{')
	if braceRel < 0 || braceRel > 48 {
		return nil
	}
	rawJSON, _, ok := ExtractBalancedJSONAt(tail, braceRel, 1024*1024)
	if !ok || rawJSON == "" || !wave3StoreContainsShopifyHydrogenToken(rawJSON) {
		return nil
	}
	parsed, okP := decodeJSONWithNumbers([]byte(rawJSON))
	if !okP || parsed == nil {
		return nil
	}
	root := wave3StoreAsMap(parsed)
	state := wave3StoreAsMap(root["state"])
	loaderData := wave3StoreAsMap(state["loaderData"])
	if len(loaderData) == 0 {
		return nil
	}
	if errs := wave3StoreAsMap(state["errors"]); len(errs) > 0 && len(loaderData) <= 1 {
		// Remix error boundary without active route data
		if _, hasRootOnly := loaderData["root"]; hasRootOnly && len(loaderData) == 1 {
			return nil
		}
	}

	var shopInfo map[string]any
	var products []map[string]any
	var collections []map[string]any
	wave3StoreWalkHydrogenData(loaderData, &shopInfo, &products, &collections, 0)

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	shopName := wave3StorePlain(shopInfo["name"], 160)
	shopDesc := wave3StorePlain(shopInfo["description"], 400)
	pageTitle := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.Text("title"), 220),
		shopName,
	)

	if len(products) == 0 && len(collections) == 0 && shopName == "" {
		return nil
	}

	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	md = append(md, "# "+escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(pageTitle, "Shopify Hydrogen Storefront")))
	var metaBullets []string
	if shopName != "" {
		metaBullets = append(metaBullets, "- **Store**: "+escapeDeclMarkdownBrackets(shopName))
	}
	metaBullets = append(metaBullets, "- **Framework**: Shopify Hydrogen (Remix SSR)")
	if prim := wave3StoreAsMap(shopInfo["primaryDomain"]); prim != nil {
		if pu := wave3StoreResolveURL(wave3StorePlain(prim["url"], 300), baseURL); pu != "" {
			metaBullets = append(metaBullets, "- **Domain**: "+pu)
			wave3StoreAppendLink(&links, seenLinks, pu)
		}
	}
	md = append(md, strings.Join(metaBullets, "\n"))
	if shopDesc != "" {
		md = append(md, shopDesc)
	}

	seenProd := map[string]bool{}
	var prodRows []string
	for _, p := range products {
		if len(recs) >= wave3StoreMaxRecords {
			break
		}
		pt := wave3StorePlain(p["title"], 200)
		if pt == "" {
			continue
		}
		ph := wave3StorePlain(p["handle"], 140)
		key := strings.ToLower(pt + "|" + ph)
		if seenProd[key] {
			continue
		}
		seenProd[key] = true
		vendor := wave3StorePlain(p["vendor"], 120)
		pr := wave3StoreAsMap(p["priceRange"])
		price := wave3StoreFormatMoneyV2(wave3StoreAsMap(pr["minVariantPrice"]))
		if price == "" {
			if sv := wave3StoreAsMap(p["selectedVariant"]); sv != nil {
				price = wave3StoreFormatMoneyV2(wave3StoreAsMap(sv["price"]))
			}
		}
		pURL := ""
		if ph != "" {
			pURL = wave3StoreResolveURL("/products/"+ph, baseURL)
			wave3StoreAppendLink(&links, seenLinks, pURL)
		}
		titleCell := escapeDeclMarkdownBrackets(pt)
		if pURL != "" {
			titleCell = fmt.Sprintf("[%s](%s)", titleCell, pURL)
		}
		prodRows = append(prodRows, fmt.Sprintf("| %s | %s | %s |",
			titleCell, escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(vendor, "-")), wave3StoreFirstNonEmpty(price, "-")))
		rec := map[string]any{"type": "product", "title": pt}
		if ph != "" {
			rec["handle"] = ph
		}
		if vendor != "" {
			rec["vendor"] = vendor
		}
		if price != "" {
			rec["price"] = price
		}
		if pURL != "" {
			rec["url"] = pURL
		}
		recs = append(recs, rec)
	}
	if len(prodRows) > 0 {
		md = append(md, "## Products\n\n| Product | Vendor | Price |\n|---|---|---|\n"+strings.Join(prodRows, "\n"))
	}

	var colLines []string
	for i, c := range collections {
		if i >= 15 {
			break
		}
		ct := wave3StorePlain(c["title"], 160)
		if ct == "" {
			continue
		}
		ch := wave3StorePlain(c["handle"], 120)
		cURL := ""
		if ch != "" {
			cURL = wave3StoreResolveURL("/collections/"+ch, baseURL)
			wave3StoreAppendLink(&links, seenLinks, cURL)
		}
		if cURL != "" {
			colLines = append(colLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ct), cURL))
		} else {
			colLines = append(colLines, "- "+escapeDeclMarkdownBrackets(ct))
		}
		if len(recs) < wave3StoreMaxRecords {
			recs = append(recs, map[string]any{"type": "collection", "title": ct, "handle": ch})
		}
	}
	if len(colLines) > 0 {
		md = append(md, "## Collections\n\n"+strings.Join(colLines, "\n"))
	}

	if len(recs) == 0 && shopName != "" {
		// Shop metadata present — ensure meaningful DOM content exists so empty shell is rejected
		bodyText := wave3StoreCleanText(doc.Text("main"))
		if bodyText == "" {
			bodyText = wave3StoreCleanText(doc.Text("body"))
		}
		if len(bodyText) < 40 && shopDesc == "" {
			return nil
		}
		recs = append(recs, map[string]any{"type": "shop", "name": shopName, "framework": "shopify-hydrogen"})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: shopDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #264: Recharge & Bold Subscriptions HTML Extractor ──────────────────────────────────────────

func wave3StoreExtractRechargeBoldHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Cheap byte prefilter: must contain Recharge or Bold Subscriptions markers
	hasRechargeMarker := strings.Contains(rawHTML, "rechargecdn.com") ||
		strings.Contains(rawHTML, "rechargepayments.com") ||
		strings.Contains(rawHTML, "rc-widget") ||
		strings.Contains(rawHTML, "rc-selling-plans") ||
		strings.Contains(rawHTML, "variant-purchase-selector") ||
		strings.Contains(rawHTML, "selling_plans_size") ||
		strings.Contains(rawHTML, "selling_plan_groups")
	hasBoldMarker := strings.Contains(rawHTML, "boldapps.net") ||
		strings.Contains(rawHTML, "bold-subscriptions") ||
		strings.Contains(rawHTML, "bold_subscriptions") ||
		strings.Contains(rawHTML, "bold-ro__") ||
		strings.Contains(rawHTML, "bsub-widget")
	if !hasRechargeMarker && !hasBoldMarker {
		return nil
	}

	// Non-preemption guard: verify genuine subscription / selling-plan data is present
	// so normal Shopify PDPs without active subscriptions fall through cleanly to shopify_html.
	hasSellingPlans := false
	explicitZeroPlans := false
	if idx := indexFoldASCIIExtract(rawHTML, "selling_plans_size"); idx >= 0 {
		winEnd := idx + 64
		if winEnd > len(rawHTML) {
			winEnd = len(rawHTML)
		}
		if m := wave3StoreRxSellingSize.FindStringSubmatch(rawHTML[idx:winEnd]); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				if n > 0 {
					hasSellingPlans = true
				} else {
					explicitZeroPlans = true
				}
			}
		}
	}
	if !hasSellingPlans {
		hasSellingPlans = indexFoldASCIIExtract(rawHTML, "selling_plan_groups") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "rc-option--subsave") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "bold-ro__recurring") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "bsub-widget__plan") >= 0
		if !hasSellingPlans && !explicitZeroPlans {
			probe := truncateUTF8SafeFullDocGo(rawHTML, 128*1024)
			hasSellingPlans = indexFoldASCIIExtract(probe, `data-one-time-only="false"`) >= 0 ||
				indexFoldASCIIExtract(probe, `data-one-time-only='false'`) >= 0 ||
				indexFoldASCIIExtract(probe, "subscribe & save") >= 0 ||
				indexFoldASCIIExtract(probe, "subscribe &amp; save") >= 0 ||
				indexFoldASCIIExtract(probe, "subscribe and save") >= 0 ||
				indexFoldASCIIExtract(probe, "delivery every") >= 0
		}
	}
	if !hasSellingPlans {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.AttrOf(`meta[property="og:title"]`, "content"), 220),
		wave3StorePlain(doc.Text("title"), 220),
	)
	if title == "" {
		return nil
	}

	var provider []string
	if hasRechargeMarker {
		provider = append(provider, "Recharge")
	}
	if hasBoldMarker {
		provider = append(provider, "Bold Subscriptions")
	}

	// Extract Product context from JSON-LD + meta tags + DOM
	brand := wave3StorePlain(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 140)
	price := ""
	currency := wave3StoreValidateCurrency(doc.AttrOf(`meta[property="product:price:currency"]`, "content"))
	if pMeta := doc.AttrOf(`meta[property="product:price:amount"]`, "content"); pMeta != "" {
		if pv, okP := wave3StoreValidatePrice(pMeta); okP {
			price = pv
		}
	}
	sku := ""
	desc := wave3StorePlain(doc.AttrOf(`meta[name="description"]`, "content"), 500)
	availability := ""

	for _, m := range ExtractJSONLDObjects(rawHTML, 25) {
		isProduct := false
		if tp, okT := m["@type"].(string); okT && strings.EqualFold(tp, "Product") {
			isProduct = true
		} else if tps, okArr := m["@type"].([]any); okArr {
			for _, t := range tps {
				if ts, okS := t.(string); okS && strings.EqualFold(ts, "Product") {
					isProduct = true
					break
				}
			}
		}
		if !isProduct {
			continue
		}
		if pt := wave3StorePlain(m["name"], 220); pt != "" {
			title = pt
		}
		if b := wave3StoreAsMap(m["brand"]); b != nil {
			brand = wave3StoreFirstNonEmpty(wave3StorePlain(b["name"], 140), brand)
		} else if bs := wave3StorePlain(m["brand"], 140); bs != "" {
			brand = bs
		}
		sku = wave3StoreFirstNonEmpty(wave3StorePlain(m["sku"], 80), sku)
		desc = wave3StoreFirstNonEmpty(wave3StorePlain(m["description"], 1200), desc)
		offers := wave3StoreAsMap(m["offers"])
		if offers == nil {
			if arr := wave3StoreAsSlice(m["offers"]); len(arr) > 0 {
				offers = wave3StoreAsMap(arr[0])
			}
		}
		if offers != nil {
			if pv, okP := wave3StoreValidatePrice(offers["price"]); okP {
				price = pv
			} else if pv, okP := wave3StoreValidatePrice(offers["lowPrice"]); okP {
				price = pv
			}
			if c := wave3StoreValidateCurrency(wave3StorePlain(offers["priceCurrency"], 10)); c != "" {
				currency = c
			}
			if av := wave3StorePlain(offers["availability"], 80); av != "" {
				availability = av
			}
		}
		break
	}

	// Extract selling_plan_groups JSON if embedded
	type planItem struct {
		Group string
		Name  string
		Info  string
	}
	var plans []planItem
	seenPlan := map[string]bool{}
	if idx := strings.Index(rawHTML, `"selling_plan_groups"`); idx >= 0 {
		tail := rawHTML[idx+len(`"selling_plan_groups"`):]
		if arrStart := strings.IndexByte(tail, '['); arrStart >= 0 && arrStart < 16 {
			if rawArr, _, okArr := ExtractBalancedJSONAt(tail, arrStart, 128*1024); okArr {
				if parsedArr, okJ := decodeJSONWithNumbers([]byte(rawArr)); okJ {
					for _, g := range wave3StoreAsSlice(parsedArr) {
						gm := wave3StoreAsMap(g)
						if gm == nil {
							continue
						}
						gName := wave3StorePlain(gm["name"], 120)
						for _, sp := range wave3StoreAsSlice(gm["selling_plans"]) {
							spm := wave3StoreAsMap(sp)
							if spm == nil {
								continue
							}
							spName := wave3StorePlain(spm["name"], 160)
							spDesc := wave3StorePlain(spm["description"], 200)
							if spName != "" && !seenPlan[spName] {
								seenPlan[spName] = true
								plans = append(plans, planItem{Group: gName, Name: spName, Info: spDesc})
							}
						}
					}
				}
			}
		}
	}

	// Also extract DOM subscription options (Recharge/Bold selectors)
	for _, opt := range doc.Select(`variant-purchase-selector option, .rc-selling-plans option, .rc-option__label, .bold-ro__recurring-lbl, .bsub-widget__plan-header, [data-selling-plan-id]`, 25) {
		txt := wave3StoreCleanText(opt.Text())
		if len(txt) < 3 || len(txt) > 160 || seenPlan[txt] {
			continue
		}
		seenPlan[txt] = true
		plans = append(plans, planItem{Group: "Subscription Option", Name: txt})
	}

	shopDomain := ""
	if idx := indexFoldASCIIExtract(rawHTML, "rechargecdn.com"); idx >= 0 {
		winEnd := idx + 256
		if winEnd > len(rawHTML) {
			winEnd = len(rawHTML)
		}
		if sm := wave3StoreRxRechargeShop.FindStringSubmatch(rawHTML[idx:winEnd]); len(sm) == 2 {
			shopDomain = sm[1]
		}
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Subscription Provider**: "+strings.Join(provider, ", "))
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if price != "" {
		priceOut := price
		if currency != "" {
			priceOut = currency + " " + price
		}
		bullets = append(bullets, "- **Price**: "+priceOut)
	}
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if availability != "" {
		bullets = append(bullets, "- **Availability**: "+escapeDeclMarkdownBrackets(availability))
	}
	if shopDomain != "" {
		bullets = append(bullets, "- **Shop**: `"+shopDomain+"`")
	}
	if m := wave3StoreRxSellingSize.FindStringSubmatch(rawHTML); len(m) == 2 {
		bullets = append(bullets, "- **Selling Plans Count**: "+m[1])
	}
	md = append(md, strings.Join(bullets, "\n"))

	if desc != "" {
		md = append(md, "## Product Details\n\n"+desc)
	}

	var planRecs []map[string]any
	if len(plans) > 0 {
		var rows []string
		for i, p := range plans {
			if i >= 20 {
				break
			}
			rows = append(rows, fmt.Sprintf("| %s | %s | %s |",
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(p.Group, "-")),
				escapeDeclMarkdownBrackets(p.Name),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(p.Info, "-"))))
			planRecs = append(planRecs, map[string]any{
				"group": p.Group,
				"name":  p.Name,
				"info":  p.Info,
			})
		}
		md = append(md, "## Subscription Plans\n\n| Group | Plan | Details |\n|---|---|---|\n"+strings.Join(rows, "\n"))
	}

	rec := map[string]any{
		"title":     title,
		"providers": provider,
	}
	if price != "" {
		rec["price"] = price
	}
	if currency != "" {
		rec["currency"] = currency
	}
	if len(planRecs) > 0 {
		rec["selling_plans"] = planRecs
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3StorePlain(desc, 260),
		Markdown:    strings.Join(md, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #265: Shopify Filter Apps (Boost Commerce / Globo) JSON Formatter ───────────────────────────

func wave3StoreFormatFilterAppsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	root := wave3StoreAsMap(parsed)
	if root == nil || wave3StoreIsJSONError(root) {
		return nil, false
	}
	// Boost Commerce 403 shape: {"message":"403 Forbidden: "}
	if msg := strings.ToLower(wave3StorePlain(root["message"], 120)); strings.Contains(msg, "403") || strings.Contains(msg, "forbidden") || strings.Contains(msg, "unauthorized") {
		return nil, false
	}

	products := wave3StoreAsSlice(root["products"])
	if len(products) == 0 {
		return nil, false
	}

	totalCount := len(products)
	for _, tk := range []string{"total_product", "total", "totalProducts"} {
		if f, okF := jsonValueToFloat(root[tk]); okF && f >= float64(len(products)) {
			totalCount = int(f)
			break
		}
	}

	var rows []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	for i, rawP := range products {
		if i >= wave3StoreMaxRecords {
			break
		}
		pm := wave3StoreAsMap(rawP)
		if pm == nil {
			continue
		}
		title := wave3StorePlain(pm["title"], 200)
		if title == "" {
			continue
		}
		handle := wave3StorePlain(pm["handle"], 140)
		vendor := wave3StorePlain(pm["vendor"], 120)
		ptype := wave3StorePlain(pm["product_type"], 100)
		priceStr := ""
		for _, pk := range []string{"price_min", "price", "price_max"} {
			if pv, okP := wave3StoreValidatePrice(pm[pk]); okP {
				priceStr = pv
				break
			}
		}
		availStr := "-"
		if av, okA := pm["available"].(bool); okA {
			if av {
				availStr = "In Stock"
			} else {
				availStr = "Out of Stock"
			}
		}
		pURL := wave3StoreResolveURL(wave3StorePlain(pm["url"], 500), origURL)
		titleCell := escapeDeclMarkdownBrackets(title)
		if pURL != "" {
			titleCell = fmt.Sprintf("[%s](%s)", titleCell, pURL)
			wave3StoreAppendLink(&links, seenLinks, pURL)
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s | %s |",
			titleCell,
			escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(vendor, "-")),
			escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(ptype, "-")),
			wave3StoreFirstNonEmpty(priceStr, "-"),
			availStr))
		rec := map[string]any{
			"id":     wave3StorePlain(pm["id"], 64),
			"title":  title,
			"handle": handle,
		}
		if vendor != "" {
			rec["vendor"] = vendor
		}
		if priceStr != "" {
			rec["price"] = priceStr
		}
		if availStr != "-" {
			rec["availability"] = availStr
		}
		if pURL != "" {
			rec["url"] = pURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	var md []string
	md = append(md, fmt.Sprintf("# Shopify Filter Catalog (%d products)\n\n| Product | Vendor | Type | Price | Availability |\n|---|---|---|---|---|\n%s",
		totalCount, strings.Join(rows, "\n")))

	// Extract filter facets (Boost `filter.options` or Globo `filters`)
	var facetLines []string
	var optionsArr []any
	if filt := wave3StoreAsMap(root["filter"]); filt != nil {
		optionsArr = wave3StoreAsSlice(filt["options"])
	}
	if len(optionsArr) == 0 {
		optionsArr = wave3StoreAsSlice(root["filters"])
	}
	for i, rawF := range optionsArr {
		if i >= 12 {
			break
		}
		fm := wave3StoreAsMap(rawF)
		if fm == nil {
			continue
		}
		label := wave3StoreFirstNonEmpty(wave3StorePlain(fm["label"], 80), wave3StorePlain(fm["title"], 80), wave3StorePlain(fm["filterOptionId"], 80))
		if label == "" {
			continue
		}
		var vals []string
		for j, rawV := range wave3StoreAsSlice(fm["values"]) {
			if j >= 8 {
				break
			}
			if vm := wave3StoreAsMap(rawV); vm != nil {
				if vn := wave3StoreFirstNonEmpty(wave3StorePlain(vm["key"], 60), wave3StorePlain(vm["label"], 60)); vn != "" {
					vals = append(vals, vn)
				}
			}
		}
		if len(vals) > 0 {
			facetLines = append(facetLines, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(label), escapeDeclMarkdownBrackets(strings.Join(vals, ", "))))
		} else {
			facetLines = append(facetLines, "- **"+escapeDeclMarkdownBrackets(label)+"**")
		}
	}
	if len(facetLines) > 0 {
		md = append(md, "## Filter Facets\n\n"+strings.Join(facetLines, "\n"))
	}

	return &DeclarativeFormattedDoc{
		Title:    "Shopify Filter Catalog",
		Markdown: strings.Join(md, "\n\n"),
		Links:    links,
		Records:  recs,
		Total:    wave3StoreIntPtr(totalCount),
		Returned: wave3StoreIntPtr(len(recs)),
	}, true
}

// ── #266: Rebuy & Searchanise JSON Formatter ────────────────────────────────────────────────────

func wave3StoreFormatRebuySearchaniseJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	root := wave3StoreAsMap(parsed)
	if root == nil || wave3StoreIsJSONError(root) {
		return nil, false
	}
	if msg := strings.ToLower(wave3StorePlain(root["message"], 120)); strings.Contains(msg, "invalid") || strings.Contains(msg, "forbidden") || strings.Contains(msg, "unauthorized") {
		return nil, false
	}

	var items []any
	sourceName := "Rebuy & Searchanise"
	totalCount := 0
	if saItems := wave3StoreAsSlice(root["items"]); len(saItems) > 0 {
		items = saItems
		sourceName = "Searchanise Product Search"
		if f, okF := jsonValueToFloat(root["totalItems"]); okF {
			totalCount = int(f)
		}
	} else if rbData := wave3StoreAsSlice(root["data"]); len(rbData) > 0 {
		items = rbData
		sourceName = "Rebuy Product Recommendations"
	} else if rbProds := wave3StoreAsSlice(root["products"]); len(rbProds) > 0 {
		items = rbProds
		sourceName = "Rebuy Product Recommendations"
	}
	if len(items) == 0 {
		return nil, false
	}
	if totalCount < len(items) {
		totalCount = len(items)
	}

	var rows []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	for i, rawItem := range items {
		if i >= wave3StoreMaxRecords {
			break
		}
		im := wave3StoreAsMap(rawItem)
		if im == nil {
			continue
		}
		title := wave3StorePlain(im["title"], 200)
		if title == "" {
			continue
		}
		pid := wave3StoreFirstNonEmpty(wave3StorePlain(im["product_id"], 64), wave3StorePlain(im["id"], 64))
		sku := wave3StoreFirstNonEmpty(wave3StorePlain(im["product_code"], 80), wave3StorePlain(im["sku"], 80))
		vendor := wave3StorePlain(im["vendor"], 100)
		priceStr, _ := wave3StoreValidatePrice(im["price"])
		if priceStr == "" {
			if vars := wave3StoreAsSlice(im["variants"]); len(vars) > 0 {
				if vm := wave3StoreAsMap(vars[0]); vm != nil {
					priceStr, _ = wave3StoreValidatePrice(vm["price"])
					if sku == "" {
						sku = wave3StorePlain(vm["sku"], 80)
					}
				}
			}
		}
		itemURL := wave3StoreResolveURL(wave3StoreFirstNonEmpty(wave3StorePlain(im["link"], 500), wave3StorePlain(im["url"], 500)), origURL)
		titleCell := escapeDeclMarkdownBrackets(title)
		if itemURL != "" {
			titleCell = fmt.Sprintf("[%s](%s)", titleCell, itemURL)
			wave3StoreAppendLink(&links, seenLinks, itemURL)
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |",
			titleCell,
			escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(sku, "-")),
			wave3StoreFirstNonEmpty(priceStr, "-"),
			escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(vendor, "-"))))
		rec := map[string]any{
			"id":    pid,
			"title": title,
		}
		if sku != "" {
			rec["sku"] = sku
		}
		if priceStr != "" {
			rec["price"] = priceStr
		}
		if vendor != "" {
			rec["vendor"] = vendor
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	md := fmt.Sprintf("# %s (%d items)\n\n| Product | SKU | Price | Vendor |\n|---|---|---|---|\n%s",
		sourceName, totalCount, strings.Join(rows, "\n"))
	return &DeclarativeFormattedDoc{
		Title:    sourceName,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    wave3StoreIntPtr(totalCount),
		Returned: wave3StoreIntPtr(len(recs)),
	}, true
}

// ── #267: AfterShip Tracking Page HTML Extractor ────────────────────────────────────────────────

func wave3StoreExtractAfterShipHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	low := wave3StoreLowerProbe(rawHTML, 256*1024)
	if !strings.Contains(low, "aftership") &&
		!(strings.Contains(rawHTML, "__NEXT_DATA__") && (strings.Contains(low, "tracking") || strings.Contains(low, "checkpoint"))) {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.Text("title"), 220),
	)

	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	// 1. Parse __NEXT_DATA__ for tracking payload or portal brand config
	trackingNum := ""
	courier := ""
	status := ""
	estDelivery := ""
	brandName := ""

	type checkpointRow struct {
		Time     string
		Location string
		Status   string
		Message  string
	}
	var checkpoints []checkpointRow

	if nextObj, okNext := wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
		if nm := wave3StoreAsMap(nextObj); nm != nil {
			if props := wave3StoreAsMap(nm["props"]); props != nil {
				if pageProps := wave3StoreAsMap(props["pageProps"]); pageProps != nil {
					if org := wave3StoreAsMap(pageProps["organization"]); org != nil {
						brandName = wave3StorePlain(org["name"], 140)
					}
					if brandName == "" {
						if portal := wave3StoreAsMap(pageProps["portal"]); portal != nil {
							brandName = wave3StorePlain(portal["brandName"], 140)
						}
					}
					tr := wave3StoreAsMap(pageProps["tracking"])
					if tr == nil {
						tr = wave3StoreAsMap(pageProps["shipment"])
					}
					if tr != nil {
						trackingNum = wave3StoreFirstNonEmpty(wave3StorePlain(tr["tracking_number"], 80), wave3StorePlain(tr["trackingNumber"], 80))
						courier = wave3StoreFirstNonEmpty(wave3StorePlain(tr["courier_name"], 100), wave3StorePlain(tr["slug"], 80), wave3StorePlain(tr["courier"], 100))
						status = wave3StoreFirstNonEmpty(wave3StorePlain(tr["subtag_message"], 120), wave3StorePlain(tr["tag"], 80), wave3StorePlain(tr["status"], 80))
						estDelivery = wave3StoreFirstNonEmpty(
							wave3StoreValidateISODate(wave3StorePlain(tr["expected_delivery"], 40)),
							wave3StorePlain(tr["expected_delivery"], 60),
						)
						for i, rawCP := range wave3StoreAsSlice(tr["checkpoints"]) {
							if i >= 25 {
								break
							}
							if cpm := wave3StoreAsMap(rawCP); cpm != nil {
								checkpoints = append(checkpoints, checkpointRow{
									Time:     wave3StoreFirstNonEmpty(wave3StorePlain(cpm["checkpoint_time"], 40), wave3StorePlain(cpm["time"], 40)),
									Location: wave3StoreFirstNonEmpty(wave3StorePlain(cpm["location"], 100), wave3StorePlain(cpm["city"], 80)),
									Status:   wave3StoreFirstNonEmpty(wave3StorePlain(cpm["tag"], 60), wave3StorePlain(cpm["subtag_message"], 80)),
									Message:  wave3StorePlain(cpm["message"], 200),
								})
							}
						}
					}
				}
			}
		}
	}

	// 2. Fallback to hydrated AfterShip DOM
	if trackingNum == "" {
		trackingNum = wave3StorePlain(doc.Text(".tracking-number, [data-testid='tracking-number']"), 80)
	}
	if status == "" {
		status = wave3StorePlain(doc.Text(".tracking-status, [data-testid='tracking-status'], .tag-label"), 120)
	}
	if courier == "" {
		courier = wave3StorePlain(doc.Text(".courier-name, [data-testid='courier-name']"), 100)
	}
	if len(checkpoints) == 0 {
		for _, cp := range doc.Select(".checkpoint, .checkpoints-list li", 20) {
			msg := wave3StoreCleanText(cp.Text())
			if len(msg) > 6 {
				checkpoints = append(checkpoints, checkpointRow{Message: wave3StorePlain(msg, 200)})
			}
		}
	}

	bodyText := wave3StoreCleanText(doc.Text("main, .tracking-container, body"))
	hasTrackingData := trackingNum != "" || status != "" || len(checkpoints) > 0
	hasHydratedPortal := brandName != "" && len(bodyText) >= 80
	if !hasTrackingData && !hasHydratedPortal {
		return nil
	}

	heading := wave3StoreFirstNonEmpty(title, brandName, "AfterShip Order Tracking")
	md = append(md, "# "+escapeDeclMarkdownBrackets(heading))
	var bullets []string
	if brandName != "" {
		bullets = append(bullets, "- **Merchant**: "+escapeDeclMarkdownBrackets(brandName))
	}
	if trackingNum != "" {
		bullets = append(bullets, "- **Tracking Number**: `"+trackingNum+"`")
	}
	if courier != "" {
		bullets = append(bullets, "- **Carrier**: "+escapeDeclMarkdownBrackets(courier))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if estDelivery != "" {
		bullets = append(bullets, "- **Estimated Delivery**: "+escapeDeclMarkdownBrackets(estDelivery))
	}
	if len(bullets) > 0 {
		md = append(md, strings.Join(bullets, "\n"))
	}

	if len(checkpoints) > 0 {
		var rows []string
		for _, cp := range checkpoints {
			rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |",
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Time, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Location, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Status, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Message, "-"))))
			recs = append(recs, map[string]any{
				"type":     "checkpoint",
				"time":     cp.Time,
				"location": cp.Location,
				"status":   cp.Status,
				"message":  cp.Message,
			})
		}
		md = append(md, "## Tracking Checkpoints\n\n| Time | Location | Status | Event |\n|---|---|---|---|\n"+strings.Join(rows, "\n"))
	} else if bodyText != "" {
		md = append(md, "## Tracking Portal\n\n"+wave3StorePlain(bodyText, 1200))
		recs = append(recs, map[string]any{"type": "portal", "brand": brandName, "tracking_number": trackingNum})
	}

	for _, a := range doc.Select("a[href]", 20) {
		if href, ok := a.Attr("href"); ok {
			wave3StoreAppendLink(&links, seenLinks, wave3StoreResolveURL(href, baseURL))
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       heading,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #268: Branded Tracking Pack (Narvar / Route / ParcelPanel / Malomo / Wonderment) ────────────

func wave3StoreExtractBrandedTrackingHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	low := strings.ToLower(probe)
	if !strings.Contains(low, "narvar") &&
		!strings.Contains(low, "parcelpanel") &&
		!strings.Contains(low, "routeapp.io") &&
		!strings.Contains(low, "tracking.route.com") &&
		!strings.Contains(low, "route tracking") &&
		!strings.Contains(low, "malomo") &&
		!strings.Contains(low, "wonderment") {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	bodyText := wave3StoreCleanText(doc.Text("body"))

	// Strictly reject empty 1 KB CSR shells like tracking.route.com/ lacking hydrated tracking/order/checkpoint payload
	hasHydratedTrack := wave3StoreRxHydratedTrack.MatchString(probe)
	if !hasHydratedTrack && len(bodyText) < 200 {
		return nil
	}
	if strings.Contains(low, "route tracking") && !hasHydratedTrack {
		return nil
	}

	platform := "Branded Tracking"
	switch {
	case strings.Contains(low, "narvar"):
		platform = "Narvar"
	case strings.Contains(low, "parcelpanel"):
		platform = "ParcelPanel"
	case strings.Contains(low, "route"):
		platform = "Route"
	case strings.Contains(low, "malomo"):
		platform = "Malomo"
	case strings.Contains(low, "wonderment"):
		platform = "Wonderment"
	}

	trackingNum := ""
	orderNum := ""
	carrier := ""
	status := ""
	retailer := ""
	var checkpointLines []string
	var recs []map[string]any

	if nextObj, okNext := wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
		if nm := wave3StoreAsMap(nextObj); nm != nil {
			if props := wave3StoreAsMap(nm["props"]); props != nil {
				if pp := wave3StoreAsMap(props["pageProps"]); pp != nil {
					retailer = wave3StoreFirstNonEmpty(wave3StorePlain(pp["retailer"], 100), wave3StorePlain(pp["retailerName"], 100), wave3StorePlain(pp["brand"], 100))
					trackingNum = wave3StoreFirstNonEmpty(wave3StorePlain(pp["trackingNumber"], 80), wave3StorePlain(pp["tracking_number"], 80))
					orderNum = wave3StoreFirstNonEmpty(wave3StorePlain(pp["orderNumber"], 80), wave3StorePlain(pp["order_number"], 80))
					carrier = wave3StoreFirstNonEmpty(wave3StorePlain(pp["carrier"], 80), wave3StorePlain(pp["carrierName"], 80))
					status = wave3StoreFirstNonEmpty(wave3StorePlain(pp["status"], 100), wave3StorePlain(pp["deliveryStatus"], 100))
					if tr := wave3StoreAsMap(pp["tracking"]); tr != nil {
						trackingNum = wave3StoreFirstNonEmpty(trackingNum, wave3StorePlain(tr["trackingNumber"], 80), wave3StorePlain(tr["tracking_number"], 80))
						carrier = wave3StoreFirstNonEmpty(carrier, wave3StorePlain(tr["carrier"], 80))
						status = wave3StoreFirstNonEmpty(status, wave3StorePlain(tr["status"], 100))
						for i, rawCP := range wave3StoreAsSlice(tr["checkpoints"]) {
							if i >= 20 {
								break
							}
							if cpm := wave3StoreAsMap(rawCP); cpm != nil {
								msg := wave3StoreFirstNonEmpty(wave3StorePlain(cpm["message"], 200), wave3StorePlain(cpm["description"], 200), wave3StorePlain(cpm["status"], 120))
								dt := wave3StoreFirstNonEmpty(wave3StorePlain(cpm["time"], 40), wave3StorePlain(cpm["date"], 40))
								loc := wave3StorePlain(cpm["location"], 100)
								if msg != "" {
									checkpointLines = append(checkpointLines, fmt.Sprintf("- %s %s %s", dt, loc, msg))
									recs = append(recs, map[string]any{"type": "checkpoint", "time": dt, "location": loc, "message": msg})
								}
							}
						}
					}
				}
			}
		}
	}

	if trackingNum == "" {
		trackingNum = wave3StorePlain(doc.Text(".tracking-number, .pp_tracking_number, [data-testid='tracking-number']"), 80)
	}
	if status == "" {
		status = wave3StorePlain(doc.Text(".tracking-status, .pp_tracking_status, .shipment-status"), 120)
	}
	if carrier == "" {
		carrier = wave3StorePlain(doc.Text(".carrier-name, .pp_carrier_name"), 100)
	}
	if len(checkpointLines) == 0 {
		for _, el := range doc.Select(".pp_checkpoint, .tracking-event, .checkpoint-item", 20) {
			txt := wave3StoreCleanText(el.Text())
			if len(txt) > 6 {
				checkpointLines = append(checkpointLines, "- "+wave3StorePlain(txt, 220))
				recs = append(recs, map[string]any{"type": "checkpoint", "message": wave3StorePlain(txt, 220)})
			}
		}
	}

	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 200),
		wave3StorePlain(doc.Text("title"), 200),
		platform+" Tracking",
	)
	hasHydratedPayload := trackingNum != "" || orderNum != "" || status != "" || len(checkpointLines) > 0 || (retailer != "" && len(bodyText) >= 120)
	if !hasHydratedPayload {
		return nil
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Tracking Platform**: "+platform)
	if retailer != "" {
		bullets = append(bullets, "- **Retailer**: "+escapeDeclMarkdownBrackets(retailer))
	}
	if orderNum != "" {
		bullets = append(bullets, "- **Order**: `"+orderNum+"`")
	}
	if trackingNum != "" {
		bullets = append(bullets, "- **Tracking Number**: `"+trackingNum+"`")
	}
	if carrier != "" {
		bullets = append(bullets, "- **Carrier**: "+escapeDeclMarkdownBrackets(carrier))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	md = append(md, strings.Join(bullets, "\n"))
	if len(checkpointLines) > 0 {
		md = append(md, "## Checkpoints\n\n"+strings.Join(checkpointLines, "\n"))
	} else if bodyText != "" {
		md = append(md, "## Tracking Details\n\n"+wave3StorePlain(bodyText, 1200))
		recs = append(recs, map[string]any{"type": "tracking", "platform": platform, "retailer": retailer, "status": status})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(md, "\n\n"),
		Records:     recs,
	}
}

// ── #269: Gorgias & Re:amaze Help Center HTML Extractor ─────────────────────────────────────────

func wave3StoreExtractGorgiasReamazeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	low := wave3StoreLowerProbe(rawHTML, 256*1024)
	isGorgias := strings.Contains(low, "assets.gorgias.help") || strings.Contains(low, "gorgias.help") || strings.Contains(low, "gorgias-help")
	if !isGorgias && len(rawHTML) > 256*1024 {
		isGorgias = indexFoldASCIIExtract(rawHTML, "gorgias.help") >= 0 || indexFoldASCIIExtract(rawHTML, "gorgias-help") >= 0
	}
	isReamaze := strings.Contains(low, "cdn.reamaze.com") || strings.Contains(low, "reamaze.com") || (strings.Contains(low, "topic-index") && strings.Contains(low, "reamaze"))
	if !isGorgias && !isReamaze {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := stripScriptsAndStylesDeclHTML(rawHTML)
			if len(slim) > 512*1024 {
				slim = truncateUTF8SafeFullDocGo(slim, 512*1024)
			}
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	title := ""
	desc := ""

	resolveGorgiasSlugURL := func(m map[string]any) string {
		if m == nil {
			return ""
		}
		if direct := wave3StoreFirstNonEmpty(wave3StorePlain(m["url"], 400), wave3StorePlain(m["path"], 400)); direct != "" {
			return wave3StoreResolveURL(direct, baseURL)
		}
		slug := strings.Trim(wave3StorePlain(m["slug"], 200), "/")
		if slug == "" {
			return ""
		}
		if u, err := url.Parse(baseURL); err == nil && u.Scheme != "" && u.Host != "" {
			if idxArt := strings.Index(u.Path, "/articles/"); idxArt >= 0 {
				return wave3StoreResolveURL(u.Path[:idxArt+len("/articles/")]+slug, baseURL)
			}
			return wave3StoreResolveURL("/articles/"+slug, baseURL)
		}
		return ""
	}

	if isGorgias {
		// Parse Gorgias __NEXT_DATA__
		if nextObj, okNext := wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
			if nm := wave3StoreAsMap(nextObj); nm != nil {
				if props := wave3StoreAsMap(nm["props"]); props != nil {
					if pp := wave3StoreAsMap(props["pageProps"]); pp != nil {
						if art := wave3StoreAsMap(pp["article"]); art != nil {
							title = wave3StorePlain(art["title"], 250)
							desc = wave3StorePlain(art["excerpt"], 300)
							bodyHTML := wave3StoreFirstNonEmpty(wave3StorePlain(art["body"], 64*1024), wave3StorePlain(art["bodyHtml"], 64*1024))
							if bodyHTML != "" {
								bodyMD, bodyLinks := wave3StoreHTMLToMD(bodyHTML, baseURL)
								if title != "" {
									md = append(md, "# "+escapeDeclMarkdownBrackets(title))
								}
								md = append(md, "- **Help Center**: Gorgias")
								if upd := wave3StoreValidateISODate(wave3StorePlain(art["updatedAt"], 40)); upd != "" {
									md[len(md)-1] += "\n- **Updated**: " + upd
								}
								if bodyMD != "" {
									md = append(md, bodyMD)
								}
								for _, l := range bodyLinks {
									wave3StoreAppendLink(&links, seenLinks, l)
								}
								recs = append(recs, map[string]any{"type": "article", "platform": "gorgias", "title": title})
							}
						}
						if len(recs) == 0 {
							var articleItems []string
							var navItems []string
							seenCats := map[string]bool{}

							if selCat := wave3StoreAsMap(pp["selectedCategory"]); selCat != nil {
								if ct := wave3StoreFirstNonEmpty(wave3StorePlain(selCat["name"], 220), wave3StorePlain(selCat["title"], 220)); ct != "" {
									title = ct
								}
								if cd := wave3StoreFirstNonEmpty(wave3StorePlain(selCat["description"], 300), wave3StorePlain(selCat["subtitle"], 300)); cd != "" {
									desc = cd
								}
							}

							childArticles := wave3StoreAsSlice(pp["childrenArticles"])
							if len(childArticles) == 0 {
								if selCat := wave3StoreAsMap(pp["selectedCategory"]); selCat != nil {
									childArticles = wave3StoreAsSlice(selCat["childrenArticles"])
									if len(childArticles) == 0 {
										childArticles = wave3StoreAsSlice(selCat["articles"])
									}
								}
							}
							for _, rawArt := range childArticles {
								if len(recs) >= wave3StoreMaxRecords {
									break
								}
								am := wave3StoreAsMap(rawArt)
								if am == nil {
									continue
								}
								at := wave3StoreFirstNonEmpty(wave3StorePlain(am["title"], 200), wave3StorePlain(am["name"], 200))
								if at == "" {
									continue
								}
								au := resolveGorgiasSlugURL(am)
								ax := wave3StoreFirstNonEmpty(wave3StorePlain(am["excerpt"], 240), wave3StorePlain(am["description"], 240), wave3StorePlain(am["summary"], 240))
								line := "- " + escapeDeclMarkdownBrackets(at)
								if au != "" {
									line = fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(at), au)
									wave3StoreAppendLink(&links, seenLinks, au)
								}
								if ax != "" {
									line += " — " + escapeDeclMarkdownBrackets(ax)
								}
								articleItems = append(articleItems, line)
								rec := map[string]any{"type": "article", "platform": "gorgias", "title": at}
								if title != "" {
									rec["category"] = title
								}
								if au != "" {
									rec["url"] = au
								}
								if ax != "" {
									rec["excerpt"] = ax
								}
								recs = append(recs, rec)
							}

							appendCategories := func(rawCats []any) {
								for _, rawCat := range rawCats {
									cm := wave3StoreAsMap(rawCat)
									if cm == nil {
										continue
									}
									cn := wave3StoreFirstNonEmpty(wave3StorePlain(cm["name"], 140), wave3StorePlain(cm["title"], 140))
									if cn == "" {
										continue
									}
									ck := strings.ToLower(cn)
									if seenCats[ck] {
										continue
									}
									seenCats[ck] = true
									cu := resolveGorgiasSlugURL(cm)
									if cu != "" {
										navItems = append(navItems, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(cn), cu))
										wave3StoreAppendLink(&links, seenLinks, cu)
									} else {
										navItems = append(navItems, "- "+escapeDeclMarkdownBrackets(cn))
									}
									if len(recs) < wave3StoreMaxRecords {
										catRec := map[string]any{"type": "category", "platform": "gorgias", "name": cn}
										if cu != "" {
											catRec["url"] = cu
										}
										recs = append(recs, catRec)
									}
								}
							}
							appendCategories(wave3StoreAsSlice(pp["categories"]))
							appendCategories(wave3StoreAsSlice(pp["sidebarCategories"]))

							for _, rawNav := range wave3StoreAsSlice(pp["headerNavigationItems"]) {
								if nm2 := wave3StoreAsMap(rawNav); nm2 != nil {
									nt := wave3StorePlain(nm2["label"], 120)
									nu := wave3StoreResolveURL(wave3StorePlain(nm2["url"], 400), baseURL)
									if nt != "" {
										if nu != "" {
											navItems = append(navItems, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(nt), nu))
											wave3StoreAppendLink(&links, seenLinks, nu)
										} else {
											navItems = append(navItems, "- "+escapeDeclMarkdownBrackets(nt))
										}
									}
								}
							}
							if len(articleItems) > 0 || len(navItems) > 0 {
								if title == "" {
									d := ensureDoc()
									title = wave3StoreFirstNonEmpty(wave3StorePlain(d.Text("h1"), 220), wave3StorePlain(d.Text("title"), 220), "Gorgias Help Center")
								}
								md = append(md, "# "+escapeDeclMarkdownBrackets(title))
								md = append(md, "- **Help Center**: Gorgias")
								if desc != "" {
									md = append(md, escapeDeclMarkdownBrackets(desc))
								}
								if len(articleItems) > 0 {
									md = append(md, "## Articles\n\n"+strings.Join(articleItems, "\n"))
								}
								if len(navItems) > 0 {
									md = append(md, "## Topics\n\n"+strings.Join(navItems, "\n"))
								}
							}
						}
					}
				}
			}
		}
	}

	// Re:amaze branch (or Gorgias DOM fallback)
	if len(md) == 0 {
		d := ensureDoc()
		platform := "Re:amaze"
		if isGorgias {
			platform = "Gorgias"
		}
		title = wave3StoreFirstNonEmpty(
			wave3StorePlain(d.Text(`h1[itemprop="name"]`), 250),
			wave3StorePlain(d.Text("h1"), 250),
			wave3StorePlain(d.Text("title"), 250),
		)
		if title == "" {
			return nil
		}
		bodyHTML := wave3StoreFirstNonEmpty(
			d.HTML(`[itemprop="text"]`),
			d.HTML(".kb-article-body"),
			d.HTML(".article-content"),
			d.HTML("article"),
		)
		bodyMD, bodyLinks := wave3StoreHTMLToMD(bodyHTML, baseURL)
		for _, l := range bodyLinks {
			wave3StoreAppendLink(&links, seenLinks, l)
		}

		var topicLines []string
		for _, a := range d.Select(".topic-index a, .content-list a, .kb-topic-list a", 30) {
			txt := wave3StoreCleanText(a.Text())
			href, _ := a.Attr("href")
			resolved := wave3StoreResolveURL(href, baseURL)
			if txt != "" && resolved != "" {
				topicLines = append(topicLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(txt), resolved))
				wave3StoreAppendLink(&links, seenLinks, resolved)
				if len(recs) < wave3StoreMaxRecords {
					recs = append(recs, map[string]any{"type": "article_link", "platform": strings.ToLower(platform), "title": txt, "url": resolved})
				}
			}
		}

		if bodyMD == "" && len(topicLines) == 0 {
			return nil
		}
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		md = append(md, "- **Help Center**: "+platform)
		if bodyMD != "" {
			md = append(md, bodyMD)
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"type": "article", "platform": strings.ToLower(platform), "title": title})
			}
		}
		if len(topicLines) > 0 {
			md = append(md, "## Articles & Topics\n\n"+strings.Join(topicLines, "\n"))
		}
	}

	if len(md) == 0 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #270: Klaviyo & Attentive Read-Only Onsite Form / Tag Metadata Extractor ────────────────────

func wave3StoreExtractKlaviyoAttentiveHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Cheap byte prefilter
	hasKlaviyo := strings.Contains(rawHTML, "static.klaviyo.com") ||
		strings.Contains(rawHTML, "klaviyo.js") ||
		strings.Contains(rawHTML, "klaviyo-form") ||
		strings.Contains(rawHTML, "_learnq")
	hasAttentive := strings.Contains(rawHTML, "cdn.attn.tv") ||
		strings.Contains(rawHTML, "attn.tv")
	if !hasKlaviyo && !hasAttentive {
		return nil
	}

	// CRITICAL Alphabetical Preemption Yield:
	// "klaviyo-attentive-forms" precedes "shopify" ("s") and "woocommerce" ("w") in reg.universal!
	// MUST yield (return nil) on product/collection PDPs, commerce platforms, and Product/Article/Recipe/Event/Course/JobPosting JSON-LD pages.
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		lowPath := strings.ToLower(u.Path)
		if strings.Contains(lowPath, "/products/") || strings.Contains(lowPath, "/product/") || strings.Contains(lowPath, "/collections/") {
			return nil
		}
	}
	probe := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	if indexFoldASCIIExtract(rawHTML, "shopify.shop") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "cdn.shopify.com") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "woocommerce-") >= 0 ||
		indexFoldASCIIExtract(probe, `og:type="product"`) >= 0 ||
		indexFoldASCIIExtract(probe, `og:type='product'`) >= 0 ||
		(indexFoldASCIIExtract(probe, "og:type") >= 0 && wave3StoreRxOGTypeProduct.MatchString(probe)) {
		return nil
	}
	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			for _, t := range normalizeSchemaTypesSchemaGo(obj["@type"]) {
				switch strings.ToLower(t) {
				case "product", "productgroup", "article", "newsarticle", "blogposting", "recipe", "event", "course", "jobposting":
					return nil
				}
			}
		}
	}
	if typeProbe := wave3StoreCollectWindows(rawHTML, []string{`"@type"`}, 16, 256, 20); typeProbe != "" && wave3StoreRxProductJSONLD.MatchString(typeProbe) {
		return nil
	}

	// Extract read-only Klaviyo & Attentive metadata (NEVER submit forms) using bounded anchor windows
	var companyIDs []string
	seenCID := map[string]bool{}
	if cidProbe := wave3StoreCollectWindows(rawHTML, []string{"klaviyo.js", "company_id=", "_learnq"}, 96, 160, 12); cidProbe != "" {
		for _, m := range wave3StoreRxKlaviyoCID.FindAllStringSubmatch(cidProbe, 10) {
			cid := wave3StoreFirstNonEmpty(m[1], m[2], m[3], m[4])
			if cid != "" && !seenCID[cid] {
				seenCID[cid] = true
				companyIDs = append(companyIDs, cid)
			}
		}
	}

	var formIDs []string
	seenFID := map[string]bool{}
	if fidProbe := wave3StoreCollectWindows(rawHTML, []string{"klaviyo-form"}, 32, 96, 15); fidProbe != "" {
		for _, m := range wave3StoreRxKlaviyoFormID.FindAllStringSubmatch(fidProbe, 15) {
			fid := wave3StoreFirstNonEmpty(m[1], m[2])
			if fid != "" && !seenFID[fid] {
				seenFID[fid] = true
				formIDs = append(formIDs, fid)
			}
		}
	}

	var attentiveSlugs []string
	seenAtt := map[string]bool{}
	if attProbe := wave3StoreCollectWindows(rawHTML, []string{"cdn.attn.tv"}, 16, 120, 10); attProbe != "" {
		for _, m := range wave3StoreRxAttentiveTag.FindAllStringSubmatch(attProbe, 10) {
			slug := strings.TrimSpace(m[1])
			if slug != "" && !seenAtt[slug] {
				seenAtt[slug] = true
				attentiveSlugs = append(attentiveSlugs, slug)
			}
		}
	}

	if len(companyIDs) == 0 && len(formIDs) == 0 && len(attentiveSlugs) == 0 {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	siteTitle := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 180),
		wave3StorePlain(doc.Text("h1"), 180),
		wave3StorePlain(doc.Text("title"), 180),
		ExtractSlugTitleFromURL(baseURL),
	)
	desc := wave3StorePlain(doc.AttrOf(`meta[name="description"]`, "content"), 400)

	// Collect read-only offer / signup prompt snippets if embedded in Klaviyo/Attentive form containers
	var offerSnippets []string
	seenOffer := map[string]bool{}
	for _, sel := range []string{`[class*="klaviyo-form"]`, `[data-testid*="klaviyo"]`, `[id*="attentive"]`} {
		for _, el := range doc.Select(sel, 8) {
			txt := wave3StoreCleanText(el.Text())
			if len(txt) >= 6 && len(txt) <= 240 && !seenOffer[txt] {
				seenOffer[txt] = true
				offerSnippets = append(offerSnippets, txt)
			}
		}
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(siteTitle, "Klaviyo & Attentive Onsite Metadata")))
	var bullets []string
	bullets = append(bullets, "- **Extraction Mode**: Read-only onsite marketing & signup metadata (no form submission)")
	if len(companyIDs) > 0 {
		bullets = append(bullets, "- **Klaviyo Company IDs**: `"+strings.Join(companyIDs, "`, `")+"`")
	}
	if len(formIDs) > 0 {
		bullets = append(bullets, "- **Klaviyo Form IDs**: `"+strings.Join(formIDs, "`, `")+"`")
	}
	if len(attentiveSlugs) > 0 {
		bullets = append(bullets, "- **Attentive Tag Slugs**: `"+strings.Join(attentiveSlugs, "`, `")+"`")
	}
	md = append(md, strings.Join(bullets, "\n"))
	if desc != "" {
		md = append(md, desc)
	}
	if len(offerSnippets) > 0 {
		var lines []string
		for _, o := range offerSnippets {
			lines = append(lines, "- "+escapeDeclMarkdownBrackets(o))
		}
		md = append(md, "## Onsite Signup Offers (Read-Only)\n\n"+strings.Join(lines, "\n"))
	}

	var recs []map[string]any
	if len(companyIDs) > 0 || len(formIDs) > 0 {
		recs = append(recs, map[string]any{
			"platform":    "klaviyo",
			"company_ids": companyIDs,
			"form_ids":    formIDs,
			"read_only":   true,
		})
	}
	if len(attentiveSlugs) > 0 {
		recs = append(recs, map[string]any{
			"platform":   "attentive",
			"brand_slug": attentiveSlugs[0],
			"slugs":      attentiveSlugs,
			"read_only":  true,
		})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       siteTitle,
		Description: desc,
		Markdown:    strings.Join(md, "\n\n"),
		Records:     recs,
	}
}
