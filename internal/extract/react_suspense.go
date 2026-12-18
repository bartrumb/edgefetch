package extract

// React 18 streaming SSR sends a Suspense boundary's content late, in a hidden `<div id="S:n">` at the end of the
// body, and a `$RC("B:n","S:n")` script call moves it into the `<template id="B:n">` placeholder. A page read without
// running scripts keeps the placeholder empty and the content at the bottom. rescueReactSuspenseSlotsGo does the move
// in a linear, bounded pass; DSL v2 `source.html.reactSuspense` runs it through
// dsl.ExecuteOptions.RescueReactSuspense. Each moved or left-over slot is marked `data-ef-suspense="1"`.

import (
	"sort"
	"strings"
)

const (
	maxSuspensePairs     = 64
	maxSuspenseSpans     = 256
	maxSuspenseNesting   = 8
	maxSuspenseCloseDivs = 256
)

func rescueReactSuspenseSlotsGo(rawHTML string) string {
	if !strings.Contains(rawHTML, "$RC(") {
		return rawHTML
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, HardMaxHTMLDocChars)
	slotOf, isMoved := parseReactSuspenseRCPairsGo(src)
	f := &suspenseFinder{src: src, isMoved: isMoved, slots: make(map[string]int)}
	scanHTMLTagsLinearFullDocGo(src, f.onTag, HardMaxHTMLDocChars, true)
	f.cutSlotAt(len(src))
	if len(f.spans) == 0 {
		return src
	}
	f.assignSlots(slotOf)
	w := &suspenseWriter{src: src, spans: f.spans}
	w.out.Grow(len(src))
	w.writeRange(0, len(src), 0)
	return w.out.String()
}

