package extract

import (
	"strconv"
	"strings"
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
	md := replaceHTMLOpenTagsLinear(html, []string{"wbr"}, func(scannedTag) string { return "" }, maxHTMLScanChars)
	md = separateAdjacentElements(md)
	md = dropEmptyCodeFrameCaptions(md)
	md = w.writePreBlocks(md)
	md = w.writeFigures(md)
	md = w.writeTables(md)
	md = w.writeInlineCode(md)
	md = separateAdjacentInlineLabels(md)
	md = w.writeLinkedHeadings(md)
	md = writeHeadings(md)
	md = writeDetails(md)
	md = writeSummaries(md)
	md = writeSelects(md)
	md = w.writeInlineLinks(md)
	md = plainDefinitionTerms(md)
	for _, mark := range textMarks {
		md = mark.write(md)
	}
	md = writeDefinitionTerms(md)
	md = writeBlockquotes(md)
	md = w.writeImages(md)
	md = writeLists(md)
	md = w.writeBlockLinks(md)
	return replaceHTMLTagsQuoteAwareLinear(md, leftoverTagText, maxHTMLScanChars, true)
}

// separateAdjacentElements puts a space between links and code spans that touch, so that their texts do not run
// together.
func separateAdjacentElements(html string) string {
	if indexFoldASCIIExtract(html, "<a") >= 0 {
		if indexFoldASCIIExtract(html, "</a><a") >= 0 {
			html = insertSpaceBetweenAdjacentCloseOpenTag(html, "</a>", "<a")
		}
		html = insertSpaceBeforeAnchorLinear(html)
	}
	if indexFoldASCIIExtract(html, "</code><code") >= 0 {
		html = insertSpaceBetweenAdjacentCloseOpenTag(html, "</code>", "<code")
	}
	return html
}

// separateAdjacentInlineLabels runs after <pre> and <code> are stashed so syntax-highlighted token spans inside code
// blocks are untouched while touching prose labels/sub-labels (e.g. <strong>Title</strong><span>sub</span>) gain a space.
func separateAdjacentInlineLabels(html string) string {
	for _, pair := range [][2]string{
		{"</strong>", "<span"},
		{"</b>", "<span"},
		{"</strong>", "<small"},
		{"</b>", "<small"},
		{"</strong>", "<em"},
		{"</b>", "<em"},
		{"</a>", "<span"},
		{"</a>", "<small"},
		{"</a>", "<strong"},
		{"</a>", "<b"},
		{"</span>", "<strong"},
		{"</span>", "<b"},
		{"</span>", "<small"},
		{"</button>", "<a"},
		{"</button>", "<button"},
		{"</button>", "<span"},
	} {
		if indexFoldASCIIExtract(html, pair[0]+pair[1]) >= 0 {
			html = insertSpaceBetweenAdjacentCloseOpenTag(html, pair[0], pair[1])
		}
	}
	return html
}

// dropEmptyCodeFrameCaptions removes the <figcaption class="header"> that Expressive Code puts above a code block when
// it holds only a title for screen readers.
func dropEmptyCodeFrameCaptions(html string) string {
	if indexFoldASCIIExtract(html, "<figcaption") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"figcaption"}, func(full, _, attrs, inner string) string {
		if !hasClassToken(attrs, "header") || len(inner) > 600 {
			return full
		}
		lower := asciiLowerExtractString(inner)
		if !strings.Contains(lower, "title") || !strings.Contains(lower, "sr-only") {
			return full
		}
		visible := replacePairedHTMLElementsLinear(inner, []string{"span"}, func(span, _, spanAttrs, _ string) string {
			if hasClassToken(spanAttrs, "sr-only") {
				return ""
			}
			return span
		}, 600, 600)
		if cleanInlineHTML(visible) == "" {
			return ""
		}
		return full
	}, maxHTMLScanChars, 600)
}

