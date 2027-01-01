package extract

import (
	"sort"
	"strings"
)

// SanitizeMarkdownPageSliceUTF16 is SanitizeMarkdownPageSlice for an offset in UTF-16 code units, as JavaScript counts
// them, and for a caller that passes only the part of the document up to the page's first line. following is the text
// right after the page, as much of it as shows whether a blank line comes next (empty at the end of the document); nil
// when the caller does not know it.
func SanitizeMarkdownPageSliceUTF16(
	rawFullMD string,
	utf16Offset int,
	rawSliceInput string,
	following *string,
	allowPdfPageMarkers bool,
	checkpoints []MarkdownSliceCheckpoint,
) string {
	byteOff := UTF16OffsetToByteOffset(rawFullMD, utf16Offset)
	return sanitizePageOfDocument(rawFullMD, byteOff, rawSliceInput, following, allowPdfPageMarkers, checkpoints)
}

// SanitizeMarkdownPageSlice makes one page of a long document safe to show by itself. rawSliceInput is the page and
// safeOffset the byte offset in rawFullMD where it starts. A page can start inside a code block or in the middle of a
// line, so the document before it decides how its first line is read. A page that starts or ends between two blank
// lines does not show whole code spans there, so every `<` in that part is escaped. checkpoints, in ascending order,
// save reading the document from the start.
func SanitizeMarkdownPageSlice(
	rawFullMD string,
	safeOffset int,
	rawSliceInput string,
	allowPdfPageMarkers bool,
	checkpoints []MarkdownSliceCheckpoint,
) string {
	return sanitizePageOfDocument(rawFullMD, safeOffset, rawSliceInput, nil, allowPdfPageMarkers, checkpoints)
}

func sanitizePageOfDocument(
	rawFullMD string,
	safeOffset int,
	rawSliceInput string,
	following *string,
	allowPdfPageMarkers bool,
	checkpoints []MarkdownSliceCheckpoint,
) string {
	if rawSliceInput == "" {
		return ""
	}
	doc := newSlicedDocument(rawFullMD, safeOffset, checkpoints)
	page := markdownPage{
		text:  doc.text,
		fence: RecognizeMarkdownFencesOptions{Harden: true, PreserveCrLf: true},
	}
	if rawSliceInput != rawFullMD {
		page.text, _ = normalizeSliceLineEndingsSlice(stripHiddenCharacters(rawSliceInput))
	}
	if page.text == "" {
		return ""
	}
	page.cutFirstChunk, page.cutLastChunk = doc.cutsChunksOf(page.text, following)
	if doc.offset > 0 && doc.text != "" {
		page.continueFrom(doc)
	}

	out := page.sanitize(allowPdfPageMarkers)
	if safeOffset > 0 && (page.needsBlankLine || startsWithTopLevelFenceSlice(out)) {
		switch {
		case strings.HasPrefix(out, "\n\n"):
		case strings.HasPrefix(out, "\n"):
			out = "\n" + out
		default:
			out = "\n\n" + out
		}
	}
	return out
}

func stripHiddenCharacters(s string) string {
	return stripInvisibleSmugglingChars(stripAllNulBytesSlice(s))
}

// slicedDocument is the cleaned document that a page comes from.
type slicedDocument struct {
	text        string
	offset      int // where the page starts in text
	checkpoints []MarkdownSliceCheckpoint
}

func newSlicedDocument(raw string, offset int, checkpoints []MarkdownSliceCheckpoint) slicedDocument {
	offset = max(offset, 0)
	visible := stripHiddenCharacters(raw)
	if visible != raw {
		offset = len(stripHiddenCharacters(raw[:min(offset, len(raw))]))
		checkpoints = nil // their positions are those of the raw text
	}
	text, isShorter := normalizeSliceLineEndingsSlice(visible)
	if isShorter {
		before, _ := normalizeSliceLineEndingsSlice(visible[:min(offset, len(visible))])
		offset = len(before)
	}
	return slicedDocument{text: text, offset: min(offset, len(text)), checkpoints: checkpoints}
}

