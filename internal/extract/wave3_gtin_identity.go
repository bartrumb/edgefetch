package extract

import (
	"bytes"
	"encoding/json"
	"strings"
)

const (
	wave3GTINMaxJSONBytes = maxSiteJSONBytes
	wave3GTINMaxTextBytes = 2 * 1024 * 1024
)

// registerBuiltinHTMLModesWave3GtinIdentity registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3GtinIdentity() {
	registerWave3GTINIdentityHTMLModes()
}

// RegisterWave3GTINIdentityHTMLModes registers all Category Q Product Identity & Data Pools HTML modes lazily.
func RegisterWave3GTINIdentityHTMLModes() {
	registerWave3GTINIdentityHTMLModes()
}

// wave3GTINDSLV2HTMLModes are the HTML modes whose extraction lives in the adapter's dslV2 route (DSL v2 batches 48 and 54).
var wave3GTINDSLV2HTMLModes = map[string]string{
	"gs1_us_html":                  "gs1-us-datahub",
	"open_icecat_html":             "open-icecat",
	"upcitemdb_barcodelookup_html": "upcitemdb-barcodelookup",
	"open_product_wikidata_html":   "open-product-wikidata-gtin",
	"energy_star_html":             "energy-star",
	"fcc_test_report_html":         "fcc-test-report",
	"fcc_id_html":                  "fcc-id",
	"prop65_warnings_html":         "prop65-warnings",
}

func registerWave3GTINIdentityHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3GTINDSLV2HTMLModes)
}

// IsWave3GTINIdentityHTMLMode reports whether mode is one of the Category Q HTML modes (#368-#374 + fcc-id).
func IsWave3GTINIdentityHTMLMode(mode string) bool {
	return wave3GTINDSLV2HTMLModes[mode] != ""
}

// IsWave3GTINIdentityJSONMode reports whether mode is one of the Category Q JSON formatters.
func IsWave3GTINIdentityJSONMode(mode string) bool {
	switch mode {
	case "gs1_us_json",
		"open_icecat_json", // runs the open-icecat adapter's dslV2 route (DSL v2 batch 17)
		"upcitemdb_json",
		"barcodelookup_json",
		"wikidata_gtin_sparql_json",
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
	case "energy_star_html":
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
	if id := wave3GTINDSLV2HTMLModes[mode]; id != "" {
		if extractorID == "" {
			extractorID = id
		}
		return dispatchLegacyHTMLModeToDSLV2(id, rawHTML, baseURL, nil, extractorID)
	}
	return nil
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
	if mode == "open_icecat_json" {
		// Migrated to the open-icecat adapter's dslV2 spec (DSL v2 batch 17); the route's `gtin` param feeds its GTIN
		// list. The mode name stays for packs and manifests that still say `uses: legacy/open_icecat_json`.
		return formatAdapterDSLV2CompanionJSONParams("open-icecat", trimmed, origURL, params)
	}
	// DSL v2 batches 33-34: all Category Q JSON twins run pure-data dslV2 specs; keep the legacy
	// mode names compiled in (with caller/route params forwarded) for signed packs and older manifests.
	switch mode {
	case "gs1_us_json":
		return formatAdapterDSLV2CompanionJSONParams("gs1-us-datahub", trimmed, origURL, params)
	case "upcitemdb_json":
		return formatAdapterDSLV2CompanionJSONParams("upcitemdb-barcodelookup", trimmed, origURL, params)
	case "barcodelookup_json":
		return formatAdapterDSLV2PickRouteJSON("upcitemdb-barcodelookup", func(r *DeclarativeRouteSpec) bool {
			for _, h := range r.Match.Hosts {
				if strings.EqualFold(h, "api.barcodelookup.com") {
					return true
				}
			}
			return false
		}, trimmed, origURL, params)
	case "wikidata_gtin_sparql_json":
		return formatAdapterDSLV2HostRouteJSON("open-product-wikidata-gtin", "query.wikidata.org", trimmed, origURL)
	case "fcc_test_report_json":
		return formatAdapterDSLV2CompanionJSON("fcc-test-report", trimmed, origURL)
	}
	return nil, false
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
	// Migrated to the open-product-wikidata-gtin adapter's dslV2 spec (PRIMITIVES-RFC P11 line readers). The mode
	// name stays so packs and manifests that still say `uses: legacy/opengtindb_text` validate.
	return formatAdapterDSLV2CompanionText("open-product-wikidata-gtin", "", rawBody, origURL)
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

// ── Strict GTIN & Formatting Helpers ─────────────────────────────────────────────────────────────

// ── #368 GS1 US Data Hub (`gs1_us_json` + `gs1_us_html`) ─────────────────────────────────────────

// ── #369 Open Icecat (`open_icecat_json` + `open_icecat_html`) ───────────────────────────────────

// ── #370 UPCitemdb & Barcode Lookup (`upcitemdb_json`, `barcodelookup_json`, HTML) ───────────────

// ── #371 Open Product Data & Wikidata GTIN (`opengtindb_text`, `wikidata_gtin_sparql_json`, HTML) ─

// ── #372 ENERGY STAR (`energy_star_html`) ────────────────────────────────────────────────────────

// ── #373 FCC Test Report & FCC ID (`fcc_test_report_json`, `fcc_test_report_html`, `fcc_id_html`) ─

// ── #374 Prop 65 Warnings (`prop65_warnings_html`) ───────────────────────────────────────────────
