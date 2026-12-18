package extract

import (
	"strings"
)

const lawMaxJSONBytes = maxSiteJSONBytes

var lawSharedSpecAdapterIDs = map[string]string{
	"regulations_gov_json":    "regulations-gov",
	"congress_gov_json":       "congress-gov",
	"courtlistener_v4_json":   "courtlistener",
	"state_legislatures_json": "state-legislatures",
	"ecfr_api_json":           "ecfr",
}

var lawDSLV2HTMLModes = map[string]string{
	"congress_gov_html":       "congress-gov",
	"regulations_gov_html":    "regulations-gov",
	"courtlistener_html":      "courtlistener",
	"supremecourt_html":       "supremecourt-gov",
	"uscode_house_html":       "uscode-house",
	"state_legislatures_html": "state-legislatures",
	"municode_html":           "municode",
	"ecode360_html":           "ecode360-general-code",
	"amlegal_html":            "american-legal-publishing",
}

// IsLawJSONMode reports whether mode is handled by Category I Federal Law & Courts JSON extractors.
func IsLawJSONMode(mode string) bool {
	_, ok := lawSharedSpecAdapterIDs[mode]
	return ok
}

// IsLawHTMLMode reports whether mode is handled by Category I Federal Law & Courts HTML extractors.
func IsLawHTMLMode(mode string) bool {
	_, ok := lawDSLV2HTMLModes[mode]
	return ok
}

func lawFormatSharedSpecDSL(mode string, raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	adapterID, okID := lawSharedSpecAdapterIDs[mode]
	if !okID {
		return nil, false
	}
	doc, ok := formatAdapterDSLV2CompanionJSON(adapterID, raw, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return doc, true
}

func lawRunHTMLCtx(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := lawDSLV2HTMLModes[mode]
	if !ok || ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, ctx.rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
}
