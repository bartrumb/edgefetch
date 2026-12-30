package extract

// This file tracks CommonMark code-fence state across arbitrary offsets (`SanitizeMarkdownPageSlice`
// and `MarkdownSliceCheckpoint`) and extracts HTML attributes by CSS selector. It works with
// `sanitize_fences.go` and `internal/artifactpage` when callers page through a stored Markdown
// artifact via `read_artifact`. Reopening or escaping fences across slice boundaries ensures that
// cutting a page mid-fence never turns inert HTML inside a code block into live markup, while
// HTML attribute scans stop at `maxHTMLScanBytesSlice` (2 MiB).

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

const maxHTMLScanBytesSlice = 2 * 1024 * 1024

// MarkdownSliceEscapedUntrusted records an escaped untrusted fence opener across slice checkpoints.
type MarkdownSliceEscapedUntrusted struct {
	Ch             string `json:"ch"`
	Len            int    `json:"len"`
	NeedBlockquote bool   `json:"needBlockquote"`
}

// MarkdownSliceCheckpoint stores canonical CommonMark fence-recognizer state at periodic offsets.
type MarkdownSliceCheckpoint struct {
	Pos                   int                            `json:"pos"`
	UTF16Pos              *int                           `json:"utf16Pos,omitempty"`
	InFence               bool                           `json:"inFence"`
	FenceChar             string                         `json:"fenceChar"`
	FenceLen              int                            `json:"fenceLen"`
	EffectiveFenceLen     int                            `json:"effectiveFenceLen"`
	FenceIndent           int                            `json:"fenceIndent"`
	ActiveListIndent      int                            `json:"activeListIndent"`
	ListIndents           []int                          `json:"listIndents,omitempty"`
	PrevLineWasParagraph  bool                           `json:"prevLineWasParagraph"`
	PrevLineWasAsciiBlank bool                           `json:"prevLineWasAsciiBlank"`
	PossiblyInList        bool                           `json:"possiblyInList"`
	EscapedUntrusted      *MarkdownSliceEscapedUntrusted `json:"escapedUntrusted"`
}

// ReopenedMarkdownFence describes an open top-level fenced code block carried into a slice.
type ReopenedMarkdownFence struct {
	Ch           string `json:"ch"`
	Len          int    `json:"len"`
	EffectiveLen int    `json:"effectiveLen,omitempty"`
}

// MarkdownFenceRecognizerState represents the exported state of the canonical CommonMark fence recognizer.
type MarkdownFenceRecognizerState struct {
	InFence               bool
	FenceChar             string
	FenceLen              int
	EffectiveFenceLen     int
	PrevLineWasAsciiBlank bool
	PossiblyInList        bool
	EscapedUntrusted      *MarkdownSliceEscapedUntrusted
}

// RecognizeMarkdownFencesOptions configures RecognizeAndHardenMarkdownFences.
type RecognizeMarkdownFencesOptions struct {
	Harden                        bool
	PreserveCrLf                  bool
	InitialReopenedFence          *ReopenedMarkdownFence
	InitialState                  *MarkdownFenceRecognizerState
	SkipLeadingSeparatorEmptyLine bool
}

// AttrSelectorSpec specifies a CSS selector and target HTML attribute name for ExtractHTMLAttributesBySelectors.
type AttrSelectorSpec struct {
	Selector  string `json:"selector"`
	Attribute string `json:"attribute"`
}

// AttrSelectorItem holds extracted HTML attribute values matching an AttrSelectorSpec.
type AttrSelectorItem struct {
	Selector  string   `json:"selector"`
	Attribute string   `json:"attribute"`
	Values    []string `json:"values"`
}

var (
	reAttrSelectorBracketSlice = newLazyRegexp(`\[([a-zA-Z0-9_:-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]`)
	reAttrSelectorIDSlice      = newLazyRegexp(`#([a-zA-Z0-9_-]+)`)
	reAttrSelectorClassSlice   = newLazyRegexp(`\.([a-zA-Z0-9_-]+)`)
	reSimpleTagNameSlice       = newLazyRegexp(`^[a-zA-Z][a-zA-Z0-9-]*$`)
	reOpenTagAttrPairSlice     = newLazyRegexp(`([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*(?:=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	reJsonLdScriptTypeSlice    = newLazyRegexp(`(?i)\btype[ \t\r\n]*=[ \t\r\n]*(?:"application/ld\+json(?:[ \t]*;[^"]*)?[ \t]*"|'application/ld\+json(?:[ \t]*;[^']*)?[ \t]*'|application/ld\+json(?:;[^ \t\r\n"'>]*)?(?:[ \t\r\n/>]|$))`)
	reProductTypeNameSlice     = newLazyRegexp(`(?i)^(?:schema:)?(?:Product|ProductGroup|IndividualProduct|SoftwareApplication)$`)
	reSchemaOrgPrefixSlice     = newLazyRegexp(`(?i)^https?://schema\.org/`)
	reBarcodeProductPathSlice  = newLazyRegexp(`(?i)/product/(\d{8}|\d{12,14})(?:/|$)`)
)

// NormalizeStrictGTIN validates and returns a canonical GTIN consisting solely of
// 8, 12, 13, or 14 ASCII digits (`^(?:[0-9]{8}|[0-9]{12,14})$`), rejecting store IDs,
// hex strings, SKUs, 9/10/11-digit codes, and ISBN-10s.
func NormalizeStrictGTIN(raw string) string {
	s := strings.TrimSpace(raw)
	n := len(s)
	if n != 8 && (n < 12 || n > 14) {
		return ""
	}
	for i := 0; i < n; i++ {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
	}
	return s
}

var dangerousBlockTagsSlice = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"template": true,
	"iframe":   true,
	"svg":      true,
	"object":   true,
	"embed":    true,
}

func minIntSlice(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxIntSlice(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func asciiLowerSlice(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	buf := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b |= 0x20
		}
		buf[i] = b
	}
	return string(buf)
}

func isAsciiSpaceOrTabOnlySlice(s string, start, end int) bool {
	if start < 0 {
		start = 0
	}
	if end > len(s) {
		end = len(s)
	}
	for i := start; i < end; i++ {
		c := s[i]
		if c != ' ' && c != '\t' {
			return false
		}
	}
	return true
}

// UTF16OffsetToByteOffset converts a JavaScript/UTF-16 code-unit offset into a valid UTF-8 byte offset in s.
func UTF16OffsetToByteOffset(s string, utf16Off int) int {
	if utf16Off <= 0 || s == "" {
		return 0
	}
	byteIdx := 0
	u16Idx := 0
	n := len(s)
	for byteIdx < n && u16Idx < utf16Off {
		for byteIdx < n && u16Idx < utf16Off && s[byteIdx] < 0x80 {
			byteIdx++
			u16Idx++
		}
		if byteIdx >= n || u16Idx >= utf16Off {
			break
		}
		r, w := utf8.DecodeRuneInString(s[byteIdx:])
		if r > 0xFFFF {
			if u16Idx+1 == utf16Off {
				return byteIdx
			}
			u16Idx += 2
			byteIdx += w
		} else {
			u16Idx++
			byteIdx += w
		}
	}
	return byteIdx
}

// NeutralizeAllUnsafeMarkdownLinks neutralizes disallowed inline `](...)` destinations, `[id]: ...`
// reference definitions, and bare `//host.tld` protocol-relative URLs in linear O(N) time.
func NeutralizeAllUnsafeMarkdownLinks(prose string) string {
	return neutralizeAllUnsafeMarkdownLinksLinear(prose)
}

