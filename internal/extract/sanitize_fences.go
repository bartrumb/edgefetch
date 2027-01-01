// CommonMark and GFM fenced code-block recognition and hardening, container prefix scanning,
// backtick code-span parsing, bare-URL detaching, and inline code stashing.
package extract

import (
	"strconv"
	"strings"
)

func scanContainerPrefixLinear(raw string) (prefixLen int, risky bool) {
	i := 0
	col := 0
	dashMismatch := -2
	starMismatch := -2
	for {
		runStartCol := col
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t') {
			if raw[i] == '\t' {
				col += 4 - (col % 4)
				risky = true
			} else {
				col++
			}
			i++
		}
		if col-runStartCol >= 4 {
			risky = true
		}
		if i >= len(raw) {
			break
		}
		c := raw[i]
		if c == '>' {
			risky = true
			i++
			col++
			continue
		}
		if (c == '-' || c == '*' || c == '+') && (i+1 >= len(raw) || raw[i+1] == ' ' || raw[i+1] == '\t') {
			isThematic := false
			relCols := col - runStartCol
			if i+1 < len(raw) && relCols <= 3 && (c == '-' || c == '*') {
				if c == '-' {
					if dashMismatch < i {
						dashMismatch = findThematicBreakMismatch(raw, relCols, i, '-')
					}
					isThematic = dashMismatch == -1
				} else {
					if starMismatch < i {
						starMismatch = findThematicBreakMismatch(raw, relCols, i, '*')
					}
					isThematic = starMismatch == -1
				}
			}
			if !isThematic {
				risky = true
				i++
				col++
				if i >= len(raw) {
					break
				}
				continue
			}
		}
		if c >= '0' && c <= '9' {
			j := i
			for j < len(raw) && j-i < 9 && raw[j] >= '0' && raw[j] <= '9' {
				j++
			}
			if j < len(raw) && (raw[j] == '.' || raw[j] == ')') && (j+1 >= len(raw) || raw[j+1] == ' ' || raw[j+1] == '\t') {
				risky = true
				col += j + 1 - i
				i = j + 1
				if i >= len(raw) {
					break
				}
				continue
			}
		}
		break
	}
	return i, risky
}

func scanContainerPrefixFlagsLinear(raw string) (prefixLen int, hasBlockquote bool, hasListMarker bool) {
	i := 0
	pCol := 0
	dashMismatch := -2
	starMismatch := -2
	for {
		runStartCol := pCol
		for i < len(raw) {
			ch := raw[i]
			if ch == ' ' {
				pCol++
				i++
			} else if ch == '\t' {
				pCol += 4 - (pCol % 4)
				i++
			} else {
				break
			}
		}
		if i >= len(raw) {
			break
		}
		c := raw[i]
		if c == '>' {
			hasBlockquote = true
			i++
			pCol++
			continue
		}
		if c == '-' || c == '*' || c == '+' {
			if i+1 >= len(raw) {
				hasListMarker = true
				i++
				break
			}
			nx := raw[i+1]
			if nx == ' ' || nx == '\t' {
				isThematic := false
				relCols := pCol - runStartCol
				if relCols <= 3 && (c == '-' || c == '*') {
					if c == '-' {
						if dashMismatch < i {
							dashMismatch = findThematicBreakMismatch(raw, relCols, i, '-')
						}
						isThematic = dashMismatch == -1
					} else {
						if starMismatch < i {
							starMismatch = findThematicBreakMismatch(raw, relCols, i, '*')
						}
						isThematic = starMismatch == -1
					}
				}
				if !isThematic {
					hasListMarker = true
					i++
					pCol++
					continue
				}
			}
		} else if c >= '0' && c <= '9' {
			j := i
			for j < len(raw) && j-i < 9 && raw[j] >= '0' && raw[j] <= '9' {
				j++
			}
			if j < len(raw) && (raw[j] == '.' || raw[j] == ')') {
				if j+1 >= len(raw) || raw[j+1] == ' ' || raw[j+1] == '\t' {
					hasListMarker = true
					pCol += j + 1 - i
					i = j + 1
					continue
				}
			}
		}
		break
	}
	return i, hasBlockquote, hasListMarker
}

func cleanFenceInfoStringLinear(rawInfo string) string {
	if rawInfo == "" {
		return ""
	}
	s := rawInfo
	if len(s) > 200 {
		s = s[:200]
	}
	for {
		idx := strings.Index(s, "theme={")
		if idx < 0 {
			break
		}
		wsStart := idx
		for wsStart > 0 && (s[wsStart-1] == ' ' || s[wsStart-1] == '\t') {
			wsStart--
		}
		closeBrace := strings.IndexByte(s[idx+7:], '}')
		if closeBrace >= 0 {
			s = s[:wsStart] + s[idx+7+closeBrace+1:]
		} else {
			s = s[:wsStart]
		}
	}
	for {
		idx := strings.Index(s, "[[")
		if idx < 0 {
			break
		}
		wsStart := idx
		for wsStart > 0 && (s[wsStart-1] == ' ' || s[wsStart-1] == '\t') {
			wsStart--
		}
		closeBr := strings.Index(s[idx+2:], "]]")
		if closeBr >= 0 {
			s = s[:wsStart] + s[idx+2+closeBr+2:]
		} else {
			s = s[:wsStart]
		}
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		// A `|` would let a reader that looks for tables first take the fence line for a table header.
		if c == '[' || c == ']' || c == '<' || c == '>' || c == '|' {
			continue
		}
		if c == '\t' {
			sb.WriteByte(' ')
			continue
		}
		if c < 32 {
			continue
		}
		sb.WriteByte(c)
	}
	out := stripStandaloneTwoslashToken(sb.String())
	out = strings.TrimRight(out, " \t")
	if len(out) >= 100 {
		// Collapse huge trailing space tail after first word
		p := 0
		for p < len(out) && (out[p] == ' ' || out[p] == '\t') {
			p++
		}
		wStart := p
		for p < len(out) && out[p] != ' ' && out[p] != '\t' && out[p] != '`' && out[p] != '~' && p-wStart <= 64 {
			p++
		}
		if p > wStart && p-wStart <= 64 {
			spStart := p
			for p < len(out) && (out[p] == ' ' || out[p] == '\t') {
				p++
			}
			if p-spStart >= 8 {
				return strings.TrimRight(out[:spStart], " \t")
			}
		}
	}
	return out
}

