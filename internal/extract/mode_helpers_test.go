package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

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

// FormatWave2cEconJSONMode formats a Category K Economy & Statistics JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cEconJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := wave2cEconFormatJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunWave2cEconHTMLMode executes a Category K HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cEconHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID := wave2cEconDSLV2HTMLModes[mode]
	res := wave2cEconRunHTMLResult(mode, rawHTML, baseURL, adapterID)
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

// FormatWave2cHealthTransportJSONMode formats a Group A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cHealthTransportJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cHealthTransportJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunWave2cHealthTransportHTMLMode executes a Group A HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cHealthTransportHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cHealthTransportRunHTMLResult(mode, rawHTML, baseURL, wave2cHTDSLV2HTMLModes[mode])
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

// RunWave2cIpArchivesHTMLMode executes a Group C HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cIpArchivesHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := wave2cIpArchivesDSLV2HTMLModes[mode]
	if !ok || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, adapterID)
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

// FormatWave2cLawJSONMode formats a raw JSON twin payload for Category I Federal Law & Courts adapters.
func FormatWave2cLawJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	if !IsWave2cLawJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cLawMaxJSONBytes {
		return "", false
	}
	doc, docOK := wave2cLawFormatSharedSpecDSL(mode, raw, origURL)
	if !docOK || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunWave2cLawHTMLMode runs a post-fetch HTML extractor for Category I Federal Law & Courts adapters.
func RunWave2cLawHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := wave2cLawDSLV2HTMLModes[mode]
	if !ok || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, adapterID)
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

// FormatWave2cMoneyJSONMode formats a Category J JSON twin payload and returns rendered markdown.
func FormatWave2cMoneyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyTextMode formats a Category J text/XML twin payload and returns rendered markdown.
func FormatWave2cMoneyTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// RunWave2cMoneyHTMLMode runs a Category J HTML fallback extractor and returns rendered markdown.
func RunWave2cMoneyHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res, ok := RunWave2cMoneyHTMLResult(mode, rawHTML, baseURL, "", nil, "")
	if !ok || res == nil {
		return "", false
	}
	return res.Markdown, true
}

// RunWave2cMoneyHTMLResult runs a Category J HTML fallback extractor and returns a full DeclarativePostFetchResult.
func RunWave2cMoneyHTMLResult(
	mode string,
	rawHTML string,
	baseURL string,
	currentMD string,
	htmlToMD func(frag, base string) (string, []string),
	extractorID string,
) (*DeclarativePostFetchResult, bool) {
	if !IsWave2cMoneyHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return nil, false
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	ctx := &htmlExtractContextDeclHTML{
		u:         u,
		baseURL:   baseURL,
		host:      host,
		path:      u.EscapedPath(),
		parts:     splitNonEmptyEscapedSegments(u.EscapedPath()),
		rawHTML:   rawHTML,
		currentMD: currentMD,
		htmlToMD:  htmlToMD,
	}
	res := wave2cMoneyRunHTML(mode, ctx, extractorID)
	if res == nil {
		return nil, false
	}
	return res, true
}

// FormatWave2cScienceJSONMode formats a Group B JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cScienceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cScienceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunWave2cScienceHTMLMode executes a Group B HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cScienceHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cScienceRunHTMLResult(mode, rawHTML, baseURL, wave2cScienceDSLV2HTMLModes[mode])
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

// RunWave2dLocalHTMLMode executes a Category U HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dLocalHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := wave2dLocalDSLV2HTMLModes[mode]
	if !ok || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    strings.TrimSuffix(strings.ToLower(u.Hostname()), "."),
		path:    u.Path,
		rawHTML: rawHTML,
	}
	res := Wave2dLocalRunHTML(mode, ctx, adapterID)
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

// FormatWave2dSportsMiscJSONMode formats a Category V JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dSportsMiscJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dSportsMiscJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave2dSportsMiscTextMode formats a Category V text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dSportsMiscTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dSportsMiscTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunWave2dSportsMiscHTMLMode executes a Category V HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dSportsMiscHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave2dSportsMiscRunHTML(mode, rawHTML, baseURL, wave2dSportsDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave2dSportsDefaultExtractorID(mode string) string {
	switch mode {
	case "mlb_statsapi_html":
		return "mlb-statsapi"
	case "nhl_api_html":
		return "nhl-api"
	case "slideshare_html", "speakerdeck_html":
		return "slide-decks"
	case "public_share_html":
		return "public-share-links"
	case "typeform_html", "jotform_html":
		return "public-forms"
	default:
		return ""
	}
}