func isValidReactSuspenseIDGo(id, prefix string) bool {
	if !strings.HasPrefix(id, prefix) || len(id) <= len(prefix) || len(id) > 64 {
		return false
	}
	for i := len(prefix); i < len(id); i++ {
		c := id[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != ':' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// parseReactSuspenseRCPairsGo returns which slot each `$RC("B:n","S:n")` call moves to which placeholder, and the set
// of all moved slots.
func parseReactSuspenseRCPairsGo(src string) (slotOf map[string]string, isMoved map[string]bool) {
	slotOf = make(map[string]string)
	isMoved = make(map[string]bool)
	p := callArgsParser{src: src}
	for len(slotOf) < maxSuspensePairs {
		rel := strings.Index(src[p.pos:], "$RC(")
		if rel < 0 {
			break
		}
		p.pos += rel + len("$RC(")
		placeholder, ok := p.quoted()
		if !ok || !p.accept(',') {
			continue
		}
		slot, ok := p.quoted()
		if !ok || !p.accept(')') {
			continue
		}
		if isValidReactSuspenseIDGo(placeholder, "B:") && isValidReactSuspenseIDGo(slot, "S:") {
			if _, exists := slotOf[placeholder]; !exists {
				slotOf[placeholder] = slot
			}
			isMoved[slot] = true
		}
	}
	return slotOf, isMoved
}

// callArgsParser reads the arguments of a call in minified JavaScript. On a mismatch, pos stays where it was found.
type callArgsParser struct {
	src string
	pos int
}

func (p *callArgsParser) skipSpace() {
	for p.pos < len(p.src) && strings.IndexByte(" \t\r\n", p.src[p.pos]) >= 0 {
		p.pos++
	}
}

func (p *callArgsParser) accept(b byte) bool {
	p.skipSpace()
	if p.pos >= len(p.src) || p.src[p.pos] != b {
		return false
	}
	p.pos++
	return true
}

// quoted reads a string of at most 64 bytes without escapes.
func (p *callArgsParser) quoted() (string, bool) {
	p.skipSpace()
	if p.pos >= len(p.src) || (p.src[p.pos] != '"' && p.src[p.pos] != '\'') {
		return "", false
	}
	quote := p.src[p.pos]
	p.pos++
	start := p.pos
	for p.pos < len(p.src) && p.pos-start <= 64 && p.src[p.pos] != quote && strings.IndexByte("<>\n\r", p.src[p.pos]) < 0 {
		p.pos++
	}
	if p.pos >= len(p.src) || p.src[p.pos] != quote {
		return "", false
	}
	p.pos++
	return p.src[start : p.pos-1], true
}

type suspenseSpanKind uint8

const (
	placeholderSpan suspenseSpanKind = iota // <template id="B:n">
	slotSpan                                // <div id="S:n"> with content
	emptySlotSpan                           // <div id="S:n"/>, which browsers read as an opening tag only
)

type suspenseSpan struct {
	kind     suspenseSpanKind
	id       string
	start    int
	end      int // -1 while a <template> has no closing tag
	contentA int // the content of a slot is src[contentA:contentB]
	contentB int
	openDivs int // <div>s of a slot that are open at contentB, itself included

	slot      *suspenseSpan // the slot that belongs in a placeholder
	hasPlace  bool          // some placeholder takes this slot
	isWriting bool
}

// suspenseFinder finds the placeholders and slots of a page. A slot never holds another one: React writes them one after
// the other, so a new slot ends the one before it.
type suspenseFinder struct {
	src     string
	isMoved map[string]bool
	spans   []suspenseSpan
	slots   map[string]int // the first complete slot with each ID

	skipTag   string // the tags inside this element do not count
	skipDepth int

	template      int // index of the open placeholder, when templateDepth > 0
	templateDepth int

	open *openSlot
}

// openSlot is the slot whose closing tag is not found yet. Streaming scripts and page footers often stand inside a slot
// that the page never closed; the first of them marks a better end than the closing tag.
type openSlot struct {
	span       int
	depth      int            // open <div>s, the slot included
	containers map[string]int // open elements of other kinds in the slot
	likelyEnd  int            // -1 when there is no such mark
	endDepth   int            // depth at likelyEnd
}

func (s *openSlot) markLikelyEnd(pos int) {
	if s.likelyEnd < 0 {
		s.likelyEnd = pos
		s.endDepth = s.depth
	}
}

func (f *suspenseFinder) onTag(tag scannedTagFullDocGo) bool {
	if tag.isDeclaration {
		return true
	}
	name := tag.tagNameLower
	opens := !tag.isClosing && !tag.isSelfClosing && !voidHTMLTagsFullDocGo[name]
	if f.skipDepth > 0 {
		if name == f.skipTag && tag.isClosing {
			f.skipDepth--
		} else if name == f.skipTag && opens && name != "script" && name != "style" {
			f.skipDepth++
		}
		return true
	}
	switch name {
	case "script", "style", "noscript", "svg":
		if opens {
			if name == "script" && f.open != nil && f.isStreamingScript(tag.end) {
				f.open.markLikelyEnd(tag.index)
			}
			f.skipTag, f.skipDepth = name, 1
		}
	case "template":
		f.onTemplate(tag)
	case "div":
		if f.templateDepth == 0 {
			f.onDiv(tag)
		}
	default:
		if f.open != nil {
			f.onContainer(tag, opens)
		}
	}
	return true
}

// isStreamingScript reports whether the script whose content starts at pos moves slots.
func (f *suspenseFinder) isStreamingScript(pos int) bool {
	script := f.src[pos:min(pos+4096, len(f.src))]
	if end := indexFoldASCIIExtract(script, "</script"); end >= 0 {
		script = script[:end]
	}
	return strings.Contains(script, "$RC(") || strings.Contains(script, "$RV(")
}

// onContainer follows the elements around and inside an open slot that show where it must end.
func (f *suspenseFinder) onContainer(tag scannedTagFullDocGo, opens bool) {
	inside := f.open.containers
	name := tag.tagNameLower
	switch name {
	case "body", "html":
		if tag.isClosing {
			f.cutSlotAt(tag.index)
		}
	case "main", "article", "section", "blockquote":
		if opens {
			inside[name]++
		} else if tag.isClosing && inside[name] > 0 {
			inside[name]--
		} else if tag.isClosing && name == "main" {
			f.cutSlotAt(tag.index)
		}
	case "footer", "aside":
		if opens && inside["article"] == 0 && inside["section"] == 0 && inside["blockquote"] == 0 {
			f.open.markLikelyEnd(tag.index)
		}
	}
}

func (f *suspenseFinder) onTemplate(tag scannedTagFullDocGo) {
	if tag.isClosing {
		if f.templateDepth > 0 {
			f.templateDepth--
			if f.templateDepth == 0 {
				f.spans[f.template].end = tag.end
			}
		}
		return
	}
	if f.templateDepth > 0 && !tag.isSelfClosing {
		f.templateDepth++
		return
	}
	id := suspenseTagAttrs(tag)["id"]
	if !isValidReactSuspenseIDGo(id, "B:") || len(f.spans) >= maxSuspenseSpans {
		return
	}
	span := suspenseSpan{kind: placeholderSpan, id: id, start: tag.index, end: -1}
	if tag.isSelfClosing {
		span.end = tag.end
	} else {
		f.template, f.templateDepth = len(f.spans), 1
	}
	f.spans = append(f.spans, span)
}

// suspenseTagAttrs parses the attributes only when there can be an id.
func suspenseTagAttrs(tag scannedTagFullDocGo) map[string]string {
	if indexFoldASCIIExtract(tag.attrs, "id") < 0 {
		return nil
	}
	return parseTagAttrsFullDocGo(tag.attrs)
}

func (f *suspenseFinder) onDiv(tag scannedTagFullDocGo) {
	if tag.isClosing {
		if f.open != nil {
			f.open.depth--
			if f.open.depth == 0 {
				f.closeSlot(tag.index, tag.end, 1)
			}
		}
		return
	}
	attrs := suspenseTagAttrs(tag)
	id := attrs["id"]
	_, isHidden := attrs["hidden"]
	if isValidReactSuspenseIDGo(id, "S:") && (isHidden || f.isMoved[id]) && len(f.spans) < maxSuspenseSpans {
		f.cutSlotAt(tag.index)
		f.spans = append(f.spans, suspenseSpan{kind: emptySlotSpan, id: id, start: tag.index, end: tag.end, contentA: tag.end})
		if !tag.isSelfClosing {
			f.open = &openSlot{span: len(f.spans) - 1, depth: 1, containers: make(map[string]int), likelyEnd: -1}
		}
	} else if f.open != nil && !tag.isSelfClosing {
		f.open.depth++
	}
}

// cutSlotAt ends the open slot, if any, at a place where its closing tag must have been.
func (f *suspenseFinder) cutSlotAt(pos int) {
	if f.open != nil {
		f.closeSlot(pos, pos, f.open.depth)
	}
}

func (f *suspenseFinder) closeSlot(contentEnd, end, openDivs int) {
	open := f.open
	f.open = nil
	if open.likelyEnd >= 0 {
		contentEnd, end, openDivs = open.likelyEnd, open.likelyEnd, open.endDepth
	}
	span := &f.spans[open.span]
	span.kind = slotSpan
	span.contentB = contentEnd
	span.end = end
	span.openDivs = min(openDivs, maxSuspenseCloseDivs)
	if _, exists := f.slots[span.id]; !exists {
		f.slots[span.id] = open.span
	}
}

// assignSlots gives each placeholder its slot: the one a script names, or the one with the same number. Each slot is
// used once, and never for a placeholder inside itself.
func (f *suspenseFinder) assignSlots(slotOf map[string]string) {
	for i := range f.spans {
		p := &f.spans[i]
		if p.kind != placeholderSpan || p.end < 0 {
			continue
		}
		id := slotOf[p.id]
		if id == "" {
			id = "S:" + strings.TrimPrefix(p.id, "B:")
		}
		slotIndex, ok := f.slots[id]
		if !ok {
			continue
		}
		slot := &f.spans[slotIndex]
		isInsideSlot := p.start >= slot.contentA && p.end <= slot.contentB
		if !slot.hasPlace && !isInsideSlot {
			slot.hasPlace = true
			p.slot = slot
		}
	}
}

// suspenseWriter writes the page with each slot in its place. The output is never longer than HardMaxHTMLDocChars.
type suspenseWriter struct {
	src   string
	spans []suspenseSpan
	out   strings.Builder
}

func (w *suspenseWriter) write(s string) {
	if room := HardMaxHTMLDocChars - w.out.Len(); room > 0 {
		w.out.WriteString(truncateUTF8SafeFullDocGo(s, room))
	}
}

func (w *suspenseWriter) writeRange(start, end, depth int) {
	first := sort.Search(len(w.spans), func(i int) bool { return w.spans[i].start >= start })
	pos := start
	for i := first; i < len(w.spans) && w.spans[i].start < end; i++ {
		span := &w.spans[i]
		if span.start < pos || span.end < 0 || span.end > end {
			continue
		}
		w.write(w.src[pos:span.start])
		pos = span.end
		switch span.kind {
		case placeholderSpan:
			if span.slot != nil && depth < maxSuspenseNesting && !span.slot.isWriting {
				w.writeSlot(span.slot, depth)
			}
		case slotSpan:
			if !span.hasPlace {
				w.writeSlot(span, depth)
			}
		case emptySlotSpan:
			w.writeSlotTag(span)
		}
		if w.out.Len() >= HardMaxHTMLDocChars {
			return
		}
	}
	if pos < end {
		w.write(w.src[pos:end])
	}
}

func (w *suspenseWriter) writeSlotTag(slot *suspenseSpan) {
	w.write(`<div id="` + slot.id + `" data-ef-suspense="1">`)
}

func (w *suspenseWriter) writeSlot(slot *suspenseSpan, depth int) {
	slot.isWriting = true
	w.writeSlotTag(slot)
	w.writeRange(slot.contentA, slot.contentB, depth+1)
	w.write(strings.Repeat("</div>", slot.openDivs))
	slot.isWriting = false
}
