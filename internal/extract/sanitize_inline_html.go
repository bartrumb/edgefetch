// Quote-aware inline HTML tag scanning, dangerous and hidden subtree stripping,
// simple HTML table conversion, and inline HTML-to-Markdown normalization in prose.
package extract

import (
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

func stripHtmlCommentsLinear(s string, allowPdfPageMarkers bool) string {
	pos := strings.Index(s, "<!--")
	if pos < 0 {
		return s
	}
	n := len(s)
	nextStd := -2
	nextBang := -2
	noCloseFrom := -1
	var sb strings.Builder
	wroteAny := false
	cursor := 0

	for pos >= 0 {
		bodyStart := pos + 4
		closeEnd := -1
		if bodyStart < n && s[bodyStart] == '>' {
			closeEnd = bodyStart + 1
		} else if bodyStart+1 < n && s[bodyStart] == '-' && s[bodyStart+1] == '>' {
			closeEnd = bodyStart + 2
		} else if noCloseFrom < 0 || bodyStart < noCloseFrom {
			if nextStd != -1 && nextStd < bodyStart {
				rel := strings.Index(s[bodyStart:], "-->")
				if rel < 0 {
					nextStd = -1
				} else {
					nextStd = bodyStart + rel
				}
			}
			if nextBang != -1 && nextBang < bodyStart {
				rel := strings.Index(s[bodyStart:], "--!>")
				if rel < 0 {
					nextBang = -1
				} else {
					nextBang = bodyStart + rel
				}
			}
			if nextStd < 0 && nextBang < 0 {
				if noCloseFrom < 0 || bodyStart < noCloseFrom {
					noCloseFrom = bodyStart
				}
			} else if nextStd >= 0 && (nextBang < 0 || nextStd <= nextBang) {
				closeEnd = nextStd + 3
			} else {
				closeEnd = nextBang + 4
			}
		}

		if closeEnd < 0 {
			// No `-->` or `--!>` exists anywhere after `pos + 4`: jump directly to any abrupt `<!-->` / `<!--->` if present!
			abrupt1 := strings.Index(s[bodyStart:], "<!-->")
			abrupt2 := strings.Index(s[bodyStart:], "<!--->")
			if abrupt1 < 0 && abrupt2 < 0 {
				break
			}
			if abrupt1 >= 0 && (abrupt2 < 0 || abrupt1 <= abrupt2) {
				pos = bodyStart + abrupt1
			} else {
				pos = bodyStart + abrupt2
			}
			continue
		}
		if allowPdfPageMarkers {
			lineStart := strings.LastIndexByte(s[:pos], '\n') + 1
			lineEndRel := strings.IndexByte(s[closeEnd:], '\n')
			lineEnd := n
			if lineEndRel >= 0 {
				lineEnd = closeEnd + lineEndRel
			}
			if strings.Trim(s[lineStart:pos], " \t") == "" && strings.Trim(s[closeEnd:lineEnd], " \t\r") == "" &&
				isVerifiedPdfPageMarkerLine(s[pos:closeEnd]) {
				if !wroteAny {
					sb.Grow(n)
					wroteAny = true
				}
				sb.WriteString(s[cursor:closeEnd])
				cursor = closeEnd
				rel := strings.Index(s[cursor:], "<!--")
				if rel < 0 {
					break
				}
				pos = cursor + rel
				continue
			}
		}
		if pos > cursor {
			if !wroteAny {
				sb.Grow(n)
				wroteAny = true
			}
			sb.WriteString(s[cursor:pos])
		}
		cursor = closeEnd
		rel := strings.Index(s[cursor:], "<!--")
		if rel < 0 {
			break
		}
		pos = cursor + rel
	}
	if cursor == 0 {
		return s
	}
	if !wroteAny {
		return s[cursor:]
	}
	if cursor < n {
		sb.WriteString(s[cursor:])
	}
	return sb.String()
}

type parsedHTMLTag struct {
	start       int
	end         int
	tagLower    string
	rawTag      string
	attrs       string
	isClosing   bool
	selfClosing bool
}

func scanNextHTMLTagQuoteAware(s string, from int, noCloseDbl *bool, noCloseSgl *bool) (parsedHTMLTag, bool) {
	n := len(s)
	i := from
	for i < n {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			return parsedHTMLTag{}, false
		}
		lt := i + rel
		if lt+1 >= n {
			return parsedHTMLTag{}, false
		}
		p := lt + 1
		isClosing := false
		if s[p] == '/' {
			isClosing = true
			p++
		}
		if p >= n || !((s[p] >= 'a' && s[p] <= 'z') || (s[p] >= 'A' && s[p] <= 'Z')) {
			i = lt + 1
			continue
		}
		nameStart := p
		for p < n && ((s[p] >= 'a' && s[p] <= 'z') || (s[p] >= 'A' && s[p] <= 'Z') || (s[p] >= '0' && s[p] <= '9') || s[p] == '-' || s[p] == ':') {
			p++
		}
		if p < n && s[p] != '>' && s[p] != '/' && !isASCIIWhitespaceByte(s[p]) {
			i = lt + 1
			continue
		}
		nameLower := asciiLowerExtractString(s[nameStart:p])
		attrStart := p
		if isClosing {
			relGt := strings.IndexByte(s[p:], '>')
			if relGt < 0 {
				return parsedHTMLTag{}, false
			}
			gtIdx := p + relGt
			return parsedHTMLTag{
				start:       lt,
				end:         gtIdx + 1,
				tagLower:    nameLower,
				rawTag:      s[lt : gtIdx+1],
				attrs:       s[attrStart:gtIdx],
				isClosing:   true,
				selfClosing: false,
			}, true
		}
		j := p
		var quote byte
		for j < n {
			c := s[j]
			if quote != 0 {
				if c == quote {
					quote = 0
				}
			} else {
				if c == '"' && !*noCloseDbl && htmlquote.OpensValue(s, j) {
					quote = '"'
				} else if c == '\'' && !*noCloseSgl && htmlquote.OpensValue(s, j) {
					quote = '\''
				} else if c == '>' {
					break
				}
			}
			j++
		}
		if j < n && s[j] == '>' {
			attrEnd := j
			selfClosing := false
			if !isClosing && attrEnd > attrStart && s[attrEnd-1] == '/' {
				selfClosing = true
				attrEnd--
			}
			return parsedHTMLTag{
				start:       lt,
				end:         j + 1,
				tagLower:    nameLower,
				rawTag:      s[lt : j+1],
				attrs:       s[attrStart:attrEnd],
				isClosing:   isClosing,
				selfClosing: selfClosing,
			}, true
		}
		if quote == '"' {
			*noCloseDbl = true
			continue
		}
		if quote == '\'' {
			*noCloseSgl = true
			continue
		}
		return parsedHTMLTag{}, false
	}
	return parsedHTMLTag{}, false
}

