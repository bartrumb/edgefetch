package extract

import "strings"

// buildBoundedDocumentDOM parses HTML the way browsers do, as far as the readers of this package need it. It never
// fails: broken markup gives a smaller tree. Depth, node count and work are bounded, so the page may be hostile.
func buildBoundedDocumentDOM(html string) *domNodeDOM {
	root := &domNodeDOM{kind: nodeDocumentDOM}
	p := domParser{
		html:        html,
		stack:       []*domNodeDOM{root},
		commentEnd:  nextMatch{needle: "-->", at: notSearched},
		bangEnd:     nextMatch{needle: "--!>", at: notSearched},
		cdataEnd:    nextMatch{needle: "]]>", at: notSearched},
		longTextBuf: make(map[*domNodeDOM][]byte),
	}
	for p.pos < len(html) && !p.full {
		rel := strings.IndexByte(html[p.pos:], '<')
		if rel < 0 {
			p.addText(html[p.pos:], true)
			break
		}
		lt := p.pos + rel
		p.addText(html[p.pos:lt], true)
		if p.full {
			break
		}
		p.readMarkup(lt)
	}
	for _, node := range p.longTexts {
		node.data = string(p.longTextBuf[node])
	}
	return root
}

type domParser struct {
	html  string
	pos   int
	stack []*domNodeDOM // the open elements, with the document first
	nodes int
	full  bool // a limit is reached and parsing ends

	// Elements deeper than maxDepthDOM get no node. skippedOpen counts those that are open.
	skippedOpen      int
	skippedTotal     int
	skippedInForeign bool // the first of them is inside <svg> or <math>

	commentEnd, bangEnd, cdataEnd nextMatch

	// A text that comes in many pieces is collected in a buffer; joining strings would take quadratic time.
	longTextBuf map[*domNodeDOM][]byte
	longTexts   []*domNodeDOM
}

const (
	notSearched = -2
	noMatch     = -1
)

// nextMatch remembers where needle comes next, so that many searches read the page only once.
type nextMatch struct {
	needle string
	at     int
}

func (m *nextMatch) from(s string, pos int) int {
	if m.at != noMatch && m.at < pos {
		if rel := strings.Index(s[pos:], m.needle); rel >= 0 {
			m.at = pos + rel
		} else {
			m.at = noMatch
		}
	}
	return m.at
}

func (p *domParser) stop() { p.pos = len(p.html) }

// skipPastGt moves behind the next '>' after from. Without one, it stops the parser and returns false.
func (p *domParser) skipPastGt(from int) bool {
	rel := strings.IndexByte(p.html[from:], '>')
	if rel < 0 {
		p.stop()
		return false
	}
	p.pos = from + rel + 1
	return true
}

func (p *domParser) parent() *domNodeDOM { return p.stack[len(p.stack)-1] }

func (p *domParser) addText(text string, decode bool) {
	if decode && text != "" {
		text = decodeHTMLEntitiesSafeDOM(text)
	}
	if p.full || text == "" {
		return
	}
	if siblings := p.parent().children; len(siblings) > 0 && siblings[len(siblings)-1].kind == nodeTextDOM {
		last := siblings[len(siblings)-1]
		buf, exists := p.longTextBuf[last]
		if !exists {
			buf = append(make([]byte, 0, len(last.data)+len(text)+64), last.data...)
			p.longTexts = append(p.longTexts, last)
		}
		p.longTextBuf[last] = append(buf, text...)
		return
	}
	p.addNode(&domNodeDOM{kind: nodeTextDOM, data: text})
}

// addNode returns false when the tree has its maximum size.
func (p *domParser) addNode(node *domNodeDOM) bool {
	if p.nodes >= maxNodesDOM {
		p.full = true
		return false
	}
	appendChildLinearDOM(p.parent(), node)
	p.nodes++
	return true
}

// readMarkup reads what starts with the '<' at lt.
func (p *domParser) readMarkup(lt int) {
	if lt+1 >= len(p.html) {
		p.addText("<", false)
		p.stop()
		return
	}
	switch c := p.html[lt+1]; {
	case c == '!':
		p.readDeclaration(lt)
	case c == '?':
		p.skipPastGt(lt + 2)
	case c == '/':
		p.readClosingTag(lt)
	case isASCIIAlphaDOM(c):
		p.readOpeningTag(lt)
	default:
		p.readStrayBrackets(lt)
	}
}

func (p *domParser) readDeclaration(lt int) {
	switch {
	case strings.HasPrefix(p.html[lt:], "<!--"):
		p.skipComment(lt + len("<!--"))
	case strings.HasPrefix(p.html[lt:], "<![CDATA["):
		start := lt + len("<![CDATA[")
		end := p.cdataEnd.from(p.html, start)
		next := end + len("]]>")
		if end < 0 {
			end, next = len(p.html), len(p.html)
		}
		if isInForeignContextDOM(p.stack) {
			p.addText(p.html[start:end], false)
		}
		p.pos = next
	default:
		p.skipPastGt(lt + 2)
	}
}

