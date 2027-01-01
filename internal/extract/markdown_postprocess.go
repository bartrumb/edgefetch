// Post-extraction Markdown and PDF processing: PDF dehyphenation and title detection, YAML frontmatter
// parsing, link/image inventory, animated ticker collapsing, safe slicing, and FinalizeScrapedMarkdown.
package extract

import (
	"net/url"
	"strings"
)

func dehyphenatePDFProse(part string) string {
	if !strings.Contains(part, "-\n") && !strings.Contains(part, "-\r\n") {
		return part
	}
	var sb strings.Builder
	sb.Grow(len(part))
	lastCopy := 0
	i := 0
	n := len(part)
	for i < n {
		if part[i] != '-' {
			i++
			continue
		}
		nlStart := i + 1
		nlEnd := -1
		if nlStart < n && part[nlStart] == '\n' {
			nlEnd = nlStart + 1
		} else if nlStart+1 < n && part[nlStart] == '\r' && part[nlStart+1] == '\n' {
			nlEnd = nlStart + 2
		}
		if nlEnd < 0 {
			i++
			continue
		}
		// Walk backward 1..64 ASCII alnum chars and verify preceding byte is NOT ASCII alnum.
		lStart := i
		for lStart > lastCopy && i-lStart < 64 && isASCIIAlnumExtract(part[lStart-1]) {
			lStart--
		}
		leftLen := i - lStart
		if leftLen < 1 || (lStart > 0 && isASCIIAlnumExtract(part[lStart-1])) {
			i = nlEnd
			continue
		}
		rStart := nlEnd
		for rStart < n && rStart-nlEnd < 32 && (part[rStart] == ' ' || part[rStart] == '\t') {
			rStart++
		}
		rEnd := rStart
		for rEnd < n && rEnd-rStart < 64 && isASCIIAlphaExtract(part[rEnd]) {
			rEnd++
		}
		if rEnd == rStart {
			i = nlEnd
			continue
		}
		left := part[lStart:i]
		right := part[rStart:rEnd]
		keepHyphen := (left[len(left)-1] >= '0' && left[len(left)-1] <= '9') ||
			(right[0] >= 'A' && right[0] <= 'Z') ||
			pdfCompoundPrefixes[strings.ToLower(left)]
		sb.WriteString(part[lastCopy:lStart])
		if keepHyphen {
			sb.WriteString(left + "-" + right)
		} else {
			sb.WriteString(left + right)
		}
		lastCopy = rEnd
		i = rEnd
	}
	if lastCopy == 0 {
		return part
	}
	sb.WriteString(part[lastCopy:])
	return sb.String()
}