func stripStandaloneTwoslashToken(s string) string {
	low := asciiLowerExtractString(s)
	if !strings.Contains(low, "twoslash") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	for i < len(s) {
		wsStart := i
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if (wsStart == 0 || i > wsStart) && i+8 <= len(s) && asciiLowerExtractString(s[i:i+8]) == "twoslash" &&
			(i+8 == len(s) || s[i+8] == ' ' || s[i+8] == '\t') {
			i += 8
			continue
		}
		sb.WriteString(s[wsStart:i])
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			sb.WriteByte(s[i])
			i++
		}
	}
	return sb.String()
}

type escapedUntrustedFence struct {
	ch             byte
	length         int
	needBlockquote bool
}

type untrustedFenceState struct {
	ch             byte
	length         int
	minIndent      int
	needBlockquote bool
}

type mdFenceRecognizerState struct {
	inFence               bool
	fenceChar             byte
	fenceLen              int
	effectiveFenceLen     int
	prevLineWasASCIIBlank bool
	possiblyInList        bool
	escapedUntrusted      *escapedUntrustedFence
	untrustedFence        *untrustedFenceState
}

type fenceStepKind uint8

const (
	fenceStepProse fenceStepKind = iota
	fenceStepOpenTrusted
	fenceStepInTrusted
	fenceStepCloseTrusted
)

type fenceStepResult struct {
	kind                   fenceStepKind
	outLine                string
	openedInfo             string
	lengthenedEffectiveLen int
}