func (w *htmlMarkdownWriter) writePreBlocks(html string) string {
	if indexFoldASCIIExtract(html, "<pre") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"pre"}, func(_, _, attrs, inner string) string {
		if indexFoldASCIIExtract(inner, "<button") >= 0 {
			inner = stripHTMLTagsLinear(inner, []string{"button"}, "", maxHTMLScanChars)
		}
		codeAttrs, code := unwrapCodeElement(inner)
		lang := inferCodeFenceLang(attrs, codeAttrs)
		if strings.Contains(code, "ec-line") {
			code = breakExpressiveCodeLines(code)
		}
		text := DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinear(code, "", maxHTMLScanChars))
		return w.stashFence(MakeSafeCodeFence(strings.TrimSpace(text), lang, false))
	}, maxHTMLScanChars, maxHTMLScanChars)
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
	replacePairedHTMLElementsLinear(trimmed, []string{"code"}, func(full, _, codeAttrs, inner string) string {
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
	return replaceHTMLOpenTagsLinear(code, []string{"div"}, func(t scannedTag) string {
		if hasClassToken(t.attrs, "ec-line") {
			return "\n"
		}
		return t.rawTag
	}, maxHTMLScanChars)
}

func (w *htmlMarkdownWriter) writeFigures(html string) string {
	if indexFoldASCIIExtract(html, "<figure") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"figure"}, func(full, _, _, inner string) string {
		if md, ok := w.figureMarkdown(inner); ok {
			return md
		}
		return full
	}, maxHTMLScanChars, 8000)
}

// figureMarkdown writes a <figure> that is an image with an optional caption; ok is false for any other figure.
func (w *htmlMarkdownWriter) figureMarkdown(inner string) (md string, ok bool) {
	if strings.Contains(asciiLowerExtractString(inner), "<figure") {
		return "", false
	}
	content := asciiLowerExtractString(stripHTMLTagsLinear(inner, []string{"figcaption"}, "", 8000))
	if strings.Contains(content, "<pre") || strings.Contains(content, "<table") || strings.Contains(content, "<p") {
		return "", false
	}
	var attrs map[string]string
	scanHTMLTagsLinear(inner, func(t scannedTag) bool {
		if !t.isClosing && t.tagNameLower == "img" {
			attrs = parseTagAttrs(t.attrs)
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
	replacePairedHTMLElementsLinear(inner, []string{"figcaption"}, func(_, _, _, text string) string {
		if caption == "" {
			caption = cleanInlineHTMLMarkdownProse(text)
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
	if isLazyPlaceholderImageURL(src) {
		src = ""
	}
	src = firstNonEmptyString(
		src,
		attrs["data-src"],
		ExtractLargestURLFromSrcset(firstNonEmptyString(attrs["srcset"], attrs["data-srcset"])),
		attrs["src"],
	)
	imageURL := resolveHTTPSHref(src, w.baseURL, false)
	if imageURL == "" || isDecorativeOrTinyImage(attrs, imageURL) {
		return "", ""
	}
	alt = sanitizeMarkdownImageAlt(cleanInlineHTML(attrs["alt"]))
	return "![" + alt + "](" + imageURL + ")", alt
}

func (w *htmlMarkdownWriter) writeImages(html string) string {
	if !w.includeImages || indexFoldASCIIExtract(html, "<img") < 0 {
		return html
	}
	return replaceHTMLOpenTagsLinear(html, []string{"img"}, func(tag scannedTag) string {
		if hasInlineEventHandlerAttr(tag.attrs) {
			return ""
		}
		image, _ := w.imageMarkdown(parseTagAttrs(tag.attrs))
		if image == "" {
			return ""
		}
		return "\n\n" + image + "\n\n"
	}, maxHTMLScanChars)
}

func (w *htmlMarkdownWriter) writeTables(html string) string {
	if indexFoldASCIIExtract(html, "<table") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"table"}, func(full, _, _, inner string) string {
		if strings.Contains(asciiLowerExtractString(inner), "<table") {
			return full
		}
		return markdownTable(w.tableRows(inner))
	}, maxHTMLScanChars, maxHTMLScanChars)
}

func (w *htmlMarkdownWriter) tableRows(table string) [][]string {
	var rows [][]string
	replacePairedHTMLElementsLinear(table, []string{"tr"}, func(_, _, _, row string) string {
		var cells []string
		hasText := false
		replacePairedHTMLElementsLinear(row, []string{"th", "td"}, func(_, _, _, cell string) string {
			md := w.tableCellMarkdown(cell)
			cells = append(cells, md)
			hasText = hasText || md != ""
			return ""
		}, 65536, 16384)
		if hasText {
			rows = append(rows, cells)
		}
		return ""
	}, maxHTMLScanChars, 65536)
	return rows
}

// markdownTable writes rows as a GFM table with the first row as its header, without the columns that no row uses.
func markdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	cols := usedSpreadsheetColumns(rows)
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
	cell = insertSpaceBetweenAdjacentCloseOpenTag(cell, "</a>", "<a")
	cell = replaceHTMLOpenTagsLinear(cell, []string{"br"}, func(scannedTag) string {
		return " / "
	}, maxCell)
	cell = replacePairedHTMLElementsLinear(cell, []string{"code"}, w.codeSpan, maxCell, maxElement)
	cell = replacePairedHTMLElementsLinear(cell, []string{"a"}, func(_, _, attrs, inner string) string {
		return orSpace(w.linkMarkdown(attrs, inner))
	}, maxCell, maxElement)
	emphasis := func(mark string) func(_, _, _, inner string) string {
		return func(_, _, _, inner string) string {
			return wrapInlineMarkdownMark(inner, cleanInlineHTMLMarkdownProse(inner), mark, " ")
		}
	}
	cell = replacePairedHTMLElementsLinear(cell, []string{"strong", "b"}, emphasis("**"), maxCell, maxElement)
	cell = replacePairedHTMLElementsLinear(cell, []string{"em", "i"}, emphasis("*"), maxCell, maxElement)
	return strings.ReplaceAll(cleanInlineHTMLMarkdownProse(cell), "|", `\|`)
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
	return replacePairedHTMLElementsLinear(html, []string{"code", "kbd"}, w.codeSpan, maxHTMLScanChars, maxHTMLScanChars)
}

func (w *htmlMarkdownWriter) codeSpan(_, _, _, inner string) string {
	return w.stashInline(formatInlineCodeSpan(cleanInlineHTML(inner)))
}

// writeLinkedHeadings writes `<a href="..."><h2>Title</h2></a>` as a heading with a link in it.
func (w *htmlMarkdownWriter) writeLinkedHeadings(html string) string {
	if indexFoldASCIIExtract(html, "<a") < 0 || indexFoldASCIIExtract(html, "<h") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"a"}, func(full, _, attrs, inner string) string {
		level, heading := soleHeading(strings.TrimSpace(inner))
		if level == 0 {
			return full
		}
		marker := "\n\n" + strings.Repeat("#", level) + " "
		href := w.linkTarget(attrs)
		if href == "" {
			text := cleanHeadingPermalinks(cleanInlineHTMLMarkdownProse(heading))
			if text == "" {
				return ""
			}
			return marker + text + "\n\n"
		}
		text := cleanHeadingPermalinks(cleanInlineHTML(heading))
		if text == "" {
			return ""
		}
		return marker + "[" + escapeMarkdownLinkLabel(text) + "](" + href + ")\n\n"
	}, maxHTMLScanChars, 8192)
}

// soleHeading returns the level and content of the heading that html consists of, or level 0.
func soleHeading(html string) (level int, inner string) {
	if len(html) < 7 || html[0] != '<' || (html[1] != 'h' && html[1] != 'H') || html[2] < '1' || html[2] > '6' {
		return 0, ""
	}
	replacePairedHTMLElementsLinear(html, headingTags, func(full, tag, _, text string) string {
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
	return replacePairedHTMLElementsLinear(html, headingTags, func(_, tag, _, inner string) string {
		text := cleanHeadingPermalinks(cleanInlineHTMLMarkdownProse(inner))
		if text == "" {
			return ""
		}
		return "\n\n" + strings.Repeat("#", int(tag[1]-'0')) + " " + text + "\n\n"
	}, maxHTMLScanChars, 8192)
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
			parsed := parseTagAttrs(attrs)
			_, isOpen := parsed["open"]

			label := ""
			bodyInner := inner
			if indexFoldASCIIExtract(inner, "<summary") >= 0 {
				took := false
				bodyInner = replacePairedHTMLElementsLinear(inner, []string{"summary"}, func(full, _, _, sumInner string) string {
					if took {
						return full
					}
					took = true
					text := reSummarySeeAll.ReplaceAllString(cleanInlineHTMLMarkdownProse(sumInner), "")
					label = cleanHeadingPermalinks(text)
					return ""
				}, maxHTMLScanChars, 4096)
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

var detailsTagFirstByteMask = buildTagFirstByteMask("d")

// replaceInnermostDetailsExtract replaces every innermost <details>...</details> block (containing no nested
// <details> open tag) in a single O(N) linear scan using the shared quote- and dead-state-aware HTML tag scanner.
func replaceInnermostDetailsExtract(html string, fn func(attrs, inner string) string) (string, bool) {
	var out strings.Builder
	emit := 0
	openStart, openEnd := -1, -1
	var openAttrs string
	changed := false

	scanHTMLTagsFilteredSkippingRawText(html, &detailsTagFirstByteMask, func(t scannedTag) bool {
		if t.tagNameLower != "details" {
			return true
		}
		if !t.isClosing {
			// If we already had an unclosed outer <details>, defer it to the next pass and track this inner one.
			openStart = t.index
			openEnd = t.end
			openAttrs = strings.TrimSpace(t.attrs)
			return true
		}
		if openStart >= 0 {
			if !changed {
				out.Grow(len(html))
			}
			out.WriteString(html[emit:openStart])
			out.WriteString(fn(openAttrs, html[openEnd:t.index]))
			emit = t.end
			openStart, openEnd = -1, -1
			openAttrs = ""
			changed = true
		}
		return true
	}, maxHTMLScanChars, true)
	if !changed {
		return html, false
	}
	out.WriteString(html[emit:])
	return out.String(), true
}

func writeSummaries(html string) string {
	if indexFoldASCIIExtract(html, "<summary") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"summary"}, func(_, _, _, inner string) string {
		text := reSummarySeeAll.ReplaceAllString(cleanInlineHTMLMarkdownProse(inner), "")
		text = cleanHeadingPermalinks(text)
		if text == "" {
			return ""
		}
		if strings.HasPrefix(text, "#") {
			return "\n\n" + text + "\n\n"
		}
		return "\n\n**" + text + "**\n\n"
	}, maxHTMLScanChars, 4096)
}

// writeSelects replaces <select> controls with their currently selected <option> label(s) (or the first non-empty
// option for a single-select with no explicit `selected` attribute), preventing unselected option lists from
// concatenating into prose.
func writeSelects(html string) string {
	if indexFoldASCIIExtract(html, "<select") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"select"}, func(_, _, attrs, inner string) string {
		selAttrs := parseTagAttrs(attrs)
		_, isMultiple := selAttrs["multiple"]
		var firstLabel string
		var selected []string
		replacePairedHTMLElementsLinear(inner, []string{"option"}, func(_, _, optAttrs, optInner string) string {
			parsed := parseTagAttrs(optAttrs)
			label := cleanInlineHTML(optInner)
			if label == "" {
				label = strings.TrimSpace(firstNonEmptyString(parsed["label"], parsed["value"]))
			}
			if label == "" {
				return ""
			}
			if firstLabel == "" {
				firstLabel = label
			}
			if _, ok := parsed["selected"]; ok {
				selected = append(selected, label)
			}
			return ""
		}, maxHTMLScanChars, 2048)
		if isMultiple {
			if len(selected) == 0 {
				return " "
			}
			return " " + strings.Join(selected, ", ") + " "
		}
		if len(selected) > 0 {
			return " " + selected[0] + " "
		}
		if firstLabel != "" {
			return " " + firstLabel + " "
		}
		return " "
	}, maxHTMLScanChars, 16384)
}

func (w *htmlMarkdownWriter) linkTarget(attrs string) string {
	return resolveHTTPSHref(parseTagAttrs(attrs)["href"], w.baseURL, true)
}

func (w *htmlMarkdownWriter) linkMarkdown(attrs, inner string) string {
	return formatAnchorMarkdownWithBadgeImages(inner, w.baseURL, w.linkTarget(attrs), w.includeImages)
}

// writeInlineLinks writes the links around text. A link around a list, table or other block stays until writeBlockLinks,
// when its content is Markdown.
func (w *htmlMarkdownWriter) writeInlineLinks(html string) string {
	if indexFoldASCIIExtract(html, "<a") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"a"}, func(full, _, attrs, inner string) string {
		if reBlockInsideInline.MatchString(inner) {
			return full
		}
		return orSpace(w.linkMarkdown(attrs, inner))
	}, maxHTMLScanChars, 16384)
}

