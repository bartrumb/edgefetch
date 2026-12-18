package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

// FormatFinraESPNJSONMode formats a JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatFinraESPNJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatFinraESPNJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatEconJSONMode formats an Economy & Statistics JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatEconJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := econFormatJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunEconHTMLMode executes an economy and statistics HTML fallback extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunEconHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID := econDSLV2HTMLModes[mode]
	res := econRunHTMLResult(mode, rawHTML, baseURL, adapterID)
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

// FormatHealthTransportJSONMode formats a Group A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatHealthTransportJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatHealthTransportJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunHealthTransportHTMLMode executes a HTML fallback extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunHealthTransportHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := healthTransportRunHTMLResult(mode, rawHTML, baseURL, healthTransportDSLV2HTMLModes[mode])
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

// RunIpArchivesHTMLMode executes a Group C HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunIpArchivesHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := ipArchivesDSLV2HTMLModes[mode]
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

// FormatLawJSONMode formats a raw JSON twin payload for Federal Law & Courts adapters.
func FormatLawJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	if !IsLawJSONMode(mode) || len(raw) == 0 || len(raw) > lawMaxJSONBytes {
		return "", false
	}
	doc, docOK := lawFormatSharedSpecDSL(mode, raw, origURL)
	if !docOK || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunLawHTMLMode runs a post-fetch HTML extractor for Federal Law & Courts adapters.
func RunLawHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := lawDSLV2HTMLModes[mode]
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

// FormatMoneyJSONMode formats a money and elections JSON twin payload and returns rendered markdown.
func FormatMoneyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatMoneyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatMoneyTextMode formats a money and elections text/XML twin payload and returns rendered markdown.
func FormatMoneyTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatMoneyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// RunMoneyHTMLMode runs a money and elections HTML fallback extractor and returns rendered markdown.
func RunMoneyHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res, ok := RunMoneyHTMLResult(mode, rawHTML, baseURL, "", nil, "")
	if !ok || res == nil {
		return "", false
	}
	return res.Markdown, true
}

// RunMoneyHTMLResult runs a money and elections HTML fallback extractor and returns a full
// DeclarativePostFetchResult.
func RunMoneyHTMLResult(
	mode string,
	rawHTML string,
	baseURL string,
	currentMD string,
	htmlToMD func(frag, base string) (string, []string),
	extractorID string,
) (*DeclarativePostFetchResult, bool) {
	if !IsMoneyHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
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
	res := moneyRunHTML(mode, ctx, extractorID)
	if res == nil {
		return nil, false
	}
	return res, true
}

// FormatScienceJSONMode formats a Group B JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatScienceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatScienceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunScienceHTMLMode executes a HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunScienceHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := scienceRunHTMLResult(mode, rawHTML, baseURL, scienceDSLV2HTMLModes[mode])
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

// FormatJobsJSONMode formats a US jobs JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatJobsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatJobsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunJobsHTMLMode executes a US jobs HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunJobsHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := JobsRunHTML(mode, rawHTML, baseURL, jobsDefaultExtractorID(mode))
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