// IsWave3CommunityHTMLMode reports whether mode is handled by Category E Community HTML extractors (#243-#250).
func IsWave3CommunityHTMLMode(mode string) bool {
	_, ok := wave3CommunityDSLV2HTMLModes[mode]
	return ok
}

// Wave3CommunityRunHTML executes a Category E Community HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3CommunityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3CommunityDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3CommMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3CommMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// FormatWave3CommunityJSONMode formats a Category E Community JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3CommunityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3CommunityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterWave3CyclingComponentsHTMLModes registers all Category O1 Bike Components & Help HTML modes lazily.
func RegisterWave3CyclingComponentsHTMLModes() {
	registerWave3CyclingComponentsHTMLModes()
}

// IsWave3CyclingComponentsHTMLMode reports whether mode is one of the 9 Category O1 HTML modes (#341-#349).
func IsWave3CyclingComponentsHTMLMode(mode string) bool {
	_, ok := wave3CyclingComponentsDSLV2HTMLModes[mode]
	return ok
}

func wave3CycDefaultExtractorID(mode string) string {
	if mode == "ifixit_json" {
		return "ifixit"
	}
	return wave3CyclingComponentsDSLV2HTMLModes[mode]
}

// Wave3CyclingComponentsRunHTML executes a Category O1 HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3CyclingComponentsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3CyclingComponentsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3CycStdHTMLMaxBytes
	if mode == "bicycle_tire_specs_html" || mode == "wheel_hub_specs_html" || mode == "suspension_cockpit_compat_html" || mode == "ebike_drive_systems_html" {
		maxHTML = wave3CycMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3CyclingComponentsHTMLMode executes a Category O1 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3CyclingComponentsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3CyclingComponentsRunHTML(mode, rawHTML, baseURL, wave3CycDefaultExtractorID(mode))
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

// FormatWave3CyclingComponentsJSONMode formats a Category O1 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3CyclingComponentsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3CyclingComponentsJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterWave3CyclingOEMsHTMLModes registers all Category O2 HTML modes (#350-#358) lazily.
func RegisterWave3CyclingOEMsHTMLModes() {
	registerWave3CyclingOEMsHTMLModes()
}

// IsWave3CyclingOEMsHTMLMode reports whether mode is one of the Category O2 HTML modes (#352-#358).
func IsWave3CyclingOEMsHTMLMode(mode string) bool {
	_, ok := wave3CyclingOEMsDSLV2HTMLModes[mode]
	return ok
}

// Wave3CyclingOEMsRunHTML executes a Category O2 HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3CyclingOEMsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3CyclingOEMsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3CyclingStdHTMLMaxBytes
	switch mode {
	case "qbp_frame_brands_html", "mtb_geometry_brands_html", "e_bike_state_laws_html":
		maxHTML = wave3CyclingMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RegisterWave3DevInfraHTMLModes registers all Category N Developer Infrastructure HTML modes lazily.
func RegisterWave3DevInfraHTMLModes() {
	registerWave3DevInfraHTMLModes()
}

// FormatWave3DevInfraJSONMode formats a Category N JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3DevInfraJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3DevInfraJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3DevInfraTextMode formats a Category N text/streaming payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3DevInfraTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3DevInfraText(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// Wave3DevFormatWebCompatText streams a bounded/truncated web-features/data.json prefix
// (or complete web-compat JSON payload) using json.NewDecoder, extracting top-level metadata
// and up to 25 feature entries without unmarshaling the full multi-megabyte JSON document.
func Wave3DevFormatWebCompatText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := wave3DevFormatWebCompatText(rawBody, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave3DevFinalizeOpts), true
}

// IsWave3EduHTMLMode reports whether mode is handled by Category B Education HTML extractors (#217-#225).
func IsWave3EduHTMLMode(mode string) bool {
	_, ok := wave3EduDSLV2HTMLModes[mode]
	return ok
}

// Wave3EduRunHTML executes a Category B Education HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3EduRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3EduDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// FormatWave3EduJSONMode formats a Category B Education JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3EduJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3EduJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterWave3FinanceHTMLModes registers all Category S Finance & Market Data HTML mode dispatchers.
func RegisterWave3FinanceHTMLModes() {
	registerWave3FinanceHTMLModes()
}

// IsWave3FinanceHTMLMode reports whether mode is one of the Category S HTML modes (#387, #391, #392).
func IsWave3FinanceHTMLMode(mode string) bool {
	_, ok := wave3FinanceDSLV2HTMLModes[mode]
	return ok
}

// Wave3FinanceRunHTML executes a Category S HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3FinanceRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3FinanceDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3FinanceMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3FinanceMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// FormatWave3FinanceJSONMode formats a Category S JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3FinanceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3FinanceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3FinanceTextMode formats a Category S text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3FinanceTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3FinanceTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3GovHTMLMode reports whether mode is one of the Category A Local Government HTML extractors (#202-#216).
func IsWave3GovHTMLMode(mode string) bool {
	_, ok := wave3GovDSLV2HTMLModes[mode]
	return ok
}

// RunWave3GovHTMLMode executes a Category A HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3GovHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave3GovHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave3GovRunHTMLModeCore(mode, rawHTML, baseURL, wave3GovDefaultExtractorID(mode))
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

// FormatWave3GovJSONMode formats a Category A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GovJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GovJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3GovTextMode formats a Category A text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GovTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GovTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3GovDefaultExtractorID(mode string) string {
	switch mode {
	case "govdelivery_html":
		return "granicus-govdelivery"
	case "municipal_cms_html":
		return "municipal-cms-pack"
	case "boarddocs_html":
		return "boarddocs"
	case "civicclerk_html":
		return "civicclerk"
	case "primegov_html":
		return "primegov"
	case "agenda_portal_html":
		return "agenda-portal-pack"
	case "accela_html":
		return "accela-citizen-access"
	case "tyler_energov_html":
		return "tyler-energov"
	case "opengov_html":
		return "opengov-portals"
	case "public_bid_html":
		return "public-bid-portals"
	case "arcgis_hub_html":
		return "arcgis-hub"
	case "junar_tyler_html":
		return "junar-tyler-data"
	default:
		return ""
	}
}