// cutsChunksOf reports whether a page that starts at the document's offset begins, and whether it ends, inside a chunk
// (the text between blank lines). following is the text after the page when the document does not hold it. A page
// whose end is not known counts as cut there.
func (d slicedDocument) cutsChunksOf(page string, following *string) (first, last bool) {
	first = d.offset > 0 && !isChunkBoundary(d.text[:d.offset], page)
	switch {
	case following != nil:
		after, _ := normalizeSliceLineEndingsSlice(stripHiddenCharacters(*following))
		last = !isChunkBoundary(page, after)
	case strings.HasPrefix(d.text[d.offset:], page):
		last = !isChunkBoundary(page, d.text[d.offset+len(page):])
	default:
		last = true
	}
	return first, last
}

// isChunkBoundary reports whether a blank line, or an end of the text, separates before from after.
func isChunkBoundary(before, after string) bool {
	if before == "" || after == "" {
		return true
	}
	newlines := 0
	for i := len(before) - 1; i >= 0 && newlines < 2; i-- {
		switch before[i] {
		case '\n':
			newlines++
		case ' ', '\t', '\r':
		default:
			i = 0
		}
	}
	for i := 0; i < len(after) && newlines < 2; i++ {
		switch after[i] {
		case '\n':
			newlines++
		case ' ', '\t', '\r':
		default:
			i = len(after)
		}
	}
	return newlines >= 2
}

// firstLine returns the position of the line in which the page starts, and the state of the fence recognizer there.
func (d slicedDocument) firstLine() (pos int, state mdFenceRecognizerState) {
	state.prevLineWasASCIIBlank = true
	after := sort.Search(len(d.checkpoints), func(i int) bool { return d.checkpoints[i].Pos > d.offset })
	if after > 0 {
		cp := &d.checkpoints[after-1]
		pos = cp.Pos
		state = fromExportedFenceStateSlice(&MarkdownFenceRecognizerState{
			InFence:               cp.InFence,
			FenceChar:             cp.FenceChar,
			FenceLen:              cp.FenceLen,
			EffectiveFenceLen:     max(cp.FenceLen, cp.EffectiveFenceLen),
			PrevLineWasAsciiBlank: cp.PrevLineWasAsciiBlank || !cp.PrevLineWasParagraph,
			PossiblyInList:        cp.PossiblyInList || cp.ActiveListIndent > 0,
			EscapedUntrusted:      cp.EscapedUntrusted,
		})
	}
	for {
		length := strings.IndexByte(d.text[pos:], '\n')
		if length < 0 || pos+length >= d.offset {
			return pos, state
		}
		stepCanonicalMarkdownFenceLine(strings.TrimSuffix(d.text[pos:pos+length], "\r"), &state, true)
		pos += length + 1
	}
}

// markdownPage is a page on its way to becoming safe.
type markdownPage struct {
	text           string
	fence          RecognizeMarkdownFencesOptions // how the page starts: in prose or in a code block
	needsBlankLine bool                           // what comes before the page must not run into its first line
	cutFirstChunk  bool                           // the page starts inside a chunk of the document
	cutLastChunk   bool                           // the page ends inside a chunk of the document
}

