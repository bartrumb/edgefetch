// Public Markdown sanitization entrypoints, prose-segment pipeline orchestration, fast-path character flags,
// and invisible-character / inline-tag hygiene.
package extract

import (
	"html"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

const maxSanitizeMarkdownScanBytes = 8 << 20 // 8 MiB linear scan cap

var (
	reMintlifyDocIndexSan        = newLazyRegexp(`(?i)^\s*>\s*##\s*Documentation Index[ \t]*\r?\n>\s*Fetch the complete documentation index at:\s*\S+[ \t]*\r?\n>\s*Use this file to discover all available pages before exploring further\.[ \t]*\r?\n+`)
	reMintlifyFooterSan          = newLazyRegexp(`(?i)^This documentation is built and hosted on \[Mintlify\]\([^)\r\n]{1,300}\),\s*a developer documentation platform\.[ \t]*$`)
	reMinifiedSchemaJsonFenceSan = newLazyRegexp("(?i)^`{3,}json[ \\t]*\\r?\\n\\{\\s*\"@context\"\\s*:\\s*\"https?://schema\\.org\"[^\\r\\n]{80,}\\r?\\n`{3,}$")
	reTwoslashWordSan            = newLazyRegexp(`(?i)\btwoslash\b`)
	reTwoslashCutMarkerSan       = newLazyRegexp(`(?m)^[ \t]*//[ \t]*---cut(?:-(?:before|after))?---[ \t]*$`)
	reTwoslashCutBeforeSan       = newLazyRegexp(`(?m)^[ \t]*//[ \t]*---cut(?:-before)?---[ \t]*\r?\n`)
	reTwoslashCutAfterSan        = newLazyRegexp(`\r?\n[ \t]*//[ \t]*---cut-after---[ \t]*(?:\r?\n|$)`)
	reTwoslashAnnotationSan      = newLazyRegexp(`(?m)^[ \t]*//[ \t]*@(?:noErrors|errors:[ \t]*[\d \t]+|target:[ \t]*\S+|module:[ \t]*\S+|moduleResolution:[ \t]*\S+|lib:[ \t]*\S+|strict(?::[ \t]*\S+)?)[ \t]*\r?\n`)
	reAdmonitionDirectiveSan     = newLazyRegexp(`(?im)^[ \t]*:{3,}[ \t]*(info|tip|note|warning|caution|danger|important|details)(?:[ \t]+([^\r\n]{1,200}))?[ \t]*$`)
	reAdmonitionCloseSan         = newLazyRegexp(`(?im)^[ \t]*:{3,}(?:[ \t]*(?:code-group|tabs|tab(?:[ \t]+[^\r\n]{0,120})?|raw|v-pre))?[ \t]*$`)
	reHelpfulPromptSan           = newLazyRegexp(`(?i)(?:^|\n)Was this (?:page )?helpful\?[ \t]*(?:\n+(?:Yes[ \t]*No|Yes[ \t]*/[ \t]*No))?[ \t]*(?:\n|$)`)
	reOnThisPageTailSan          = newLazyRegexp(`(?i)^\n##+[ \t]+On this page[ \t]*(?:\n+(?:[-*][ \t]+\[[^\[\]\n]{1,200}\]\(#[^)\n]{1,200}\)[ \t]*)+)?[ \t]*$`)
)

// SanitizeScrapedMeta strips NUL/smuggling code points, control newlines, raw HTML tags,
// and disallowed link schemes from single-line metadata fields (Title, Description, Author).
func SanitizeScrapedMeta(s string) string {
	if s == "" {
		return ""
	}
	if len(s) > 4096 {
		cut := 4096
		for cut > 0 && (s[cut]&0xC0) == 0x80 {
			cut--
		}
		s = s[:cut]
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	clean := stripInvisibleSmugglingChars(s)
	var sb strings.Builder
	sb.Grow(len(clean))
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if c == '\r' || c == '\n' || c == '\t' {
			sb.WriteByte(' ')
			continue
		}
		if c == '<' {
			sb.WriteString("&lt;")
			continue
		}
		sb.WriteByte(c)
	}
	res := decodeMarkdownProseEntitiesPreservingLinksAndLt(sb.String())
	res = stripInvisibleSmugglingChars(res)
	res = neutralizeAllUnsafeMarkdownLinksLinear(res)
	res = escapeAllResidualLtInProseLinear(res, false)
	return strings.Join(strings.Fields(res), " ")
}

// SanitizeScrapedMarkdown applies the fail-closed Markdown sanitizer with empty baseURL.
func SanitizeScrapedMarkdown(md string) string {
	return SanitizeMarkdownWithOptions(md, "", false)
}

// SanitizeMarkdown enforces the fail-closed Markdown sanitization contract:
//   - ONLY top-level CommonMark fenced code blocks (`0..3` spaces, zero tabs, zero open containers) preceded by a
//     blank line or start of document keep raw content.
//   - Outside those top-level fences (including inside any container/list/blockquote fence or inline backtick code span),
//     EVERY residual `<` is escaped to `&lt;` and EVERY disallowed inline `](...)` or reference `[id]: ...`
//     link destination is neutralized.
//   - Runs in strictly O(N) linear time (<40ms on 7M `[` / 3.5M `](` / 2M `<`).
func SanitizeMarkdown(md, baseURL string) string {
	return SanitizeMarkdownWithOptions(md, baseURL, false)
}

func canFastEscapeCodeSpanOnlyLtInProse(prose string) bool {
	if strings.IndexByte(prose, '<') < 0 ||
		strings.IndexByte(prose, '[') >= 0 ||
		strings.IndexByte(prose, '&') >= 0 ||
		strings.Contains(prose, ":::") ||
		strings.Contains(prose, "{/*") ||
		strings.Contains(prose, "://") ||
		strings.Contains(prose, "www.") ||
		strings.Contains(prose, "WWW.") ||
		strings.IndexByte(prose, '@') >= 0 ||
		strings.IndexByte(prose, '~') >= 0 ||
		strings.IndexByte(prose, '?') >= 0 ||
		strings.Contains(prose, "\n## ") ||
		strings.Contains(prose, "```") ||
		strings.Contains(prose, "\n\n\n") {
		return false
	}
	if strings.IndexByte(prose, '`') >= 0 {
		return false
	}
	return strings.IndexByte(prose, '>') < 0 && !strings.Contains(prose, "<!--")
	n := len(prose)
	var scannedByLen [32]int
	pos := 0
	for pos < n {
		nlRel := strings.IndexByte(prose[pos:], '\n')
		lineEnd := n
		if nlRel >= 0 {
			lineEnd = pos + nlRel
		}
		for k := range scannedByLen {
			scannedByLen[k] = pos
		}
		i := pos
		for i < lineEnd {
			ch := prose[i]
			if ch == '<' {
				return false
			}
			if ch == '`' {
				if i > pos {
					prev := prose[i-1]
					if prev == '\\' || prev == '_' || prev == '*' {
						return false
					}
				}
				tEnd := i + 1
				for tEnd < lineEnd && prose[tEnd] == '`' {
					tEnd++
				}
				tickLen := tEnd - i
				if tickLen >= 32 {
					return false
				}
				search := tEnd
				if scannedByLen[tickLen] > search {
					search = scannedByLen[tickLen]
				}
				closeStart := -1
				for search < lineEnd {
					rel := strings.IndexByte(prose[search:lineEnd], '`')
					if rel < 0 {
						scannedByLen[tickLen] = lineEnd
						break
					}
					hit := search + rel
					cEnd := hit + 1
					for cEnd < lineEnd && prose[cEnd] == '`' {
						cEnd++
					}
					if cEnd-hit == tickLen {
						closeStart = hit
						scannedByLen[tickLen] = cEnd
						break
					}
					search = cEnd
					scannedByLen[tickLen] = cEnd
				}
				if closeStart < 0 {
					return false
				}
				i = closeStart + tickLen
				continue
			}
			i++
		}
		if nlRel < 0 {
			break
		}
		pos = lineEnd + 1
	}
	return true
}

func stripMintlifyDocHygieneBanners(s string) string {
	headLim := minInt(len(s), 256)
	if strings.Contains(s[:headLim], "Documentation Index") {
		if m := reMintlifyDocIndexSan.FindStringIndex(s); len(m) == 2 && m[0] == 0 {
			s = s[m[1]:]
		}
	}
	const mintlifyNeedle = "this documentation is built and hosted on [mintlify]("
	tailStart := len(s) - 600
	if tailStart < 0 {
		tailStart = 0
	}
	tailLow := asciiLowerExtractString(s[tailStart:])
	if rel := strings.LastIndex(tailLow, mintlifyNeedle); rel >= 0 {
		absIdx := tailStart + rel
		if reMintlifyFooterSan.MatchString(s[absIdx:]) {
			cut := absIdx
			for cut > 0 && (s[cut-1] == '\n' || s[cut-1] == '\r') {
				cut--
			}
			s = s[:cut]
		}
	}
	return s
}

const (
	mdFlagDirtyChar  uint16 = 1 << iota // < 0x20 (except \t, \n) or >= 0x7F
	mdFlagNewline                       // '\n'
	mdFlagBacktick                      // '`'
	mdFlagTilde                         // '~'
	mdFlagLt                            // '<'
	mdFlagAmp                           // '&'
	mdFlagOpenBrack                     // '['
	mdFlagCloseBrack                    // ']'
	mdFlagColon                         // ':'
	mdFlagSlash                         // '/'
	mdFlagOpenBrace                     // '{'
	mdFlagQuest                         // '?'
)

var mdCharFlagTable = func() [256]uint16 {
	var t [256]uint16
	for i := 0; i < 256; i++ {
		if (i < 0x20 && i != '\t' && i != '\n') || i >= 0x7F {
			t[i] |= mdFlagDirtyChar
		}
	}
	t['\n'] |= mdFlagNewline
	t['`'] |= mdFlagBacktick
	t['~'] |= mdFlagTilde
	t['<'] |= mdFlagLt
	t['&'] |= mdFlagAmp
	t['['] |= mdFlagOpenBrack
	t[']'] |= mdFlagCloseBrack
	t[':'] |= mdFlagColon
	t['/'] |= mdFlagSlash
	t['{'] |= mdFlagOpenBrace
	t['?'] |= mdFlagQuest
	return t
}()

func scanMdCharFlags(s string) uint16 {
	tbl := mdCharFlagTable
	var flags uint16
	i := 0
	n := len(s)
	for ; i+8 <= n; i += 8 {
		flags |= tbl[s[i]] | tbl[s[i+1]] | tbl[s[i+2]] | tbl[s[i+3]] |
			tbl[s[i+4]] | tbl[s[i+5]] | tbl[s[i+6]] | tbl[s[i+7]]
	}
	for ; i < n; i++ {
		flags |= tbl[s[i]]
	}
	return flags
}

// SanitizeMarkdownWithOptions sanitizes Markdown with optional PDF page marker preservation.
func SanitizeMarkdownWithOptions(md, baseURL string, allowPdfPageMarkers bool) string {
	if md == "" {
		return ""
	}
	bounded := md
	if len(bounded) > maxSanitizeMarkdownScanBytes {
		cut := maxSanitizeMarkdownScanBytes
		floor := maxSanitizeMarkdownScanBytes - 3
		for cut > floor && cut > 0 && (bounded[cut]&0xC0) == 0x80 {
			cut--
		}
		bounded = bounded[:cut]
	}

	flags := scanMdCharFlags(bounded)
	var cleaned string
	if flags&mdFlagDirtyChar == 0 {
		cleaned = bounded
	} else {
		cleaned = normalizeMarkdownLineEndings(stripInvisibleSmugglingChars(bounded))
	}
	cleaned = trimLeadingBlankLinesAndTrailingASCII(stripMarkdownFrontmatterBody(cleaned))
	if cleaned == "" {
		return ""
	}
	cleaned = stripMintlifyDocHygieneBanners(cleaned)
	if cleaned == "" {
		return ""
	}
	const complexProseMask = mdFlagDirtyChar | mdFlagNewline | mdFlagBacktick | mdFlagTilde |
		mdFlagLt | mdFlagAmp | mdFlagOpenBrace | mdFlagQuest | mdFlagColon | mdFlagSlash
	const bracketPairMask = mdFlagOpenBrack | mdFlagCloseBrack
	if flags&complexProseMask == 0 && (flags&bracketPairMask) != bracketPairMask {
		return trimASCIIWhitespaceLinear(cleaned)
	}

	_, parts := recognizeAndHardenMarkdownFences(cleaned, true)
	if len(parts) == 1 && !allowPdfPageMarkers && canFastEscapeCodeSpanOnlyLtInProse(parts[0]) {
		return trimASCIIWhitespaceLinear(replaceAllLtFast(parts[0]))
	}

	sanitizedParts := make([]string, len(parts))
	proseModified := false
	for idx, part := range parts {
		if idx%2 == 1 {
			sanitizedParts[idx] = cleanCodeFenceSegment(part)
			continue
		}
		sp := sanitizeProseSegment(part, baseURL, allowPdfPageMarkers, idx == len(parts)-1)
		sanitizedParts[idx] = sp
		if sp != part {
			proseModified = true
		}
	}
	for idx := range sanitizedParts {
		if idx%2 == 0 {
			deduped := dedupeConsecutiveStandaloneLinkParagraphs(sanitizedParts[idx])
			if deduped != sanitizedParts[idx] {
				sanitizedParts[idx] = deduped
				proseModified = true
			}
		}
	}

	var assembled string
	if len(sanitizedParts) == 1 {
		assembled = sanitizedParts[0]
	} else {
		var sb strings.Builder
		total := 0
		for _, p := range sanitizedParts {
			total += len(p)
		}
		sb.Grow(total)
		for _, p := range sanitizedParts {
			sb.WriteString(p)
		}
		assembled = sb.String()
	}

	// Re-harden, re-split, and re-escape whenever fenced code markers exist and prose was modified so any fence
	// boundary shifted or exposed by prose HTML/comment/link stripping is guaranteed fail-closed across all renderers.
	if proseModified && (strings.Contains(assembled, "```") || strings.Contains(assembled, "~~~")) {
		_, reParts := recognizeAndHardenMarkdownFences(assembled, true)
		var rsb strings.Builder
		rtotal := 0
		for _, rp := range reParts {
			rtotal += len(rp)
		}
		rsb.Grow(rtotal)
		for idx, rp := range reParts {
			if idx%2 == 1 {
				rsb.WriteString(cleanCodeFenceSegment(rp))
				continue
			}
			p := stripInvisibleSmugglingChars(rp)
			p = neutralizeAllUnsafeMarkdownLinksLinear(p)
			p = escapeResidualLtPreservingCodeSpansLinear(p, allowPdfPageMarkers)
			p = escapePostStripProseFences(p)
			rsb.WriteString(p)
		}
		assembled = rsb.String()
	}

	return trimASCIIWhitespaceLinear(assembled)
}

func isASCIIWhitespaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func trimLeadingBlankLinesAndTrailingASCII(s string) string {
	start := 0
	n := len(s)
	for start < n {
		p := start
		for p < n && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		if p < n && s[p] == '\n' {
			start = p + 1
			continue
		}
		if p >= n {
			return ""
		}
		break
	}
	end := n
	for end > start && isASCIIWhitespaceByte(s[end-1]) {
		end--
	}
	if end <= start {
		return ""
	}
	return s[start:end]
}

func isBlankASCIILine(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != ' ' && c != '\t' && c != '\r' {
			return false
		}
	}
	return true
}