// stepCanonicalMarkdownFenceLineGo reads one line and decides whether it opens, continues or closes a fenced code block:
//   - ONLY top-level fences (`0..3` spaces, zero tabs, zero open blockquote or list containers) preceded by a strict
//     ASCII blank line (`^[ \t]*$`) or start of document open a trusted raw fenced code block.
//   - Every fence opened while ANY container (list item or blockquote) is open, tab-indented, `>= 4`-col indented,
//     or not preceded by a blank line / start of document is treated strictly as prose (escaped when `harden == true`).
func stepCanonicalMarkdownFenceLine(raw string, state *mdFenceRecognizerState, harden bool) fenceStepResult {
	if state.inFence {
		pos := 0
		col := 0
		sawTab := false
		for pos < len(raw) {
			ch := raw[pos]
			if ch == ' ' {
				col++
				pos++
			} else if ch == '\t' {
				col += 4 - (col % 4)
				pos++
				sawTab = true
			} else {
				break
			}
		}
		if pos < len(raw) && raw[pos] == state.fenceChar {
			p := pos
			for p < len(raw) && raw[p] == state.fenceChar {
				p++
			}
			runLen := p - pos
			if runLen >= state.fenceLen {
				onlyTrailingWs := isBlankASCIILine(raw[p:])
				if col <= 3 && !sawTab && onlyTrailingWs {
					closeLen := runLen
					if state.effectiveFenceLen > closeLen {
						closeLen = state.effectiveFenceLen
					}
					outLine := raw
					if harden {
						outLine = strings.Repeat(string(state.fenceChar), closeLen)
					}
					state.inFence = false
					state.fenceChar = 0
					state.fenceLen = 0
					state.effectiveFenceLen = 0
					state.prevLineWasASCIIBlank = false
					return fenceStepResult{kind: fenceStepCloseTrusted, outLine: outLine}
				}
				if harden && runLen >= state.effectiveFenceLen {
					state.effectiveFenceLen = runLen + 1
					return fenceStepResult{
						kind:                   fenceStepInTrusted,
						outLine:                raw,
						lengthenedEffectiveLen: state.effectiveFenceLen,
					}
				}
			}
		}
		return fenceStepResult{kind: fenceStepInTrusted, outLine: raw}
	}

	if len(raw) == 0 && state.untrustedFence == nil {
		if state.escapedUntrusted != nil && state.escapedUntrusted.needBlockquote {
			state.escapedUntrusted = nil
		}
		state.prevLineWasASCIIBlank = true
		return fenceStepResult{kind: fenceStepProse, outLine: raw}
	}

	if state.untrustedFence == nil && len(raw) > 0 {
		c0 := raw[0]
		if (c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z') {
			if state.escapedUntrusted != nil && (state.escapedUntrusted.needBlockquote || state.prevLineWasASCIIBlank) {
				state.escapedUntrusted = nil
			}
			if state.prevLineWasASCIIBlank {
				state.possiblyInList = false
			}
			state.prevLineWasASCIIBlank = false
			return fenceStepResult{kind: fenceStepProse, outLine: raw}
		}
	}

	if state.untrustedFence == nil && len(raw) >= 3 && raw[0] == '>' && raw[1] == ' ' {
		c2 := raw[2]
		if (c2 >= 'A' && c2 <= 'Z') || (c2 >= 'a' && c2 <= 'z') {
			state.prevLineWasASCIIBlank = false
			return fenceStepResult{kind: fenceStepProse, outLine: raw}
		}
	}

	pos := 0
	col := 0
	sawTab := false
	for pos < len(raw) {
		ch := raw[pos]
		if ch == ' ' {
			col++
			pos++
		} else if ch == '\t' {
			col += 4 - (col % 4)
			pos++
			sawTab = true
		} else {
			break
		}
	}
	if pos >= len(raw) {
		if state.escapedUntrusted != nil && state.escapedUntrusted.needBlockquote {
			state.escapedUntrusted = nil
		}
		if state.untrustedFence != nil && state.untrustedFence.needBlockquote {
			state.untrustedFence = nil
		}
		if state.untrustedFence == nil {
			state.prevLineWasASCIIBlank = true
		}
		return fenceStepResult{kind: fenceStepProse, outLine: raw}
	}

	prefixLen, hasBlockquote, hasListMarker := scanContainerPrefixFlagsLinear(raw)

	if state.untrustedFence != nil {
		if (state.untrustedFence.needBlockquote && !hasBlockquote) ||
			(!state.untrustedFence.needBlockquote && state.untrustedFence.minIndent > 0 && col < state.untrustedFence.minIndent) {
			state.untrustedFence = nil
		} else {
			uPos := pos
			if prefixLen > uPos {
				uPos = prefixLen
			}
			if uPos < len(raw) && col <= state.untrustedFence.minIndent+3 && raw[uPos] == state.untrustedFence.ch {
				p := uPos
				for p < len(raw) && raw[p] == state.untrustedFence.ch {
					p++
				}
				if p-uPos >= state.untrustedFence.length && isBlankASCIILine(raw[p:]) {
					state.untrustedFence = nil
				}
			}
			state.prevLineWasASCIIBlank = false
			return fenceStepResult{kind: fenceStepProse, outLine: raw}
		}
	}

	if state.escapedUntrusted != nil && state.escapedUntrusted.needBlockquote && !hasBlockquote {
		state.escapedUntrusted = nil
	}

	if state.prevLineWasASCIIBlank && col <= 1 && !hasBlockquote && !hasListMarker {
		state.possiblyInList = false
	}
	if hasListMarker {
		state.possiblyInList = true
	}

	fPos := pos
	if prefixLen > fPos {
		fPos = prefixLen
	}
	if fPos+3 <= len(raw) {
		c0 := raw[fPos]
		if c0 == '`' || c0 == '~' {
			fEnd := fPos + 1
			for fEnd < len(raw) && raw[fEnd] == c0 {
				fEnd++
			}
			fLen := fEnd - fPos
			if fLen >= 3 && !(c0 == '`' && strings.IndexByte(raw[fEnd:], '`') >= 0) {
				onlyTrailingWs := isBlankASCIILine(raw[fEnd:])

				if harden && state.escapedUntrusted != nil && state.escapedUntrusted.ch == c0 && fLen >= state.escapedUntrusted.length && onlyTrailingWs {
					state.escapedUntrusted = nil
					state.prevLineWasASCIIBlank = false
					escapedRun := strings.Repeat(`\`+string(c0), fLen)
					return fenceStepResult{
						kind:    fenceStepProse,
						outLine: raw[:fPos] + escapedRun + raw[fEnd:],
					}
				}

				isTrustedTopLevel := state.prevLineWasASCIIBlank &&
					!sawTab &&
					col <= 3 &&
					fPos == pos &&
					!hasBlockquote &&
					!hasListMarker &&
					!state.possiblyInList

				if isTrustedTopLevel {
					state.escapedUntrusted = nil
					state.inFence = true
					state.fenceChar = c0
					state.fenceLen = fLen
					state.effectiveFenceLen = fLen
					state.prevLineWasASCIIBlank = false
					if harden {
						cleanInfo := cleanFenceInfoStringLinear(raw[fEnd:])
						return fenceStepResult{
							kind:       fenceStepOpenTrusted,
							outLine:    strings.Repeat(string(c0), fLen) + cleanInfo,
							openedInfo: cleanInfo,
						}
					}
					return fenceStepResult{
						kind:       fenceStepOpenTrusted,
						outLine:    raw,
						openedInfo: raw[fEnd:],
					}
				}

				state.prevLineWasASCIIBlank = false
				if harden {
					state.escapedUntrusted = &escapedUntrustedFence{
						ch:             c0,
						length:         fLen,
						needBlockquote: hasBlockquote,
					}
					escapedRun := strings.Repeat(`\`+string(c0), fLen)
					return fenceStepResult{
						kind:    fenceStepProse,
						outLine: raw[:fPos] + escapedRun + raw[fEnd:],
					}
				}
				maxUntrustedCol := 3
				if state.possiblyInList {
					maxUntrustedCol = 7
				}
				if !hasListMarker && (hasBlockquote || col <= maxUntrustedCol) {
					minInd := 0
					if state.possiblyInList && !hasBlockquote {
						minInd = minInt(col, 2)
					}
					state.untrustedFence = &untrustedFenceState{
						ch:             c0,
						length:         fLen,
						minIndent:      minInd,
						needBlockquote: hasBlockquote,
					}
				}
				return fenceStepResult{kind: fenceStepProse, outLine: raw}
			}
		}
	}

	if state.escapedUntrusted != nil && state.prevLineWasASCIIBlank && col == 0 && !hasBlockquote && !hasListMarker {
		state.escapedUntrusted = nil
	}

	if harden {
		checkBracketPos := -1
		if prefixLen > pos {
			checkBracketPos = prefixLen
		} else if col <= 3 {
			checkBracketPos = pos
		}
		if checkBracketPos >= 0 && checkBracketPos < len(raw) && raw[checkBracketPos] == '[' {
			tail := raw[checkBracketPos:]
			qLimit := minInt(len(tail), 1024)
			closeIdx := -1
			for q := 1; q < qLimit; q++ {
				if tail[q] == '\\' {
					q++
					continue
				}
				if tail[q] == ']' {
					closeIdx = q
					break
				}
			}
			if closeIdx < 0 && len(tail) < 1024 {
				state.prevLineWasASCIIBlank = false
				return fenceStepResult{
					kind:    fenceStepProse,
					outLine: raw[:checkBracketPos] + `\` + tail,
				}
			}
			if closeIdx >= 0 && closeIdx+1 < len(tail) && tail[closeIdx+1] == ':' && isBlankASCIILine(tail[closeIdx+2:]) {
				state.prevLineWasASCIIBlank = false
				return fenceStepResult{
					kind:    fenceStepProse,
					outLine: raw[:checkBracketPos] + tail[:closeIdx+1] + `\` + tail[closeIdx+1:],
				}
			}
		}
	}

	state.prevLineWasASCIIBlank = false
	return fenceStepResult{kind: fenceStepProse, outLine: raw}
}

type fenceSpan struct {
	openLine  int
	closeLine int
}

func recognizeAndHardenMarkdownFences(rawMd string, harden bool) (string, []string) {
	if rawMd == "" {
		return rawMd, []string{rawMd}
	}
	md := normalizeUnicodeLineSeparators(normalizeMarkdownLineEndings(rawMd))
	if !strings.Contains(md, "```") && !strings.Contains(md, "~~~") {
		return md, []string{md}
	}

	lines := strings.Split(md, "\n")
	outLines := make([]string, 0, len(lines)+2)
	var fenceSpans []fenceSpan
	state := mdFenceRecognizerState{prevLineWasASCIIBlank: true}
	fenceOpenOutIdx := -1
	fenceOpenInfo := ""

	for _, raw := range lines {
		activeFenceCh := state.fenceChar
		step := stepCanonicalMarkdownFenceLine(raw, &state, harden)

		switch step.kind {
		case fenceStepOpenTrusted:
			fenceOpenOutIdx = len(outLines)
			fenceOpenInfo = step.openedInfo
			outLines = append(outLines, step.outLine)
		case fenceStepCloseTrusted:
			outLines = append(outLines, step.outLine)
			fenceSpans = append(fenceSpans, fenceSpan{openLine: fenceOpenOutIdx, closeLine: len(outLines) - 1})
			fenceOpenOutIdx = -1
			fenceOpenInfo = ""
		case fenceStepInTrusted:
			if harden && step.lengthenedEffectiveLen > 0 && fenceOpenOutIdx >= 0 {
				outLines[fenceOpenOutIdx] = strings.Repeat(string(activeFenceCh), step.lengthenedEffectiveLen) + fenceOpenInfo
			}
			outLines = append(outLines, step.outLine)
		default:
			outLines = append(outLines, step.outLine)
		}
	}

	if state.inFence {
		if harden {
			outLines = append(outLines, strings.Repeat(string(state.fenceChar), state.effectiveFenceLen))
		}
		fenceSpans = append(fenceSpans, fenceSpan{openLine: fenceOpenOutIdx, closeLine: len(outLines) - 1})
	}

	hardened := strings.Join(outLines, "\n")
	if len(fenceSpans) == 0 {
		return hardened, []string{hardened}
	}

	segments := make([]string, 0, len(fenceSpans)*2+1)
	lineCursor := 0
	prefixLeadingNewline := false
	for _, sp := range fenceSpans {
		proseText := strings.Join(outLines[lineCursor:sp.openLine], "\n")
		if prefixLeadingNewline {
			proseText = "\n" + proseText
		}
		if sp.openLine > lineCursor {
			proseText = proseText + "\n"
		}
		segments = append(segments, proseText)

		fenceText := strings.Join(outLines[sp.openLine:sp.closeLine+1], "\n")
		segments = append(segments, fenceText)

		lineCursor = sp.closeLine + 1
		prefixLeadingNewline = lineCursor < len(outLines)
	}

	if lineCursor < len(outLines) {
		tailText := strings.Join(outLines[lineCursor:], "\n")
		if prefixLeadingNewline {
			segments = append(segments, "\n"+tailText)
		} else {
			segments = append(segments, tailText)
		}
	} else {
		segments = append(segments, "")
	}

	return hardened, segments
}

func splitMarkdownByCodeFences(rawMd string) []string {
	_, segs := recognizeAndHardenMarkdownFences(rawMd, false)
	return segs
}

func parseFenceHeaderPrefix(rawHeader string) (fencePrefix string, rawInfo string, ok bool) {
	sp := 0
	for sp < len(rawHeader) && sp <= 64 && (rawHeader[sp] == ' ' || rawHeader[sp] == '\t') {
		sp++
	}
	if sp > 64 || sp+3 > len(rawHeader) {
		return "", "", false
	}
	ch := rawHeader[sp]
	if ch != '`' && ch != '~' {
		return "", "", false
	}
	p := sp
	for p < len(rawHeader) && rawHeader[p] == ch {
		p++
	}
	if p-sp < 3 {
		return "", "", false
	}
	return rawHeader[:p], rawHeader[p:], true
}

func cleanCodeFenceSegment(fenceBlock string) string {
	if len(fenceBlock) < 32768 && strings.Contains(fenceBlock, "schema.org") {
		if reMinifiedSchemaJsonFenceSan.MatchString(strings.TrimSpace(fenceBlock)) {
			return ""
		}
	}
	nlIdx := strings.IndexByte(fenceBlock, '\n')
	if nlIdx < 0 {
		h := strings.TrimSuffix(fenceBlock, "\r")
		if pfx, info, ok := parseFenceHeaderPrefix(h); ok {
			return pfx + cleanFenceInfoStringLinear(info)
		}
		return strings.ReplaceAll(fenceBlock, "<", "&lt;")
	}
	rawHeader := strings.TrimSuffix(fenceBlock[:nlIdx], "\r")
	var cleanHeader string
	rawInfo := ""
	if pfx, info, ok := parseFenceHeaderPrefix(rawHeader); ok {
		rawInfo = info
		cleanHeader = pfx + cleanFenceInfoStringLinear(info)
	} else {
		lim := minInt(len(rawHeader), 256)
		cleanHeader = strings.ReplaceAll(rawHeader[:lim], "<", "&lt;")
	}
	lastNL := strings.LastIndexByte(fenceBlock, '\n')
	if lastNL < nlIdx {
		return cleanHeader + fenceBlock[nlIdx:]
	}
	closingLine := fenceBlock[lastNL+1:]
	if _, rest, ok := parseFenceHeaderPrefix(closingLine); ok && strings.Trim(rest, " \t") == "" {
		innerEnd := lastNL
		if innerEnd > nlIdx+1 && fenceBlock[innerEnd-1] == '\r' {
			innerEnd--
		}
		innerCode := ""
		if innerEnd > nlIdx+1 {
			innerCode = fenceBlock[nlIdx+1 : innerEnd]
		}
		infoHead := rawInfo[:minInt(len(rawInfo), 256)]
		if reTwoslashWordSan.MatchString(infoHead) || (strings.Contains(innerCode, "---cut") && reTwoslashCutMarkerSan.MatchString(innerCode)) {
			if loc := reTwoslashCutBeforeSan.FindStringIndex(innerCode); len(loc) == 2 {
				innerCode = innerCode[loc[1]:]
			}
			if loc := reTwoslashCutAfterSan.FindStringIndex(innerCode); len(loc) == 2 {
				innerCode = innerCode[:loc[0]]
			}
			innerCode = reTwoslashAnnotationSan.ReplaceAllString(innerCode, "")
		}
		return cleanHeader + "\n" + innerCode + "\n" + closingLine
	}
	return cleanHeader + fenceBlock[nlIdx:]
}

func escapeGfmTaskListCheckboxesLinear(prose string) string {
	if prose == "" || strings.IndexByte(prose, '[') < 0 ||
		(!strings.Contains(prose, "[ ]") && !strings.Contains(prose, "[x]") && !strings.Contains(prose, "[X]")) {
		return prose
	}
	lines := strings.Split(prose, "\n")
	changed := false
	for li, line := range lines {
		if strings.IndexByte(line, '[') < 0 {
			continue
		}
		i := 0
		n := len(line)
		sawListMarker := false
		for i < n {
			cols := 0
			j := i
			for j < n {
				if line[j] == ' ' {
					cols++
					j++
				} else if line[j] == '\t' {
					cols += 4 - (cols % 4)
					j++
				} else {
					break
				}
			}
			if !sawListMarker && cols > 3 {
				break
			}
			if j >= n {
				i = j
				break
			}
			mc := line[j]
			if cols <= 3 && mc == '>' {
				i = j + 1
				if i < n && (line[i] == ' ' || line[i] == '\t') {
					i++
				}
				continue
			}
			if (mc == '-' || mc == '*' || mc == '+') && j+1 < n && (line[j+1] == ' ' || line[j+1] == '\t') {
				sawListMarker = true
				i = j + 2
				continue
			}
			if mc >= '0' && mc <= '9' {
				d := j
				for d < n && d-j < 9 && line[d] >= '0' && line[d] <= '9' {
					d++
				}
				if d > j && d+1 < n && (line[d] == '.' || line[d] == ')') && (line[d+1] == ' ' || line[d+1] == '\t') {
					sawListMarker = true
					i = d + 2
					continue
				}
			}
			i = j
			break
		}
		if !sawListMarker {
			continue
		}
		if i+3 <= n && line[i] == '[' && (line[i+1] == ' ' || line[i+1] == 'x' || line[i+1] == 'X') && line[i+2] == ']' &&
			(i+3 == n || line[i+3] == ' ' || line[i+3] == '\t' || line[i+3] == '\r') {
			lines[li] = line[:i] + `\[` + line[i+1:]
			changed = true
		}
	}
	if !changed {
		return prose
	}
	return strings.Join(lines, "\n")
}

type mdLineCursors struct {
	nextCloseBracket int
	noCloseBracket   bool
	nextCloseParen   int
	noCloseParen     bool
	noTickMask       uint32
	tickMissCount    int
	runsByLen        map[int][]int
}

func newMdLineCursors() *mdLineCursors {
	return &mdLineCursors{
		nextCloseBracket: -1,
		nextCloseParen:   -1,
	}
}

func ensureLineBacktickIndex(line string, c *mdLineCursors) map[int][]int {
	if c.runsByLen != nil {
		return c.runsByLen
	}
	m := make(map[int][]int)
	pos := 0
	for pos < len(line) {
		rel := strings.IndexByte(line[pos:], '`')
		if rel < 0 {
			break
		}
		idx := pos + rel
		runEnd := idx + 1
		for runEnd < len(line) && line[runEnd] == '`' {
			runEnd++
		}
		l := runEnd - idx
		m[l] = append(m[l], runEnd)
		pos = runEnd
	}
	c.runsByLen = m
	return m
}

func scanCodeSpanEndLinear(line string, start int, c *mdLineCursors) (tickEnd int, spanEnd int) {
	tickEnd = start + 1
	for tickEnd < len(line) && line[tickEnd] == '`' {
		tickEnd++
	}
	tickLen := tickEnd - start
	if tickLen < 31 && (c.noTickMask&(uint32(1)<<tickLen)) != 0 {
		return tickEnd, -1
	}
	if c.runsByLen != nil || (len(line) > 512 && (tickLen >= 31 || c.tickMissCount >= 2)) {
		m := ensureLineBacktickIndex(line, c)
		list := m[tickLen]
		if len(list) == 0 {
			if tickLen < 31 {
				c.noTickMask |= uint32(1) << tickLen
			}
			return tickEnd, -1
		}
		lo, hi := 0, len(list)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if list[mid]-tickLen >= tickEnd {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		if lo < len(list) {
			return tickEnd, list[lo]
		}
		if tickLen < 31 {
			c.noTickMask |= uint32(1) << tickLen
		}
		return tickEnd, -1
	}
	pos := tickEnd
	steps := 0
	for pos < len(line) {
		rel := strings.IndexByte(line[pos:], '`')
		if rel < 0 {
			break
		}
		idx := pos + rel
		runEnd := idx + 1
		for runEnd < len(line) && line[runEnd] == '`' {
			runEnd++
		}
		if runEnd-idx == tickLen {
			return tickEnd, runEnd
		}
		pos = runEnd
		steps++
		if steps >= 16 && len(line) > 512 {
			c.tickMissCount = 2
			return scanCodeSpanEndLinear(line, start, c)
		}
	}
	c.tickMissCount++
	if tickLen < 31 {
		c.noTickMask |= uint32(1) << tickLen
	}
	return tickEnd, -1
}

type parsedMdLinkToken struct {
	isImage     bool
	rawLabel    string
	rawURL      string
	titleSuffix string
	end         int
}

func tryParseMarkdownLinkOrImageAt(line string, pos int, cursors *mdLineCursors, allowNestedImage bool) *parsedMdLinkToken {
	c0 := line[pos]
	isImage := false
	labelStart := pos + 1
	if c0 == '!' {
		if pos+1 >= len(line) || line[pos+1] != '[' {
			return nil
		}
		isImage = true
		labelStart = pos + 2
	} else if c0 != '[' {
		return nil
	}

	if cursors.noCloseBracket {
		return nil
	}
	if cursors.nextCloseBracket < labelStart {
		rel := strings.IndexByte(line[labelStart:], ']')
		if rel < 0 {
			cursors.noCloseBracket = true
			return nil
		}
		cursors.nextCloseBracket = labelStart + rel
	}
	if cursors.nextCloseBracket-labelStart > 1000 {
		return nil
	}

	labelMaxEnd := minInt(len(line), labelStart+1000)
	labelEnd := -1
	j := labelStart
	for j < labelMaxEnd {
		ch := line[j]
		if ch == '\\' {
			j += 2
			continue
		}
		if ch == '`' {
			tEnd, sEnd := scanCodeSpanEndLinear(line, j, cursors)
			if sEnd > 0 && sEnd <= labelMaxEnd {
				j = sEnd
				continue
			}
			j = tEnd
			continue
		}
		if ch == ']' {
			labelEnd = j
			break
		}
		if !isImage && allowNestedImage && ch == '!' && j+1 < labelMaxEnd && line[j+1] == '[' {
			nested := tryParseMarkdownLinkOrImageAt(line, j, newMdLineCursors(), false)
			if nested == nil {
				return nil
			}
			j = nested.end
			continue
		}
		if ch == '[' || (ch == '!' && j+1 < labelMaxEnd && line[j+1] == '[') {
			return nil
		}
		j++
	}
	if labelEnd < 0 || labelEnd+1 >= len(line) || line[labelEnd+1] != '(' {
		return nil
	}

	destStart := labelEnd + 2
	if cursors.noCloseParen {
		return nil
	}
	if cursors.nextCloseParen < destStart {
		rel := strings.IndexByte(line[destStart:], ')')
		if rel < 0 {
			cursors.noCloseParen = true
			return nil
		}
		cursors.nextCloseParen = destStart + rel
	}
	if cursors.nextCloseParen-destStart > 2560 {
		return nil
	}

	k := destStart
	for k < len(line) && (line[k] == ' ' || line[k] == '\t') {
		k++
	}
	if k >= len(line) {
		return nil
	}

	var rawURL string
	if line[k] == '<' {
		angleLimit := minInt(len(line), k+2049)
		gt := -1
		for p := k + 1; p < angleLimit; p++ {
			pc := line[p]
			if pc == '>' {
				gt = p
				break
			}
			if pc == '<' || pc == '\n' || pc == '\r' {
				return nil
			}
		}
		if gt < 0 {
			return nil
		}
		rawURL = strings.TrimSpace(line[k+1 : gt])
		k = gt + 1
	} else {
		urlStart := k
		urlLimit := minInt(len(line), urlStart+2048)
		parenDepth := 0
		for k < urlLimit {
			uc := line[k]
			if uc == '\\' && k+1 < urlLimit {
				k += 2
				continue
			}
			if uc == ' ' || uc == '\t' {
				break
			}
			if uc == '(' {
				parenDepth++
				if parenDepth > 4 {
					return nil
				}
			} else if uc == ')' {
				if parenDepth == 0 {
					break
				}
				parenDepth--
			} else if uc == ']' && k+1 < urlLimit && line[k+1] == '(' {
				return nil
			}
			k++
		}
		if parenDepth != 0 {
			return nil
		}
		rawURL = line[urlStart:k]
	}

	wsStart := k
	for k < len(line) && (line[k] == ' ' || line[k] == '\t') {
		k++
	}
	titleSuffix := ""
	if k < len(line) && k > wsStart && (line[k] == '"' || line[k] == '\'') {
		qChar := line[k]
		tLim := minInt(len(line), k+512)
		qEnd := -1
		for p := k + 1; p < tLim; p++ {
			if line[p] == '\\' {
				p++
				continue
			}
			if line[p] == qChar {
				qEnd = p
				break
			}
		}
		if qEnd < 0 {
			return nil
		}
		titleSuffix = line[wsStart : qEnd+1]
		k = qEnd + 1
		for k < len(line) && (line[k] == ' ' || line[k] == '\t') {
			k++
		}
	}
	if k >= len(line) || line[k] != ')' {
		return nil
	}
	return &parsedMdLinkToken{
		isImage:     isImage,
		rawLabel:    line[labelStart:labelEnd],
		rawURL:      rawURL,
		titleSuffix: titleSuffix,
		end:         k + 1,
	}
}

func detectParagraphBreakKind(line string, inBlockquote bool, inList bool) string {
	cols, bytePos, isBlank := measureLeadingIndentCols(line)
	if isBlank {
		return "blank_or_atomic"
	}
	c := line[bytePos]
	if cols <= 3 {
		if c == '#' {
			h := bytePos
			for h < len(line) && line[h] == '#' && h-bytePos < 7 {
				h++
			}
			if h-bytePos <= 6 && (h >= len(line) || line[h] == ' ' || line[h] == '\r') {
				return "atx_heading"
			}
		}
		if c == '>' {
			q := bytePos
			for q < len(line) && (line[q] == '>' || line[q] == ' ' || line[q] == '\t' || line[q] == '\r') {
				q++
			}
			if q == len(line) {
				return "blank_or_atomic"
			}
			if inBlockquote {
				return "none"
			}
			return "block_start"
		}
		if (c == '`' || c == '~') && bytePos+3 <= len(line) && line[bytePos+1] == c && line[bytePos+2] == c {
			fEnd := bytePos + 3
			for fEnd < len(line) && line[fEnd] == c {
				fEnd++
			}
			if !(c == '`' && strings.IndexByte(line[fEnd:], '`') >= 0) {
				return "blank_or_atomic"
			}
		}
		if c == '=' || c == '-' || c == '*' || c == '_' {
			rest := line[bytePos:]
			if isThematicBreak(rest) {
				return "blank_or_atomic"
			}
			if !inBlockquote && !inList && isSetextUnderlineOnly(rest) {
				return "blank_or_atomic"
			}
		}
		if (c == '-' || c == '*' || c == '+') && bytePos+1 < len(line) && line[bytePos+1] == ' ' {
			return "block_start"
		}
		if c == '1' && bytePos+2 < len(line) && (line[bytePos+1] == '.' || line[bytePos+1] == ')') && line[bytePos+2] == ' ' {
			return "block_start"
		}
	}
	return "none"
}

func isThematicBreak(rest string) bool {
	if len(rest) > 0 && rest[len(rest)-1] == '\r' {
		rest = rest[:len(rest)-1]
	}
	if len(rest) < 3 {
		return false
	}
	ch := rest[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	cnt := 0
	for i := 0; i < len(rest); i++ {
		if rest[i] == ch {
			cnt++
		} else if rest[i] != ' ' && rest[i] != '\t' {
			return false
		}
	}
	return cnt >= 3
}

func isSetextUnderlineOnly(rest string) bool {
	if len(rest) == 0 {
		return false
	}
	ch := rest[0]
	if ch != '=' && ch != '-' {
		return false
	}
	i := 0
	for i < len(rest) && rest[i] == ch {
		i++
	}
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\r') {
		i++
	}
	return i == len(rest)
}

func lineStartsOrderedListSpace(s string) bool {
	d := 0
	for d < len(s) && d < 9 && s[d] >= '0' && s[d] <= '9' {
		d++
	}
	return d > 0 && d+1 < len(s) && (s[d] == '.' || s[d] == ')') && s[d+1] == ' '
}

func computeTickPoisonedLines(lines []string) []bool {
	poisoned := make([]bool, len(lines))
	carry := false
	inBlockquote := false
	inList := false
	for li, line := range lines {
		breakKind := detectParagraphBreakKind(line, inBlockquote, inList)
		cols, bytePos, isBlank := measureLeadingIndentCols(line)
		var leadChar byte
		if !isBlank && bytePos < len(line) {
			leadChar = line[bytePos]
		}
		lineStartsQuote := !isBlank && cols <= 3 && leadChar == '>'
		lineStartsList := !isBlank && cols <= 3 &&
			(((leadChar == '-' || leadChar == '*' || leadChar == '+') && bytePos+1 < len(line) && line[bytePos+1] == ' ') ||
				(leadChar >= '0' && leadChar <= '9' && lineStartsOrderedListSpace(line[bytePos:minInt(len(line), bytePos+12)])))

		if breakKind == "blank_or_atomic" {
			carry = false
			inBlockquote = false
			inList = false
			continue
		}
		if breakKind == "block_start" || breakKind == "atx_heading" {
			carry = false
		}
		inBlockquote = lineStartsQuote
		if lineStartsList {
			inList = true
		}
		if carry {
			poisoned[li] = true
			continue
		}
		if strings.IndexByte(line, '`') < 0 {
			continue
		}
		cursors := newMdLineCursors()
		lastTick := -2
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					i++
					continue
				}
				_, spanEnd := scanCodeSpanEndLinear(line, i, cursors)
				if spanEnd < 0 {
					poisoned[li] = true
					carry = true
					break
				}
				i = spanEnd
				continue
			}
			if (ch == '!' || ch == '[') && !isBackslashEscapedAt(line, i) {
				if tok := tryParseMarkdownLinkOrImageAt(line, i, cursors, true); tok != nil {
					if strings.IndexByte(tok.rawURL, '`') >= 0 || strings.IndexByte(tok.titleSuffix, '`') >= 0 {
						poisoned[li] = true
						carry = true
						break
					}
					i = tok.end
					continue
				}
			}
			if ch == ']' && i+1 < len(line) && line[i+1] == '(' {
				if lastTick == -2 {
					lastTick = strings.LastIndexByte(line, '`')
				}
				if lastTick > i {
					poisoned[li] = true
					carry = true
					break
				}
			}
			i++
		}
		if breakKind == "atx_heading" {
			carry = false
		}
	}
	return poisoned
}

func startsBareGfmURLAt(s string, pos int) bool {
	rem := asciiLowerExtractString(s[pos:minInt(len(s), pos+10)])
	return strings.HasPrefix(rem, "https://") || strings.HasPrefix(rem, "http://") || strings.HasPrefix(rem, "ftp://") || strings.HasPrefix(rem, "www.")
}

func looksLikeEmailDomainTail(s string) bool {
	at := strings.IndexByte(s, '@')
	if at < 0 || at > 64 {
		return false
	}
	for i := 0; i < at; i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || strings.IndexByte(".!#$%&'*+/=?^_{|}~-", c) >= 0) {
			return false
		}
	}
	dom := s[at+1:]
	end := 0
	hasDot := false
	for end < len(dom) {
		c := dom[end]
		if isASCIIAlnumExtract(c) || c == '-' {
			end++
			continue
		}
		if c == '.' && end > 0 && dom[end-1] != '.' {
			hasDot = true
			end++
			continue
		}
		break
	}
	return hasDot && end >= 3 && dom[end-1] != '.'
}

