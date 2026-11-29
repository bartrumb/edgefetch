package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

const (
	wave2dRetailMaxRecords   = 25
	wave2dRetailMaxJSONBytes = 4 * 1024 * 1024
	wave2dRetailMaxXMLBytes  = 4 * 1024 * 1024
	wave2dRetailMaxHTMLBytes = 512 * 1024
)

var (
	wave2dRetailRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|missing\s+key|invalid\s+(?:api\s+)?key|unauthorized|attention\s+required|just\s+a\s+moment)(?:\b|$)`)
	wave2dRetailRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave2dRetailRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2dRetailRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|product\s+details|item\s+details|store)$`)
	wave2dRetailRxPriceNum      = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|CHF|JPY|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave2dRetailRxCurrencyCode  = newLazyRegexp(`^[A-Za-z]{3}$`)
	wave2dRetailRxISODate       = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?$)`)
	wave2dRetailRxYear4         = newLazyRegexp(`^(19\d{2}|20\d{2}|2100)$`)
	wave2dRetailRxSpecKVColon   = newLazyRegexp(`^([A-Za-z0-9][A-Za-z0-9\s/&().#-]{1,64}):\s+(.+)$`)
	wave2dRetailRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
)

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dRetailJSONMode reports whether mode is handled by Wave 2D Category P JSON formatters (#131-135).
func IsWave2dRetailJSONMode(mode string) bool {
	switch mode {
	case "bestbuy_json",
		"walmart_json",
		"ebay_json",
		"etsy_json",
		"kroger_json":
		return true
	default:
		return false
	}
}

// FormatWave2dRetailJSONDoc formats a Category P retail API JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2dRetailMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "bestbuy_json":
		doc, handled = wave2dRetailFormatBestBuyJSON(parsed, origURL)
	case "walmart_json":
		doc, handled = wave2dRetailFormatWalmartJSON(parsed, origURL)
	case "ebay_json":
		doc, handled = wave2dRetailFormatEbayJSON(parsed, origURL)
	case "etsy_json":
		doc, handled = wave2dRetailFormatEtsyJSON(parsed, origURL)
	case "kroger_json":
		doc, handled = wave2dRetailFormatKrogerJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dRetailFinalizeDoc(doc), true
}

// FormatWave2dRetailJSONMode formats a Category P JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dRetailJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dRetailJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dRetailTextMode reports whether mode is handled by Wave 2D Category P XML/Atom feed formatters (#143-144).
func IsWave2dRetailTextMode(mode string) bool {
	switch mode {
	case "google_shopping_feed_xml",
		"product_feed_discovery_xml":
		return true
	default:
		return false
	}
}

// FormatWave2dRetailTextDoc formats a Category P XML/Atom/RSS feed payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailTextMode(mode) {
		return nil, false
	}
	if len(rawBody) == 0 || len(rawBody) > wave2dRetailMaxXMLBytes {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "google_shopping_feed_xml":
		doc, handled = wave2dRetailFormatGoogleShoppingXML(rawBody, origURL)
	case "product_feed_discovery_xml":
		doc, handled = wave2dRetailFormatProductFeedDiscoveryXML(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dRetailFinalizeDoc(doc), true
}

// FormatWave2dRetailTextMode formats a Category P XML/Atom feed payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dRetailTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dRetailTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dRetailHTMLMode reports whether mode is handled by Wave 2D Category P HTML extractors (#137, #139-142).
func IsWave2dRetailHTMLMode(mode string) bool {
	switch mode {
	case "home_depot_lowes_html",
		"electronics_retail_specs_html",
		"home_goods_jsonld_html",
		"auto_parts_fitment_html",
		"hardware_farm_specs_html":
		return true
	default:
		return false
	}
}

// Wave2dRetailRunHTML executes a Category P HTML extractor and returns DeclarativePostFetchResult.
func Wave2dRetailRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dRetailHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if wave2dRetailHasNegativeShell(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dRetailDefaultExtractorID(mode)
	}
	switch mode {
	case "home_depot_lowes_html":
		return wave2dRetailRunHomeDepotLowesHTML(ctx, extractorID)
	case "electronics_retail_specs_html":
		return wave2dRetailRunElectronicsSpecsHTML(ctx, extractorID)
	case "home_goods_jsonld_html":
		return wave2dRetailRunHomeGoodsJSONLDHTML(ctx, extractorID)
	case "auto_parts_fitment_html":
		return wave2dRetailRunAutoPartsFitmentHTML(ctx, extractorID)
	case "hardware_farm_specs_html":
		return wave2dRetailRunHardwareFarmSpecsHTML(ctx, extractorID)
	default:
		return nil
	}
}

// RunWave2dRetailHTMLMode executes a Category P HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dRetailHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2dRetailHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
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
	res := Wave2dRetailRunHTML(mode, ctx, wave2dRetailDefaultExtractorID(mode))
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

func wave2dRetailDefaultExtractorID(mode string) string {
	switch mode {
	case "home_depot_lowes_html":
		return "home-depot-lowes"
	case "electronics_retail_specs_html":
		return "electronics-retail-specs"
	case "home_goods_jsonld_html":
		return "home-goods-jsonld"
	case "auto_parts_fitment_html":
		return "auto-parts-fitment"
	case "hardware_farm_specs_html":
		return "hardware-farm-specs"
	default:
		return ""
	}
}

// ── Shared Sanitizers & Validators ────────────────────────────────────────────────────────────────

func wave2dRetailIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dRetailBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dRetailPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dRetailFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2dRetailParseFloat(v any) (float64, bool) {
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

func wave2dRetailNormalizeCurrency(raw any, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if wave2dRetailRxCurrencyCode.MatchString(s) {
		return s
	}
	return fallback
}

func wave2dRetailFormatPrice(raw any, defaultCurrency string) (string, string) {
	if f, ok := jsonValueToFloat(raw); ok {
		if f > 0 && f <= 1_000_000 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'f', 2, 64), defaultCurrency
		}
		return "", ""
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(jsonScalarToString(raw)), "$$", "$")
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
	m := wave2dRetailRxPriceNum.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return "", ""
	}
	numStr := strings.ReplaceAll(m[1], ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), cur
}

func wave2dRetailNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2dRetailRxISODate.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dRetailIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave2dRetailRxNotFoundTitle.MatchString(t) ||
		wave2dRetailRxMaintTitle.MatchString(t) ||
		wave2dRetailRxErrorTitle.MatchString(t)
}

func wave2dRetailIsGenericTitle(title string) bool {
	return wave2dRetailRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave2dRetailIsNegativeURL(baseURL string) bool {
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
		strings.HasSuffix(pathOnly, "/error.htm")
}

func wave2dRetailHasNegativeShell(rawHTML, baseURL string) bool {
	if len(rawHTML) == 0 {
		return true
	}
	if wave2dRetailIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	if strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "errors.edgesuite.net") ||
		strings.Contains(lower, "<title>access denied</title>") ||
		strings.Contains(lower, "you don't have permission to access") ||
		strings.Contains(lower, "attention required! | cloudflare") {
		return true
	}
	title := extractTitleLinearQuick(probe)
	if wave2dRetailIsNegativeTitle(title) {
		return true
	}
	if len(rawHTML) < 4096 &&
		(strings.Contains(lower, `<div id="root"></div>`) ||
			strings.Contains(lower, `<div id="app"></div>`) ||
			strings.Contains(lower, `<div id="__next"></div>`) ||
			strings.Contains(lower, `<app-root></app-root>`)) &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "application/ld+json") {
		return true
	}
	return false
}

func wave2dRetailIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode"} {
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
	for _, k := range []string{"error_code", "statusCode", "code", "status"} {
		if ec, ok := wave2dRetailParseFloat(obj[k]); ok && ec >= 400 {
			return true
		}
	}
	if title := wave2dRetailPlain(obj["title"], 200); wave2dRetailIsNegativeTitle(title) {
		return true
	}
	if msg := wave2dRetailPlain(obj["message"], 200); msg != "" && len(obj) <= 3 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") || strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") || strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "error") {
			return true
		}
	}
	return false
}

func wave2dRetailFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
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
	if len(doc.Records) > wave2dRetailMaxRecords {
		total := len(doc.Records)
		if doc.Total != nil && *doc.Total > total {
			total = *doc.Total
		}
		doc.Records = doc.Records[:wave2dRetailMaxRecords]
		doc.Total = wave2dRetailIntPtr(total)
		doc.Returned = wave2dRetailIntPtr(len(doc.Records))
		doc.Truncated = wave2dRetailBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	return doc
}

func wave2dRetailAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave2dRetailFormatSimpleEnvelopeJSON(obj map[string]any, source, origURL string) (*DeclarativeFormattedDoc, bool) {
	id := wave2dRetailPlain(obj["id"], 96)
	title := wave2dRetailPlain(obj["title"], 240)
	if id == "" || title == "" || wave2dRetailIsNegativeTitle(title) {
		return nil, false
	}
	summary := wave2dRetailPlain(obj["summary"], 1000)
	updatedAt := wave2dRetailNormalizeDate(jsonScalarToString(obj["updatedAt"]))

	rec := map[string]any{
		"source": source,
		"id":     id,
		"title":  title,
	}
	if summary != "" {
		rec["summary"] = summary
	}
	if updatedAt != "" {
		rec["updatedAt"] = updatedAt
	}
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, origURL, "")
	if u := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["url"]), origURL); u != "" {
		rec["url"] = u
		wave2dRetailAddLink(&links, seen, u, origURL)
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"- **ID**: `" + id + "`",
	}
	if updatedAt != "" {
		blocks = append(blocks, "- **Updated**: "+updatedAt)
	}
	if summary != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(summary))
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   summary,
		PublishedTime: updatedAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dRetailIntPtr(1),
		Returned:      wave2dRetailIntPtr(1),
		Truncated:     wave2dRetailBoolPtr(false),
	}, true
}