// CleanPDFMarkdown normalizes Poppler / OCR PDF layout whitespace (column-alignment spaces and line-wrap hyphenations)
// while leaving fenced code blocks untouched.
func CleanPDFMarkdown(md string) string {
	if md == "" {
		return md
	}
	bounded := truncateUTF8Safe(md, maxHTMLScanChars)
	parts := SplitMarkdownByCodeFences(bounded)
	for idx, part := range parts {
		if idx%2 == 1 {
			continue
		}
		dehyph := dehyphenatePDFProse(part)
		lines := strings.Split(dehyph, "\n")
		for li, line := range lines {
			trimmedStart := strings.TrimLeft(line, " \t")
			if strings.HasPrefix(trimmedStart, "|") {
				lines[li] = strings.TrimRight(line, " \t\r")
			} else {
				lines[li] = reSpaceRun.ReplaceAllString(strings.TrimSpace(line), " ")
			}
		}
		parts[idx] = collapseExcessBlankLines(strings.Join(lines, "\n"))
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

// ExtractPDFTitle derives a clean document title from extracted PDF Markdown, skipping copyright/conference boilerplate
// and falling back to the URL filename when needed.
func ExtractPDFTitle(md, urlStr string) string {
	head := strings.ReplaceAll(truncateUTF8Safe(md, 2400), "\r\n", "\n")
	var paragraphs []string
	for _, rawP := range strings.Split(head, "\n\n") {
		p := strings.TrimSpace(rawP)
		if p != "" {
			paragraphs = append(paragraphs, p)
			if len(paragraphs) >= 6 {
				break
			}
		}
	}
	var candidateParagraphs []string
	for _, p := range paragraphs {
		if !rePDFBoilerplate.MatchString(p) {
			candidateParagraphs = append(candidateParagraphs, p)
		}
	}
	scanSource := candidateParagraphs
	if len(scanSource) == 0 {
		scanSource = paragraphs
	}
	var scanLines []string
	for _, p := range scanSource {
		scanLines = append(scanLines, strings.Split(p, "\n")...)
	}
	limit := len(scanLines)
	if limit > 14 {
		limit = 14
	}
	firstSingle := ""
	for _, rawLine := range scanLines[:limit] {
		line := strings.TrimLeft(rawLine, "#")
		line = strings.Join(strings.Fields(line), " ")
		if len(line) < 3 || len(line) > 120 {
			continue
		}
		if rePDFSkipTitleLine.MatchString(line) {
			continue
		}
		hasLower := false
		for i := 0; i < len(line); i++ {
			if line[i] >= 'a' && line[i] <= 'z' {
				hasLower = true
				break
			}
		}
		if !hasLower && rePDFAllCapsLine.MatchString(line) {
			words := strings.Fields(strings.ToLower(line))
			for wi, w := range words {
				if len(w) > 0 && w[0] >= 'a' && w[0] <= 'z' {
					words[wi] = strings.ToUpper(w[:1]) + w[1:]
				}
			}
			line = strings.Join(words, " ")
		}
		// Prefer a multi-word title line over a bare single-word stub like "Form".
		if !strings.Contains(line, " ") {
			if firstSingle == "" {
				firstSingle = line
			}
			continue
		}
		return line
	}
	if firstSingle != "" {
		return firstSingle
	}
	if urlStr != "" {
		if u, err := url.Parse(urlStr); err == nil {
			segs := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(segs) > 0 && segs[len(segs)-1] != "" {
				lastSeg := segs[len(segs)-1]
				if dec, err := url.PathUnescape(lastSeg); err == nil {
					lastSeg = dec
				}
				if strings.HasSuffix(strings.ToLower(lastSeg), ".pdf") {
					lastSeg = lastSeg[:len(lastSeg)-4]
				}
				cleaned := strings.NewReplacer("-", " ", "_", " ").Replace(lastSeg)
				cleaned = strings.Join(strings.Fields(cleaned), " ")
				if cleaned != "" {
					return cleaned
				}
			}
		}
	}
	return ""
}

func sanitizeFrontmatterFieldText(raw string) string {
	s := raw
	if strings.Contains(s, "<!--") {
		s = stripHTMLCommentsLinear(s, 4096)
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripHTMLTagsLinear(s, []string{"script", "style", "iframe", "svg", "noscript", "template"}, " ", 4096)
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripHTMLTagsQuoteAwareLinear(s, " ", 4096)
	}
	decoded := strings.Join(strings.Fields(stripInvisibleSmugglingChars(decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(s))), " ")
	return SanitizeScrapedMetadataField(decoded, 2000)
}

// ParseMarkdownFrontmatter parses and strips a leading YAML `---` frontmatter block (up to 4 KiB),
// returning sanitized `title`, `description`, and remaining `body`.
func ParseMarkdownFrontmatter(md string) (title, description, body string) {
	if !strings.HasPrefix(md, "---") {
		return "", "", md
	}
	headRaw := truncateUTF8Safe(md, 4300)
	head := strings.ReplaceAll(headRaw, "\r\n", "\n")
	if !strings.HasPrefix(head, "---\n") {
		return "", "", md
	}
	closeRel := strings.Index(head[4:], "\n---")
	if closeRel < 0 {
		return "", "", md
	}
	closeIdx := 4 + closeRel
	if closeIdx > 4004 {
		return "", "", md
	}
	afterClose := closeIdx + 4
	if afterClose < len(head) && head[afterClose] != '\n' {
		return "", "", md
	}

	fmBlock := head[4:closeIdx]
	hasYamlKV := false
	for _, line := range strings.Split(fmBlock, "\n") {
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "" || strings.HasPrefix(trimmedLine, "#") {
			continue
		}
		colonIdx := strings.IndexByte(trimmedLine, ':')
		if colonIdx <= 0 || colonIdx > 64 {
			continue
		}
		rawKey := strings.TrimRight(trimmedLine[:colonIdx], " \t")
		if rawKey == "" {
			continue
		}
		validKey := true
		for i := 0; i < len(rawKey); i++ {
			c := rawKey[i]
			if !(isASCIIAlnumExtract(c) || c == '_' || c == '-') {
				validKey = false
				break
			}
		}
		if !validKey {
			continue
		}
		hasYamlKV = true
		k := strings.ToLower(rawKey)
		v := strings.TrimSpace(trimmedLine[colonIdx+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = strings.TrimSpace(v[1 : len(v)-1])
		}
		if k == "title" && v != "" && title == "" {
			title = sanitizeFrontmatterFieldText(v)
		} else if k == "description" && v != "" && description == "" {
			description = sanitizeFrontmatterFieldText(v)
		}
	}
	if !hasYamlKV {
		return "", "", md
	}

	// Advance past matching `---` + following blank lines in original `md` (supporting both `\n` and `\r\n`).
	pos := 3
	if pos < len(md) && md[pos] == '\r' {
		pos++
	}
	if pos < len(md) && md[pos] == '\n' {
		pos++
	}
	for pos < len(md) {
		nlRel := strings.IndexByte(md[pos:], '\n')
		var lineEnd, nextLine int
		if nlRel < 0 {
			lineEnd = len(md)
			nextLine = len(md)
		} else {
			lineEnd = pos + nlRel
			nextLine = lineEnd + 1
		}
		lineContent := strings.TrimSuffix(md[pos:lineEnd], "\r")
		if lineContent == "---" {
			pos = nextLine
			for pos < len(md) {
				if md[pos] == '\n' {
					pos++
				} else if pos+1 < len(md) && md[pos] == '\r' && md[pos+1] == '\n' {
					pos += 2
				} else {
					break
				}
			}
			return title, description, md[pos:]
		}
		pos = nextLine
	}
	return title, description, md
}

// ExtractMarkdownLinksAndImages scans non-fenced Markdown prose in O(N) time and returns resolved
// HTTP/HTTPS links (up to 250) and non-decorative images (up to 60).
func ExtractMarkdownLinksAndImages(md, baseURL string) (links []string, images []ImageInfo) {
	bounded := truncateUTF8Safe(md, maxHTMLScanChars)
	_, _, fmBody := ParseMarkdownFrontmatter(bounded)
	parts := SplitMarkdownByCodeFences(fmBody)
	var proseSegs []string
	for idx, p := range parts {
		if idx%2 == 0 {
			proseSegs = append(proseSegs, p)
		}
	}
	proseOnly := strings.Join(proseSegs, "\n")

	links = make([]string, 0)
	seenLinks := make(map[string]bool)
	images = make([]ImageInfo, 0)
	seenImages := make(map[string]bool)

	var collectFromLine func(line string)
	collectFromLine = func(line string) {
		if !strings.Contains(line, "](") && strings.IndexByte(line, '<') < 0 {
			return
		}
		cursors := newMdLineCursors()
		nextGt := -1
		noGtLeft := false
		i := 0
		for i < len(line) {
			if len(links) >= 250 && len(images) >= 60 {
				break
			}
			ch := line[i]
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					i++
					continue
				}
				tEnd, sEnd := scanCodeSpanEndLinear(line, i, cursors)
				if sEnd > 0 {
					i = sEnd
				} else {
					i = tEnd
				}
				continue
			}
			if ch == '<' && !noGtLeft && len(links) < 250 {
				if nextGt <= i {
					rel := strings.IndexByte(line[i+1:], '>')
					if rel < 0 {
						noGtLeft = true
					} else {
						nextGt = i + 1 + rel
					}
				}
				if !noGtLeft && nextGt > i+8 && nextGt-i <= 2048 {
					autoCand := line[i+1 : nextGt]
					if isValidHttpAutolink(autoCand) {
						if resolved := resolveHTTPSHref(autoCand, baseURL, false); resolved != "" && !seenLinks[resolved] {
							seenLinks[resolved] = true
							links = append(links, resolved)
						}
						i = nextGt + 1
						continue
					}
				}
			}
			if (ch == '!' || ch == '[') && !isBackslashEscapedAt(line, i) {
				if tok := tryParseMarkdownLinkOrImageAt(line, i, cursors, true); tok != nil {
					rawHref := strings.TrimSpace(tok.rawURL)
					if tok.isImage {
						if len(images) < 60 && rawHref != "" && !isDisallowedMarkdownLinkDestination(rawHref) {
							alt := strings.TrimSpace(tok.rawLabel)
							if resolved := resolveHTTPSHref(rawHref, baseURL, false); resolved != "" && !seenImages[resolved] && !isTinyOrAvatarImageURL(resolved, alt) {
								seenImages[resolved] = true
								images = append(images, ImageInfo{URL: resolved, Alt: alt})
							}
						}
					} else {
						if strings.Contains(tok.rawLabel, "![") && len(images) < 60 {
							collectFromLine(tok.rawLabel)
						}
						if len(links) < 250 && rawHref != "" && !strings.HasPrefix(rawHref, "#") && !isDisallowedMarkdownLinkDestination(rawHref) {
							if resolved := resolveHTTPSHref(rawHref, baseURL, false); resolved != "" && !seenLinks[resolved] {
								seenLinks[resolved] = true
								links = append(links, resolved)
							}
						}
					}
					i = tok.end
					continue
				}
			}
			i++
		}
	}

	for _, rawLine := range strings.Split(strings.ReplaceAll(proseOnly, "\r\n", "\n"), "\n") {
		if len(links) >= 250 && len(images) >= 60 {
			break
		}
		collectFromLine(rawLine)
	}
	return links, images
}

// ExtractMarkdownLinksImagesAndMeta extracts resolved links, optional images, and frontmatter/H1 title + description.
func ExtractMarkdownLinksImagesAndMeta(md, baseURL string, includeImages bool) (links []string, images []ImageInfo, title, description string) {
	bounded := truncateUTF8Safe(md, maxHTMLScanChars)
	fmTitle, fmDesc, fmBody := ParseMarkdownFrontmatter(bounded)
	title = fmTitle
	description = fmDesc
	links, images = ExtractMarkdownLinksAndImages(bounded, baseURL)
	if !includeImages {
		images = []ImageInfo{}
	}
	if title == "" {
		proseSegs := SplitMarkdownByCodeFences(fmBody)
		for idx, seg := range proseSegs {
			if idx%2 != 0 {
				continue
			}
			for _, rawLine := range strings.Split(strings.ReplaceAll(seg, "\r\n", "\n"), "\n") {
				trimmed := strings.TrimSpace(rawLine)
				if trimmed == "" || strings.HasPrefix(trimmed, ">") {
					continue
				}
				if strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "#\t") {
					h1Raw := strings.TrimSpace(trimmed[1:])
					cleanH1 := sanitizeFrontmatterFieldText(stripMarkdownLinksToLabelsLinearFmt(h1Raw))
					if cleanH1 != "" {
						title = cleanH1
						break
					}
				}
			}
			if title != "" {
				break
			}
		}
	}
	return links, images, title, description
}

