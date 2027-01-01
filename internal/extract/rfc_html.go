package extract

import (
	"strconv"
	"strings"
)

// extractXML2RFCMarkdownGo reads an RFC in the HTML that xml2rfc writes, in one pass over its tags. The generic reader
// would lose the definition lists, the numbering and the section links of these documents.
func extractXML2RFCMarkdown(rawHTML, baseURL, docTitle string) (title, md string, links []string, ok bool) {
	if !hasElementID(rawHTML, "rfcnum") || !hasElementIDPrefix(rawHTML, "section-") {
		return "", "", nil, false
	}
	title = SanitizeScrapedMeta(docTitle)
	if title == "" {
		title = rfcDocumentTitle(rawHTML)
	}

	body, inWrapper := rfcBody(rawHTML)
	r := &rfcReader{html: body, baseURL: baseURL, inWrapper: inWrapper, seenLinks: make(map[string]bool)}
	r.out.Grow(len(body) / 2)
	// Comments are scanned as one tag each, so that markup inside a comment is not read as the document's.
	scanHTMLTagsLinear(body, r.onTag, maxHTMLScanChars, true)
	if !r.stopped && r.pos < len(body) && !inWrapper {
		r.onTextBefore(len(body))
	}

	if title == "" {
		title = joinNonEmpty(" - ", strings.TrimSpace(r.number.String()), strings.TrimSpace(r.title.String()))
	}
	md = strings.TrimSpace(collapseExcessBlankLines(r.out.String()))
	if len(md) < 80 {
		return "", "", nil, false
	}
	if title != "" && !strings.HasPrefix(md, "# ") {
		md = "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + md
	}
	return title, md, r.links, true
}

func hasElementID(html, id string) bool {
	return strings.Contains(html, `id="`+id+`"`) || strings.Contains(html, `id='`+id+`'`)
}

func hasElementIDPrefix(html, prefix string) bool {
	return strings.Contains(html, `id="`+prefix) || strings.Contains(html, `id='`+prefix)
}

func rfcDocumentTitle(html string) string {
	open := indexFoldASCIIExtract(html, "<title")
	if open < 0 {
		return ""
	}
	html = html[open:]
	gt := strings.IndexByte(html, '>')
	if gt < 0 {
		return ""
	}
	html = html[gt+1:]
	end := indexFoldASCIIExtract(html, "</title")
	if end < 0 || end >= 1024 {
		return ""
	}
	return SanitizeScrapedMeta(DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinear(html[:end], " ", 1024)))
}

// rfcBody returns the page from the start of the document on. inWrapper reports that the document is one
// <div class="xml2rfc">, so that it ends where this element ends.
func rfcBody(html string) (body string, inWrapper bool) {
	start := indexOfEither(html, `<div class="xml2rfc">`, `<div class='xml2rfc'>`)
	inWrapper = start >= 0
	if !inWrapper {
		start = indexOfEither(html, `<h1 id="rfcnum"`, `<h1 id='rfcnum'`)
		metadata := indexOfEither(html, `<div id="internal-metadata"`, `<div id='internal-metadata'`)
		if metadata >= 0 && (start < 0 || metadata < start) {
			start = metadata
		}
	}
	return truncateUTF8Safe(html[max(start, 0):], maxHTMLScanChars), inWrapper
}

func indexOfEither(s, first, second string) int {
	if i := strings.Index(s, first); i >= 0 {
		return i
	}
	return strings.Index(s, second)
}

// rfcReader writes the Markdown of an RFC while its tags go by. Text goes to the innermost open element that needs its
// whole text at the end (see target), else to out.
type rfcReader struct {
	html      string
	baseURL   string
	inWrapper bool
	stopped   bool
	pos       int // behind the last tag
	divDepth  int

	out       strings.Builder
	needSpace bool // white space came by that is written only when more text follows

	number, title strings.Builder // the headings with the RFC number and the document title
	links         []string
	seenLinks     map[string]bool

	skipTag   string // the text inside this element is not part of the document
	skipDepth int

	inPre, inCode, inLink, inTerm bool
	pre, code, link, term         strings.Builder
	linkURL                       string

	headingLevel int // 0 outside of a heading
	headingID    string
	heading      strings.Builder

	inTable, inCell bool
	cell            strings.Builder
	row             []string
	rows            [][]string

	lists           []rfcList // innermost last
	atListItemStart bool      // the next <p> continues the line of the bullet
	inBlockquote    bool
}

type rfcList struct {
	isOrdered bool
	number    int // of the last item
}

