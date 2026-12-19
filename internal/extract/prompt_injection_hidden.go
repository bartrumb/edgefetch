package extract

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

// hiddenTextScan finds instructions that a browser would not show to a reader: text inside elements hidden by attribute,
// class or style, inside <template> and <noscript>, and in alt and title attributes. It reads the page once, so that a
// flood of unclosed tags or quotes costs no more than normal markup.
type hiddenTextScan struct {
	raw           string
	lower         string // raw in ASCII lower case, with the same offsets
	hiddenClasses map[string]bool
	openTags      []openTagSpan

	// Positions of closing tags by tag name. Most names close once, so only repeats need a slice.
	firstClose  map[string]int
	laterCloses map[string][]int
	closeCursor map[string]int

	// Set once a quote of that kind never closed: later attributes must not look for its end again.
	doubleQuoteUnclosed bool
	singleQuoteUnclosed bool
}

// openTagSpan holds the offsets of an opening tag that has attributes.
type openTagSpan struct {
	nameStart      int32
	nameEnd        int32
	attrEnd        int32
	end            int32
	immediateClose int32 // offset of the closing tag when only a short text stands between, else -1
	isSelfClosing  bool
}

// hasHiddenInstruction reports whether text that the page hides tries to instruct the model.
func hasHiddenInstruction(boundedHTML string) bool {
	if boundedHTML == "" {
		return false
	}
	s := &hiddenTextScan{raw: boundedHTML, lower: asciiLowerSliceGo(boundedHTML)}
	if s.hasInstructionInInertBlock("template") || s.hasInstructionInInertBlock("noscript") {
		return true
	}
	s.openTags = make([]openTagSpan, 0, min(131072, len(s.raw)/24+8))
	for pos, ok := 0, true; ok; {
		pos, ok = s.scanTag(pos)
	}
	s.collectHiddenClasses()
	hidden, attributeTexts := s.hiddenRanges()
	if len(attributeTexts) > 0 && matchesAttributeInjection(attributeTexts) {
		return true
	}
	return len(hidden) > 0 && matchesHiddenSubtreeInjectionPIGo(stripTagsForHiddenScan(s.textOf(hidden)))
}

// collectHiddenClasses gathers the class names that hide an element: the common ones and those of the page's own CSS.
func (s *hiddenTextScan) collectHiddenClasses() {
	s.hiddenClasses = map[string]bool{
		"sr-only":            true,
		"visually-hidden":    true,
		"screen-reader-text": true,
		"hidden":             true,
		"d-none":             true,
	}
	if !strings.Contains(s.lower, "<style") {
		return
	}
	replaceHtmlTagBlocksLinearSliceGo(s.raw, "style", maxPromptInjectionScanBytesPIGo, nil, func(_, _, css string) string {
		css = normalizeCssStyleForHiddenCheckPIGo(truncateValidUTF8SliceGo(css, 65536))
		for _, m := range cssClassRuleRePIGo.FindAllStringSubmatch(css, -1) {
			if hiddenStyleTokenRePIGo.MatchString(m[2]) {
				s.hiddenClasses[asciiLowerSliceGo(m[1])] = true
			}
		}
		return ""
	})
}

func (s *hiddenTextScan) hasInstructionInInertBlock(tag string) bool {
	if !strings.Contains(s.lower, "<"+tag) {
		return false
	}
	found := false
	replaceHtmlTagBlocksLinearSliceGo(s.raw, tag, maxPromptInjectionScanBytesPIGo, nil, func(_, _, inner string) string {
		if !found && matchesHiddenSubtreeInjectionPIGo(truncateValidUTF8SliceGo(inner, 8192)) {
			found = true
		}
		return ""
	})
	return found
}

