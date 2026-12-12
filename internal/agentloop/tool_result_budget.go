package agentloop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Tool-result context budgets for the /v1/agent loop. Every tool result fed back to the model is capped so that
// no single result (and no single step of parallel tool calls) can flood the LLM context window.
const (
	// DefaultToolResultMaxChars caps one tool result, in Unicode code points (runes).
	DefaultToolResultMaxChars = 15000
	// SearchResultMaxChars sizes a search_artifact reply so the cap above never drops matches its nextCursor skips.
	SearchResultMaxChars = DefaultToolResultMaxChars - 1000
	// DefaultToolResultMaxLines caps one text tool result, in lines.
	DefaultToolResultMaxLines = 200
	// DefaultStepToolResultMaxChars caps the sum of all tool results returned to the model in one step.
	DefaultStepToolResultMaxChars = 60000
	// minToolResultShareChars is the floor a single result is shrunk to when enforcing the per-step budget, so the
	// truncation marker (and an artifact hint) always fits.
	minToolResultShareChars = 500
	// maxToolResultJSONDepth bounds recursion when re-encoding structured results; deeper input falls back to text.
	maxToolResultJSONDepth = 256
)

// ToolResultKind selects how an oversized tool result is shortened.
type ToolResultKind string

const (
	// ToolResultKindAuto derives the kind from the tool name and OK flag (see ToolResultKindFor).
	ToolResultKindAuto ToolResultKind = ""
	// ToolResultKindDocument keeps the HEAD (pages, documents, search hits).
	ToolResultKindDocument ToolResultKind = "document"
	// ToolResultKindLog keeps the TAIL (errors, command and status output) where the decisive lines come last.
	ToolResultKindLog ToolResultKind = "log"
)

// ToolResultBudget configures the per-result and per-step caps. Zero fields take the package defaults.
type ToolResultBudget struct {
	MaxChars     int `json:"maxChars,omitempty"`
	MaxLines     int `json:"maxLines,omitempty"`
	MaxStepChars int `json:"maxStepChars,omitempty"`
}

func (b ToolResultBudget) normalized() ToolResultBudget {
	if b.MaxChars <= 0 {
		b.MaxChars = DefaultToolResultMaxChars
	}
	if b.MaxLines <= 0 {
		b.MaxLines = DefaultToolResultMaxLines
	}
	if b.MaxStepChars <= 0 {
		b.MaxStepChars = DefaultStepToolResultMaxChars
	}
	return b
}

// logLikeAgentTools lists successful tools whose output is log/status shaped (tail matters most). The built-in agent
// tools all return documents or result lists today; executors may also set AgentToolExecutionOutput.ResultKind.
var logLikeAgentTools = map[string]bool{}

// ToolResultKindFor decides head-vs-tail truncation from the tool kind and outcome, never from the text itself:
// failed calls are error output (keep the tail), everything else keeps the head unless listed as log-like.
func ToolResultKindFor(toolName string, ok bool) ToolResultKind {
	if !ok || logLikeAgentTools[toolName] {
		return ToolResultKindLog
	}
	return ToolResultKindDocument
}

// ToolResultInput is one tool result destined for an LLM `tool` message.
type ToolResultInput struct {
	ToolName string `json:"toolName"`
	OK       bool   `json:"ok"`
	// Kind overrides ToolResultKindFor when non-empty.
	Kind ToolResultKind `json:"kind,omitempty"`
	// Content is the raw SummaryForLLM text.
	Content string `json:"content"`
	// ArtifactID, when set, is the stored full output the model can page with read_artifact.
	ArtifactID string `json:"artifactId,omitempty"`
	// ArtifactBaseOffset is the starting offset of Content within the stored artifact (e.g. a prior read_artifact slice).
	ArtifactBaseOffset int `json:"artifactBaseOffset,omitempty"`
	// ContentPrefixBytes is the byte (or UTF-16 code-unit when OffsetUnit=="utf16") length of any non-artifact header prepended to Content.
	ContentPrefixBytes int `json:"contentPrefixBytes,omitempty"`
	// OffsetUnit selects "bytes" (default, Go Hub) or "utf16" (JS/TS Hub String.prototype.slice offsets) for nextOffset hints.
	OffsetUnit string `json:"offsetUnit,omitempty"`
}

