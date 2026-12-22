package extract

import (
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

// htmlMarkdownWriter turns HTML into Markdown, one kind of element after the other, inner elements before outer ones.
// Finished code is kept in stash and a placeholder stands in its place, so that no later step changes it.
type htmlMarkdownWriter struct {
	baseURL       string
	includeImages bool
	stash         []string
}

const (
	codePlaceholder   = "@@EFCODE_"
	fencePlaceholder  = "@@EFFENCE_"
	inlinePlaceholder = "@@EFINLINE_"
)

func (w *htmlMarkdownWriter) placeholder(prefix, md string) string {
	w.stash = append(w.stash, md)
	return prefix + strconv.Itoa(len(w.stash)-1) + "@@"
}

func (w *htmlMarkdownWriter) stashCode(md string) string {
	return w.placeholder(codePlaceholder, md)
}

func (w *htmlMarkdownWriter) stashFence(md string) string {
	return "\n\n" + w.placeholder(fencePlaceholder, strings.TrimSpace(md)) + "\n\n"
}

func (w *htmlMarkdownWriter) stashInline(md string) string {
	if md == "" {
		return ""
	}
	return "`" + w.placeholder(inlinePlaceholder, md) + "`"
}

// headingTags is also the order in which the levels are tried.
var headingTags = []string{"h1", "h2", "h3", "h4", "h5", "h6"}

// write converts html. The result still holds placeholders; finish puts the code back.
func (w *htmlMarkdownWriter) write(html string) string {
	md := replaceHTMLOpenTagsLinearFullDocGo(html, []string{"wbr"}, func(scannedTagFullDocGo) string { return "" }, maxHTMLScanCharsFullDocGo)
	md = separateAdjacentElements(md)
	md = dropEmptyCodeFrameCaptions(md)
	md = w.writePreBlocks(md)
	md = w.writeFigures(md)
	md = w.writeTables(md)
	md = w.writeInlineCode(md)
	md = w.writeLinkedHeadings(md)
	md = writeHeadings(md)
	md = writeDetails(md)
	md = writeSummaries(md)
	md = w.writeInlineLinks(md)
	for _, mark := range textMarks {
		md = mark.write(md)
	}
	md = writeDefinitionTerms(md)
	md = writeBlockquotes(md)
	md = w.writeImages(md)
	md = writeLists(md)
	md = w.writeBlockLinks(md)
	return replaceHTMLTagsQuoteAwareLinearFullDocGo(md, leftoverTagText, maxHTMLScanCharsFullDocGo, true)
}

// separateAdjacentElements puts a space between links and code spans that touch, so that their texts do not run
// together.
func separateAdjacentElements(html string) string {
	if indexFoldASCIIExtract(html, "<a") >= 0 {
		if indexFoldASCIIExtract(html, "</a><a") >= 0 {
			html = insertSpaceBetweenAdjacentCloseOpenTagFullDocGo(html, "</a>", "<a")
		}
		html = insertSpaceBeforeAnchorLinearFullDocGo(html)
	}
	if indexFoldASCIIExtract(html, "</code><code") >= 0 {
		html = insertSpaceBetweenAdjacentCloseOpenTagFullDocGo(html, "</code>", "<code")
	}
	return html
}

// dropEmptyCodeFrameCaptions removes the <figcaption class="header"> that Expressive Code puts above a code block when
// it holds only a title for screen readers.
func dropEmptyCodeFrameCaptions(html string) string {
	if indexFoldASCIIExtract(html, "<figcaption") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"figcaption"}, func(full, _, attrs, inner string) string {
		if !hasClassTokenFullDocGo(attrs, "header") || len(inner) > 600 {
			return full
		}
		lower := asciiLowerExtractString(inner)
		if !strings.Contains(lower, "title") || !strings.Contains(lower, "sr-only") {
			return full
		}
		visible := replacePairedHTMLElementsLinearFullDocGo(inner, []string{"span"}, func(span, _, spanAttrs, _ string) string {
			if hasClassTokenFullDocGo(spanAttrs, "sr-only") {
				return ""
			}
			return span
		}, 600, 600)
		if cleanInlineHTMLFullDocGo(visible) == "" {
			return ""
		}
		return full
	}, maxHTMLScanCharsFullDocGo, 600)
}

