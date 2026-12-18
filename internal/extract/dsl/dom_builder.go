package dsl

import "strings"

// domBuilder turns HTML into a tree, within maxNodesDOM and maxDepthDOM. Each step takes the place of the markup it
// reads and returns the place to go on from, which is len(html) when nothing more can be read.
type domBuilder struct {
	html  string
	stack []*domNodeDOM // the document and the open elements
	nodes int
	// halted is set when the page has more nodes, or more tags nested too deep, than the limits allow.
	halted bool

	// Elements below maxDepthDOM are left out. These count how many of them are open, and how many there were.
	tooDeep         int
	tooDeepTags     int
	tooDeepInMarkup bool // the first of them is inside SVG or MathML

	// Text that goes on in the same text node is joined at the end.
	joined      map[*domNodeDOM][]byte
	joinedOrder []*domNodeDOM

	commentEnd, bangCommentEnd, cdataEnd nextPlace
}

// nextPlace finds where a marker occurs next, and reads each part of the page once.
type nextPlace struct {
	at    int // meaningful when found
	found bool
	none  bool // the rest of the page has no such marker
}

func (p *nextPlace) from(html, marker string, start int) (int, bool) {
	if !p.none && (!p.found || p.at < start) {
		rel := strings.Index(html[start:], marker)
		p.at, p.found, p.none = start+rel, rel >= 0, rel < 0
	}
	return p.at, p.found
}

func buildBoundedDocumentDOM(html string) *domNodeDOM {
	root := &domNodeDOM{kind: nodeDocumentDOM}
	b := domBuilder{html: html, stack: []*domNodeDOM{root}}
	for i := 0; i < len(html) && !b.halted; {
		i = b.next(i)
	}
	for _, text := range b.joinedOrder {
		text.data = string(b.joined[text])
	}
	return root
}

// next reads the text from i on and the markup after it.
func (b *domBuilder) next(i int) int {
	end := len(b.html)
	rel := strings.IndexByte(b.html[i:], '<')
	if rel < 0 {
		b.text(b.html[i:], true)
		return end
	}
	b.text(b.html[i:i+rel], true)
	lt := i + rel
	if b.halted {
		return end
	}
	if lt+1 >= end {
		b.text("<", false)
		return end
	}
	switch c := b.html[lt+1]; {
	case c == '!':
		return b.declaration(lt)
	case c == '?':
		return b.afterGreaterThan(lt + 2)
	case c == '/':
		return b.closeTag(lt)
	case isASCIIAlphaDOM(c):
		return b.openTag(lt)
	}
	return b.looseLessThan(lt)
}

func (b *domBuilder) top() *domNodeDOM { return b.stack[len(b.stack)-1] }

func (b *domBuilder) afterGreaterThan(i int) int {
	if rel := strings.IndexByte(b.html[i:], '>'); rel >= 0 {
		return i + rel + 1
	}
	return len(b.html)
}

// text adds text to the open element. decode replaces the character references in it.
func (b *domBuilder) text(raw string, decode bool) {
	if b.halted || raw == "" {
		return
	}
	text := raw
	if decode {
		text = decodeHTMLEntitiesSafeDOM(raw)
	}
	if text == "" {
		return
	}
	entityBracket := len(text) != len(raw) && strings.Count(text, "]") > strings.Count(raw, "]")
	siblings := b.top().children
	if len(siblings) > 0 && siblings[len(siblings)-1].kind == nodeTextDOM {
		last := siblings[len(siblings)-1]
		if b.joined == nil {
			b.joined = make(map[*domNodeDOM][]byte)
		}
		buf, exists := b.joined[last]
		if !exists {
			buf = append(make([]byte, 0, len(last.data)+len(text)+64), last.data...)
			b.joinedOrder = append(b.joinedOrder, last)
		}
		b.joined[last] = append(buf, text...)
		last.entityBracket = last.entityBracket || entityBracket
		return
	}
	b.add(&domNodeDOM{kind: nodeTextDOM, data: text, entityBracket: entityBracket})
}

// add puts a node into the open element, unless the page has too many.
func (b *domBuilder) add(node *domNodeDOM) bool {
	if b.nodes >= maxNodesDOM {
		b.halted = true
		return false
	}
	appendChildLinearDOM(b.top(), node)
	b.nodes++
	return true
}

// looseLessThan reads "<" characters that start no markup.
func (b *domBuilder) looseLessThan(lt int) int {
	end := lt + 1
	for end < len(b.html) && b.html[end] == '<' {
		if end+1 < len(b.html) {
			if c := b.html[end+1]; isASCIIAlphaDOM(c) || c == '/' || c == '!' || c == '?' {
				break
			}
		}
		end++
	}
	b.text(b.html[lt:end], false)
	return end
}