func detachBareUrlsFromCodeSpansLinear(prose string) string {
	if prose == "" || strings.IndexByte(prose, '`') < 0 {
		return prose
	}
	if !strings.Contains(prose, "://") && !strings.Contains(prose, "www.") && !strings.Contains(prose, "WWW.") &&
		strings.IndexByte(prose, '@') < 0 && strings.IndexByte(prose, '~') < 0 {
		return prose
	}
	var outDoc strings.Builder
	docChanged := false
	lastDocCopy := 0
	p := 0
	nProse := len(prose)
	for p < nProse {
		tickRel := strings.IndexByte(prose[p:], '`')
		if tickRel < 0 {
			break
		}
		tickPos := p + tickRel
		paraStart := p
		if prevSep := strings.LastIndex(prose[p:tickPos], "\n\n"); prevSep >= 0 {
			paraStart = p + prevSep + 2
			for paraStart < tickPos && prose[paraStart] == '\n' {
				paraStart++
			}
		}
		paraEnd := nProse
		if nextSep := strings.Index(prose[tickPos:], "\n\n"); nextSep >= 0 {
			paraEnd = tickPos + nextSep
		}
		para := prose[paraStart:paraEnd]
		if strings.Contains(para, "://") || strings.Contains(para, "www.") || strings.Contains(para, "WWW.") ||
			strings.IndexByte(para, '@') >= 0 || strings.IndexByte(para, '~') >= 0 {
			if modPara, paraChanged := detachBareUrlsFromCodeSpansPara(para); paraChanged {
				if !docChanged {
					outDoc.Grow(nProse + 16)
					docChanged = true
				}
				outDoc.WriteString(prose[lastDocCopy:paraStart])
				outDoc.WriteString(modPara)
				lastDocCopy = paraEnd
			}
		}
		if paraEnd >= nProse {
			break
		}
		p = paraEnd + 2
		for p < nProse && prose[p] == '\n' {
			p++
		}
	}
	if !docChanged {
		return prose
	}
	outDoc.WriteString(prose[lastDocCopy:])
	return outDoc.String()
}