// CollapseAnimatedCounterTickers dedupes animated slot/ticker counter clones
// (`"382,831,172 3 8 2, 8 3 1, 1 7 2"` -> `"382,831,172"`) in linear O(N) time.
func CollapseAnimatedCounterTickers(prose string) string {
	hasComma := strings.IndexByte(prose, ',') >= 0
	if !hasComma {
		run := 0
		has4Digits := false
		for i := 0; i < len(prose); i++ {
			if prose[i] >= '0' && prose[i] <= '9' {
				run++
				if run >= 4 {
					has4Digits = true
					break
				}
			} else {
				run = 0
			}
		}
		if !has4Digits {
			return prose
		}
	}

	var out strings.Builder
	lastCopy := 0
	i := 0
	n := len(prose)

	stepTickerWS := func(idx int) (int, bool) {
		if idx >= n {
			return 0, false
		}
		if prose[idx] == ' ' || prose[idx] == '\t' {
			return 1, true
		}
		if idx+1 < n && prose[idx] == 0xC2 && prose[idx+1] == 0xA0 { // UTF-8 NBSP (\u00a0)
			return 2, true
		}
		return 0, false
	}

	for i < n {
		c := prose[i]
		var prev byte
		if i > 0 {
			prev = prose[i-1]
		}
		if c >= '0' && c <= '9' && !((prev >= '0' && prev <= '9') || prev == ',') {
			j := i
			var digits strings.Builder
			commas := 0
			for j < n {
				ch := prose[j]
				if ch >= '0' && ch <= '9' {
					digits.WriteByte(ch)
					j++
				} else if ch == ',' && j > i && j+1 < n && prose[j+1] >= '0' && prose[j+1] <= '9' {
					commas++
					j++
				} else {
					break
				}
			}
			dStr := digits.String()
			if (commas >= 1 || len(dStr) >= 4) && len(dStr) >= 4 && j < n {
				keepEnd := j
				for keepEnd < n && (prose[keepEnd] == '*' || prose[keepEnd] == '_') {
					keepEnd++
				}
				k := keepEnd
				leadNL := 0
				for k < n {
					if w, ok := stepTickerWS(k); ok {
						k += w
					} else if prose[k] == '\n' && leadNL < 2 {
						leadNL++
						k++
					} else {
						break
					}
				}
				if k > keepEnd {
					var tDigits strings.Builder
					tSpaces := 0
					m := k
					lastAcceptedEnd := k
					for m < n && tDigits.Len() < len(dStr) {
						mc := prose[m]
						if mc >= '0' && mc <= '9' {
							tDigits.WriteByte(mc)
							m++
							lastAcceptedEnd = m
						} else if mc == ',' {
							m++
						} else if w, ok := stepTickerWS(m); ok {
							tSpaces++
							m += w
						} else if mc == '\n' {
							tSpaces++
							m++
						} else {
							break
						}
					}
					var nextAfter byte
					if lastAcceptedEnd < n {
						nextAfter = prose[lastAcceptedEnd]
					}
					minReqSpaces := 2
					if commas == 0 {
						minReqSpaces = len(dStr) - 1
						if minReqSpaces < 3 {
							minReqSpaces = 3
						}
					}
					if tDigits.String() == dStr && tSpaces >= minReqSpaces && !(nextAfter >= '0' && nextAfter <= '9') {
						out.WriteString(prose[lastCopy:keepEnd])
						lastCopy = lastAcceptedEnd
						i = lastAcceptedEnd
						continue
					}
				}
			}
			if j > i {
				i = j
			} else {
				i++
			}
			continue
		}
		i++
	}
	if lastCopy == 0 {
		return prose
	}
	out.WriteString(prose[lastCopy:])
	return out.String()
}