// IsDisallowedMarkdownLinkDestination reports whether rawHref violates the strict fail-closed URI allowlist.
func IsDisallowedMarkdownLinkDestination(rawHref string) bool {
	if rawHref == "" {
		return false
	}
	if len(rawHref) > 8192 {
		return true
	}
	if isDisallowedMarkdownLinkDestination(rawHref) {
		return true
	}
	// Enforce TS 4,096-codepoint clean ceiling on delimiter-free oversize destinations.
	if len(rawHref) > 4096 {
		unescaped := rawHref
		if strings.IndexByte(unescaped, '\\') >= 0 {
			var sb strings.Builder
			sb.Grow(len(unescaped))
			for i := 0; i < len(unescaped); i++ {
				if unescaped[i] == '\\' && i+1 < len(unescaped) && isASCIIPunctByte(unescaped[i+1]) {
					sb.WriteByte(unescaped[i+1])
					i++
				} else {
					sb.WriteByte(unescaped[i])
				}
			}
			unescaped = sb.String()
		}
		decoded := decodeURIEntitiesLinear(unescaped)
		cpCount := 0
		sawDelim := false
		for _, r := range decoded {
			if isIgnorableURIRune(r) {
				continue
			}
			if r == '/' || r == '?' || r == '#' || r == ':' {
				sawDelim = true
			}
			cpCount++
			if cpCount >= 256 && sawDelim {
				break
			}
			if cpCount > 4096 {
				return true
			}
		}
	}
	return false
}

// EscapeAllResidualLtInProse escapes every `<` to `&lt;` outside verified standalone PDF page markers.
func EscapeAllResidualLtInProse(prose string, allowPdfPageMarkers bool) string {
	return escapeAllResidualLtInProseLinear(prose, allowPdfPageMarkers)
}

// StripInvisibleSmugglingChars strips invisible Unicode Tag smuggling, variation selectors, bidi controls,
// zero-width characters, ANSI CSI sequences, and raw C0/C1 control bytes.
func StripInvisibleSmugglingChars(s string) string {
	return stripInvisibleSmugglingChars(s)
}