func detachBareUrlsFromCodeSpansPara(prose string) (string, bool) {
	var lines []string
	var poisoned []bool
	singleLine := strings.IndexByte(prose, '\n') < 0
	if singleLine {
		lines = []string{prose}
		poisoned = []bool{false}
	} else {
		lines = strings.Split(prose, "\n")
		poisoned = computeTickPoisonedLines(lines)
	}
	changed := false

	for li, line := range lines {
		if strings.IndexByte(line, '`') < 0 {
			continue
		}
		cursors := newMdLineCursors()
		firstTildeIdx := strings.IndexByte(line, '~')
		var out strings.Builder
		last := 0
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch == '<' && i+4 < len(line) {
				low := asciiLowerExtractString(line[i+1 : minInt(len(line), i+10)])
				if strings.HasPrefix(low, "https:") || strings.HasPrefix(low, "http:") || strings.HasPrefix(low, "ftp:") || strings.HasPrefix(low, "mailto:") {
					gt := -1
					hasTick := false
					p := i + 1
					for p < len(line) {
						pc := line[p]
						if pc == '>' {
							gt = p
							break
						}
						if pc <= 32 || pc == '<' {
							break
						}
						if pc == '`' {
							hasTick = true
						}
						p++
					}
					if gt > 0 && hasTick {
						out.WriteString(line[last : i+1])
						out.WriteString(strings.ReplaceAll(line[i+1:gt], "`", "%60"))
						out.WriteByte('>')
						i = gt + 1
						last = i
						changed = true
						continue
					}
				}
			}

			if (ch == 'h' || ch == 'H' || ch == 'f' || ch == 'F' || ch == 'w' || ch == 'W') && startsBareGfmURLAt(line, i) {
				p := i + 4
				detachedAt := -1
				for p < len(line) {
					pc := line[p]
					if pc <= 32 || pc == '<' {
						break
					}
					if pc == '`' {
						detachedAt = p
						break
					}
					p++
				}
				if detachedAt >= 0 {
					out.WriteString(line[last:detachedAt])
					out.WriteByte(' ')
					last = detachedAt
					i = detachedAt
					changed = true
				} else {
					i = p
					continue
				}
			}

			if line[i] == '`' && !isBackslashEscapedAt(line, i) {
				if i > 0 && last < i {
					prev := line[i-1]
					if prev == '~' {
						out.WriteString(line[last:i])
						out.WriteByte(' ')
						last = i
						changed = true
					} else if isASCIIAlnumExtract(prev) || prev == '.' || prev == '_' || prev == '+' || prev == '-' {
						if looksLikeEmailDomainTail(line[i+1 : minInt(len(line), i+128)]) {
							out.WriteString(line[last:i])
							out.WriteByte(' ')
							last = i
							changed = true
						}
					}
				}
				if !poisoned[li] {
					tEnd, sEnd := scanCodeSpanEndLinear(line, i, cursors)
					if sEnd > 0 {
						if firstTildeIdx >= 0 && firstTildeIdx < i && sEnd < len(line) && line[sEnd] == '~' {
							out.WriteString(line[last:sEnd])
							out.WriteByte(' ')
							last = sEnd
							changed = true
						}
						i = sEnd
					} else {
						i = tEnd
					}
					continue
				}
			}
			i++
		}
		if last > 0 {
			out.WriteString(line[last:])
			lines[li] = out.String()
		}
	}
	if !changed {
		return prose, false
	}
	return strings.Join(lines, "\n"), true
}