// onTag returns false at the end of the document.
func (r *rfcReader) onTag(tag scannedTag) bool {
	if tag.index > r.pos && !r.onTextBefore(tag.index) {
		r.stopped = true
		return false
	}
	r.pos = tag.end
	if tag.isDeclaration {
		return true
	}

	name := tag.tagNameLower
	opens := !tag.isClosing && !fullDocVoidHTMLTags[name] && !tag.isSelfClosing
	if r.inWrapper && name == "div" && !r.inPre {
		if opens {
			r.divDepth++
		} else if tag.isClosing {
			r.divDepth--
			if r.divDepth <= 0 {
				r.stopped = true
				return false
			}
		}
	}
	switch {
	case tag.isClosing && (name == "body" || name == "html") && r.skipDepth == 0 && !r.inPre:
		// Inside <pre> or a skipped element (an SVG, say) such a tag is content, not the end of the page.
		r.stopped = true
		return false
	case r.skipDepth > 0:
		r.skip(name, opens, tag.isClosing)
	case r.inPre:
		r.onTagInPre(name, tag.isClosing)
	case opens && isRFCPageChrome(name, tag.attrs):
		r.skipTag, r.skipDepth = name, 1
	default:
		r.onElement(name, tag.attrs, opens, tag.isClosing)
	}
	return true
}

func (r *rfcReader) skip(name string, opens, closes bool) {
	if name != r.skipTag {
		return
	}
	if closes {
		r.skipDepth--
	} else if opens {
		r.skipDepth++
	}
}

// isRFCPageChrome reports whether an element holds no text of the document: scripts, navigation, the running header and
// footer ("ears"), and the links of a paragraph to itself.
func isRFCPageChrome(name, attrs string) bool {
	switch name {
	case "script", "style", "noscript", "svg", "nav", "button", "iframe", "head":
		return true
	case "div":
		// The table of contents is a <nav> under a heading of its own, which would be left with nothing under it.
		id, ok := getAttrValueLinearDeclHTML(attrs, "id")
		return ok && strings.EqualFold(strings.TrimSpace(id), "toc")
	case "table":
		return indexFoldASCIIExtract(attrs, "ears") >= 0 && hasClassToken(attrs, "ears")
	case "a":
		return (indexFoldASCIIExtract(attrs, "pilcrow") >= 0 || indexFoldASCIIExtract(attrs, "toplink") >= 0) &&
			(hasClassToken(attrs, "pilcrow") || hasClassToken(attrs, "toplink"))
	}
	return false
}

func (r *rfcReader) onTagInPre(name string, closes bool) {
	if closes && name == "pre" {
		if text := strings.TrimSpace(DecodeHTMLEntities(r.pre.String())); text != "" {
			r.out.WriteString(MakeSafeCodeFence(text, "", false))
			r.out.WriteString("\n\n")
		}
		r.pre.Reset()
		r.inPre = false
		r.needSpace = false
	} else if !closes && name == "br" {
		r.pre.WriteByte('\n')
	}
}

func (r *rfcReader) onElement(name, attrs string, opens, closes bool) {
	switch name {
	case "pre":
		if opens {
			if !r.atListItemStart {
				r.breakLine(2)
			}
			r.inPre = true
			r.pre.Reset()
		}
	case "code", "kbd":
		r.onCode(opens, closes)
	case "a":
		r.onLink(attrs, opens, closes)
	case "h1", "h2", "h3", "h4", "h5", "h6":
		r.onHeading(int(name[1]-'0'), attrs, opens, closes)
	case "table", "tr", "th", "td":
		r.onTablePart(name, opens, closes)
	case "br":
		if r.inCell || r.headingLevel > 0 || r.inTerm || r.inLink {
			r.needSpace = true
		} else {
			r.breakLine(1)
		}
	case "blockquote":
		r.onBlockquote(opens, closes)
	default:
		if !r.inTable {
			r.onBlock(name, opens, closes)
		}
	}
}

func (r *rfcReader) onCode(opens, closes bool) {
	if opens && !r.inCode {
		r.writePendingSpace(r.target())
		r.inCode = true
		r.code.Reset()
	} else if closes && r.inCode {
		span := formatInlineCodeSpan(DecodeHTMLEntities(r.code.String()))
		r.inCode = false
		r.code.Reset()
		if span != "" {
			dst := r.target()
			r.writePendingSpace(dst)
			dst.WriteString(span)
		}
	}
}

func (r *rfcReader) onLink(attrs string, opens, closes bool) {
	if opens && !r.inLink {
		r.writePendingSpace(r.target())
		r.inLink = true
		r.link.Reset()
		r.linkURL = r.resolveLink(attrs)
	} else if closes && r.inLink {
		r.closeLink()
	}
}