func (in ToolResultInput) kind() ToolResultKind {
	if in.Kind == ToolResultKindDocument || in.Kind == ToolResultKindLog {
		return in.Kind
	}
	return ToolResultKindFor(in.ToolName, in.OK)
}

// CapToolResult applies the per-result caps. Results within both caps are returned byte-for-byte unchanged.
// Structured JSON results stay valid JSON (inner strings and arrays are shortened instead of slicing the text).
func CapToolResult(in ToolResultInput, b ToolResultBudget) string {
	b = b.normalized()
	return capToolResultTo(in, b.MaxChars, b.MaxLines)
}

// CapStepToolResults caps each result and then enforces the per-step total: when the capped results still exceed
// MaxStepChars, the largest results are shrunk first (water-filling) until the total fits. Order is preserved.
func CapStepToolResults(ins []ToolResultInput, b ToolResultBudget) []string {
	b = b.normalized()
	outs := make([]string, len(ins))
	sizes := make([]int, len(ins))
	total := 0
	for i, in := range ins {
		outs[i] = capToolResultTo(in, b.MaxChars, b.MaxLines)
		sizes[i] = utf8.RuneCountInString(outs[i])
		total += sizes[i]
	}
	if total <= b.MaxStepChars || len(ins) == 0 {
		return outs
	}
	level := waterLevel(sizes, b.MaxStepChars)
	if level < minToolResultShareChars {
		level = minToolResultShareChars
	}
	for i, in := range ins {
		if sizes[i] > level {
			outs[i] = capToolResultTo(in, level, b.MaxLines)
		}
	}
	return outs
}

// waterLevel returns the largest per-result cap C with sum(min(size_i, C)) <= budget.
func waterLevel(sizes []int, budget int) int {
	sorted := append([]int(nil), sizes...)
	sort.Ints(sorted)
	remaining := budget
	for k, s := range sorted {
		share := remaining / (len(sorted) - k)
		if share < s {
			return share
		}
		remaining -= s
	}
	return sorted[len(sorted)-1]
}

