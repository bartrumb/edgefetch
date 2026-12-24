package extract

import (
	"encoding/json"
	"strconv"
	"strings"
)

// standardizeHTMLElements rewrites what documentation sites, wikis and blogs each write in their own way (code blocks,
// footnotes, math, callouts) into plain elements or finished Markdown. It runs before the conversion to Markdown.
func standardizeHTMLElements(html string, stashCode, stashInline func(string) string) string {
	html = unwrapCodeTables(html)
	html = propagateSphinxPreLangLinear(html)
	html = writeHighlightBlocks(html, stashCode)
	html = markTaskCheckboxes(html)
	html = writeFootnotes(html)
	html = propagateVitePressPreLangLinear(html)
	html = dropMathFallbackImages(html)
	html = markDisplayMath(html)
	html = writeMathML(html)
	html = writeMathJaxContainers(html)
	html = convertCalloutsLinear(html, stashInline)
	return pickBestPictureSource(html)
}

// unwrapCodeTables removes the line numbers of code that is laid out as a table, and then the table around the <pre>.
func unwrapCodeTables(html string) string {
	if !hasAnyExactOpenTagFoldASCII(html, []string{"td"}) ||
		!containsAnyFoldASCIIExtract(html, "lntd", "gutter", "hljs-ln-numbers", "blob-num") {
		return html
	}
	html = replacePairedHTMLElementsLinear(html, []string{"td"}, func(full, _, attrs, inner string) string {
		if isLineNumberCell(attrs, inner) {
			return ""
		}
		return full
	}, maxHTMLScanChars, 12000)
	return replacePairedHTMLElementsLinear(html, []string{"table"}, func(full, _, _, inner string) string {
		if !strings.Contains(asciiLowerExtractString(inner), "<pre") {
			return full
		}
		content := strings.TrimSpace(replaceHTMLTagsQuoteAwareLinear(inner, func(t scannedTag) string {
			if t.tagNameLower == "tbody" || t.tagNameLower == "tr" || t.tagNameLower == "td" {
				return ""
			}
			return t.rawTag
		}, 65536, false))
		if hasPrefixFoldASCIIFullDoc(content, "<pre") && hasSuffixFoldASCIIFullDoc(content, "</pre>") {
			return "\n\n" + content + "\n\n"
		}
		return full
	}, maxHTMLScanChars, 65536)
}

func isLineNumberCell(attrs, inner string) bool {
	if !hasClassToken(attrs, "lntd") && !hasClassToken(attrs, "gutter") &&
		!hasClassToken(attrs, "hljs-ln-numbers") && !hasClassToken(attrs, "blob-num") {
		return false
	}
	text := strings.TrimSpace(stripHTMLTagsQuoteAwareLinear(inner, "", 12000))
	for i := 0; i < len(text); i++ {
		if !isASCIIDigit(text[i]) && !isASCIIWhitespaceByte(text[i]) {
			return false
		}
	}
	return text != ""
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

// writeHighlightBlocks writes the `<div class="highlight ..."><pre>...</pre></div>` of GitHub and Sphinx as a fence.
func writeHighlightBlocks(html string, stashCode func(string) string) string {
	if indexFoldASCIIExtract(html, "<pre") < 0 || indexFoldASCIIExtract(html, "highlight") < 0 {
		return html
	}
	var out []string
	copied := 0
	scanHTMLTagsLinear(html, func(tag scannedTag) bool {
		if tag.index < copied || tag.isClosing || tag.isSelfClosing || tag.tagNameLower != "div" ||
			indexFoldASCIIExtract(tag.attrs, "highlight") < 0 || !hasClassToken(tag.attrs, "highlight") {
			return true
		}
		preAttrs, preInner, end, ok := solePreInDiv(html, tag.end)
		if !ok {
			return true
		}
		code := parseTagAttrs(tag.attrs)["data-snippet-clipboard-copy-content"]
		if strings.TrimSpace(code) == "" {
			code = DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinear(preInner, "", 100000))
		}
		lang := inferCodeFenceLang(tag.attrs, preAttrs)
		fence := "\n\n" + MakeSafeCodeFence(strings.TrimSpace(code), lang, false) + "\n\n"
		out = append(out, html[copied:tag.index], stashCode(fence))
		copied = end
		return true
	}, maxHTMLScanChars, false)
	if len(out) == 0 {
		return html
	}
	return strings.Join(append(out, html[copied:]), "")
}