func closeUnclosedInlineCodeInFinalProse(lastProse string) (string, bool) {
	if strings.IndexByte(lastProse, '`') < 0 {
		return lastProse, false
	}
	// Scan only the final blank-line-delimited paragraph.
	tailStart := 0
	lines := strings.Split(lastProse, "\n")
	curOffset := 0
	for _, ln := range lines {
		if isBlankASCIILine(ln) {
			tailStart = curOffset + len(ln) + 1
		}
		curOffset += len(ln) + 1
	}
	if tailStart > len(lastProse) {
		tailStart = len(lastProse)
	}
	tailPara := lastProse[tailStart:]
	hasBS := strings.IndexByte(tailPara, '\\') >= 0
	p := 0
	openTickLen := 0
	for p < len(tailPara) {
		rel := strings.IndexByte(tailPara[p:], '`')
		if rel < 0 {
			break
		}
		p += rel
		if hasBS && isBackslashEscapedAt(tailPara, p) {
			p++
			continue
		}
		tEnd := p + 1
		for tEnd < len(tailPara) && tailPara[tEnd] == '`' {
			tEnd++
		}
		want := tEnd - p
		q := tEnd
		matchedEnd := -1
		for q < len(tailPara) {
			hitRel := strings.IndexByte(tailPara[q:], '`')
			if hitRel < 0 {
				break
			}
			hit := q + hitRel
			rEnd := hit + 1
			for rEnd < len(tailPara) && tailPara[rEnd] == '`' {
				rEnd++
			}
			if rEnd-hit == want {
				matchedEnd = rEnd
				break
			}
			q = rEnd
		}
		if matchedEnd < 0 {
			openTickLen = want
			break
		}
		p = matchedEnd
	}
	if openTickLen == 0 {
		return lastProse, false
	}
	trimmedRight := strings.TrimRight(lastProse, " \t\r\n")
	trailingWS := lastProse[len(trimmedRight):]
	pad := ""
	if strings.HasSuffix(trimmedRight, "`") {
		pad = " "
	}
	return trimmedRight + pad + strings.Repeat("`", openTickLen) + trailingWS, true
}