func normalizeMarkdownLineEndingsUpfrontSlice(raw string) string {
	if strings.IndexByte(raw, '\r') < 0 &&
		!strings.Contains(raw, "\u0085") &&
		!strings.Contains(raw, "\u2028") &&
		!strings.Contains(raw, "\u2029") {
		return raw
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for i := 0; i < len(raw); {
		b := raw[i]
		if b == '\r' {
			sb.WriteByte('\n')
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			continue
		}
		if b < 0x80 {
			sb.WriteByte(b)
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(raw[i:])
		if r == 0x0085 || r == 0x2028 || r == 0x2029 {
			sb.WriteByte(' ')
		} else {
			sb.WriteString(raw[i : i+w])
		}
		i += w
	}
	return sb.String()
}

func normalizeSliceLineEndingsSlice(s string) (out string, hadMultiByteLineSep bool) {
	hasCR := strings.IndexByte(s, '\r') >= 0
	hasNEL := strings.Contains(s, "\u0085")
	hasLS := strings.Contains(s, "\u2028") || strings.Contains(s, "\u2029")
	if !hasCR && !hasNEL && !hasLS {
		return s, false
	}
	// Check if every '\r' is already part of '\r\n' when no Unicode line separators exist.
	if !hasNEL && !hasLS {
		hasBareCR := false
		for i := 0; i < len(s); i++ {
			if s[i] == '\r' && (i+1 >= len(s) || s[i+1] != '\n') {
				hasBareCR = true
				break
			}
		}
		if !hasBareCR {
			return s, false
		}
		buf := []byte(s)
		for i := 0; i < len(buf); i++ {
			if buf[i] == '\r' && (i+1 >= len(buf) || buf[i+1] != '\n') {
				buf[i] = '\n'
			}
		}
		return string(buf), false
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		b := s[i]
		if b == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				sb.WriteString("\r\n")
				i += 2
			} else {
				sb.WriteByte('\n')
				i++
			}
			continue
		}
		if b < 0x80 {
			sb.WriteByte(b)
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == 0x0085 || r == 0x2028 || r == 0x2029 {
			sb.WriteByte(' ')
		} else {
			sb.WriteString(s[i : i+w])
		}
		i += w
	}
	return sb.String(), true
}

func toExportedFenceStateSlice(s mdFenceRecognizerState) MarkdownFenceRecognizerState {
	fc := ""
	if s.fenceChar == '`' || s.fenceChar == '~' {
		fc = string(s.fenceChar)
	}
	var esc *MarkdownSliceEscapedUntrusted
	if s.escapedUntrusted != nil {
		esc = &MarkdownSliceEscapedUntrusted{
			Ch:             string(s.escapedUntrusted.ch),
			Len:            s.escapedUntrusted.length,
			NeedBlockquote: s.escapedUntrusted.needBlockquote,
		}
	}
	return MarkdownFenceRecognizerState{
		InFence:               s.inFence,
		FenceChar:             fc,
		FenceLen:              s.fenceLen,
		EffectiveFenceLen:     s.effectiveFenceLen,
		PrevLineWasAsciiBlank: s.prevLineWasASCIIBlank,
		PossiblyInList:        s.possiblyInList,
		EscapedUntrusted:      esc,
	}
}

func fromExportedFenceStateSlice(s *MarkdownFenceRecognizerState) mdFenceRecognizerState {
	if s == nil {
		return mdFenceRecognizerState{prevLineWasASCIIBlank: true}
	}
	var fc byte
	if s.FenceChar == "`" || s.FenceChar == "~" {
		fc = s.FenceChar[0]
	}
	var esc *escapedUntrustedFence
	if s.EscapedUntrusted != nil && (s.EscapedUntrusted.Ch == "`" || s.EscapedUntrusted.Ch == "~") {
		esc = &escapedUntrustedFence{
			ch:             s.EscapedUntrusted.Ch[0],
			length:         s.EscapedUntrusted.Len,
			needBlockquote: s.EscapedUntrusted.NeedBlockquote,
		}
	}
	return mdFenceRecognizerState{
		inFence:               s.InFence,
		fenceChar:             fc,
		fenceLen:              s.FenceLen,
		effectiveFenceLen:     s.EffectiveFenceLen,
		prevLineWasASCIIBlank: s.PrevLineWasAsciiBlank,
		possiblyInList:        s.PossiblyInList,
		escapedUntrusted:      esc,
	}
}

// RecognizeAndHardenMarkdownFences runs the single canonical CommonMark fence recognizer & hardener
// (`stepCanonicalMarkdownFenceLine` in `sanitize_fences.go`), returning the hardened document and alternating
// `[prose, fence, prose, ...]` segments.
func RecognizeAndHardenMarkdownFences(rawMD string, opts RecognizeMarkdownFencesOptions) (hardened string, segments []string) {
	harden := opts.Harden
	preserveCrLf := opts.PreserveCrLf
	reopened := opts.InitialReopenedFence
	if rawMD == "" && reopened == nil {
		return rawMD, []string{rawMD}
	}

	var md string
	if preserveCrLf {
		md, _ = normalizeSliceLineEndingsSlice(rawMD)
	} else {
		md = normalizeMarkdownLineEndingsUpfrontSlice(rawMD)
	}
	if reopened == nil && !strings.Contains(md, "```") && !strings.Contains(md, "~~~") {
		return md, []string{md}
	}

	lines := strings.Split(md, "\n")
	var outLines []string
	anyLineChanged := reopened != nil
	if reopened != nil {
		outLines = make([]string, 0, len(lines)+3)
	} else {
		outLines = lines
	}

	var fenceSpans []fenceSpan
	state := fromExportedFenceStateSlice(opts.InitialState)

	fenceOpenOutIdx := -1
	fenceOpenInfo := ""
	fenceOpenCr := ""

	if reopened != nil {
		ch := byte('`')
		if reopened.Ch == "~" {
			ch = '~'
		}
		effLen := reopened.Len
		if reopened.EffectiveLen > effLen {
			effLen = reopened.EffectiveLen
		}
		if effLen < 3 {
			effLen = 3
		}
		state.inFence = true
		state.fenceChar = ch
		state.fenceLen = reopened.Len
		state.effectiveFenceLen = effLen
		state.prevLineWasASCIIBlank = false
		fenceOpenOutIdx = 1
		fenceOpenInfo = ""
		fenceOpenCr = ""
		outLines = append(outLines, "", strings.Repeat(string(ch), effLen))
	}

	skipSepNl := reopened == nil && opts.SkipLeadingSeparatorEmptyLine

	for li := 0; li < len(lines); li++ {
		rawWithCr := lines[li]
		cr := ""
		raw := rawWithCr
		if preserveCrLf && len(rawWithCr) > 0 && rawWithCr[len(rawWithCr)-1] == '\r' {
			cr = "\r"
			raw = rawWithCr[:len(rawWithCr)-1]
		}

		if li == 0 && skipSepNl && !state.inFence {
			if reopened != nil {
				outLines = append(outLines, rawWithCr)
			}
			continue
		}

		activeFenceCh := state.fenceChar
		step := stepCanonicalMarkdownFenceLine(raw, &state, harden)

		switch step.kind {
		case fenceStepOpenTrusted:
			if reopened != nil {
				fenceOpenOutIdx = len(outLines)
			} else {
				fenceOpenOutIdx = li
			}
			fenceOpenInfo = step.openedInfo
			fenceOpenCr = cr
			nextLine := step.outLine + cr
			if reopened != nil {
				outLines = append(outLines, nextLine)
			} else if nextLine != rawWithCr {
				outLines[li] = nextLine
				anyLineChanged = true
			}
		case fenceStepCloseTrusted:
			nextLine := step.outLine + cr
			closeIdx := li
			if reopened != nil {
				closeIdx = len(outLines)
				outLines = append(outLines, nextLine)
			} else if nextLine != rawWithCr {
				outLines[li] = nextLine
				anyLineChanged = true
			}
			fenceSpans = append(fenceSpans, fenceSpan{openLine: fenceOpenOutIdx, closeLine: closeIdx})
			fenceOpenOutIdx = -1
			fenceOpenInfo = ""
			fenceOpenCr = ""
		case fenceStepInTrusted:
			if harden && step.lengthenedEffectiveLen > 0 && fenceOpenOutIdx >= 0 {
				outLines[fenceOpenOutIdx] = strings.Repeat(string(activeFenceCh), step.lengthenedEffectiveLen) + fenceOpenInfo + fenceOpenCr
				anyLineChanged = true
			}
			if reopened != nil {
				outLines = append(outLines, step.outLine+cr)
			}
		default:
			nextLine := step.outLine + cr
			if reopened != nil {
				outLines = append(outLines, nextLine)
			} else if nextLine != rawWithCr {
				outLines[li] = nextLine
				anyLineChanged = true
			}
		}
	}

	if state.inFence {
		if harden {
			outLines = append(outLines, strings.Repeat(string(state.fenceChar), state.effectiveFenceLen))
			anyLineChanged = true
		}
		fenceSpans = append(fenceSpans, fenceSpan{openLine: fenceOpenOutIdx, closeLine: len(outLines) - 1})
	}

	if anyLineChanged {
		hardened = strings.Join(outLines, "\n")
	} else {
		hardened = md
	}
	if len(fenceSpans) == 0 {
		return hardened, []string{hardened}
	}

	segments = make([]string, 0, len(fenceSpans)*2+1)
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

// UTF16Len returns the number of UTF-16 code units in s in O(N) time with an ASCII fast path.
func UTF16Len(s string) int {
	return utf16UnitsInChunkSlice(s)
}

// ComputeMarkdownSliceCheckpoints computes periodic canonical fence-recognizer checkpoints across rawFullMD.
func utf16UnitsInChunkSlice(s string) int {
	// Fast path for pure ASCII chunks
	allASCII := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			allASCII = false
			break
		}
	}
	if allASCII {
		return len(s)
	}
	units := 0
	for _, r := range s {
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

func ComputeMarkdownSliceCheckpoints(rawFullMD string, stepChars int) []MarkdownSliceCheckpoint {
	if stepChars <= 0 {
		stepChars = 16384
	}
	checkpoints := make([]MarkdownSliceCheckpoint, 0)
	if rawFullMD == "" || len(rawFullMD) <= stepChars {
		return checkpoints
	}
	cleanProbe := stripInvisibleSmugglingChars(stripAllNulBytesSlice(rawFullMD))
	fullMd, hadMultiByteLS := normalizeSliceLineEndingsSlice(rawFullMD)
	canTrackUTF16 := !hadMultiByteLS && cleanProbe == rawFullMD
	state := mdFenceRecognizerState{prevLineWasASCIIBlank: true}
	nextCheckpointAt := stepChars
	pos := 0
	utf16Pos := 0
	n := len(fullMd)

	for pos < n {
		if pos >= nextCheckpointAt {
			fc := ""
			if state.fenceChar == '`' || state.fenceChar == '~' {
				fc = string(state.fenceChar)
			}
			activeListIndent := 0
			if state.possiblyInList {
				activeListIndent = 2
			}
			var esc *MarkdownSliceEscapedUntrusted
			if state.escapedUntrusted != nil {
				esc = &MarkdownSliceEscapedUntrusted{
					Ch:             string(state.escapedUntrusted.ch),
					Len:            state.escapedUntrusted.length,
					NeedBlockquote: state.escapedUntrusted.needBlockquote,
				}
			}
			var u16Ptr *int
			if canTrackUTF16 {
				u16Copy := utf16Pos
				u16Ptr = &u16Copy
			}
			checkpoints = append(checkpoints, MarkdownSliceCheckpoint{
				Pos:                   pos,
				UTF16Pos:              u16Ptr,
				InFence:               state.inFence,
				FenceChar:             fc,
				FenceLen:              state.fenceLen,
				EffectiveFenceLen:     state.effectiveFenceLen,
				FenceIndent:           0,
				ActiveListIndent:      activeListIndent,
				PrevLineWasParagraph:  !state.prevLineWasASCIIBlank,
				PrevLineWasAsciiBlank: state.prevLineWasASCIIBlank,
				PossiblyInList:        state.possiblyInList,
				EscapedUntrusted:      esc,
			})
			nextCheckpointAt = pos + stepChars
		}
		nlRel := strings.IndexByte(fullMd[pos:], '\n')
		lineEnd := n
		nextPos := n
		if nlRel >= 0 {
			lineEnd = pos + nlRel
			nextPos = lineEnd + 1
		}
		if canTrackUTF16 {
			utf16Pos += utf16UnitsInChunkSlice(fullMd[pos:nextPos])
		}
		rawLineEnd := lineEnd
		if rawLineEnd > pos && fullMd[rawLineEnd-1] == '\r' {
			rawLineEnd--
		}
		stepCanonicalMarkdownFenceLine(fullMd[pos:rawLineEnd], &state, true)
		pos = nextPos
	}
	return checkpoints
}

// SanitizeFullMarkdownDocumentForArtifact sanitizes an entire Markdown document in linear O(N) time
// prior to R2 artifact caching and page-boundary slicing.
func SanitizeFullMarkdownDocumentForArtifact(fullMD string) string {
	if fullMD == "" {
		return ""
	}
	stripped := stripInvisibleSmugglingChars(fullMD)
	norm := normalizeMarkdownLineEndingsUpfrontSlice(stripped)
	if canFastEscapeCodeSpanOnlyLtInProse(norm) {
		return replaceAllLtFast(norm)
	}
	return SanitizeMarkdownPageSlice(norm, 0, norm, false, nil)
}

// SanitizeStoredMarkdown cleans a stored Markdown document (taking the fast path when cleaned is true and no code
// fences are present) and computes its slice checkpoints in one pass.
func SanitizeStoredMarkdown(raw string, cleaned bool, stepChars int) (text string, byteLength int, checkpoints []MarkdownSliceCheckpoint) {
	if cleaned {
		text = strings.ReplaceAll(raw, "\x00", "")
		text = StripInvisibleSmugglingChars(text)
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
			text = SanitizeFullMarkdownDocumentForArtifact(text)
		}
	} else {
		text = SanitizeFullMarkdownDocumentForArtifact(raw)
	}
	if stepChars <= 0 {
		stepChars = 16_384
	}
	checkpoints = ComputeMarkdownSliceCheckpoints(text, stepChars)
	if checkpoints == nil {
		checkpoints = []MarkdownSliceCheckpoint{}
	}
	return text, len(text), checkpoints
}

// StripMarkdownTableDividerLinesLinear replaces GFM table alignment divider lines (`/^\|?[ \t:-]+\|[ \t|:-]*$/gm`)
// with `' '` in strictly linear O(N) time without regular-expression backtracking.
func StripMarkdownTableDividerLinesLinear(s string) string {
	if s == "" || strings.IndexByte(s, '|') < 0 {
		return s
	}
	n := len(s)
	var sb strings.Builder
	lastCopy := 0
	lineStart := 0

	for lineStart <= n {
		nlRel := strings.IndexByte(s[lineStart:], '\n')
		rawLineEnd := n
		if nlRel >= 0 {
			rawLineEnd = lineStart + nlRel
		}
		lineEnd := rawLineEnd
		if lineEnd > lineStart && s[lineEnd-1] == '\r' {
			lineEnd--
		}
		lineLen := lineEnd - lineStart

		if lineLen >= 2 {
			p := lineStart
			if s[p] == '|' {
				p++
			}
			firstSegStart := p
			valid := true
			for p < lineEnd {
				c := s[p]
				if c == ' ' || c == '\t' || c == ':' || c == '-' {
					p++
				} else {
					break
				}
			}
			if p > firstSegStart && p < lineEnd && s[p] == '|' {
				p++
				for p < lineEnd {
					c := s[p]
					if c == ' ' || c == '\t' || c == '|' || c == ':' || c == '-' {
						p++
					} else {
						valid = false
						break
					}
				}
				if valid {
					if lastCopy == 0 && sb.Cap() == 0 {
						sb.Grow(n)
					}
					sb.WriteString(s[lastCopy:lineStart])
					sb.WriteByte(' ')
					lastCopy = rawLineEnd
				}
			}
		}

		if nlRel < 0 {
			break
		}
		lineStart = rawLineEnd + 1
	}

	if lastCopy == 0 {
		return s
	}
	sb.WriteString(s[lastCopy:])
	return sb.String()
}

func sliceMaxUTF16UnitsSlice(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}
	if len(s) <= maxUnits {
		return s
	}
	byteIdx := UTF16OffsetToByteOffset(s, maxUnits)
	return s[:byteIdx]
}