// continueFrom sets how the page starts and changes the rest of a broken line so that it reads as it did in doc.
func (p *markdownPage) continueFrom(doc slicedDocument) {
	lineStart, state := doc.firstLine()
	line, _, _ := strings.Cut(doc.text[lineStart:], "\n")
	lineEnd := lineStart + len(line)
	line, hasCR := strings.CutSuffix(line, "\r")

	before := toExportedFenceStateSlice(state)
	step := stepCanonicalMarkdownFenceLine(line, &state, true)
	after := toExportedFenceStateSlice(state)
	reopened := &ReopenedMarkdownFence{
		Ch:           string(state.fenceChar),
		Len:          state.fenceLen,
		EffectiveLen: max(state.fenceLen, state.effectiveFenceLen),
	}
	head, rest := p.text, ""
	if nl := strings.IndexByte(p.text, '\n'); nl >= 0 {
		head, rest = p.text[:nl], p.text[nl:]
	}
	isAtLineStart := doc.offset == lineStart
	isAtLineEnd := (doc.offset == lineEnd && strings.HasPrefix(p.text, "\n")) ||
		(hasCR && doc.offset == lineEnd-1 && strings.HasPrefix(p.text, "\r\n"))

	switch {
	case step.kind == fenceStepOpenTrusted:
		p.needsBlankLine = true
		if isAtLineStart {
			p.fence.InitialState = &before
		} else if rest != "" {
			p.text = rest[1:]
			p.fence.InitialReopenedFence = reopened
		} else {
			fence := strings.Repeat(reopened.Ch, reopened.EffectiveLen)
			p.text = "\n" + fence + "\n" + fence
		}
	case step.kind == fenceStepCloseTrusted:
		p.needsBlankLine = true
		p.text = escapeLeadingTicksOrTildesSlice(head, 1) + rest
		p.startAfterLine(after)
	case before.InFence && step.kind == fenceStepInTrusted:
		p.needsBlankLine = true
		p.fence.InitialReopenedFence = reopened
	case isAtLineStart:
		p.fence.InitialState = &before
	case isAtLineEnd:
		p.startAfterLine(after)
	default:
		body, hasCR := strings.CutSuffix(head, "\r")
		body = escapeMidLineProseSliceHeadSlice(body)
		if hasCR {
			body += "\r"
		}
		p.text = body + rest
		p.startAfterLine(after)
	}
}

func (p *markdownPage) startAfterLine(state MarkdownFenceRecognizerState) {
	p.fence.InitialState = &state
	p.fence.SkipLeadingSeparatorEmptyLine = true
}

func (p *markdownPage) sanitize(allowPdfPageMarkers bool) string {
	_, segments := RecognizeAndHardenMarkdownFences(p.text, p.fence)
	p.fence.InitialReopenedFence = nil // the text has its opening fence from here on

	// Sanitize before closing a cut-off trailing inline code span so `<` inside the
	// truncated span is escaped fail-closed before closeCodeSpan appends the missing backticks.
	out := p.sanitizeSegments(segments, allowPdfPageMarkers)
	_, segments = RecognizeAndHardenMarkdownFences(out, p.fence)
	last := len(segments) - 1
	if last >= 0 && last%2 == 0 { // the page ends in prose
		if closed := closeCodeSpan(segments[last]); closed != segments[last] {
			segments[last] = closed
			_, segments = RecognizeAndHardenMarkdownFences(strings.Join(segments, ""), p.fence)
			out = p.sanitizeSegments(segments, allowPdfPageMarkers)
			if strings.Contains(out, "```") || strings.Contains(out, "~~~") {
				_, segments = RecognizeAndHardenMarkdownFences(out, p.fence)
				out = p.sanitizeSegments(segments, allowPdfPageMarkers)
			}
			return out
		}
	}
	if strings.Contains(out, "```") || strings.Contains(out, "~~~") {
		// Sanitizing the prose can make or break a fence.
		_, segments = RecognizeAndHardenMarkdownFences(out, p.fence)
		out = p.sanitizeSegments(segments, allowPdfPageMarkers)
	}
	return out
}

// closeCodeSpan adds the missing end of a code span that the page cuts in two.
func closeCodeSpan(prose string) string {
	if strings.IndexByte(prose, '`') < 0 {
		return prose
	}
	ticks := openCodeSpanTicks(prose[findLastBlankParagraphStartSlice(prose):])
	if ticks == 0 {
		return prose
	}
	end := trailingBlankLinesStart(prose)
	closing := strings.Repeat("`", ticks)
	if strings.HasSuffix(prose[:end], "`") {
		closing = " " + closing
	}
	return prose[:end] + closing + prose[end:]
}

