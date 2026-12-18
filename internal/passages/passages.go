// Package passages splits extracted Markdown into heading-aware chunks and ranks them against a query with BM25.
// It backs `POST /v1/extract` ("BM25-ranked passages across 1..20 URLs").
//
// The self-hosted hub and the Cloudflare hub (cmd/edgefetch-wasm, ops passages_split and passages_rank) both use it.
// Lengths count UTF-16 units, and whitespace and lowercasing follow JavaScript, because the search index and the
// clients of both hubs were built on those rules.
package passages

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	// DefaultChunkChars is the target chunk size, in characters.
	DefaultChunkChars = 1500
	// DefaultChunkOverlap is how much trailing prose a chunk repeats from the one before it.
	DefaultChunkOverlap = 150
	maxChunkChars       = 64000
)

// Chunk is one passage of a document.
type Chunk struct {
	Ordinal int     `json:"ordinal"`
	Heading string  `json:"heading"`
	Text    string  `json:"text"`
	Score   float64 `json:"score,omitempty"`
}

var (
	reFenceOpen     = regexp.MustCompile("^(`{3,}|~{3,})([^\\n\\r\\x{2028}\\x{2029}]*)$")
	reFenceClose    = regexp.MustCompile("^(`{3,}|~{3,})$")
	reFenceOnly     = regexp.MustCompile("^[`~]+$")
	reHeadingLine   = regexp.MustCompile(`^#{1,6}` + jsSpaceClass + `+([^\n\r\x{2028}\x{2029}]+)$`)
	reHeadingPrefix = regexp.MustCompile(`^#{1,6}` + jsSpaceClass)
	reListItem      = regexp.MustCompile(`^(?:[-*+]|\d+[.)])` + jsSpaceClass)
	reTableSep      = regexp.MustCompile(`^\|` + jsSpaceClass + `*[-:]`)
	reAbbrevTail    = regexp.MustCompile(`(?:^|` + jsSpaceClass + `)(?:e\.g|i\.e|vs|mr|mrs|ms|dr|jr|sr|st|inc|ltd|co|corp|fig|no)$`)
	rePrivacyTerms  = regexp.MustCompile(`privacy policy` + jsSpaceClass + `*\|` + jsSpaceClass + `*terms`)
	reBoilerJSONLD  = regexp.MustCompile(`"@context"` + jsSpaceClass + `*:` + jsSpaceClass + `*"https?://schema\.org"`)
	reBoilerHeading = regexp.MustCompile(`^(?:on this page|table of contents|in this article|related resources|was this page helpful\??)$`)
	reMDLink        = regexp.MustCompile(`\[([^\]]*)\]\([^)]+\)`)
)

