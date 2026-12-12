package extract

import (
	"encoding/json"
	"strings"
)

const (
	wave2dJobsMaxJSONBytes = maxSiteJSONBytes
	wave2dJobsMaxHTMLBytes = 512 * 1024
)

// IsWave2dJobsJSONMode reports whether mode is handled by Category S US Jobs JSON formatters (#164, #166).
func IsWave2dJobsJSONMode(mode string) bool {
	switch mode {
	case "paycom_json",
		"adp_wfn_json",
		"eightfold_job_json",
		"eightfold_board_json":
		return true
	default:
		return false
	}
}

// FormatWave2dJobsJSONDoc formats a Category S US Jobs JSON payload into a DeclarativeFormattedDoc. Every mode was
// migrated to its adapter's `dslV2` twin route (DSL v2 batch 8); the names stay registered so packs and older
// manifests that still say `uses: legacy/<mode>` keep loading and produce the adapter route's output.
func FormatWave2dJobsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dJobsJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2dJobsMaxJSONBytes {
		return nil, false
	}
	trimmed := []byte(strings.TrimSpace(string(raw)))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	switch mode {
	case "paycom_json":
		return formatAdapterDSLV2CompanionJSONParams("midmarket-career-portals", trimmed, origURL, params)
	case "adp_wfn_json":
		return formatAdapterDSLV2HostRouteJSON("midmarket-career-portals", "workforcenow.adp.com", trimmed, origURL)
	case "eightfold_job_json":
		return formatAdapterDSLV2CompanionJSONParams("enterprise-ats-full", trimmed, origURL, params)
	default: // eightfold_board_json: the board routes come after the two position routes.
		return formatAdapterDSLV2PickRouteJSON("enterprise-ats-full", dslV2RouteHasPathEquals("/api/pcsx/search"), trimmed, origURL, params)
	}
}

// FormatWave2dJobsJSONMode formats a Category S JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dJobsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dJobsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// wave2dJobsDSLV2HTMLModes maps every Category S US Jobs HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batches 11-12 & batch 42).
var wave2dJobsDSLV2HTMLModes = map[string]string{
	"usajobs_html":                "usajobs",
	"enterprise_ats_full_html":    "enterprise-ats-full",
	"midmarket_career_html":       "midmarket-career-portals",
	"hourly_smb_ats_html":         "hourly-smb-ats",
	"tech_job_boards_jsonld_html": "tech-job-boards-jsonld",
	"state_workforce_boards_html": "state-workforce-boards",
}

// IsWave2dJobsHTMLMode reports whether mode is handled by Category S US Jobs HTML extractors (#163-#168).
func IsWave2dJobsHTMLMode(mode string) bool {
	_, ok := wave2dJobsDSLV2HTMLModes[mode]
	return ok
}

// Wave2dJobsRunHTML executes a Category S HTML extractor via its pure-data dslV2 htmlRoute.
func Wave2dJobsRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2dJobsDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dJobsMaxHTMLBytes*4 {
		rawHTML = rawHTML[:wave2dJobsMaxHTMLBytes*4]
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave2dJobsHTMLMode executes a Category S HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dJobsHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave2dJobsRunHTML(mode, rawHTML, baseURL, wave2dJobsDefaultExtractorID(mode))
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

func wave2dJobsDefaultExtractorID(mode string) string {
	switch mode {
	case "usajobs_html":
		return "usajobs"
	case "midmarket_career_html":
		return "midmarket-career-portals"
	case "hourly_smb_ats_html":
		return "hourly-smb-ats"
	case "enterprise_ats_full_html":
		return "enterprise-ats-full"
	case "tech_job_boards_jsonld_html":
		return "tech-job-boards-jsonld"
	case "state_workforce_boards_html":
		return "state-workforce-boards"
	default:
		return ""
	}
}