func jobsDefaultExtractorID(mode string) string {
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

// RunLocalHTMLMode executes a local and events HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunLocalHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := localDSLV2HTMLModes[mode]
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
	res := LocalRunHTML(mode, ctx, adapterID)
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

// FormatRetailJSONMode formats a retail JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatRetailJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatRetailJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatRetailTextMode formats a retail XML/Atom feed payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatRetailTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatRetailTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunRetailHTMLMode executes a retail HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunRetailHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsRetailHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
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
	res := RetailRunHTML(mode, ctx, retailDefaultExtractorID(mode))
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

func retailDefaultExtractorID(mode string) string {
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

// FormatSportsMiscJSONMode formats a sports and forms JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatSportsMiscJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatSportsMiscJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatSportsMiscTextMode formats a sports and forms text/CSV payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatSportsMiscTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatSportsMiscTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunSportsMiscHTMLMode executes a sports and forms HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunSportsMiscHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := SportsMiscRunHTML(mode, rawHTML, baseURL, sportsDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func sportsDefaultExtractorID(mode string) string {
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

// IsCommunityHTMLMode reports whether mode is handled by Community HTML extractors.
func IsCommunityHTMLMode(mode string) bool {
	_, ok := communityDSLV2HTMLModes[mode]
	return ok
}

// CommunityRunHTML executes a Community HTML extractor via its pure-data dslV2 htmlRoute.
func CommunityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := communityDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > communityMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, communityMaxHTMLBytes)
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

// FormatCommunityJSONMode formats a Community JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatCommunityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatCommunityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterCyclingComponentsHTMLModes registers all Category O1 Bike Components & Help HTML modes lazily.
func RegisterCyclingComponentsHTMLModes() {
	registerCyclingComponentsHTMLModes()
}

// IsCyclingComponentsHTMLMode reports whether mode is one of the 9 bike component HTML modes.
func IsCyclingComponentsHTMLMode(mode string) bool {
	_, ok := cyclingComponentsDSLV2HTMLModes[mode]
	return ok
}

func cyclingComponentsDefaultExtractorID(mode string) string {
	if mode == "ifixit_json" {
		return "ifixit"
	}
	return cyclingComponentsDSLV2HTMLModes[mode]
}

// CyclingComponentsRunHTML executes a Category O1 HTML extractor via its pure-data dslV2 htmlRoute.
func CyclingComponentsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := cyclingComponentsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := cyclingComponentsStdHTMLMaxBytes
	if mode == "bicycle_tire_specs_html" || mode == "wheel_hub_specs_html" || mode == "suspension_cockpit_compat_html" || mode == "ebike_drive_systems_html" {
		maxHTML = cyclingComponentsMaxHTMLBytes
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

// RunCyclingComponentsHTMLMode executes a Category O1 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunCyclingComponentsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := CyclingComponentsRunHTML(mode, rawHTML, baseURL, cyclingComponentsDefaultExtractorID(mode))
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

// FormatCyclingComponentsJSONMode formats a Category O1 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatCyclingComponentsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatCyclingComponentsJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterCyclingOEMsHTMLModes registers all bike maker HTML modes lazily.
func RegisterCyclingOEMsHTMLModes() {
	registerCyclingOEMsHTMLModes()
}

// IsCyclingOEMsHTMLMode reports whether mode is one of the bike maker HTML modes.
func IsCyclingOEMsHTMLMode(mode string) bool {
	_, ok := cyclingOEMsDSLV2HTMLModes[mode]
	return ok
}

// CyclingOEMsRunHTML executes a Category O2 HTML extractor via its pure-data dslV2 htmlRoute.
func CyclingOEMsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := cyclingOEMsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := cyclingOEMsStdHTMLMaxBytes
	switch mode {
	case "qbp_frame_brands_html", "mtb_geometry_brands_html", "e_bike_state_laws_html":
		maxHTML = cyclingOEMsMaxHTMLBytes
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

// RegisterDevInfraHTMLModes registers all Developer Infrastructure HTML modes lazily.
func RegisterDevInfraHTMLModes() {
	registerDevInfraHTMLModes()
}

// FormatDevInfraJSONMode formats a developer infrastructure JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatDevInfraJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatDevInfraJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatDevInfraTextMode formats a developer infrastructure text/streaming payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatDevInfraTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatDevInfraText(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// DevInfraFormatWebCompatText streams a bounded/truncated web-features/data.json prefix
// (or complete web-compat JSON payload) using json.NewDecoder, extracting top-level metadata
// and up to 25 feature entries without unmarshaling the full multi-megabyte JSON document.
func DevInfraFormatWebCompatText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := devInfraFormatWebCompatText(rawBody, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, devInfraFinalizeOpts), true
}

// IsEduHTMLMode reports whether mode is handled by Education HTML extractors.
func IsEduHTMLMode(mode string) bool {
	_, ok := eduDSLV2HTMLModes[mode]
	return ok
}

// EduRunHTML executes an Education HTML extractor via its pure-data dslV2 htmlRoute.
func EduRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := eduDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > eduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, eduMaxHTMLBytes)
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

// FormatEduJSONMode formats an Education JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatEduJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatEduJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterFinanceHTMLModes registers all Finance & Market Data HTML mode dispatchers.
func RegisterFinanceHTMLModes() {
	registerFinanceHTMLModes()
}

// IsFinanceHTMLMode reports whether mode is one of the finance HTML modes.
func IsFinanceHTMLMode(mode string) bool {
	_, ok := financeDSLV2HTMLModes[mode]
	return ok
}

// FinanceRunHTML executes a finance HTML extractor via its pure-data dslV2 htmlRoute.
func FinanceRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := financeDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > financeMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, financeMaxHTMLBytes)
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

// FormatFinanceJSONMode formats a finance JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatFinanceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatFinanceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatFinanceTextMode formats a finance text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatFinanceTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatFinanceTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsGovHTMLMode reports whether mode is one of the Local Government HTML extractors.
func IsGovHTMLMode(mode string) bool {
	_, ok := govDSLV2HTMLModes[mode]
	return ok
}

// RunGovHTMLMode executes a local government HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunGovHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsGovHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := govRunHTMLModeCore(mode, rawHTML, baseURL, govDefaultExtractorID(mode))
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

