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
	reAnchorDeclarationGo   = regexp.MustCompile(`(?s)<!\[CDATA\[.*?\]\]>|<[!?][A-Za-z][^>]*>`)
	anchorTrailingMarkRunes = map[rune]bool{'#': true, 0x00B6: true, 0x00A7: true, 0x1F517: true}
)

// AnchorTitle is a link of a page and its visible label.
type AnchorTitle struct {
	Href  string `json:"href"` // as written, entities decoded
	Label string `json:"label"`
}

// AnchorTitles returns every `<a href>` of rawHTML that has a usable label, in page order, once per distinct href.
// Labels shorter than 3 or longer than 140 characters, bare URLs and generic labels ("read more", "next", digits) are
// not usable. The label names the page in the URL list of `POST /v1/map`.
func AnchorTitles(rawHTML string) []AnchorTitle {
	titles := []AnchorTitle{}
	seen := map[string]bool{}
	src := strings.ReplaceAll(rawHTML, "\x00", "")
	src = strings.ReplaceAll(src, "<<!--", "&lt;<!--") // or the "<" would open a tag with the text after the comment
	src = stripHTMLCommentsLinearFullDocGo(src, max(1, len(src)))
	for _, tag := range []string{"script", "style", "svg", "noscript", "template"} {
		src = blankElementsGo(src, tag)
	}
	eachAnchorElementGo(src, func(attrs, inner string) {
		m := reAnchorHrefAttrGo.FindStringSubmatch(attrs)
		rawHref := ""
		if m != nil {
			rawHref = strings.TrimFunc(m[1]+m[2]+m[3], isAnchorSpaceGo)
		}
		if rawHref == "" || seen[rawHref] || strings.HasPrefix(rawHref, "#") || reAnchorSkipSchemeGo.MatchString(rawHref) {
			return
		}
		label := DecodeHTMLEntities(spaceTagsGo(inner))
		label = strings.TrimRightFunc(label, func(r rune) bool { return anchorTrailingMarkRunes[r] })
		label = reAnchorJSSpaceRunGo.ReplaceAllString(label, " ")
		label = strings.TrimFunc(label, isAnchorSpaceGo)
		n := len(utf16.Encode([]rune(label)))
		if n >= 3 && n <= 140 && !reAnchorURLLabelGo.MatchString(label) && !reAnchorGenericLabelGo.MatchString(label) {
			seen[rawHref] = true
			titles = append(titles, AnchorTitle{Href: DecodeHTMLEntities(rawHref), Label: label})
		}
	})
	return titles
}

// isAnchorSpaceGo is JavaScript's whitespace, which titles were always trimmed with.
func isAnchorSpaceGo(r rune) bool { return r == 0xFEFF || (r != 0x85 && unicode.IsSpace(r)) }

// blankElementsGo replaces every element called tag with a space. An unclosed script or style hides the rest of the
// page; an unclosed element of another kind hides nothing.
func blankElementsGo(src, tag string) string {
	var out strings.Builder
	var dead scannerDeadStateFullDocGo
	cursor, closeAt := 0, -2
	for {
		open := findNextValidCloseTagFoldGo(src, "<"+tag, cursor)
		if open < 0 {
			break
		}
		nameEnd := open + 1 + len(tag)
		gt, selfClosing, ok := skipHTMLTagEndQuoteAwareFullDocGo(src, nameEnd, &dead)
		out.WriteString(src[cursor:open])
		if !ok {
			return out.String()
		}
		cursor = gt + 1
		if !selfClosing {
			if closeAt != -1 && closeAt < cursor {
				closeAt = findNextValidCloseTagFoldGo(src, "</"+tag, cursor)
			}
			if closeAt < 0 {
				if tag == "script" || tag == "style" {
					return out.String()
				}
				continue
			}
			end := strings.IndexByte(src[closeAt:], '>')
			if end < 0 {
				return out.String()
			}
			cursor = closeAt + end + 1
		}
		out.WriteByte(' ')
	}
	if cursor == 0 {
		return src
	}
	out.WriteString(src[cursor:])
	return out.String()
}