// ── #131 Best Buy JSON Formatter ──────────────────────────────────────────────────────────────────

func wave2dRetailBestBuyProductRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	sku := wave2dRetailPlain(m["sku"], 64)
	name := wave2dRetailPlain(m["name"], 240)
	if name == "" || wave2dRetailIsNegativeTitle(name) || (sku == "" && m["salePrice"] == nil && m["regularPrice"] == nil) {
		return nil, nil, ""
	}
	salePrice, cur := wave2dRetailFormatPrice(m["salePrice"], "USD")
	regPrice, _ := wave2dRetailFormatPrice(m["regularPrice"], "USD")
	effPrice := wave2dRetailFirstNonEmpty(salePrice, regPrice)
	gtin := NormalizeStrictGTIN(jsonScalarToString(m["upc"]))
	model := wave2dRetailPlain(m["modelNumber"], 80)
	mfr := wave2dRetailPlain(m["manufacturer"], 120)
	prodURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	desc := wave2dRetailPlain(m["shortDescription"], 800)

	var avail string
	if online, ok := m["onlineAvailability"].(bool); ok {
		if online {
			avail = "InStock"
		} else if inStore, okS := m["inStoreAvailability"].(bool); okS && inStore {
			avail = "InStoreOnly"
		} else {
			avail = "OutOfStock"
		}
	}

	rec := map[string]any{
		"source": "bestbuy",
		"name":   name,
	}
	if sku != "" {
		rec["sku"] = sku
	}
	if mfr != "" {
		rec["brand"] = mfr
	}
	if model != "" {
		rec["modelNumber"] = model
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if effPrice != "" {
		rec["price"] = effPrice
		rec["currency"] = cur
	}
	if regPrice != "" && salePrice != "" && regPrice != salePrice {
		rec["regularPrice"] = regPrice
	}
	if avail != "" {
		rec["availability"] = avail
	}
	if prodURL != "" {
		rec["url"] = prodURL
	}
	if desc != "" {
		rec["description"] = desc
	}

	priceCell := "-"
	if effPrice != "" {
		priceCell = effPrice + " " + cur
	}
	row := []string{
		wave2dRetailFirstNonEmpty(sku, "-"),
		name,
		wave2dRetailFirstNonEmpty(mfr, "-"),
		priceCell,
		wave2dRetailFirstNonEmpty(gtin, "-"),
		wave2dRetailFirstNonEmpty(avail, "-"),
	}
	return rec, row, prodURL
}