// FormatGovJSONMode formats a local government JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatGovJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatGovJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatGovTextMode formats a local government text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatGovTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatGovTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func govDefaultExtractorID(mode string) string {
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

func govRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := govDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > govMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, govMaxHTMLBytes)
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

// RegisterGTINIdentityHTMLModes registers all Product Identity & Data Pools HTML modes lazily.
func RegisterGTINIdentityHTMLModes() {
	registerGTINIdentityHTMLModes()
}

// IsGTINIdentityHTMLMode reports whether mode is one of the product identity HTML modes.
func IsGTINIdentityHTMLMode(mode string) bool {
	return gtinDSLV2HTMLModes[mode] != ""
}

// GTINIdentityRunHTML executes a product identity HTML extractor and returns DeclarativePostFetchResult.
func GTINIdentityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if id := gtinDSLV2HTMLModes[mode]; id != "" {
		if extractorID == "" {
			extractorID = id
		}
		return dispatchLegacyHTMLModeToDSLV2(id, rawHTML, baseURL, nil, extractorID)
	}
	return nil
}

// FormatGTINIdentityJSONMode formats a product identity JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatGTINIdentityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatGTINIdentityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatGTINIdentityTextMode formats a product identity text payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatGTINIdentityTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatGTINIdentityTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatJobsPublicJSONMode formats a public-sector and staffing jobs JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatJobsPublicJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatJobsPublicJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsJobsPublicHTMLMode reports whether mode is handled by Public-Sector & Staffing Jobs HTML extractors.
func IsJobsPublicHTMLMode(mode string) bool {
	return mode == "taleo_full_html" || jobsPublicDSLV2HTMLModes[mode] != ""
}

// RunJobsPublicHTMLMode executes a public-sector and staffing jobs HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunJobsPublicHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := JobsPublicRunHTML(mode, rawHTML, baseURL, "")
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

// RegisterMediaLyricsHTMLModes registers all Media & Entertainment / Lyrics HTML modes lazily.
func RegisterMediaLyricsHTMLModes() {
	registerMediaLyricsHTMLModes()
}

// IsMediaLyricsHTMLMode reports whether mode is one of the media and lyrics HTML modes.
func IsMediaLyricsHTMLMode(mode string) bool {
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

// FormatMediaLyricsJSONMode formats a media and lyrics JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatMediaLyricsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatMediaLyricsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func propRestIRDefaultExtractorID(mode string) string {
	return propRestIRDSLV2HTMLModes[mode]
}

// PropRestIRRunHTML executes a property, restaurant and investor relations HTML extractor via its pure-data dslV2
// htmlRoute.
func PropRestIRRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := propRestIRDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > propRestIRMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, propRestIRMaxHTMLBytes)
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

// RunPropRestIRHTMLMode executes a property, restaurant and investor relations HTML extractor and returns
// JSON-marshaled DeclarativePostFetchResult.
func RunPropRestIRHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := PropRestIRRunHTML(mode, rawHTML, baseURL, propRestIRDefaultExtractorID(mode))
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

// IsRegulatorsHTMLMode reports whether mode is one of the 10 federal regulator HTML extractors.
func IsRegulatorsHTMLMode(mode string) bool {
	_, ok := regulatorsDSLV2HTMLModes[mode]
	return ok
}

// RunRegulatorsHTMLMode executes a federal regulator HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunRegulatorsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsRegulatorsHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := regulatorsRunHTMLModeCore(mode, rawHTML, baseURL, regulatorsDefaultExtractorID(mode))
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

// FormatRegulatorsJSONMode formats a federal regulator JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatRegulatorsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatRegulatorsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func regulatorsDefaultExtractorID(mode string) string {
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

func regulatorsRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := regulatorsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > regulatorsMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, regulatorsMaxHTMLBytes)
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

// IsRegulatorsHealthHTMLMode reports whether mode is one of the health regulator HTML extractors.
func IsRegulatorsHealthHTMLMode(mode string) bool {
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

func regulatorsHealthDefaultExtractorID(mode string) string {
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

// RunRegulatorsHealthHTMLMode executes a health regulator HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunRegulatorsHealthHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsRegulatorsHealthHTMLMode(mode) {
		return "", false
	}
	fn := getExternalHTMLModeLazy(mode)
	if fn == nil {
		return "", false
	}
	res := sanitizePostFetchResultDeclHTML(fn(rawHTML, baseURL, nil, regulatorsHealthDefaultExtractorID(mode)))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatRegulatorsHealthJSONMode formats a health regulator JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatRegulatorsHealthJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatRegulatorsHealthJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatRegulatorsHealthTextMode formats a health regulator text payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatRegulatorsHealthTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatRegulatorsHealthTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterResaleHTMLModes registers all Resale & Marketplaces HTML modes lazily.
func RegisterResaleHTMLModes() {
	registerResaleHTMLModes()
}

// IsResaleHTMLMode reports whether mode is handled by resale HTML extractors.
func IsResaleHTMLMode(mode string) bool {
	_, ok := resaleDSLV2HTMLModes[mode]
	return ok
}

// IsResaleJSONMode reports whether mode is one of the resale JSON formatters (`reverb_listing_json`,
// `reverb_search_json`).
func IsResaleJSONMode(mode string) bool {
	switch mode {
	case "reverb_listing_json", "reverb_search_json":
		return true
	default:
		return false
	}
}

// ResaleRunHTML executes a resale HTML extractor via its pure-data dslV2 htmlRoute.
func ResaleRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := resaleDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > resaleMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, resaleMaxHTMLBytes)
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

