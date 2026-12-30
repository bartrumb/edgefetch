package classify

import (
	"html"
	"strings"
)

const (
	browserCheckSummaryPoW    = "JavaScript / proof-of-work anti-bot interstitial"
	browserCheckSummaryFastly = "Fastly client-side JS challenge page"
)

// detectBrowserCheckPage recognises interstitials whose own script proves "this is a browser" and then loads the real
// page: the `/__meb_verify` SHA-256 proof of work, Fastly `/_fs-ch-` client challenges, hashcash shells, Anubis and
// `bot-need-challenge` pages. Such a page solves itself when a browser runs it, so every caller must treat a match as
// final. It is the only place these markers are listed: both WAF classifiers, the content-state classifier and (through
// them) the rendered-page check use it.
//
// visibleWords is the page's visible word count. Callers apply the structured-data, article and nav vetoes first; this
// function applies the word limits and ignores markers that appear only in visible text, comments, <pre>, <code>,
// <blockquote> or <textarea>.
func detectBrowserCheckPage(rawHTML, title string, visibleWords int) *WAFMatch {
	if visibleWords >= 250 || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	markup := stripWafDropBlocksLinear(stripHTMLCommentsLinear(capStringBytesUTF8(rawHTML, 98_304)), false, false)
	low := strings.ToLower(markup)
	match := func(vendor, signal, summary string, confidence float64) *WAFMatch {
		return &WAFMatch{Vendor: vendor, Category: "challenge", Confidence: confidence, Signals: []string{signal}, Summary: summary}
	}
	// The stock Anubis page explains itself in more than 100 words, so its own element ids count at any length below the
	// 250-word limit; its phrase alone needs a short page like every other marker.
	if hasAnubisPoWMarkers(low) && (visibleWords < 80 || hasAnubisStructure(low)) {
		return match("generic", "dom:js-pow-interstitial", browserCheckSummaryPoW, 0.90)
	}
	if visibleWords >= 80 {
		return nil
	}

	visible := ""
	visibleReady := false
	inMarkup := func(marker string) bool {
		n := strings.Count(low, marker)
		if n == 0 {
			return false
		}
		if !visibleReady {
			visibleReady = true
			visible = strings.ToLower(html.UnescapeString(reWafAnyTag.ReplaceAllString(stripWafDropBlocksLinear(markup, true, false), " ")))
		}
		return n > strings.Count(visible, marker)
	}
	title = strings.ToLower(strings.TrimSpace(title))
	switch {
	case inMarkup("/_fs-ch-"):
		return match("fastly", "dom:fastly-client-challenge", browserCheckSummaryFastly, 0.95)
	case inMarkup("/__meb_verify"),
		title == "verifying your browser" && strings.Contains(low, "<script"),
		title == "radware page" && (inMarkup("https://radware.com/") || inMarkup("perfdrive.com") || inMarkup("shieldsquare")),
		inMarkup("cdn.perfdrive.com/aperture"),
		inMarkup("validate.perfdrive.com"),
		hasHashcashPoWMarkers(low),
		visibleWords <= 3 && strings.Contains(low, "bot-need-challenge"),
		visibleWords < 25 && inMarkup("bot-need-challenge"):
		return match("generic", "dom:js-pow-interstitial", browserCheckSummaryPoW, 0.90)
	}
	return nil
}

// hasAnubisStructureCSGo reports the script elements and the asset path that only the Anubis gate itself serves.
func hasAnubisStructure(lowerBody string) bool {
	return strings.Contains(lowerBody, "/.within.website/x/xess/") &&
		(strings.Contains(lowerBody, `id="anubis_version"`) || strings.Contains(lowerBody, `id='anubis_version'`) ||
			strings.Contains(lowerBody, `id="anubis_challenge"`) || strings.Contains(lowerBody, `id='anubis_challenge'`))
}