func wave2dRetailFormatBestBuyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dRetailIsGenericJSONError(obj) {
		return nil, false
	}

	if prods, hasProds := obj["products"].([]any); hasProds {
		if len(prods) == 0 {
			return nil, false
		}
		totalCount := len(prods)
		if t, okT := wave2dRetailParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range prods {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			rec, row, u := wave2dRetailBestBuyProductRecord(m, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dRetailAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := fmt.Sprintf("Best Buy Products (%d of %d)", len(recs), totalCount)
		blocks := []string{
			"# " + docTitle,
			formatDeclarativeGFMTable([]string{"SKU", "Product", "Manufacturer", "Price", "GTIN", "Availability"}, rows),
		}
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     docTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dRetailIntPtr(totalCount),
			Returned:  wave2dRetailIntPtr(len(recs)),
			Truncated: wave2dRetailBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, prodURL := wave2dRetailBestBuyProductRecord(obj, origURL)
	if rec == nil {
		return wave2dRetailFormatSimpleEnvelopeJSON(obj, "bestbuy", origURL)
	}
	title, _ := rec["name"].(string)
	desc, _ := rec["description"].(string)
	var bullets []string
	if s, _ := rec["sku"].(string); s != "" {
		bullets = append(bullets, "- **SKU**: `"+s+"`")
	}
	if b, _ := rec["brand"].(string); b != "" {
		bullets = append(bullets, "- **Manufacturer**: "+b)
	}
	if m, _ := rec["modelNumber"].(string); m != "" {
		bullets = append(bullets, "- **Model**: `"+m+"`")
	}
	if g, _ := rec["gtin"].(string); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if p, _ := rec["price"].(string); p != "" {
		cur, _ := rec["currency"].(string)
		bullets = append(bullets, "- **Price**: "+p+" "+cur)
	}
	if a, _ := rec["availability"].(string); a != "" {
		bullets = append(bullets, "- **Availability**: "+a)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, prodURL, origURL)
	wave2dRetailAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}, true
}

// ── #132 Walmart JSON Formatter ───────────────────────────────────────────────────────────────────

func wave2dRetailWalmartItemRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	itemID := wave2dRetailPlain(m["itemId"], 64)
	name := wave2dRetailPlain(m["name"], 240)
	if name == "" || wave2dRetailIsNegativeTitle(name) || (itemID == "" && m["salePrice"] == nil && m["msrp"] == nil) {
		return nil, nil, ""
	}
	salePrice, cur := wave2dRetailFormatPrice(m["salePrice"], "USD")
	msrp, _ := wave2dRetailFormatPrice(m["msrp"], "USD")
	effPrice := wave2dRetailFirstNonEmpty(salePrice, msrp)
	gtin := NormalizeStrictGTIN(jsonScalarToString(m["upc"]))
	brand := wave2dRetailPlain(m["brandName"], 120)
	model := wave2dRetailPlain(m["modelNumber"], 80)
	stock := wave2dRetailPlain(m["stock"], 64)
	if stock == "" {
		if avail, ok := m["availableOnline"].(bool); ok {
			if avail {
				stock = "Available"
			} else {
				stock = "Not available"
			}
		}
	}
	prodURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["productUrl"]), origURL)
	desc := wave2dRetailPlain(m["shortDescription"], 800)

	rec := map[string]any{
		"source": "walmart",
		"name":   name,
	}
	if itemID != "" {
		rec["itemId"] = itemID
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if model != "" {
		rec["modelNumber"] = model
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if effPrice != "" {
		rec["price"] = effPrice
		rec["currency"] = cur
	}
	if msrp != "" && msrp != effPrice {
		rec["msrp"] = msrp
	}
	if stock != "" {
		rec["stock"] = stock
	}
	if prodURL != "" {
		rec["url"] = prodURL
	}
	if desc != "" {
		rec["description"] = desc
	}

	priceCell := "-"
	if effPrice != "" {
		priceCell = effPrice + " " + cur
	}
	row := []string{
		wave2dRetailFirstNonEmpty(itemID, "-"),
		name,
		wave2dRetailFirstNonEmpty(brand, "-"),
		priceCell,
		wave2dRetailFirstNonEmpty(gtin, "-"),
		wave2dRetailFirstNonEmpty(stock, "-"),
	}
	return rec, row, prodURL
}

func wave2dRetailFormatWalmartJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dRetailIsGenericJSONError(obj) {
		return nil, false
	}
	if items, hasItems := obj["items"].([]any); hasItems {
		if len(items) == 0 {
			return nil, false
		}
		totalCount := len(items)
		if t, okT := wave2dRetailParseFloat(obj["totalResults"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range items {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			rec, row, u := wave2dRetailWalmartItemRecord(m, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dRetailAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := fmt.Sprintf("Walmart Items (%d of %d)", len(recs), totalCount)
		blocks := []string{
			"# " + docTitle,
			formatDeclarativeGFMTable([]string{"Item ID", "Name", "Brand", "Price", "GTIN", "Stock"}, rows),
		}
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     docTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dRetailIntPtr(totalCount),
			Returned:  wave2dRetailIntPtr(len(recs)),
			Truncated: wave2dRetailBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, prodURL := wave2dRetailWalmartItemRecord(obj, origURL)
	if rec == nil {
		return wave2dRetailFormatSimpleEnvelopeJSON(obj, "walmart", origURL)
	}
	title, _ := rec["name"].(string)
	desc, _ := rec["description"].(string)
	var bullets []string
	if id, _ := rec["itemId"].(string); id != "" {
		bullets = append(bullets, "- **Item ID**: `"+id+"`")
	}
	if b, _ := rec["brand"].(string); b != "" {
		bullets = append(bullets, "- **Brand**: "+b)
	}
	if g, _ := rec["gtin"].(string); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if p, _ := rec["price"].(string); p != "" {
		cur, _ := rec["currency"].(string)
		bullets = append(bullets, "- **Price**: "+p+" "+cur)
	}
	if st, _ := rec["stock"].(string); st != "" {
		bullets = append(bullets, "- **Stock**: "+st)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, prodURL, origURL)
	wave2dRetailAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}, true
}

// ── #133 eBay Browse API JSON Formatter ───────────────────────────────────────────────────────────

func wave2dRetailExtractStrictGTINField(v any) string {
	switch tv := v.(type) {
	case string:
		return NormalizeStrictGTIN(tv)
	case []any:
		for _, el := range tv {
			if g := NormalizeStrictGTIN(jsonScalarToString(el)); g != "" {
				return g
			}
		}
	default:
		return NormalizeStrictGTIN(jsonScalarToString(v))
	}
	return ""
}

func wave2dRetailEbayItemRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	itemID := wave2dRetailPlain(m["itemId"], 96)
	title := wave2dRetailPlain(m["title"], 240)
	if title == "" || wave2dRetailIsNegativeTitle(title) || (itemID == "" && m["price"] == nil && m["itemWebUrl"] == nil) {
		return nil, nil, ""
	}
	var price, cur string
	if pMap, okP := m["price"].(map[string]any); okP {
		cur = wave2dRetailNormalizeCurrency(pMap["currency"], "USD")
		price, cur = wave2dRetailFormatPrice(pMap["value"], cur)
	}
	gtin := wave2dRetailExtractStrictGTINField(m["gtin"])
	mpn := wave2dRetailPlain(m["mpn"], 80)
	brand := wave2dRetailPlain(m["brand"], 120)
	condition := wave2dRetailPlain(m["condition"], 64)
	webURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["itemWebUrl"]), origURL)
	desc := wave2dRetailPlain(m["shortDescription"], 800)

	rec := map[string]any{
		"source": "ebay",
		"title":  title,
	}
	if itemID != "" {
		rec["itemId"] = itemID
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if mpn != "" {
		rec["mpn"] = mpn
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if price != "" {
		rec["price"] = price
		rec["currency"] = cur
	}
	if condition != "" {
		rec["condition"] = condition
	}
	if webURL != "" {
		rec["url"] = webURL
	}
	if desc != "" {
		rec["description"] = desc
	}

	priceCell := "-"
	if price != "" {
		priceCell = price + " " + cur
	}
	row := []string{
		wave2dRetailFirstNonEmpty(itemID, "-"),
		title,
		priceCell,
		wave2dRetailFirstNonEmpty(condition, "-"),
		wave2dRetailFirstNonEmpty(gtin, "-"),
	}
	return rec, row, webURL
}

func wave2dRetailFormatEbayJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dRetailIsGenericJSONError(obj) {
		return nil, false
	}
	if summaries, hasSum := obj["itemSummaries"].([]any); hasSum {
		if len(summaries) == 0 {
			return nil, false
		}
		totalCount := len(summaries)
		if t, okT := wave2dRetailParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range summaries {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			rec, row, u := wave2dRetailEbayItemRecord(m, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dRetailAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := fmt.Sprintf("eBay Browse Results (%d of %d)", len(recs), totalCount)
		blocks := []string{
			"# " + docTitle,
			formatDeclarativeGFMTable([]string{"Item ID", "Title", "Price", "Condition", "GTIN"}, rows),
		}
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     docTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dRetailIntPtr(totalCount),
			Returned:  wave2dRetailIntPtr(len(recs)),
			Truncated: wave2dRetailBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, webURL := wave2dRetailEbayItemRecord(obj, origURL)
	if rec == nil {
		return wave2dRetailFormatSimpleEnvelopeJSON(obj, "ebay", origURL)
	}
	title, _ := rec["title"].(string)
	desc, _ := rec["description"].(string)
	var bullets []string
	if id, _ := rec["itemId"].(string); id != "" {
		bullets = append(bullets, "- **Item ID**: `"+id+"`")
	}
	if b, _ := rec["brand"].(string); b != "" {
		bullets = append(bullets, "- **Brand**: "+b)
	}
	if mpn, _ := rec["mpn"].(string); mpn != "" {
		bullets = append(bullets, "- **MPN**: `"+mpn+"`")
	}
	if g, _ := rec["gtin"].(string); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if p, _ := rec["price"].(string); p != "" {
		cur, _ := rec["currency"].(string)
		bullets = append(bullets, "- **Price**: "+p+" "+cur)
	}
	if c, _ := rec["condition"].(string); c != "" {
		bullets = append(bullets, "- **Condition**: "+c)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, webURL, origURL)
	wave2dRetailAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}, true
}

// ── #134 Etsy Open API v3 JSON Formatter ──────────────────────────────────────────────────────────

func wave2dRetailEtsyListingRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	listingID := wave2dRetailPlain(m["listing_id"], 64)
	title := wave2dRetailPlain(m["title"], 240)
	if title == "" || wave2dRetailIsNegativeTitle(title) || (listingID == "" && m["price"] == nil && m["state"] == nil) {
		return nil, nil, ""
	}
	var price, cur string
	if pMap, okP := m["price"].(map[string]any); okP {
		amt, okA := wave2dRetailParseFloat(pMap["amount"])
		div, okD := wave2dRetailParseFloat(pMap["divisor"])
		if okA && okD && div > 0 && amt > 0 {
			val := amt / div
			if val > 0 && val <= 1_000_000 {
				price = strconv.FormatFloat(val, 'f', 2, 64)
				cur = wave2dRetailNormalizeCurrency(pMap["currency_code"], "USD")
			}
		}
	}
	var sku string
	switch sv := m["sku"].(type) {
	case string:
		sku = SanitizeSchemaPlainField(sv, 64)
	case []any:
		for _, el := range sv {
			if s := wave2dRetailPlain(el, 64); s != "" {
				sku = s
				break
			}
		}
	}
	state := wave2dRetailPlain(m["state"], 48)
	qty := ""
	if q, okQ := wave2dRetailParseFloat(m["quantity"]); okQ && q >= 0 {
		qty = strconv.Itoa(int(q))
	}
	listingURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	desc := wave2dRetailPlain(m["description"], 800)

	rec := map[string]any{
		"source": "etsy",
		"title":  title,
	}
	if listingID != "" {
		rec["listingId"] = listingID
	}
	if sku != "" {
		rec["sku"] = sku
	}
	if price != "" {
		rec["price"] = price
		rec["currency"] = cur
	}
	if state != "" {
		rec["state"] = state
	}
	if qty != "" {
		rec["quantity"] = qty
	}
	if listingURL != "" {
		rec["url"] = listingURL
	}
	if desc != "" {
		rec["description"] = desc
	}

	priceCell := "-"
	if price != "" {
		priceCell = price + " " + cur
	}
	row := []string{
		wave2dRetailFirstNonEmpty(listingID, "-"),
		title,
		priceCell,
		wave2dRetailFirstNonEmpty(sku, "-"),
		wave2dRetailFirstNonEmpty(state, "-"),
	}
	return rec, row, listingURL
}

func wave2dRetailFormatEtsyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dRetailIsGenericJSONError(obj) {
		return nil, false
	}
	if results, hasRes := obj["results"].([]any); hasRes {
		if len(results) == 0 {
			return nil, false
		}
		totalCount := len(results)
		if c, okC := wave2dRetailParseFloat(obj["count"]); okC && int(c) > totalCount {
			totalCount = int(c)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range results {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			rec, row, u := wave2dRetailEtsyListingRecord(m, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dRetailAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := fmt.Sprintf("Etsy Listings (%d of %d)", len(recs), totalCount)
		blocks := []string{
			"# " + docTitle,
			formatDeclarativeGFMTable([]string{"Listing ID", "Title", "Price", "SKU", "State"}, rows),
		}
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     docTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dRetailIntPtr(totalCount),
			Returned:  wave2dRetailIntPtr(len(recs)),
			Truncated: wave2dRetailBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	rec, _, listingURL := wave2dRetailEtsyListingRecord(obj, origURL)
	if rec == nil {
		return wave2dRetailFormatSimpleEnvelopeJSON(obj, "etsy", origURL)
	}
	title, _ := rec["title"].(string)
	desc, _ := rec["description"].(string)
	var bullets []string
	if id, _ := rec["listingId"].(string); id != "" {
		bullets = append(bullets, "- **Listing ID**: `"+id+"`")
	}
	if p, _ := rec["price"].(string); p != "" {
		cur, _ := rec["currency"].(string)
		bullets = append(bullets, "- **Price**: "+p+" "+cur)
	}
	if s, _ := rec["sku"].(string); s != "" {
		bullets = append(bullets, "- **SKU**: `"+s+"`")
	}
	if q, _ := rec["quantity"].(string); q != "" {
		bullets = append(bullets, "- **Quantity**: "+q)
	}
	if st, _ := rec["state"].(string); st != "" {
		bullets = append(bullets, "- **State**: "+st)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, listingURL, origURL)
	wave2dRetailAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}, true
}

// ── #135 Kroger v1 JSON Formatter ─────────────────────────────────────────────────────────────────

func wave2dRetailKrogerRecord(m map[string]any) (map[string]any, []string) {
	pid := wave2dRetailPlain(m["productId"], 64)
	desc := wave2dRetailPlain(m["description"], 240)
	if desc == "" || wave2dRetailIsNegativeTitle(desc) || (pid == "" && m["upc"] == nil && m["items"] == nil) {
		return nil, nil
	}
	gtin := NormalizeStrictGTIN(jsonScalarToString(m["upc"]))
	brand := wave2dRetailPlain(m["brand"], 120)
	var price, promo, size string
	if items, okI := m["items"].([]any); okI && len(items) > 0 {
		if first, okF := items[0].(map[string]any); okF {
			size = wave2dRetailPlain(first["size"], 64)
			if pMap, okP := first["price"].(map[string]any); okP {
				reg, _ := wave2dRetailFormatPrice(pMap["regular"], "USD")
				pr, _ := wave2dRetailFormatPrice(pMap["promo"], "USD")
				price = reg
				promo = pr
			}
		}
	}

	rec := map[string]any{
		"source":      "kroger",
		"description": desc,
	}
	if pid != "" {
		rec["productId"] = pid
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if size != "" {
		rec["size"] = size
	}
	if promo != "" {
		rec["price"] = promo
		rec["currency"] = "USD"
		if price != "" && price != promo {
			rec["regularPrice"] = price
		}
	} else if price != "" {
		rec["price"] = price
		rec["currency"] = "USD"
	}

	effPrice := wave2dRetailFirstNonEmpty(promo, price)
	priceCell := "-"
	if effPrice != "" {
		priceCell = effPrice + " USD"
	}
	row := []string{
		wave2dRetailFirstNonEmpty(pid, "-"),
		desc,
		wave2dRetailFirstNonEmpty(brand, "-"),
		wave2dRetailFirstNonEmpty(size, "-"),
		priceCell,
		wave2dRetailFirstNonEmpty(gtin, "-"),
	}
	return rec, row
}

func wave2dRetailFormatKrogerJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dRetailIsGenericJSONError(obj) {
		return nil, false
	}

	if dataArr, okArr := obj["data"].([]any); okArr {
		if len(dataArr) == 0 {
			return nil, false
		}
		totalCount := len(dataArr)
		if meta, okM := obj["meta"].(map[string]any); okM {
			if pag, okP := meta["pagination"].(map[string]any); okP {
				if t, okT := wave2dRetailParseFloat(pag["total"]); okT && int(t) > totalCount {
					totalCount = int(t)
				}
			}
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range dataArr {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			rec, row := wave2dRetailKrogerRecord(m)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := fmt.Sprintf("Kroger Products (%d of %d)", len(recs), totalCount)
		if len(recs) == 1 {
			if d, _ := recs[0]["description"].(string); d != "" {
				docTitle = d
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(docTitle),
			formatDeclarativeGFMTable([]string{"Product ID", "Description", "Brand", "Size", "Price", "GTIN"}, rows),
		}
		trunc := totalCount > len(recs)
		var links []string
		seen := make(map[string]bool)
		wave2dRetailAddLink(&links, seen, origURL, "")
		doc := &DeclarativeFormattedDoc{
			Title:     docTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dRetailIntPtr(totalCount),
			Returned:  wave2dRetailIntPtr(len(recs)),
			Truncated: wave2dRetailBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	target := obj
	if dataObj, okD := obj["data"].(map[string]any); okD && dataObj != nil {
		target = dataObj
	}
	rec, _ := wave2dRetailKrogerRecord(target)
	if rec == nil {
		return wave2dRetailFormatSimpleEnvelopeJSON(obj, "kroger", origURL)
	}
	title, _ := rec["description"].(string)
	var bullets []string
	if pid, _ := rec["productId"].(string); pid != "" {
		bullets = append(bullets, "- **Product ID**: `"+pid+"`")
	}
	if b, _ := rec["brand"].(string); b != "" {
		bullets = append(bullets, "- **Brand**: "+b)
	}
	if sz, _ := rec["size"].(string); sz != "" {
		bullets = append(bullets, "- **Size**: "+sz)
	}
	if g, _ := rec["gtin"].(string); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if p, _ := rec["price"].(string); p != "" {
		bullets = append(bullets, "- **Price**: "+p+" USD")
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dRetailIntPtr(1),
		Returned:  wave2dRetailIntPtr(1),
		Truncated: wave2dRetailBoolPtr(false),
	}, true
}

// ── Linear XML / Atom / RSS Scanner for #143 & #144 ───────────────────────────────────────────────

func wave2dRetailStripXMLPrologAndHTMLCheck(raw string) (string, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if trimmed == "" || strings.IndexByte(trimmed, '<') < 0 {
		return "", false
	}
	probe := trimmed
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	low := asciiLowerExtractString(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return "", false
	}
	if strings.Contains(low, "<title>404") || strings.Contains(low, "page not found") ||
		strings.Contains(low, "access denied") || strings.Contains(low, "scheduled maintenance") {
		if !strings.Contains(low, "<item>") && !strings.Contains(low, "<entry>") && !strings.Contains(low, "<url>") {
			return "", false
		}
	}
	return trimmed, true
}

func wave2dRetailDecodeXMLText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "<![CDATA[") && strings.HasSuffix(s, "]]>") {
		s = s[9 : len(s)-3]
	}
	s = strings.ReplaceAll(s, "<![CDATA[", "")
	s = strings.ReplaceAll(s, "]]>", "")
	s = stdhtml.UnescapeString(s)
	s = wave2dRetailRxHTMLTag.ReplaceAllString(s, " ")
	return SanitizeSchemaPlainField(s, 1200)
}

func wave2dRetailParseXMLAttrs(attrRaw string) map[string]string {
	attrRaw = strings.TrimSpace(attrRaw)
	if attrRaw == "" {
		return nil
	}
	out := make(map[string]string)
	i := 0
	for i < len(attrRaw) {
		for i < len(attrRaw) && (attrRaw[i] == ' ' || attrRaw[i] == '\t' || attrRaw[i] == '\r' || attrRaw[i] == '\n') {
			i++
		}
		if i >= len(attrRaw) {
			break
		}
		ks := i
		for i < len(attrRaw) && attrRaw[i] != '=' && attrRaw[i] != ' ' && attrRaw[i] != '\t' {
			i++
		}
		key := strings.ToLower(strings.TrimSpace(attrRaw[ks:i]))
		for i < len(attrRaw) && (attrRaw[i] == ' ' || attrRaw[i] == '\t') {
			i++
		}
		if i >= len(attrRaw) || attrRaw[i] != '=' {
			continue
		}
		i++ // skip '='
		for i < len(attrRaw) && (attrRaw[i] == ' ' || attrRaw[i] == '\t') {
			i++
		}
		if i >= len(attrRaw) {
			break
		}
		var val string
		if attrRaw[i] == '"' || attrRaw[i] == '\'' {
			q := attrRaw[i]
			i++
			vs := i
			for i < len(attrRaw) && attrRaw[i] != q {
				i++
			}
			val = attrRaw[vs:i]
			if i < len(attrRaw) {
				i++
			}
		} else {
			vs := i
			for i < len(attrRaw) && attrRaw[i] != ' ' && attrRaw[i] != '\t' {
				i++
			}
			val = attrRaw[vs:i]
		}
		if key != "" {
			out[key] = stdhtml.UnescapeString(val)
		}
	}
	return out
}

func wave2dRetailExtractXMLBlocks(xmlStr, tagName string, maxBlocks int) []string {
	openPrefix := "<" + tagName
	closeTag := "</" + tagName + ">"
	low := asciiLowerExtractString(xmlStr)
	openLow := strings.ToLower(openPrefix)
	closeLow := strings.ToLower(closeTag)

	var blocks []string
	pos := 0
	for pos < len(xmlStr) && len(blocks) < maxBlocks {
		idx := strings.Index(low[pos:], openLow)
		if idx < 0 {
			break
		}
		start := pos + idx
		afterName := start + len(openLow)
		if afterName >= len(xmlStr) {
			break
		}
		nextCh := xmlStr[afterName]
		if nextCh != '>' && nextCh != ' ' && nextCh != '\t' && nextCh != '\r' && nextCh != '\n' && nextCh != '/' {
			pos = afterName
			continue
		}
		tagEnd := strings.IndexByte(xmlStr[afterName:], '>')
		if tagEnd < 0 {
			break
		}
		bodyStart := afterName + tagEnd + 1
		if xmlStr[bodyStart-2] == '/' {
			pos = bodyStart
			continue
		}
		cIdx := strings.Index(low[bodyStart:], closeLow)
		if cIdx < 0 {
			break
		}
		bodyEnd := bodyStart + cIdx
		blocks = append(blocks, xmlStr[bodyStart:bodyEnd])
		pos = bodyEnd + len(closeLow)
	}
	return blocks
}

func wave2dRetailXMLTagText(block string, tagNames ...string) string {
	low := asciiLowerExtractString(block)
	for _, tn := range tagNames {
		tnLow := strings.ToLower(tn)
		openPrefix := "<" + tnLow
		closeTag := "</" + tnLow + ">"
		pos := 0
		for pos < len(block) {
			idx := strings.Index(low[pos:], openPrefix)
			if idx < 0 {
				break
			}
			start := pos + idx
			after := start + len(openPrefix)
			if after >= len(block) {
				break
			}
			nc := block[after]
			if nc != '>' && nc != ' ' && nc != '\t' && nc != '\r' && nc != '\n' && nc != '/' {
				pos = after
				continue
			}
			gt := strings.IndexByte(block[after:], '>')
			if gt < 0 {
				break
			}
			bodyStart := after + gt + 1
			if block[bodyStart-2] == '/' {
				pos = bodyStart
				continue
			}
			cIdx := strings.Index(low[bodyStart:], closeTag)
			if cIdx < 0 {
				break
			}
			val := wave2dRetailDecodeXMLText(block[bodyStart : bodyStart+cIdx])
			if val != "" {
				return val
			}
			pos = bodyStart + cIdx + len(closeTag)
		}
	}
	return ""
}

func wave2dRetailXMLHeaderTagText(xmlStr string, firstBlockTag string, tagNames ...string) string {
	low := asciiLowerExtractString(xmlStr)
	limit := len(xmlStr)
	if idx := strings.Index(low, "<"+strings.ToLower(firstBlockTag)); idx > 0 {
		limit = idx
	}
	if limit > 32768 {
		limit = 32768
	}
	return wave2dRetailXMLTagText(xmlStr[:limit], tagNames...)
}

func wave2dRetailXMLAtomLink(block string) string {
	low := asciiLowerExtractString(block)
	pos := 0
	var fallbackHref string
	for pos < len(block) {
		idx := strings.Index(low[pos:], "<link")
		if idx < 0 {
			break
		}
		start := pos + idx
		after := start + 5
		if after >= len(block) {
			break
		}
		nc := block[after]
		if nc != '>' && nc != ' ' && nc != '\t' && nc != '\r' && nc != '\n' && nc != '/' {
			pos = after
			continue
		}
		gt := strings.IndexByte(block[after:], '>')
		if gt < 0 {
			break
		}
		attrStr := block[after : after+gt]
		attrs := wave2dRetailParseXMLAttrs(attrStr)
		if href := strings.TrimSpace(attrs["href"]); href != "" {
			rel := strings.ToLower(strings.TrimSpace(attrs["rel"]))
			if rel == "" || rel == "alternate" {
				return href
			}
			if fallbackHref == "" {
				fallbackHref = href
			}
		} else if !strings.HasSuffix(strings.TrimSpace(attrStr), "/") {
			if cIdx := strings.Index(low[after+gt+1:], "</link>"); cIdx >= 0 {
				if txt := wave2dRetailDecodeXMLText(block[after+gt+1 : after+gt+1+cIdx]); txt != "" {
					return txt
				}
			}
		}
		pos = after + gt + 1
	}
	return fallbackHref
}

// ── #143 Google Shopping Merchant Feed XML Formatter ──────────────────────────────────────────────

func wave2dRetailFormatGoogleShoppingXML(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	xmlStr, ok := wave2dRetailStripXMLPrologAndHTMLCheck(rawBody)
	if !ok {
		return nil, false
	}
	low := asciiLowerExtractString(xmlStr)
	// Reject SAP RMK or job feeds masquerading under /feeds/*.xml
	if strings.Contains(low, "<g:employer>") || strings.Contains(low, "<g:job_title>") {
		return nil, false
	}
	isAtom := strings.Contains(low, "<feed") && strings.Contains(low, "<entry")
	isRSS := (strings.Contains(low, "<rss") || strings.Contains(low, "<rdf:rdf")) && strings.Contains(low, "<item")
	if !isAtom && !isRSS {
		return nil, false
	}
	hasGoogleNs := strings.Contains(low, "base.google.com/ns/1.0") ||
		strings.Contains(low, "<g:id") ||
		strings.Contains(low, "<g:price") ||
		strings.Contains(low, "<g:gtin") ||
		strings.Contains(low, "<g:availability") ||
		strings.Contains(low, "<g:mpn")
	if !hasGoogleNs {
		return nil, false
	}

	blockTag := "item"
	if isAtom {
		blockTag = "entry"
	}
	blocks := wave2dRetailExtractXMLBlocks(xmlStr, blockTag, 250)
	if len(blocks) == 0 {
		return nil, false
	}

	feedTitle := wave2dRetailFirstNonEmpty(
		wave2dRetailXMLHeaderTagText(xmlStr, blockTag, "title"),
		"Google Merchant Center Product Feed",
	)
	if wave2dRetailIsNegativeTitle(feedTitle) {
		return nil, false
	}

	totalCount := len(blocks)
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, origURL, "")

	for _, blk := range blocks {
		if len(recs) >= wave2dRetailMaxRecords {
			break
		}
		gid := SanitizeSchemaPlainField(wave2dRetailFirstNonEmpty(
			wave2dRetailXMLTagText(blk, "g:id"),
			wave2dRetailXMLTagText(blk, "id"),
		), 80)
		title := SanitizeSchemaPlainField(wave2dRetailFirstNonEmpty(
			wave2dRetailXMLTagText(blk, "g:title"),
			wave2dRetailXMLTagText(blk, "title"),
		), 200)
		if title == "" || wave2dRetailIsNegativeTitle(title) {
			continue
		}
		link := SanitizeSchemaHTTPSURL(wave2dRetailFirstNonEmpty(
			wave2dRetailXMLTagText(blk, "g:link"),
			wave2dRetailXMLAtomLink(blk),
		), origURL)
		priceRaw := wave2dRetailXMLTagText(blk, "g:price")
		saleRaw := wave2dRetailXMLTagText(blk, "g:sale_price")
		priceVal, priceCur := wave2dRetailFormatPrice(priceRaw, "USD")
		saleVal, saleCur := wave2dRetailFormatPrice(saleRaw, priceCur)
		avail := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "g:availability"), 48)
		brand := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "g:brand"), 100)
		gtin := NormalizeStrictGTIN(wave2dRetailXMLTagText(blk, "g:gtin"))
		mpn := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "g:mpn"), 80)
		cond := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "g:condition"), 40)
		imgLink := SanitizeSchemaHTTPSURL(wave2dRetailXMLTagText(blk, "g:image_link"), origURL)
		desc := SanitizeSchemaPlainField(wave2dRetailFirstNonEmpty(
			wave2dRetailXMLTagText(blk, "g:description"),
			wave2dRetailXMLTagText(blk, "description"),
			wave2dRetailXMLTagText(blk, "summary"),
		), 320)

		rec := map[string]any{
			"source": "google-shopping-feed",
			"title":  title,
		}
		if gid != "" {
			rec["id"] = gid
		}
		if link != "" {
			rec["url"] = link
			wave2dRetailAddLink(&links, seen, link, origURL)
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if priceVal != "" {
			rec["price"] = priceVal
			rec["currency"] = priceCur
		} else if priceRaw != "" {
			rec["priceRaw"] = SanitizeSchemaPlainField(priceRaw, 40)
		}
		if saleVal != "" {
			rec["salePrice"] = saleVal
			rec["saleCurrency"] = saleCur
		}
		if avail != "" {
			rec["availability"] = avail
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if mpn != "" {
			rec["mpn"] = mpn
		}
		if cond != "" {
			rec["condition"] = cond
		}
		if imgLink != "" {
			rec["image"] = imgLink
		}
		if desc != "" {
			rec["description"] = desc
		}

		priceCell := "-"
		if saleVal != "" {
			priceCell = saleVal + " " + saleCur
		} else if priceVal != "" {
			priceCell = priceVal + " " + priceCur
		} else if priceRaw != "" {
			priceCell = SanitizeSchemaPlainField(priceRaw, 40)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2dRetailFirstNonEmpty(gid, "-"),
			title,
			wave2dRetailFirstNonEmpty(brand, "-"),
			priceCell,
			wave2dRetailFirstNonEmpty(avail, "-"),
			wave2dRetailFirstNonEmpty(gtin, "-"),
		})
	}

	if len(recs) == 0 {
		return nil, false
	}
	trunc := totalCount > len(recs)
	mdBlocks := []string{
		"# " + escapeDeclMarkdownBrackets(feedTitle),
		fmt.Sprintf("- **Returned**: %d of %d products", len(recs), totalCount),
		formatDeclarativeGFMTable([]string{"ID", "Title", "Brand", "Price", "Availability", "GTIN"}, rows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     feedTitle,
		Markdown:  strings.Join(mdBlocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2dRetailIntPtr(totalCount),
		Returned:  wave2dRetailIntPtr(len(recs)),
		Truncated: wave2dRetailBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #144 Storefront Product Feed Discovery XML/Atom/Sitemap Formatter ──────────────────────────────

func wave2dRetailFormatProductFeedDiscoveryXML(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	xmlStr, ok := wave2dRetailStripXMLPrologAndHTMLCheck(rawBody)
	if !ok {
		return nil, false
	}
	low := asciiLowerExtractString(xmlStr)
	// Reject SAP RMK or job feeds masquerading under /feed/ or /feeds/*.xml
	if strings.Contains(low, "<g:employer>") || strings.Contains(low, "<g:job_title>") {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	wave2dRetailAddLink(&links, seen, origURL, "")

	var feedTitle string
	var totalCount int

	switch {
	case strings.Contains(low, "<urlset") && strings.Contains(low, "<url"):
		// 1. Sitemap format (/sitemap_products_*.xml)
		blocks := wave2dRetailExtractXMLBlocks(xmlStr, "url", 250)
		if len(blocks) == 0 {
			return nil, false
		}
		totalCount = len(blocks)
		feedTitle = "Product Sitemap Feed"
		if u, err := url.Parse(origURL); err == nil && u.Hostname() != "" {
			feedTitle = u.Hostname() + " Product Sitemap"
		}
		for _, blk := range blocks {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			loc := SanitizeSchemaHTTPSURL(wave2dRetailXMLTagText(blk, "loc"), origURL)
			if loc == "" {
				continue
			}
			imgTitle := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "image:title"), 200)
			imgLoc := SanitizeSchemaHTTPSURL(wave2dRetailXMLTagText(blk, "image:loc"), origURL)
			lastmod := wave2dRetailNormalizeDate(wave2dRetailXMLTagText(blk, "lastmod"))
			title := imgTitle
			if title == "" {
				if lu, err := url.Parse(loc); err == nil {
					segs := splitNonEmptyEscapedSegments(lu.Path)
					if len(segs) > 0 {
						title = SanitizeSchemaPlainField(segs[len(segs)-1], 140)
					}
				}
			}
			if title == "" {
				title = loc
			}
			rec := map[string]any{
				"source": "product-feed-discovery",
				"format": "sitemap",
				"title":  title,
				"url":    loc,
			}
			if lastmod != "" {
				rec["lastmod"] = lastmod
			}
			if imgLoc != "" {
				rec["image"] = imgLoc
			}
			wave2dRetailAddLink(&links, seen, loc, origURL)
			recs = append(recs, rec)
			rows = append(rows, []string{title, loc, wave2dRetailFirstNonEmpty(lastmod, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		trunc := totalCount > len(recs)
		mdBlocks := []string{
			"# " + escapeDeclMarkdownBrackets(feedTitle),
			fmt.Sprintf("- **Returned**: %d of %d sitemap product URLs", len(recs), totalCount),
			formatDeclarativeGFMTable([]string{"Product", "URL", "Last Modified"}, rows),
		}
		doc := &DeclarativeFormattedDoc{
			Title:     feedTitle,
			Markdown:  strings.Join(mdBlocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dRetailIntPtr(totalCount),
			Returned:  wave2dRetailIntPtr(len(recs)),
			Truncated: wave2dRetailBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true

	case strings.Contains(low, "<feed") && strings.Contains(low, "<entry"):
		// 2. Atom format (/products.atom)
		blocks := wave2dRetailExtractXMLBlocks(xmlStr, "entry", 250)
		if len(blocks) == 0 {
			return nil, false
		}
		totalCount = len(blocks)
		feedTitle = wave2dRetailFirstNonEmpty(
			wave2dRetailXMLHeaderTagText(xmlStr, "entry", "title"),
			"Storefront Atom Product Feed",
		)
		if wave2dRetailIsNegativeTitle(feedTitle) {
			return nil, false
		}
		for _, blk := range blocks {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			title := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "title"), 200)
			if title == "" || wave2dRetailIsNegativeTitle(title) {
				continue
			}
			id := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "id"), 120)
			link := SanitizeSchemaHTTPSURL(wave2dRetailXMLAtomLink(blk), origURL)
			updated := wave2dRetailNormalizeDate(wave2dRetailFirstNonEmpty(
				wave2dRetailXMLTagText(blk, "updated"),
				wave2dRetailXMLTagText(blk, "published"),
			))
			price, cur := wave2dRetailFormatPrice(wave2dRetailFirstNonEmpty(
				wave2dRetailXMLTagText(blk, "s:price"),
				wave2dRetailXMLTagText(blk, "g:price"),
			), "USD")
			sku := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "s:sku"), 80)
			summary := SanitizeSchemaPlainField(wave2dRetailFirstNonEmpty(
				wave2dRetailXMLTagText(blk, "summary"),
				wave2dRetailXMLTagText(blk, "content"),
			), 300)

			rec := map[string]any{
				"source": "product-feed-discovery",
				"format": "atom",
				"title":  title,
			}
			if id != "" {
				rec["id"] = id
			}
			if link != "" {
				rec["url"] = link
				wave2dRetailAddLink(&links, seen, link, origURL)
			}
			if sku != "" {
				rec["sku"] = sku
			}
			if price != "" {
				rec["price"] = price
				rec["currency"] = cur
			}
			if updated != "" {
				rec["updated"] = updated
			}
			if summary != "" {
				rec["summary"] = summary
			}
			priceCell := "-"
			if price != "" {
				priceCell = price + " " + cur
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dRetailFirstNonEmpty(id, "-"),
				title,
				priceCell,
				wave2dRetailFirstNonEmpty(updated, "-"),
			})
		}

	case (strings.Contains(low, "<rss") || strings.Contains(low, "<rdf:rdf")) && strings.Contains(low, "<item"):
		// 3. RSS 2.0 / RDF format (/feed, /feed/)
		blocks := wave2dRetailExtractXMLBlocks(xmlStr, "item", 250)
		if len(blocks) == 0 {
			return nil, false
		}
		totalCount = len(blocks)
		feedTitle = wave2dRetailFirstNonEmpty(
			wave2dRetailXMLHeaderTagText(xmlStr, "item", "title"),
			"Storefront RSS Feed",
		)
		if wave2dRetailIsNegativeTitle(feedTitle) {
			return nil, false
		}
		for _, blk := range blocks {
			if len(recs) >= wave2dRetailMaxRecords {
				break
			}
			title := SanitizeSchemaPlainField(wave2dRetailXMLTagText(blk, "title"), 200)
			if title == "" || wave2dRetailIsNegativeTitle(title) {
				continue
			}
			link := SanitizeSchemaHTTPSURL(wave2dRetailXMLTagText(blk, "link"), origURL)
			guid := SanitizeSchemaPlainField(wave2dRetailFirstNonEmpty(
				wave2dRetailXMLTagText(blk, "g:id"),
				wave2dRetailXMLTagText(blk, "guid"),
			), 120)
			pubDate := wave2dRetailNormalizeDate(wave2dRetailXMLTagText(blk, "pubdate"))
			price, cur := wave2dRetailFormatPrice(wave2dRetailXMLTagText(blk, "g:price"), "USD")
			desc := SanitizeSchemaPlainField(wave2dRetailFirstNonEmpty(
				wave2dRetailXMLTagText(blk, "description"),
				wave2dRetailXMLTagText(blk, "content:encoded"),
			), 300)

			rec := map[string]any{
				"source": "product-feed-discovery",
				"format": "rss",
				"title":  title,
			}
			if guid != "" {
				rec["id"] = guid
			}
			if link != "" {
				rec["url"] = link
				wave2dRetailAddLink(&links, seen, link, origURL)
			}
			if price != "" {
				rec["price"] = price
				rec["currency"] = cur
			}
			if pubDate != "" {
				rec["publishedAt"] = pubDate
			}
			if desc != "" {
				rec["description"] = desc
			}
			priceCell := "-"
			if price != "" {
				priceCell = price + " " + cur
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dRetailFirstNonEmpty(guid, "-"),
				title,
				priceCell,
				wave2dRetailFirstNonEmpty(pubDate, "-"),
			})
		}

	default:
		return nil, false
	}

	if len(recs) == 0 {
		return nil, false
	}
	trunc := totalCount > len(recs)
	mdBlocks := []string{
		"# " + escapeDeclMarkdownBrackets(feedTitle),
		fmt.Sprintf("- **Returned**: %d of %d feed entries", len(recs), totalCount),
		formatDeclarativeGFMTable([]string{"ID", "Title", "Price", "Date"}, rows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     feedTitle,
		Markdown:  strings.Join(mdBlocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2dRetailIntPtr(totalCount),
		Returned:  wave2dRetailIntPtr(len(recs)),
		Truncated: wave2dRetailBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── Shared HTML Product JSON-LD Helpers ───────────────────────────────────────────────────────────

type wave2dRetailProductLD struct {
	found        bool
	name         string
	description  string
	brand        string
	sku          string
	mpn          string
	partNumber   string
	productID    string
	gtin         string
	price        string
	currency     string
	availability string
	material     string
	color        string
	dimensions   string
	raw          map[string]any
}

func wave2dRetailExtractProductLD(rawHTML string) wave2dRetailProductLD {
	var out wave2dRetailProductLD
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") && !jsonLDHasType(ld, "IndividualProduct") {
			continue
		}
		name := wave2dRetailPlain(ld["name"], 240)
		if name == "" || wave2dRetailIsNegativeTitle(name) {
			continue
		}
		out.found = true
		out.raw = ld
		out.name = name
		out.description = wave2dRetailPlain(ld["description"], 1200)
		out.sku = wave2dRetailPlain(ld["sku"], 64)
		out.mpn = wave2dRetailPlain(ld["mpn"], 64)
		out.partNumber = wave2dRetailPlain(ld["partNumber"], 64)
		out.productID = wave2dRetailPlain(ld["productID"], 64)
		out.material = wave2dRetailPlain(ld["material"], 120)
		out.color = wave2dRetailPlain(ld["color"], 80)

		for _, gKey := range []string{"gtin13", "gtin12", "gtin14", "gtin8", "gtin"} {
			if g := NormalizeStrictGTIN(jsonScalarToString(ld[gKey])); g != "" {
				out.gtin = g
				break
			}
		}
		switch b := ld["brand"].(type) {
		case string:
			out.brand = SanitizeSchemaPlainField(b, 120)
		case map[string]any:
			out.brand = wave2dRetailPlain(b["name"], 120)
		}

		var dimParts []string
		for _, dk := range []string{"width", "height", "depth", "weight"} {
			if v := ld[dk]; v != nil {
				switch tv := v.(type) {
				case map[string]any:
					val := wave2dRetailPlain(tv["value"], 32)
					unit := wave2dRetailPlain(tv["unitText"], 24)
					if unit == "" {
						unit = wave2dRetailPlain(tv["unitCode"], 24)
					}
					if val != "" {
						dimParts = append(dimParts, dk+": "+strings.TrimSpace(val+" "+unit))
					}
				default:
					if val := wave2dRetailPlain(tv, 48); val != "" {
						dimParts = append(dimParts, dk+": "+val)
					}
				}
			}
		}
		if len(dimParts) > 0 {
			out.dimensions = strings.Join(dimParts, ", ")
		}

		parseOffer := func(o map[string]any) {
			if out.price == "" {
				cur := wave2dRetailNormalizeCurrency(o["priceCurrency"], "USD")
				p, c := wave2dRetailFormatPrice(o["price"], cur)
				if p == "" {
					p, c = wave2dRetailFormatPrice(o["lowPrice"], cur)
				}
				if p != "" {
					out.price = p
					out.currency = c
				}
			}
			if out.availability == "" {
				out.availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if om, okO := elem.(map[string]any); okO {
					parseOffer(om)
					if out.price != "" {
						break
					}
				}
			}
		}
		break
	}
	return out
}

func wave2dRetailExtractWebPageFallbackHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	var ldName, ldID, ldDesc string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 16) {
		if jsonLDHasType(ld, "WebPage") || jsonLDHasType(ld, "ItemPage") {
			n := wave2dRetailPlain(ld["name"], 240)
			if n != "" && !wave2dRetailIsNegativeTitle(n) && !wave2dRetailIsGenericTitle(n) {
				ldName = n
				ldID = wave2dRetailPlain(ld["identifier"], 96)
				ldDesc = wave2dRetailPlain(ld["description"], 1000)
				break
			}
		}
	}
	if ldName == "" || (ldID == "" && ldDesc == "") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2dRetailMaxHTMLBytes)
	var paras []string
	for _, p := range doc.Select("main p, section p, p", 8) {
		txt := SanitizeSchemaPlainField(p.Text(), 600)
		if len(txt) >= 12 {
			paras = append(paras, txt)
		}
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(ldName)}
	if ldID != "" {
		blocks = append(blocks, "- **Identifier**: `"+ldID+"`")
	}
	if ldDesc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ldDesc))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": source,
		"name":   ldName,
		"url":    baseURL,
	}
	if ldID != "" {
		rec["identifier"] = ldID
	}
	if ldDesc != "" {
		rec["description"] = ldDesc
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ldName,
		Description: ldDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}
}

