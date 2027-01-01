package extract

import "strings"

// A Markdown reader pairs backticks after it has split the text into blocks, table cells and links, and readers differ
// in how they do that. The sanitizer does not know which reader comes next, so it keeps a `<` raw only where every
// reader finds the same code spans: in a chunk (the text between blank lines) in which each line, and each table cell
// of a line, pairs all of its own backtick runs, and nothing lets a reader take a backtick for something else: a link
// destination, title or label, a definition, or a bare address.

// codeSpanRange is the content of one inline code span: the bytes between its opening and closing backtick runs.
type codeSpanRange struct{ openEnd, closeStart int }

// chunkCodeSpans is what one pass over a chunk finds.
type chunkCodeSpans struct {
	spans []codeSpanRange
	// unpaired: a line or table cell has a backtick run with no partner in it, or one that readers may not take alike.
	unpaired bool
	// inLinkTail: a backtick may belong to a link destination, title or label, which a reader takes whole.
	inLinkTail bool
}

func (c chunkCodeSpans) sameForEveryReader() bool {
	return !c.unpaired && !c.inLinkTail && len(c.spans) > 0
}

// scanChunkCodeSpans pairs the backtick runs of a chunk by the CommonMark rule (a run opens a span that the next run of
// the same length closes), one line and one table cell at a time. It reads the chunk once.
func scanChunkCodeSpans(chunk string) chunkCodeSpans {
	var res chunkCodeSpans
	const (
		tailNone  = 0
		tailParen = 1 // after "](", up to the ")"
		tailLabel = 2 // after "][", up to the "]"
	)
	tail := tailNone
	afterComplexTail := false // a link tail with a title, nested brackets or a line break: its end is not known
	openLen, openEnd := 0, 0  // the backtick run that waits for its partner in this cell
	wordHasURL := false       // a bare URL outside a span takes the characters up to the next space, backticks included
	// Some readers take `[label]` whole when the label is defined, whatever backticks it holds, so a `[...]` must not
	// start outside a span and end inside one, or the other way round.
	openBrackets := 0      // `[` outside a span that wait for their `]`
	spanInBracket := false // the waiting run opened after such a `[`
	spanBrackets := 0      // `[` inside the waiting run's span that wait for their `]`
	lineStart := true
	lineMayBeDefinition, lineIsDefinition, lineHasTick := false, false, false
	n := len(chunk)
	for i := 0; i < n; {
		c := chunk[i]
		if lineStart {
			lineStart = false
			j := i
			for j < n && j-i < 3 && chunk[j] == ' ' {
				j++
			}
			lineMayBeDefinition = j < n && chunk[j] == '['
			lineIsDefinition, lineHasTick = false, false
		}
		switch c {
		case '\n', '\r':
			if openLen != 0 {
				res.unpaired = true
				openLen = 0
			}
			if tail != tailNone {
				tail = tailNone
				afterComplexTail = true
			}
			wordHasURL = false
			lineStart = true
			i++
			continue
		case '|':
			if openLen != 0 {
				res.unpaired = true
				openLen = 0
			}
		case ' ', '\t':
			wordHasURL = false
		case '[':
			if openLen != 0 {
				spanBrackets++
			} else {
				openBrackets++
			}
		case ']':
			switch {
			case openLen == 0:
				if openBrackets > 0 && chunk[i-1] != '\\' {
					openBrackets--
				}
			case spanInBracket:
				res.unpaired = true
			case spanBrackets > 0:
				spanBrackets--
			}
		case ':':
			if openLen == 0 && strings.HasPrefix(chunk[i:], "://") {
				wordHasURL = true
			}
		case 'w', 'W':
			if openLen == 0 && i+3 < n && (chunk[i+1]|0x20) == 'w' && (chunk[i+2]|0x20) == 'w' && chunk[i+3] == '.' {
				wordHasURL = true
			}
		case '`':
			end := i + 1
			for end < n && chunk[end] == '`' {
				end++
			}
			lineHasTick = true
			if tail != tailNone || afterComplexTail || lineIsDefinition {
				res.inLinkTail = true
				return res
			}
			if wordHasURL {
				res.unpaired = true
			}
			if i > 0 && chunk[i-1] == '\\' {
				// Outside a span an odd number of backslashes makes the first backtick literal. Only the plain
				// case, one escaped backtick, is read here; a longer run or a backslash inside a span is not.
				backslashes := 0
				for k := i - 1; k >= 0 && chunk[k] == '\\'; k-- {
					backslashes++
				}
				if openLen != 0 || (backslashes%2 == 1 && end-i > 1) {
					res.unpaired = true
				}
				if backslashes%2 == 1 {
					i = end
					continue
				}
			}
			switch {
			case openLen == 0:
				openLen, openEnd = end-i, end
				spanInBracket, spanBrackets = openBrackets > 0, 0
			case end-i != openLen: // a run of another length is text of the span
			case spanBrackets > 0:
				res.unpaired = true
				openLen = 0
			default:
				res.spans = append(res.spans, codeSpanRange{openEnd: openEnd, closeStart: i})
				openLen = 0
			}
			i = end
			continue
		}
		switch tail {
		case tailParen:
			switch c {
			case ')':
				tail = tailNone
			case '"', '\'', '(', '<', '\\':
				tail = tailNone
				afterComplexTail = true
			}
		case tailLabel:
			switch c {
			case ']':
				tail = tailNone
			case '[', '\\':
				tail = tailNone
				afterComplexTail = true
			}
		default:
			if c == ']' && i+1 < n {
				switch chunk[i+1] {
				case '(':
					tail = tailParen
					i++
				case '[':
					tail = tailLabel
					i++
				case ':':
					if lineMayBeDefinition {
						lineIsDefinition = true
						if lineHasTick {
							res.inLinkTail = true
							return res
						}
					}
				}
			}
		}
		i++
	}
	if openLen != 0 {
		res.unpaired = true
	}
	return res
}