// openCodeSpanTicks returns how many backticks start the code span that has no end in the paragraph, or 0.
func openCodeSpanTicks(paragraph string) int {
	hasBackslash := strings.IndexByte(paragraph, '\\') >= 0
	pos := 0
	for {
		start, end := nextBacktickRun(paragraph, pos)
		if start < 0 {
			return 0
		}
		if hasBackslash && isBackslashEscapedAt(paragraph, start) {
			pos = start + 1
			continue
		}
		ticks := end - start
		for pos = end; ; {
			start, end = nextBacktickRun(paragraph, pos)
			if start < 0 {
				return ticks
			}
			pos = end
			if end-start == ticks {
				break
			}
		}
	}
}

func nextBacktickRun(s string, pos int) (start, end int) {
	offset := strings.IndexByte(s[pos:], '`')
	if offset < 0 {
		return -1, -1
	}
	start = pos + offset
	end = start + 1
	for end < len(s) && s[end] == '`' {
		end++
	}
	return start, end
}

func trailingBlankLinesStart(s string) int {
	end := len(s)
	for {
		line := strings.TrimRight(s[:end], " \t")
		if !strings.HasSuffix(line, "\n") && !strings.HasSuffix(line, "\r") {
			return end
		}
		end = len(line) - 1
	}
}

func stripAllNulBytesSlice(s string) string {
	if strings.IndexByte(s, 0) < 0 {
		return s
	}
	return strings.ReplaceAll(s, "\x00", "")
}

func escapeLeadingTicksOrTildesSlice(head string, minRun int) string {
	i := 0
	for i < len(head) && (head[i] == ' ' || head[i] == '\t') {
		i++
	}
	if i >= len(head) || (head[i] != '`' && head[i] != '~') {
		return head
	}
	ch := head[i]
	j := i
	for j < len(head) && head[j] == ch {
		j++
	}
	runLen := j - i
	if runLen < minRun {
		return head
	}
	var sb strings.Builder
	sb.Grow(len(head) + runLen)
	sb.WriteString(head[:i])
	for k := 0; k < runLen; k++ {
		sb.WriteByte('\\')
		sb.WriteByte(ch)
	}
	sb.WriteString(head[j:])
	return sb.String()
}

