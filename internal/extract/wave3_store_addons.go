package extract

import (
	"bytes"
)

const (
	wave3StoreMaxJSONBytes = maxSiteJSONBytes
)

// registerBuiltinHTMLModesWave3StoreAddons registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.

func registerBuiltinHTMLModesWave3StoreAddons() {
	for _, mode := range []string{
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
	} {
		registerExternalHTMLModeLazyBuiltin(mode, func(_, _ string, _ func() string, _ string) *DeclarativePostFetchResult {
			return runCompanionNoOpHTML()
		})
	}
	registerDSLV2DispatchHTMLModes(wave3StoreDSLV2Modes)
}

// wave3StoreDSLV2Modes maps the modes that DSL v2 batches 50 and 53 replaced to the adapters that read their pages now.
var wave3StoreDSLV2Modes = map[string]string{
	"shopify_hydrogen_html":            "shopify-hydrogen",
	"recharge_bold_subscriptions_html": "recharge-bold-subscriptions",
	"klaviyo_attentive_forms_html":     "klaviyo-attentive-forms",
	"aftership_tracking_html":          "aftership-tracking-page",
	"branded_tracking_pack_html":       "branded-tracking-pack",
	"gorgias_reamaze_html":             "gorgias-reamaze",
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

// FormatWave3StoreAddonsJSONDoc formats a Category I Store Add-Ons JSON payload into DeclarativeFormattedDoc.
func FormatWave3StoreAddonsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3StoreAddonsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3StoreMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	// Both modes migrated to the adapters' JSON dslV2 routes (PRIMITIVES-RFC P16 headingTemplate). The mode
	// names stay so packs and manifests that still say `uses: legacy/<mode>` validate.
	switch mode {
	case "shopify_filter_apps_json":
		return formatAdapterDSLV2CompanionJSON("shopify-filter-apps", payload, origURL)
	case "rebuy_searchanise_json":
		return formatAdapterDSLV2CompanionJSON("rebuy-searchanise", payload, origURL)
	}
	return nil, false
}

// ── Shared Hygiene & Validation Helpers ─────────────────────────────────────────────────────────

// ── #262: Shopify Storefront GraphQL JSON Formatter ─────────────────────────────────────────────

// ── #265: Shopify Filter Apps (Boost Commerce / Globo) JSON Formatter ───────────────────────────

// ── #266: Rebuy & Searchanise JSON Formatter ────────────────────────────────────────────────────

// ── #267: AfterShip Tracking Page HTML Extractor ────────────────────────────────────────────────

// ── #268: Branded Tracking Pack (Narvar / Route / ParcelPanel / Malomo / Wonderment) ────────────

// ── #269: Gorgias & Re:amaze Help Center HTML Extractor ─────────────────────────────────────────