var dangerousHTMLBlockSet = map[string]bool{
	"script":   true,
	"style":    true,
	"textarea": true,
	"title":    true,
	"xmp":      true,
	"iframe":   true,
	"object":   true,
	"embed":    true,
	"applet":   true,
	"svg":      true,
	"math":     true,
	"form":     true,
	"noscript": true,
	"template": true,
	"head":     true,
	"meta":     true,
	"link":     true,
	"base":     true,
}

func isHTMLTagBoundaryByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r' || b == '/' || b == '>'
}

func findNextValidCloseTag(lower, src, closeNeedle string, from int) int {
	pos := from
	for pos < len(lower) {
		rel := strings.Index(lower[pos:], closeNeedle)
		if rel < 0 {
			return -1
		}
		hit := pos + rel
		after := hit + len(closeNeedle)
		if after < len(src) && isHTMLTagBoundaryByte(src[after]) {
			return hit
		}
		pos = after
	}
	return -1
}

func stripDangerousHTMLSubtrees(s string) string {
	cur := s
	for pass := 0; pass < 8 && strings.IndexByte(cur, '<') >= 0 && strings.IndexByte(cur, '>') >= 0; pass++ {
		next := stripDangerousHTMLSubtreesOnce(cur)
		if next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

func stripDangerousHTMLSubtreesOnce(s string) string {
	var sb strings.Builder
	noDbl, noSgl := false, false
	last := 0
	pos := 0
	changed := false
	var lower string
	var cachedClose map[string]int

	for pos < len(s) {
		tag, ok := scanNextHTMLTagQuoteAware(s, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if dangerousHTMLBlockSet[tag.tagLower] {
			if !changed && sb.Cap() == 0 {
				sb.Grow(len(s))
			}
			sb.WriteString(s[last:tag.start])
			changed = true
			if tag.isClosing || tag.selfClosing || tag.tagLower == "meta" || tag.tagLower == "link" || tag.tagLower == "base" || tag.tagLower == "embed" {
				last = tag.end
				pos = tag.end
				continue
			}
			if cachedClose == nil {
				lower = asciiLowerExtractString(s)
				cachedClose = make(map[string]int)
			}
			closePos, seen := cachedClose[tag.tagLower]
			if !seen || (closePos != -1 && closePos < tag.end) {
				closePos = findNextValidCloseTag(lower, s, "</"+tag.tagLower, tag.end)
				cachedClose[tag.tagLower] = closePos
			}
			if closePos < 0 {
				if tag.tagLower == "script" || tag.tagLower == "style" || tag.tagLower == "textarea" || tag.tagLower == "title" || tag.tagLower == "xmp" {
					if len(s) > tag.start && s[len(s)-1] == '\n' {
						last = len(s) - 1
					} else {
						last = len(s)
					}
					break
				}
				last = tag.end
				pos = tag.end
				continue
			}
			closeEndRel := strings.IndexByte(s[closePos+2+len(tag.tagLower):], '>')
			if closeEndRel < 0 {
				if len(s) > tag.start && s[len(s)-1] == '\n' {
					last = len(s) - 1
				} else {
					last = len(s)
				}
				break
			}
			closeEnd := closePos + 2 + len(tag.tagLower) + closeEndRel + 1
			last = closeEnd
			pos = closeEnd
			continue
		}
		pos = tag.end
	}
	if !changed {
		return s
	}
	if last < len(s) {
		sb.WriteString(s[last:])
	}
	return sb.String()
}

var sanitizeVoidHTMLTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true,
	"input": true, "link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

var sanitizeHiddenOrChromeClasses = map[string]bool{
	"sr-only": true, "visually-hidden": true, "screenreader-only": true, "hideme": true,
	"unitheader-banner": true, "js-comment-minimize": true, "js-comment-hide-button": true,
	"js-suggestion-button-placeholder": true, "js-clipboard-copy": true, "zeroclipboard-container": true,
	"doc-anchor": true, "documentation-idlink": true, "headerlink": true, "pilcrow": true,
	"mw-editsection": true, "mw-editsection-bracket": true, "mw-editsection-divider": true,
	"sphinxsidebar": true, "katex-html": true, "mwe-math-fallback-image-inline": true,
	"mwe-math-fallback-image-display": true, "lnt": true, "line-numbers-rows": true,
	"line-numbers-wrapper": true, "hljs-ln-numbers": true, "swiper-slide-duplicate": true,
	"slick-cloned": true, "splide__slide--clone": true, "flickity-cloned": true,
	"glide__slide--clone": true, "owl-cloned": true,
}

var strippedLandmarkRoles = map[string]bool{
	"navigation": true, "search": true, "banner": true, "contentinfo": true,
	"dialog": true, "alertdialog": true, "menu": true, "menubar": true, "toolbar": true,
}

func isHiddenInlineStyle(styleVal string) bool {
	for _, decl := range strings.Split(styleVal, ";") {
		d := strings.TrimSpace(asciiLowerExtractString(decl))
		if d == "" {
			continue
		}
		colon := strings.IndexByte(d, ':')
		if colon <= 0 {
			continue
		}
		prop := strings.TrimSpace(d[:colon])
		val := strings.TrimSpace(d[colon+1:])
		switch prop {
		case "display":
			if val == "none" || strings.HasPrefix(val, "none ") || strings.HasPrefix(val, "none!") {
				return true
			}
		case "visibility":
			if val == "hidden" || strings.HasPrefix(val, "hidden ") || strings.HasPrefix(val, "hidden!") {
				return true
			}
		case "opacity":
			trimmedZero := strings.TrimRight(strings.TrimPrefix(val, "0."), "0")
			if val == "0" || (strings.HasPrefix(val, "0.") && trimmedZero == "" && len(val) > 2) {
				return true
			}
		case "font-size":
			if val == "0" || val == "0px" || val == "0em" || val == "0rem" || val == "0%" || val == "0pt" {
				return true
			}
		}
	}
	return false
}

func shouldStripHiddenOrChromeOpenTag(tagLower, attrStr string) bool {
	if attrStr == "" || tagLower == "html" || tagLower == "body" || tagLower == "main" || tagLower == "article" {
		return false
	}
	lowAttr := asciiLowerExtractString(attrStr)
	if !strings.Contains(lowAttr, "hidden") && !strings.Contains(lowAttr, "style") &&
		!strings.Contains(lowAttr, "role") && !strings.Contains(lowAttr, "class") {
		return false
	}
	attrs := parseHTMLTagAttrs(attrStr)
	if hv, hasHidden := attrs["hidden"]; hasHidden {
		hvTrim := strings.TrimSpace(asciiLowerExtractString(hv))
		if hvTrim != "false" && hvTrim != "0" {
			return true
		}
	}
	if sv, hasStyle := attrs["style"]; hasStyle && sv != "" {
		if !strings.Contains(lowAttr, "mwe-math") && !strings.Contains(lowAttr, "katex-mathml") && !strings.Contains(lowAttr, "mjx-assistive") {
			if isHiddenInlineStyle(sv) {
				return true
			}
		}
	}
	if rv, hasRole := attrs["role"]; hasRole && strippedLandmarkRoles[strings.TrimSpace(asciiLowerExtractString(rv))] {
		return true
	}
	if isAriaHiddenStrippedTag(tagLower) && strings.TrimSpace(asciiLowerExtractString(attrs["aria-hidden"])) == "true" {
		return true
	}
	if cv, hasClass := attrs["class"]; hasClass && cv != "" {
		lowClass := asciiLowerExtractString(cv)
		hasDNoneOrTw := false
		for _, tok := range strings.Fields(lowClass) {
			if sanitizeHiddenOrChromeClasses[tok] {
				return true
			}
			if tok == "d-none" || tok == "tw-hidden" {
				hasDNoneOrTw = true
			}
		}
		if hasDNoneOrTw && !strings.Contains(lowClass, "-block") && !strings.Contains(lowClass, "-flex") &&
			!strings.Contains(lowClass, "-inline") && !strings.Contains(lowClass, "-grid") &&
			!strings.Contains(lowClass, "-table") && !strings.Contains(lowClass, ":block") &&
			!strings.Contains(lowClass, ":flex") && !strings.Contains(lowClass, ":inline") &&
			!strings.Contains(lowClass, ":grid") && !strings.Contains(lowClass, ":table") {
			return true
		}
	}
	return false
}

func stripSanitizeHiddenAndChromeSubtrees(s string) string {
	if !containsAnyFoldASCIIExtract(s, "hidden", "style", "role", "class") {
		return s
	}
	var sb strings.Builder
	noDbl, noSgl := false, false
	lastKeepIdx := 0
	skipTag := ""
	skipDepth := 0
	skipStartIdx := 0
	changed := false
	pos := 0

	for pos < len(s) {
		tag, ok := scanNextHTMLTagQuoteAware(s, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if tag.attrs != "" && tag.attrs[0] != ' ' && tag.attrs[0] != '\t' && tag.attrs[0] != '\n' && tag.attrs[0] != '\r' && tag.attrs[0] != '\f' && tag.attrs[0] != '/' {
			pos = tag.end
			continue
		}
		isSelfClosing := !tag.isClosing && (sanitizeVoidHTMLTags[tag.tagLower] || tag.selfClosing)
		if skipDepth > 0 {
			if tag.tagLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						lastKeepIdx = tag.end
					}
				} else if !isSelfClosing {
					skipDepth++
				}
			}
			pos = tag.end
			continue
		}
		if !tag.isClosing && shouldStripHiddenOrChromeOpenTag(tag.tagLower, tag.attrs) {
			if !changed && sb.Cap() == 0 {
				sb.Grow(len(s))
			}
			sb.WriteString(s[lastKeepIdx:tag.start])
			changed = true
			if isSelfClosing {
				lastKeepIdx = tag.end
			} else {
				skipTag = tag.tagLower
				skipDepth = 1
				skipStartIdx = tag.start
			}
		}
		pos = tag.end
	}
	if !changed && skipDepth == 0 {
		return s
	}
	if skipDepth > 0 {
		sb.WriteString(s[skipStartIdx:])
	} else if lastKeepIdx < len(s) {
		sb.WriteString(s[lastKeepIdx:])
	}
	return sb.String()
}

func parseHTMLTagAttrs(attrStr string) map[string]string {
	res := make(map[string]string)
	i := 0
	n := len(attrStr)
	for i < n {
		for i < n && (isASCIIWhitespaceByte(attrStr[i]) || attrStr[i] == '/') {
			i++
		}
		if i >= n {
			break
		}
		kStart := i
		for i < n && !isASCIIWhitespaceByte(attrStr[i]) && attrStr[i] != '=' && attrStr[i] != '/' {
			i++
		}
		if i == kStart {
			i++
			continue
		}
		key := asciiLowerExtractString(attrStr[kStart:i])
		ws := i
		for ws < n && isASCIIWhitespaceByte(attrStr[ws]) {
			ws++
		}
		if ws < n && attrStr[ws] == '=' {
			vPos := ws + 1
			for vPos < n && isASCIIWhitespaceByte(attrStr[vPos]) {
				vPos++
			}
			if vPos < n && (attrStr[vPos] == '"' || attrStr[vPos] == '\'') {
				q := attrStr[vPos]
				vEnd := strings.IndexByte(attrStr[vPos+1:], q)
				if vEnd >= 0 {
					res[key] = attrStr[vPos+1 : vPos+1+vEnd]
					i = vPos + 1 + vEnd + 1
					continue
				}
			}
			vStart := vPos
			for vPos < n && !isASCIIWhitespaceByte(attrStr[vPos]) {
				vPos++
			}
			res[key] = attrStr[vStart:vPos]
			i = vPos
		} else {
			res[key] = ""
			i = ws
		}
	}
	return res
}

func hasInlineEventHandlerAttr(attrStr string) bool {
	attrs := parseHTMLTagAttrs(attrStr)
	for k := range attrs {
		if len(k) >= 3 && k[0] == 'o' && k[1] == 'n' && k[2] >= 'a' && k[2] <= 'z' {
			return true
		}
	}
	return false
}

func formatInlineCodeSpan(txt string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(txt, "\n", " "))
	if clean == "" {
		return ""
	}
	maxRun := 0
	cur := 0
	for i := 0; i < len(clean); i++ {
		if clean[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	if maxRun > 0 {
		return fence + " " + clean + " " + fence
	}
	return fence + clean + fence
}

type closeTagSpan struct {
	start int
	end   int
}

func findNextExactCloseTag(lower, src, closeNeedle string, from int) closeTagSpan {
	pos := from
	for pos < len(lower) {
		rel := strings.Index(lower[pos:], closeNeedle)
		if rel < 0 {
			return closeTagSpan{start: -1, end: -1}
		}
		hit := pos + rel
		after := hit + len(closeNeedle)
		for after < len(src) && isASCIIWhitespaceByte(src[after]) {
			after++
		}
		if after < len(src) && src[after] == '>' {
			return closeTagSpan{start: hit, end: after + 1}
		}
		pos = hit + len(closeNeedle)
	}
	return closeTagSpan{start: -1, end: -1}
}

func convertSimpleHTMLTablesInProse(s string) string {
	if !strings.Contains(s, "</") {
		return s
	}
	lower := asciiLowerExtractString(s)
	if !strings.Contains(lower, "<table") {
		return s
	}
	noDbl, noSgl := false, false
	var sb strings.Builder
	last := 0
	pos := 0
	var nextTableClose closeTagSpan
	seenTableClose := false
	for pos < len(s) {
		tag, ok := scanNextHTMLTagQuoteAware(s, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if !tag.isClosing && !tag.selfClosing && tag.tagLower == "table" {
			if !seenTableClose || (nextTableClose.start >= 0 && nextTableClose.start < tag.end) {
				nextTableClose = findNextExactCloseTag(lower, s, "</table", tag.end)
				seenTableClose = true
			}
			if nextTableClose.start >= 0 && nextTableClose.end <= tag.end+16384 {
				cStart := nextTableClose.start
				cEnd := nextTableClose.end
				inner := s[tag.end:cStart]
				lowInner := lower[tag.end:cStart]
				if !strings.Contains(lowInner, "<table") && !strings.Contains(lowInner, "<pre") {
					var rows [][]string
					rNoDbl, rNoSgl := false, false
					rPos := 0
					var nextTrClose closeTagSpan
					seenTrClose := false
					for rPos < len(inner) {
						rTag, rOk := scanNextHTMLTagQuoteAware(inner, rPos, &rNoDbl, &rNoSgl)
						if !rOk {
							break
						}
						if !rTag.isClosing && !rTag.selfClosing && rTag.tagLower == "tr" {
							if !seenTrClose || (nextTrClose.start >= 0 && nextTrClose.start < rTag.end) {
								nextTrClose = findNextExactCloseTag(lowInner, inner, "</tr", rTag.end)
								seenTrClose = true
							}
							if nextTrClose.start >= 0 {
								rcStart := nextTrClose.start
								rcEnd := nextTrClose.end
								rowInner := inner[rTag.end:rcStart]
								lowRow := lowInner[rTag.end:rcStart]
								var cells []string
								cNoDbl, cNoSgl := false, false
								cPos := 0
								var nextTdClose, nextThClose closeTagSpan
								seenTdClose, seenThClose := false, false
								for cPos < len(rowInner) {
									cTag, cOk := scanNextHTMLTagQuoteAware(rowInner, cPos, &cNoDbl, &cNoSgl)
									if !cOk {
										break
									}
									if !cTag.isClosing && !cTag.selfClosing && (cTag.tagLower == "th" || cTag.tagLower == "td") {
										var cHit closeTagSpan
										if cTag.tagLower == "td" {
											if !seenTdClose || (nextTdClose.start >= 0 && nextTdClose.start < cTag.end) {
												nextTdClose = findNextExactCloseTag(lowRow, rowInner, "</td", cTag.end)
												seenTdClose = true
											}
											cHit = nextTdClose
										} else {
											if !seenThClose || (nextThClose.start >= 0 && nextThClose.start < cTag.end) {
												nextThClose = findNextExactCloseTag(lowRow, rowInner, "</th", cTag.end)
												seenThClose = true
											}
											cHit = nextThClose
										}
										if cHit.start >= 0 {
											ccStart := cHit.start
											cellTxt := stripTagsInlineEscapingBracketEntities(rowInner[cTag.end:ccStart])
											cellTxt = strings.ReplaceAll(cellTxt, "|", "\\|")
											cellTxt = strings.Join(strings.Fields(cellTxt), " ")
											cells = append(cells, cellTxt)
											cPos = cHit.end
											continue
										}
									}
									cPos = cTag.end
								}
								if len(cells) > 0 {
									rows = append(rows, cells)
								}
								rPos = rcEnd
								continue
							}
						}
						rPos = rTag.end
					}
					if len(rows) > 0 && len(rows[0]) > 0 {
						colCount := len(rows[0])
						var tsb strings.Builder
						tsb.WriteString("\n\n| ")
						for ci := 0; ci < colCount; ci++ {
							if ci > 0 {
								tsb.WriteString(" | ")
							}
							tsb.WriteString(rows[0][ci])
						}
						tsb.WriteString(" |\n| ")
						for ci := 0; ci < colCount; ci++ {
							if ci > 0 {
								tsb.WriteString(" | ")
							}
							tsb.WriteString("---")
						}
						tsb.WriteString(" |")
						for ri := 1; ri < len(rows); ri++ {
							tsb.WriteString("\n| ")
							for ci := 0; ci < colCount; ci++ {
								if ci > 0 {
									tsb.WriteString(" | ")
								}
								if ci < len(rows[ri]) {
									tsb.WriteString(rows[ri][ci])
								}
							}
							tsb.WriteString(" |")
						}
						tsb.WriteString("\n\n")
						if last == 0 && sb.Cap() == 0 {
							sb.Grow(len(s))
						}
						sb.WriteString(s[last:tag.start])
						sb.WriteString(tsb.String())
						last = cEnd
						pos = cEnd
						continue
					}
				}
			}
		}
		pos = tag.end
	}
	if last > 0 {
		sb.WriteString(s[last:])
		return sb.String()
	}
	return s
}

func formatAnchorMarkdownWithBadgeImagesSan(inner, baseURL, href string) string {
	lowInner := asciiLowerExtractString(inner)
	stripText := func(seg string) string {
		if href != "" {
			return stripTagsInlineLinear(seg)
		}
		return stripTagsInlineEscapingBracketEntities(seg)
	}
	if !strings.Contains(lowInner, "<img") {
		lbl := stripText(inner)
		if lbl == "" {
			return ""
		}
		if href != "" {
			return "[" + escapeMarkdownLinkLabel(lbl) + "](" + href + ")"
		}
		return lbl
	}
	type anchorSeg struct {
		text    string
		isBadge bool
	}
	var parts []anchorSeg
	noDbl, noSgl := false, false
	last := 0
	pos := 0
	for pos < len(inner) {
		tag, ok := scanNextHTMLTagQuoteAware(inner, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if tag.tagLower == "img" && !tag.isClosing {
			if tag.start > last {
				if txt := strings.TrimSpace(stripText(inner[last:tag.start])); txt != "" {
					parts = append(parts, anchorSeg{text: txt, isBadge: false})
				}
			}
			if !hasInlineEventHandlerAttr(tag.attrs) {
				attrs := parseHTMLTagAttrs(tag.attrs)
				srcCand := attrs["src"]
				if srcCand == "" {
					srcCand = attrs["data-src"]
				}
				resolvedSrc := resolveSafeMarkdownHrefOrRelative(srcCand, baseURL, false)
				alt := sanitizeMarkdownImageAlt(stripTagsInlineLinear(attrs["alt"]))
				if resolvedSrc != "" && !isTinyOrAvatarImageURL(resolvedSrc, alt) {
					parts = append(parts, anchorSeg{text: "![" + alt + "](" + resolvedSrc + ")", isBadge: true})
				}
			}
			last = tag.end
		}
		pos = tag.end
	}
	if last < len(inner) {
		if txt := strings.TrimSpace(stripText(inner[last:])); txt != "" {
			parts = append(parts, anchorSeg{text: txt, isBadge: false})
		}
	}
	if len(parts) == 0 {
		return ""
	}
	var out strings.Builder
	for idx, p := range parts {
		if idx > 0 {
			out.WriteByte(' ')
		}
		if href != "" && !p.isBadge {
			out.WriteString(escapeMarkdownLinkLabel(p.text))
		} else {
			out.WriteString(p.text)
		}
	}
	joined := out.String()
	if href != "" {
		return "[" + joined + "](" + href + ")"
	}
	return joined
}

var inlinePairedHTMLTags = map[string]bool{
	"a": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"summary": true, "code": true, "kbd": true, "strong": true, "b": true, "em": true, "i": true, "sup": true,
}

var inlineWrapperStripTags = map[string]bool{
	"u": true, "sub": true, "details": true, "span": true, "div": true, "p": true, "button": true,
	"section": true, "article": true, "main": true, "header": true, "footer": true, "nav": true, "aside": true,
}

func parseBracketHeadingLinkDest(s string, from int) (rawHref string, linkEnd int, ok bool) {
	n := len(s)
	k := from
	for k < n && (s[k] == ' ' || s[k] == '\t') {
		k++
	}
	if k >= n {
		return "", 0, false
	}
	if s[k] == '<' {
		angleLimit := minInt(n, k+2049)
		gt := -1
		for p := k + 1; p < angleLimit; p++ {
			pc := s[p]
			if pc == '>' {
				gt = p
				break
			}
			if pc == '<' || pc == '\n' || pc == '\r' {
				return "", 0, false
			}
		}
		if gt < 0 {
			return "", 0, false
		}
		rawHref = strings.TrimSpace(s[k+1 : gt])
		k = gt + 1
	} else {
		urlStart := k
		urlLimit := minInt(n, urlStart+2048)
		parenDepth := 0
		for k < urlLimit {
			uc := s[k]
			if uc == '\\' && k+1 < urlLimit {
				if s[k+1] == '\n' || s[k+1] == '\r' {
					return "", 0, false
				}
				k += 2
				continue
			}
			if uc == ' ' || uc == '\t' {
				break
			}
			if uc < ' ' {
				return "", 0, false
			}
			if uc == '(' {
				parenDepth++
				if parenDepth > 4 {
					return "", 0, false
				}
			} else if uc == ')' {
				if parenDepth == 0 {
					break
				}
				parenDepth--
			} else if uc == ']' && k+1 < urlLimit && s[k+1] == '(' {
				return "", 0, false
			}
			k++
		}
		if parenDepth != 0 {
			return "", 0, false
		}
		rawHref = s[urlStart:k]
	}
	if strings.TrimSpace(rawHref) == "" {
		return "", 0, false
	}
	wsStart := k
	for k < n && (s[k] == ' ' || s[k] == '\t') {
		k++
	}
	if k < n && k > wsStart && (s[k] == '"' || s[k] == '\'') {
		qChar := s[k]
		tLim := minInt(n, k+512)
		qEnd := -1
		for p := k + 1; p < tLim; p++ {
			if s[p] == '\n' || s[p] == '\r' {
				return "", 0, false
			}
			if s[p] == '\\' {
				p++
				continue
			}
			if s[p] == qChar {
				qEnd = p
				break
			}
		}
		if qEnd < 0 {
			return "", 0, false
		}
		k = qEnd + 1
		for k < n && (s[k] == ' ' || s[k] == '\t') {
			k++
		}
	}
	if k >= n || s[k] != ')' {
		return "", 0, false
	}
	return rawHref, k + 1, true
}

func convertBracketHeadingLinksLinear(s string, baseURL string) (string, string, bool) {
	if strings.IndexByte(s, '[') < 0 || !strings.Contains(s, "</") {
		return s, "", false
	}
	lower := asciiLowerExtractString(s)
	if !strings.Contains(lower, "</h") {
		return s, lower, true
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(s)
	var nextClose [7]closeTagSpan
	var seenClose [7]bool
	nextHeadingOpen := 0
	noDbl, noSgl := false, false
	for pos < n {
		rel := strings.IndexByte(s[pos:], '[')
		if rel < 0 {
			break
		}
		brIdx := pos + rel
		if isBackslashEscapedAt(s, brIdx) || (brIdx > 0 && s[brIdx-1] == '!' && !isBackslashEscapedAt(s, brIdx-1)) {
			pos = brIdx + 1
			continue
		}
		p := brIdx + 1
		nlCount := 0
		for p < n && (s[p] == ' ' || s[p] == '\t' || s[p] == '\r' || s[p] == '\n') {
			if s[p] == '\n' {
				nlCount++
				if nlCount > 1 {
					break
				}
			}
			p++
		}
		if nlCount > 1 || p+4 >= n || s[p] != '<' || (s[p+1] != 'h' && s[p+1] != 'H') ||
			s[p+2] < '1' || s[p+2] > '6' || !isHTMLTagBoundaryByte(s[p+3]) {
			pos = brIdx + 1
			continue
		}
		tag, ok := scanNextHTMLTagQuoteAware(s, p, &noDbl, &noSgl)
		if !ok || tag.start != p || tag.isClosing || tag.selfClosing || tag.end-p > 512 {
			pos = brIdx + 1
			continue
		}
		lvl := int(tag.tagLower[1] - '0')
		hit := nextClose[lvl]
		if !seenClose[lvl] || (hit.start >= 0 && hit.start < tag.end) {
			hit = findNextExactCloseTag(lower, s, "</"+tag.tagLower, tag.end)
			nextClose[lvl] = hit
			seenClose[lvl] = true
		}
		if hit.start < 0 || hit.start-tag.end > 8192 {
			pos = brIdx + 1
			continue
		}
		if nextHeadingOpen < tag.end {
			cur := tag.end
			foundOpen := len(lower)
			for cur < len(lower) {
				relH := strings.Index(lower[cur:], "<h")
				if relH < 0 {
					break
				}
				cand := cur + relH
				if cand+3 < len(lower) && lower[cand+2] >= '1' && lower[cand+2] <= '6' && isHTMLTagBoundaryByte(lower[cand+3]) {
					foundOpen = cand
					break
				}
				cur = cand + 2
			}
			nextHeadingOpen = foundOpen
		}
		if nextHeadingOpen < hit.start {
			pos = brIdx + 1
			continue
		}
		q := hit.end
		qNL := 0
		for q < n && (s[q] == ' ' || s[q] == '\t' || s[q] == '\r' || s[q] == '\n') {
			if s[q] == '\n' {
				qNL++
				if qNL > 1 {
					break
				}
			}
			q++
		}
		if qNL > 1 || q+1 >= n || s[q] != ']' || s[q+1] != '(' {
			pos = brIdx + 1
			continue
		}
		rawHref, linkEnd, destOK := parseBracketHeadingLinkDest(s, q+2)
		if !destOK {
			pos = brIdx + 1
			continue
		}
		lbl := stripTagsInlineLinear(s[tag.end:hit.start])
		href := strings.TrimSpace(rawHref)
		var rep string
		if lbl == "" {
			rep = ""
		} else if isDisallowedMarkdownLinkDestination(href) {
			rep = escapeMarkdownLinkLabel(lbl)
		} else {
			if strings.IndexByte(href, '&') >= 0 {
				href = decodeURIEntitiesLinear(href)
			}
			if isDisallowedMarkdownLinkDestination(href) {
				rep = escapeMarkdownLinkLabel(lbl)
			} else {
				href = encodeUnsafeHrefChars(resolveMarkdownRelativeHref(href, baseURL))
				rep = "\n\n" + strings.Repeat("#", lvl) + " [" + escapeMarkdownLinkLabel(lbl) + "](" + href + ")\n\n"
			}
		}
		if last == 0 && sb.Cap() == 0 {
			sb.Grow(len(s) + 16)
		}
		sb.WriteString(s[last:brIdx])
		sb.WriteString(rep)
		last = linkEnd
		pos = linkEnd
	}
	if last > 0 {
		sb.WriteString(s[last:])
		return sb.String(), "", false
	}
	return s, lower, true
}

func convertInlineHTMLInProse(s string, baseURL string, inlineCodeStash *[]string) string {
	s, lower, hasLower := convertBracketHeadingLinksLinear(s, baseURL)
	sBeforeTable := s
	s = convertSimpleHTMLTablesInProse(s)
	if s != sBeforeTable {
		lower = ""
		hasLower = false
	}
	// 1. Convert paired inline elements (`a`, `h1`..`h6`, `summary`, `code`, `kbd`, `strong`, `b`, `em`, `i`, `sup`)
	if strings.Contains(s, "</") {
		noDbl, noSgl := false, false
		var sb strings.Builder
		var nextClose map[string]closeTagSpan
		last := 0
		pos := 0
		for pos < len(s) {
			tag, ok := scanNextHTMLTagQuoteAware(s, pos, &noDbl, &noSgl)
			if !ok {
				break
			}
			if !tag.isClosing && !tag.selfClosing && inlinePairedHTMLTags[tag.tagLower] {
				if nextClose == nil {
					if !hasLower {
						lower = asciiLowerExtractString(s)
						hasLower = true
					}
					nextClose = make(map[string]closeTagSpan, 8)
				}
				hit, seen := nextClose[tag.tagLower]
				if !seen || (hit.start >= 0 && hit.start < tag.end) {
					hit = findNextExactCloseTag(lower, s, "</"+tag.tagLower, tag.end)
					nextClose[tag.tagLower] = hit
				}
				if hit.start >= 0 && hit.end <= tag.end+8192 {
					cStart := hit.start
					cEnd := hit.end
					inner := s[tag.end:cStart]
					replacement := ""
					handled := true
					switch tag.tagLower {
					case "a":
						attrs := parseHTMLTagAttrs(tag.attrs)
						trimmedInner := strings.TrimSpace(inner)
						if len(trimmedInner) >= 7 && trimmedInner[0] == '<' && (trimmedInner[1] == 'h' || trimmedInner[1] == 'H') && trimmedInner[2] >= '1' && trimmedInner[2] <= '6' {
							hLvl := int(trimmedInner[2] - '0')
							hClose := "</h" + string(trimmedInner[2]) + ">"
							if strings.HasSuffix(asciiLowerExtractString(trimmedInner), hClose) {
								href := resolveInlineHTMLHref(attrs["href"], baseURL, true)
								if href != "" {
									if txt := stripTagsInlineLinear(inner); txt != "" {
										replacement = "\n\n" + strings.Repeat("#", hLvl) + " [" + escapeMarkdownLinkLabel(txt) + "](" + href + ")\n\n"
									}
								} else {
									if txt := stripTagsInlineEscapingBracketEntities(inner); txt != "" {
										replacement = "\n\n" + strings.Repeat("#", hLvl) + " " + txt + "\n\n"
									}
								}
								break
							}
						}
						href := resolveSafeMarkdownHrefOrRelative(attrs["href"], baseURL, true)
						replacement = formatAnchorMarkdownWithBadgeImagesSan(inner, baseURL, href)
					case "h1", "h2", "h3", "h4", "h5", "h6":
						if txt := stripTagsInlineEscapingBracketEntities(inner); txt != "" {
							lvl := int(tag.tagLower[1] - '0')
							replacement = "\n\n" + strings.Repeat("#", lvl) + " " + txt + "\n\n"
						}
					case "summary":
						if txt := stripTagsInlineEscapingBracketEntities(inner); txt != "" {
							replacement = "\n\n**" + txt + "**\n\n"
						}
					case "code", "kbd":
						if txt := stripTagsInlineLinear(inner); txt != "" {
							span := formatInlineCodeSpan(txt)
							if span != "" {
								idx := len(*inlineCodeStash)
								*inlineCodeStash = append(*inlineCodeStash, span)
								replacement = "\x00EFMDINLINE" + strconv.Itoa(idx) + "\x00"
							}
						}
					case "strong", "b":
						if txt := stripTagsInlineEscapingBracketEntities(inner); txt != "" {
							replacement = wrapInlineMarkdownMark(inner, txt, "**", "")
						}
					case "em", "i":
						if txt := stripTagsInlineEscapingBracketEntities(inner); txt != "" {
							replacement = wrapInlineMarkdownMark(inner, txt, "*", "")
						}
					case "sup":
						if txt := stripTagsInlineEscapingBracketEntities(inner); txt != "" {
							allCitation := true
							for k := 0; k < len(txt); k++ {
								c := txt[k]
								if !((c >= '0' && c <= '9') || c == ',' || c == '-' || c == ' ') {
									allCitation = false
									break
								}
							}
							if allCitation {
								replacement = " [" + txt + "]"
							} else {
								replacement = "^" + txt
							}
						}
					default:
						handled = false
					}
					if handled {
						if last == 0 && sb.Cap() == 0 {
							sb.Grow(len(s))
						}
						sb.WriteString(s[last:tag.start])
						sb.WriteString(replacement)
						last = cEnd
						pos = cEnd
						continue
					}
				}
			}
			pos = tag.end
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 2. Convert void/wrapper tags (`br`, `hr`, safe `img`, wrapper containers, PascalCase MDX tags)
	noDbl, noSgl := false, false
	var sb2 strings.Builder
	last2 := 0
	pos2 := 0
	lastNewlineScanPos := 0
	lastNewline := -1
	for pos2 < len(s) {
		tag, ok := scanNextHTMLTagQuoteAware(s, pos2, &noDbl, &noSgl)
		if !ok {
			break
		}
		rep := tag.rawTag
		replaceIt := false
		if tag.tagLower == "br" {
			if tag.start > lastNewlineScanPos {
				if nlRel := strings.LastIndexByte(s[lastNewlineScanPos:tag.start], '\n'); nlRel >= 0 {
					lastNewline = lastNewlineScanPos + nlRel
				}
				lastNewlineScanPos = tag.start
			}
			lineStart := lastNewline + 1
			p := lineStart
			for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
				p++
			}
			if p < len(s) && s[p] == '|' {
				rep = " / "
			} else {
				rep = "\n"
			}
			replaceIt = true
		} else if tag.tagLower == "hr" && !tag.isClosing {
			rep = "\n\n---\n\n"
			replaceIt = true
		} else if tag.tagLower == "img" && !tag.isClosing {
			if hasInlineEventHandlerAttr(tag.attrs) {
				rep = ""
			} else {
				attrs := parseHTMLTagAttrs(tag.attrs)
				srcRaw := attrs["src"]
				if srcRaw == "" {
					srcRaw = attrs["data-src"]
				}
				resolved := resolveSafeMarkdownHrefOrRelative(srcRaw, baseURL, false)
				alt := sanitizeMarkdownImageAlt(stripTagsInlineLinear(attrs["alt"]))
				if resolved == "" || isTinyOrAvatarImageURL(resolved, alt) {
					rep = ""
				} else {
					rep = "![" + alt + "](" + resolved + ")"
				}
			}
			replaceIt = true
		} else {
			firstPos := 1
			if tag.isClosing {
				firstPos = 2
			}
			if firstPos < len(tag.rawTag) && tag.rawTag[firstPos] >= 'A' && tag.rawTag[firstPos] <= 'Z' &&
				strings.IndexByte(tag.tagLower, ':') < 0 &&
				!(tag.start >= 2 && s[tag.start-2] == ']' && s[tag.start-1] == '(') {
				rep = ""
				if !tag.isClosing && !tag.selfClosing && tag.attrs != "" && strings.Contains(asciiLowerExtractString(tag.attrs), "title") {
					ls := 0
					if tag.start > 0 {
						scanFrom := tag.start - 65
						if scanFrom < 0 {
							scanFrom = 0
						}
						if nlRel := strings.LastIndexByte(s[scanFrom:tag.start], '\n'); nlRel >= 0 {
							ls = scanFrom + nlRel + 1
						} else if scanFrom > 0 {
							ls = -1
						}
					}
					leRel := strings.IndexByte(s[tag.end:minInt(len(s), tag.end+66)], '\n')
					le := len(s)
					if leRel >= 0 {
						le = tag.end + leRel
					}
					if ls >= 0 && tag.start-ls <= 64 && le-tag.end <= 64 && isBlankASCIILine(s[ls:tag.start]) && isBlankASCIILine(s[tag.end:le]) {
						attrs := parseHTMLTagAttrs(tag.attrs)
						ht := attrs["title"]
						if ht == "" {
							ht = attrs["titletext"]
						}
						htClean := stripTagsInlineEscapingBracketEntities(ht)
						if htClean != "" {
							rep = "\n\n**" + htClean + "**\n\n"
						}
					}
				}
				replaceIt = true
			} else if inlineWrapperStripTags[tag.tagLower] {
				rep = ""
				replaceIt = true
			}
		}
		if replaceIt {
			if last2 == 0 && sb2.Cap() == 0 {
				sb2.Grow(len(s))
			}
			sb2.WriteString(s[last2:tag.start])
			sb2.WriteString(rep)
			last2 = tag.end
		}
		pos2 = tag.end
	}
	if last2 > 0 {
		sb2.WriteString(s[last2:])
		return sb2.String()
	}
	return s
}