// resolveLink returns the address of a link to another document and adds it to links; "" for a link inside the RFC.
func (r *rfcReader) resolveLink(attrs string) string {
	if indexFoldASCIIExtract(attrs, "href") < 0 {
		return ""
	}
	href, _ := getAttrValueLinearDeclHTML(attrs, "href")
	href = strings.TrimSpace(href)
	if href == "" || href[0] == '#' {
		return ""
	}
	resolved := resolveHTTPSHref(href, r.baseURL, true)
	if resolved != "" && len(r.links) < maxPageLinks && !r.seenLinks[resolved] {
		r.seenLinks[resolved] = true
		r.links = append(r.links, resolved)
	}
	return resolved
}

func (r *rfcReader) closeLink() {
	text := r.link.String()
	spaceFollows := r.needSpace || strings.HasSuffix(text, " ")
	text = strings.TrimSpace(text)
	r.inLink = false
	r.link.Reset()
	r.needSpace = false
	if text != "" {
		dst := r.target()
		if r.linkURL != "" && r.headingLevel == 0 {
			dst.WriteByte('[')
			dst.WriteString(escapeMarkdownLinkLabel(text))
			dst.WriteString("](")
			dst.WriteString(r.linkURL)
			dst.WriteByte(')')
		} else {
			dst.WriteString(text)
		}
	}
	r.needSpace = spaceFollows
}

func (r *rfcReader) onHeading(level int, attrs string, opens, closes bool) {
	if opens && r.headingLevel == 0 {
		r.headingLevel = level
		r.headingID = ""
		r.heading.Reset()
		if level == 1 && indexFoldASCIIExtract(attrs, "id") >= 0 {
			r.headingID = strings.TrimSpace(parseTagAttrs(attrs)["id"])
			switch r.headingID {
			case "rfcnum":
				r.number.Reset()
			case "title":
				r.title.Reset()
			}
		}
	} else if closes && r.headingLevel > 0 {
		level = r.headingLevel
		r.headingLevel = 0
		if r.headingID == "rfcnum" || r.headingID == "title" {
			return
		}
		text := cleanHeadingPermalinks(strings.TrimSpace(r.heading.String()))
		r.heading.Reset()
		if text != "" {
			r.breakLine(2)
			r.out.WriteString(strings.Repeat("#", level))
			r.out.WriteByte(' ')
			r.out.WriteString(escapeDeclMarkdownBrackets(text))
			r.out.WriteString("\n\n")
			r.needSpace = false
		}
	}
}

func (r *rfcReader) onTablePart(name string, opens, closes bool) {
	if name == "table" {
		if opens && !r.inTable {
			r.inTable = true
			r.rows, r.row = nil, nil
		} else if closes && r.inTable {
			r.inTable, r.inCell = false, false
			r.cell.Reset()
			r.writeTable()
			r.rows, r.row = nil, nil
			r.needSpace = false
		}
		return
	}
	if !r.inTable {
		return
	}
	switch {
	case name == "tr" && opens:
		r.row = nil
	case name == "tr" && closes:
		if joinNonEmpty("", r.row...) != "" {
			r.rows = append(r.rows, r.row)
		}
		r.row = nil
	case name != "tr" && opens:
		r.inCell = true
		r.cell.Reset()
		r.needSpace = false
	case name != "tr" && closes && r.inCell:
		r.row = append(r.row, strings.ReplaceAll(strings.TrimSpace(r.cell.String()), "|", `\|`))
		r.cell.Reset()
		r.inCell = false
		r.needSpace = false
	}
}

func (r *rfcReader) writeTable() {
	cols := 0
	for _, row := range r.rows {
		cols = max(cols, len(row))
	}
	if cols == 0 {
		return
	}
	r.breakLine(2)
	for i, row := range r.rows {
		cells := make([]string, cols)
		copy(cells, row)
		r.out.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		if i == 0 {
			r.out.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
		}
	}
	r.out.WriteByte('\n')
}

func (r *rfcReader) onBlockquote(opens, closes bool) {
	if opens {
		r.inBlockquote = true
		r.breakLine(2)
		r.out.WriteString("> ")
		r.needSpace = false
	} else if closes {
		r.inBlockquote = false
		r.breakLine(2)
	}
}

