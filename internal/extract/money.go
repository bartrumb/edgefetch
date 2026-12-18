package extract

import (
	"strings"
)

const moneyMaxJSONBytes = maxSiteJSONBytes

var moneyDSLV2HTMLModes = map[string]string{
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

var moneyJSONModeAdapters = map[string]string{
	"fec_json":                  "fec",
	"senate_lda_json":           "senate-lda",
	"grants_gov_json":           "grants-gov",
	"propublica_nonprofit_json": "propublica-nonprofits",
	"irs_teos_json":             "irs-teos",
	"opencorporates_json":       "opencorporates",
	"state_sos_json":            "state-sos-business",
}

// IsMoneyJSONMode reports whether mode is handled by money and elections JSON dispatch.
func IsMoneyJSONMode(mode string) bool {
	switch mode {
	case "treasury_fiscal_json", "fpds_sam_awards_json", "sam_gov_json":
		return true
	}
	_, ok := moneyJSONModeAdapters[mode]
	return ok
}

// IsMoneyTextMode reports whether mode is handled by money and elections text/XML dispatch.
func IsMoneyTextMode(mode string) bool {
	return mode == "fpds_atom_xml"
}

// IsMoneyHTMLMode reports whether mode is handled by money and elections HTML fallback dispatch.
func IsMoneyHTMLMode(mode string) bool {
	_, ok := moneyDSLV2HTMLModes[mode]
	return ok
}

// FormatMoneyJSONDoc formats a money and elections JSON twin payload into a full DeclarativeFormattedDoc.
func FormatMoneyJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsMoneyJSONMode(mode) || len(raw) == 0 || len(raw) > moneyMaxJSONBytes {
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
	if adapterID := moneyJSONModeAdapters[mode]; adapterID != "" {
		return formatAdapterDSLV2CompanionJSON(adapterID, raw, origURL)
	}
	return nil, false
}

// FormatMoneyTextDoc formats a money and elections text/XML twin payload into a full DeclarativeFormattedDoc.
func FormatMoneyTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "fpds_atom_xml" || len(rawBody) == 0 || len(rawBody) > moneyMaxJSONBytes {
		return nil, false
	}
	return formatAdapterDSLV2XMLRouteParams("fpds-sam-contract-awards", []byte(rawBody), origURL, params)
}

func moneyRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	adapterID, ok := moneyDSLV2HTMLModes[mode]
	if !ok {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, ctx.rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
}