func capToolResultTo(in ToolResultInput, maxChars, maxLines int) string {
	s := in.Content
	runes := utf8.RuneCountInString(s)
	if runes <= maxChars && countLines(s) <= maxLines {
		return s
	}
	kind := in.kind()
	artifactID := strings.TrimSpace(in.ArtifactID)
	if out, ok := capJSONResult(s, runes, kind, maxChars, artifactID); ok {
		return out
	}
	return truncateTextResult(s, runes, kind, maxChars, maxLines, artifactID, in.ArtifactBaseOffset, in.ContentPrefixBytes, in.OffsetUnit == "utf16")
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// groupThousands formats n as 48,210.
func groupThousands(n int) string {
	raw := strconv.Itoa(n)
	neg := strings.HasPrefix(raw, "-")
	raw = strings.TrimPrefix(raw, "-")
	var sb strings.Builder
	if neg {
		sb.WriteByte('-')
	}
	for i := 0; i < len(raw); i++ {
		if i > 0 && (len(raw)-i)%3 == 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte(raw[i])
	}
	return sb.String()
}

// truncationMarker builds the single short note the model can act on. byteOffset is the read_artifact offset of the
// first omitted byte (head) and is ignored for tail truncation, where the omitted part starts at offset 0.
func truncationMarker(kind ToolResultKind, omitted, total, byteOffset int, artifactID string) string {
	counts := fmt.Sprintf("%s of %s chars omitted", groupThousands(omitted), groupThousands(total))
	if kind == ToolResultKindLog {
		if artifactID != "" {
			return fmt.Sprintf("[truncated: first %s; use read_artifact with artifactId=%s offset=0 to read the beginning]", counts, artifactID)
		}
		return fmt.Sprintf("[truncated: first %s]", counts)
	}
	if artifactID != "" {
		return fmt.Sprintf("[truncated: %s; use read_artifact with artifactId=%s offset=%d to read more]", counts, artifactID, byteOffset)
	}
	return fmt.Sprintf("[truncated: %s]", counts)
}

func utf16CodeUnitLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// truncateTextResult keeps the head (document) or tail (log) of s within maxChars runes and maxLines lines, marker
// included. Cuts land on rune boundaries and, when that keeps at least half the slice, on a line boundary.
func truncateTextResult(s string, totalRunes int, kind ToolResultKind, maxChars, maxLines int, artifactID string, baseOffset, prefixBytes int, utf16Offsets bool) string {
	// Worst-case marker width: every count at its maximum digit length.
	worstOffset := max(0, baseOffset+len(s))
	reserve := utf8.RuneCountInString(truncationMarker(kind, totalRunes, totalRunes, worstOffset, artifactID)) + 1
	charBudget := maxChars - reserve
	if charBudget < 0 {
		charBudget = 0
	}
	lineBudget := maxLines - 1
	if lineBudget < 0 {
		lineBudget = 0
	}

	if kind == ToolResultKindLog {
		start := tailStartForLines(s, lineBudget)
		lineCut := start > 0
		runeStart := len(s)
		for n := 0; n < charBudget && runeStart > 0; n++ {
			_, size := utf8.DecodeLastRuneInString(s[:runeStart])
			runeStart -= size
		}
		if runeStart > start {
			start = runeStart
			lineCut = false
		}
		if !lineCut && start > 0 && s[start-1] != '\n' {
			if nl := strings.IndexByte(s[start:], '\n'); nl >= 0 && nl+1 <= (len(s)-start)/2 {
				start += nl + 1
			}
		}
		kept := s[start:]
		omitted := totalRunes - utf8.RuneCountInString(kept)
		return truncationMarker(kind, omitted, totalRunes, 0, artifactID) + "\n" + kept
	}

	end := headEndForLines(s, lineBudget)
	lineCut := end < len(s)
	runeEnd := 0
	for n := 0; n < charBudget && runeEnd < len(s); n++ {
		_, size := utf8.DecodeRuneInString(s[runeEnd:])
		runeEnd += size
	}
	if runeEnd < end {
		end = runeEnd
		lineCut = false
	}
	if !lineCut && end < len(s) && s[end] != '\n' {
		if nl := strings.LastIndexByte(s[:end], '\n'); nl >= 0 && nl >= end/2 {
			end = nl
		}
	}
	kept := strings.TrimRight(s[:end], "\r")
	omitted := totalRunes - utf8.RuneCountInString(kept)
	keptUnits := len(kept)
	if utf16Offsets {
		keptUnits = utf16CodeUnitLen(kept)
	}
	nextOffset := max(0, baseOffset) + max(0, keptUnits-max(0, prefixBytes))
	return kept + "\n" + truncationMarker(kind, omitted, totalRunes, nextOffset, artifactID)
}

// headEndForLines returns the byte index just before the newline that ends line number `lines`.
func headEndForLines(s string, lines int) int {
	if lines <= 0 {
		return 0
	}
	seen := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			seen++
			if seen == lines {
				return i
			}
		}
	}
	return len(s)
}

// tailStartForLines returns the byte index where the last `lines` lines begin.
func tailStartForLines(s string, lines int) int {
	if lines <= 0 {
		return len(s)
	}
	end := len(s)
	if strings.HasSuffix(s, "\n") {
		end--
	}
	seen := 0
	for i := end - 1; i >= 0; i-- {
		if s[i] == '\n' {
			seen++
			if seen == lines {
				return i + 1
			}
		}
	}
	return 0
}