// Split splits Markdown into ~targetChars chunks on block and sentence boundaries. Every chunk carries its nearest
// heading, no chunk cuts inside a `[link](url)` or inline code, and a chunk never starts mid-sentence.
func Split(markdown string, targetChars, overlapChars int) []Chunk {
	clean := trimSpace(strings.ReplaceAll(markdown, "\r\n", "\n"))
	if clean == "" {
		return nil
	}
	safeTarget := min(maxChunkChars, max(200, targetChars))
	safeOverlap := min(safeTarget/3, max(0, overlapChars))

	// Sections at Markdown headings, ignoring `#` lines inside fenced code.
	type section struct{ heading, body string }
	var sections []section
	heading := ""
	var buf []string
	fenceChar, fenceLen := "", 0
	for _, line := range strings.Split(clean, "\n") {
		tl := trimSpace(line)
		if fm := fenceOpen(tl); fm != nil && !(fenceChar == "" && fm[1][0] == '`' && strings.Contains(fm[2], "`")) {
			ch, n := fm[1][:1], len(fm[1])
			if fenceChar == "" {
				fenceChar, fenceLen = ch, n
			} else if ch == fenceChar && n >= fenceLen && reFenceOnly.MatchString(tl) {
				fenceChar, fenceLen = "", 0
			}
			buf = append(buf, line)
			continue
		}
		var hm []string
		if fenceChar == "" && strings.HasPrefix(tl, "#") {
			hm = reHeadingLine.FindStringSubmatch(tl)
		}
		if hm != nil {
			if len(buf) > 0 {
				if body := trimSpace(strings.Join(buf, "\n")); body != "" {
					sections = append(sections, section{heading, body})
				}
				buf = nil
			}
			heading = firstUnits(trimSpace(hm[1]), 200)
		}
		buf = append(buf, line)
	}
	if len(buf) > 0 {
		body := trimSpace(strings.Join(buf, "\n"))
		if fenceChar != "" && body != "" {
			body += "\n" + strings.Repeat(fenceChar, fenceLen)
		}
		if body != "" {
			sections = append(sections, section{heading, body})
		}
	}

	var chunks []Chunk
	add := func(heading, text string) {
		chunks = append(chunks, Chunk{Ordinal: len(chunks), Heading: heading, Text: text})
	}
	for _, sec := range sections {
		if utf16Len(sec.body) <= safeTarget {
			add(sec.heading, sec.body)
			continue
		}
		units := atomicUnits(sec.body, safeTarget)
		var cur []unit
		curLen := 0
		for _, u := range units {
			added := utf16Len(u.text)
			if len(cur) > 0 {
				added += utf16Len(u.sep)
			}
			onlyHeading := len(cur) == 1 && isHeading(cur[0].text)
			if len(cur) > 0 && !onlyHeading && curLen+added > safeTarget {
				if r := renderUnits(cur); r != "" {
					add(sec.heading, r)
				}
				// Carry trailing whole prose units (allowOverlap) into the next chunk, up to safeOverlap characters.
				var seed []unit
				if safeOverlap > 0 {
					ov := 0
					for b := len(cur) - 1; b >= 0; b-- {
						c := cur[b]
						if !c.allowOverlap {
							break
						}
						cost := utf16Len(c.text)
						if len(seed) > 0 {
							cost += utf16Len(c.sep)
						}
						if ov+cost > safeOverlap {
							break
						}
						seed = append([]unit{c}, seed...)
						ov += cost
					}
				}
				cur = seed
				curLen = utf16Len(renderUnits(cur))
			}
			next := utf16Len(u.text)
			if len(cur) > 0 {
				next += utf16Len(u.sep)
			}
			cur = append(cur, u)
			curLen += next
		}
		if len(cur) > 0 {
			if r := renderUnits(cur); r != "" {
				add(sec.heading, r)
			}
		}
	}
	return chunks
}

type unit struct {
	text, sep    string
	allowOverlap bool
}

func renderUnits(us []unit) string {
	if len(us) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(us[0].text)
	for _, u := range us[1:] {
		b.WriteString(u.sep)
		b.WriteString(u.text)
	}
	return trimSpace(b.String())
}

// atomicUnits splits a section into blocks (fences, headings, tables, list items, quotes, paragraphs) and splits any
// block over safeTarget at safe points.
func atomicUnits(body string, safeTarget int) []unit {
	type block struct{ kind, text, fenceHeader, fenceClose string }
	lines := strings.Split(body, "\n")
	var blocks []block
	for i := 0; i < len(lines); {
		line := lines[i]
		t := trimSpace(line)
		if t == "" {
			i++
			continue
		}
		if fm := fenceOpen(t); fm != nil && !(fm[1][0] == '`' && strings.Contains(fm[2], "`")) {
			ch, n := fm[1][:1], len(fm[1])
			fl := []string{line}
			i++
			closed := false
			for i < len(lines) {
				cl := lines[i]
				fl = append(fl, cl)
				i++
				if cm := reFenceClose.FindStringSubmatch(trimSpace(cl)); cm != nil && cm[1][:1] == ch && len(cm[1]) >= n {
					closed = true
					break
				}
			}
			closeFence := strings.Repeat(ch, n)
			if !closed {
				fl = append(fl, closeFence)
			}
			blocks = append(blocks, block{"fence", strings.Join(fl, "\n"), t, closeFence})
			continue
		}
		if isHeading(t) {
			blocks = append(blocks, block{kind: "heading", text: t})
			i++
			continue
		}
		if strings.HasPrefix(t, "|") {
			var tl []string
			for i < len(lines) && strings.HasPrefix(trimSpace(lines[i]), "|") {
				tl = append(tl, lines[i])
				i++
			}
			blocks = append(blocks, block{kind: "table", text: strings.Join(tl, "\n")})
			continue
		}
		if isListItem(t) {
			il := []string{line}
			i++
			for i < len(lines) {
				nl := lines[i]
				nt := trimSpace(nl)
				if nt == "" || (isListItem(nt) && !startsWithTwoSpaces(nl)) || breaksList(nt) {
					break
				}
				il = append(il, nl)
				i++
			}
			blocks = append(blocks, block{kind: "list", text: strings.Join(il, "\n")})
			continue
		}
		if strings.HasPrefix(t, ">") {
			var ql []string
			for i < len(lines) && strings.HasPrefix(trimSpace(lines[i]), ">") {
				ql = append(ql, lines[i])
				i++
			}
			blocks = append(blocks, block{kind: "quote", text: strings.Join(ql, "\n")})
			continue
		}
		var pl []string
		for i < len(lines) {
			pt := trimSpace(lines[i])
			if pt == "" || breaksList(pt) || pt[0] == '>' || isListItem(pt) {
				break
			}
			pl = append(pl, lines[i])
			i++
		}
		if len(pl) > 0 {
			blocks = append(blocks, block{kind: "para", text: strings.Join(pl, "\n")})
		} else {
			i++
		}
	}

	var units []unit
	prevKind := ""
	for _, b := range blocks {
		sep := "\n\n"
		if prevKind == "list" && b.kind == "list" {
			sep = "\n"
		}
		prevKind = b.kind
		if utf16Len(b.text) <= safeTarget {
			units = append(units, unit{b.text, sep, b.kind == "para" || b.kind == "list" || b.kind == "quote"})
			continue
		}
		switch b.kind {
		case "fence":
			inner := strings.Split(b.text, "\n")
			body := inner[1 : len(inner)-1]
			maxInner := max(80, safeTarget-utf16Len(b.fenceHeader)-utf16Len(b.fenceClose)-4)
			var cur []string
			curLen := 0
			for _, cl := range body {
				if len(cur) > 0 && curLen+utf16Len(cl)+1 > maxInner {
					units = append(units, unit{b.fenceHeader + "\n" + strings.Join(cur, "\n") + "\n" + b.fenceClose, "\n\n", false})
					cur, curLen = nil, 0
				}
				cur = append(cur, cl)
				curLen += utf16Len(cl) + 1
			}
			if len(cur) > 0 {
				units = append(units, unit{b.fenceHeader + "\n" + strings.Join(cur, "\n") + "\n" + b.fenceClose, "\n\n", false})
			}
		case "table":
			rows := strings.Split(b.text, "\n")
			hasHeader := len(rows) >= 2 && reTableSep.MatchString(trimSpace(rows[1]))
			header := ""
			data := rows
			if hasHeader {
				header = rows[0] + "\n" + rows[1]
				data = rows[2:]
			}
			base := 0
			var cur []string
			if header != "" {
				cur, base = []string{header}, 1
			}
			curLen := utf16Len(header)
			for _, r := range data {
				if len(cur) > base && curLen+utf16Len(r)+1 > safeTarget {
					units = append(units, unit{strings.Join(cur, "\n"), "\n\n", false})
					cur = nil
					if header != "" {
						cur = []string{header}
					}
					curLen = utf16Len(header)
				}
				cur = append(cur, r)
				curLen += utf16Len(r) + 1
			}
			if len(cur) > base {
				units = append(units, unit{strings.Join(cur, "\n"), "\n\n", false})
			}
		default:
			for idx, su := range splitOversized(b.text, safeTarget) {
				s := sep
				if idx > 0 {
					s = " "
				}
				units = append(units, unit{su.text, s, su.allowOverlap})
			}
		}
	}
	return units
}

type safeUnit struct {
	text         string
	allowOverlap bool
}

// splitOversized splits a long paragraph or list item into sentences, never inside `[...](...)` or inline code, then
// splits any single sentence still over maxLen at safe whitespace.
func splitOversized(blockText string, maxLen int) []safeUnit {
	trimmed := trimSpace(blockText)
	if trimmed == "" {
		return nil
	}
	if utf16Len(trimmed) <= maxLen {
		return []safeUnit{{trimmed, true}}
	}
	r := utf16.Encode([]rune(trimmed))
	n := len(r)
	var sentences []string
	ticks, brackets, parens, start := 0, 0, 0, 0
	for i := 0; i < n; i++ {
		ch := r[i]
		if ch == '`' {
			run := 1
			for i+run < n && r[i+run] == '`' {
				run++
			}
			if ticks == 0 {
				ticks = run
			} else if run == ticks {
				ticks = 0
			}
			i += run - 1
			continue
		}
		if ticks > 0 {
			continue
		}
		if parens > 0 {
			if ch == '(' {
				parens++
			} else if ch == ')' {
				parens = max(0, parens-1)
			}
			continue
		}
		if ch == '[' {
			brackets++
			continue
		}
		if ch == ']' && brackets > 0 {
			brackets--
			if i+1 < n && r[i+1] == '(' {
				parens = 1
				i++
			}
			continue
		}
		if brackets == 0 && (ch == '.' || ch == '!' || ch == '?') {
			if ch == '.' && i > 0 && i+1 < n && isDigit(r[i-1]) && isDigit(r[i+1]) {
				continue
			}
			if ch == '.' && reAbbrevTail.MatchString(asciiLower(decodeUnits(r[max(0, i-5):i]))) {
				continue
			}
			after := i + 1
			for after < n && (r[after] == '"' || r[after] == '\'' || r[after] == '”' || r[after] == ')' || r[after] == ']') {
				after++
			}
			if after < n && isSpace(rune(r[after])) {
				next := after
				for next < n && isSpace(rune(r[next])) {
					next++
				}
				if next < n && opensSentence(rune(r[next])) {
					if piece := trimSpace(decodeUnits(r[start:after])); piece != "" {
						sentences = append(sentences, piece)
					}
					start = next
					i = next - 1
				}
			}
		}
	}
	if tail := trimSpace(decodeUnits(r[start:])); tail != "" {
		sentences = append(sentences, tail)
	}

	var units []safeUnit
	for _, sent := range sentences {
		sr := utf16.Encode([]rune(sent))
		if len(sr) <= maxLen {
			units = append(units, safeUnit{sent, true})
			continue
		}
		for pos := 0; pos < len(sr); {
			if len(sr)-pos <= maxLen {
				if rem := trimSpace(decodeUnits(sr[pos:])); rem != "" {
					units = append(units, safeUnit{rem, false})
				}
				break
			}
			best, firstAfter := -1, -1
			cTicks, bDepth, pDepth := 0, 0, 0
			limit := min(len(sr), pos+maxLen+240)
			for j := pos; j < limit; j++ {
				c := sr[j]
				if c == '`' {
					run := 1
					for j+run < limit && sr[j+run] == '`' {
						run++
					}
					if cTicks == 0 {
						cTicks = run
					} else if run == cTicks {
						cTicks = 0
					}
					j += run - 1
					continue
				}
				if cTicks > 0 {
					continue
				}
				if pDepth > 0 {
					if c == '(' {
						pDepth++
					} else if c == ')' {
						pDepth = max(0, pDepth-1)
					}
					continue
				}
				if c == '[' {
					bDepth++
					continue
				}
				if c == ']' && bDepth > 0 {
					bDepth--
					if j+1 < limit && sr[j+1] == '(' {
						pDepth = 1
						j++
					}
					continue
				}
				if bDepth == 0 && pDepth == 0 && isSpace(rune(c)) {
					if j-pos <= maxLen {
						best = j
					} else if firstAfter == -1 {
						firstAfter = j
						break
					}
				}
			}
			cut := min(len(sr), pos+maxLen)
			if best > pos+maxLen/4 {
				cut = best
			} else if firstAfter > pos {
				cut = firstAfter
			} else if cut < len(sr) && utf16.DecodeRune(rune(sr[cut-1]), rune(sr[cut])) != '\uFFFD' {
				cut-- // keep both halves of a character together
			}
			if sub := trimSpace(decodeUnits(sr[pos:cut])); sub != "" {
				units = append(units, safeUnit{sub, false})
			}
			pos = cut
			for pos < len(sr) && isSpace(rune(sr[pos])) {
				pos++
			}
		}
	}
	return units
}

// QueryTerms are the distinct lowercase terms of at least two characters in a query, at most twelve.
func QueryTerms(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range terms(query) {
		if utf16Len(t) >= 2 && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// Tokens are the lowercase terms of a chunk's heading and text.
func Tokens(c Chunk) []string {
	return terms(c.Heading + " " + c.Text)
}

// boilerplateWeight down-weights legal notices, footers, JSON-LD and link-farm chunks so they never outrank content.
func boilerplateWeight(text, heading string) float64 {
	t := trimSpace(text)
	if t == "" {
		return 0.1
	}
	if jobs.IsJobLegalBoilerplateChunk(t, heading) {
		return 0.18
	}
	lower := asciiLower(t)
	if strings.Contains(lower, "was this helpful") || strings.Contains(lower, "was this page helpful") ||
		strings.Contains(lower, "all rights reserved") || strings.Contains(lower, "cookie preferences") ||
		(strings.Contains(lower, "privacy policy") && rePrivacyTerms.MatchString(lower)) {
		return 0.25
	}
	if strings.Contains(lower, `"@context"`) && reBoilerJSONLD.MatchString(lower) {
		return 0.2
	}
	if reBoilerHeading.MatchString(asciiLower(trimSpace(heading))) {
		return 0.35
	}
	withoutLinks := t
	if strings.Contains(t, "](") {
		withoutLinks = reMDLink.ReplaceAllString(t, " ")
	}
	size := utf16Len(t)
	linkRatio := float64(size-utf16Len(withoutLinks)) / float64(max(1, size))
	if linkRatio > 0.55 || (size > 120 && proseLen(withoutLinks) < 50) {
		return 0.25
	}
	return 1.0
}

// Stats is what ranking needs to know about one chunk. A caller whose chunks do not fit one engine call collects the
// stats in several calls and ranks them together.
type Stats struct {
	Terms  int     `json:"n"`           // how many terms the chunk has
	Counts []int   `json:"f"`           // how often each query term occurs
	InHead []bool  `json:"h,omitempty"` // whether the heading contains each query term; nil when none
	Weight float64 `json:"w"`
}

// Ranked points at a chunk by its position in the ranked list.
type Ranked struct {
	Index int
	Score float64
}

// CollectStats measures chunks against the query terms.
func CollectStats(chunks []Chunk, queryTerms []string) []Stats {
	out := make([]Stats, len(chunks))
	for i, c := range chunks {
		st := Stats{Counts: make([]int, len(queryTerms)), Weight: 1}
		found := false
		for _, t := range Tokens(c) {
			st.Terms++
			for qi, q := range queryTerms {
				if t == q {
					st.Counts[qi]++
					found = true
				}
			}
		}
		// A chunk without any query term scores zero whatever its weight, so the costly checks are skipped.
		if found {
			st.Weight = boilerplateWeight(c.Text, c.Heading)
			head := lower(c.Heading)
			for qi, q := range queryTerms {
				if strings.Contains(head, q) {
					if st.InHead == nil {
						st.InHead = make([]bool, len(queryTerms))
					}
					st.InHead[qi] = true
				}
			}
		}
		out[i] = st
	}
	return out
}

// RankStats scores chunks with BM25 (k1 1.5, b 0.75, a 1.35 boost for terms in the heading, times the boilerplate
// weight) and returns the best topK (1 to 20), best first. Equal scores keep document order.
func RankStats(stats []Stats, topK int) []Ranked {
	if len(stats) == 0 {
		return nil
	}
	total := 0
	df := make([]int, len(stats[0].Counts))
	for _, st := range stats {
		total += st.Terms
		for qi, f := range st.Counts {
			if f > 0 {
				df[qi]++
			}
		}
	}
	avgLen := math.Max(1, float64(total)/float64(len(stats)))
	const k1, b = 1.5, 0.75
	scored := make([]Ranked, len(stats))
	for i, st := range stats {
		raw := 0.0
		for qi, count := range st.Counts {
			if count == 0 {
				continue
			}
			f, n := float64(count), float64(df[qi])
			idf := math.Log(1 + (float64(len(stats))-n+0.5)/(n+0.5))
			norm := (f * (k1 + 1)) / (f + k1*(1-b+(b*float64(st.Terms))/avgLen))
			boost := 1.0
			if st.InHead != nil && st.InHead[qi] {
				boost = 1.35
			}
			raw += idf * norm * boost
		}
		scored[i] = Ranked{Index: i, Score: round4(raw * st.Weight)}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	return scored[:min(clampTopK(topK), len(scored))]
}

func clampTopK(topK int) int { return max(1, min(20, topK)) }

// Rank returns the topK chunks that match the query best, best first, with their scores. With no usable query terms
// it returns the first topK, each scored 1.
func Rank(chunks []Chunk, query string, topK int) []Chunk {
	if len(chunks) == 0 {
		return nil
	}
	queryTerms := QueryTerms(query)
	if len(queryTerms) == 0 {
		out := append([]Chunk(nil), chunks[:min(clampTopK(topK), len(chunks))]...)
		for i := range out {
			out[i].Score = 1
		}
		return out
	}
	var out []Chunk
	for _, r := range RankStats(CollectStats(chunks, queryTerms), topK) {
		c := chunks[r.Index]
		c.Score = r.Score
		out = append(out, c)
	}
	return out
}

// round4 rounds like JavaScript's Number(x.toFixed(4)): exact ties go up, where strconv would pick the even digit.
func round4(x float64) float64 {
	if y := x * 32; y == math.Trunc(y) && math.Mod(y, 2) == 1 {
		return (math.Floor(x*1e4) + 1) / 1e4
	}
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 4, 64), 64)
	return v
}