func sanitizeMarkdownPageSlice(fullMD string, safeOffset int, rawSlice string, allowPdfPageMarkers bool) string {
	if rawSlice == "" {
		return ""
	}
	reconstructed := rawSlice
	forceLeadingNL := false

	if safeOffset > 0 && len(fullMD) > 0 {
		clamped := safeOffset
		if clamped > len(fullMD) {
			clamped = len(fullMD)
		}
		state := mdFenceRecognizerState{prevLineWasASCIIBlank: true}
		pos := 0
		for pos <= clamped && pos <= len(fullMD) {
			nlRel := strings.IndexByte(fullMD[pos:], '\n')
			lineEnd := len(fullMD)
			nextPos := len(fullMD) + 1
			if nlRel >= 0 {
				lineEnd = pos + nlRel
				nextPos = lineEnd + 1
			}
			rawLine := strings.TrimSuffix(fullMD[pos:lineEnd], "\r")
			containsOffset := clamped >= pos && clamped <= lineEnd
			if !containsOffset {
				stepCanonicalMarkdownFenceLine(rawLine, &state, true)
				pos = nextPos
				continue
			}
			wasInFence := state.inFence
			prevCh := state.fenceChar
			prevEff := state.effectiveFenceLen
			if state.fenceLen > prevEff {
				prevEff = state.fenceLen
			}
			stepRes := stepCanonicalMarkdownFenceLine(rawLine, &state, true)
			firstNL := strings.IndexByte(reconstructed, '\n')
			if stepRes.kind == fenceStepOpenTrusted && clamped > pos {
				forceLeadingNL = true
				eff := state.effectiveFenceLen
				if state.fenceLen > eff {
					eff = state.fenceLen
				}
				fenceStr := strings.Repeat(string(state.fenceChar), eff)
				if firstNL >= 0 {
					reconstructed = fenceStr + stepRes.openedInfo + "\n" + reconstructed[firstNL+1:]
				} else {
					reconstructed = fenceStr + "\n" + fenceStr
				}
			} else if wasInFence && stepRes.kind == fenceStepInTrusted {
				forceLeadingNL = true
				fenceStr := strings.Repeat(string(prevCh), prevEff)
				reconstructed = fenceStr + "\n" + reconstructed
			} else if stepRes.kind == fenceStepCloseTrusted {
				forceLeadingNL = true
				head := reconstructed
				tail := ""
				if firstNL >= 0 {
					head = reconstructed[:firstNL]
					tail = reconstructed[firstNL:]
				}
				var esc strings.Builder
				for i := 0; i < len(head); i++ {
					if head[i] == '`' || head[i] == '~' {
						esc.WriteByte('\\')
					}
					esc.WriteByte(head[i])
				}
				reconstructed = esc.String() + tail
			}
			break
		}
	}

	// The page is a window of fullMD; a chunk that the window cuts has every `<` escaped.
	cutFirst, cutLast := true, true
	if safeOffset >= 0 && safeOffset <= len(fullMD) && strings.HasPrefix(fullMD[safeOffset:], rawSlice) {
		end := safeOffset + len(rawSlice)
		cutFirst = !isChunkBoundary(fullMD[:safeOffset], fullMD[safeOffset:])
		cutLast = !isChunkBoundary(fullMD[:end], fullMD[end:])
	}

	_, segs := recognizeAndHardenMarkdownFences(reconstructed, true)
	if len(segs) > 0 && (len(segs)-1)%2 == 0 {
		if closedLast, changed := closeUnclosedInlineCodeInFinalProse(segs[len(segs)-1]); changed {
			segs[len(segs)-1] = closedLast
			_, segs = recognizeAndHardenMarkdownFences(strings.Join(segs, ""), true)
		}
	}

	for idx, seg := range segs {
		if idx%2 == 1 {
			segs[idx] = cleanCodeFenceSegment(seg)
			continue
		}
		p := stripInvisibleSmugglingChars(seg)
		p = escapeGfmTaskListCheckboxesLinear(p)
		p = neutralizeAllUnsafeMarkdownLinksLinear(p)
		p = escapeResidualLtInChunks(p, allowPdfPageMarkers, cutFirst && idx == 0, cutLast && idx == len(segs)-1)
		p = escapePostStripProseFences(p)
		segs[idx] = p
	}
	finalOut := strings.Join(segs, "")
	if strings.Contains(finalOut, "```") || strings.Contains(finalOut, "~~~") {
		_, reSegs := recognizeAndHardenMarkdownFences(finalOut, true)
		for idx, seg := range reSegs {
			if idx%2 == 1 {
				reSegs[idx] = cleanCodeFenceSegment(seg)
				continue
			}
			p := stripInvisibleSmugglingChars(seg)
			p = neutralizeAllUnsafeMarkdownLinksLinear(p)
			p = escapeResidualLtInChunks(p, allowPdfPageMarkers, cutFirst && idx == 0, cutLast && idx == len(reSegs)-1)
			p = escapePostStripProseFences(p)
			reSegs[idx] = p
		}
		finalOut = strings.Join(reSegs, "")
	}
	if safeOffset > 0 && forceLeadingNL && !strings.HasPrefix(finalOut, "\n\n") {
		if strings.HasPrefix(finalOut, "\n") {
			return "\n" + finalOut
		}
		return "\n\n" + finalOut
	}
	return finalOut
}