// ---- Structured (JSON) capping ----

type jsonNode struct {
	kind byte // 'o' object, 'a' array, 's' string, 'l' literal (number/bool/null)
	lit  string
	keys []string
	vals []*jsonNode
}

func parseJSONNode(dec *json.Decoder, depth int) (*jsonNode, error) {
	if depth > maxToolResultJSONDepth {
		return nil, fmt.Errorf("json too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			n := &jsonNode{kind: 'o'}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, _ := kt.(string)
				v, err := parseJSONNode(dec, depth+1)
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, k)
				n.vals = append(n.vals, v)
			}
			_, err = dec.Token()
			return n, err
		case '[':
			n := &jsonNode{kind: 'a'}
			for dec.More() {
				v, err := parseJSONNode(dec, depth+1)
				if err != nil {
					return nil, err
				}
				n.vals = append(n.vals, v)
			}
			_, err = dec.Token()
			return n, err
		}
		return nil, fmt.Errorf("unexpected delimiter")
	case string:
		return &jsonNode{kind: 's', lit: t}, nil
	case json.Number:
		return &jsonNode{kind: 'l', lit: t.String()}, nil
	case bool:
		return &jsonNode{kind: 'l', lit: strconv.FormatBool(t)}, nil
	case nil:
		return &jsonNode{kind: 'l', lit: "null"}, nil
	}
	return nil, fmt.Errorf("unexpected token")
}

func writeJSONString(buf *bytes.Buffer, s string) {
	enc, _ := marshalCompactJSONNoEscape(s)
	buf.WriteString(enc)
}

type jsonCapper struct {
	strCap, arrCap int
	tail           bool
	cut            bool
}

func (c *jsonCapper) encode(buf *bytes.Buffer, n *jsonNode, extra string) {
	switch n.kind {
	case 'o':
		buf.WriteByte('{')
		for i, k := range n.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJSONString(buf, k)
			buf.WriteByte(':')
			c.encode(buf, n.vals[i], "")
		}
		if extra != "" {
			if len(n.keys) > 0 {
				buf.WriteByte(',')
			}
			key := "_truncated"
			for _, k := range n.keys {
				if k == key {
					key = "_edgefetch_truncated"
				}
			}
			writeJSONString(buf, key)
			buf.WriteByte(':')
			writeJSONString(buf, extra)
		}
		buf.WriteByte('}')
	case 'a':
		items := n.vals
		note := ""
		if c.arrCap >= 0 && len(items) > c.arrCap {
			c.cut = true
			note = fmt.Sprintf("[truncated: %d of %d items omitted]", len(items)-c.arrCap, len(items))
			if c.tail {
				items = items[len(items)-c.arrCap:]
			} else {
				items = items[:c.arrCap]
			}
		}
		parts := make([]func(), 0, len(items)+2)
		if c.tail && note != "" {
			parts = append(parts, func() { writeJSONString(buf, note) })
		}
		for _, it := range items {
			it := it
			parts = append(parts, func() { c.encode(buf, it, "") })
		}
		if !c.tail && note != "" {
			parts = append(parts, func() { writeJSONString(buf, note) })
		}
		if extra != "" {
			parts = append(parts, func() { writeJSONString(buf, extra) })
		}
		buf.WriteByte('[')
		for i, p := range parts {
			if i > 0 {
				buf.WriteByte(',')
			}
			p()
		}
		buf.WriteByte(']')
	case 's':
		s := n.lit
		if c.strCap >= 0 {
			if total := utf8.RuneCountInString(s); total > c.strCap {
				c.cut = true
				omitted := total - c.strCap
				if c.tail {
					s = fmt.Sprintf("[+%d chars]…", omitted) + lastRunes(s, c.strCap)
				} else {
					s = sliceRunesMax(s, c.strCap) + fmt.Sprintf("…[+%d chars]", omitted)
				}
			}
		}
		writeJSONString(buf, s)
	default:
		buf.WriteString(n.lit)
	}
}

