package extract

import "strings"

// replacePairedHTMLElementsLinearFullDocGo calls replacer for each element with one of the given tags, up to the next
// closing tag of the same name, and puts the result in its place. Elements inside a replaced one are not visited. An
// element without a closing tag, or with more than maxInnerChars inside, stays as it is. It reads the page once,
// however many opening tags have no closing tag.
func replacePairedHTMLElementsLinearFullDocGo(
	rawHTML string,
	tagNamesLower []string,
	replacer func(fullMatch, tagNameLower, attrs, innerHTML string) string,
	maxChars, maxInnerChars int,
) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanCharsFullDocGo
	}
	if maxInnerChars <= 0 {
		maxInnerChars = maxHTMLScanCharsFullDocGo
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
	lastGt := strings.LastIndexByte(src, '>')
	if lastGt < 0 || strings.IndexByte(src, '<') < 0 {
		return src
	}
	html, tail := src, ""
	if len(src)-(lastGt+1) > 256 {
		html, tail = src[:lastGt+1], src[lastGt+1:]
	}
	if !hasAnyExactOpenTagFoldASCIIFullDocGo(html, tagNamesLower) {
		return src
	}

	r := pairedElementReplacer{html: html, replace: replacer, maxInner: maxInnerChars}
	var fewNames [8]string // no allocation for the usual short list
	var fewPositions [8]int
	r.names = append(fewNames[:0], tagNamesLower...)
	r.closeAt = fewPositions[:0]
	for range tagNamesLower {
		r.closeAt = append(r.closeAt, closeTagNotSearched)
	}
	for pos := strings.IndexByte(html, '<'); pos >= 0; {
		next := r.visit(pos)
		if next < 0 {
			break
		}
		rel := strings.IndexByte(html[next:], '<')
		if rel < 0 {
			break
		}
		pos = next + rel
	}
	if r.copied == 0 {
		return src
	}
	return strings.Join(append(r.out, html[r.copied:], tail), "")
}

const (
	closeTagNotSearched = -2
	noCloseTag          = -1
)

type pairedElementReplacer struct {
	html     string
	replace  func(fullMatch, tagNameLower, attrs, innerHTML string) string
	maxInner int
	names    []string // the tags that can still have a closing tag
	closeAt  []int    // for each of names: where its next closing tag starts
	out      []string
	copied   int // out holds the page up to here
	dead     scannerDeadStateFullDocGo
}

// visit handles the tag at pos and returns where the search for the next one goes on, or -1 when nothing can follow.
func (r *pairedElementReplacer) visit(pos int) int {
	nameStart := pos + 1
	isClosing := nameStart < len(r.html) && r.html[nameStart] == '/'
	if isClosing {
		nameStart++
	}
	nameEnd := htmlTagNameEnd(r.html, nameStart)
	if nameEnd == nameStart || nameEnd == len(r.html) || !isTagNameBoundaryByteFullDocGo(r.html[nameEnd]) {
		return pos + 1 // not a tag
	}
	gt, isSelfClosing, ok := skipHTMLTagEndQuoteAwareFullDocGo(r.html, nameEnd, &r.dead)
	if !ok {
		return -1
	}
	end := gt + 1
	if isClosing {
		return end
	}
	i := matchActiveTagIndexFoldASCIIFullDocGo(r.html[nameStart:nameEnd], r.names)
	if i < 0 {
		return end
	}
	name := r.names[i]
	if isSelfClosing {
		return r.write(pos, end, r.replace(r.html[pos:end], name, r.html[nameEnd:gt-1], ""))
	}

	closeAt := r.nextCloseTag(i, end)
	if closeAt < 0 {
		r.forget(i)
		if len(r.names) == 0 {
			return -1
		}
		return end
	}
	if closeAt-end > r.maxInner {
		return end
	}
	closeNameEnd := closeAt + len("</") + len(name)
	closeGt := strings.IndexByte(r.html[closeNameEnd:], '>')
	if closeGt < 0 {
		r.closeAt[i] = noCloseTag
		return end
	}
	elementEnd := closeNameEnd + closeGt + 1
	return r.write(pos, elementEnd, r.replace(r.html[pos:elementEnd], name, r.html[nameEnd:gt], r.html[end:closeAt]))
}

func (r *pairedElementReplacer) nextCloseTag(i, from int) int {
	if r.closeAt[i] != noCloseTag && r.closeAt[i] < from {
		r.closeAt[i] = findNextValidCloseTagFoldGo(r.html, closeTagPrefixLowerFullDocGo(r.names[i]), from)
	}
	return r.closeAt[i]
}

// forget drops a name that has no closing tag in the rest of the page.
func (r *pairedElementReplacer) forget(i int) {
	last := len(r.names) - 1
	r.names[i], r.closeAt[i] = r.names[last], r.closeAt[last]
	r.names, r.closeAt = r.names[:last], r.closeAt[:last]
}

// write puts replacement in the place of html[start:end] and returns end.
func (r *pairedElementReplacer) write(start, end int, replacement string) int {
	if start > r.copied {
		r.out = append(r.out, r.html[r.copied:start])
	}
	if replacement != "" {
		r.out = append(r.out, replacement)
	} else if end < len(r.html) {
		// Without the element, the text on both sides must not join to a new tag.
		r.out = guardSplitTagReassemblyOnChunksFullDocGo(r.out, r.html[end:min(end+24, len(r.html))], nil)
	}
	r.copied = end
	return end
}

// htmlTagNameEnd returns where the tag name at pos ends, or pos when there is none.
func htmlTagNameEnd(html string, pos int) int {
	if pos >= len(html) || !isASCIILetter(html[pos]) {
		return pos
	}
	for pos < len(html) {
		if c := html[pos]; !isASCIILetter(c) && !isASCIIDigit(c) && c != '-' && c != ':' && c != '_' {
			break
		}
		pos++
	}
	return pos
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }
