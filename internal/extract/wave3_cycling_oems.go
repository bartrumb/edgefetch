package extract

import (
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave3CyclingMaxHTMLBytes    = 2 * 1024 * 1024
	wave3CyclingStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3CyclingMaxJSONBytes    = maxSiteJSONBytes / 2
)

// wave3CyclingOEMsDSLV2HTMLModes maps Category O2 Cycling OEMs, Geometry & E-Bike Safety HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3CyclingOEMsDSLV2HTMLModes = map[string]string{
	"qbp_frame_brands_html":       "qbp-frame-brands",
	"mtb_geometry_brands_html":    "mtb-geometry-brands",
	"geometrygeeks_99spokes_html": "geometrygeeks-99spokes",
	"sheldon_brown_html":          "sheldon-brown",
	"ul_product_iq_html":          "ul-product-iq",
	"e_bike_state_laws_html":      "e-bike-state-laws",
	"cpsc_ebike_incidents_html":   "cpsc-ebike-incidents",
}

// registerBuiltinHTMLModesWave3CyclingOems registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3CyclingOems() {
	registerWave3CyclingOEMsHTMLModes()
}

// RegisterWave3CyclingOEMsHTMLModes registers all Category O2 HTML modes (#350-#358) lazily.
func RegisterWave3CyclingOEMsHTMLModes() {
	registerWave3CyclingOEMsHTMLModes()
}

func registerWave3CyclingOEMsHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3CyclingOEMsDSLV2HTMLModes)
}

// IsWave3CyclingOEMsHTMLMode reports whether mode is one of the Category O2 HTML modes (#352-#358).
func IsWave3CyclingOEMsHTMLMode(mode string) bool {
	_, ok := wave3CyclingOEMsDSLV2HTMLModes[mode]
	return ok
}

func wave3CyclingDefaultExtractorID(mode string) string {
	return wave3CyclingOEMsDSLV2HTMLModes[mode]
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

// RunWave3CyclingOEMsHTMLMode executes a Category O2 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3CyclingOEMsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3CyclingOEMsRunHTML(mode, rawHTML, baseURL, wave3CyclingDefaultExtractorID(mode))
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