func lastRunes(s string, n int) string {
	i := len(s)
	for k := 0; k < n && i > 0; k++ {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	return s[i:]
}

var (
	jsonStrCapLadder = []int{4000, 2000, 1000, 500, 250, 120, 60, 30}
	jsonArrCapLadder = []int{200, 100, 50, 25, 10, 5, 3, 1}
)

// capJSONResult re-encodes a structured result compactly, shortening long strings and arrays (alternating, gentlest
// first) until it fits maxChars. It returns ok=false when s is not a JSON object/array so the caller falls back to text.
func capJSONResult(s string, totalRunes int, kind ToolResultKind, maxChars int, artifactID string) (string, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') || !json.Valid([]byte(trimmed)) {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	root, err := parseJSONNode(dec, 0)
	if err != nil {
		return "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false
	}

	tail := kind == ToolResultKindLog
	render := func(strCap, arrCap int, extra string) (string, bool) {
		c := &jsonCapper{strCap: strCap, arrCap: arrCap, tail: tail}
		var buf bytes.Buffer
		c.encode(&buf, root, extra)
		return buf.String(), c.cut
	}

	// Compacting alone may be enough (e.g. pretty-printed JSON over the line cap); nothing is lost, so no marker.
	if out, _ := render(-1, -1, ""); utf8.RuneCountInString(out) <= maxChars {
		return out, true
	}

	marker := func(outRunes int) string {
		omitted := totalRunes - outRunes
		if omitted < 0 {
			omitted = 0
		}
		note := fmt.Sprintf("[truncated: %s of %s chars omitted; long strings/arrays shortened", groupThousands(omitted), groupThousands(totalRunes))
		if artifactID != "" {
			note += fmt.Sprintf("; use read_artifact with artifactId=%s offset=0 for the full result", artifactID)
		}
		return note + "]"
	}
	// Reserve room for the marker plus its key/element framing.
	reserve := utf8.RuneCountInString(marker(0)) + len(`,"_edgefetch_truncated":""`) + 8
	target := maxChars - reserve

	strCap, arrCap := -1, -1
	si, ai := 0, 0
	for si < len(jsonStrCapLadder) || ai < len(jsonArrCapLadder) {
		if si <= ai && si < len(jsonStrCapLadder) || ai >= len(jsonArrCapLadder) {
			strCap = jsonStrCapLadder[si]
			si++
		} else {
			arrCap = jsonArrCapLadder[ai]
			ai++
		}
		probe, _ := render(strCap, arrCap, "")
		if utf8.RuneCountInString(probe) <= target {
			// Measure with a provisional marker, then render the final one with the real count.
			provisional, _ := render(strCap, arrCap, marker(0))
			out, _ := render(strCap, arrCap, marker(utf8.RuneCountInString(provisional)))
			return out, true
		}
	}

	// Still too large (e.g. an object with a huge number of keys): wrap a text preview in a valid JSON envelope.
	compact, _ := render(-1, -1, "")
	previewBudget := target - 40
	if previewBudget < 0 {
		previewBudget = 0
	}
	for previewBudget >= 0 {
		var buf bytes.Buffer
		buf.WriteString(`{"_truncated":`)
		preview := sliceRunesMax(compact, previewBudget)
		writeJSONString(&buf, marker(utf8.RuneCountInString(preview)))
		buf.WriteString(`,"preview":`)
		writeJSONString(&buf, preview)
		buf.WriteByte('}')
		if out := buf.String(); utf8.RuneCountInString(out) <= maxChars || previewBudget == 0 {
			return out, true
		}
		// Escaping can expand the preview; shrink and retry.
		previewBudget = previewBudget * 3 / 4
	}
	return "", false
}
