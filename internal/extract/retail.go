package extract

import (
	"strings"
)

const (
	retailMaxJSONBytes = maxSiteJSONBytes
	retailMaxXMLBytes  = 4 * 1024 * 1024
	retailMaxHTMLBytes = 512 * 1024
)

// retailDSLV2HTMLModes maps every Retail HTML mode migrated to its adapter's `mode: dsl_v2` htmlRoute.
var retailDSLV2HTMLModes = map[string]string{
	"home_depot_lowes_html":         "home-depot-lowes",
	"electronics_retail_specs_html": "electronics-retail-specs",
	"home_goods_jsonld_html":        "home-goods-jsonld",
	"auto_parts_fitment_html":       "auto-parts-fitment",
	"hardware_farm_specs_html":      "hardware-farm-specs",
}

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsRetailJSONMode reports whether mode is handled by retail JSON formatters.
func IsRetailJSONMode(mode string) bool {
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

// FormatRetailJSONDoc formats a retail API JSON payload into a DeclarativeFormattedDoc.
func FormatRetailJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRetailJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > retailMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	// All five retail JSON adapters are 100% pure-data dslV2.
	switch mode {
	case "bestbuy_json":
		return formatAdapterDSLV2CompanionJSON("bestbuy", []byte(trimmed), origURL)
	case "walmart_json":
		return formatAdapterDSLV2CompanionJSON("walmart", []byte(trimmed), origURL)
	case "ebay_json":
		return formatAdapterDSLV2CompanionJSON("ebay", []byte(trimmed), origURL)
	case "etsy_json":
		return formatAdapterDSLV2CompanionJSON("etsy", []byte(trimmed), origURL)
	case "kroger_json":
		return formatAdapterDSLV2CompanionJSON("kroger", []byte(trimmed), origURL)
	default:
		return nil, false
	}
}

// IsRetailTextMode reports whether mode is handled by retail XML/Atom feed formatters.
func IsRetailTextMode(mode string) bool {
	return mode == "google_shopping_feed_xml"
}

// FormatRetailTextDoc formats a retail XML/Atom/RSS feed payload into a DeclarativeFormattedDoc.
func FormatRetailTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRetailTextMode(mode) {
		return nil, false
	}
	if len(rawBody) == 0 || len(rawBody) > retailMaxXMLBytes {
		return nil, false
	}
	// commerce-social/google-shopping-feed is 100% pure-data dslV2 (P12 XML tree).
	return formatAdapterDSLV2CompanionText("google-shopping-feed", "", rawBody, origURL)
}

// IsRetailHTMLMode reports whether mode is handled by retail HTML extractors.
func IsRetailHTMLMode(mode string) bool {
	_, ok := retailDSLV2HTMLModes[mode]
	return ok
}

// RetailRunHTML executes a retail HTML extractor via its pure-data dslV2 htmlRoute.
func RetailRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := retailDSLV2HTMLModes[mode]
	if !ok || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	rawHTML := ctx.rawHTML
	if len(rawHTML) > retailMaxHTMLBytes {
		rawHTML = rawHTML[:retailMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}