// SanitizePlainMetadataText strips smuggling/control characters, normalizes whitespace, caps length to maxLen,
// neutralizes unsafe Markdown links, and escapes `<` to `&lt;` (returning `""` when empty).
func SanitizePlainMetadataText(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	if maxLen <= 0 {
		maxLen = 2000
	}
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, "\uFFFD")
	}
	s := sliceMaxUTF16UnitsSlice(raw, maxLen*2)

	var sb strings.Builder
	sb.Grow(len(s))
	n := len(s)
	prevSpace := true // trims leading spaces
	for i := 0; i < n; {
		if s[i] == 0x1B && i+1 < n && s[i+1] == '[' {
			p := i + 2
			for p < n && ((s[p] >= '0' && s[p] <= '9') || s[p] == ';' || s[p] == '?') {
				p++
			}
			for p < n && s[p] >= ' ' && s[p] <= '/' {
				p++
			}
			if p < n && s[p] >= '@' && s[p] <= '~' {
				i = p + 1
				continue
			}
		}
		if s[i] < 0x80 {
			b := s[i]
			if b == '\r' || b == '\n' || b == '\t' || b == ' ' {
				if !prevSpace {
					sb.WriteByte(' ')
					prevSpace = true
				}
				i++
				continue
			}
			if b < 0x20 || b == 0x7F {
				i++
				continue
			}
			sb.WriteByte(b)
			prevSpace = false
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if (r >= 0x0080 && r <= 0x009F && r != 0x0085) ||
			r == 0x00AD || r == 0x061C || r == 0x180E ||
			(r >= 0x200B && r <= 0x200F) ||
			(r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2060 && r <= 0x206F) ||
			r == 0xFEFF ||
			(r >= 0xE0000 && r <= 0xE01EF) {
			i += w
			continue
		}
		if r == 0x0085 || r == 0x2028 || r == 0x2029 {
			if !prevSpace {
				sb.WriteByte(' ')
				prevSpace = true
			}
			i += w
			continue
		}
		sb.WriteString(s[i : i+w])
		prevSpace = unicode.IsSpace(r)
		i += w
	}

	out := strings.TrimSpace(sb.String())
	if out == "" {
		return ""
	}
	out = strings.TrimSpace(sliceMaxUTF16UnitsSlice(out, maxLen))
	if out == "" {
		return ""
	}
	out = neutralizeAllUnsafeMarkdownLinksLinear(out)
	if strings.IndexByte(out, '<') >= 0 {
		out = replaceAllLtFast(out)
	}
	return out
}

func isTagNameBoundaryByteSlice(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r' || b == '/' || b == '>'
}

type htmlScannerDeadStateSlice struct {
	mask                 []uint8
	hasNoCommentClose    bool
	noCommentCloseFrom   int
	hasNoCdataClose      bool
	noCdataCloseFrom     int
	nextStdCommentClose  int
	nextBangCommentClose int
	nextCdataClose       int
	nextGtPos            int
	nextNameBoundary     int
}

func newHTMLScannerDeadStateSlice() htmlScannerDeadStateSlice {
	return htmlScannerDeadStateSlice{
		nextStdCommentClose:  -2,
		nextBangCommentClose: -2,
		nextCdataClose:       -2,
		nextGtPos:            -2,
		nextNameBoundary:     -2,
	}
}

func markDeadTagScanPathSlice(src string, fromIdx, stopIdx int, deadMask []uint8) {
	state := uint8(0)
	for i := fromIdx; i < stopIdx; i++ {
		bit := uint8(1) << state
		if (deadMask[i] & bit) != 0 {
			break
		}
		deadMask[i] |= bit
		ch := src[i]
		if state == 1 {
			if ch == '"' {
				state = 0
			}
		} else if state == 2 {
			if ch == '\'' {
				state = 0
			}
		} else if ch == '"' && htmlquote.OpensValue(src, i) {
			state = 1
		} else if ch == '\'' && htmlquote.OpensValue(src, i) {
			state = 2
		}
	}
}

func findTagOpenEndQuoteAwareSlice(src string, fromIdx int, deadRef *htmlScannerDeadStateSlice) int {
	if deadRef != nil && deadRef.nextGtPos == -1 {
		return -1
	}
	if deadRef != nil && (deadRef.nextGtPos == -2 || deadRef.nextGtPos < fromIdx) {
		rel := strings.IndexByte(src[fromIdx:], '>')
		if rel < 0 {
			deadRef.nextGtPos = -1
			return -1
		}
		deadRef.nextGtPos = fromIdx + rel
	} else if deadRef == nil && strings.IndexByte(src[fromIdx:], '>') < 0 {
		return -1
	}
	var existingMask []uint8
	if deadRef != nil {
		existingMask = deadRef.mask
	}
	if existingMask != nil && fromIdx < len(existingMask) && (existingMask[fromIdx]&1) != 0 {
		return -1
	}
	state := uint8(0)
	for i := fromIdx; i < len(src); i++ {
		if existingMask != nil && (existingMask[i]&(uint8(1)<<state)) != 0 {
			markDeadTagScanPathSlice(src, fromIdx, i, existingMask)
			return -1
		}
		ch := src[i]
		if state == 1 {
			if ch == '"' {
				state = 0
			}
		} else if state == 2 {
			if ch == '\'' {
				state = 0
			}
		} else if ch == '"' && htmlquote.OpensValue(src, i) {
			state = 1
		} else if ch == '\'' && htmlquote.OpensValue(src, i) {
			state = 2
		} else if ch == '>' {
			return i
		}
	}
	if deadRef != nil {
		if deadRef.mask == nil {
			deadRef.mask = make([]uint8, len(src))
		}
		markDeadTagScanPathSlice(src, fromIdx, len(src), deadRef.mask)
	}
	return -1
}

func findHtmlCommentCloseEndSlice(src string, ltIdx int, deadRef *htmlScannerDeadStateSlice) int {
	bodyStart := ltIdx + 4
	n := len(src)
	if bodyStart < n && src[bodyStart] == '>' {
		return bodyStart + 1
	}
	if bodyStart+1 < n && src[bodyStart] == '-' && src[bodyStart+1] == '>' {
		return bodyStart + 2
	}
	if deadRef.hasNoCommentClose && bodyStart >= deadRef.noCommentCloseFrom {
		return -1
	}
	stdIdx := deadRef.nextStdCommentClose
	if stdIdx != -1 && stdIdx < bodyStart {
		rel := strings.Index(src[bodyStart:], "-->")
		if rel < 0 {
			stdIdx = -1
		} else {
			stdIdx = bodyStart + rel
		}
		deadRef.nextStdCommentClose = stdIdx
	}
	bangIdx := deadRef.nextBangCommentClose
	if bangIdx != -1 && bangIdx < bodyStart {
		rel := strings.Index(src[bodyStart:], "--!>")
		if rel < 0 {
			bangIdx = -1
		} else {
			bangIdx = bodyStart + rel
		}
		deadRef.nextBangCommentClose = bangIdx
	}
	if stdIdx < 0 && bangIdx < 0 {
		if !deadRef.hasNoCommentClose || bodyStart < deadRef.noCommentCloseFrom {
			deadRef.hasNoCommentClose = true
			deadRef.noCommentCloseFrom = bodyStart
		}
		return -1
	}
	if stdIdx >= 0 && (bangIdx < 0 || stdIdx <= bangIdx) {
		return stdIdx + 3
	}
	return bangIdx + 4
}

