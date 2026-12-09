package extract

import "bytes"

// Bosch eBike Help Center error-code JSON twin (`bosch-ebike-help` adapter).
//
// DSL v2 batch 34 migrated `bosch_ebike_error_code_json` to the pure-data dslV2 spec on
// `developer/bosch-ebike-help/adapter.yaml`; the legacy mode name stays compiled in as a thin dispatcher
// (forwarding caller/route params such as `code`) for signed packs and older manifests.

const (
	boschEbikeErrorCodeJSONMode = "bosch_ebike_error_code_json"
	boschEbikeErrorCodeMaxJSON  = 512 * 1024
)

// IsBoschEbikeErrorCodeJSONMode reports whether mode is the Bosch eBike Help Center error-code formatter.
func IsBoschEbikeErrorCodeJSONMode(mode string) bool {
	return mode == boschEbikeErrorCodeJSONMode
}

// FormatBoschEbikeErrorCodeJSONDoc dispatches the kept `bosch_ebike_error_code_json` legacy mode name
// to `developer/bosch-ebike-help`'s pure-data dslV2 spec.
func FormatBoschEbikeErrorCodeJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsBoschEbikeErrorCodeJSONMode(mode) || len(raw) == 0 || len(raw) > boschEbikeErrorCodeMaxJSON {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || payload[0] != '{' {
		return nil, false
	}
	return formatAdapterDSLV2CompanionJSONParams("bosch-ebike-help", payload, origURL, params)
}