func (w *htmlMarkdownWriter) writeBlockLinks(html string) string {
	if indexFoldASCIIExtract(html, "<a") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"a"}, func(_, _, attrs, inner string) string {
		return w.linkMarkdown(attrs, inner)
	}, maxHTMLScanChars, 16384)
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
	return replacePairedHTMLElementsLinear(html, m.tags, func(full, _, _, inner string) string {
		if reBlockInsideInline.MatchString(inner) {
			return full
		}
		text := cleanInlineHTMLMarkdownProse(inner)
		return wrapInlineMarkdownMark(inner, text, m.mark, m.empty)
	}, maxHTMLScanChars, 8192)
}

// wrapInlineMarkdownMark wraps cleaned inline emphasis text with mark while moving any leading or trailing HTML
// whitespace (spaces, tabs, newlines, NBSP entities/runes) outside the closing/opening markers so CommonMark emphasis
// stays valid and adjacent words do not merge (e.g. "<strong>Heading. </strong>Text" -> "**Heading.** Text").
func wrapInlineMarkdownMark(rawInner, cleaned, mark, empty string) string {
	if cleaned == "" {
		return empty
	}
	lead := ""
	if hasLeadingHTMLInlineSpace(rawInner) {
		lead = " "
	}
	trail := ""
	if hasTrailingHTMLInlineSpace(rawInner) {
		trail = " "
	}
	return lead + mark + cleaned + mark + trail
}