// declaration reads a comment, a CDATA section or a doctype.
func (b *domBuilder) declaration(lt int) int {
	rest := b.html[lt+2:]
	switch {
	case strings.HasPrefix(rest, "--"):
		return b.comment(lt + 4)
	case strings.HasPrefix(rest, "[CDATA["):
		start := lt + 9
		end, found := b.cdataEnd.from(b.html, "]]>", start)
		next := end + 3
		if !found {
			end, next = len(b.html), len(b.html)
		}
		if isInForeignContextDOM(b.stack) {
			b.text(b.html[start:end], false)
		}
		return next
	}
	return b.afterGreaterThan(lt + 2)
}

func (b *domBuilder) comment(start int) int {
	switch rest := b.html[start:]; {
	case strings.HasPrefix(rest, ">"):
		return start + 1
	case strings.HasPrefix(rest, "->"):
		return start + 2
	}
	end, found := b.commentEnd.from(b.html, "-->", start)
	bangEnd, bangFound := b.bangCommentEnd.from(b.html, "--!>", start)
	switch {
	case found && (!bangFound || end <= bangEnd):
		return end + 3
	case bangFound:
		return bangEnd + 4
	}
	return len(b.html)
}

// tagName reads a tag's name in lower case. ok is false when the page ends in it.
func (b *domBuilder) tagName(start int) (name string, after int, ok bool) {
	after = start + 1
	for after < len(b.html) && !isTagNameBoundaryDOM(b.html[after]) {
		after++
	}
	if after >= len(b.html) {
		return "", after, false
	}
	return asciiLowerString(b.html[start:after]), after, true
}

func (b *domBuilder) closeTag(lt int) int {
	start := lt + 2
	if start >= len(b.html) {
		b.text("</", false)
		return len(b.html)
	}
	if !isASCIIAlphaDOM(b.html[start]) {
		return b.afterGreaterThan(start)
	}
	name, after, ok := b.tagName(start)
	if !ok {
		return len(b.html)
	}
	rel := strings.IndexByte(b.html[after:], '>')
	if rel < 0 {
		return len(b.html)
	}
	isVoid := voidTagsDOM[name] || (name == "image" && !isInForeignContextDOM(b.stack))
	switch {
	case b.tooDeep > 0:
		if !isVoid {
			b.tooDeep--
		}
	case !isVoid:
		b.closeElement(name)
	case name == "br" && b.nodes < maxNodesDOM && len(b.stack)-1 < maxDepthDOM: // browsers read </br> as <br>
		b.add(&domNodeDOM{kind: nodeElementDOM, name: "br"})
	}
	return after + rel + 1
}

// closeElement closes the innermost open element of that name. Only a table's own tags reach out of a cell or a table.
func (b *domBuilder) closeElement(name string) {
	isTableTag := tableStructureTagsDOM[name]
	for i := len(b.stack) - 1; i >= 1; i-- {
		open := b.stack[i].name
		if open == name {
			b.stack = b.stack[:i]
			return
		}
		if !isTableTag && (open == "table" || open == "td" || open == "th" || open == "template") {
			return
		}
	}
}

func (b *domBuilder) openTag(lt int) int {
	name, after, ok := b.tagName(lt + 1)
	if !ok {
		return len(b.html)
	}
	inForeign := isInForeignContextDOM(b.stack)
	if name == "image" && !inForeign {
		name = "img"
	}
	attribs, order, selfClosing, next, ok := parseOpenTagAttribsDOM(b.html, after)
	if !ok {
		return len(b.html)
	}
	isVoid := voidTagsDOM[name]
	if b.tooDeep > 0 || len(b.stack)-1 >= maxDepthDOM {
		b.skipTooDeep(isVoid, selfClosing, inForeign)
		return next
	}

	autoCloseImplicitOpenTagsDOM(&b.stack, name)
	el := &domNodeDOM{kind: nodeElementDOM, name: name, attribs: attribs, attrOrder: order}
	if !b.add(el) || isVoid || (selfClosing && (inForeign || name == "svg" || name == "math")) {
		return next
	}
	b.stack = append(b.stack, el)
	return b.rawContent(name, next)
}

func (b *domBuilder) skipTooDeep(isVoid, selfClosing, inForeign bool) {
	if b.tooDeep == 0 {
		b.tooDeepInMarkup = inForeign
	}
	if isVoid {
		return
	}
	if !selfClosing || !b.tooDeepInMarkup {
		b.tooDeep++
	}
	b.tooDeepTags++
	if b.tooDeepTags >= maxOverflowTagEventsDOM {
		b.halted = true
	}
}

// rawContent reads the content of an element that holds only text, and closes it.
func (b *domBuilder) rawContent(name string, i int) int {
	decode := false
	switch name {
	case "plaintext": // has no end tag
		b.text(b.html[i:], false)
		return len(b.html)
	case "textarea", "title":
		decode = true
	case "script", "style", "xmp":
	default:
		return i
	}
	end, next := scanRawElementCloseDOM(b.html, i, name)
	if end > i {
		b.text(b.html[i:end], decode)
	}
	b.stack = b.stack[:len(b.stack)-1]
	return next
}
