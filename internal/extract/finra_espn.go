package extract

const (
	finraESPNMaxJSONBytes = maxSiteJSONBytes
)

// IsFinraESPNJSONMode reports whether mode is handled by the FINRA and ESPN JSON formatters (`finra_brokercheck_json`,
// `ncaa_espn_json`).
func IsFinraESPNJSONMode(mode string) bool {
	switch mode {
	case "finra_brokercheck_json", "ncaa_espn_json":
		return true
	default:
		return false
	}
}

// FormatFinraESPNJSONDoc formats a JSON twin payload for `finra_brokercheck_json` or `ncaa_espn_json`.
func FormatFinraESPNJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsFinraESPNJSONMode(mode) || len(raw) == 0 || len(raw) > finraESPNMaxJSONBytes {
		return nil, false
	}
	if mode == "ncaa_espn_json" {
		// The four ncaa-espn twin routes share one pure-data dslV2 spec. The mode name stays for packs and manifests
		// that still say `uses: legacy/ncaa_espn_json`.
		return formatAdapterDSLV2CompanionJSON("ncaa-espn", raw, origURL)
	}
	if mode == "finra_brokercheck_json" {
		// All three finra-brokercheck twin routes inherit one shared pure-data dslV2 spec (`parseJsonFields`, P35).
		return formatAdapterDSLV2CompanionJSONParams("finra-brokercheck", raw, origURL, params)
	}
	return nil, false
}