// onBlock handles the block elements, which a table cell writes as running text.
func (r *rfcReader) onBlock(name string, opens, closes bool) {
	switch name {
	case "ul", "ol":
		if opens {
			r.breakLine(1)
			r.lists = append(r.lists, rfcList{isOrdered: name == "ol"})
		} else if closes && len(r.lists) > 0 {
			r.lists = r.lists[:len(r.lists)-1]
			r.atListItemStart = false
			if len(r.lists) == 0 {
				r.breakLine(2)
			}
		}
	case "li":
		r.onListItem(opens, closes)
	case "dl":
		r.breakLine(2)
	case "dt":
		r.onTerm(opens, closes)
	case "dd":
		if closes {
			r.breakLine(2)
		}
	case "p":
		if opens {
			r.openParagraph()
		} else if closes && len(r.lists) > 0 {
			r.breakLine(1)
		} else if closes {
			r.breakLine(2)
		}
	case "hr":
		r.breakLine(2)
		r.out.WriteString("---\n\n")
	case "div", "section":
		if len(r.lists) == 0 {
			r.breakLine(1)
		}
	}
}

func (r *rfcReader) onListItem(opens, closes bool) {
	if len(r.lists) == 0 {
		return
	}
	if opens {
		r.breakLine(1)
		r.out.WriteString(strings.Repeat("  ", len(r.lists)-1))
		if list := &r.lists[len(r.lists)-1]; list.isOrdered {
			list.number++
			r.out.WriteString(strconv.Itoa(list.number))
			r.out.WriteString(". ")
		} else {
			r.out.WriteString("- ")
		}
		r.atListItemStart = true
		r.needSpace = false
	} else if closes {
		r.atListItemStart = false
		r.breakLine(1)
	}
}

func (r *rfcReader) onTerm(opens, closes bool) {
	if opens {
		r.inTerm = true
		r.term.Reset()
		r.needSpace = false
	} else if closes && r.inTerm {
		term := trimTermColon(strings.TrimSpace(r.term.String()))
		r.term.Reset()
		r.inTerm = false
		if term != "" {
			r.breakLine(1)
			r.out.WriteString("**")
			r.out.WriteString(escapeUnescapedStarsForBoldTerm(term))
			r.out.WriteString("**: ")
		}
		r.needSpace = false
	}
}

func (r *rfcReader) openParagraph() {
	switch {
	case r.atListItemStart:
		r.atListItemStart = false
	case len(r.lists) > 0:
		r.breakLine(1)
		r.out.WriteString(strings.Repeat("  ", len(r.lists)))
		r.needSpace = false
	case r.inBlockquote:
		r.breakLine(1)
		r.out.WriteString("> ")
		r.needSpace = false
	default:
		r.breakLine(2)
	}
}

// target is where text goes now.
func (r *rfcReader) target() *strings.Builder {
	switch {
	case r.inCode:
		return &r.code
	case r.inLink:
		return &r.link
	case r.headingLevel > 0 && r.headingID == "rfcnum":
		return &r.number
	case r.headingLevel > 0 && r.headingID == "title":
		return &r.title
	case r.headingLevel > 0:
		return &r.heading
	case r.inCell:
		return &r.cell
	case r.inTerm:
		return &r.term
	}
	return &r.out
}

// onTextBefore writes the text between the last tag and end. The scanner reports a closed comment as a tag, so a
// "<!--" in text is a comment that is never closed: it hides the rest of the page, as it does in a browser, and the
// method reports false.
func (r *rfcReader) onTextBefore(end int) bool {
	text := r.html[r.pos:end]
	if r.skipDepth > 0 {
		return true
	}
	for {
		at := strings.Index(text, "<!--")
		if at < 0 {
			r.onText(text)
			return true
		}
		r.onText(text[:at])
		// "<!-->" and "<!--->" are whole, empty comments.
		switch rest := text[at+4:]; {
		case strings.HasPrefix(rest, ">"):
			text = rest[1:]
		case strings.HasPrefix(rest, "->"):
			text = rest[2:]
		default:
			return false
		}
	}
}

func (r *rfcReader) onText(text string) {
	switch {
	case text == "" || r.skipDepth > 0:
	case r.inPre:
		r.pre.WriteString(text)
	case r.inCode:
		r.code.WriteString(text)
	default:
		if strings.IndexByte(text, '&') >= 0 {
			text = decodeMarkdownProseEntitiesPreservingLinksAndLt(text)
		}
		r.writeProse(r.target(), text)
	}
}