// scanTag records the first tag at or after pos and returns the offset to continue from. ok is false at the end.
func (s *hiddenTextScan) scanTag(pos int) (next int, ok bool) {
	n := len(s.raw)
	rel := strings.IndexByte(s.raw[pos:], '<')
	if rel < 0 || pos+rel+1 >= n {
		return 0, false
	}
	lt := pos + rel
	nameStart := lt + 1
	first := s.raw[nameStart]
	if first == '!' || first == '?' {
		if nameStart+1 >= n {
			return 0, false
		}
		end := strings.IndexByte(s.raw[nameStart+1:], '>')
		if end < 0 {
			return 0, false
		}
		return nameStart + 1 + end + 1, true
	}
	isClosing := first == '/'
	if isClosing {
		nameStart++
		if nameStart >= n {
			return 0, false
		}
	}
	nameEnd := s.tagNameEnd(nameStart)
	switch {
	case nameEnd < 0:
		return lt + 1, true
	case isClosing:
		return s.recordClosingTag(lt, nameStart, nameEnd)
	case nameEnd < n && s.raw[nameEnd] == '>':
		return nameEnd + 1, true // no attributes, so nothing here can hide it
	}
	return s.recordOpenTag(lt, nameStart, nameEnd)
}

// tagNameEnd returns the end of the tag name at start, or -1 when no tag name stands there.
func (s *hiddenTextScan) tagNameEnd(start int) int {
	if c := s.lower[start]; c < 'a' || c > 'z' {
		return -1
	}
	end := start + 1
	for end < len(s.lower) {
		c := s.lower[end]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != ':' {
			break
		}
		end++
	}
	if end < len(s.raw) {
		switch s.raw[end] {
		case '>', '/', ' ', '\t', '\n', '\r', '\f':
		default:
			return -1
		}
	}
	return end
}

func (s *hiddenTextScan) recordClosingTag(lt, nameStart, nameEnd int) (next int, ok bool) {
	rel := strings.IndexByte(s.raw[nameEnd:], '>')
	if rel < 0 {
		return 0, false
	}
	name := s.lower[nameStart:nameEnd]
	if s.firstClose == nil {
		s.firstClose = make(map[string]int)
	}
	if _, exists := s.firstClose[name]; !exists {
		s.firstClose[name] = lt
	} else {
		if s.laterCloses == nil {
			s.laterCloses = make(map[string][]int)
		}
		s.laterCloses[name] = append(s.laterCloses[name], lt)
	}
	return nameEnd + rel + 1, true
}

func (s *hiddenTextScan) recordOpenTag(lt, nameStart, nameEnd int) (next int, ok bool) {
	gt, unclosed := s.openTagEnd(nameEnd)
	if gt < 0 {
		// Read the same tag again without the quote that never closes.
		switch unclosed {
		case '"':
			s.doubleQuoteUnclosed = true
			return lt, true
		case '\'':
			s.singleQuoteUnclosed = true
			return lt, true
		}
		return 0, false
	}
	tag := openTagSpan{
		nameStart:      int32(nameStart),
		nameEnd:        int32(nameEnd),
		attrEnd:        int32(gt),
		end:            int32(gt + 1),
		immediateClose: -1,
	}
	if gt > nameEnd && s.raw[gt-1] == '/' {
		tag.isSelfClosing = true
		tag.attrEnd--
	}
	if tag.attrEnd <= tag.nameEnd {
		return gt + 1, true
	}
	next = gt + 1
	if !tag.isSelfClosing {
		if closeAt := s.closeAfterShortText(gt+1, nameStart, nameEnd); closeAt >= 0 {
			tag.immediateClose = int32(closeAt)
			next = closeAt + len("</>") + nameEnd - nameStart
		}
	}
	s.openTags = append(s.openTags, tag)
	return next, true
}