type scannedHtmlTagSlice struct {
	index         int
	end           int
	tagNameLower  string
	isClosing     bool
	isSelfClosing bool
	isDeclaration bool
	attrs         string
}

func isASCIIAlphaByteSlice(b byte) bool {
	low := b | 0x20
	return low >= 'a' && low <= 'z'
}

func tryParseTagAtSlice(src string, ltIdx int, deadRef *htmlScannerDeadStateSlice, allowDeclarations bool) (scannedHtmlTagSlice, bool) {
	n := len(src)
	if ltIdx+2 > n {
		return scannedHtmlTagSlice{}, false
	}
	p := ltIdx + 1
	first := src[p]
	isClosing := false
	isDeclaration := false

	if first == '/' {
		isClosing = true
		p++
		if p >= n || !isASCIIAlphaByteSlice(src[p]) {
			return scannedHtmlTagSlice{}, false
		}
	} else if allowDeclarations && (first == '!' || first == '?') {
		isDeclaration = true
		p++
		if p >= n {
			return scannedHtmlTagSlice{}, false
		}
		declNext := src[p]
		if first == '!' && declNext == '-' && p+1 < n && src[p+1] == '-' {
			end := findHtmlCommentCloseEndSlice(src, ltIdx, deadRef)
			if end < 0 {
				return scannedHtmlTagSlice{}, false
			}
			bodyStart := ltIdx + 4
			innerEnd := bodyStart
			if end > bodyStart+2 {
				if src[end-2] == '!' {
					innerEnd = end - 4
				} else {
					innerEnd = end - 3
				}
			}
			attrs := ""
			if innerEnd > bodyStart {
				attrs = src[bodyStart:innerEnd]
			}
			return scannedHtmlTagSlice{
				index:         ltIdx,
				end:           end,
				tagNameLower:  "!--",
				isSelfClosing: true,
				isDeclaration: true,
				attrs:         attrs,
			}, true
		}
		if first == '!' && declNext == '[' && strings.HasPrefix(src[p:], "[CDATA[") {
			afterCdata := p + 7
			if deadRef.hasNoCdataClose && afterCdata >= deadRef.noCdataCloseFrom {
				return scannedHtmlTagSlice{}, false
			}
			cdataEnd := deadRef.nextCdataClose
			if cdataEnd != -1 && cdataEnd < afterCdata {
				rel := strings.Index(src[afterCdata:], "]]>")
				if rel < 0 {
					cdataEnd = -1
				} else {
					cdataEnd = afterCdata + rel
				}
				deadRef.nextCdataClose = cdataEnd
			}
			if cdataEnd < 0 {
				if !deadRef.hasNoCdataClose || afterCdata < deadRef.noCdataCloseFrom {
					deadRef.hasNoCdataClose = true
					deadRef.noCdataCloseFrom = afterCdata
				}
				return scannedHtmlTagSlice{}, false
			}
			return scannedHtmlTagSlice{
				index:         ltIdx,
				end:           cdataEnd + 3,
				tagNameLower:  "![cdata[",
				isSelfClosing: true,
				isDeclaration: true,
				attrs:         src[afterCdata:cdataEnd],
			}, true
		}
		if !isASCIIAlphaByteSlice(declNext) {
			return scannedHtmlTagSlice{}, false
		}
	} else if !isASCIIAlphaByteSlice(first) {
		return scannedHtmlTagSlice{}, false
	}

	nameStart := p
	if isDeclaration {
		nameStart = ltIdx + 1
	}
	p++
	nameEnd := deadRef.nextNameBoundary
	if nameEnd != -1 && nameEnd < p {
		q := p
		for q < n && !isTagNameBoundaryByteSlice(src[q]) {
			q++
		}
		if q < n {
			nameEnd = q
		} else {
			nameEnd = -1
		}
		deadRef.nextNameBoundary = nameEnd
	}
	if nameEnd == -1 {
		return scannedHtmlTagSlice{}, false
	}
	p = nameEnd

	var openEnd int
	if isClosing {
		rel := strings.IndexByte(src[p:], '>')
		if rel < 0 {
			deadRef.nextGtPos = -1
			return scannedHtmlTagSlice{}, false
		}
		openEnd = p + rel
	} else {
		openEnd = findTagOpenEndQuoteAwareSlice(src, p, deadRef)
		if openEnd < 0 {
			return scannedHtmlTagSlice{}, false
		}
	}

	rawName := src[nameStart:p]
	if strings.IndexByte(rawName, 0) >= 0 {
		rawName = strings.ReplaceAll(rawName, "\x00", "")
	}
	tagNameLower := asciiLowerSlice(rawName)
	rawAttrs := src[p:openEnd]
	isSelfClosing := !isClosing && (isDeclaration || (openEnd > p && src[openEnd-1] == '/'))
	attrs := rawAttrs
	if !isClosing && !isDeclaration && isSelfClosing && len(rawAttrs) > 0 {
		attrs = rawAttrs[:len(rawAttrs)-1]
	}
	return scannedHtmlTagSlice{
		index:         ltIdx,
		end:           openEnd + 1,
		tagNameLower:  tagNameLower,
		isClosing:     isClosing,
		isSelfClosing: isSelfClosing,
		isDeclaration: isDeclaration,
		attrs:         attrs,
	}, true
}

func scanHtmlTagsLinearSlice(rawHTML string, maxChars int, allowDeclarations bool, onTag func(scannedHtmlTagSlice) bool) {
	src := rawHTML
	if maxChars > 0 && len(src) > maxChars {
		src = truncateValidUTF8Slice(src, maxChars)
	}
	deadRef := newHTMLScannerDeadStateSlice()
	rel := strings.IndexByte(src, '<')
	if rel < 0 {
		return
	}
	pos := rel
	for pos >= 0 && pos < len(src) {
		if deadRef.nextGtPos == -1 {
			break
		}
		parsed, ok := tryParseTagAtSlice(src, pos, &deadRef, allowDeclarations)
		if !ok {
			if deadRef.mask != nil || deadRef.hasNoCommentClose || deadRef.hasNoCdataClose || deadRef.nextGtPos == -1 {
				if deadRef.nextGtPos == -2 || (deadRef.nextGtPos != -1 && deadRef.nextGtPos <= pos) {
					gtRel := strings.IndexByte(src[pos+1:], '>')
					if gtRel < 0 {
						deadRef.nextGtPos = -1
					} else {
						deadRef.nextGtPos = pos + 1 + gtRel
					}
				}
				if deadRef.nextGtPos < 0 {
					break
				}
			}
			if allowDeclarations && pos+3 < len(src) && src[pos+1] == '!' {
				if src[pos+2] == '-' && src[pos+3] == '-' {
					nx := strings.IndexByte(src[pos+4:], '<')
					if nx < 0 {
						break
					}
					pos = pos + 4 + nx
					continue
				}
				if src[pos+2] == '[' && strings.HasPrefix(src[pos+2:], "[CDATA[") {
					nx := strings.IndexByte(src[pos+9:], '<')
					if nx < 0 {
						break
					}
					pos = pos + 9 + nx
					continue
				}
			}
			nx := strings.IndexByte(src[pos+1:], '<')
			if nx < 0 {
				break
			}
			pos = pos + 1 + nx
			continue
		}
		if !onTag(parsed) {
			break
		}
		if parsed.end >= len(src) {
			break
		}
		nx := strings.IndexByte(src[parsed.end:], '<')
		if nx < 0 {
			break
		}
		pos = parsed.end + nx
	}
}