// anchorTagGo is a tag that nextAnchorTagGo found.
type anchorTagGo struct {
	start, end           int
	name, attrs          string
	closing, selfClosing bool
}

// nextAnchorTagGo returns the first start or end tag of src at or after from. As in HTML, a tag name runs to the next
// space, "/" or ">", so in `<<a>` the first "<" is text and `<x<a>` is one tag.
func nextAnchorTagGo(src string, from int, dead *scannerDeadStateFullDocGo) (tag anchorTagGo, ok bool) {
	for pos := from; ; pos++ {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return tag, false
		}
		pos += rel
		nameAt := pos + 1
		closing := nameAt < len(src) && src[nameAt] == '/'
		if closing {
			nameAt++
		}
		if nameAt >= len(src) || !isASCIIAlphaByteSliceGo(src[nameAt]) {
			continue
		}
		nameEnd := nameAt
		for nameEnd < len(src) && !isTagNameBoundaryByteFullDocGo(src[nameEnd]) {
			nameEnd++
		}
		gt, selfClosing, found := 0, false, false
		if closing {
			gt = nameEnd + strings.IndexByte(src[nameEnd:], '>')
			found = gt >= nameEnd
		} else {
			gt, selfClosing, found = skipHTMLTagEndQuoteAwareFullDocGo(src, nameEnd, dead)
		}
		if !found { // no ">" is left, so no later "<" opens a tag either
			return tag, false
		}
		return anchorTagGo{pos, gt + 1, src[nameAt:nameEnd], src[nameEnd:gt], closing, selfClosing}, true
	}
}

// spaceTagsGo replaces every tag and markup declaration of a label with a space.
func spaceTagsGo(label string) string {
	var out strings.Builder
	var dead scannerDeadStateFullDocGo
	cursor := 0
	for {
		tag, ok := nextAnchorTagGo(label, cursor, &dead)
		if !ok {
			break
		}
		out.WriteString(label[cursor:tag.start])
		out.WriteByte(' ')
		cursor = tag.end
	}
	out.WriteString(label[cursor:])
	return reAnchorDeclarationGo.ReplaceAllString(out.String(), " ")
}

// eachAnchorElementGo visits the `<a>` elements with at most 600 characters of content.
func eachAnchorElementGo(src string, visit func(attrs, inner string)) {
	const maxInner = 600
	var dead scannerDeadStateFullDocGo
	closeAt := -2
	for pos := 0; ; {
		tag, ok := nextAnchorTagGo(src, pos, &dead)
		if !ok {
			return
		}
		pos = tag.end
		if tag.closing || tag.selfClosing || !strings.EqualFold(tag.name, "a") {
			continue
		}
		if closeAt < tag.end {
			if closeAt = findNextValidCloseTagFoldGo(src, "</a", tag.end); closeAt < 0 {
				return
			}
		}
		inner := src[tag.end:closeAt]
		if len(inner) > maxInner && UTF16Len(inner) > maxInner {
			continue
		}
		end := strings.IndexByte(src[closeAt:], '>')
		if end < 0 {
			return
		}
		visit(tag.attrs, inner)
		pos = closeAt + end + 1
	}
}

// ExtractAnchorTitlesFromHTML maps every resolved http(s) link of rawHTML (fragment removed) to its first usable label.
func ExtractAnchorTitlesFromHTML(rawHTML, baseURL string) map[string]string {
	titles := map[string]string{}
	for _, t := range AnchorTitles(rawHTML) {
		if resolved := resolveAnchorTitleURLGo(t.Href, baseURL); resolved != "" {
			if _, ok := titles[resolved]; !ok {
				titles[resolved] = t.Label
			}
		}
	}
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
