package extract

import (
	"net/url"
	"strings"
)

const wave2cMoneyMaxJSONBytes = maxSiteJSONBytes

var wave2cMoneyDSLV2HTMLModes = map[string]string{
	"irs_teos_html":             "irs-teos",
	"fec_html":                  "fec",
	"senate_lda_html":           "senate-lda",
	"sam_gov_html":              "sam-gov",
	"grants_gov_html":           "grants-gov",
	"fpds_sam_awards_html":      "fpds-sam-contract-awards",
	"treasury_fiscal_html":      "treasury-fiscal-data",
	"fdic_bankfind_html":        "fdic-bankfind",
	"cfpb_complaints_html":      "cfpb-complaints",
	"ncua_html":                 "ncua-credit-unions",
	"propublica_nonprofit_html": "propublica-nonprofits",
	"opencorporates_html":       "opencorporates",
	"state_sos_html":            "state-sos-business",
}

var wave2cMoneyJSONModeAdapters = map[string]string{
	"fec_json":                  "fec",
	"senate_lda_json":           "senate-lda",
	"grants_gov_json":           "grants-gov",
	"propublica_nonprofit_json": "propublica-nonprofits",
	"irs_teos_json":             "irs-teos",
	"opencorporates_json":       "opencorporates",
	"state_sos_json":            "state-sos-business",
}

// IsWave2cMoneyJSONMode reports whether mode is handled by Category J JSON dispatch.
func IsWave2cMoneyJSONMode(mode string) bool {
	switch mode {
	case "treasury_fiscal_json", "fpds_sam_awards_json", "sam_gov_json":
		return true
	}
	_, ok := wave2cMoneyJSONModeAdapters[mode]
	return ok
}

// IsWave2cMoneyTextMode reports whether mode is handled by Category J text/XML dispatch.
func IsWave2cMoneyTextMode(mode string) bool {
	return mode == "fpds_atom_xml"
}

// IsWave2cMoneyHTMLMode reports whether mode is handled by Category J HTML fallback dispatch.
func IsWave2cMoneyHTMLMode(mode string) bool {
	_, ok := wave2cMoneyDSLV2HTMLModes[mode]
	return ok
}

// FormatWave2cMoneyJSONMode formats a Category J JSON twin payload and returns rendered markdown.
func FormatWave2cMoneyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyJSONDoc formats a Category J JSON twin payload into a full DeclarativeFormattedDoc.
func FormatWave2cMoneyJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cMoneyJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cMoneyMaxJSONBytes {
		return nil, false
	}
	switch mode {
	case "treasury_fiscal_json":
		return formatAdapterDSLV2CompanionJSON("treasury-fiscal-data", raw, origURL)
	case "fpds_sam_awards_json":
		return formatAdapterDSLV2HostRouteJSON("fpds-sam-contract-awards", "api.sam.gov", raw, origURL)
	case "sam_gov_json":
		return formatAdapterDSLV2HostRouteJSON("sam-gov", "api.sam.gov", raw, origURL)
	}
	if adapterID := wave2cMoneyJSONModeAdapters[mode]; adapterID != "" {
		return formatAdapterDSLV2CompanionJSON(adapterID, raw, origURL)
	}
	return nil, false
}

// FormatWave2cMoneyTextMode formats a Category J text/XML twin payload and returns rendered markdown.
func FormatWave2cMoneyTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyTextDoc formats a Category J text/XML twin payload into a full DeclarativeFormattedDoc.
func FormatWave2cMoneyTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "fpds_atom_xml" || len(rawBody) == 0 || len(rawBody) > wave2cMoneyMaxJSONBytes {
		return nil, false
	}
	return formatAdapterDSLV2XMLRouteParams("fpds-sam-contract-awards", []byte(rawBody), origURL, params)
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

func wave2cMoneyRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	adapterID, ok := wave2cMoneyDSLV2HTMLModes[mode]
	if !ok {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, ctx.rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
}