func (w *htmlMarkdownWriter) writePreBlocks(html string) string {
	if indexFoldASCIIExtract(html, "<pre") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"pre"}, func(_, _, attrs, inner string) string {
		if indexFoldASCIIExtract(inner, "<button") >= 0 {
			inner = stripHTMLTagsLinearFullDocGo(inner, []string{"button"}, "", maxHTMLScanCharsFullDocGo)
		}
		codeAttrs, code := unwrapCodeElement(inner)
		lang := inferCodeFenceLangFullDocGo(attrs, codeAttrs)
		if strings.Contains(code, "ec-line") {
			code = breakExpressiveCodeLines(code)
		}
		text := DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinearFullDocGo(code, "", maxHTMLScanCharsFullDocGo))
		return w.stashFence(MakeSafeCodeFence(strings.TrimSpace(text), lang, false))
	}, maxHTMLScanCharsFullDocGo, maxHTMLScanCharsFullDocGo)
}

// unwrapCodeElement takes the <code> out of a <pre>. A <pre> that holds more than one <code> keeps its content, and
// only the attributes of the first are returned.
func unwrapCodeElement(preInner string) (attrs, code string) {
	code = preInner
	trimmed := strings.TrimSpace(preInner)
	if !hasPrefixFoldASCIIFullDoc(trimmed, "<code") || !hasSuffixFoldASCIIFullDoc(trimmed, "</code>") {
		return "", code
	}
	found := false
	replacePairedHTMLElementsLinearFullDocGo(trimmed, []string{"code"}, func(full, _, codeAttrs, inner string) string {
		if !found {
			found = true
			attrs = codeAttrs
			if len(full) == len(trimmed) {
				code = inner
			}
		}
		return ""
	}, len(trimmed), len(trimmed))
	return attrs, code
}

// breakExpressiveCodeLines turns each `<div class="ec-line">` of Expressive Code into a line of its own.
func breakExpressiveCodeLines(code string) string {
	code = strings.NewReplacer("\r\n", "", "\n", "").Replace(code)
	return replaceHTMLOpenTagsLinearFullDocGo(code, []string{"div"}, func(t scannedTagFullDocGo) string {
		if hasClassTokenFullDocGo(t.attrs, "ec-line") {
			return "\n"
		}
		return t.rawTag
	}, maxHTMLScanCharsFullDocGo)
}

func (w *htmlMarkdownWriter) writeFigures(html string) string {
	if indexFoldASCIIExtract(html, "<figure") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"figure"}, func(full, _, _, inner string) string {
		if md, ok := w.figureMarkdown(inner); ok {
			return md
		}
		return full
	}, maxHTMLScanCharsFullDocGo, 8000)
}

// figureMarkdown writes a <figure> that is an image with an optional caption; ok is false for any other figure.
func (w *htmlMarkdownWriter) figureMarkdown(inner string) (md string, ok bool) {
	if strings.Contains(asciiLowerExtractString(inner), "<figure") {
		return "", false
	}
	content := asciiLowerExtractString(stripHTMLTagsLinearFullDocGo(inner, []string{"figcaption"}, "", 8000))
	if strings.Contains(content, "<pre") || strings.Contains(content, "<table") || strings.Contains(content, "<p") {
		return "", false
	}
	var attrs map[string]string
	scanHTMLTagsLinearFullDocGo(inner, func(t scannedTagFullDocGo) bool {
		if !t.isClosing && t.tagNameLower == "img" {
			attrs = parseTagAttrsFullDocGo(t.attrs)
			return false
		}
		return true
	}, 8000, false)
	if attrs == nil {
		return "", false
	}
	image, alt := w.imageMarkdown(attrs)
	if image == "" {
		return "", false
	}
	caption := ""
	replacePairedHTMLElementsLinearFullDocGo(inner, []string{"figcaption"}, func(_, _, _, text string) string {
		if caption == "" {
			caption = cleanInlineHTMLMarkdownProseFullDocGo(text)
		}
		return ""
	}, 8000, 1200)
	switch {
	case !w.includeImages && caption == "":
		return "", true
	case !w.includeImages:
		return "\n\n*" + caption + "*\n\n", true
	case caption != "" && caption != alt:
		return "\n\n" + image + "\n\n*" + caption + "*\n\n", true
	}
	return "\n\n" + image + "\n\n", true
}