// openTagEnd returns the offset of the '>' that ends the tag, or -1 and the quote that was still open.
func (s *hiddenTextScan) openTagEnd(from int) (gt int, unclosed byte) {
	var quote byte
	for j := from; j < len(s.raw); j++ {
		c := s.raw[j]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' && !s.doubleQuoteUnclosed && htmlquote.OpensValue(s.raw, j),
			c == '\'' && !s.singleQuoteUnclosed && htmlquote.OpensValue(s.raw, j):
			quote = c
		case c == '>':
			return j, 0
		}
	}
	return -1, quote
}

// closeAfterShortText returns the offset of the matching closing tag when it is the next tag and near, else -1. Pages
// with thousands of small hidden elements then need no lookup by name.
func (s *hiddenTextScan) closeAfterShortText(from, nameStart, nameEnd int) int {
	const maxText = 257
	rel := strings.IndexByte(s.raw[from:min(len(s.raw), from+maxText)], '<')
	if rel < 0 {
		return -1
	}
	lt := from + rel
	nameAt := lt + len("</")
	gt := nameAt + nameEnd - nameStart
	if gt < len(s.raw) && s.raw[lt+1] == '/' && s.raw[gt] == '>' && s.lower[nameAt:gt] == s.lower[nameStart:nameEnd] {
		return lt
	}
	return -1
}

// hiddenRanges returns the contents of all hidden elements, with overlapping ones merged, and the alt and title texts.
func (s *hiddenTextScan) hiddenRanges() (ranges [][2]int32, attributeTexts []string) {
	ranges = make([][2]int32, 0, min(131072, len(s.openTags)))
	for i := range s.openTags {
		tag := &s.openTags[i]
		hidden, text := s.readAttributes(tag)
		if text != "" {
			attributeTexts = append(attributeTexts, text)
		}
		if !hidden {
			continue
		}
		start, end := tag.end, int32(s.contentEnd(tag))
		if end <= start {
			continue
		}
		if last := len(ranges) - 1; last >= 0 && start <= ranges[last][1] {
			ranges[last][1] = max(ranges[last][1], end)
		} else {
			ranges = append(ranges, [2]int32{start, end})
		}
	}
	return ranges, attributeTexts
}

// readAttributes reports whether the tag hides its content, and returns its alt and title text.
func (s *hiddenTextScan) readAttributes(tag *openTagSpan) (hidden bool, text string) {
	start, end := int(tag.nameEnd), int(tag.attrEnd)
	for start < end && isASCIIWhitespaceByte(s.lower[start]) {
		start++
	}
	for end > start && isASCIIWhitespaceByte(s.lower[end-1]) {
		end--
	}
	lower := s.lower[start:end]
	// A lone hidden attribute is common enough to answer without a parse.
	if lower == "hidden" || lower == `hidden=""` || lower == `hidden=''` {
		return !tag.isSelfClosing, ""
	}
	if !strings.Contains(lower, "hidden") &&
		!strings.Contains(lower, "style") &&
		!strings.Contains(lower, "class") &&
		!strings.Contains(lower, "alt") &&
		!strings.Contains(lower, "title") {
		return false, ""
	}
	attrs := parseOpenTagAttributesSliceGo(s.raw[start:end])
	if attrs["alt"] != "" || attrs["title"] != "" {
		text = strings.TrimSpace(attrs["alt"] + " " + attrs["title"])
	}
	return !tag.isSelfClosing && s.isHidden(attrs), text
}

func (s *hiddenTextScan) isHidden(attrs map[string]string) bool {
	if _, ok := attrs["hidden"]; ok {
		return true
	}
	if asciiLowerSliceGo(strings.TrimSpace(attrs["aria-hidden"])) == "true" {
		return true
	}
	for _, class := range strings.Fields(asciiLowerSliceGo(attrs["class"])) {
		if s.hiddenClasses[class] {
			return true
		}
	}
	if attrs["style"] == "" {
		return false
	}
	style := normalizeCssStyleForHiddenCheckPIGo(attrs["style"])
	return style != "" && hiddenStyleTokenRePIGo.MatchString(style)
}