func wave3GovRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3GovDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GovMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GovMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RegisterWave3GTINIdentityHTMLModes registers all Category Q Product Identity & Data Pools HTML modes lazily.
func RegisterWave3GTINIdentityHTMLModes() {
	registerWave3GTINIdentityHTMLModes()
}

// IsWave3GTINIdentityHTMLMode reports whether mode is one of the Category Q HTML modes (#368-#374 + fcc-id).
func IsWave3GTINIdentityHTMLMode(mode string) bool {
	return wave3GTINDSLV2HTMLModes[mode] != ""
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

// FormatWave3JobsPublicJSONMode formats a Category C JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3JobsPublicJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3JobsPublicJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3JobsPublicHTMLMode reports whether mode is handled by Category C Public-Sector & Staffing Jobs HTML extractors (#226-#233).
func IsWave3JobsPublicHTMLMode(mode string) bool {
	return mode == "taleo_full_html" || wave3JobsDSLV2HTMLModes[mode] != ""
}

// RunWave3JobsPublicHTMLMode executes a Category C HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3JobsPublicHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave3JobsPublicRunHTML(mode, rawHTML, baseURL, "")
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

// RegisterWave3MediaLyricsHTMLModes registers all Category R Media & Entertainment / Lyrics HTML modes lazily.
func RegisterWave3MediaLyricsHTMLModes() {
	registerWave3MediaLyricsHTMLModes()
}

// IsWave3MediaLyricsHTMLMode reports whether mode is one of the Category R HTML modes (#375-#386).
func IsWave3MediaLyricsHTMLMode(mode string) bool {
	switch mode {
	case "tmdb_html",
		"imdb_datasets_html",
		"musicbrainz_html",
		"discogs_html",
		"podcast_index_html",
		"spotify_html",
		"setlist_lastfm_html",
		"igdb_html",
		"bandcamp_html",
		"genius_lyrics_html":
		return true
	default:
		return false
	}
}

// FormatWave3MediaLyricsJSONMode formats a Category R JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3MediaLyricsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3MediaLyricsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3PRIRDefaultExtractorID(mode string) string {
	return wave3PRIRDSLV2HTMLModes[mode]
}

// Wave3PropRestIRRunHTML executes a Category F/G/H HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3PropRestIRRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3PRIRDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3PRIRMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3PRIRMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3PropRestIRHTMLMode executes a Category F/G/H HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3PropRestIRHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3PropRestIRRunHTML(mode, rawHTML, baseURL, wave3PRIRDefaultExtractorID(mode))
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

// IsWave3RegulatorsHTMLMode reports whether mode is one of the 10 Category K Part 1 HTML extractors (#279-#288).
func IsWave3RegulatorsHTMLMode(mode string) bool {
	_, ok := wave3RegulatorsDSLV2HTMLModes[mode]
	return ok
}

// RunWave3RegulatorsHTMLMode executes a Category K Part 1 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3RegulatorsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave3RegulatorsHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave3K1RunHTMLModeCore(mode, rawHTML, baseURL, wave3K1DefaultExtractorID(mode))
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

// FormatWave3RegulatorsJSONMode formats a Category K Part 1 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3RegulatorsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3RegulatorsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3K1DefaultExtractorID(mode string) string {
	switch mode {
	case "dol_enforcement_html":
		return "dol-enforcement"
	case "osha_establishment_html":
		return "osha-establishment"
	case "nlrb_cases_html":
		return "nlrb-cases"
	case "eeoc_litigation_html":
		return "eeoc-litigation"
	case "ftc_cases_html":
		return "ftc-cases"
	case "fcc_ecfs_html":
		return "fcc-ecfs"
	case "fcc_uls_html":
		return "fcc-uls"
	case "ferc_nrc_dockets_html":
		return "ferc-nrc-dockets"
	case "financial_regulators_html":
		return "financial-regulators-enforcement"
	case "oversight_gov_html":
		return "oversight-gov"
	default:
		return ""
	}
}

func wave3K1RunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3RegulatorsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3K1MaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3K1MaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// IsWave3RegulatorsHealthHTMLMode reports whether mode is one of the Category K Part 2 HTML extractors (#289-#300).
func IsWave3RegulatorsHealthHTMLMode(mode string) bool {
	switch mode {
	case "gao_reports_html",
		"cbo_html",
		"everycrs_html",
		"gov_wp_newsroom_html",
		"gsa_site_scanning_html",
		"va_facilities_html",
		"healthcare_gov_html",
		"cms_price_transparency_html",
		"medicaid_nadac_html",
		"usps_docs_html",
		"sba_dsbs_loans_html":
		return true
	default:
		return false
	}
}

func wave3K2DefaultExtractorID(mode string) string {
	switch mode {
	case "gao_reports_html", "gao_rss_xml":
		return "gao-reports"
	case "cbo_html", "cbo_rss_xml":
		return "cbo"
	case "everycrs_html", "everycrs_csv":
		return "everycrsreport"
	case "gov_wp_newsroom_html":
		return "gov-wordpress-newsrooms"
	case "gsa_site_scanning_html":
		return "gsa-site-scanning"
	case "va_facilities_html":
		return "va-lighthouse-facilities"
	case "healthcare_gov_html", "healthcare_marketplace_json":
		return "healthcare-gov-marketplace"
	case "cms_price_transparency_html", "cms_hpt_txt", "cms_mrf_json", "cms_mrf_csv":
		return "cms-price-transparency"
	case "medicaid_nadac_html", "medicaid_nadac_json":
		return "medicaid-nadac"
	case "usps_docs_html":
		return "usps-addresses"
	case "carrier_tracking_json":
		return "carrier-tracking-official"
	case "sba_dsbs_loans_html", "sba_dkan_json":
		return "sba-dsbs-loans"
	default:
		return ""
	}
}

// RunWave3RegulatorsHealthHTMLMode executes a Category K Part 2 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3RegulatorsHealthHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave3RegulatorsHealthHTMLMode(mode) {
		return "", false
	}
	fn := getExternalHTMLModeLazy(mode)
	if fn == nil {
		return "", false
	}
	res := sanitizePostFetchResultDeclHTML(fn(rawHTML, baseURL, nil, wave3K2DefaultExtractorID(mode)))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3RegulatorsHealthJSONMode formats a Category K Part 2 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3RegulatorsHealthJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3RegulatorsHealthJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3RegulatorsHealthTextMode formats a Category K Part 2 text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3RegulatorsHealthTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3RegulatorsHealthTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterWave3ResaleHTMLModes registers all Category P Resale & Marketplaces HTML modes lazily.