// imageMarkdown writes an <img> with its alt text; image is "" for a decorative image or one without an address.
func (w *htmlMarkdownWriter) imageMarkdown(attrs map[string]string) (image, alt string) {
	src := attrs["src"]
	if isLazyPlaceholderImageURLFullDocGo(src) {
		src = ""
	}
	src = firstNonEmptyFullDocGo(
		src,
		attrs["data-src"],
		ExtractLargestURLFromSrcset(firstNonEmptyFullDocGo(attrs["srcset"], attrs["data-srcset"])),
		attrs["src"],
	)
	imageURL := resolveHTTPSHrefFullDocGo(src, w.baseURL, false)
	if imageURL == "" || isDecorativeOrTinyImageFullDocGo(attrs, imageURL) {
		return "", ""
	}
	alt = sanitizeMarkdownImageAltGo(cleanInlineHTMLFullDocGo(attrs["alt"]))
	return "![" + alt + "](" + imageURL + ")", alt
}

func (w *htmlMarkdownWriter) writeImages(html string) string {
	if !w.includeImages || indexFoldASCIIExtract(html, "<img") < 0 {
		return html
	}
	return replaceHTMLOpenTagsLinearFullDocGo(html, []string{"img"}, func(tag scannedTagFullDocGo) string {
		if hasInlineEventHandlerAttrGo(tag.attrs) {
			return ""
		}
		image, _ := w.imageMarkdown(parseTagAttrsFullDocGo(tag.attrs))
		if image == "" {
			return ""
		}
		return "\n\n" + image + "\n\n"
	}, maxHTMLScanCharsFullDocGo)
}

func (w *htmlMarkdownWriter) writeTables(html string) string {
	if indexFoldASCIIExtract(html, "<table") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"table"}, func(full, _, _, inner string) string {
		if strings.Contains(asciiLowerExtractString(inner), "<table") {
			return full
		}
		return markdownTable(w.tableRows(inner))
	}, maxHTMLScanCharsFullDocGo, maxHTMLScanCharsFullDocGo)
}

func (w *htmlMarkdownWriter) tableRows(table string) [][]string {
	var rows [][]string
	replacePairedHTMLElementsLinearFullDocGo(table, []string{"tr"}, func(_, _, _, row string) string {
		var cells []string
		hasText := false
		replacePairedHTMLElementsLinearFullDocGo(row, []string{"th", "td"}, func(_, _, _, cell string) string {
			md := w.tableCellMarkdown(cell)
			cells = append(cells, md)
			hasText = hasText || md != ""
			return ""
		}, 65536, 16384)
		if hasText {
			rows = append(rows, cells)
		}
		return ""
	}, maxHTMLScanCharsFullDocGo, 65536)
	return rows
}

// markdownTable writes rows as a GFM table with the first row as its header, without the columns that no row uses.
func markdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	cols := usedSpreadsheetColumnsGo(rows)
	if cols == 0 {
		return ""
	}
	line := func(cells []string) string {
		padded := make([]string, cols)
		copy(padded, cells)
		return "| " + strings.Join(padded, " | ") + " |"
	}
	divider := make([]string, cols)
	for i := range divider {
		divider[i] = "---"
	}
	lines := make([]string, 0, len(rows)+1)
	lines = append(lines, line(rows[0]), line(divider))
	for _, row := range rows[1:] {
		lines = append(lines, line(row))
	}
	return "\n\n" + strings.Join(lines, "\n") + "\n\n"
}