func sliceMarkdownWithOffsetAndMaxChars(
	fullMD string,
	offset int,
	maxChars int,
	allowPdfPageMarkers bool,
) (finalMD string, totalChars, returnedChars int, truncated bool, nextOffset *int) {
	totalChars = len(fullMD)
	safeOffset := offset
	if safeOffset < 0 {
		safeOffset = 0
	}
	if safeOffset > totalChars {
		safeOffset = totalChars
	}
	// Align offset to valid UTF-8 rune boundary.
	for safeOffset > 0 && safeOffset < totalChars && (fullMD[safeOffset]&0xC0) == 0x80 {
		safeOffset--
	}

	windowSrc := fullMD[safeOffset:]
	if maxChars > 0 && len(windowSrc) > maxChars {
		cut := maxChars
		for cut > 0 && cut < len(windowSrc) && (windowSrc[cut]&0xC0) == 0x80 {
			cut--
		}
		minParaCut := int(float64(maxChars) * 0.85)
		minLineCut := int(float64(maxChars) * 0.75)
		minSpaceCut := int(float64(maxChars) * 0.60)
		if paraBreak := strings.LastIndex(windowSrc[:cut], "\n\n"); paraBreak >= minParaCut {
			cut = paraBreak
		} else if lineBreak := strings.LastIndexByte(windowSrc[:cut], '\n'); lineBreak >= minLineCut {
			cut = lineBreak
		} else if spaceBreak := strings.LastIndexByte(windowSrc[:cut], ' '); spaceBreak >= minSpaceCut {
			cut = spaceBreak
		}
		rawSliced := strings.TrimRight(windowSrc[:cut], " \t\r\n")
		step := len(rawSliced)
		if step == 0 {
			step = cut
		}
		nextOff := safeOffset + step
		if nextOff > totalChars {
			nextOff = totalChars
		}
		closed := sanitizeMarkdownPageSlice(fullMD, safeOffset, rawSliced, allowPdfPageMarkers)
		return closed, totalChars, len(closed), true, &nextOff
	}

	if safeOffset > 0 {
		cleanSlice := sanitizeMarkdownPageSlice(fullMD, safeOffset, windowSrc, allowPdfPageMarkers)
		return cleanSlice, totalChars, len(cleanSlice), false, nil
	}
	return windowSrc, totalChars, len(windowSrc), false, nil
}