// solePreInDiv reads the <pre> that is all the content of the <div> whose opening tag ends at pos. end is behind the
// closing tag of the <div>.
func solePreInDiv(html string, pos int) (attrs, inner string, end int, ok bool) {
	const openPre, closePre, closeDiv = "<pre", "</pre>", "</div>"
	pos = skipASCIISpace(html, pos)
	attrStart := pos + len(openPre)
	if !hasPrefixFoldASCIIFullDoc(html[pos:], openPre) ||
		(attrStart < len(html) && !isTagNameBoundaryByte(html[attrStart])) {
		return "", "", 0, false
	}
	attrLen := strings.IndexByte(html[attrStart:], '>')
	if attrLen < 0 || attrLen > 800 {
		return "", "", 0, false
	}
	start := attrStart + attrLen + 1
	closeAt := findNextValidCloseTagFold(html, "</pre", start)
	if closeAt < 0 || closeAt-start > 100000 {
		return "", "", 0, false
	}
	divAt := skipASCIISpace(html, closeAt+len(closePre))
	if divAt > len(html) || !hasPrefixFoldASCIIFullDoc(html[divAt:], closeDiv) {
		return "", "", 0, false
	}
	return html[attrStart : start-1], html[start:closeAt], divAt + len(closeDiv), true
}

func skipASCIISpace(s string, pos int) int {
	for pos < len(s) && isASCIIWhitespaceByte(s[pos]) {
		pos++
	}
	return pos
}

// markTaskCheckboxes replaces the checkboxes of a task list with placeholders that become "[x]" and "[ ]" at the end.
func markTaskCheckboxes(html string) string {
	if indexFoldASCIIExtract(html, "<input") < 0 || indexFoldASCIIExtract(html, "checkbox") < 0 {
		return html
	}
	return replaceHTMLOpenTagsLinear(html, []string{"input"}, func(tag scannedTag) string {
		if indexFoldASCIIExtract(tag.attrs, "checkbox") < 0 {
			return tag.rawTag
		}
		attrs := parseTagAttrs(tag.attrs)
		if !strings.EqualFold(strings.TrimSpace(attrs["type"]), "checkbox") {
			return tag.rawTag
		}
		value, isChecked := attrs["checked"]
		value = strings.ToLower(strings.TrimSpace(value))
		if isChecked && value != "false" && value != "0" {
			return "@@EFTASKX@@ "
		}
		return "@@EFTASKO@@ "
	}, maxHTMLScanChars)
}

// writeFootnotes writes footnote references and their definitions as `[^id]`.
func writeFootnotes(html string) string {
	if !containsAnyFoldASCIIExtract(html, "fnref", "footnote") {
		return html
	}
	if indexFoldASCIIExtract(html, "<sup") >= 0 &&
		containsAnyFoldASCIIExtract(html, "fnref:", "user-content-fnref-", "#fn:", "#user-content-fn-", "#footnote-") {
		html = writeFootnoteReferences(html)
	}
	return writeFootnoteDefinitions(html)
}

// writeFootnoteReferences rewrites `<sup id="fnref:1"><a href="#fn:1">1</a></sup>`.
func writeFootnoteReferences(html string) string {
	const maxReference = 700
	var out []string
	copied := 0
	for pos := 0; pos < len(html); {
		rel := indexFoldASCIIExtract(html[pos:], "<sup")
		if rel < 0 {
			break
		}
		sup := pos + rel
		pos = sup + len("<sup")
		if pos >= len(html) || !isTagNameBoundaryByte(html[pos]) {
			continue
		}
		window := html[sup:min(sup+maxReference, len(html))]
		loc := reSupFootnoteRef.FindStringSubmatchIndex(window)
		if loc == nil || loc[0] != 0 {
			continue
		}
		pos = sup + loc[1]
		id := footnoteReferenceID(window[loc[2]:loc[3]], window[loc[4]:loc[5]])
		if id == "" {
			continue
		}
		out = append(out, html[copied:sup], "[^"+id+"]")
		copied = pos
	}
	if len(out) == 0 {
		return html
	}
	return strings.Join(append(out, html[copied:]), "")
}