func RegisterWave3ResaleHTMLModes() {
	registerWave3ResaleHTMLModes()
}

// IsWave3ResaleHTMLMode reports whether mode is handled by Category P HTML extractors (#361).
func IsWave3ResaleHTMLMode(mode string) bool {
	_, ok := wave3ResaleDSLV2HTMLModes[mode]
	return ok
}

// IsWave3ResaleJSONMode reports whether mode is one of the Category P JSON formatters (`reverb_listing_json`, `reverb_search_json`).
func IsWave3ResaleJSONMode(mode string) bool {
	switch mode {
	case "reverb_listing_json", "reverb_search_json":
		return true
	default:
		return false
	}
}

// Wave3ResaleRunHTML executes a Category P HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3ResaleRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3ResaleDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3ResaleMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3ResaleMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// FormatWave3ResaleJSONDoc formats a Category P JSON twin payload into DeclarativeFormattedDoc via reverb's pure-data dslV2 routes.
func FormatWave3ResaleJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3ResaleJSONMode(mode) || len(raw) == 0 || len(raw) > wave3ResaleMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	switch mode {
	case "reverb_listing_json":
		return formatAdapterDSLV2CompanionJSONParams("reverb", trimmed, origURL, params)
	case "reverb_search_json":
		return formatAdapterDSLV2PickRouteJSON("reverb", dslV2RouteHasPathEquals("/api/listings"), trimmed, origURL, params)
	default:
		return nil, false
	}
}

// FormatWave3ResaleJSONMode formats a Category P JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ResaleJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ResaleJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3ScholarlyDefaultExtractorID(mode string) string {
	switch mode {
	case "semantic_scholar_html", "semantic_scholar_json":
		return "semantic-scholar"
	case "unpaywall_html", "unpaywall_json":
		return "unpaywall"
	case "core_ac_html", "core_ac_json":
		return "core-ac"
	case "orcid_html", "orcid_json":
		return "orcid"
	case "ror_html", "ror_json":
		return "ror"
	case "dblp_html", "dblp_xml":
		return "dblp"
	case "biorxiv_medrxiv_html":
		return "biorxiv-medrxiv"
	case "nasa_ads_html", "nasa_ads_json":
		return "nasa-ads"
	case "nih_reporter_html", "nih_reporter_json":
		return "nih-reporter"
	case "nsf_awards_html", "nsf_awards_json":
		return "nsf-awards"
	case "doe_osti_html", "doe_osti_json":
		return "doe-osti"
	case "research_repo_pack_html", "research_repo_pack_json":
		return "research-repo-pack"
	case "datacite_html":
		return "datacite"
	default:
		return ""
	}
}

// Wave3ScholarlyRunHTML executes a Category L HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3ScholarlyRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3ScholarlyDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3ScholarlyMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3ScholarlyMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3ScholarlyHTMLMode executes a Category L HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3ScholarlyHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3ScholarlyRunHTML(mode, rawHTML, baseURL, wave3ScholarlyDefaultExtractorID(mode))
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

// FormatWave3ScholarlyJSONMode formats a Category L JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ScholarlyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ScholarlyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3ScholarlyTextMode formats a Category L text/XML payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ScholarlyTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ScholarlyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3SecDefaultExtractorID(mode string) string {
	switch mode {
	case "cisa_kev_html", "cisa_kev_json", "cisa_kev_csv":
		return "cisa-kev"
	case "first_epss_json":
		return "first-epss"
	case "mitre_attack_html", "mitre_attack_stix_bundle":
		return "mitre-attack"
	case "mitre_cwe_capec_html", "mitre_cwe_json":
		return "mitre-cwe-capec"
	case "cve_org_html", "cve_org_json":
		return "cve-org"
	case "cisa_advisories_html", "cisa_advisories_rss":
		return "cisa-advisories-ics"
	case "vendor_csaf_json":
		return "vendor-csaf"
	case "security_txt_text":
		return "security-txt"
	case "exploit_db_html", "exploit_db_csv", "exploit_db_rss":
		return "exploit-db"
	case "cert_transparency_html", "cert_transparency_json":
		return "certificate-transparency"
	case "rdap_bootstrap_json", "rdap_json":
		return "rdap"
	case "bgp_he_html":
		return "bgp-asn"
	default:
		return ""
	}
}