func truncateValidUTF8Slice(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	floor := maxIntSlice(0, maxBytes-3)
	for cut > floor && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func guardSplitTagReassemblySlice(out *[]string, nextSuffix string, deferSet map[string]bool) {
	if nextSuffix == "" {
		return
	}
	chunks := *out
	chunkIdx := len(chunks) - 1
	for chunkIdx >= 0 && len(chunks[chunkIdx]) == 0 {
		chunkIdx--
	}
	if chunkIdx < 0 {
		return
	}
	tail := chunks[chunkIdx]
	minScan := maxIntSlice(0, len(tail)-64)
	ltPos := -1
	for i := len(tail) - 1; i >= minScan; i-- {
		ch := tail[i]
		if ch == '>' || ch == '"' || ch == '\'' || ch == '=' {
			return
		}
		if isTagNameBoundaryByteSlice(ch) && ch != '/' {
			return
		}
		if ch == '<' {
			ltPos = i
			break
		}
	}
	if ltPos < 0 {
		return
	}
	if len(deferSet) > 0 {
		prefixAfterLt := tail[ltPos+1:]
		sfx := nextSuffix
		if len(sfx) > 24 {
			sfx = sfx[:24]
		}
		combined := asciiLowerSlice(strings.ReplaceAll(prefixAfterLt+sfx, "\x00", ""))
		checkStart := 0
		if strings.HasPrefix(combined, "/") {
			checkStart = 1
		}
		for target := range deferSet {
			if strings.HasPrefix(combined[checkStart:], target) {
				afterIdx := checkStart + len(target)
				if afterIdx < len(combined) && isTagNameBoundaryByteSlice(combined[afterIdx]) {
					return
				}
			}
		}
	}
	chunks[chunkIdx] = tail[:ltPos] + "&lt;" + tail[ltPos+1:]
}

func stripHtmlCommentsWithGuardSlice(rawHTML string, maxChars int) string {
	src := truncateValidUTF8Slice(rawHTML, maxChars)
	rel := strings.Index(src, "<!--")
	if rel < 0 {
		return src
	}
	deadRef := newHTMLScannerDeadStateSlice()
	var out []string
	cursor := 0
	pos := rel
	for pos >= 0 {
		closeEnd := findHtmlCommentCloseEndSlice(src, pos, &deadRef)
		if closeEnd < 0 {
			abrupt1 := strings.Index(src[pos+4:], "<!-->")
			abrupt2 := strings.Index(src[pos+4:], "<!--->")
			if abrupt1 < 0 && abrupt2 < 0 {
				break
			}
			if abrupt1 >= 0 && (abrupt2 < 0 || abrupt1 <= abrupt2) {
				pos = pos + 4 + abrupt1
			} else {
				pos = pos + 4 + abrupt2
			}
			continue
		}
		if pos > cursor {
			out = append(out, src[cursor:pos])
		}
		if closeEnd < len(src) {
			guardSplitTagReassemblySlice(&out, src[closeEnd:minIntSlice(len(src), closeEnd+24)], dangerousBlockTagsSlice)
		}
		cursor = closeEnd
		nx := strings.Index(src[cursor:], "<!--")
		if nx < 0 {
			break
		}
		pos = cursor + nx
	}
	if cursor == 0 {
		return src
	}
	if cursor < len(src) {
		out = append(out, src[cursor:])
	}
	return strings.Join(out, "")
}

func findNextValidCloseTagSlice(lower, src, closeNeedle string, fromIdx int) int {
	pos := fromIdx
	for pos < len(lower) {
		rel := strings.Index(lower[pos:], closeNeedle)
		if rel < 0 {
			return -1
		}
		closePos := pos + rel
		after := closePos + len(closeNeedle)
		if after < len(src) && isTagNameBoundaryByteSlice(src[after]) {
			return closePos
		}
		pos = after
	}
	return -1
}

func replaceHtmlTagBlocksLinearSlice(
	rawHTML string,
	tagNameLower string,
	maxChars int,
	deferSet map[string]bool,
	replacer func(fullMatch, attrStr, innerHTML string) string,
) string {
	src := stripAllNulBytesSlice(truncateValidUTF8Slice(rawHTML, maxChars))
	lower := asciiLowerSlice(src)
	openNeedle := "<" + tagNameLower
	closeNeedle := "</" + tagNameLower
	firstHit := strings.Index(lower, openNeedle)
	if firstHit < 0 {
		return src
	}

	deadRef := newHTMLScannerDeadStateSlice()
	var out []string
	cursor := 0
	cachedClosePos := -2

	for firstHit >= 0 {
		afterNameIdx := firstHit + len(openNeedle)
		if afterNameIdx >= len(src) || !isTagNameBoundaryByteSlice(src[afterNameIdx]) {
			nx := strings.Index(lower[afterNameIdx:], openNeedle)
			if nx < 0 {
				break
			}
			firstHit = afterNameIdx + nx
			continue
		}
		openEnd := findTagOpenEndQuoteAwareSlice(src, afterNameIdx, &deadRef)
		if openEnd < 0 {
			out = append(out, src[cursor:firstHit])
			cursor = len(src)
			break
		}
		if firstHit > cursor {
			out = append(out, src[cursor:firstHit])
		}
		attrStr := src[afterNameIdx:openEnd]
		if openEnd > afterNameIdx && src[openEnd-1] == '/' {
			rep := replacer(src[firstHit:openEnd+1], attrStr[:len(attrStr)-1], "")
			if rep == "" && openEnd+1 < len(src) {
				guardSplitTagReassemblySlice(&out, src[openEnd+1:minIntSlice(len(src), openEnd+25)], deferSet)
			} else {
				out = append(out, rep)
			}
			cursor = openEnd + 1
			nx := strings.Index(lower[cursor:], openNeedle)
			if nx < 0 {
				break
			}
			firstHit = cursor + nx
			continue
		}

		if cachedClosePos != -1 && cachedClosePos < openEnd+1 {
			cachedClosePos = findNextValidCloseTagSlice(lower, src, closeNeedle, openEnd+1)
		}
		if cachedClosePos < 0 {
			if tagNameLower == "script" || tagNameLower == "style" {
				cursor = len(src)
				break
			}
			cursor = openEnd + 1
			nx := strings.Index(lower[cursor:], openNeedle)
			if nx < 0 {
				break
			}
			firstHit = cursor + nx
			continue
		}

		closeGtRel := strings.IndexByte(src[cachedClosePos+len(closeNeedle):], '>')
		if closeGtRel < 0 {
			cursor = len(src)
			break
		}
		closeEnd := cachedClosePos + len(closeNeedle) + closeGtRel
		inner := src[openEnd+1 : cachedClosePos]
		rep := replacer(src[firstHit:closeEnd+1], attrStr, inner)
		if rep == "" && closeEnd+1 < len(src) {
			guardSplitTagReassemblySlice(&out, src[closeEnd+1:minIntSlice(len(src), closeEnd+25)], deferSet)
		} else {
			out = append(out, rep)
		}
		cursor = closeEnd + 1
		if cursor >= len(lower) {
			break
		}
		nx := strings.Index(lower[cursor:], openNeedle)
		if nx < 0 {
			break
		}
		firstHit = cursor + nx
	}

	if cursor < len(src) {
		out = append(out, src[cursor:])
	}
	return strings.Join(out, "")
}

func stripHtmlTagsLinearSlice(rawHTML string, tagNamesLower []string, replacement string, maxChars int) string {
	cur := stripAllNulBytesSlice(truncateValidUTF8Slice(rawHTML, maxChars))
	if strings.IndexByte(cur, '<') < 0 || len(tagNamesLower) == 0 {
		return cur
	}
	targetSet := make(map[string]bool, len(tagNamesLower))
	for _, t := range tagNamesLower {
		targetSet[asciiLowerSlice(t)] = true
	}
	var deferSet map[string]bool
	if replacement == "" {
		deferSet = targetSet
	}
	initialLower := asciiLowerSlice(cur)
	changedAny := false
	for _, tag := range tagNamesLower {
		tl := asciiLowerSlice(tag)
		if !strings.Contains(initialLower, "<"+tl) {
			continue
		}
		next := replaceHtmlTagBlocksLinearSlice(cur, tl, maxChars, deferSet, func(_, _, _ string) string {
			return replacement
		})
		if next != cur {
			cur = next
			changedAny = true
		}
	}
	if changedAny && replacement == "" {
		for pass := 0; pass < 8; pass++ {
			prevLen := len(cur)
			lower := asciiLowerSlice(cur)
			matchedAny := false
			for _, tag := range tagNamesLower {
				tl := asciiLowerSlice(tag)
				if strings.Contains(lower, "<"+tl) {
					matchedAny = true
					cur = replaceHtmlTagBlocksLinearSlice(cur, tl, maxChars, deferSet, func(_, _, _ string) string {
						return replacement
					})
				}
			}
			if !matchedAny || len(cur) == prevLen {
				break
			}
		}
	}
	return cur
}

func stripHtmlTagsQuoteAwareLinearSlice(rawHTML string, replacement string, maxChars int) string {
	src := truncateValidUTF8Slice(rawHTML, maxChars)
	if strings.IndexByte(src, '<') < 0 {
		return src
	}
	if replacement != "" {
		var sb strings.Builder
		cursor := 0
		scanHtmlTagsLinearSlice(src, maxChars, true, func(tag scannedHtmlTagSlice) bool {
			if cursor == 0 && sb.Cap() == 0 {
				sb.Grow(len(src))
			}
			if tag.index > cursor {
				sb.WriteString(src[cursor:tag.index])
			}
			sb.WriteString(replacement)
			cursor = tag.end
			return true
		})
		if cursor == 0 {
			return src
		}
		if cursor < len(src) {
			sb.WriteString(src[cursor:])
		}
		return sb.String()
	}
	var out []string
	cursor := 0
	scanHtmlTagsLinearSlice(src, maxChars, true, func(tag scannedHtmlTagSlice) bool {
		if tag.index > cursor {
			out = append(out, src[cursor:tag.index])
		}
		if tag.end < len(src) {
			guardSplitTagReassemblySlice(&out, src[tag.end:minIntSlice(len(src), tag.end+24)], nil)
		}
		cursor = tag.end
		return true
	})
	if cursor == 0 {
		return src
	}
	if cursor < len(src) {
		out = append(out, src[cursor:])
	}
	return strings.Join(out, "")
}

type parsedSimpleSelectorSlice struct {
	tag        string
	id         string
	classes    []string
	attrName   string
	attrVal    string
	hasAttrVal bool
}

func splitSelectorCombinatorsSlice(s string) string {
	last := s
	curStart := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '>' || c == '+' || c == '~' {
			if curStart >= 0 {
				last = s[curStart:i]
				curStart = -1
			}
		} else if curStart < 0 {
			curStart = i
		}
	}
	if curStart >= 0 {
		last = s[curStart:]
	}
	return last
}