func wave2dRetailExtractSpecRows(doc *HTMLDoc, includeMicroCenter bool) ([][]string, []map[string]any) {
	var specRows [][]string
	var specRecs []map[string]any
	seen := make(map[string]bool)
	addSpec := func(k, v string) {
		k = SanitizeSchemaPlainField(k, 100)
		v = SanitizeSchemaPlainField(v, 400)
		if k == "" || v == "" || len(k) > 80 {
			return
		}
		lk := strings.ToLower(k)
		if seen[lk] {
			return
		}
		seen[lk] = true
		specRows = append(specRows, []string{k, v})
		if len(specRecs) < wave2dRetailMaxRecords-1 {
			specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
		}
	}

	if includeMicroCenter {
		for _, sb := range doc.Select("div.spec-body", 40) {
			if sb.node != nil {
				var parts []string
				for _, ch := range sb.node.children {
					if ch.kind == nodeElementDOM {
						txt := SanitizeSchemaPlainField((&HTMLNode{node: ch}).Text(), 400)
						if txt != "" {
							parts = append(parts, txt)
						}
					}
				}
				if len(parts) >= 2 {
					addSpec(parts[0], parts[1])
					continue
				}
			}
			if m := wave2dRetailRxSpecKVColon.FindStringSubmatch(SanitizeSchemaPlainField(sb.Text(), 480)); len(m) >= 3 {
				addSpec(m[1], m[2])
			}
		}
	}

	if len(specRows) == 0 {
		for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table", "table.specs", "table"} {
			tbl := doc.First(sel)
			if tbl == nil {
				continue
			}
			for _, r := range tbl.TableRows() {
				if len(r) >= 2 && r[0] != "" && r[1] != "" {
					addSpec(r[0], r[1])
				}
			}
			if len(specRows) > 0 {
				break
			}
		}
	}
	if len(specRows) == 0 {
		dl := doc.DLMap("dl")
		keys := make([]string, 0, len(dl))
		for k := range dl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			addSpec(k, dl[k])
		}
	}
	return specRows, specRecs
}

