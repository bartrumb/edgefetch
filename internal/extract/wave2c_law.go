package extract

import (
	"strings"
)

const wave2cLawMaxJSONBytes = maxSiteJSONBytes

var wave2cLawSharedSpecAdapterIDs = map[string]string{
	"regulations_gov_json":    "regulations-gov",
	"congress_gov_json":       "congress-gov",
	"courtlistener_v4_json":   "courtlistener",
	"state_legislatures_json": "state-legislatures",
	"ecfr_api_json":           "ecfr",
}

var wave2cLawDSLV2HTMLModes = map[string]string{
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

// IsWave2cLawJSONMode reports whether mode is handled by Category I Federal Law & Courts JSON extractors.
func IsWave2cLawJSONMode(mode string) bool {
	_, ok := wave2cLawSharedSpecAdapterIDs[mode]
	return ok
}

// IsWave2cLawHTMLMode reports whether mode is handled by Category I Federal Law & Courts HTML extractors.
func IsWave2cLawHTMLMode(mode string) bool {
	_, ok := wave2cLawDSLV2HTMLModes[mode]
	return ok
}

func wave2cLawFormatSharedSpecDSL(mode string, raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	adapterID, okID := wave2cLawSharedSpecAdapterIDs[mode]
	if !okID {
		return nil, false
	}
	doc, ok := formatAdapterDSLV2CompanionJSON(adapterID, raw, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return doc, true
}

func wave2cLawRunHTMLCtx(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2cLawDSLV2HTMLModes[mode]
	if !ok || ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, ctx.rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
}