func parseSimpleSelectorSlice(rawSelector string) *parsedSimpleSelectorSlice {
	s := strings.TrimSpace(rawSelector)
	if s == "" {
		return nil
	}
	rest := splitSelectorCombinatorsSlice(s)
	out := &parsedSimpleSelectorSlice{}

	if loc := reAttrSelectorBracketSlice.FindStringSubmatchIndex(rest); loc != nil {
		out.attrName = asciiLowerSlice(rest[loc[2]:loc[3]])
		if loc[4] >= 0 {
			out.attrVal = rest[loc[4]:loc[5]]
			out.hasAttrVal = true
		} else if loc[6] >= 0 {
			out.attrVal = rest[loc[6]:loc[7]]
			out.hasAttrVal = true
		} else if loc[8] >= 0 {
			out.attrVal = rest[loc[8]:loc[9]]
			out.hasAttrVal = true
		}
		rest = rest[:loc[0]] + rest[loc[1]:]
	}

	if loc := reAttrSelectorIDSlice.FindStringSubmatchIndex(rest); loc != nil {
		out.id = rest[loc[2]:loc[3]]
		rest = rest[:loc[0]] + rest[loc[1]:]
	}

	for _, m := range reAttrSelectorClassSlice.FindAllStringSubmatch(rest, -1) {
		out.classes = append(out.classes, m[1])
	}
	rest = strings.TrimSpace(reAttrSelectorClassSlice.ReplaceAllString(rest, ""))
	if rest != "" && rest != "*" && reSimpleTagNameSlice.MatchString(rest) {
		out.tag = asciiLowerSlice(rest)
	}
	return out
}

func unescapeOpenTagAttrValSlice(v string) string {
	if strings.IndexByte(v, '&') < 0 {
		return v
	}
	v = strings.ReplaceAll(v, "&amp;", "&")
	v = strings.ReplaceAll(v, "&quot;", `"`)
	v = strings.ReplaceAll(v, "&#39;", "'")
	return v
}

func parseOpenTagAttributesSlice(attrChunk string) map[string]string {
	attrs := make(map[string]string)
	if strings.TrimSpace(attrChunk) == "" {
		return attrs
	}
	for _, loc := range reOpenTagAttrPairSlice.FindAllStringSubmatchIndex(attrChunk, -1) {
		key := asciiLowerSlice(attrChunk[loc[2]:loc[3]])
		val := ""
		if loc[4] >= 0 {
			val = attrChunk[loc[4]:loc[5]]
		} else if loc[6] >= 0 {
			val = attrChunk[loc[6]:loc[7]]
		} else if loc[8] >= 0 {
			val = attrChunk[loc[8]:loc[9]]
		}
		attrs[key] = unescapeOpenTagAttrValSlice(val)
	}
	return attrs
}

// ExtractHTMLAttributesBySelectors extracts HTML attribute values matching up to 25 CSS selectors
// across up to 25,000 open tags (up to 200 values per selector) in linear O(N) time.
func ExtractHTMLAttributesBySelectors(rawHTML string, selectors []AttrSelectorSpec) []AttrSelectorItem {
	cleanedHTML := stripHtmlTagsLinearSlice(
		stripHtmlCommentsWithGuardSlice(rawHTML, maxHTMLScanBytesSlice),
		[]string{"script", "style", "template"},
		"",
		maxHTMLScanBytesSlice,
	)

	type openTagEntry struct {
		tag   string
		attrs map[string]string
	}
	var openTags []openTagEntry
	scanHtmlTagsLinearSlice(cleanedHTML, maxHTMLScanBytesSlice, false, func(t scannedHtmlTagSlice) bool {
		if t.isClosing || t.isDeclaration {
			return true
		}
		openTags = append(openTags, openTagEntry{
			tag:   t.tagNameLower,
			attrs: parseOpenTagAttributesSlice(t.attrs),
		})
		return len(openTags) < 25000
	})

	limit := minIntSlice(len(selectors), 25)
	results := make([]AttrSelectorItem, 0, limit)
	for _, spec := range selectors[:limit] {
		selStr := strings.TrimSpace(spec.Selector)
		attrTarget := asciiLowerSlice(strings.TrimSpace(spec.Attribute))
		if selStr == "" || attrTarget == "" {
			continue
		}
		parsed := parseSimpleSelectorSlice(selStr)
		if parsed == nil {
			results = append(results, AttrSelectorItem{
				Selector:  selStr,
				Attribute: attrTarget,
				Values:    []string{},
			})
			continue
		}

		values := make([]string, 0)
		for _, item := range openTags {
			if len(values) >= 200 {
				break
			}
			if parsed.tag != "" && item.tag != parsed.tag {
				continue
			}
			if parsed.id != "" && item.attrs["id"] != parsed.id {
				continue
			}
			if len(parsed.classes) > 0 {
				clsTokens := strings.Fields(item.attrs["class"])
				allMatch := true
				for _, wantCls := range parsed.classes {
					found := false
					for _, tok := range clsTokens {
						if tok == wantCls {
							found = true
							break
						}
					}
					if !found {
						allMatch = false
						break
					}
				}
				if !allMatch {
					continue
				}
			}
			if parsed.attrName != "" {
				gotVal, exists := item.attrs[parsed.attrName]
				if !exists {
					continue
				}
				if parsed.hasAttrVal && gotVal != parsed.attrVal {
					continue
				}
			}
			if targetVal, exists := item.attrs[attrTarget]; exists {
				values = append(values, targetVal)
			}
		}
		results = append(results, AttrSelectorItem{
			Selector:  selStr,
			Attribute: attrTarget,
			Values:    values,
		})
	}
	return results
}