func (w *htmlMarkdownWriter) tableCellMarkdown(cell string) string {
	const maxCell, maxElement = 16384, 8192
	cell = insertSpaceBetweenAdjacentCloseOpenTagFullDocGo(cell, "</a>", "<a")
	cell = replaceHTMLOpenTagsLinearFullDocGo(cell, []string{"br"}, func(scannedTagFullDocGo) string {
		return " / "
	}, maxCell)
	cell = replacePairedHTMLElementsLinearFullDocGo(cell, []string{"code"}, w.codeSpan, maxCell, maxElement)
	cell = replacePairedHTMLElementsLinearFullDocGo(cell, []string{"a"}, func(_, _, attrs, inner string) string {
		return orSpace(w.linkMarkdown(attrs, inner))
	}, maxCell, maxElement)
	emphasis := func(mark string) func(_, _, _, inner string) string {
		return func(_, _, _, inner string) string {
			if text := cleanInlineHTMLMarkdownProseFullDocGo(inner); text != "" {
				return mark + text + mark
			}
			return " "
		}
	}
	cell = replacePairedHTMLElementsLinearFullDocGo(cell, []string{"strong", "b"}, emphasis("**"), maxCell, maxElement)
	cell = replacePairedHTMLElementsLinearFullDocGo(cell, []string{"em", "i"}, emphasis("*"), maxCell, maxElement)
	return strings.ReplaceAll(cleanInlineHTMLMarkdownProseFullDocGo(cell), "|", `\|`)
}

func orSpace(s string) string {
	if s == "" {
		return " "
	}
	return s
}

func (w *htmlMarkdownWriter) writeInlineCode(html string) string {
	if indexFoldASCIIExtract(html, "<code") < 0 && indexFoldASCIIExtract(html, "<kbd") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"code", "kbd"}, w.codeSpan, maxHTMLScanCharsFullDocGo, maxHTMLScanCharsFullDocGo)
}

func (w *htmlMarkdownWriter) codeSpan(_, _, _, inner string) string {
	return w.stashInline(formatInlineCodeSpanGo(cleanInlineHTMLFullDocGo(inner)))
}

// writeLinkedHeadings writes `<a href="..."><h2>Title</h2></a>` as a heading with a link in it.
func (w *htmlMarkdownWriter) writeLinkedHeadings(html string) string {
	if indexFoldASCIIExtract(html, "<a") < 0 || indexFoldASCIIExtract(html, "<h") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"a"}, func(full, _, attrs, inner string) string {
		level, heading := soleHeading(strings.TrimSpace(inner))
		if level == 0 {
			return full
		}
		marker := "\n\n" + strings.Repeat("#", level) + " "
		href := w.linkTarget(attrs)
		if href == "" {
			text := cleanHeadingPermalinksFullDocGo(cleanInlineHTMLMarkdownProseFullDocGo(heading))
			if text == "" {
				return ""
			}
			return marker + text + "\n\n"
		}
		text := cleanHeadingPermalinksFullDocGo(cleanInlineHTMLFullDocGo(heading))
		if text == "" {
			return ""
		}
		return marker + "[" + escapeMarkdownLinkLabelGo(text) + "](" + href + ")\n\n"
	}, maxHTMLScanCharsFullDocGo, 8192)
}

// soleHeading returns the level and content of the heading that html consists of, or level 0.
func soleHeading(html string) (level int, inner string) {
	if len(html) < 7 || html[0] != '<' || (html[1] != 'h' && html[1] != 'H') || html[2] < '1' || html[2] > '6' {
		return 0, ""
	}
	replacePairedHTMLElementsLinearFullDocGo(html, headingTags, func(full, tag, _, text string) string {
		if level == 0 && len(full) == len(html) {
			level, inner = int(tag[1]-'0'), text
		}
		return ""
	}, len(html), len(html))
	return level, inner
}