func wave2dRetailBuildProductResult(
	source, extractorID, baseURL string,
	ld wave2dRetailProductLD,
	specRows [][]string,
	specRecs []map[string]any,
	extraBullets []string,
) *DeclarativePostFetchResult {
	bullets := append([]string(nil), extraBullets...)
	if ld.brand != "" {
		bullets = append(bullets, "- **Brand**: "+ld.brand)
	}
	if ld.sku != "" {
		bullets = append(bullets, "- **SKU**: `"+ld.sku+"`")
	}
	if ld.mpn != "" && ld.mpn != ld.sku {
		bullets = append(bullets, "- **MPN**: `"+ld.mpn+"`")
	}
	if ld.productID != "" && ld.productID != ld.sku {
		bullets = append(bullets, "- **Product ID**: `"+ld.productID+"`")
	}
	if ld.gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+ld.gtin+"`")
	}
	if ld.price != "" {
		bullets = append(bullets, "- **Price**: "+ld.price+" "+ld.currency)
	}
	if ld.availability != "" {
		bullets = append(bullets, "- **Availability**: "+ld.availability)
	}
	if ld.material != "" {
		bullets = append(bullets, "- **Material**: "+ld.material)
	}
	if ld.color != "" {
		bullets = append(bullets, "- **Color**: "+ld.color)
	}
	if ld.dimensions != "" {
		bullets = append(bullets, "- **Dimensions**: "+ld.dimensions)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(ld.name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if ld.description != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ld.description))
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, specRows))
	}

	prodRec := map[string]any{
		"source": source,
		"type":   "product",
		"name":   ld.name,
		"url":    baseURL,
	}
	if ld.brand != "" {
		prodRec["brand"] = ld.brand
	}
	if ld.sku != "" {
		prodRec["sku"] = ld.sku
	}
	if ld.mpn != "" {
		prodRec["mpn"] = ld.mpn
	}
	if ld.productID != "" {
		prodRec["productID"] = ld.productID
	}
	if ld.gtin != "" {
		prodRec["gtin"] = ld.gtin
	}
	if ld.price != "" {
		prodRec["price"] = ld.price
		prodRec["currency"] = ld.currency
	}
	if ld.availability != "" {
		prodRec["availability"] = ld.availability
	}
	if ld.material != "" {
		prodRec["material"] = ld.material
	}
	if ld.color != "" {
		prodRec["color"] = ld.color
	}
	if ld.dimensions != "" {
		prodRec["dimensions"] = ld.dimensions
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2dRetailMaxRecords {
		recs = recs[:wave2dRetailMaxRecords]
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ld.name,
		Description: ld.description,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     recs,
		Total:       wave2dRetailIntPtr(totalRecs),
		Returned:    wave2dRetailIntPtr(len(recs)),
		Truncated:   wave2dRetailBoolPtr(totalRecs > len(recs)),
	}
}