// IsSafePublicHostname reports whether rawHost is a public name that a site can have. A public suffix on its own, such
// as co.uk or github.io, is not. The suffix list cannot read a name with an underscore, and no suffix has one.
func IsSafePublicHostname(rawHost string) bool {
	host := publichost.Canonical(rawHost)
	return publichost.Name(rawHost) && (strings.Contains(host, "_") || !IsPublicOrPrivateSuffix(host))
}

func normalizePublicProductImageURLSlice(raw string, baseURL string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lowPfx := asciiLowerSlice(trimmed[:minIntSlice(len(trimmed), 12)])
	if strings.HasPrefix(lowPfx, "data:") || strings.HasPrefix(lowPfx, "blob:") || strings.HasPrefix(lowPfx, "javascript:") {
		return ""
	}
	candidate := trimmed
	if strings.HasPrefix(trimmed, "//") {
		if len(trimmed) > 2 && trimmed[2] != '/' && trimmed[2] != '\\' {
			candidate = "https:" + trimmed
		} else {
			return ""
		}
	}
	var resolved *url.URL
	if baseURL != "" {
		baseParsed, err := url.Parse(baseURL)
		if err != nil {
			return ""
		}
		refParsed, err := url.Parse(candidate)
		if err != nil {
			return ""
		}
		resolved = baseParsed.ResolveReference(refParsed)
	} else {
		u, err := url.Parse(candidate)
		if err != nil {
			return ""
		}
		resolved = u
	}
	scheme := asciiLowerSlice(resolved.Scheme)
	if scheme != "https" && scheme != "http" {
		return ""
	}
	resolved.Scheme = scheme
	if resolved.User != nil {
		return ""
	}
	port := resolved.Port()
	if port != "" && port != "80" && port != "443" {
		return ""
	}
	hostname := asciiLowerSlice(resolved.Hostname())
	if !IsSafePublicHostname(hostname) {
		return ""
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") || port == "" {
		resolved.Host = hostname
	} else {
		resolved.Host = hostname + ":" + port
	}
	if resolved.Path == "" {
		resolved.Path = "/"
	}
	return resolved.String()
}

func decodeBasicEntitiesSlice(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	n := len(s)
	for i := 0; i < n; {
		if s[i] != '&' {
			sb.WriteByte(s[i])
			i++
			continue
		}
		semi := strings.IndexByte(s[i+1:], ';')
		if semi >= 0 && semi <= 12 {
			body := s[i+1 : i+1+semi]
			low := asciiLowerSlice(body)
			matched := true
			switch low {
			case "nbsp":
				sb.WriteByte(' ')
			case "amp":
				sb.WriteByte('&')
			case "lt":
				sb.WriteByte('<')
			case "gt":
				sb.WriteByte('>')
			case "quot":
				sb.WriteByte('"')
			case "#39", "apos":
				sb.WriteByte('\'')
			default:
				matched = false
				if len(body) >= 2 && body[0] == '#' {
					if body[1] == 'x' || body[1] == 'X' {
						if cp, err := strconv.ParseUint(body[2:], 16, 32); err == nil && cp > 0 && cp <= 0x10FFFF {
							sb.WriteRune(rune(cp))
							matched = true
						}
					} else {
						if cp, err := strconv.ParseUint(body[1:], 10, 32); err == nil && cp > 0 && cp <= 0x10FFFF {
							sb.WriteRune(rune(cp))
							matched = true
						}
					}
				}
			}
			if matched {
				i += semi + 2
				continue
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

func parseJSONValueSlice(raw string) any {
	trimmed := strings.TrimPrefix(raw, "\uFEFF")
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return nil
	}
	return v
}

func extractJsonLdObjectsSlice(rawHTML string, maxEntities int) []map[string]any {
	if !strings.Contains(asciiLowerSlice(rawHTML), "ld+json") {
		return nil
	}
	capCount := maxIntSlice(1, minIntSlice(250, maxEntities))
	var results []map[string]any

	var pushItem func(item any, depth int)
	pushItem = func(item any, depth int) {
		if item == nil || depth > 16 || len(results) >= capCount {
			return
		}
		switch v := item.(type) {
		case []any:
			for _, el := range v {
				if len(results) >= capCount {
					break
				}
				pushItem(el, depth+1)
			}
		case map[string]any:
			results = append(results, v)
			if graph, ok := v["@graph"].([]any); ok {
				for _, g := range graph {
					if len(results) >= capCount {
						break
					}
					pushItem(g, depth+1)
				}
			}
		}
	}

	replaceHtmlTagBlocksLinearSlice(rawHTML, "script", maxHTMLScanBytesSlice, nil, func(_, attrStr, inner string) string {
		if len(results) >= capCount || !reJsonLdScriptTypeSlice.MatchString(attrStr) {
			return ""
		}
		raw := strings.TrimSpace(inner)
		if raw == "" || len(raw) > maxHTMLScanBytesSlice {
			return ""
		}
		parsed := parseJSONValueSlice(raw)
		if parsed == nil && strings.IndexByte(raw, '&') >= 0 {
			parsed = parseJSONValueSlice(decodeBasicEntitiesSlice(raw))
		}
		pushItem(parsed, 0)
		return ""
	})
	return results
}

func matchMetaContentSlice(rawHTML string, names []string) string {
	wanted := make(map[string]int, len(names))
	for idx, n := range names {
		wanted[asciiLowerSlice(n)] = idx
	}
	hits := make(map[int]string, len(names))
	scanHtmlTagsLinearSlice(rawHTML, 160000, false, func(tag scannedHtmlTagSlice) bool {
		if tag.isClosing || tag.tagNameLower != "meta" {
			return true
		}
		attrs := parseOpenTagAttributesSlice(tag.attrs)
		key, ok := attrs["property"]
		if !ok {
			key, ok = attrs["name"]
		}
		if !ok {
			key = attrs["itemprop"]
		}
		orderIdx, wantedKey := wanted[asciiLowerSlice(key)]
		if wantedKey {
			if _, exists := hits[orderIdx]; !exists {
				if content := strings.TrimSpace(attrs["content"]); content != "" {
					hits[orderIdx] = content
					if orderIdx == 0 {
						return false
					}
				}
			}
		}
		return true
	})
	for i := range names {
		if val, ok := hits[i]; ok && val != "" {
			return val
		}
	}
	return ""
}

func extractFirstHeadingTextLinearSlice(rawBody string, tagNameLower string) string {
	heading := ""
	replaceHtmlTagBlocksLinearSlice(rawBody, tagNameLower, 200000, nil, func(_, _, inner string) string {
		if heading == "" && len(inner) <= 8000 {
			clean := strings.Join(strings.Fields(stripHtmlTagsQuoteAwareLinearSlice(inner, " ", 8000)), " ")
			if clean != "" {
				heading = clean
			}
		}
		return ""
	})
	return heading
}

func parsePriceValueSlice(rawPrice any) (any, bool) {
	switch v := rawPrice.(type) {
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v, true
		}
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed != "" {
			if f, ok := parseNumericPriceSpanSlice(trimmed); ok && !math.IsNaN(f) && !math.IsInf(f, 0) && f != 0 {
				return f, true
			}
			return trimmed, true
		}
	}
	return nil, false
}

func parseVariantPriceValueSlice(rawPrice any) (any, bool) {
	if rawPrice == nil {
		return nil, false
	}
	if fv, ok := rawPrice.(float64); ok {
		if !math.IsNaN(fv) && !math.IsInf(fv, 0) {
			return fv, true
		}
	}
	strVal := strings.TrimSpace(fmt.Sprint(rawPrice))
	if f, ok := parseNumericPriceSpanSlice(strVal); ok && !math.IsNaN(f) && !math.IsInf(f, 0) && f != 0 {
		return f, true
	}
	return rawPrice, true
}

func jsNumberOrRawSlice(v any) any {
	switch val := v.(type) {
	case float64:
		return val
	case string:
		trimmed := strings.TrimSpace(val)
		if trimmed != "" {
			if f, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f != 0 {
				return f
			}
		}
		return val
	default:
		return v
	}
}