func writeHeadings(html string) string {
	if indexFoldASCIIExtract(html, "<h") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, headingTags, func(_, tag, _, inner string) string {
		text := cleanHeadingPermalinksFullDocGo(cleanInlineHTMLMarkdownProseFullDocGo(inner))
		if text == "" {
			return ""
		}
		return "\n\n" + strings.Repeat("#", int(tag[1]-'0')) + " " + text + "\n\n"
	}, maxHTMLScanCharsFullDocGo, 8192)
}

func writeDetails(html string) string {
	if indexFoldASCIIExtract(html, "<details") < 0 {
		return html
	}
	// Resolve innermost (leaf) <details>...</details> blocks first so nested <details> pair cleanly
	// and a summary-less outer <details> never steals a nested child's <summary>.
	for range 8 {
		if indexFoldASCIIExtract(html, "<details") < 0 {
			break
		}
		next, changed := replaceInnermostDetailsExtract(html, func(attrs, inner string) string {
			parsed := parseTagAttrsFullDocGo(attrs)
			_, isOpen := parsed["open"]

			label := ""
			bodyInner := inner
			if indexFoldASCIIExtract(inner, "<summary") >= 0 {
				took := false
				bodyInner = replacePairedHTMLElementsLinearFullDocGo(inner, []string{"summary"}, func(full, _, _, sumInner string) string {
					if took {
						return full
					}
					took = true
					text := reSummarySeeAllFullDocGo.ReplaceAllString(cleanInlineHTMLMarkdownProseFullDocGo(sumInner), "")
					label = cleanHeadingPermalinksFullDocGo(text)
					return ""
				}, maxHTMLScanCharsFullDocGo, 4096)
			}
			kind := "Collapsed section"
			if isOpen {
				kind = "Expanded section"
			}
			header := "\n\n> [" + kind + "]\n\n"
			if label != "" {
				header = "\n\n> [" + kind + ": **" + label + "**]\n\n"
			}
			footer := "\n\n> [/" + kind + "]\n\n"
			return header + strings.TrimSpace(bodyInner) + footer
		})
		if !changed {
			break
		}
		html = next
	}
	return html
}

// replaceInnermostDetailsExtract replaces every innermost <details>...</details> block (containing no nested
// <details> open tag) in a single O(N) linear scan.
func replaceInnermostDetailsExtract(html string, fn func(attrs, inner string) string) (string, bool) {
	lower := asciiLowerExtractString(html)
	n := len(html)
	var out strings.Builder
	out.Grow(n)
	emit := 0
	openStart, openEnd := -1, -1
	var openAttrs string
	changed := false

	for i := 0; i < n; {
		lt := strings.IndexByte(lower[i:], '<')
		if lt < 0 {
			break
		}
		pos := i + lt
		if strings.HasPrefix(lower[pos:], "<details") {
			after := pos + len("<details")
			if after < n && (lower[after] == '>' || lower[after] == '/' || lower[after] == ' ' || lower[after] == '\t' || lower[after] == '\n' || lower[after] == '\r') {
				gt := findTagEndQuotedExtract(html, after)
				if gt >= 0 {
					// If we already had an unclosed outer <details>, defer it to the next pass and track this inner one.
					openStart = pos
					openEnd = gt + 1
					openAttrs = strings.TrimSuffix(strings.TrimSpace(html[after:gt]), "/")
					i = openEnd
					continue
				}
			}
		} else if openStart >= 0 && strings.HasPrefix(lower[pos:], "</details") {
			after := pos + len("</details")
			j := after
			for j < n && (lower[j] == ' ' || lower[j] == '\t' || lower[j] == '\n' || lower[j] == '\r') {
				j++
			}
			if j < n && lower[j] == '>' {
				out.WriteString(html[emit:openStart])
				out.WriteString(fn(openAttrs, html[openEnd:pos]))
				emit = j + 1
				openStart, openEnd = -1, -1
				openAttrs = ""
				changed = true
				i = emit
				continue
			}
		}
		i = pos + 1
	}
	if !changed {
		return html, false
	}
	out.WriteString(html[emit:])
	return out.String(), true
}

