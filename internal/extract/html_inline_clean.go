// Inline HTML text and whitespace normalization, metadata and PII sanitization, srcset and JSON-LD
// extraction, simple CSS tag selectors, and hidden/chrome subtree pruning.
package extract

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

func isPunctClusterByte(b byte) bool {
	switch b {
	case ',', '.', ';', ':', '!', '?', ')', ']', '}':
		return true
	}
	return false
}

func collapseTagBoundaryPunctuation(s string) string {
	if s == "" || strings.IndexByte(s, ' ') < 0 {
		return s
	}
	// 1) Collapse spaces before `[,.;:!?)\]}]` when NOT preceded by `[` and when followed by whitespace, EOS, or `[,.;:!?)\]}]`.
	maybeApos := false
	{
		var sb strings.Builder
		last := 0
		pos := 0
		n := len(s)
		for pos < n {
			rel := strings.IndexByte(s[pos:], ' ')
			if rel < 0 {
				break
			}
			i := pos + rel
			j := i + 1
			for j < n && s[j] == ' ' {
				j++
			}
			if j < n && (s[j] == '\'' || s[j] == 0xe2) {
				maybeApos = true
			}
			if (i == 0 || s[i-1] != '[') && j < n && isPunctClusterByte(s[j]) {
				after := j + 1
				if after >= n || isASCIIWhitespaceByte(s[after]) || isPunctClusterByte(s[after]) {
					if sb.Cap() == 0 {
						sb.Grow(n)
					}
					sb.WriteString(s[last:i])
					sb.WriteByte(s[j])
					last = after
					pos = after
					continue
				}
			}
			pos = j
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 2) Collapse spaces before apostrophe contractions (`'s`, `'t`, `'re`, `'ve`, `'ll`, `'d`, `'m` and curly `’`).
	if maybeApos {
		var sb strings.Builder
		last := 0
		i := 0
		n := len(s)
		for i < n {
			rel := strings.IndexByte(s[i:], ' ')
			if rel < 0 {
				break
			}
			spStart := i + rel
			j := spStart + 1
			for j < n && s[j] == ' ' {
				j++
			}
			aposLen := 0
			if j < n && s[j] == '\'' {
				aposLen = 1
			} else if j+3 <= n && s[j:j+3] == "\u2019" {
				aposLen = 3
			}
			if aposLen > 0 {
				tail := s[j+aposLen:]
				sufLen := matchContractionSuffix(tail)
				if sufLen > 0 {
					if sb.Cap() == 0 {
						sb.Grow(n)
					}
					sb.WriteString(s[last:spStart])
					sb.WriteString(s[j : j+aposLen+sufLen])
					last = j + aposLen + sufLen
					i = last
					continue
				}
			}
			i = j
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 3) Collapse `( +` before non-whitespace, non-`)`
	if strings.Contains(s, "( ") {
		var sb strings.Builder
		last := 0
		pos := 0
		n := len(s)
		for pos < n {
			rel := strings.Index(s[pos:], "( ")
			if rel < 0 {
				break
			}
			i := pos + rel
			j := i + 2
			for j < n && s[j] == ' ' {
				j++
			}
			if j < n && !isASCIIWhitespaceByte(s[j]) && s[j] != ')' {
				if sb.Cap() == 0 {
					sb.Grow(n)
				}
				sb.WriteString(s[last:i])
				sb.WriteByte('(')
				last = j
				pos = j
				continue
			}
			pos = j
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 4) Collapse `[\s+(\d{1,4})\s*]` -> `[$1]`
	if strings.Contains(s, "[ ") || strings.Contains(s, "[\t") || strings.Contains(s, "[\n") {
		s = reBracketCiteNum.ReplaceAllString(s, "[$1]")
	}
	return s
}

func matchContractionSuffix(tail string) int {
	if len(tail) == 0 {
		return 0
	}
	isWordEnd := func(idx int) bool {
		if idx >= len(tail) {
			return true
		}
		r, _ := utf8.DecodeRuneInString(tail[idx:])
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}
	if len(tail) >= 2 {
		two := asciiLowerExtractString(tail[:2])
		if (two == "re" || two == "ve" || two == "ll") && isWordEnd(2) {
			return 2
		}
	}
	one := asciiLowerExtractByte(tail[0])
	if (one == 's' || one == 't' || one == 'd' || one == 'm') && isWordEnd(1) {
		return 1
	}
	return 0
}

func normalizeSpacesSinglePass(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	var sb strings.Builder
	i := 0
	for i < n {
		b := s[i]
		if b < 0x80 {
			if isASCIIWhitespaceByte(b) {
				i++
				continue
			}
			break
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += w
	}
	if i >= n {
		return ""
	}
	start := i
	lastEmit := start
	inSpace := false
	for i < n {
		b := s[i]
		if b < 0x80 {
			if b == ' ' {
				if inSpace {
					if sb.Cap() == 0 {
						sb.Grow(n - start)
					}
					sb.WriteString(s[lastEmit:i])
					for i < n && s[i] == ' ' {
						i++
					}
					lastEmit = i
					continue
				}
				inSpace = true
				i++
				continue
			}
			if b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f' {
				if sb.Cap() == 0 {
					sb.Grow(n - start)
				}
				sb.WriteString(s[lastEmit:i])
				if !inSpace {
					sb.WriteByte(' ')
					inSpace = true
				}
				i++
				lastEmit = i
				continue
			}
			inSpace = false
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			if sb.Cap() == 0 {
				sb.Grow(n - start)
			}
			sb.WriteString(s[lastEmit:i])
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
			i += w
			lastEmit = i
			continue
		}
		inSpace = false
		i += w
	}
	if sb.Cap() == 0 {
		// Trim any trailing ASCII/Unicode whitespace already handled? Check end.
		end := n
		for end > start {
			b := s[end-1]
			if b < 0x80 {
				if isASCIIWhitespaceByte(b) {
					end--
					continue
				}
				break
			}
			r, w := utf8.DecodeLastRuneInString(s[start:end])
			if !unicode.IsSpace(r) {
				break
			}
			end -= w
		}
		return s[start:end]
	}
	sb.WriteString(s[lastEmit:])
	out := sb.String()
	for len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

// isIntraWordInlineTag reports whether an HTML tag is a pure inline phrasing/formatting wrapper that browsers
// render with zero added whitespace, including mid-word (e.g. "<em>ser</em>ializing", "H<sub>2</sub>O", "2<sup>nd</sup>").
func isIntraWordInlineTag(tagLower string) bool {
	switch tagLower {
	case "wbr", "em", "i", "strong", "b", "u", "s", "del", "ins", "mark", "small", "sub", "sup", "abbr", "bdi", "bdo", "cite", "dfn", "var":
		return true
	}
	return false
}

func cleanInlineHTML(fragment string) string {
	if fragment == "" {
		return ""
	}
	stripped := replaceHTMLTagsQuoteAwareLinear(fragment, func(t scannedTag) string {
		if isIntraWordInlineTag(t.tagNameLower) {
			return ""
		}
		return " "
	}, maxHTMLScanChars, true)
	decoded := stripInvisibleSmugglingChars(DecodeHTMLEntities(stripped))
	joined := normalizeSpacesSinglePass(decoded)
	return collapseTagBoundaryPunctuation(joined)
}

func hasASCIIPrefixFoldExtract(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if asciiLowerExtractByte(s[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

// escapeUnsafeTextOpenersGo escapes what decoding entities may have turned into a tag or a script link:
// `/<(?=[a-zA-Z!/\?]|[ \t]*(?:javascript|vbscript|data|file|blob):)/gi` -> `&lt;`,
// preserving benign math/prose such as `5 < 10`.
func escapeUnsafeTextOpeners(s string) string {
	if s == "" || strings.IndexByte(s, '<') < 0 {
		return s
	}
	n := len(s)
	var sb strings.Builder
	last := 0
	i := 0
	for i < n {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			break
		}
		pos := i + rel
		escape := false
		if pos+1 < n {
			nx := s[pos+1]
			if (nx >= 'a' && nx <= 'z') || (nx >= 'A' && nx <= 'Z') || nx == '!' || nx == '/' || nx == '?' {
				escape = true
			} else {
				j := pos + 1
				for j < n && (s[j] == ' ' || s[j] == '\t') {
					j++
				}
				rem := s[j:]
				if hasASCIIPrefixFoldExtract(rem, "javascript:") ||
					hasASCIIPrefixFoldExtract(rem, "vbscript:") ||
					hasASCIIPrefixFoldExtract(rem, "data:") ||
					hasASCIIPrefixFoldExtract(rem, "file:") ||
					hasASCIIPrefixFoldExtract(rem, "blob:") {
					escape = true
				}
			}
		}
		if escape {
			if sb.Cap() == 0 {
				sb.Grow(n + 16)
			}
			sb.WriteString(s[last:pos])
			sb.WriteString("&lt;")
			last = pos + 1
		}
		i = pos + 1
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func cleanPlainHTMLText(fragment string) string {
	if fragment == "" {
		return ""
	}
	cleaned := fragment
	for pass := 0; pass < 4 && strings.IndexByte(cleaned, '<') >= 0 && strings.IndexByte(cleaned, '>') >= 0; pass++ {
		next := replaceHTMLTagsQuoteAwareLinear(cleaned, func(t scannedTag) string {
			if !t.isClosing && t.tagNameLower == "wbr" {
				return ""
			}
			return " "
		}, maxHTMLScanChars, true)
		if next == cleaned {
			break
		}
		cleaned = next
	}
	return cleanInlineHTML(cleaned)
}

func cleanInlineHTMLMarkdownProse(fragment string) string {
	if fragment == "" {
		return ""
	}
	stripped := replaceHTMLTagsQuoteAwareLinear(fragment, func(t scannedTag) string {
		if isIntraWordInlineTag(t.tagNameLower) {
			return ""
		}
		return " "
	}, maxHTMLScanChars, true)
	decoded := stripInvisibleSmugglingChars(decodeMarkdownProseEntitiesPreservingLinksAndLt(stripped))
	joined := normalizeSpacesSinglePass(decoded)
	return collapseTagBoundaryPunctuation(joined)
}

func isLazyPlaceholderImageURL(urlStr string) bool {
	trimmed := strings.TrimSpace(urlStr)
	if trimmed == "" || strings.HasPrefix(asciiLowerExtractString(trimmed[:minInt(len(trimmed), 6)]), "data:") {
		return true
	}
	return reLazyPlaceholder.MatchString(trimmed)
}

func isTinyOrAvatarImageURL(urlStr, alt string) bool {
	if isLazyPlaceholderImageURL(urlStr) {
		return true
	}
	if reTinyOrAvatar.MatchString(alt + " " + urlStr) {
		return true
	}
	for _, m := range reQueryDim.FindAllStringSubmatch(urlStr, 8) {
		if len(m) >= 2 {
			if dim, err := strconv.Atoi(m[1]); err == nil && dim > 0 && dim <= 4 {
				return true
			}
		}
	}
	return false
}

func isDecorativeOrTinyImage(attrs map[string]string, resolvedSrc string) bool {
	if w, err := strconv.Atoi(strings.TrimSpace(attrs["width"])); err == nil && w > 0 && w < 100 {
		return true
	}
	if h, err := strconv.Atoi(strings.TrimSpace(attrs["height"])); err == nil && h > 0 && h < 100 {
		return true
	}
	hay := attrs["alt"] + " " + attrs["class"] + " " + attrs["id"] + " " + resolvedSrc
	return reTinyOrBadgeImg.MatchString(hay) || isLazyPlaceholderImageURL(resolvedSrc)
}

func formatAnchorMarkdownWithBadgeImages(inner, baseURL, href string, includeImages bool) string {
	withoutEm := inner
	lowInner := asciiLowerExtractString(inner)
	if strings.Contains(lowInner, "<em") || strings.Contains(lowInner, "<i") ||
		strings.Contains(lowInner, "<strong") || strings.Contains(lowInner, "<b") ||
		strings.Contains(lowInner, "<u") || strings.Contains(lowInner, "<mark") {
		withoutEm = replaceHTMLTagsQuoteAwareLinear(inner, func(t scannedTag) string {
			switch t.tagNameLower {
			case "em", "i", "strong", "b", "u", "mark":
				return ""
			}
			return t.rawTag
		}, 8192, false)
	}
	cleanAnchorText := func(seg string) string {
		if href != "" {
			return cleanInlineHTML(seg)
		}
		return cleanInlineHTMLMarkdownProse(seg)
	}
	if !includeImages || !strings.Contains(asciiLowerExtractString(withoutEm), "<img") {
		label := cleanAnchorText(withoutEm)
		if label == "" {
			return ""
		}
		if href != "" {
			dupSuf := " (" + href + ")"
			if len(label) > len(dupSuf) && strings.HasSuffix(label, dupSuf) {
				if stripped := strings.TrimSpace(label[:len(label)-len(dupSuf)]); stripped != "" {
					label = stripped
				}
			}
			return "[" + escapeMarkdownLinkLabel(label) + "](" + href + ")"
		}
		return label
	}
	type anchorSeg struct {
		text    string
		isBadge bool
	}
	var parts []anchorSeg
	noDbl, noSgl := false, false
	last := 0
	pos := 0
	for pos < len(withoutEm) {
		tag, ok := scanNextHTMLTagQuoteAware(withoutEm, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if tag.tagLower == "img" && !tag.isClosing {
			if tag.start > last {
				if txt := cleanAnchorText(withoutEm[last:tag.start]); txt != "" {
					parts = append(parts, anchorSeg{text: txt, isBadge: false})
				}
			}
			if !hasInlineEventHandlerAttr(tag.attrs) {
				attrs := parseTagAttrs(tag.attrs)
				srcCand := attrs["src"]
				if srcCand == "" {
					srcCand = attrs["data-src"]
				}
				resolvedSrc := resolveSafeMarkdownHrefOrRelative(srcCand, baseURL, false)
				alt := sanitizeMarkdownImageAlt(cleanInlineHTML(attrs["alt"]))
				if resolvedSrc != "" && !isTinyOrAvatarImageURL(resolvedSrc, alt) {
					parts = append(parts, anchorSeg{text: "![" + alt + "](" + resolvedSrc + ")", isBadge: true})
				}
			}
			last = tag.end
		}
		pos = tag.end
	}
	if last < len(withoutEm) {
		if txt := cleanAnchorText(withoutEm[last:]); txt != "" {
			parts = append(parts, anchorSeg{text: txt, isBadge: false})
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if href != "" {
		dupSuf := " (" + href + ")"
		lastIdx := len(parts) - 1
		if !parts[lastIdx].isBadge && len(parts[lastIdx].text) > len(dupSuf) && strings.HasSuffix(parts[lastIdx].text, dupSuf) {
			stripped := strings.TrimSpace(parts[lastIdx].text[:len(parts[lastIdx].text)-len(dupSuf)])
			if stripped != "" {
				parts[lastIdx].text = stripped
			} else if len(parts) > 1 {
				parts = parts[:lastIdx]
			}
		}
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

// SanitizeScrapedMetadataField sanitizes single-line metadata fields (`Title`, `Description`, `Author`, `SiteName`),
// stripping invisible smuggling characters, collapsing newlines/tabs, neutralizing unsafe Markdown links, and escaping `<` -> `&lt;`.
func SanitizeScrapedMetadataField(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	if maxLen <= 0 {
		maxLen = 2000
	}
	bounded := truncateUTF8Safe(raw, maxLen*4)
	clean := SanitizeScrapedMeta(bounded)
	if clean == "" {
		return ""
	}
	if utf8.RuneCountInString(clean) > maxLen {
		clean = sliceRunesMax(clean, maxLen)
		clean = strings.TrimSpace(clean)
		clean = SanitizeScrapedMeta(clean)
	}
	return clean
}

// SanitizeScrapedTimestampField sanitizes ISO/human timestamp metadata fields, neutralizing Markdown/HTML syntax.
func SanitizeScrapedTimestampField(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	if maxLen <= 0 {
		maxLen = 128
	}
	s := stripInvisibleSmugglingChars(raw)
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r <= 0x1F || (r >= 0x7F && r <= 0x9F) || r == '\u2028' || r == '\u2029' {
			sb.WriteByte(' ')
		} else {
			sb.WriteRune(r)
		}
	}
	s = strings.Join(strings.Fields(sb.String()), " ")
	if s == "" {
		return ""
	}
	if len(s) > maxLen {
		s = strings.TrimSpace(truncateUTF8Safe(s, maxLen))
	}
	if strings.Contains(s, "](") || strings.Contains(s, "]:") || strings.Contains(s, "//") {
		s = neutralizeAllUnsafeMarkdownLinksLinear(s)
	}
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"[", `\[`,
		"]", `\]`,
		"(", `\(`,
		")", `\)`,
	)
	return replacer.Replace(s)
}

func normalizeFenceLang(raw string) string {
	if raw == "" {
		return ""
	}
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "language-")
	clean = strings.TrimPrefix(clean, "lang-")
	if clean == "" || !reLangIdent.MatchString(clean) {
		return ""
	}
	if alias, exists := codeLangAliases[clean]; exists {
		return alias
	}
	return clean
}

func inferCodeFenceLang(preAttrStr, codeAttrStr string) string {
	preAttrs := parseTagAttrs(preAttrStr)
	codeAttrs := parseTagAttrs(codeAttrStr)
	for _, cand := range []string{
		codeAttrs["data-language"],
		codeAttrs["data-lang"],
		codeAttrs["data-wrapper-lang"],
		preAttrs["data-language"],
		preAttrs["data-lang"],
		preAttrs["data-wrapper-lang"],
		codeAttrs["lang"],
		preAttrs["lang"],
	} {
		if norm := normalizeFenceLang(cand); norm != "" {
			return norm
		}
	}
	cCls := codeAttrs["class"]
	if len(cCls) > 512 {
		cCls = cCls[:512]
	}
	pCls := preAttrs["class"]
	if len(pCls) > 512 {
		pCls = pCls[:512]
	}
	classes := cCls + " " + pCls
	for _, rx := range []*lazyRegexp{reClassLang1, reClassLang2, reClassLang3} {
		if m := rx.FindStringSubmatch(classes); len(m) >= 2 {
			if norm := normalizeFenceLang(m[1]); norm != "" {
				return norm
			}
		}
	}
	if reClassRust.MatchString(classes) {
		return "rust"
	}
	if reClassGoDoc.MatchString(classes) {
		return "go"
	}
	return ""
}

func cleanHeadingPermalinks(headingText string) string {
	s := headingText
	s = reHeadingEdit.ReplaceAllString(s, "")
	s = reHeadingAddedIn.ReplaceAllString(s, " ($1)")
	s = reHeadingPilcrowLnk.ReplaceAllString(s, "")
	s = reHeadingTrailSym.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// RedactPIIMarkdownSafe redacts email, SSN, phone, and Luhn-valid payment cards while escaping adjacent
// Markdown link delimiters (`[REDACTED_EMAIL]\(javascript:...)`) so redaction never synthesizes links.
func RedactPIIMarkdownSafe(text string) string {
	return redactPIIMarkdownSafe(text)
}

func redactPIIMarkdownSafe(text string) string {
	if text == "" {
		return text
	}
	out := RedactPII(text)
	if strings.Contains(out, "[REDACTED_") {
		out = reRedactedLinkGuard.ReplaceAllString(out, `$1\$2`)
	}
	return out
}

func isPlaceholderMetaValue(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if rePlaceholderMeta.MatchString(s) {
		return true
	}
	if strings.ContainsAny(s, "{}") || rePlaceholderHash.MatchString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func cleanAuthorMetaString(raw string) string {
	s := reAuthorByPrefix.ReplaceAllString(raw, "")
	s = reAuthorURL.ReplaceAllString(s, "")
	s = reAuthorAnd.ReplaceAllString(s, ", ")
	s = reAuthorTrailDash.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func countTextWords(text string) int {
	return countTextWordsUpTo(text, -1)
}

var wordASCIIByteTable = func() [256]bool {
	var t [256]bool
	for c := 'a'; c <= 'z'; c++ {
		t[c] = true
	}
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = true
	}
	for c := '0'; c <= '9'; c++ {
		t[c] = true
	}
	t['_'] = true
	t['\''] = true
	t['-'] = true
	return t
}()

func countTextWordsUpTo(text string, limit int) int {
	n := len(text)
	if n == 0 {
		return 0
	}
	tbl := &wordASCIIByteTable
	words := 0
	inWord := false
	i := 0
	if limit <= 0 {
		for i < n {
			b := text[i]
			if b < 0x80 {
				isW := tbl[b]
				if isW {
					if !inWord {
						words++
						inWord = true
					}
				} else {
					inWord = false
				}
				i++
				continue
			}
			r, w := utf8.DecodeRuneInString(text[i:])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '-' {
				if !inWord {
					words++
					inWord = true
				}
			} else {
				inWord = false
			}
			i += w
		}
		return words
	}
	for i < n {
		b := text[i]
		if b < 0x80 {
			if tbl[b] {
				if !inWord {
					words++
					if words >= limit {
						return words
					}
					inWord = true
				}
			} else {
				inWord = false
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(text[i:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '-' {
			if !inWord {
				words++
				if words >= limit {
					return words
				}
				inWord = true
			}
		} else {
			inWord = false
		}
		i += w
	}
	return words
}

func collapseHorizontalSpaceRun(s string) string {
	if !strings.Contains(s, "  ") && strings.IndexByte(s, '\t') < 0 && strings.IndexByte(s, '\r') < 0 && strings.IndexByte(s, '\f') < 0 && strings.IndexByte(s, '\v') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	prevSpace := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\f' || b == '\v' {
			if !prevSpace {
				sb.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		sb.WriteByte(b)
	}
	return sb.String()
}

// ExtractLargestURLFromSrcset selects the highest-resolution candidate URL from an HTML `srcset` attribute (`1200w`, `2x`, etc.),
// preserving commas inside CDN transform paths (e.g. Cloudinary `w_800,q_auto`) that lack post-comma whitespace.
func ExtractLargestURLFromSrcset(srcset string) string {
	s := strings.TrimSpace(srcset)
	if s == "" {
		return ""
	}
	// Split strictly on `,` followed by >=1 whitespace char + non-whitespace so commas inside URLs survive.
	var entries []string
	start := 0
	n := len(s)
	for i := 0; i < n; i++ {
		if s[i] == ',' {
			j := i + 1
			for j < n && isASCIIWhitespaceByte(s[j]) {
				j++
			}
			if j > i+1 && j < n {
				entries = append(entries, s[start:i])
				start = j
				i = j - 1
			}
		}
	}
	entries = append(entries, s[start:])

	bestURL := ""
	bestScore := -1.0
	for _, rawEntry := range entries {
		fields := strings.Fields(strings.TrimSpace(rawEntry))
		if len(fields) == 0 {
			continue
		}
		cand := strings.TrimSpace(strings.TrimRight(fields[0], ","))
		if cand == "" || strings.HasPrefix(asciiLowerExtractString(cand[:minInt(len(cand), 6)]), "data:") {
			continue
		}
		score := 100.0
		if len(fields) >= 2 {
			desc := asciiLowerExtractString(strings.TrimRight(fields[1], ","))
			if len(desc) >= 2 && (desc[len(desc)-1] == 'w' || desc[len(desc)-1] == 'x') {
				unit := desc[len(desc)-1]
				if num, err := strconv.ParseFloat(desc[:len(desc)-1], 64); err == nil && num > 0 {
					if unit == 'w' {
						score = num
					} else {
						score = num * 1000.0
					}
				}
			}
		}
		if score >= bestScore {
			bestScore = score
			bestURL = cand
		}
	}
	return bestURL
}

func flattenJsonLdEntities(rawHTML string) []map[string]any {
	var entities []map[string]any
	var visit func(node any, depth int)
	visit = func(node any, depth int) {
		if node == nil || depth > 6 {
			return
		}
		switch v := node.(type) {
		case []any:
			for _, item := range v {
				visit(item, depth+1)
			}
		case map[string]any:
			entities = append(entities, v)
			if graph, ok := v["@graph"].([]any); ok {
				visit(graph, depth+1)
			}
		}
	}
	if indexFoldASCIIExtract(rawHTML, "ld+json") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "ld&#x2b;json") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "ld&#43;json") >= 0 {
		src := truncateUTF8Safe(rawHTML, maxHTMLScanChars)
		n := len(src)
		pos := 0
		for pos < n {
			rel := indexFoldASCIIExtract(src[pos:], "<script")
			if rel < 0 {
				break
			}
			lt := pos + rel
			afterIdx := lt + 7
			if afterIdx >= n {
				break
			}
			after := src[afterIdx]
			if !isTagNameBoundaryByte(after) {
				pos = afterIdx
				continue
			}
			openEnd := -1
			var quote byte
			for cur := afterIdx; cur < n; cur++ {
				ch := src[cur]
				if quote != 0 {
					if ch == quote {
						quote = 0
					}
				} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(src, cur) {
					quote = ch
				} else if ch == '>' {
					openEnd = cur + 1
					break
				}
			}
			if openEnd < 0 {
				break
			}
			closePos := findNextValidCloseTagFold(src, "</script", openEnd)
			if closePos < openEnd {
				break
			}
			attrStr := src[afterIdx : openEnd-1]
			if indexFoldASCIIExtract(attrStr, "ld+json") >= 0 ||
				indexFoldASCIIExtract(attrStr, "ld&#x2b;json") >= 0 ||
				indexFoldASCIIExtract(attrStr, "ld&#43;json") >= 0 {
				attrs := parseTagAttrs(attrStr)
				if IsJSONLDScriptAttr("type=\"" + attrs["type"] + "\"") {
					var parsed any
					if err := json.Unmarshal([]byte(strings.TrimSpace(src[openEnd:closePos])), &parsed); err == nil {
						visit(parsed, 0)
					}
				}
			}
			if gtRel := strings.IndexByte(src[closePos+8:], '>'); gtRel >= 0 {
				pos = closePos + 8 + gtRel + 1
			} else {
				pos = closePos + 8
			}
		}
	}
	return entities
}

type schemaMetaResult struct {
	author        string
	publishedTime string
	modifiedTime  string
	siteName      string
	articleBody   string
}

func extractSchemaMetadataAndBody(entities []map[string]any, baseURL string) schemaMetaResult {
	var res schemaMetaResult
	var extractAuthors func(raw any) []string
	extractAuthors = func(raw any) []string {
		switch v := raw.(type) {
		case string:
			c := cleanAuthorMetaString(v)
			if c != "" && !isPlaceholderMetaValue(c) {
				return []string{c}
			}
		case []any:
			var out []string
			for _, item := range v {
				out = append(out, extractAuthors(item)...)
			}
			return out
		case map[string]any:
			if name, ok := v["name"].(string); ok {
				c := cleanAuthorMetaString(name)
				if c != "" && !isPlaceholderMetaValue(c) {
					return []string{c}
				}
			}
		}
		return nil
	}

	for _, ent := range entities {
		if isEmbeddedMediaSchemaEntity(ent, baseURL) {
			continue
		}
		if res.author == "" && ent["author"] != nil {
			rawNames := extractAuthors(ent["author"])
			seen := make(map[string]bool)
			var uniq []string
			for _, nm := range rawNames {
				if !seen[nm] {
					seen[nm] = true
					uniq = append(uniq, nm)
					if len(uniq) >= 8 {
						break
					}
				}
			}
			if len(uniq) > 0 {
				res.author = strings.Join(uniq, ", ")
			}
		}
		if res.publishedTime == "" {
			if dp, ok := ent["datePublished"].(string); ok && !isPlaceholderMetaValue(dp) {
				res.publishedTime = strings.TrimSpace(dp)
			}
		}
		if res.modifiedTime == "" {
			if dm, ok := ent["dateModified"].(string); ok && !isPlaceholderMetaValue(dm) {
				res.modifiedTime = strings.TrimSpace(dm)
			}
		}
		if res.siteName == "" {
			cand := ""
			if pub, ok := ent["publisher"].(map[string]any); ok {
				if pn, ok := pub["name"].(string); ok {
					cand = pn
				}
			}
			if cand == "" {
				tStr := strings.ToLower(jsonScalarToString(ent["@type"]))
				if tStr == "website" {
					if nm, ok := ent["name"].(string); ok {
						cand = nm
					}
				}
			}
			if cand != "" && !isPlaceholderMetaValue(cand) {
				res.siteName = strings.TrimSpace(cand)
			}
		}
		bodyCand := ""
		if ab, ok := ent["articleBody"].(string); ok {
			bodyCand = strings.TrimSpace(ab)
		} else if tx, ok := ent["text"].(string); ok {
			tLower := strings.ToLower(jsonScalarToString(ent["@type"]))
			if strings.Contains(tLower, "article") || strings.Contains(tLower, "posting") ||
				strings.Contains(tLower, "question") || strings.Contains(tLower, "answer") {
				bodyCand = strings.TrimSpace(tx)
			}
		}
		if bodyCand != "" && len(bodyCand) > len(res.articleBody) {
			res.articleBody = bodyCand
		}
	}
	return res
}

type parsedSimpleSelector struct {
	tag string
	id  string
	cls string
}

func parseSimpleSelectorList(rawSelectors []string) []parsedSimpleSelector {
	if len(rawSelectors) == 0 {
		return nil
	}
	limit := len(rawSelectors)
	if limit > 25 {
		limit = 25
	}
	var out []parsedSimpleSelector
	for _, raw := range rawSelectors[:limit] {
		s := strings.TrimSpace(raw)
		if s == "" || len(s) > 80 {
			continue
		}
		m := reSimpleSelector.FindStringSubmatch(s)
		if len(m) < 4 || (m[1] == "" && m[2] == "" && m[3] == "") {
			continue
		}
		out = append(out, parsedSimpleSelector{
			tag: strings.ToLower(m[1]),
			id:  strings.ToLower(m[2]),
			cls: strings.ToLower(m[3]),
		})
	}
	return out
}

func tagMatchesSimpleSelectors(tagLower, attrStr string, selectors []parsedSimpleSelector) bool {
	if len(selectors) == 0 {
		return false
	}
	var parsedAttrs map[string]string
	var classSet map[string]bool
	for _, sel := range selectors {
		if sel.tag != "" && sel.tag != tagLower {
			continue
		}
		if sel.id != "" || sel.cls != "" {
			if parsedAttrs == nil {
				parsedAttrs = parseTagAttrs(attrStr)
			}
			if sel.id != "" && strings.ToLower(strings.TrimSpace(parsedAttrs["id"])) != sel.id {
				continue
			}
			if sel.cls != "" {
				if classSet == nil {
					classSet = make(map[string]bool)
					for _, tok := range strings.Fields(strings.ToLower(parsedAttrs["class"])) {
						classSet[tok] = true
					}
				}
				if !classSet[sel.cls] {
					continue
				}
			}
		}
		return true
	}
	return false
}

func applyIncludeAndExcludeTagSelectors(rawHTML string, includeTags, excludeTags []string) string {
	out := truncateUTF8Safe(rawHTML, maxHTMLScanChars)
	parsedInclude := parseSimpleSelectorList(includeTags)
	if len(parsedInclude) > 0 {
		type spanRange struct{ start, end int }
		var matched []spanRange
		matchTag := ""
		matchDepth := 0
		matchStart := 0
		src := out
		scanHTMLTagsLinear(src, func(tag scannedTag) bool {
			tLower := tag.tagNameLower
			isSelf := !tag.isClosing && (fullDocVoidHTMLTags[tLower] || tag.isSelfClosing)
			if matchDepth > 0 {
				if tLower == matchTag {
					if tag.isClosing {
						matchDepth--
						if matchDepth == 0 {
							matched = append(matched, spanRange{matchStart, tag.end})
						}
					} else if !isSelf {
						matchDepth++
					}
				}
				return true
			}
			if !tag.isClosing && tagMatchesSimpleSelectors(tLower, tag.attrs, parsedInclude) {
				if isSelf {
					matched = append(matched, spanRange{tag.index, tag.end})
				} else {
					matchTag = tLower
					matchDepth = 1
					matchStart = tag.index
				}
			}
			return true
		}, maxHTMLScanChars, false)
		if matchDepth > 0 {
			matched = append(matched, spanRange{matchStart, len(src)})
		}
		if len(matched) > 0 {
			parts := make([]string, len(matched))
			for i, r := range matched {
				parts[i] = src[r.start:r.end]
			}
			out = strings.Join(parts, "\n\n")
		}
	}

	parsedExclude := parseSimpleSelectorList(excludeTags)
	if len(parsedExclude) > 0 {
		var chunks []string
		lastKeepIdx := 0
		skipTag := ""
		skipDepth := 0
		skipStartIdx := 0
		src := out
		scanHTMLTagsLinear(src, func(tag scannedTag) bool {
			tLower := tag.tagNameLower
			isSelf := !tag.isClosing && (fullDocVoidHTMLTags[tLower] || tag.isSelfClosing)
			if skipDepth > 0 {
				if tLower == skipTag {
					if tag.isClosing {
						skipDepth--
						if skipDepth == 0 {
							lastKeepIdx = tag.end
						}
					} else if !isSelf {
						skipDepth++
					}
				}
				return true
			}
			if !tag.isClosing && tagMatchesSimpleSelectors(tLower, tag.attrs, parsedExclude) {
				chunks = append(chunks, src[lastKeepIdx:tag.index])
				if isSelf {
					lastKeepIdx = tag.end
				} else {
					skipTag = tLower
					skipDepth = 1
					skipStartIdx = tag.index
				}
			}
			return true
		}, maxHTMLScanChars, false)
		if len(chunks) > 0 || skipDepth > 0 {
			if skipDepth > 0 {
				chunks = append(chunks, src[skipStartIdx:])
			} else if lastKeepIdx < len(src) {
				chunks = append(chunks, src[lastKeepIdx:])
			}
			out = strings.Join(chunks, "")
		}
	}
	return out
}

func extractBalancedRoleMainHTML(rawHTML string) (string, bool) {
	if indexFoldASCIIExtract(rawHTML, "role") < 0 {
		return "", false
	}
	targetTag := ""
	contentStart := -1
	depth := 0
	var matched string
	found := false

	scanHTMLTagsLinear(rawHTML, func(tag scannedTag) bool {
		if tag.tagNameLower != "div" && tag.tagNameLower != "section" {
			return true
		}
		if targetTag == "" {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			attrs := parseTagAttrs(tag.attrs)
			if strings.EqualFold(strings.TrimSpace(attrs["role"]), "main") {
				targetTag = tag.tagNameLower
				contentStart = tag.end
				depth = 1
			}
			return true
		}
		if tag.tagNameLower != targetTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				matched = rawHTML[contentStart:tag.index]
				found = true
				return false
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanChars, false)
	return matched, found
}

// extractBalancedMainIDHTML extracts the inner HTML of a canonical main-content container element
// (`<div|section id="docContent|main-content|main_content">`) when no `<main>`, `<article>`, or `role="main"` exists.
func extractBalancedMainIDHTML(rawHTML string) (string, bool) {
	if indexFoldASCIIExtract(rawHTML, "id=") < 0 {
		return "", false
	}
	targetTag := ""
	contentStart := -1
	depth := 0
	var matched string
	found := false

	scanHTMLTagsLinear(rawHTML, func(tag scannedTag) bool {
		if tag.tagNameLower != "div" && tag.tagNameLower != "section" {
			return true
		}
		if targetTag == "" {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			attrs := parseTagAttrs(tag.attrs)
			switch strings.ToLower(strings.TrimSpace(attrs["id"])) {
			case "doccontent", "main-content", "main_content":
				targetTag = tag.tagNameLower
				contentStart = tag.end
				depth = 1
			}
			return true
		}
		if tag.tagNameLower != targetTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				matched = rawHTML[contentStart:tag.index]
				found = true
				return false
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanChars, false)
	return matched, found
}

func isAriaHiddenStrippedTag(tagLower string) bool {
	switch tagLower {
	case "span", "i", "bdi", "p":
		return true
	}
	return false
}

func shouldStripSubtreeOpenTag(tagLower, attrStr string) bool {
	if attrStr == "" || tagLower == "html" || tagLower == "body" || tagLower == "main" || tagLower == "article" {
		return false
	}
	lowAttr := asciiLowerExtractString(attrStr)
	if !strings.Contains(lowAttr, "hidden") && !strings.Contains(lowAttr, "style") &&
		!strings.Contains(lowAttr, "role") && !strings.Contains(lowAttr, "class") && !strings.Contains(lowAttr, "aria-hidden") {
		return false
	}
	attrs := parseTagAttrs(attrStr)
	if hv, hasHidden := attrs["hidden"]; hasHidden {
		hvLower := strings.ToLower(strings.TrimSpace(hv))
		if hvLower != "false" && hvLower != "0" {
			return true
		}
	}
	if styleVal := attrs["style"]; styleVal != "" {
		if !strings.Contains(lowAttr, "mwe-math") && !strings.Contains(lowAttr, "katex-mathml") && !strings.Contains(lowAttr, "mjx-assistive") {
			if reStyleHidden.MatchString(styleVal) || isHiddenInlineStyle(styleVal) {
				return true
			}
		}
	}
	if roleVal := strings.ToLower(strings.TrimSpace(attrs["role"])); nonContentRoles[roleVal] {
		return true
	}
	if isAriaHiddenStrippedTag(tagLower) && strings.EqualFold(strings.TrimSpace(attrs["aria-hidden"]), "true") {
		return true
	}
	if classVal := strings.TrimSpace(attrs["class"]); classVal != "" {
		tokens := strings.Fields(strings.ToLower(classVal))
		hasDNoneOrTw := false
		for _, tok := range tokens {
			if alwaysHiddenOrChromeClasses[tok] {
				return true
			}
			if tok == "d-none" || tok == "tw-hidden" {
				hasDNoneOrTw = true
			}
		}
		if hasDNoneOrTw && !reResponsiveShow.MatchString(classVal) {
			return true
		}
	}
	return false
}

func stripFullDocHiddenAndChromeSubtrees(rawHTML string) string {
	src := truncateUTF8Safe(rawHTML, maxHTMLScanChars)
	if indexFoldASCIIExtract(src, "class") < 0 &&
		!containsAnyFoldASCIIExtract(src, "hidden", "style", "role") {
		return src
	}
	var chunks []string
	lastKeepIdx := 0
	skipTag := ""
	skipDepth := 0
	skipStartIdx := 0
	menuChecks := 0
	revealEnd := 0 // end of the kept scroll-reveal listing the scan is in

	scanHTMLTagsLinear(src, func(tag scannedTag) bool {
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (fullDocVoidHTMLTags[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						lastKeepIdx = tag.end
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if !tag.isClosing && (shouldStripSubtreeOpenTag(tLower, tag.attrs) || isMobileMenuElement(src, tag, &menuChecks)) {
			if !isSelf && isRevealStartElement(tLower, tag.attrs) {
				if tag.index < revealEnd {
					return true
				}
				if revealEnd = revealListingEnd(src, tag); revealEnd > 0 {
					return true
				}
			}
			chunks = append(chunks, src[lastKeepIdx:tag.index])
			if isSelf {
				lastKeepIdx = tag.end
			} else {
				skipTag = tLower
				skipDepth = 1
				skipStartIdx = tag.index
			}
		}
		return true
	}, maxHTMLScanChars, false)

	if len(chunks) == 0 && skipDepth == 0 {
		return src
	}
	if skipDepth > 0 {
		chunks = append(chunks, src[skipStartIdx:])
	} else if lastKeepIdx < len(src) {
		chunks = append(chunks, src[lastKeepIdx:])
	}
	return strings.Join(chunks, "")
}
