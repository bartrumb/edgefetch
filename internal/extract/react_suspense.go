package extract

// React 18 streaming SSR sends a Suspense boundary's content late, in a hidden `<div id="S:n">` at the end of the
// body, and a `$RC("B:n","S:n")` script call moves it into the `<template id="B:n">` placeholder. A page read without
// running scripts keeps the placeholder empty and the content at the bottom. rescueReactSuspenseSlotsGo does the move
// in a linear, bounded pass; DSL v2 `source.html.reactSuspense` (batch 55) runs it through
// dsl.ExecuteOptions.RescueReactSuspense. Each moved or left-over slot is marked `data-ef-suspense="1"`.

import (
	"sort"
	"strings"
)

func isValidReactSuspenseIDGo(id, prefix string) bool {
	if !strings.HasPrefix(id, prefix) || len(id) <= len(prefix) || len(id) > 64 {
		return false
	}
	for i := len(prefix); i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == ':' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func parseReactSuspenseRCPairsGo(src string) (map[string]string, map[string]bool) {
	bToS := make(map[string]string)
	refS := make(map[string]bool)
	pos := 0
	n := len(src)
	for pos < n && len(bToS) < 64 {
		rel := strings.Index(src[pos:], "$RC(")
		if rel < 0 {
			break
		}
		p := pos + rel + 4
		for p < n && (src[p] == ' ' || src[p] == '\t' || src[p] == '\r' || src[p] == '\n') {
			p++
		}
		if p >= n || (src[p] != '"' && src[p] != '\'') {
			pos = p
			continue
		}
		q1 := src[p]
		p++
		bStart := p
		for p < n && p-bStart <= 64 && src[p] != q1 && src[p] != '<' && src[p] != '>' && src[p] != '\n' && src[p] != '\r' {
			p++
		}
		if p >= n || src[p] != q1 {
			pos = p
			continue
		}
		bID := src[bStart:p]
		p++
		for p < n && (src[p] == ' ' || src[p] == '\t' || src[p] == '\r' || src[p] == '\n') {
			p++
		}
		if p >= n || src[p] != ',' {
			pos = p
			continue
		}
		p++
		for p < n && (src[p] == ' ' || src[p] == '\t' || src[p] == '\r' || src[p] == '\n') {
			p++
		}
		if p >= n || (src[p] != '"' && src[p] != '\'') {
			pos = p
			continue
		}
		q2 := src[p]
		p++
		sStart := p
		for p < n && p-sStart <= 64 && src[p] != q2 && src[p] != '<' && src[p] != '>' && src[p] != '\n' && src[p] != '\r' {
			p++
		}
		if p >= n || src[p] != q2 {
			pos = p
			continue
		}
		sID := src[sStart:p]
		p++
		for p < n && (src[p] == ' ' || src[p] == '\t' || src[p] == '\r' || src[p] == '\n') {
			p++
		}
		if p >= n || src[p] != ')' {
			pos = p
			continue
		}
		pos = p + 1
		if isValidReactSuspenseIDGo(bID, "B:") && isValidReactSuspenseIDGo(sID, "S:") {
			if _, exists := bToS[bID]; !exists {
				bToS[bID] = sID
			}
			refS[sID] = true
		}
	}
	return bToS, refS
}

type reactSuspenseSpanKindGo uint8

const (
	suspenseSpanTplGo reactSuspenseSpanKindGo = iota
	suspenseSpanSDivGo
	suspenseSpanUnclosedSGo
)

type reactSuspenseSpanEventGo struct {
	kind       reactSuspenseSpanKindGo
	id         string
	openStart  int
	openEnd    int
	outerEnd   int
	innerStart int
	innerEnd   int
	sIdx       int
	closeDivs  int
}

func rescueReactSuspenseSlotsGo(rawHTML string) string {
	if rawHTML == "" || !strings.Contains(rawHTML, "$RC(") {
		return rawHTML
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, HardMaxHTMLDocChars)
	bToS, refS := parseReactSuspenseRCPairsGo(src)

	type openTpl struct {
		evIdx int
		depth int
	}
	type openSDiv struct {
		evIdx             int
		depth             int
		fallbackInnerEnd  int
		fallbackCloseDivs int
		innerContDepth    map[string]int
	}

	var events []reactSuspenseSpanEventGo
	var tplStack []openTpl
	var sStack []openSDiv
	sByID := make(map[string]int) // sID -> index in events
	skipTag := ""
	skipDepth := 0

	forceCloseSStack := func(limitIdx int) {
		for len(sStack) > 0 {
			top := sStack[len(sStack)-1]
			sStack = sStack[:len(sStack)-1]
			ev := &events[top.evIdx]
			endIdx := limitIdx
			cd := top.depth
			if top.fallbackInnerEnd >= ev.innerStart && top.fallbackInnerEnd < endIdx {
				endIdx = top.fallbackInnerEnd
				cd = top.fallbackCloseDivs
			}
			if endIdx >= ev.innerStart {
				ev.kind = suspenseSpanSDivGo
				ev.innerEnd = endIdx
				ev.outerEnd = endIdx
				if cd < 1 {
					cd = 1
				}
				if cd > 256 {
					cd = 256
				}
				ev.closeDivs = cd
				if _, exists := sByID[ev.id]; !exists {
					sByID[ev.id] = top.evIdx
				}
			}
		}
	}

	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						skipTag = ""
					}
				} else if !isSelf && skipTag != "script" && skipTag != "style" {
					skipDepth++
				}
			}
			return true
		}
		if tLower == "script" || tLower == "style" || tLower == "noscript" || tLower == "svg" {
			if tLower == "script" && len(sStack) > 0 && !tag.isClosing && !isSelf {
				// Record fallback boundary before React $RC/$RV streaming scripts.
				lookEnd := tag.end + 4096
				if lookEnd > len(src) {
					lookEnd = len(src)
				}
				scriptSlice := src[tag.end:lookEnd]
				if closeRel := indexFoldASCIIExtract(scriptSlice, "</script"); closeRel >= 0 {
					scriptSlice = scriptSlice[:closeRel]
				}
				if strings.Contains(scriptSlice, "$RC(") || strings.Contains(scriptSlice, "$RV(") {
					for i := range sStack {
						if sStack[i].fallbackInnerEnd < 0 {
							sStack[i].fallbackInnerEnd = tag.index
							sStack[i].fallbackCloseDivs = sStack[i].depth
						}
					}
				}
			}
			if !tag.isClosing && !isSelf {
				skipTag = tLower
				skipDepth = 1
			}
			return true
		}

		// If an unclosed S:x div hits a structural outer boundary (</body>, </html>, or
		// an unmatched </main>), bound and rescue it before that boundary.
		if len(sStack) > 0 {
			if tag.isClosing && (tLower == "body" || tLower == "html") {
				forceCloseSStack(tag.index)
				return true
			}
			if tag.isClosing && tLower == "main" {
				allZero := true
				for i := range sStack {
					if sStack[i].innerContDepth["main"] > 0 {
						sStack[i].innerContDepth["main"]--
						allZero = false
					}
				}
				if allZero {
					forceCloseSStack(tag.index)
					return true
				}
			} else if !tag.isClosing && !isSelf && tLower == "main" {
				for i := range sStack {
					if sStack[i].innerContDepth == nil {
						sStack[i].innerContDepth = make(map[string]int, 4)
					}
					sStack[i].innerContDepth["main"]++
				}
			}
			if tag.isClosing && (tLower == "article" || tLower == "section" || tLower == "blockquote") {
				for i := range sStack {
					if sStack[i].innerContDepth[tLower] > 0 {
						sStack[i].innerContDepth[tLower]--
					}
				}
			} else if !tag.isClosing && !isSelf {
				switch tLower {
				case "article", "section", "blockquote":
					for i := range sStack {
						if sStack[i].innerContDepth == nil {
							sStack[i].innerContDepth = make(map[string]int, 4)
						}
						sStack[i].innerContDepth[tLower]++
					}
				case "footer", "aside":
					for i := range sStack {
						if sStack[i].fallbackInnerEnd < 0 &&
							sStack[i].innerContDepth["article"] == 0 &&
							sStack[i].innerContDepth["section"] == 0 &&
							sStack[i].innerContDepth["blockquote"] == 0 {
							sStack[i].fallbackInnerEnd = tag.index
							sStack[i].fallbackCloseDivs = sStack[i].depth
						}
					}
				}
			}
		}

		switch tLower {
		case "template":
			if tag.isClosing {
				if len(tplStack) > 0 {
					top := &tplStack[len(tplStack)-1]
					top.depth--
					if top.depth == 0 {
						events[top.evIdx].outerEnd = tag.end
						tplStack = tplStack[:len(tplStack)-1]
					}
				}
				return true
			}
			if len(tplStack) > 0 && !tag.isSelfClosing {
				tplStack[len(tplStack)-1].depth++
				return true
			}
			if tag.attrs != "" && indexFoldASCIIExtract(tag.attrs, "id") >= 0 {
				attrs := parseTagAttrsFullDocGo(tag.attrs)
				if id := attrs["id"]; isValidReactSuspenseIDGo(id, "B:") && len(events) < 256 {
					evIdx := len(events)
					events = append(events, reactSuspenseSpanEventGo{
						kind:      suspenseSpanTplGo,
						id:        id,
						openStart: tag.index,
						openEnd:   tag.end,
						outerEnd:  -1,
					})
					if tag.isSelfClosing {
						events[evIdx].outerEnd = tag.end
					} else {
						tplStack = append(tplStack, openTpl{evIdx: evIdx, depth: 1})
					}
				}
			}
		case "div":
			if len(tplStack) > 0 {
				return true
			}
			if tag.isClosing {
				if len(sStack) > 0 {
					top := &sStack[len(sStack)-1]
					top.depth--
					if top.depth == 0 {
						ev := &events[top.evIdx]
						ev.kind = suspenseSpanSDivGo
						if top.fallbackInnerEnd >= ev.innerStart {
							ev.innerEnd = top.fallbackInnerEnd
							ev.outerEnd = top.fallbackInnerEnd
							cd := top.fallbackCloseDivs
							if cd < 1 {
								cd = 1
							}
							if cd > 256 {
								cd = 256
							}
							ev.closeDivs = cd
						} else {
							ev.innerEnd = tag.index
							ev.outerEnd = tag.end
							ev.closeDivs = 1
						}
						if _, exists := sByID[ev.id]; !exists {
							sByID[ev.id] = top.evIdx
						}
						sStack = sStack[:len(sStack)-1]
					}
				}
				return true
			}
			matchedS := false
			if tag.attrs != "" && indexFoldASCIIExtract(tag.attrs, "id") >= 0 {
				attrs := parseTagAttrsFullDocGo(tag.attrs)
				id := attrs["id"]
				_, hasHidden := attrs["hidden"]
				if isValidReactSuspenseIDGo(id, "S:") && (hasHidden || refS[id]) && len(events) < 256 {
					matchedS = true
					// A new S: slot starts at top level; bound any prior unclosed S: slot before it.
					if len(sStack) > 0 {
						forceCloseSStack(tag.index)
					}
					evIdx := len(events)
					events = append(events, reactSuspenseSpanEventGo{
						kind:       suspenseSpanUnclosedSGo,
						id:         id,
						openStart:  tag.index,
						openEnd:    tag.end,
						innerStart: tag.end,
						outerEnd:   tag.end,
						sIdx:       evIdx,
						closeDivs:  1,
					})
					if !tag.isSelfClosing {
						sStack = append(sStack, openSDiv{evIdx: evIdx, depth: 1, fallbackInnerEnd: -1, fallbackCloseDivs: 1})
					}
				}
			}
			if !matchedS && len(sStack) > 0 && !tag.isSelfClosing {
				sStack[len(sStack)-1].depth++
			}
		}
		return true
	}, HardMaxHTMLDocChars, true)

	if len(sStack) > 0 {
		forceCloseSStack(len(src))
	}

	if len(events) == 0 {
		return src
	}

	// Filter out unclosed <template id="B:..."> (outerEnd < 0); keep complete templates and S: divs.
	filtered := events[:0]
	idxMap := make(map[int]int, len(events))
	for i, ev := range events {
		if ev.kind == suspenseSpanTplGo && ev.outerEnd < 0 {
			continue
		}
		idxMap[i] = len(filtered)
		filtered = append(filtered, ev)
	}
	events = filtered
	if len(events) == 0 {
		return src
	}
	for id, oldIdx := range sByID {
		if newIdx, ok := idxMap[oldIdx]; ok {
			sByID[id] = newIdx
		} else {
			delete(sByID, id)
		}
	}

	// Precompute which S: divs are consumed by a B: template substitution.
	tplTargetS := make(map[int]int) // tpl event index -> S event index
	consumedS := make(map[int]bool) // S event index -> consumed
	usedS := make(map[int]bool)     // guard against multiple B: slots duplicating a single S: div
	for i, ev := range events {
		if ev.kind != suspenseSpanTplGo {
			continue
		}
		sID := bToS[ev.id]
		if sID == "" {
			cand := "S:" + strings.TrimPrefix(ev.id, "B:")
			if _, ok := sByID[cand]; ok {
				sID = cand
			}
		}
		if sID == "" {
			continue
		}
		sIdx, ok := sByID[sID]
		if !ok || usedS[sIdx] {
			continue
		}
		sEv := events[sIdx]
		// Prevent cycle if template is physically inside its own target S: div.
		if ev.openStart >= sEv.innerStart && ev.outerEnd <= sEv.innerEnd {
			continue
		}
		usedS[sIdx] = true
		consumedS[sIdx] = true
		tplTargetS[i] = sIdx
	}

	var sb strings.Builder
	sb.Grow(len(src))
	visitingS := make(map[int]bool)
	writeBounded := func(s string) {
		if sb.Len() >= HardMaxHTMLDocChars {
			return
		}
		rem := HardMaxHTMLDocChars - sb.Len()
		if len(s) > rem {
			sb.WriteString(truncateUTF8SafeFullDocGo(s, rem))
			return
		}
		sb.WriteString(s)
	}

	var emitRange func(start, end, depth int)
	emitRange = func(start, end, depth int) {
		if sb.Len() >= HardMaxHTMLDocChars || start >= end {
			return
		}
		cur := start
		startEv := sort.Search(len(events), func(i int) bool {
			return events[i].openStart >= start
		})
		for i := startEv; i < len(events); i++ {
			ev := events[i]
			if ev.openStart >= end {
				break
			}
			if ev.openStart < cur || ev.outerEnd > end {
				continue
			}
			if ev.openStart > cur {
				writeBounded(src[cur:ev.openStart])
			}
			switch ev.kind {
			case suspenseSpanTplGo:
				if sIdx, ok := tplTargetS[i]; ok && depth < 8 && !visitingS[sIdx] {
					sEv := events[sIdx]
					visitingS[sIdx] = true
					writeBounded(`<div id="`)
					writeBounded(sEv.id)
					writeBounded(`" data-ef-suspense="1">`)
					emitRange(sEv.innerStart, sEv.innerEnd, depth+1)
					cd := sEv.closeDivs
					if cd < 1 {
						cd = 1
					}
					writeBounded(strings.Repeat("</div>", cd))
					delete(visitingS, sIdx)
				}
				cur = ev.outerEnd
			case suspenseSpanSDivGo:
				if consumedS[i] {
					cur = ev.outerEnd
				} else {
					writeBounded(`<div id="`)
					writeBounded(ev.id)
					writeBounded(`" data-ef-suspense="1">`)
					emitRange(ev.innerStart, ev.innerEnd, depth+1)
					cd := ev.closeDivs
					if cd < 1 {
						cd = 1
					}
					writeBounded(strings.Repeat("</div>", cd))
					cur = ev.outerEnd
				}
			case suspenseSpanUnclosedSGo:
				writeBounded(`<div id="`)
				writeBounded(ev.id)
				writeBounded(`" data-ef-suspense="1">`)
				cur = ev.openEnd
			}
			if sb.Len() >= HardMaxHTMLDocChars {
				return
			}
		}
		if cur < end {
			writeBounded(src[cur:end])
		}
	}

	emitRange(0, len(src), 0)
	return sb.String()
}
