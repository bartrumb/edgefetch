package extract

import (
	"strings"
)

const (
	wave2dRetailMaxJSONBytes = maxSiteJSONBytes
	wave2dRetailMaxXMLBytes  = 4 * 1024 * 1024
	wave2dRetailMaxHTMLBytes = 512 * 1024
)

// wave2dRetailDSLV2HTMLModes maps every Category P Retail HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 42).
var wave2dRetailDSLV2HTMLModes = map[string]string{
	"home_depot_lowes_html":         "home-depot-lowes",
	"electronics_retail_specs_html": "electronics-retail-specs",
	"home_goods_jsonld_html":        "home-goods-jsonld",
	"auto_parts_fitment_html":       "auto-parts-fitment",
	"hardware_farm_specs_html":      "hardware-farm-specs",
}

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
	// DSL v2 batch 32: all five Category P retail JSON adapters are 100% pure-data dslV2.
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

// IsWave2dRetailTextMode reports whether mode is handled by Wave 2D Category P XML/Atom feed formatters (#143).
func IsWave2dRetailTextMode(mode string) bool {
	return mode == "google_shopping_feed_xml"
}

// FormatWave2dRetailTextDoc formats a Category P XML/Atom/RSS feed payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailTextMode(mode) {
		return nil, false
	}
	if len(rawBody) == 0 || len(rawBody) > wave2dRetailMaxXMLBytes {
		return nil, false
	}
	// DSL v2 batch 32: commerce-social/google-shopping-feed is 100% pure-data dslV2 (P12 XML tree).
	return formatAdapterDSLV2CompanionText("google-shopping-feed", "", rawBody, origURL)
}

// IsWave2dRetailHTMLMode reports whether mode is handled by Wave 2D Category P HTML extractors (#137, #139-142).
func IsWave2dRetailHTMLMode(mode string) bool {
	_, ok := wave2dRetailDSLV2HTMLModes[mode]
	return ok
}

// Wave2dRetailRunHTML executes a Category P HTML extractor via its pure-data dslV2 htmlRoute.
func Wave2dRetailRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2dRetailDSLV2HTMLModes[mode]
	if !ok || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	rawHTML := ctx.rawHTML
	if len(rawHTML) > wave2dRetailMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dRetailMaxHTMLBytes]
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