// SliceMarkdown returns the page of fullMD that starts at offset and has at most maxChars bytes (0 is no limit). It ends
// at a paragraph, line or word where it can, and closes a code block it cuts. next is nil at the end of the document.
func SliceMarkdown(fullMD string, offset, maxChars int) (page string, next *int) {
	page, _, _, _, next = sliceMarkdownWithOffsetAndMaxChars(fullMD, offset, maxChars, false)
	return page, next
}

// SliceMarkedPDF is SliceMarkdown for the text of a PDF with `<!-- page N -->` markers, which it keeps.
func SliceMarkedPDF(fullMD string, offset, maxChars int) (page string, next *int) {
	page, _, _, _, next = sliceMarkdownWithOffsetAndMaxChars(fullMD, offset, maxChars, true)
	return page, next
}

// FinalizeScrapedMarkdown strips frontmatter, sanitizes inline HTML and unsafe Markdown links, collapses animated
// counter tickers, optionally normalizes PDF layout whitespace, and applies offset/maxChars pagination with
// automatic code-fence / code-span closure.
func FinalizeScrapedMarkdown(md, baseURL string, opts FullExtractOptions) (finalMD string, totalChars, returnedChars int, truncated bool, nextOffset *int) {
	effectiveBase := strings.TrimSpace(baseURL)
	if effectiveBase == "" {
		effectiveBase = strings.TrimSpace(opts.BaseURL)
	}
	bounded := truncateUTF8Safe(md, maxSanitizeMarkdownScanBytes)
	body := bounded
	if !opts.IsPDF {
		_, _, body = ParseMarkdownFrontmatter(bounded)
	}
	bodyTrimmed := strings.TrimSpace(body)
	if bodyTrimmed == "" {
		return "", 0, 0, false, nil
	}

	if opts.PreserveOriginMD && strings.Contains(bodyTrimmed, "schema.org") {
		parts := SplitMarkdownByCodeFences(bodyTrimmed)
		for idx, part := range parts {
			if idx%2 == 1 && len(part) < 32768 && strings.Contains(part, "schema.org") {
				if reSchemaFenceOnly.MatchString(strings.TrimSpace(part)) {
					parts[idx] = ""
				}
			}
		}
		bodyTrimmed = strings.Join(parts, "")
	}

	sanitized := SanitizeMarkdownWithOptions(bodyTrimmed, effectiveBase, opts.AllowPdfPageMarkers)
	if !opts.PreserveOriginMD && !opts.IsPDF {
		parts := SplitMarkdownByCodeFences(sanitized)
		for idx, seg := range parts {
			if idx%2 == 0 {
				parts[idx] = CollapseAnimatedCounterTickers(seg)
			}
		}
		sanitized = strings.Join(parts, "")
	}
	if opts.IsPDF {
		sanitized = CleanPDFMarkdown(sanitized)
	}
	if !opts.IncludeImages && strings.Contains(sanitized, "![") {
		parts := SplitMarkdownByCodeFences(sanitized)
		for idx, seg := range parts {
			if idx%2 == 0 {
				parts[idx] = stripMarkdownImagesLinear(seg)
			}
		}
		sanitized = strings.Join(parts, "")
	}
	if opts.RedactPII {
		sanitized = redactPIIMarkdownSafe(sanitized)
	}
	sanitized = SanitizeMarkdownWithOptions(sanitized, effectiveBase, opts.AllowPdfPageMarkers)
	sanitized = trimASCIIWhitespaceLinear(collapseExcessBlankLines(sanitized))
	return sliceMarkdownWithOffsetAndMaxChars(sanitized, opts.Offset, opts.MaxChars, opts.AllowPdfPageMarkers)
}
