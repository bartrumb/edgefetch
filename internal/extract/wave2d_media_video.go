package extract

import (
	"bytes"
	"net/url"
	"strings"
)

const (
	wave2dMaxJSONBytes = 4 * 1024 * 1024
	wave2dMaxXMLBytes  = 4 * 1024 * 1024
	wave2dMaxHTMLBytes = 1024 * 1024
)

// wave2dMediaVideoDSLV2HTMLModes maps every M4A Group B HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batch 41). The names stay valid so packs and older manifests that still say
// `uses: legacy/<mode>` keep loading and produce the adapter route's output.
var wave2dMediaVideoDSLV2HTMLModes = map[string]string{
	"brightspot_html":          "brightspot",
	"wp_vip_newspack_html":     "wordpress-vip-newspack",
	"nyt_html":                 "nyt-api",
	"npr_pbs_html":             "npr-pbs",
	"medium_html":              "medium",
	"newsletter_archives_html": "newsletter-archives",
	"newswire_html":            "newswire-pack",
	"podcasts_apple_html":      "podcasts-apple-lookup",
	"vimeo_html":               "vimeo",
	"wistia_html":              "wistia",
	"brightcove_html":          "brightcove",
	"jwplayer_html":            "jwplayer",
	"twitch_kick_html":         "twitch-kick",
	"rumble_odysee_html":       "rumble-odysee",
}

// IsWave2dMediaVideoJSONMode reports whether mode is handled by M4A Group B (US News & Video) JSON formatters.
func IsWave2dMediaVideoJSONMode(mode string) bool {
	switch mode {
	case "nyt_api_json",
		"medium_json",
		"newsletter_ghost_json",
		"apple_podcast_lookup_json",
		"twitch_kick_json",
		"rumble_odysee_json":
		return true
	default:
		return false
	}
}

// IsWave2dMediaVideoTextMode reports whether mode is handled by M4A Group B text/XML formatters.
func IsWave2dMediaVideoTextMode(mode string) bool {
	switch mode {
	case "npr_pbs_rss_xml",
		"medium_xssi_json",
		"medium_rss_xml",
		"newsletter_rss_xml",
		"newswire_rss_xml":
		return true
	default:
		return false
	}
}

// IsWave2dMediaVideoHTMLMode reports whether mode is handled by M4A Group B HTML fallback extractors.
func IsWave2dMediaVideoHTMLMode(mode string) bool {
	_, ok := wave2dMediaVideoDSLV2HTMLModes[mode]
	return ok
}

// FormatWave2dMediaVideoJSONDoc formats an M4A Group B JSON twin payload (including Medium linear anti-XSSI stripping).
func FormatWave2dMediaVideoJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dMediaVideoJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dMaxJSONBytes {
		return nil, false
	}
	if mode == "medium_json" {
		return formatAdapterDSLV2CompanionJSON("medium", raw, origURL)
	}

	payload := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}

	switch mode {
	case "apple_podcast_lookup_json":
		return formatAdapterDSLV2CompanionJSON("podcasts-apple-lookup", payload, origURL)
	case "nyt_api_json":
		return formatAdapterDSLV2CompanionJSON("nyt-api", payload, origURL)
	case "twitch_kick_json":
		return formatAdapterDSLV2CompanionJSON("twitch-kick", payload, origURL)
	case "rumble_odysee_json":
		return formatAdapterDSLV2CompanionJSON("rumble-odysee", payload, origURL)
	case "newsletter_ghost_json":
		return formatAdapterDSLV2CompanionJSON("newsletter-archives", payload, origURL)
	}
	return nil, false
}

// FormatWave2dMediaVideoTextDoc formats an M4A Group B text/XML payload into a DeclarativeFormattedDoc.
func FormatWave2dMediaVideoTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dMediaVideoTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2dMaxXMLBytes {
		return nil, false
	}
	switch mode {
	case "medium_xssi_json":
		return formatAdapterDSLV2CompanionJSON("medium", []byte(rawBody), origURL)
	case "npr_pbs_rss_xml":
		return formatAdapterDSLV2XMLRoute("npr-pbs", []byte(rawBody), origURL)
	case "medium_rss_xml":
		return formatAdapterDSLV2XMLRoute("medium", []byte(rawBody), origURL)
	case "newsletter_rss_xml":
		return formatAdapterDSLV2XMLRoute("newsletter-archives", []byte(rawBody), origURL)
	case "newswire_rss_xml":
		return formatAdapterDSLV2XMLRoute("newswire-pack", []byte(rawBody), origURL)
	}
	return nil, false
}

// Wave2dMediaVideoRunHTML executes an M4A Group B post-fetch HTML extractor.
func Wave2dMediaVideoRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2dMediaVideoDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

func wave2dContainsASCIIFold(haystack, needleLower string) bool {
	return indexFoldASCIIExtract(haystack, needleLower) >= 0
}