func isRiskyAdjacentCodeSpanAt(line string, start int, spanEnd int, sawBracketInPara bool) bool {
	inner := line[start:spanEnd]
	if sawBracketInPara && strings.IndexByte(inner, ']') >= 0 {
		return true
	}
	if start > 0 {
		prev := line[start-1]
		if (prev == '_' || prev == '*') && strings.IndexByte(inner, prev) >= 0 {
			return true
		}
	}
	return false
}

func stashMarkdownInlineCodeSpansLinear(prose string, stash *[]string) string {
	if prose == "" || strings.IndexByte(prose, '`') < 0 {
		return prose
	}
	var outDoc strings.Builder
	docChanged := false
	lastDocCopy := 0
	p := 0
	nProse := len(prose)
	for p < nProse {
		tickRel := strings.IndexByte(prose[p:], '`')
		if tickRel < 0 {
			break
		}
		tickPos := p + tickRel
		paraStart := p
		if prevSep := strings.LastIndex(prose[p:tickPos], "\n\n"); prevSep >= 0 {
			paraStart = p + prevSep + 2
			for paraStart < tickPos && prose[paraStart] == '\n' {
				paraStart++
			}
		}
		paraEnd := nProse
		if nextSep := strings.Index(prose[tickPos:], "\n\n"); nextSep >= 0 {
			paraEnd = tickPos + nextSep
		}
		para := prose[paraStart:paraEnd]
		// A backtick that a reader may take as part of a link title or label pairs differently there, so such a
		// paragraph keeps no span out of the tag stripping below.
		if (strings.IndexByte(para, '<') >= 0 || strings.IndexByte(para, '&') >= 0 || strings.Contains(para, ":::")) &&
			!scanChunkCodeSpans(para).inLinkTail {
			if modPara, paraChanged := stashMarkdownInlineCodeSpansPara(para, stash); paraChanged {
				if !docChanged {
					outDoc.Grow(nProse + 32)
					docChanged = true
				}
				outDoc.WriteString(prose[lastDocCopy:paraStart])
				outDoc.WriteString(modPara)
				lastDocCopy = paraEnd
			}
		}
		if paraEnd >= nProse {
			break
		}
		p = paraEnd + 2
		for p < nProse && prose[p] == '\n' {
			p++
		}
	}
	if !docChanged {
		return prose
	}
	outDoc.WriteString(prose[lastDocCopy:])
	return outDoc.String()
}