// escapeResidualLtPreservingCodeSpansLinear escapes every `<` except those inside inline code spans that every Markdown
// reader pairs the same way (see scanChunkCodeSpans). A chunk with a blockquote, comment, fence marker, unpaired run,
// backslash before a run, or backtick near a link destination, title or definition has every `<` escaped.
func escapeResidualLtPreservingCodeSpansLinear(prose string, allowPdfPageMarkers bool) string {
	return escapeResidualLtInChunks(prose, allowPdfPageMarkers, false, false)
}

// escapeResidualLtInChunks is escapeResidualLtPreservingCodeSpansLinear for text that may be cut out of a longer one.
// A chunk that the cut goes through is not whole, so its backticks say nothing about the original: every `<` in the
// first chunk (cutFirst) or the last (cutLast) is escaped.
func escapeResidualLtInChunks(prose string, allowPdfPageMarkers, cutFirst, cutLast bool) string {
	if prose == "" || strings.IndexByte(prose, '<') < 0 {
		return prose
	}
	if strings.IndexByte(prose, '`') < 0 {
		return escapeAllResidualLtInProseLinear(prose, allowPdfPageMarkers)
	}
	var out strings.Builder
	out.Grow(len(prose) + 16)
	pos := 0
	n := len(prose)
	for pos < n {
		paraEnd := n
		sepEnd := n
		for i := pos; i < n; i++ {
			if prose[i] != '\n' {
				continue
			}
			j := i + 1
			for j < n && (prose[j] == ' ' || prose[j] == '\t') {
				j++
			}
			if j < n && prose[j] == '\n' {
				paraEnd = i
				sepEnd = j + 1
				break
			}
		}
		chunk := prose[pos:paraEnd]
		if (cutFirst && pos == 0) || (cutLast && sepEnd == n) {
			out.WriteString(escapeAllResidualLtInProseLinear(chunk, allowPdfPageMarkers))
		} else {
			out.WriteString(escapeParagraphLtPreservingCodeSpans(chunk, allowPdfPageMarkers))
		}
		if sepEnd > paraEnd {
			out.WriteString(prose[paraEnd:sepEnd])
		}
		pos = sepEnd
	}
	return out.String()
}

func isParagraphAmbiguousForCodeSpans(para string) bool {
	if strings.Contains(para, "<!--") || strings.Contains(para, "```") || strings.Contains(para, "~~~") {
		return true
	}
	lineStart := 0
	for lineStart <= len(para) {
		rel := strings.IndexByte(para[lineStart:], '\n')
		lineEnd := len(para)
		if rel >= 0 {
			lineEnd = lineStart + rel
		}
		trimmed := strings.TrimLeft(para[lineStart:lineEnd], " \t")
		if strings.HasPrefix(trimmed, ">") {
			return true
		}
		if rel < 0 {
			break
		}
		lineStart = lineEnd + 1
	}
	return false
}

// safeCodeSpansInChunk returns the code spans of a chunk whose `<` may stay raw, or nil.
func safeCodeSpansInChunk(chunk string) []codeSpanRange {
	if strings.IndexByte(chunk, '`') < 0 || isParagraphAmbiguousForCodeSpans(chunk) {
		return nil
	}
	found := scanChunkCodeSpans(chunk)
	if !found.sameForEveryReader() {
		return nil
	}
	return found.spans
}

func escapeParagraphLtPreservingCodeSpans(para string, allowPdfPageMarkers bool) string {
	if strings.IndexByte(para, '<') < 0 {
		return para
	}
	spans := safeCodeSpansInChunk(para)
	if len(spans) == 0 {
		return escapeAllResidualLtInProseLinear(para, allowPdfPageMarkers)
	}
	var sb strings.Builder
	sb.Grow(len(para) + 16)
	cursor := 0
	for _, sp := range spans {
		if sp.openEnd > cursor {
			sb.WriteString(escapeAllResidualLtInProseLinear(para[cursor:sp.openEnd], allowPdfPageMarkers))
		}
		sb.WriteString(para[sp.openEnd:sp.closeStart])
		cursor = sp.closeStart
	}
	if cursor < len(para) {
		sb.WriteString(escapeAllResidualLtInProseLinear(para[cursor:], allowPdfPageMarkers))
	}
	return sb.String()
}