func findTagEndQuotedExtract(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if (c == '"' || c == '\'') && htmlquote.OpensValue(s, i) {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func writeSummaries(html string) string {
	if indexFoldASCIIExtract(html, "<summary") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"summary"}, func(_, _, _, inner string) string {
		text := reSummarySeeAllFullDocGo.ReplaceAllString(cleanInlineHTMLMarkdownProseFullDocGo(inner), "")
		text = cleanHeadingPermalinksFullDocGo(text)
		if text == "" {
			return ""
		}
		if strings.HasPrefix(text, "#") {
			return "\n\n" + text + "\n\n"
		}
		return "\n\n**" + text + "**\n\n"
	}, maxHTMLScanCharsFullDocGo, 4096)
}

func (w *htmlMarkdownWriter) linkTarget(attrs string) string {
	return resolveHTTPSHrefFullDocGo(parseTagAttrsFullDocGo(attrs)["href"], w.baseURL, true)
}

func (w *htmlMarkdownWriter) linkMarkdown(attrs, inner string) string {
	return formatAnchorMarkdownWithBadgeImagesFullDocGo(inner, w.baseURL, w.linkTarget(attrs), w.includeImages)
}

// writeInlineLinks writes the links around text. A link around a list, table or other block stays until writeBlockLinks,
// when its content is Markdown.
func (w *htmlMarkdownWriter) writeInlineLinks(html string) string {
	if indexFoldASCIIExtract(html, "<a") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"a"}, func(full, _, attrs, inner string) string {
		if reBlockInsideInlineFullDocGo.MatchString(inner) {
			return full
		}
		return orSpace(w.linkMarkdown(attrs, inner))
	}, maxHTMLScanCharsFullDocGo, 16384)
}

func (w *htmlMarkdownWriter) writeBlockLinks(html string) string {
	if indexFoldASCIIExtract(html, "<a") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"a"}, func(_, _, attrs, inner string) string {
		return w.linkMarkdown(attrs, inner)
	}, maxHTMLScanCharsFullDocGo, 16384)
}

// textMark writes a kind of inline element as text between two Markdown marks.
type textMark struct {
	prefixes []string // the page needs one of these to hold such an element
	tags     []string
	mark     string
	empty    string // written for an element without text
}

var textMarks = []textMark{
	{prefixes: []string{"<del", "<s"}, tags: []string{"del", "s", "strike"}, mark: "~~"},
	{prefixes: []string{"<mark"}, tags: []string{"mark"}, mark: "=="},
	{prefixes: []string{"<strong", "<b"}, tags: []string{"strong", "b"}, mark: "**", empty: " "},
	{prefixes: []string{"<em", "<i"}, tags: []string{"em", "i"}, mark: "*", empty: " "},
}

func (m *textMark) write(html string) string {
	present := false
	for _, prefix := range m.prefixes {
		present = present || indexFoldASCIIExtract(html, prefix) >= 0
	}
	if !present {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, m.tags, func(full, _, _, inner string) string {
		if reBlockInsideInlineFullDocGo.MatchString(inner) {
			return full
		}
		text := cleanInlineHTMLMarkdownProseFullDocGo(inner)
		if text == "" {
			return m.empty
		}
		return m.mark + text + m.mark
	}, maxHTMLScanCharsFullDocGo, 8192)
}