func stashMarkdownInlineCodeSpansPara(prose string, stash *[]string) (string, bool) {
	var lines []string
	var poisoned []bool
	if strings.IndexByte(prose, '\n') < 0 {
		lines = []string{prose}
		poisoned = []bool{false}
	} else {
		lines = strings.Split(prose, "\n")
		poisoned = computeTickPoisonedLines(lines)
	}
	sawBracketInPara := false
	inBlockquote := false
	inList := false
	changed := false

	for li, line := range lines {
		breakKind := detectParagraphBreakKind(line, inBlockquote, inList)
		cols, bytePos, isBlank := measureLeadingIndentCols(line)
		var leadChar byte
		if !isBlank && bytePos < len(line) {
			leadChar = line[bytePos]
		}
		if breakKind == "blank_or_atomic" {
			sawBracketInPara = false
			inBlockquote = false
			inList = false
		} else {
			if breakKind == "block_start" || breakKind == "atx_heading" {
				sawBracketInPara = false
			}
			inBlockquote = !isBlank && cols <= 3 && leadChar == '>'
			if !isBlank && cols <= 3 &&
				(((leadChar == '-' || leadChar == '*' || leadChar == '+') && bytePos+1 < len(line) && line[bytePos+1] == ' ') ||
					(leadChar >= '0' && leadChar <= '9' && lineStartsOrderedListSpace(line[bytePos:minInt(len(line), bytePos+12)]))) {
				inList = true
			}
		}
		if strings.IndexByte(line, '`') < 0 || poisoned[li] {
			if strings.IndexByte(line, '[') >= 0 {
				sawBracketInPara = true
			}
			if breakKind == "atx_heading" {
				sawBracketInPara = false
			}
			continue
		}
		cursors := newMdLineCursors()
		var out strings.Builder
		lastIdx := 0
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch == '[' && !isBackslashEscapedAt(line, i) {
				sawBracketInPara = true
			}
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					i++
					continue
				}
				tEnd, sEnd := scanCodeSpanEndLinear(line, i, cursors)
				if sEnd > 0 && !isRiskyAdjacentCodeSpanAt(line, i, sEnd, sawBracketInPara) {
					out.WriteString(line[lastIdx:i])
					idx := len(*stash)
					*stash = append(*stash, line[i:sEnd])
					out.WriteString("\x00EFMDINLINE")
					out.WriteString(strconv.Itoa(idx))
					out.WriteByte(0)
					i = sEnd
					lastIdx = i
					changed = true
					continue
				}
				i = tEnd
				continue
			}
			i++
		}
		if breakKind == "atx_heading" {
			sawBracketInPara = false
		}
		if lastIdx > 0 {
			out.WriteString(line[lastIdx:])
			lines[li] = out.String()
		}
	}
	if !changed {
		return prose, false
	}
	return strings.Join(lines, "\n"), true
}

func restoreMarkdownInlineCodeStash(s string, stash []string) string {
	if len(stash) == 0 || !strings.Contains(s, "\x00EFMDINLINE") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 32)
	pos := 0
	for pos < len(s) {
		rel := strings.Index(s[pos:], "\x00EFMDINLINE")
		if rel < 0 {
			sb.WriteString(s[pos:])
			break
		}
		hit := pos + rel
		sb.WriteString(s[pos:hit])
		dStart := hit + len("\x00EFMDINLINE")
		dEnd := dStart
		for dEnd < len(s) && s[dEnd] >= '0' && s[dEnd] <= '9' {
			dEnd++
		}
		if dEnd > dStart && dEnd < len(s) && s[dEnd] == 0 {
			if idx, err := strconv.Atoi(s[dStart:dEnd]); err == nil && idx >= 0 && idx < len(stash) {
				sb.WriteString(stash[idx])
			}
			pos = dEnd + 1
			continue
		}
		sb.WriteByte(s[hit])
		pos = hit + 1
	}
	return sb.String()
}