// skipComment also accepts the endings that browsers forgive: "<!-->", "<!--->" and "--!>".
func (p *domParser) skipComment(start int) {
	rest := p.html[start:]
	if strings.HasPrefix(rest, ">") {
		p.pos = start + 1
		return
	}
	if strings.HasPrefix(rest, "->") {
		p.pos = start + 2
		return
	}
	end, bangEnd := p.commentEnd.from(p.html, start), p.bangEnd.from(p.html, start)
	switch {
	case end < 0 && bangEnd < 0:
		p.stop()
	case end >= 0 && (bangEnd < 0 || end <= bangEnd):
		p.pos = end + len("-->")
	default:
		p.pos = bangEnd + len("--!>")
	}
}

// readStrayBrackets keeps '<' as text where no tag follows, as in "a < b" or "<<<p>".
func (p *domParser) readStrayBrackets(lt int) {
	end := lt + 1
	for end < len(p.html) && p.html[end] == '<' {
		if end+1 < len(p.html) {
			if c := p.html[end+1]; isASCIIAlphaDOM(c) || c == '/' || c == '!' || c == '?' {
				break
			}
		}
		end++
	}
	p.addText(p.html[lt:end], false)
	p.pos = end
}

// tagNameAt returns the tag name that starts at start and its end; ok is false when the page ends in the name.
func (p *domParser) tagNameAt(start int) (name string, end int, ok bool) {
	end = start + 1
	for end < len(p.html) && !isTagNameBoundaryDOM(p.html[end]) {
		end++
	}
	if end >= len(p.html) {
		return "", end, false
	}
	return internLowerTagNameFullDocGo(p.html[start:end]), end, true
}

func (p *domParser) readClosingTag(lt int) {
	start := lt + len("</")
	if start >= len(p.html) {
		p.addText("</", false)
		p.stop()
		return
	}
	if !isASCIIAlphaDOM(p.html[start]) { // a bogus comment
		p.skipPastGt(start)
		return
	}
	name, nameEnd, ok := p.tagNameAt(start)
	if !ok {
		p.stop()
		return
	}
	if !p.skipPastGt(nameEnd) {
		return
	}
	isVoid := voidTagsDOM[name] || (name == "image" && !isInForeignContextDOM(p.stack))
	switch {
	case p.skippedOpen > 0:
		if !isVoid {
			p.skippedOpen--
		}
	case !isVoid:
		p.closeElement(name)
	case name == "br" && p.nodes < maxNodesDOM && len(p.stack)-1 < maxDepthDOM: // browsers read </br> as <br>
		p.addNode(&domNodeDOM{kind: nodeElementDOM, name: "br"})
	}
}

// closeElement closes the innermost open element of this name and all inside it. Only a table tag closes an element
// outside of the current table cell.
func (p *domParser) closeElement(name string) {
	isTableTag := tableStructureTagsDOM[name]
	for i := len(p.stack) - 1; i >= 1; i-- {
		open := p.stack[i].name
		if open == name {
			p.stack = p.stack[:i]
			return
		}
		if !isTableTag && (open == "table" || open == "td" || open == "th" || open == "template") {
			return
		}
	}
}

func (p *domParser) readOpeningTag(lt int) {
	name, nameEnd, ok := p.tagNameAt(lt + 1)
	if !ok {
		p.stop()
		return
	}
	inForeign := isInForeignContextDOM(p.stack)
	if name == "image" && !inForeign {
		name = "img"
	}
	attribs, order, selfClosing, next, ok := parseOpenTagAttribsDOM(p.html, nameEnd)
	if !ok {
		p.stop()
		return
	}
	p.pos = next
	isVoid := voidTagsDOM[name]
	if p.skippedOpen > 0 || len(p.stack)-1 >= maxDepthDOM {
		if p.skippedOpen == 0 {
			p.skippedInForeign = inForeign
		}
		if !isVoid {
			p.skipElement(selfClosing)
		}
		return
	}

	autoCloseImplicitOpenTagsDOM(&p.stack, name)
	el := &domNodeDOM{kind: nodeElementDOM, name: name, attribs: attribs, attrOrder: order}
	if !p.addNode(el) || isVoid || (selfClosing && (inForeign || name == "svg" || name == "math")) {
		return
	}
	p.stack = append(p.stack, el)
	p.readRawText(name)
}

// skipElement counts an element below the depth limit.
func (p *domParser) skipElement(selfClosing bool) {
	if !selfClosing || !p.skippedInForeign {
		p.skippedOpen++
	}
	p.skippedTotal++
	if p.skippedTotal >= maxOverflowTagEventsDOM {
		p.full = true
	}
}

// readRawText reads the content of an element that cannot hold other elements, and closes it.
func (p *domParser) readRawText(name string) {
	decode := false
	switch name {
	case "plaintext":
		p.addText(p.html[p.pos:], false)
		p.stop()
		return
	case "script", "style", "xmp":
	case "textarea", "title":
		decode = true
	default:
		return
	}
	end, next := scanRawElementCloseDOM(p.html, p.pos, name)
	if end > p.pos {
		p.addText(p.html[p.pos:end], decode)
	}
	p.pos = next
	p.stack = p.stack[:len(p.stack)-1]
}