func hasLeadingHTMLInlineSpace(s string) bool {
	if s == "" {
		return false
	}
	switch s[0] {
	case ' ', '\t', '\n', '\r':
		return true
	}
	if strings.HasPrefix(s, "\u00a0") {
		return true
	}
	if len(s) >= 6 && s[0] == '&' {
		low := asciiLowerExtractString(s[:min(len(s), 6)])
		return low == "&nbsp;" || low == "&#160;" || low == "&#xa0;"
	}
	return false
}

func hasTrailingHTMLInlineSpace(s string) bool {
	if s == "" {
		return false
	}
	switch s[len(s)-1] {
	case ' ', '\t', '\n', '\r':
		return true
	}
	if strings.HasSuffix(s, "\u00a0") {
		return true
	}
	if len(s) >= 6 && s[len(s)-1] == ';' {
		low := asciiLowerExtractString(s[len(s)-6:])
		return low == "&nbsp;" || low == "&#160;" || low == "&#xa0;"
	}
	return false
}

// plainDefinitionTerms removes the emphasis tags inside each <dt>. A term is written bold as a whole, and taking the
// tags out before textMarks turns them into stars means that every '*' left in a term is one the page's text holds.
func plainDefinitionTerms(html string) string {
	if indexFoldASCIIExtract(html, "<dt") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"dt"}, func(full, _, attrs, inner string) string {
		if inner == "" || strings.IndexByte(inner, '<') < 0 {
			return full
		}
		plain := replaceHTMLTagsQuoteAwareLinear(inner, func(t scannedTag) string {
			switch t.tagNameLower {
			case "em", "i", "b", "strong":
				return ""
			}
			return t.rawTag
		}, 2000, false)
		return "<dt" + attrs + ">" + plain + "</dt>"
	}, maxHTMLScanChars, 1800)
}

func writeDefinitionTerms(html string) string {
	if indexFoldASCIIExtract(html, "<dt") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"dt"}, func(_, _, _, inner string) string {
		term := replaceHTMLTagsQuoteAwareLinear(inner, func(t scannedTag) string {
			if t.tagNameLower == "span" {
				return ""
			}
			return t.rawTag
		}, 2000, false)
		term = cleanHeadingPermalinks(cleanInlineHTMLMarkdownProse(term))
		if term == "" {
			return ""
		}
		// plainDefinitionTerms left no emphasis marks, so a star here is text: it is escaped, never removed.
		return "\n\n**" + escapeUnescapedStarsForBoldTerm(term) + "**\n\n"
	}, maxHTMLScanChars, 1800)
}

