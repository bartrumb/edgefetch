package extract

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

var (
	reAnchorHrefAttrGo      = regexp.MustCompile(`(?i)\bhref[ \t\r\n]*=[ \t\r\n]*(?:"([^"]*)"|'([^']*)'|([^\s>"']+))`)
	reAnchorSkipSchemeGo    = regexp.MustCompile(`(?i)^(?:javascript|mailto|tel|data):`)
	reAnchorJSSpaceRunGo    = regexp.MustCompile(`[\s\x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]+`)
	reAnchorURLLabelGo      = regexp.MustCompile(`(?i)^https?://`)
	reAnchorGenericLabelGo  = regexp.MustCompile(`(?i)^(?:read more|learn more|click here|see more|more|link|here|view|open|next|prev|previous|\d+)$`)
	anchorTrailingMarkRunes = map[rune]bool{'#': true, 0x00B6: true, 0x00A7: true, 0x1F517: true}
)

// ExtractAnchorTitlesFromHTML maps every resolved http(s) `<a href>` of rawHTML (fragment removed) to the anchor's
// visible label, keeping the first usable label per URL. Labels shorter than 3 or longer than 140 characters, bare
// URLs and generic labels ("read more", "next", digits) are skipped. It is the label source for `POST /v1/map`
// homepage entries (extractAnchorTitlesFromHtml in hub/src/map-crawl.ts).
func ExtractAnchorTitlesFromHTML(rawHTML, baseURL string) map[string]string {
	titles := map[string]string{}
	cleaned := stripHTMLTagsLinearFullDocGo(
		stripHTMLCommentsLinearFullDocGo(rawHTML, maxHTMLScanCharsFullDocGo),
		[]string{"script", "style", "svg", "noscript", "template"},
		" ",
		maxHTMLScanCharsFullDocGo,
	)
	replacePairedHTMLElementsLinearFullDocGo(cleaned, []string{"a"}, func(_, _, attrs, inner string) string {
		m := reAnchorHrefAttrGo.FindStringSubmatch(attrs)
		rawHref := ""
		if m != nil {
			rawHref = strings.TrimSpace(m[1] + m[2] + m[3])
		}
		if rawHref == "" || strings.HasPrefix(rawHref, "#") || reAnchorSkipSchemeGo.MatchString(rawHref) {
			return ""
		}
		resolved := resolveAnchorTitleURLGo(DecodeHTMLEntities(rawHref), baseURL)
		if resolved == "" {
			return ""
		}
		if _, ok := titles[resolved]; ok {
			return ""
		}
		label := DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinearFullDocGo(inner, " ", 1200))
		label = strings.TrimRightFunc(label, func(r rune) bool { return anchorTrailingMarkRunes[r] })
		label = reAnchorJSSpaceRunGo.ReplaceAllString(label, " ")
		label = strings.TrimFunc(label, func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
		n := len(utf16.Encode([]rune(label)))
		if n >= 3 && n <= 140 && !reAnchorURLLabelGo.MatchString(label) && !reAnchorGenericLabelGo.MatchString(label) {
			titles[resolved] = label
		}
		return ""
	}, maxHTMLScanCharsFullDocGo, 600)
	return titles
}

// resolveAnchorTitleURLGo resolves href against baseURL like `new URL(href, base)` and returns the http(s) result
// without its fragment, or "" when it does not resolve.
func resolveAnchorTitleURLGo(href, baseURL string) string {
	ref, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return ""
	}
	if !ref.IsAbs() {
		base, err := url.Parse(baseURL)
		if err != nil || !base.IsAbs() {
			return ""
		}
		ref = base.ResolveReference(ref)
	}
	scheme := strings.ToLower(ref.Scheme)
	if (scheme != "https" && scheme != "http") || ref.Host == "" {
		return ""
	}
	ref.Scheme = scheme
	ref.Host = strings.ToLower(ref.Host)
	if (scheme == "https" && strings.HasSuffix(ref.Host, ":443")) || (scheme == "http" && strings.HasSuffix(ref.Host, ":80")) {
		ref.Host = ref.Host[:strings.LastIndexByte(ref.Host, ':')]
	}
	if ref.Path == "" {
		ref.Path, ref.RawPath = "/", ""
	}
	ref.Fragment, ref.RawFragment = "", ""
	return ref.String()
}