func escapeMidLineProseSliceHeadSlice(firstHeadBody string) string {
	escapedBody := escapeLeadingTicksOrTildesSlice(firstHeadBody, 3)

	// Escape `^([ \t]*)(?:([-+*])|(\d{1,9})([.)]))(?=[ \t]|$)`
	ws := 0
	for ws < len(escapedBody) && (escapedBody[ws] == ' ' || escapedBody[ws] == '\t') {
		ws++
	}
	if ws < len(escapedBody) {
		c := escapedBody[ws]
		if (c == '-' || c == '+' || c == '*') && (ws+1 == len(escapedBody) || escapedBody[ws+1] == ' ' || escapedBody[ws+1] == '\t') {
			escapedBody = escapedBody[:ws] + `\` + escapedBody[ws:]
		} else if c >= '0' && c <= '9' {
			d := ws
			for d < len(escapedBody) && d-ws < 9 && escapedBody[d] >= '0' && escapedBody[d] <= '9' {
				d++
			}
			if d > ws && d < len(escapedBody) && (escapedBody[d] == '.' || escapedBody[d] == ')') &&
				(d+1 == len(escapedBody) || escapedBody[d+1] == ' ' || escapedBody[d+1] == '\t') {
				escapedBody = escapedBody[:d] + `\` + escapedBody[d:]
			}
		}
	}

	ws = 0
	for ws < len(escapedBody) && (escapedBody[ws] == ' ' || escapedBody[ws] == '\t') {
		ws++
	}
	if ws < len(escapedBody) && escapedBody[ws] == '>' {
		escapedBody = escapedBody[:ws] + `\>` + escapedBody[ws+1:]
	}

	// Escape `^ {0,3}(?=\[)` unclosed bracket or empty reference definition
	sp := 0
	for sp < len(escapedBody) && sp < 4 && escapedBody[sp] == ' ' {
		sp++
	}
	if sp <= 3 && sp < len(escapedBody) && escapedBody[sp] == '[' {
		bIdx := sp
		tail := escapedBody[bIdx:]
		qLimit := minIntSlice(len(tail), 1024)
		closeIdx := -1
		for q := 1; q < qLimit; q++ {
			qc := tail[q]
			if qc == '\\' {
				q++
				continue
			}
			if qc == ']' {
				closeIdx = q
				break
			}
		}
		if closeIdx < 0 && len(tail) < 1024 {
			escapedBody = escapedBody[:bIdx] + `\` + tail
		} else if closeIdx >= 0 && closeIdx+1 < len(tail) && tail[closeIdx+1] == ':' && isAsciiSpaceOrTabOnlySlice(tail, closeIdx+2, len(tail)) {
			escapedBody = escapedBody[:bIdx] + tail[:closeIdx+1] + `\` + tail[closeIdx+1:]
		}
	}
	return escapedBody
}

func findLastBlankParagraphStartSlice(s string) int {
	tailParaStart := 0
	pos := 0
	n := len(s)
	for pos < n {
		rel := strings.IndexByte(s[pos:], '\n')
		if rel < 0 {
			break
		}
		nl1 := pos + rel
		p := nl1 + 1
		for p < n && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		if p < n && s[p] == '\r' && p+1 < n && s[p+1] == '\n' {
			tailParaStart = p + 2
			pos = p + 2
			continue
		}
		if p < n && s[p] == '\n' {
			tailParaStart = p + 1
			pos = p + 1
			continue
		}
		pos = nl1 + 1
	}
	return tailParaStart
}

func startsWithTopLevelFenceSlice(s string) bool {
	p := 0
	for p < len(s) && p < 4 && (s[p] == ' ' || s[p] == '\t') {
		p++
	}
	if p > 3 || p+3 > len(s) {
		return false
	}
	ch := s[p]
	if ch != '`' && ch != '~' {
		return false
	}
	return s[p+1] == ch && s[p+2] == ch
}

// HasSyntheticFences reports whether page sanitization inserted synthetic fenced-code delimiters
// (closing an unclosed fence at the end of a page or reopening a fence at the start of a continuation page).
func HasSyntheticFences(rawSlice, sanitized string) bool {
	if sanitized == rawSlice {
		return false
	}
	return countMarkdownFenceLines(sanitized) > countMarkdownFenceLines(rawSlice)
}

func countMarkdownFenceLines(s string) int {
	count := 0
	for start := 0; start <= len(s); {
		rel := strings.IndexByte(s[start:], '\n')
		end := len(s)
		if rel >= 0 {
			end = start + rel
		}
		p := start
		for p < end && p-start < 3 && s[p] == ' ' {
			p++
		}
		if p+3 <= end && (s[p] == '`' || s[p] == '~') && s[p+1] == s[p] && s[p+2] == s[p] {
			count++
		}
		if rel < 0 {
			break
		}
		start = end + 1
	}
	return count
}

// sanitizeSegments cleans the prose segments (the even ones) of a page and leaves its code blocks as they are.
func (p *markdownPage) sanitizeSegments(segs []string, allowPdfPageMarkers bool) string {
	var sb strings.Builder
	total := 0
	for _, s := range segs {
		total += len(s)
	}
	sb.Grow(total)
	for idx, seg := range segs {
		if idx%2 == 1 {
			sb.WriteString(seg)
			continue
		}
		cleanProse := stripInvisibleSmugglingChars(seg)
		cleanProse = escapeGfmTaskListCheckboxesLinear(cleanProse)
		cleanProse = neutralizeAllUnsafeMarkdownLinksLinear(cleanProse)
		cleanProse = escapeResidualLtInChunks(cleanProse, allowPdfPageMarkers,
			p.cutFirstChunk && idx == 0, p.cutLastChunk && idx == len(segs)-1)
		sb.WriteString(cleanProse)
	}
	return sb.String()
}
