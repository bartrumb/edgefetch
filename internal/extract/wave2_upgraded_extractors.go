package extract

import (
	"encoding/json"
)

const (
	wave2UpgradedMaxJSONBytes = maxSiteJSONBytes
)

// IsWave2UpgradedJSONMode reports whether mode is handled by the upgraded Wave 2 JSON formatters (`finra_brokercheck_json`, `ncaa_espn_json`).
func IsWave2UpgradedJSONMode(mode string) bool {
	switch mode {
	case "finra_brokercheck_json", "ncaa_espn_json":
		return true
	default:
		return false
	}
}

// FormatWave2UpgradedJSONDoc formats a JSON twin payload for `finra_brokercheck_json` or `ncaa_espn_json`.
func FormatWave2UpgradedJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2UpgradedJSONMode(mode) || len(raw) == 0 || len(raw) > wave2UpgradedMaxJSONBytes {
		return nil, false
	}
	if mode == "ncaa_espn_json" {
		// DSL v2 batch 20: the four ncaa-espn twin routes share one pure-data dslV2 spec. The mode name stays for
		// packs and manifests that still say `uses: legacy/ncaa_espn_json`.
		return formatAdapterDSLV2CompanionJSON("ncaa-espn", raw, origURL)
	}
	if mode == "finra_brokercheck_json" {
		// DSL v2 batch 36: all three finra-brokercheck twin routes inherit one shared pure-data dslV2 spec (`parseJsonFields`, P35).
		return formatAdapterDSLV2CompanionJSONParams("finra-brokercheck", raw, origURL, params)
	}
	return nil, false
}

// FormatWave2UpgradedJSONMode formats a JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2UpgradedJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2UpgradedJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Shared Negative-Shell & Normalization Helpers ────────────────────────────────────────────────

// ── 1. Costco & Sam's Club (`costco_sams_club_html`) ─────────────────────────────────────────────

// ── 3. Target (`target_html`) ────────────────────────────────────────────────────────────────────

// ── 4. NCAA & ESPN (`ncaa_espn_html`; `ncaa_espn_json` runs the adapter's dslV2 spec) ───────────────────────

// ── 6. PACER Case Locator (`pacer_case_locator_html`) ────────────────────────────────────────────

// ── 7. State Court Portals (`state_court_portals_html`) ──────────────────────────────────────────