// ── #137 Home Depot / Lowe's HTML Mode (JSON-LD Product/ProductGroup ONLY) ────────────────────────

func wave2dRetailRunHomeDepotLowesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if !ld.found {
		return nil
	}
	return wave2dRetailBuildProductResult("home-depot-lowes", extractorID, ctx.baseURL, ld, nil, nil, nil)
}

// ── #139 Electronics Retail Specs HTML Mode ───────────────────────────────────────────────────────

func wave2dRetailRunElectronicsSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)
	specRows, specRecs := wave2dRetailExtractSpecRows(doc, true)
	if ld.found {
		return wave2dRetailBuildProductResult("electronics-retail-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	if len(specRows) > 0 {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || wave2dRetailIsNegativeTitle(title) || wave2dRetailIsGenericTitle(title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
		return wave2dRetailBuildProductResult("electronics-retail-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "electronics-retail-specs")
}

// ── #140 Home Goods JSON-LD HTML Mode ─────────────────────────────────────────────────────────────

func wave2dRetailRunHomeGoodsJSONLDHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if ld.found {
		return wave2dRetailBuildProductResult("home-goods-jsonld", extractorID, ctx.baseURL, ld, nil, nil, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "home-goods-jsonld")
}

// ── #141 Auto Parts Fitment HTML Mode ─────────────────────────────────────────────────────────────

type wave2dRetailVehicleFitment struct {
	Year     string `json:"year,omitempty"`
	Make     string `json:"make,omitempty"`
	Model    string `json:"model,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Submodel string `json:"submodel,omitempty"`
}

func (f wave2dRetailVehicleFitment) isPopulated() bool {
	return f.Year != "" || f.Make != "" || f.Model != "" || f.Engine != ""
}

func (f wave2dRetailVehicleFitment) toMap() map[string]any {
	m := make(map[string]any, 5)
	if f.Year != "" {
		m["year"] = f.Year
	}
	if f.Make != "" {
		m["make"] = f.Make
	}
	if f.Model != "" {
		m["model"] = f.Model
	}
	if f.Engine != "" {
		m["engine"] = f.Engine
	}
	if f.Submodel != "" {
		m["submodel"] = f.Submodel
	}
	return m
}

func wave2dRetailExtractVehicleFromMap(vm map[string]any) wave2dRetailVehicleFitment {
	var f wave2dRetailVehicleFitment
	if vm == nil {
		return f
	}
	yr := wave2dRetailPlain(vm["vehicleModelDate"], 16)
	if yr == "" {
		yr = wave2dRetailPlain(vm["year"], 16)
	}
	if wave2dRetailRxYear4.MatchString(yr) {
		f.Year = yr
	}
	switch mk := vm["manufacturer"].(type) {
	case string:
		f.Make = SanitizeSchemaPlainField(mk, 80)
	case map[string]any:
		f.Make = wave2dRetailPlain(mk["name"], 80)
	}
	if f.Make == "" {
		switch br := vm["brand"].(type) {
		case string:
			f.Make = SanitizeSchemaPlainField(br, 80)
		case map[string]any:
			f.Make = wave2dRetailPlain(br["name"], 80)
		}
	}
	switch md := vm["model"].(type) {
	case string:
		f.Model = SanitizeSchemaPlainField(md, 80)
	case map[string]any:
		f.Model = wave2dRetailPlain(md["name"], 80)
	}
	switch eng := vm["vehicleEngine"].(type) {
	case string:
		f.Engine = SanitizeSchemaPlainField(eng, 120)
	case map[string]any:
		f.Engine = wave2dRetailPlain(eng["name"], 120)
	}
	f.Submodel = wave2dRetailPlain(vm["vehicleConfiguration"], 80)
	return f
}

func wave2dRetailRunAutoPartsFitmentHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)

	var fitments []wave2dRetailVehicleFitment
	var propFit wave2dRetailVehicleFitment
	var propPartSKU string

	if ld.found && ld.raw != nil {
		for _, relKey := range []string{"isRelatedTo", "isAccessoryOrSparePartFor"} {
			switch rv := ld.raw[relKey].(type) {
			case map[string]any:
				if f := wave2dRetailExtractVehicleFromMap(rv); f.isPopulated() {
					fitments = append(fitments, f)
				}
			case []any:
				for _, el := range rv {
					if len(fitments) >= wave2dRetailMaxRecords-1 {
						break
					}
					if em, okE := el.(map[string]any); okE {
						if f := wave2dRetailExtractVehicleFromMap(em); f.isPopulated() {
							fitments = append(fitments, f)
						}
					}
				}
			}
		}

		if props, okP := ld.raw["additionalProperty"].([]any); okP {
			for _, el := range props {
				pm, okPM := el.(map[string]any)
				if !okPM {
					continue
				}
				pk := strings.ToLower(wave2dRetailPlain(pm["name"], 64))
				pv := wave2dRetailPlain(pm["value"], 120)
				if pk == "" || pv == "" {
					continue
				}
				switch pk {
				case "year", "vehiclemodeldate":
					if wave2dRetailRxYear4.MatchString(pv) {
						propFit.Year = pv
					}
				case "make", "manufacturer":
					propFit.Make = pv
				case "model":
					propFit.Model = pv
				case "engine", "vehicleengine":
					propFit.Engine = pv
				case "submodel", "trim":
					propFit.Submodel = pv
				case "sku", "part", "partnumber", "part_number":
					if propPartSKU == "" {
						propPartSKU = pv
					}
				}
			}
		}
	}

	if ld.sku == "" {
		ld.sku = wave2dRetailFirstNonEmpty(ld.partNumber, ld.mpn, propPartSKU)
	}

	if propFit.isPopulated() {
		if len(fitments) == 0 {
			fitments = append(fitments, propFit)
		} else {
			if fitments[0].Year == "" {
				fitments[0].Year = propFit.Year
			}
			if fitments[0].Make == "" {
				fitments[0].Make = propFit.Make
			}
			if fitments[0].Model == "" {
				fitments[0].Model = propFit.Model
			}
			if fitments[0].Engine == "" {
				fitments[0].Engine = propFit.Engine
			} else if propFit.Engine != "" && !strings.EqualFold(fitments[0].Engine, propFit.Engine) {
				fitments = append(fitments, propFit)
			}
			if fitments[0].Submodel == "" {
				fitments[0].Submodel = propFit.Submodel
			}
		}
	}

	// HTML fitment table augmentation / fallback
	var tableFitments []wave2dRetailVehicleFitment
	for _, sel := range []string{"section.fitment-table table", "table.fitment", "#fitment table", "table"} {
		tbl := doc.First(sel)
		if tbl == nil {
			continue
		}
		rows := tbl.TableRows()
		if len(rows) < 2 {
			continue
		}
		yearCol, makeCol, modelCol, engCol := -1, -1, -1, -1
		for idx, h := range rows[0] {
			lh := strings.ToLower(strings.TrimSpace(h))
			switch {
			case lh == "year" || strings.Contains(lh, "year"):
				yearCol = idx
			case lh == "make" || strings.Contains(lh, "make"):
				makeCol = idx
			case lh == "model" && !strings.Contains(lh, "sub"):
				modelCol = idx
			case lh == "engine" || strings.Contains(lh, "engine"):
				engCol = idx
			}
		}
		if yearCol < 0 && makeCol < 0 && modelCol < 0 {
			continue
		}
		for _, r := range rows[1:] {
			if len(tableFitments) >= wave2dRetailMaxRecords-1 {
				break
			}
			var tf wave2dRetailVehicleFitment
			if yearCol >= 0 && yearCol < len(r) && wave2dRetailRxYear4.MatchString(strings.TrimSpace(r[yearCol])) {
				tf.Year = strings.TrimSpace(r[yearCol])
			}
			if makeCol >= 0 && makeCol < len(r) {
				tf.Make = SanitizeSchemaPlainField(r[makeCol], 80)
			}
			if modelCol >= 0 && modelCol < len(r) {
				tf.Model = SanitizeSchemaPlainField(r[modelCol], 80)
			}
			if engCol >= 0 && engCol < len(r) {
				tf.Engine = SanitizeSchemaPlainField(r[engCol], 120)
			}
			if tf.isPopulated() {
				tableFitments = append(tableFitments, tf)
			}
		}
		if len(tableFitments) > 0 {
			break
		}
	}

	if len(fitments) == 0 && len(tableFitments) > 0 {
		fitments = tableFitments
	} else if len(fitments) > 0 && len(tableFitments) > 0 {
		seenFit := make(map[string]bool)
		for _, f := range fitments {
			seenFit[strings.ToLower(f.Year+"|"+f.Make+"|"+f.Model+"|"+f.Engine)] = true
		}
		for _, tf := range tableFitments {
			key := strings.ToLower(tf.Year + "|" + tf.Make + "|" + tf.Model + "|" + tf.Engine)
			if !seenFit[key] && len(fitments) < wave2dRetailMaxRecords-1 {
				seenFit[key] = true
				fitments = append(fitments, tf)
			}
		}
	}

	if !ld.found && len(fitments) == 0 {
		return nil
	}
	if !ld.found {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || wave2dRetailIsNegativeTitle(title) || wave2dRetailIsGenericTitle(title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
	}

	var fitRecs []map[string]any
	var fitRows [][]string
	for _, f := range fitments {
		if len(fitRecs) < wave2dRetailMaxRecords-1 {
			fr := f.toMap()
			fr["type"] = "fitment"
			if ld.sku != "" {
				fr["sku"] = ld.sku
			}
			fitRecs = append(fitRecs, fr)
		}
		fitRows = append(fitRows, []string{
			wave2dRetailFirstNonEmpty(f.Year, "-"),
			wave2dRetailFirstNonEmpty(f.Make, "-"),
			wave2dRetailFirstNonEmpty(f.Model, "-"),
			wave2dRetailFirstNonEmpty(f.Engine, "-"),
		})
	}

	res := wave2dRetailBuildProductResult("auto-parts-fitment", extractorID, ctx.baseURL, ld, nil, fitRecs, nil)
	if len(fitments) > 0 && len(res.Records) > 0 {
		res.Records[0]["fitment"] = fitments[0].toMap()
		if ld.partNumber != "" {
			res.Records[0]["partNumber"] = ld.partNumber
		}
		res.Markdown += "\n\n## Vehicle Fitment\n\n" + formatDeclarativeGFMTable(
			[]string{"Year", "Make", "Model", "Engine"},
			fitRows,
		)
	}
	return res
}

// ── #142 Hardware & Farm Specs HTML Mode ──────────────────────────────────────────────────────────

func wave2dRetailExtractHarborFreightApolloLD(rawHTML string) wave2dRetailProductLD {
	var out wave2dRetailProductLD
	if indexFoldASCIIExtract(rawHTML, "__apollo_state__") < 0 {
		return out
	}
	scripts := extractLinearScriptByPredDeclHTML(rawHTML, nil, 1024*1024)
	for _, sc := range scripts {
		idx := indexFoldASCIIExtract(sc, "__apollo_state__")
		if idx < 0 {
			continue
		}
		rawJSON, _, ok := ExtractBalancedJSONAt(sc, idx+len("__APOLLO_STATE__"), 1_000_000)
		if !ok || rawJSON == "" {
			continue
		}
		parsed, okP := decodeJSONWithNumbers([]byte(rawJSON))
		if !okP {
			continue
		}
		stateMap, okM := parsed.(map[string]any)
		if !okM {
			continue
		}
		for k, v := range stateMap {
			if !strings.HasPrefix(k, "SimpleProduct:") && !strings.HasPrefix(k, "ConfigurableProduct:") {
				continue
			}
			pm, okPM := v.(map[string]any)
			if !okPM {
				continue
			}
			name := wave2dRetailPlain(pm["name"], 240)
			if name == "" || wave2dRetailIsNegativeTitle(name) {
				continue
			}
			out.found = true
			out.name = name
			out.sku = wave2dRetailPlain(pm["sku"], 64)
			out.description = wave2dRetailPlain(pm["short_description"], 800)
			if out.description == "" {
				out.description = wave2dRetailPlain(pm["description"], 800)
			}
			if pr, okPR := pm["price_range"].(map[string]any); okPR {
				if mp, okMP := pr["minimum_price"].(map[string]any); okMP {
					if fp, okFP := mp["final_price"].(map[string]any); okFP {
						cur := wave2dRetailNormalizeCurrency(fp["currency"], "USD")
						out.price, out.currency = wave2dRetailFormatPrice(fp["value"], cur)
					}
				}
			}
			if out.price == "" {
				out.price, out.currency = wave2dRetailFormatPrice(pm["price"], "USD")
			}
			if g := NormalizeStrictGTIN(jsonScalarToString(pm["upc"])); g != "" {
				out.gtin = g
			}
			out.brand = wave2dRetailPlain(pm["brand"], 120)
			return out
		}
	}
	return out
}

// wave2dRetailHarborFreightSpecRows reads Harbor Freight's own specification list: the `#productSpecificationsWrap`
// <dl> (DOM order, original label case), else the Product JSON-LD `additionalProperty` PropertyValue list. Product
// pages also embed a "tale of the tape" HERCULES-vs-competitor comparison <table>, which is never this product's spec
// sheet, so the generic first-<table> fallback is only used when no such comparison table is present.
func wave2dRetailHarborFreightSpecRows(doc *HTMLDoc, ld wave2dRetailProductLD) ([][]string, []map[string]any) {
	var specRows [][]string
	var specRecs []map[string]any
	seen := make(map[string]bool)
	addSpec := func(k, v string) {
		k = SanitizeSchemaPlainField(k, 100)
		v = SanitizeSchemaPlainField(v, 400)
		if k == "" || v == "" || len(k) > 80 {
			return
		}
		lk := strings.ToLower(k)
		// The "CA Residents" row is a Prop 65 warning link, not a specification.
		if seen[lk] || lk == "ca residents" || strings.Contains(strings.ToLower(v), "prop 65") {
			return
		}
		seen[lk] = true
		specRows = append(specRows, []string{k, v})
		if len(specRecs) < wave2dRetailMaxRecords-1 {
			specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
		}
	}

	dts := doc.Select("#productSpecificationsWrap dt", 120)
	dds := doc.Select("#productSpecificationsWrap dd", 120)
	if len(dts) > 0 && len(dts) == len(dds) {
		for i := range dts {
			addSpec(dts[i].Text(), dds[i].Text())
		}
	}
	if len(specRows) == 0 && ld.raw != nil {
		if props, ok := ld.raw["additionalProperty"].([]any); ok {
			for i, p := range props {
				if i >= 120 {
					break
				}
				if pm, okP := p.(map[string]any); okP {
					addSpec(wave2dRetailPlain(pm["name"], 100), wave2dRetailPlain(pm["value"], 400))
				}
			}
		}
	}
	if len(specRows) == 0 && doc.First("table.tale-of-tape-table") == nil {
		return wave2dRetailExtractSpecRows(doc, false)
	}
	return specRows, specRecs
}

func wave2dRetailIsHarborFreightHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "harborfreight.com" || h == "www.harborfreight.com"
}

func wave2dRetailRunHardwareFarmSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if !ld.found {
		// A retired/renamed product URL answers HTTP 200 with a site shell whose real 301 lives in
		// `__APOLLO_STATE__`; that shell is not this product and must not be formatted as one.
		if _, _, redirected := classify.ApolloRouteSoftRedirect(ctx.rawHTML); redirected {
			return nil
		}
		ld = wave2dRetailExtractHarborFreightApolloLD(ctx.rawHTML)
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)
	var specRows [][]string
	var specRecs []map[string]any
	if wave2dRetailIsHarborFreightHost(ctx.host) {
		specRows, specRecs = wave2dRetailHarborFreightSpecRows(doc, ld)
	} else {
		specRows, specRecs = wave2dRetailExtractSpecRows(doc, false)
	}
	if ld.found {
		return wave2dRetailBuildProductResult("hardware-farm-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	if len(specRows) > 0 {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || wave2dRetailIsNegativeTitle(title) || wave2dRetailIsGenericTitle(title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
		return wave2dRetailBuildProductResult("hardware-farm-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "hardware-farm-specs")
}
