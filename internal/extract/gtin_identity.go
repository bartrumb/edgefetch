package extract

import (
	"bytes"
	"strings"
)

const (
	gtinMaxJSONBytes = maxSiteJSONBytes
	gtinMaxTextBytes = 2 * 1024 * 1024
)

// registerBuiltinHTMLModesGtinIdentity registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesGtinIdentity() {
	registerGTINIdentityHTMLModes()
}

// gtinDSLV2HTMLModes are the HTML modes whose extraction lives in the adapter's dslV2 route.
var gtinDSLV2HTMLModes = map[string]string{
	"gs1_us_html":                  "gs1-us-datahub",
	"open_icecat_html":             "open-icecat",
	"upcitemdb_barcodelookup_html": "upcitemdb-barcodelookup",
	"open_product_wikidata_html":   "open-product-wikidata-gtin",
	"energy_star_html":             "energy-star",
	"fcc_test_report_html":         "fcc-test-report",
	"fcc_id_html":                  "fcc-id",
	"prop65_warnings_html":         "prop65-warnings",
}

func registerGTINIdentityHTMLModes() {
	registerDSLV2DispatchHTMLModes(gtinDSLV2HTMLModes)
}

// IsGTINIdentityJSONMode reports whether mode is one of the product identity JSON formatters.
func IsGTINIdentityJSONMode(mode string) bool {
	switch mode {
	case "gs1_us_json",
		"open_icecat_json", // runs the open-icecat adapter's dslV2 route
		"upcitemdb_json",
		"barcodelookup_json",
		"wikidata_gtin_sparql_json",
		"fcc_test_report_json":
		return true
	default:
		return false
	}
}

// IsGTINIdentityTextMode reports whether mode is one of the product identity text formatters.
func IsGTINIdentityTextMode(mode string) bool {
	return mode == "opengtindb_text"
}

// FormatGTINIdentityJSONDoc formats a product identity JSON twin payload into DeclarativeFormattedDoc.
func FormatGTINIdentityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsGTINIdentityJSONMode(mode) || len(raw) == 0 || len(raw) > gtinMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "open_icecat_json" {
		// Migrated to the open-icecat adapter's dslV2 spec; the route's `gtin` param feeds its GTIN list. The mode
		// name stays for packs and manifests that still say `uses: legacy/open_icecat_json`.
		return formatAdapterDSLV2CompanionJSONParams("open-icecat", trimmed, origURL, params)
	}
	// All product identity JSON twins run pure-data dslV2 specs; keep the legacy mode names compiled in (with
	// caller/route params forwarded) for signed packs and older manifests.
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

// FormatGTINIdentityTextDoc formats a product identity text twin payload (`opengtindb_text`) into
// DeclarativeFormattedDoc.
func FormatGTINIdentityTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsGTINIdentityTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	// Migrated to the open-product-wikidata-gtin adapter's dslV2 spec (PRIMITIVES-RFC P11 line readers). The mode
	// name stays so packs and manifests that still say `uses: legacy/opengtindb_text` validate.
	return formatAdapterDSLV2CompanionText("open-product-wikidata-gtin", "", rawBody, origURL)
}