// FormatResaleJSONDoc formats a resale JSON twin payload into DeclarativeFormattedDoc via reverb's pure-data dslV2
// routes.
func FormatResaleJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsResaleJSONMode(mode) || len(raw) == 0 || len(raw) > resaleMaxJSONBytes {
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

// FormatResaleJSONMode formats a resale JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatResaleJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatResaleJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func scholarlyDefaultExtractorID(mode string) string {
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

// ScholarlyRunHTML executes a research and scholarly HTML extractor via its pure-data dslV2 htmlRoute.
func ScholarlyRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := scholarlyDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > scholarlyMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, scholarlyMaxHTMLBytes)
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

// RunScholarlyHTMLMode executes a research and scholarly HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunScholarlyHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := ScholarlyRunHTML(mode, rawHTML, baseURL, scholarlyDefaultExtractorID(mode))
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

// FormatScholarlyJSONMode formats a research and scholarly JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatScholarlyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatScholarlyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatScholarlyTextMode formats a research and scholarly text/XML payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatScholarlyTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatScholarlyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func secDefaultExtractorID(mode string) string {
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

// SecurityIntelRunHTML executes a security intelligence HTML extractor via its pure-data dslV2 htmlRoute.
func SecurityIntelRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := securityIntelDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if mode == "bgp_he_html" {
		if len(rawHTML) > secBGPHEMaxBytes {
			rawHTML = truncateUTF8SafeFullDocGo(rawHTML, secBGPHEMaxBytes)
		}
	} else if len(rawHTML) > secMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, secMaxHTMLBytes)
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

// RunSecurityIntelHTMLMode executes a security intelligence HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunSecurityIntelHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := SecurityIntelRunHTML(mode, rawHTML, baseURL, secDefaultExtractorID(mode))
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

// FormatSecurityIntelJSONMode formats a security intelligence JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatSecurityIntelJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatSecurityIntelJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatSecurityIntelTextMode formats a security intelligence text payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatSecurityIntelTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatSecurityIntelTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RegisterSocialCreatorHTMLModes registers all Open Social & Creator HTML modes lazily.
func RegisterSocialCreatorHTMLModes() {
	registerSocialCreatorHTMLModes()
}

// IsSocialCreatorHTMLMode reports whether mode is one of the 7 social and creator HTML modes.
func IsSocialCreatorHTMLMode(mode string) bool {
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

// FormatSocialCreatorJSONMode formats a social and creator JSON payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatSocialCreatorJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatSocialCreatorJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsStoreAddonsHTMLMode reports whether mode is handled by Store Add-Ons HTML extractors.
func IsStoreAddonsHTMLMode(mode string) bool {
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

// StoreAddonsRunHTML executes a Store Add-Ons HTML extractor.
// Companion-only modes always return nil so they never preempt shopify_html.
func StoreAddonsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if mode == "shopify_filter_apps_html" || mode == "rebuy_searchanise_html" {
		return runCompanionNoOpHTML()
	}
	if id := storeDSLV2Modes[mode]; id != "" {
		return dispatchLegacyHTMLModeToDSLV2(id, rawHTML, baseURL, nil, extractorID)
	}
	return nil
}

func tradeDefaultExtractorID(mode string) string {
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

// TradeRunHTML executes a trade and sanctions HTML extractor via its pure-data dslV2 htmlRoute.
func TradeRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := tradeDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > tradeMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, tradeMaxHTMLBytes)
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

// RunTradeHTMLMode executes a trade and sanctions HTML extractor and returns JSON-marshaled
// DeclarativePostFetchResult.
func RunTradeHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := TradeRunHTML(mode, rawHTML, baseURL, tradeDefaultExtractorID(mode))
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

// FormatTradeJSONMode formats a trade and sanctions JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatTradeJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatTradeJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatTradeTextMode formats a trade and sanctions XML/text payload and returns JSON-marshaled
// DeclarativeFormattedDoc.
func FormatTradeTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatTradeTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}