// writeProse writes text with each run of white space as one space. Space at the end is only noted in needSpace.
func (r *rfcReader) writeProse(dst *strings.Builder, text string) {
	if text == "" {
		return
	}
	start := 0
	for start < len(text) && isHTMLTextSpace(text[start]) {
		start++
	}
	if start == len(text) {
		r.needSpace = r.needSpace || dst.Len() > 0
		return
	}
	end := len(text)
	for isHTMLTextSpace(text[end-1]) {
		end--
	}
	if r.needSpace || start > 0 {
		writeSeparatingSpace(dst)
	}
	runStart := start
	for i := start; i < end; {
		if !isHTMLTextSpace(text[i]) {
			i++
			continue
		}
		dst.WriteString(text[runStart:i])
		dst.WriteByte(' ')
		for isHTMLTextSpace(text[i]) { // ends at the latest before text[end-1]
			i++
		}
		runStart = i
	}
	dst.WriteString(text[runStart:end])
	r.needSpace = end < len(text)
}

func isHTMLTextSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f' || b == '\v'
}

func (r *rfcReader) writePendingSpace(dst *strings.Builder) {
	if r.needSpace {
		writeSeparatingSpace(dst)
	}
	r.needSpace = false
}

func writeSeparatingSpace(dst *strings.Builder) {
	if s := dst.String(); s != "" {
		if last := s[len(s)-1]; last != ' ' && last != '\n' && last != '\t' {
			dst.WriteByte(' ')
		}
	}
}

// breakLine makes out end with at least n newlines. It does nothing inside an element whose text is one line.
func (r *rfcReader) breakLine(n int) {
	if r.inPre || r.inCell || r.headingLevel > 0 || r.inTerm {
		return
	}
	r.needSpace = false
	out := r.out.String()
	if out == "" {
		return
	}
	for i := len(out) - 1; i >= 0 && n > 0; i-- {
		if out[i] == '\n' {
			n--
		} else if out[i] != ' ' && out[i] != '\t' {
			break
		}
	}
	for ; n > 0; n-- {
		r.out.WriteByte('\n')
	}
}

// escapeUnescapedStarsForBoldTerm escapes the literal '*' characters of a definition term, and a backslash at its end,
// so that wrapping the term in `**...**` gives one bold run. Inline code spans and the destinations of Markdown links
// are copied as they are: a star there is part of the code or of the address.
func escapeUnescapedStarsForBoldTerm(term string) string {
	if !strings.ContainsRune(term, '*') && !strings.HasSuffix(term, `\`) {
		return term
	}
	closeOf := linkDestinationEnds(term)
	var out strings.Builder
	out.Grow(len(term) + 8)
	n := len(term)
	for i := 0; i < n; {
		switch term[i] {
		case '`':
			runEnd := i
			for runEnd < n && term[runEnd] == '`' {
				runEnd++
			}
			ticks := runEnd - i
			closeStart := -1
			for j := runEnd; j < n; {
				if term[j] != '`' {
					j++
					continue
				}
				cEnd := j
				for cEnd < n && term[cEnd] == '`' {
					cEnd++
				}
				if cEnd-j == ticks {
					closeStart = cEnd
					break
				}
				j = cEnd
			}
			if closeStart > 0 {
				out.WriteString(term[i:closeStart])
				i = closeStart
			} else {
				out.WriteString(term[i:runEnd])
				i = runEnd
			}
		case ']':
			if end := closeOf[i]; end > 0 {
				out.WriteString(term[i:end])
				i = end
				continue
			}
			out.WriteByte(']')
			i++
		case '\\':
			if i+1 < n {
				out.WriteString(term[i : i+2])
				i += 2
			} else {
				// A lone backslash at the end would escape the first star of the closing mark.
				out.WriteString(`\\`)
				i++
			}
		case '*':
			out.WriteString(`\*`)
			i++
		default:
			out.WriteByte(term[i])
			i++
		}
	}
	return out.String()
}

// linkDestinationEnds maps the index of each `]` that starts a Markdown link destination `](...)` to the index behind
// its closing parenthesis. A `](` whose parenthesis is never closed is not in the map: it is text. One pass over term
// pairs all parentheses, so a term with many unclosed ones is still read in linear time.
func linkDestinationEnds(term string) map[int]int {
	if !strings.Contains(term, "](") {
		return nil
	}
	ends := make(map[int]int)
	var open []int // indexes of the '(' that are not closed yet
	for i := 0; i < len(term); i++ {
		switch term[i] {
		case '\\':
			i++
		case '(':
			open = append(open, i)
		case ')':
			if len(open) == 0 {
				continue
			}
			start := open[len(open)-1]
			open = open[:len(open)-1]
			if start > 0 && term[start-1] == ']' {
				ends[start-1] = i + 1
			}
		}
	}
	return ends
}