func writeDefinitionTerms(html string) string {
	if indexFoldASCIIExtract(html, "<dt") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"dt"}, func(_, _, _, inner string) string {
		term := replaceHTMLTagsQuoteAwareLinearFullDocGo(inner, func(t scannedTagFullDocGo) string {
			if t.tagNameLower == "span" {
				return ""
			}
			return t.rawTag
		}, 2000, false)
		// The term becomes bold as a whole, so emphasis inside it goes.
		term = reDtStarSpaceFullDocGo.ReplaceAllString(term, "$1 $2")
		term = reDtStarPlainFullDocGo.ReplaceAllString(term, "$1")
		term = cleanHeadingPermalinksFullDocGo(cleanInlineHTMLMarkdownProseFullDocGo(term))
		if term == "" {
			return ""
		}
		term = strings.TrimPrefix(strings.TrimSuffix(term, "**"), "**")
		return "\n\n**" + term + "**\n\n"
	}, maxHTMLScanCharsFullDocGo, 1800)
}

func writeBlockquotes(html string) string {
	if indexFoldASCIIExtract(html, "<blockquote") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinearFullDocGo(html, []string{"blockquote"}, func(_, _, _, inner string) string {
		text := cleanInlineHTMLMarkdownProseFullDocGo(inner)
		if text == "" {
			return ""
		}
		return "\n\n> " + text + "\n\n"
	}, maxHTMLScanCharsFullDocGo, 16384)
}

// leftoverTagText returns the white space for a tag that no earlier step wrote.
func leftoverTagText(tag scannedTagFullDocGo) string {
	switch {
	case !tag.isClosing && tag.tagNameLower == "hr":
		return "\n\n---\n\n"
	case !tag.isClosing && tag.tagNameLower == "br":
		return "\n"
	case tag.isClosing && blockCloseTagsFullDocGo[tag.tagNameLower]:
		return "\n\n"
	case tag.isClosing && spaceCloseTagsFullDocGo[tag.tagNameLower]:
		return " "
	}
	return ""
}