func writeBlockquotes(html string) string {
	if indexFoldASCIIExtract(html, "<blockquote") < 0 {
		return html
	}
	return replacePairedHTMLElementsLinear(html, []string{"blockquote"}, func(_, _, _, inner string) string {
		text := cleanInlineHTMLMarkdownProse(inner)
		if text == "" {
			return ""
		}
		return "\n\n> " + text + "\n\n"
	}, maxHTMLScanChars, 16384)
}

// leftoverTagText returns the white space for a tag that no earlier step wrote.
func leftoverTagText(tag scannedTag) string {
	switch {
	case !tag.isClosing && tag.tagNameLower == "hr":
		return "\n\n---\n\n"
	case !tag.isClosing && tag.tagNameLower == "br":
		return "\n"
	case tag.isClosing && blockCloseTags[tag.tagNameLower]:
		return "\n\n"
	case tag.isClosing && spaceCloseTags[tag.tagNameLower]:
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
	scanHTMLTagsLinear(html, func(tag scannedTag) bool {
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
	}, maxHTMLScanChars, false)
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
	isBlock := hasListBlockMarkerQuick(html)
	var text string
	if isBlock {
		text = blockListItemText(html)
	} else {
		text = cleanInlineHTMLMarkdownProse(html)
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
		parts[i] = stripHTMLTagsQuoteAwareLinear(parts[i], " ", maxHTMLScanChars)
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
		md = replaceMdnLangHeadersLinear(md)
	}
	tailStart := max(len(md)-2600, 0)
	if strings.Contains(asciiLowerExtractString(md[tailStart:]), "help improve mdn") {
		if loc := reHelpImproveMdn.FindStringIndex(md[tailStart:]); loc != nil {
			md = md[:tailStart+loc[0]]
		}
	}
	return strings.TrimSpace(collapseExcessBlankLines(md))
}

func restoreTasksAndCode(md string, stash []string) string {
	if strings.Contains(md, "@@EFTASK") {
		md = strings.ReplaceAll(md, "@@EFTASKX@@", "[x]")
		md = strings.ReplaceAll(md, "@@EFTASKO@@", "[ ]")
	}
	md = replaceSentinelPrefix(md, fencePlaceholder, "@@", stash)
	return replaceSentinelPrefix(md, codePlaceholder, "@@", stash)
}

func restoreInlineCode(md string, stash []string) string {
	return replaceSentinelPrefix(md, "`"+inlinePlaceholder, "@@`", stash)
}

func (w *htmlMarkdownWriter) cleanProse(prose string) string {
	prose = decodeMarkdownProseEntitiesPreservingLinksAndLt(prose)
	prose = sanitizeAndResolveMarkdownProseLinksLinear(prose, w.baseURL)
	if !w.includeImages {
		prose = stripMarkdownImagesLinear(prose)
	}
	var kept []string
	for _, line := range strings.Split(prose, "\n") {
		line = cleanProseLine(line)
		if line != "" && len(line) <= 220 && reBoilerplateLine.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	return collapseExcessBlankLines(strings.Join(kept, "\n"))
}

// cleanProseLine collapses the white space of a line but keeps the indent of a nested list item.
func cleanProseLine(line string) string {
	if len(line) >= 5 {
		if t := strings.TrimLeft(line, " \t"); strings.HasPrefix(t, "-") && strings.IndexByte(t, '[') >= 0 {
			line = reTaskLineNorm.ReplaceAllString(line, "$1[x]")
		}
	}
	if len(line) >= 4 && line[0] == ' ' && line[1] == ' ' {
		if m := reListIndentLine.FindStringSubmatch(line); len(m) >= 3 {
			return m[1] + collapseLineSpace(m[2])
		}
	}
	line = collapseLineSpace(line)
	if strings.Contains(line, "¶") {
		line = reTrailPilcrowLink.ReplaceAllString(line, "")
		line = reTrailPilcrowRaw.ReplaceAllString(line, "")
	}
	return line
}

func collapseLineSpace(line string) string {
	return collapseTagBoundaryPunctuation(collapseHorizontalSpaceRun(strings.TrimSpace(line)))
}