func footnoteReferenceID(supAttrs, anchorAttrs string) string {
	href := strings.TrimSpace(parseTagAttrs(anchorAttrs)["href"])
	id := trimAnyPrefixFold(href, "#fn:", "#user-content-fn-", "#footnote-")
	if id == "" {
		supID := strings.TrimSpace(parseTagAttrs(supAttrs)["id"])
		id = trimAnyPrefixFold(supID, "fnref:", "user-content-fnref-")
	}
	// A note that is referenced again has "-2" behind its name.
	if dash := strings.LastIndexByte(id, '-'); dash > 0 && isAllASCIIDigits(id[dash+1:]) {
		id = id[:dash]
	}
	return footnoteName(id)
}

func isAllASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

// trimAnyPrefixFold returns s without the first of the prefixes that it starts with, or "" when it has none of them.
func trimAnyPrefixFold(s string, lowerPrefixes ...string) string {
	for _, prefix := range lowerPrefixes {
		if hasPrefixFoldASCIIFullDoc(s, prefix) {
			return s[len(prefix):]
		}
	}
	return ""
}

// footnoteName keeps the characters of id that a Markdown footnote name may hold.
func footnoteName(id string) string {
	var name strings.Builder
	for i := 0; i < len(id); i++ {
		if c := id[i]; isASCIIAlnumExtract(c) || c == '_' || c == '-' {
			name.WriteByte(c)
		}
	}
	return name.String()
}

// writeFootnoteDefinitions rewrites `<section id="footnotes"><ol><li id="fn:1">...</li></ol></section>`.
func writeFootnoteDefinitions(html string) string {
	return replacePairedHTMLElementsLinear(html, []string{"section", "div"}, func(full, _, attrStr, inner string) string {
		attrs := parseTagAttrs(attrStr)
		if !strings.Contains(strings.ToLower(attrs["id"]+" "+attrs["class"]), "footnote") ||
			!strings.Contains(asciiLowerExtractString(inner), "<ol") {
			return full
		}
		var notes []string
		replacePairedHTMLElementsLinear(inner, []string{"li"}, func(_, _, itemAttrs, item string) string {
			itemID := strings.TrimSpace(parseTagAttrs(itemAttrs)["id"])
			name := footnoteName(trimAnyPrefixFold(itemID, "fn:", "user-content-fn-", "footnote-"))
			if name == "" {
				name = strconv.Itoa(len(notes) + 1)
			}
			item = reFootnoteBackref.ReplaceAllString(item, "")
			if text := strings.TrimRight(cleanInlineHTML(item), " \t\u21a9\uFE0E"); text != "" {
				notes = append(notes, "[^"+name+"]: "+text)
			}
			return ""
		}, 40000, 4000)
		if len(notes) == 0 {
			return full
		}
		return "\n\n" + strings.Join(notes, "\n") + "\n\n"
	}, maxHTMLScanChars, 45000)
}

// dropMathFallbackImages removes the picture that MediaWiki adds to a formula.
func dropMathFallbackImages(html string) string {
	if !strings.Contains(html, "mwe-math-fallback-image") {
		return html
	}
	return replaceHTMLOpenTagsLinear(html, []string{"img"}, func(tag scannedTag) string {
		if strings.Contains(tag.attrs, "mwe-math-fallback-image") {
			return ""
		}
		return tag.rawTag
	}, maxHTMLScanChars)
}

// markDisplayMath marks the <math> inside a block of KaTeX or MathJax, so that writeMathML writes it as a block.
func markDisplayMath(html string) string {
	if !containsAnyFoldASCIIExtract(html, "katex-display", "mathjax_display") {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"span", "div"}, func(full, _, attrs, _ string) string {
		if !hasClassToken(attrs, "katex-display") && !hasClassToken(attrs, "mathjax_display") {
			return full
		}
		at := strings.Index(asciiLowerExtractString(full), "<math")
		if at < 0 {
			return full
		}
		nameEnd := at + len("<math")
		if nameEnd < len(full) && !isTagNameBoundaryByte(full[nameEnd]) {
			return full
		}
		return full[:at] + `<math data-ef-display="block"` + full[nameEnd:]
	}, maxHTMLScanChars, 16000)
}

func writeMathML(html string) string {
	if indexFoldASCIIExtract(html, "<math") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"math"}, func(full, _, attrStr, inner string) string {
		attrs := parseTagAttrs(attrStr)
		tex := normalizeLatexSource(mathMLSource(attrs, inner))
		if tex == "" {
			return full
		}
		isBlock := attrs["display"] == "block" || attrs["data-ef-display"] == "block" || strings.Contains(tex, "\n")
		return markdownMath(tex, isBlock)
	}, maxHTMLScanChars, 24000)
}

// mathMLSource returns the LaTeX that a <math> element carries: in an annotation (KaTeX), in an attribute, or in the
// `data-mw` of MediaWiki.
func mathMLSource(attrs map[string]string, inner string) string {
	annotation := ""
	found := false
	replacePairedHTMLElementsLinear(inner, []string{"annotation"}, func(_, _, annotationAttrs, text string) string {
		if !found && strings.EqualFold(strings.TrimSpace(parseTagAttrs(annotationAttrs)["encoding"]), "application/x-tex") {
			annotation = text
			found = true
		}
		return ""
	}, 24000, 24000)
	if found {
		return annotation
	}
	for _, name := range []string{"alttext", "data-latex"} {
		if attrs[name] != "" {
			return attrs[name]
		}
	}
	dataMW := attrs["data-mw"]
	if !strings.Contains(dataMW, "extsrc") {
		return ""
	}
	var extension struct {
		Body struct {
			ExtSrc string `json:"extsrc"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(dataMW), &extension); err != nil {
		return ""
	}
	return extension.Body.ExtSrc
}

func writeMathJaxContainers(html string) string {
	if indexFoldASCIIExtract(html, "<mjx-container") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"mjx-container"}, func(full, _, attrStr, _ string) string {
		attrs := parseTagAttrs(attrStr)
		source := attrs["data-latex"]
		if source == "" {
			source = attrs["data-math"]
		}
		tex := normalizeLatexSource(source)
		if tex == "" {
			return full
		}
		return markdownMath(tex, attrs["display"] == "true" || attrs["display"] == "block")
	}, maxHTMLScanChars, 12000)
}

// pickBestPictureSource reduces a <picture> to its <img>. An <img> without a real src gets the largest image of the
// first <source>.
func pickBestPictureSource(html string) string {
	if indexFoldASCIIExtract(html, "<picture") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"picture"}, func(full, _, _, inner string) string {
		best := largestPictureSource(inner)
		if best == "" {
			return full
		}
		isFirst := true
		return replaceHTMLOpenTagsLinear(inner, []string{"img"}, func(img scannedTag) string {
			if !isFirst {
				return img.rawTag
			}
			isFirst = false
			if !isLazyPlaceholderImageURL(parseTagAttrs(img.attrs)["src"]) {
				return img.rawTag
			}
			return `<img src="` + strings.ReplaceAll(best, `"`, "%22") + `" ` + img.attrs + `>`
		}, 8000)
	}, maxHTMLScanChars, 8000)
}

func largestPictureSource(picture string) string {
	best := ""
	scanHTMLTagsLinear(picture, func(tag scannedTag) bool {
		if tag.isClosing || tag.tagNameLower != "source" {
			return true
		}
		attrs := parseTagAttrs(tag.attrs)
		srcset := attrs["srcset"]
		if srcset == "" {
			srcset = attrs["data-srcset"]
		}
		best = ExtractLargestURLFromSrcset(srcset)
		return best == ""
	}, 8000, false)
	return best
}