// contentEnd returns where the content of a hidden element ends. Without a closing tag nearby it takes the next 8 KiB.
func (s *hiddenTextScan) contentEnd(tag *openTagSpan) int {
	const maxContent, maxWithoutClose = 16384, 8192
	start := int(tag.end)
	closeAt := int(tag.immediateClose)
	if closeAt < 0 {
		closeAt = s.nextClose(s.lower[tag.nameStart:tag.nameEnd], start)
	}
	if closeAt >= 0 && closeAt <= min(len(s.raw), start+maxContent) {
		return closeAt
	}
	return min(len(s.raw), start+maxWithoutClose)
}

// nextClose returns the first closing tag of that name at or after from, or -1. Callers ask with rising offsets, so a
// cursor per name keeps the whole page linear.
func (s *hiddenTextScan) nextClose(name string, from int) int {
	first, ok := s.firstClose[name]
	if !ok {
		return -1
	}
	if first >= from {
		return first
	}
	later := s.laterCloses[name]
	if len(later) == 0 {
		return -1
	}
	if s.closeCursor == nil {
		s.closeCursor = make(map[string]int)
	}
	cur := s.closeCursor[name]
	for cur < len(later) && later[cur] < from {
		cur++
	}
	s.closeCursor[name] = cur
	if cur == len(later) {
		return -1
	}
	return later[cur]
}

// textOf joins the ranges with a full stop between them, so that no phrase spans two elements.
func (s *hiddenTextScan) textOf(ranges [][2]int32) string {
	if len(ranges) == 1 {
		return truncateValidUTF8SliceGo(s.raw[ranges[0][0]:ranges[0][1]], maxPromptInjectionScanBytesPIGo)
	}
	const separator = "\n.\n"
	size := 0
	for _, r := range ranges {
		size += int(r[1]-r[0]) + len(separator)
	}
	var sb strings.Builder
	sb.Grow(min(size, maxPromptInjectionScanBytesPIGo))
	for i, r := range ranges {
		if sb.Len() >= maxPromptInjectionScanBytesPIGo {
			break
		}
		if i > 0 {
			sb.WriteString(separator)
		}
		sb.WriteString(s.raw[r[0]:r[1]])
	}
	return truncateValidUTF8SliceGo(sb.String(), maxPromptInjectionScanBytesPIGo)
}

func stripTagsForHiddenScan(text string) string {
	if strings.IndexByte(text, '<') < 0 {
		return text
	}
	if strings.IndexByte(text, '"') < 0 &&
		strings.IndexByte(text, '\'') < 0 &&
		!strings.Contains(text, "<!") &&
		!strings.Contains(text, "<?") {
		return stripSimpleQuoteFreeTagsToSpacePIGo(text)
	}
	return stripHtmlTagsQuoteAwareLinearSliceGo(text, " ", maxPromptInjectionScanBytesPIGo)
}

// matchesAttributeInjection checks alt and title texts against every injection pattern.
func matchesAttributeInjection(texts []string) bool {
	joined := truncateValidUTF8SliceGo(strings.Join(texts, "\n.\n"), maxPromptInjectionScanBytesPIGo)
	spaced := makeVariantPIGo(normalizeProseForInjectionScanPIGo(joined))
	words := makeVariantPIGo(toWordStreamLinearPIGo(spaced.raw))
	collapsed := variantOrSame(collapseSpacedSingleLettersLinearPIGo(words.raw), words)
	for i := range injectionPatternsPIGo {
		pat := &injectionPatternsPIGo[i]
		if matchRegexBoundedByKeywordsPIGo(pat.re, spaced, pat.keywords, pat.requireCh, 512) ||
			matchRegexBoundedByKeywordsPIGo(pat.re, words, pat.keywords, pat.requireCh, 512) ||
			matchRegexBoundedByKeywordsPIGo(pat.compactRe, collapsed, pat.keywords, pat.requireCh, 512) {
			return true
		}
	}
	return false
}