// Wave3SecurityIntelRunHTML executes a Category M HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3SecurityIntelRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3SecurityIntelDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if mode == "bgp_he_html" {
		if len(rawHTML) > wave3SecBGPHEMaxBytes {
			rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecBGPHEMaxBytes)
		}
	} else if len(rawHTML) > wave3SecMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3SecurityIntelHTMLMode executes a Category M HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3SecurityIntelHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3SecurityIntelRunHTML(mode, rawHTML, baseURL, wave3SecDefaultExtractorID(mode))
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

// FormatWave3SecurityIntelJSONMode formats a Category M JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SecurityIntelJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SecurityIntelJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3SecurityIntelTextMode formats a Category M text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SecurityIntelTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SecurityIntelTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterWave3SocialCreatorHTMLModes registers all Category T Open Social & Creator HTML modes lazily.
func RegisterWave3SocialCreatorHTMLModes() {
	registerWave3SocialCreatorHTMLModes()
}

// IsWave3SocialCreatorHTMLMode reports whether mode is one of the 7 Category T HTML modes (#394-#400).
func IsWave3SocialCreatorHTMLMode(mode string) bool {
	switch mode {
	case "threads_html",
		"farcaster_html",
		"product_hunt_html",
		"patreon_public_html":
		return true
	default:
		return false
	}
}

// FormatWave3SocialCreatorJSONMode formats a Category T JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SocialCreatorJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SocialCreatorJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3StoreAddonsHTMLMode reports whether mode is handled by Category I Store Add-Ons HTML extractors (#263-#270).
func IsWave3StoreAddonsHTMLMode(mode string) bool {
	switch mode {
	case "shopify_hydrogen_html",
		"recharge_bold_subscriptions_html",
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
		"klaviyo_attentive_forms_html":
		return true
	default:
		return false
	}
}

// Wave3StoreAddonsRunHTML executes a Category I Store Add-Ons HTML extractor (#263-#270).
// Companion-only modes (#265, #266) always return nil so they never preempt shopify_html.
func Wave3StoreAddonsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if mode == "shopify_filter_apps_html" || mode == "rebuy_searchanise_html" {
		return runCompanionNoOpHTML()
	}
	if id := wave3StoreDSLV2Modes[mode]; id != "" {
		return ApplyAdapterDSLV2HTMLAs(id, rawHTML, baseURL, extractorID)
	}
	return nil
}

func wave3TradeDefaultExtractorID(mode string) string {
	switch mode {
	case "usitc_hts_html", "usitc_hts_json":
		return "usitc-hts"
	case "cbp_cross_html", "cbp_cross_json":
		return "cbp-cross-rulings"
	case "census_foreign_trade_html":
		return "census-foreign-trade"
	case "ustr_301_html":
		return "ustr-301"
	case "trade_gov_csl_html", "trade_gov_csl_json":
		return "trade-gov-csl"
	case "ofac_html", "ofac_sdn_xml":
		return "ofac-sdn"
	case "bis_entity_list_html":
		return "bis-entity-list"
	case "import_alerts_fda_aphis_html":
		return "import-alerts-aphis-fda"
	default:
		return ""
	}
}

// Wave3TradeRunHTML executes a Category J HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3TradeRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3TradeDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3TradeMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3TradeMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	routeIdx := 0
	if mode == "import_alerts_fda_aphis_html" {
		h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if h == "aphis.usda.gov" || strings.HasSuffix(h, ".aphis.usda.gov") {
			routeIdx = 1
		}
	}
	out := dispatchLegacyHTMLModeToDSLV2Route(adapterID, routeIdx, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3TradeHTMLMode executes a Category J HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3TradeHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3TradeRunHTML(mode, rawHTML, baseURL, wave3TradeDefaultExtractorID(mode))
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

// FormatWave3TradeJSONMode formats a Category J JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3TradeJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3TradeJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3TradeTextMode formats a Category J XML/text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3TradeTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3TradeTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}