func writeLists(html string) string {
	if indexFoldASCIIExtract(html, "<li") < 0 {
		return html
	}
	var l markdownListWriter
	textStart := 0
	scanHTMLTagsLinearFullDocGo(html, func(tag scannedTagFullDocGo) bool {
		name := tag.tagNameLower
		if name != "ul" && name != "ol" && name != "li" {
			return true
		}
		l.text(html[textStart:tag.index])
		textStart = tag.end
		switch {
		case name == "li" && tag.isClosing:
			l.closeItem()
		case name == "li":
			l.openItem()
		case tag.isClosing:
			l.closeList()
		default:
			l.depth++
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)
	l.text(html[textStart:])
	return strings.Join(l.out, "")
}

// markdownListWriter writes nested lists in one pass over the page.
type markdownListWriter struct {
	out   []string
	depth int
	items []openListItem // innermost last
}

type openListItem struct {
	depth     int
	hasBullet bool // its bullet is written, so more text continues the item
}

func (l *markdownListWriter) openItem() {
	depth := max(l.depth, 1)
	l.closeItemsFrom(depth)
	l.items = append(l.items, openListItem{depth: depth})
}

func (l *markdownListWriter) closeItem() {
	if len(l.items) > 0 {
		l.items = l.items[:len(l.items)-1]
	}
}

func (l *markdownListWriter) closeItemsFrom(depth int) {
	for len(l.items) > 0 && l.items[len(l.items)-1].depth >= depth {
		l.items = l.items[:len(l.items)-1]
	}
}

func (l *markdownListWriter) closeList() {
	l.closeItemsFrom(l.depth)
	if l.depth > 0 {
		l.depth--
	}
	if l.depth == 0 {
		l.out = append(l.out, "\n\n")
	}
}

// text writes the text between two list tags: as it is outside of a list, else as the next part of the open item.
func (l *markdownListWriter) text(html string) {
	if html == "" {
		return
	}
	if len(l.items) == 0 {
		l.out = append(l.out, html)
		return
	}
	item := &l.items[len(l.items)-1]
	isBlock := hasListBlockMarkerQuickFullDocGo(html)
	var text string
	if isBlock {
		text = blockListItemText(html)
	} else {
		text = cleanInlineHTMLMarkdownProseFullDocGo(html)
	}
	if text == "" {
		return
	}
	switch {
	case !item.hasBullet:
		indent := strings.Repeat("  ", min(max(item.depth-1, 0), 3))
		l.out = append(l.out, "\n"+indent+"- "+text)
		item.hasBullet = true
	case isBlock:
		l.out = append(l.out, "\n\n"+text)
	default:
		l.out = append(l.out, " "+text)
	}
}

// blockListItemText drops the tags of an item that holds code, a table or a heading, and keeps its lines.
func blockListItemText(html string) string {
	parts := SplitMarkdownByCodeFences(html)
	for i := 0; i < len(parts); i += 2 { // odd parts are code
		parts[i] = stripHTMLTagsQuoteAwareLinearFullDocGo(parts[i], " ", maxHTMLScanCharsFullDocGo)
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

// finish puts the stashed code back and cleans up the prose around it.
func (w *htmlMarkdownWriter) finish(md string) string {
	md = restoreTasksAndCode(md, w.stash)
	parts := SplitMarkdownByCodeFences(md)
	for i := 0; i < len(parts); i += 2 { // odd parts are code
		parts[i] = w.cleanProse(parts[i])
	}
	md = restoreInlineCode(strings.Join(parts, ""), w.stash)
	if strings.Contains(md, "```") {
		md = replaceMdnLangHeadersLinearFullDocGo(md)
	}
	if strings.Contains(asciiLowerExtractString(md[max(len(md)-800, 0):]), "help improve mdn") {
		md = reHelpImproveMdnFullDocGo.ReplaceAllString(md, "")
	}
	return strings.TrimSpace(collapseExcessBlankLinesGo(md))
}

func restoreTasksAndCode(md string, stash []string) string {
	if strings.Contains(md, "@@EFTASK") {
		md = strings.ReplaceAll(md, "@@EFTASKX@@", "[x]")
		md = strings.ReplaceAll(md, "@@EFTASKO@@", "[ ]")
	}
	md = replaceSentinelPrefixFullDocGo(md, fencePlaceholder, "@@", stash)
	return replaceSentinelPrefixFullDocGo(md, codePlaceholder, "@@", stash)
}

func restoreInlineCode(md string, stash []string) string {
	return replaceSentinelPrefixFullDocGo(md, "`"+inlinePlaceholder, "@@`", stash)
}

func (w *htmlMarkdownWriter) cleanProse(prose string) string {
	prose = decodeMarkdownProseEntitiesPreservingLinksAndLtGo(prose)
	prose = sanitizeAndResolveMarkdownProseLinksLinearGo(prose, w.baseURL)
	if !w.includeImages {
		prose = stripMarkdownImagesLinearFullDocGo(prose)
	}
	var kept []string
	for _, line := range strings.Split(prose, "\n") {
		line = cleanProseLine(line)
		if line != "" && len(line) <= 220 && reBoilerplateLineFullDocGo.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	return collapseExcessBlankLinesGo(strings.Join(kept, "\n"))
}

// cleanProseLine collapses the white space of a line but keeps the indent of a nested list item.
func cleanProseLine(line string) string {
	if len(line) >= 5 {
		if t := strings.TrimLeft(line, " \t"); strings.HasPrefix(t, "-") && strings.IndexByte(t, '[') >= 0 {
			line = reTaskLineNormFullDocGo.ReplaceAllString(line, "$1[x]")
		}
	}
	if len(line) >= 4 && line[0] == ' ' && line[1] == ' ' {
		if m := reListIndentLineFullDocGo.FindStringSubmatch(line); len(m) >= 3 {
			return m[1] + collapseLineSpace(m[2])
		}
	}
	line = collapseLineSpace(line)
	if strings.Contains(line, "¶") {
		line = reTrailPilcrowLinkFullDocGo.ReplaceAllString(line, "")
		line = reTrailPilcrowRawFullDocGo.ReplaceAllString(line, "")
	}
	return line
}

func collapseLineSpace(line string) string {
	return collapseTagBoundaryPunctuationFullDocGo(collapseHorizontalSpaceRunFullDocGo(strings.TrimSpace(line)))
}