func trimASCIISpaceTab(s string) string {
	start := 0
	end := len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

func trimASCIIWhitespaceLinear(s string) string {
	start := 0
	end := len(s)
	for start < end && isASCIIWhitespaceByte(s[start]) {
		start++
	}
	for end > start && isASCIIWhitespaceByte(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isSafePrintableASCIIByte(b byte) bool {
	return (b >= 0x20 && b <= 0x7E) || b == '\n' || b == '\t' || b == '\r'
}

func stripInvisibleSmugglingChars(s string) string {
	if s == "" {
		return ""
	}
	// Fast pure-printable-ASCII scan with zero global table lookups (avoids runtime.raceread overhead under -race).
	purePrintable := true
	i := 0
	n := len(s)
	for ; i+8 <= n; i += 8 {
		b0, b1, b2, b3 := s[i], s[i+1], s[i+2], s[i+3]
		b4, b5, b6, b7 := s[i+4], s[i+5], s[i+6], s[i+7]
		m := (int(b0) - 0x20) | (int(b1) - 0x20) | (int(b2) - 0x20) | (int(b3) - 0x20) |
			(int(b4) - 0x20) | (int(b5) - 0x20) | (int(b6) - 0x20) | (int(b7) - 0x20) |
			(0x7E - int(b0)) | (0x7E - int(b1)) | (0x7E - int(b2)) | (0x7E - int(b3)) |
			(0x7E - int(b4)) | (0x7E - int(b5)) | (0x7E - int(b6)) | (0x7E - int(b7))
		if m < 0 {
			if !isSafePrintableASCIIByte(b0) || !isSafePrintableASCIIByte(b1) || !isSafePrintableASCIIByte(b2) || !isSafePrintableASCIIByte(b3) ||
				!isSafePrintableASCIIByte(b4) || !isSafePrintableASCIIByte(b5) || !isSafePrintableASCIIByte(b6) || !isSafePrintableASCIIByte(b7) {
				purePrintable = false
				break
			}
		}
	}
	if purePrintable {
		for ; i < n; i++ {
			if !isSafePrintableASCIIByte(s[i]) {
				purePrintable = false
				break
			}
		}
	}
	if purePrintable {
		return s
	}

	var sb strings.Builder
	hasStripped := false
	lastCopy := 0
	for i < n {
		for i+8 <= n {
			b0, b1, b2, b3 := s[i], s[i+1], s[i+2], s[i+3]
			b4, b5, b6, b7 := s[i+4], s[i+5], s[i+6], s[i+7]
			m := (int(b0) - 0x20) | (int(b1) - 0x20) | (int(b2) - 0x20) | (int(b3) - 0x20) |
				(int(b4) - 0x20) | (int(b5) - 0x20) | (int(b6) - 0x20) | (int(b7) - 0x20) |
				(0x7E - int(b0)) | (0x7E - int(b1)) | (0x7E - int(b2)) | (0x7E - int(b3)) |
				(0x7E - int(b4)) | (0x7E - int(b5)) | (0x7E - int(b6)) | (0x7E - int(b7))
			if m < 0 &&
				(!isSafePrintableASCIIByte(b0) || !isSafePrintableASCIIByte(b1) || !isSafePrintableASCIIByte(b2) || !isSafePrintableASCIIByte(b3) ||
					!isSafePrintableASCIIByte(b4) || !isSafePrintableASCIIByte(b5) || !isSafePrintableASCIIByte(b6) || !isSafePrintableASCIIByte(b7)) {
				break
			}
			i += 8
		}
		if i >= n {
			break
		}
		// Strip ANSI CSI sequences: \x1b\[[0-9;?]*[ -/]*[@-~]
		if s[i] == 0x1B && i+1 < n && s[i+1] == '[' {
			p := i + 2
			for p < n && ((s[p] >= '0' && s[p] <= '9') || s[p] == ';' || s[p] == '?') {
				p++
			}
			for p < n && s[p] >= ' ' && s[p] <= '/' {
				p++
			}
			if p < n && s[p] >= '@' && s[p] <= '~' {
				if !hasStripped {
					sb.Grow(n)
					hasStripped = true
				}
				sb.WriteString(s[lastCopy:i])
				i = p + 1
				lastCopy = i
				continue
			}
		}
		if s[i] < 0x80 {
			b := s[i]
			if b == 0x7F || (b < 0x20 && b != '\t' && b != '\n' && b != '\r') {
				if !hasStripped {
					sb.Grow(n)
					hasStripped = true
				}
				sb.WriteString(s[lastCopy:i])
				i++
				lastCopy = i
				continue
			}
			i++
			continue
		}
		if s[i] == 0xC2 && i+1 < n && s[i+1] >= 0xA0 && s[i+1] <= 0xBF && s[i+1] != 0xAD {
			i += 2
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 {
			s = strings.ToValidUTF8(s, "\uFFFD")
			n = len(s)
			i = 0
			lastCopy = 0
			hasStripped = false
			sb.Reset()
			continue
		}
		if (r >= 0x0080 && r <= 0x009F && r != 0x0085) ||
			r == 0x00AD || r == 0x061C || r == 0x180E ||
			(r >= 0x200B && r <= 0x200F) ||
			(r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2060 && r <= 0x206F) ||
			r == 0xFEFF ||
			(r >= 0xE0000 && r <= 0xE007F) ||
			(r >= 0xE0100 && r <= 0xE01EF) {
			if !hasStripped {
				sb.Grow(n)
				hasStripped = true
			}
			sb.WriteString(s[lastCopy:i])
			i += w
			lastCopy = i
			continue
		}
		i += w
	}
	if !hasStripped {
		return s
	}
	sb.WriteString(s[lastCopy:])
	return sb.String()
}

func normalizeMarkdownLineEndings(s string) string {
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			sb.WriteByte('\n')
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func stripMarkdownFrontmatterBody(md string) string {
	if !strings.HasPrefix(md, "---\n") {
		return md
	}
	headLim := minInt(len(md), 4200)
	head := md[:headLim]
	closeRel := strings.Index(head[4:], "\n---")
	if closeRel < 0 {
		return md
	}
	closeIdx := 4 + closeRel
	if closeIdx > 4004 {
		return md
	}
	afterClose := closeIdx + 4
	if afterClose < len(md) && md[afterClose] != '\n' {
		return md
	}
	for afterClose < len(md) && md[afterClose] == '\n' {
		afterClose++
	}
	fmBlock := head[4:closeIdx]
	hasYamlKV := false
	for _, line := range strings.Split(fmBlock, "\n") {
		trimmed := trimASCIISpaceTab(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			continue
		}
		keyPart := strings.TrimRight(trimmed[:colon], " \t")
		if len(keyPart) == 0 || len(keyPart) > 64 {
			continue
		}
		validKey := true
		for i := 0; i < len(keyPart); i++ {
			c := keyPart[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
				validKey = false
				break
			}
		}
		if validKey {
			hasYamlKV = true
			break
		}
	}
	if !hasYamlKV {
		return md
	}
	return md[afterClose:]
}

func isHTMLTagStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '/' || b == '!' || b == '?'
}

func isASCIIPunctByte(b byte) bool {
	return (b >= '!' && b <= '/') || (b >= ':' && b <= '@') || (b >= '[' && b <= '`') || (b >= '{' && b <= '~')
}

func isASCIIAlnumExtract(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isBackslashEscapedAt(s string, idx int) bool {
	bs := 0
	for p := idx - 1; p >= 0 && s[p] == '\\'; p-- {
		bs++
	}
	return (bs & 1) == 1
}

func measureLeadingIndentCols(raw string) (cols int, bytePos int, isBlank bool) {
	i := 0
	for i < len(raw) {
		ch := raw[i]
		if ch == ' ' {
			cols++
			i++
		} else if ch == '\t' {
			cols += 4 - (cols % 4)
			i++
		} else {
			break
		}
	}
	return cols, i, i >= len(raw)
}

func findThematicBreakMismatch(raw string, leadCols int, leadPos int, ch byte) int {
	if leadCols > 3 || leadPos >= len(raw) {
		return leadPos
	}
	count := 0
	for i := leadPos; i < len(raw); i++ {
		c := raw[i]
		if c == ch {
			count++
		} else if c != ' ' && c != '\t' {
			return i
		}
	}
	if count >= 3 {
		return -1
	}
	return len(raw)
}

func normalizeUnicodeLineSeparators(md string) string {
	if !strings.Contains(md, "\u2028") && !strings.Contains(md, "\u2029") && !strings.Contains(md, "\u0085") {
		return md
	}
	r := strings.ReplaceAll(md, "\u2028", " ")
	r = strings.ReplaceAll(r, "\u2029", " ")
	return strings.ReplaceAll(r, "\u0085", " ")
}

func collapseExcessBlankLines(s string) string {
	first := strings.Index(s, "\n\n\n")
	if first < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	pos := 0
	for {
		rel := strings.Index(s[pos:], "\n\n\n")
		if rel < 0 {
			sb.WriteString(s[pos:])
			break
		}
		hit := pos + rel
		sb.WriteString(s[pos : hit+2])
		p := hit + 3
		for p < len(s) && s[p] == '\n' {
			p++
		}
		pos = p
	}
	return sb.String()
}

func isStandaloneHttpLinkParagraph(s string) bool {
	if len(s) < 12 || s[0] != '[' || s[len(s)-1] != ')' || strings.IndexByte(s, '\n') >= 0 {
		return false
	}
	closeBr := strings.Index(s, "](")
	if closeBr <= 1 {
		return false
	}
	if strings.IndexByte(s[1:closeBr], ']') >= 0 {
		return false
	}
	urlPart := s[closeBr+2 : len(s)-1]
	low := asciiLowerExtractString(urlPart[:minInt(len(urlPart), 9)])
	if !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
		return false
	}
	for i := 0; i < len(urlPart); i++ {
		if urlPart[i] <= 32 || urlPart[i] == ')' {
			return false
		}
	}
	return true
}

func dedupeConsecutiveStandaloneLinkParagraphs(prose string) string {
	if !strings.Contains(prose, "](") || !strings.Contains(prose, "\n\n") {
		return prose
	}
	var blocks []string
	i := 0
	for i < len(prose) {
		rel := strings.Index(prose[i:], "\n\n")
		if rel < 0 {
			blocks = append(blocks, prose[i:])
			break
		}
		bEnd := i + rel
		blocks = append(blocks, prose[i:bEnd])
		i = bEnd + 2
		for i < len(prose) && prose[i] == '\n' {
			i++
		}
	}
	if len(blocks) < 2 {
		return prose
	}
	out := make([]string, 0, len(blocks))
	changed := false
	for _, b := range blocks {
		tr := trimASCIIWhitespaceLinear(b)
		prev := ""
		if len(out) > 0 {
			prev = trimASCIIWhitespaceLinear(out[len(out)-1])
		}
		if tr != "" && tr == prev && isStandaloneHttpLinkParagraph(tr) {
			changed = true
			continue
		}
		out = append(out, b)
	}
	if !changed {
		return prose
	}
	return strings.Join(out, "\n\n")
}

func escapePostStripProseFences(s string) string {
	if !strings.Contains(s, "```") && !strings.Contains(s, "~~~") {
		return s
	}
	lines := strings.Split(s, "\n")
	changed := false
	for idx, pLine := range lines {
		if !strings.Contains(pLine, "```") && !strings.Contains(pLine, "~~~") {
			continue
		}
		prefixLen, _ := scanContainerPrefixLinear(pLine)
		q := prefixLen
		for q < len(pLine) && (pLine[q] == ' ' || pLine[q] == '\t') {
			q++
		}
		if q+3 <= len(pLine) {
			fc := pLine[q]
			if (fc == '`' || fc == '~') && pLine[q+1] == fc && pLine[q+2] == fc {
				fe := q + 3
				for fe < len(pLine) && pLine[fe] == fc {
					fe++
				}
				tail := pLine[fe:]
				if !(fc == '`' && strings.IndexByte(tail, '`') >= 0) {
					lines[idx] = pLine[:q] + strings.Repeat(`\`+string(fc), fe-q) + tail
					changed = true
				}
			}
		}
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

func sanitizeProseSegment(part, baseURL string, allowPdfPageMarkers bool, isLastSegment bool) string {
	if part == "" {
		return ""
	}
	hadLeadingNL := strings.HasPrefix(part, "\n")
	hadTrailingNL := !isLastSegment && strings.HasSuffix(part, "\n")
	firstDetached := escapeGfmTaskListCheckboxesLinear(detachBareUrlsFromCodeSpansLinear(part))
	proseWork := firstDetached

	// Strip JSX / MDX inline comments `{/* ... */}` linearly
	if strings.Contains(proseWork, "{/*") {
		var outJsx strings.Builder
		outJsx.Grow(len(proseWork))
		cur := 0
		for cur < len(proseWork) {
			rel := strings.Index(proseWork[cur:], "{/*")
			if rel < 0 {
				outJsx.WriteString(proseWork[cur:])
				break
			}
			start := cur + rel
			outJsx.WriteString(proseWork[cur:start])
			endRel := strings.Index(proseWork[start+3:], "*/}")
			if endRel < 0 {
				outJsx.WriteString(proseWork[start:])
				break
			}
			cur = start + 3 + endRel + 3
		}
		proseWork = outJsx.String()
	}

	var inlineCodeStash []string
	if (strings.IndexByte(proseWork, '<') >= 0 && (strings.IndexByte(proseWork, '>') >= 0 || strings.Contains(proseWork, "<!--"))) ||
		strings.Contains(proseWork, ":::") ||
		strings.IndexByte(proseWork, '&') >= 0 {
		proseWork = stashMarkdownInlineCodeSpansLinear(proseWork, &inlineCodeStash)
	}

	if strings.Contains(proseWork, "<!--") {
		proseWork = stripHtmlCommentsLinear(proseWork, allowPdfPageMarkers)
	}

	if strings.IndexByte(proseWork, '<') >= 0 && strings.IndexByte(proseWork, '>') >= 0 {
		proseWork = stripDangerousHTMLSubtrees(proseWork)
		if strings.IndexByte(proseWork, '<') >= 0 && strings.IndexByte(proseWork, '>') >= 0 {
			proseWork = stripSanitizeHiddenAndChromeSubtrees(proseWork)
		}
	}

	if strings.Contains(proseWork, ":::") {
		proseWork = reAdmonitionDirectiveSan.ReplaceAllStringFunc(proseWork, func(m string) string {
			sub := reAdmonitionDirectiveSan.FindStringSubmatch(m)
			if len(sub) < 2 {
				return m
			}
			kindRaw := sub[1]
			kindLabel := strings.ToUpper(kindRaw[:1]) + strings.ToLower(kindRaw[1:])
			custom := strings.TrimSpace(sub[2])
			if custom != "" && !strings.EqualFold(custom, kindRaw) {
				return "\n\n**" + kindLabel + ": " + custom + "**\n\n"
			}
			return "\n\n**" + kindLabel + "**\n\n"
		})
		proseWork = reAdmonitionCloseSan.ReplaceAllString(proseWork, "")
	}

	if strings.IndexByte(proseWork, '<') >= 0 && strings.IndexByte(proseWork, '>') >= 0 {
		proseWork = convertInlineHTMLInProse(proseWork, baseURL, &inlineCodeStash)
	}

	alreadyResolvedLinks := false
	if strings.IndexByte(proseWork, '&') >= 0 &&
		(strings.Contains(proseWork, "](") || strings.IndexByte(proseWork, '<') >= 0 || strings.Contains(proseWork, "]:")) {
		proseWork = sanitizeAndResolveMarkdownProseLinksLinear(proseWork, baseURL)
		alreadyResolvedLinks = true
	}
	proseAfterLinks := proseWork
	proseWork = decodeMarkdownProseEntitiesPreservingLinksAndLt(proseWork)
	if len(inlineCodeStash) > 0 {
		proseWork = restoreMarkdownInlineCodeStash(proseWork, inlineCodeStash)
		alreadyResolvedLinks = false
	}
	if strings.IndexByte(proseWork, '?') >= 0 && indexFoldASCIIExtract(proseWork, "helpful?") >= 0 {
		proseWork = reHelpfulPromptSan.ReplaceAllString(proseWork, "\n")
	}
	if isLastSegment {
		tailStart := len(proseWork) - 2000
		if tailStart < 0 {
			tailStart = 0
		}
		if rel := strings.LastIndex(asciiLowerExtractString(proseWork[tailStart:]), "\n## on this page"); rel >= 0 {
			absIdx := tailStart + rel
			if reOnThisPageTailSan.MatchString(proseWork[absIdx:]) {
				proseWork = proseWork[:absIdx]
			}
		}
	}
	var detached string
	if proseWork == firstDetached && len(inlineCodeStash) == 0 {
		detached = proseWork
	} else {
		detached = escapeGfmTaskListCheckboxesLinear(detachBareUrlsFromCodeSpansLinear(proseWork))
	}
	resolved := detached
	if !alreadyResolvedLinks || detached != proseAfterLinks {
		resolved = sanitizeAndResolveMarkdownProseLinksLinear(detached, baseURL)
	}
	escaped := escapeResidualLtPreservingCodeSpansLinear(resolved, allowPdfPageMarkers)
	fenceSafe := escapePostStripProseFences(escaped)
	collapsed := collapseExcessBlankLines(fenceSafe)
	hadTrailingBlankLine := !isLastSegment && strings.HasSuffix(part, "\n\n")
	if collapsed == "" {
		if hadTrailingBlankLine && hadLeadingNL {
			return "\n\n"
		}
		if hadLeadingNL || hadTrailingNL {
			return "\n"
		}
		return ""
	}
	if hadLeadingNL && !strings.HasPrefix(collapsed, "\n") {
		collapsed = "\n" + collapsed
	}
	if hadTrailingBlankLine {
		if !strings.HasSuffix(collapsed, "\n") {
			collapsed = collapsed + "\n\n"
		} else if !strings.HasSuffix(collapsed, "\n\n") {
			collapsed = collapsed + "\n"
		}
	} else if hadTrailingNL {
		if !strings.HasSuffix(collapsed, "\n") {
			collapsed = collapsed + "\n"
		} else if hadLeadingNL && len(part) >= 2 && collapsed == "\n" {
			collapsed = "\n\n"
		}
	}
	return collapsed
}

func stripInvisibleAndNUL(s string) string {
	return stripInvisibleSmugglingChars(s)
}

// stripTagsInlineLinear strips HTML/XML tags in guaranteed O(N) time (<= 3N byte visits even on adversarial
// `<"*n` or `<'*n` without closing quotes, while respecting quoted `>` inside valid attributes like `<a href="x>y">`).
func stripTagsInlineLinear(input string) string {
	return stripTagsInlineImpl(input, false)
}

func inlineTagNameLower(input string, ltIdx, gtIdx int) string {
	start := ltIdx + 1
	if start < gtIdx && input[start] == '/' {
		start++
	}
	end := start
	for end < gtIdx {
		c := input[end]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			end++
			continue
		}
		break
	}
	if end == start {
		return ""
	}
	return asciiLowerExtractString(input[start:end])
}

func stripTagsInlineEscapingBracketEntities(input string) string {
	return stripTagsInlineImpl(input, true)
}

func stripTagsInlineImpl(input string, escapeBracketEntities bool) string {
	if input == "" {
		return ""
	}
	decodeAndJoin := func(raw string) string {
		var unescaped string
		if escapeBracketEntities {
			unescaped = decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(raw)
		} else {
			unescaped = stripInvisibleSmugglingChars(html.UnescapeString(raw))
		}
		return strings.Join(strings.Fields(unescaped), " ")
	}
	if strings.IndexByte(input, '<') < 0 || strings.IndexByte(input, '>') < 0 {
		return decodeAndJoin(input)
	}

	var sb strings.Builder
	sb.Grow(len(input))
	n := len(input)
	noCloseDouble := false
	noCloseSingle := false
	cachedPlainGt := -1
	i := 0

	for i < n {
		if input[i] != '<' {
			sb.WriteByte(input[i])
			i++
			continue
		}
		if i+1 >= n || !isHTMLTagStartByte(input[i+1]) {
			sb.WriteByte('<')
			i++
			continue
		}
		if noCloseDouble && noCloseSingle {
			if cachedPlainGt < i+1 {
				rel := strings.IndexByte(input[i+1:], '>')
				if rel < 0 {
					sb.WriteString(input[i:])
					break
				}
				cachedPlainGt = i + 1 + rel
			}
			if !isIntraWordInlineTag(inlineTagNameLower(input, i, cachedPlainGt)) {
				sb.WriteByte(' ')
			}
			i = cachedPlainGt + 1
			continue
		}

		j := i + 1
		var quote byte
		for j < n {
			c := input[j]
			if quote != 0 {
				if c == quote {
					quote = 0
				}
			} else {
				if c == '"' && !noCloseDouble && htmlquote.OpensValue(input, j) {
					quote = '"'
				} else if c == '\'' && !noCloseSingle && htmlquote.OpensValue(input, j) {
					quote = '\''
				} else if c == '>' {
					break
				}
			}
			j++
		}
		if j < n && input[j] == '>' {
			if !isIntraWordInlineTag(inlineTagNameLower(input, i, j)) {
				sb.WriteByte(' ')
			}
			i = j + 1
			continue
		}
		if quote == 0 {
			sb.WriteString(input[i:])
			break
		}
		if quote == '"' {
			noCloseDouble = true
		} else {
			noCloseSingle = true
		}
	}

	return decodeAndJoin(sb.String())
}
