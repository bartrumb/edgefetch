// Package passages splits extracted Markdown into heading-aware chunks and ranks them against a query with BM25.
// It backs `POST /v1/extract` ("BM25-ranked passages across 1..20 URLs").
//
// Both hubs split the pages of a collection with it. Lengths count characters.
package passages

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func init() {
	extract.RegisterPassageReranker(RerankDocument)
}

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
	reFenceOpen      = regexp.MustCompile("^(`{3,}|~{3,})(.*)$")
	reFenceClose     = regexp.MustCompile("^(`{3,}|~{3,})\\s*$")
	reFenceOnly      = regexp.MustCompile("^[`~]+\\s*$")
	reHeadingLine    = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	reHeadingPrefix  = regexp.MustCompile(`^#{1,6}\s+`)
	reListItem       = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
	reIndented2      = regexp.MustCompile(`^\s{2,}`)
	reListBreak      = regexp.MustCompile("^(?:#{1,6}\\s+|`{3,}|~{3,}|\\|)")
	reParaBreak      = regexp.MustCompile("^(?:#{1,6}\\s+|`{3,}|~{3,}|\\||>|(?:[-*+]|\\d+[.)])\\s+)")
	reTableSep       = regexp.MustCompile(`^\|\s*[-:]+`)
	reAbbrevTail     = regexp.MustCompile(`(?i)(?:^|\s)(?:e\.g|i\.e|vs|mr|mrs|ms|dr|jr|sr|st|inc|ltd|co|corp|fig|no)$`)
	reTerm           = regexp.MustCompile(`[\p{L}\p{N}_]+`)
	reBoilerFooter   = regexp.MustCompile(`(?i)was this (page )?helpful|all rights reserved|cookie preferences|privacy policy\s*\|\s*terms`)
	reBoilerJSONLD   = regexp.MustCompile(`(?i)"@context"\s*:\s*"https?://schema\.org"`)
	reBoilerHeading  = regexp.MustCompile(`(?i)^(?:on this page|table of contents|in this article|related resources|was this page helpful\??)$`)
	reMDLink         = regexp.MustCompile(`\[([^\]]*)\]\([^)]+\)`)
	reNonProseChars  = regexp.MustCompile("[#>*_`\\-\\s|]+")
	reSentenceOpener = regexp.MustCompile("[\\p{Lu}0-9#*`\\[>-]")
)

func runeLen(s string) int { return len([]rune(s)) }

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// maxTitleChars is the most a title stored with a passage has, in UTF-16 units.
const maxTitleChars = 300

// reCutEntity matches an HTML entity that a cut left without its end.
var reCutEntity = regexp.MustCompile(`&(?:#x[0-9a-fA-F]*|#[0-9]*|[A-Za-z][A-Za-z0-9]*)?$`)

// Title shortens a page's title for the index, without cutting a character or an HTML entity in half.
func Title(title string) string {
	units := 0
	for i, r := range title {
		if units += utf16.RuneLen(r); units > maxTitleChars {
			return strings.TrimSpace(reCutEntity.ReplaceAllString(title[:i], ""))
		}
	}
	return title
}

// Split splits Markdown into ~targetChars chunks on block and sentence boundaries. Every chunk carries its nearest
// heading, no chunk cuts inside a `[link](url)` or inline code, and a chunk never starts mid-sentence.
func Split(markdown string, targetChars, overlapChars int) []Chunk {
	clean := strings.TrimSpace(strings.ReplaceAll(markdown, "\r\n", "\n"))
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
		tl := strings.TrimSpace(line)
		if fm := reFenceOpen.FindStringSubmatch(tl); fm != nil && !(fenceChar == "" && fm[1][0] == '`' && strings.Contains(fm[2], "`")) {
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
		if fenceChar == "" {
			hm = reHeadingLine.FindStringSubmatch(tl)
		}
		if hm != nil {
			if len(buf) > 0 {
				if body := strings.TrimSpace(strings.Join(buf, "\n")); body != "" {
					sections = append(sections, section{heading, body})
				}
				buf = nil
			}
			heading = firstRunes(strings.TrimSpace(hm[2]), 200)
		}
		buf = append(buf, line)
	}
	if len(buf) > 0 {
		body := strings.TrimSpace(strings.Join(buf, "\n"))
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
		if runeLen(sec.body) <= safeTarget {
			add(sec.heading, sec.body)
			continue
		}
		units := atomicUnits(sec.body, safeTarget)
		var cur []unit
		curLen := 0
		for _, u := range units {
			added := runeLen(u.text)
			if len(cur) > 0 {
				added += runeLen(u.sep)
			}
			onlyHeading := len(cur) == 1 && reHeadingPrefix.MatchString(cur[0].text)
			if len(cur) > 0 && !onlyHeading && curLen+added > safeTarget {
				var carry []unit
				for len(carry) < 2 && len(cur) > 1 && isLeadInUnit(cur[len(cur)-1]) {
					if len(cur) == 2 && reHeadingPrefix.MatchString(cur[0].text) {
						break
					}
					carry = append(carry, cur[len(cur)-1])
					cur = cur[:len(cur)-1]
				}
				if r := renderUnits(cur); r != "" {
					add(sec.heading, r)
				}
				var seed []unit
				if len(carry) > 0 {
					for i := len(carry) - 1; i >= 0; i-- {
						seed = append(seed, carry[i])
					}
				} else if safeOverlap > 0 {
					// Carry trailing whole prose units (allowOverlap) into the next chunk, up to safeOverlap characters.
					ov := 0
					for b := len(cur) - 1; b >= 0; b-- {
						c := cur[b]
						if !c.allowOverlap {
							break
						}
						cost := runeLen(c.text)
						if len(seed) > 0 {
							cost += runeLen(c.sep)
						}
						if ov+cost > safeOverlap {
							break
						}
						seed = append([]unit{c}, seed...)
						ov += cost
					}
				}
				cur = seed
				curLen = runeLen(renderUnits(cur))
			}
			next := runeLen(u.text)
			if len(cur) > 0 {
				next += runeLen(u.sep)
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

// isLeadInUnit reports whether u is a short standalone heading or strong-emphasis lead-in (such as a card metric
// like "**200 ms**" or "**99.9%**") that should stay attached to the following block rather than tailing a chunk.
func isLeadInUnit(u unit) bool {
	t := strings.TrimSpace(u.text)
	if t == "" || strings.Contains(t, "\n") || runeLen(t) > 80 {
		return false
	}
	if reHeadingPrefix.MatchString(t) {
		return true
	}
	if u.sep != "\n\n" || !u.allowOverlap || len(t) <= 4 {
		return false
	}
	var inner string
	switch {
	case strings.HasPrefix(t, "**") && strings.HasSuffix(t, "**"):
		inner = t[2 : len(t)-2]
		if strings.Contains(inner, "**") {
			return false
		}
	case strings.HasPrefix(t, "__") && strings.HasSuffix(t, "__"):
		inner = t[2 : len(t)-2]
		if strings.Contains(inner, "__") {
			return false
		}
	default:
		return false
	}
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return false
	}
	switch inner[len(inner)-1] {
	case '.', '?', '!':
		return false
	}
	return true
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
	return strings.TrimSpace(b.String())
}

// atomicUnits splits a section into blocks (fences, headings, tables, list items, quotes, paragraphs) and splits any
// block over safeTarget at safe points.
func atomicUnits(body string, safeTarget int) []unit {
	type block struct{ kind, text, fenceHeader, fenceClose string }
	lines := strings.Split(body, "\n")
	var blocks []block
	for i := 0; i < len(lines); {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" {
			i++
			continue
		}
		if fm := reFenceOpen.FindStringSubmatch(t); fm != nil && !(fm[1][0] == '`' && strings.Contains(fm[2], "`")) {
			ch, n := fm[1][:1], len(fm[1])
			fl := []string{line}
			i++
			closed := false
			for i < len(lines) {
				cl := lines[i]
				fl = append(fl, cl)
				i++
				if cm := reFenceClose.FindStringSubmatch(strings.TrimSpace(cl)); cm != nil && cm[1][:1] == ch && len(cm[1]) >= n {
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
		if reHeadingPrefix.MatchString(t) {
			blocks = append(blocks, block{kind: "heading", text: t})
			i++
			continue
		}
		if strings.HasPrefix(t, "|") {
			var tl []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				tl = append(tl, lines[i])
				i++
			}
			blocks = append(blocks, block{kind: "table", text: strings.Join(tl, "\n")})
			continue
		}
		if reListItem.MatchString(t) {
			il := []string{line}
			i++
			for i < len(lines) {
				nl := lines[i]
				nt := strings.TrimSpace(nl)
				if nt == "" || (reListItem.MatchString(nt) && !reIndented2.MatchString(nl)) || reListBreak.MatchString(nt) {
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
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				ql = append(ql, lines[i])
				i++
			}
			blocks = append(blocks, block{kind: "quote", text: strings.Join(ql, "\n")})
			continue
		}
		var pl []string
		for i < len(lines) {
			pt := strings.TrimSpace(lines[i])
			if pt == "" || reParaBreak.MatchString(pt) {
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
		if runeLen(b.text) <= safeTarget {
			units = append(units, unit{b.text, sep, b.kind == "para" || b.kind == "list" || b.kind == "quote"})
			continue
		}
		switch b.kind {
		case "fence":
			inner := strings.Split(b.text, "\n")
			body := inner[1 : len(inner)-1]
			maxInner := max(80, safeTarget-runeLen(b.fenceHeader)-runeLen(b.fenceClose)-4)
			var cur []string
			curLen := 0
			for _, cl := range body {
				if len(cur) > 0 && curLen+runeLen(cl)+1 > maxInner {
					units = append(units, unit{b.fenceHeader + "\n" + strings.Join(cur, "\n") + "\n" + b.fenceClose, "\n\n", false})
					cur, curLen = nil, 0
				}
				cur = append(cur, cl)
				curLen += runeLen(cl) + 1
			}
			if len(cur) > 0 {
				units = append(units, unit{b.fenceHeader + "\n" + strings.Join(cur, "\n") + "\n" + b.fenceClose, "\n\n", false})
			}
		case "table":
			rows := strings.Split(b.text, "\n")
			hasHeader := len(rows) >= 2 && reTableSep.MatchString(strings.TrimSpace(rows[1]))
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
			curLen := runeLen(header)
			for _, r := range data {
				if len(cur) > base && curLen+runeLen(r)+1 > safeTarget {
					units = append(units, unit{strings.Join(cur, "\n"), "\n\n", false})
					cur = nil
					if header != "" {
						cur = []string{header}
					}
					curLen = runeLen(header)
				}
				cur = append(cur, r)
				curLen += runeLen(r) + 1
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
	trimmed := strings.TrimSpace(blockText)
	if trimmed == "" {
		return nil
	}
	if runeLen(trimmed) <= maxLen {
		return []safeUnit{{trimmed, true}}
	}
	r := []rune(trimmed)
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
			if ch == '.' && i > 0 && i+1 < n && unicode.IsDigit(r[i-1]) && unicode.IsDigit(r[i+1]) && r[i-1] < 128 && r[i+1] < 128 {
				continue
			}
			if ch == '.' && reAbbrevTail.MatchString(string(r[max(0, i-5):i])) {
				continue
			}
			after := i + 1
			for after < n && (r[after] == '"' || r[after] == '\'' || r[after] == '”' || r[after] == ')' || r[after] == ']') {
				after++
			}
			if after < n && unicode.IsSpace(r[after]) {
				next := after
				for next < n && unicode.IsSpace(r[next]) {
					next++
				}
				if next < n && reSentenceOpener.MatchString(string(r[next])) {
					if piece := strings.TrimSpace(string(r[start:after])); piece != "" {
						sentences = append(sentences, piece)
					}
					start = next
					i = next - 1
				}
			}
		}
	}
	if tail := strings.TrimSpace(string(r[start:])); tail != "" {
		sentences = append(sentences, tail)
	}

	var units []safeUnit
	for _, sent := range sentences {
		sr := []rune(sent)
		if len(sr) <= maxLen {
			units = append(units, safeUnit{sent, true})
			continue
		}
		for pos := 0; pos < len(sr); {
			if len(sr)-pos <= maxLen {
				if rem := strings.TrimSpace(string(sr[pos:])); rem != "" {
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
				if bDepth == 0 && pDepth == 0 && unicode.IsSpace(c) {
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
			}
			if sub := strings.TrimSpace(string(sr[pos:cut])); sub != "" {
				units = append(units, safeUnit{sub, false})
			}
			pos = cut
			for pos < len(sr) && unicode.IsSpace(sr[pos]) {
				pos++
			}
		}
	}
	return units
}

var queryStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "for": true, "with": true, "that": true,
	"this": true, "from": true, "what": true, "how": true, "does": true, "do": true, "did": true, "is": true,
	"are": true, "was": true, "were": true, "be": true, "been": true, "being": true, "into": true, "when": true,
	"where": true, "which": true, "who": true, "whom": true, "why": true, "about": true, "of": true, "to": true,
	"in": true, "on": true, "at": true, "by": true, "as": true, "it": true, "its": true, "can": true, "could": true,
	"should": true, "would": true, "will": true, "may": true, "might": true, "have": true, "has": true, "had": true,
	"their": true, "there": true, "these": true, "those": true, "your": true, "our": true,
}

// expandIdentifierTerms splits camelCase, PascalCase, acronym boundaries (HTMLParser -> html, parser), and
// snake_case before lowercasing so identifier queries like `IfNoneMatch` match `If-None-Match` and vice versa.
func expandIdentifierTerms(text string) []string {
	raw := reTerm.FindAllString(text, -1)
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		lower := strings.ToLower(tok)
		out = append(out, lower)
		parts := splitIdentifierParts(tok)
		if len(parts) > 1 {
			for _, p := range parts {
				lp := strings.ToLower(p)
				if lp != "" && lp != lower {
					out = append(out, lp)
				}
			}
		}
	}
	return out
}

func splitIdentifierParts(tok string) []string {
	var parts []string
	for _, seg := range strings.Split(tok, "_") {
		if seg == "" {
			continue
		}
		rs := []rune(seg)
		start := 0
		for i := 1; i < len(rs); i++ {
			prev, cur := rs[i-1], rs[i]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			splitHere := (unicode.IsLower(prev) && unicode.IsUpper(cur)) ||
				(unicode.IsUpper(prev) && unicode.IsUpper(cur) && nextLower) ||
				(unicode.IsLetter(prev) && unicode.IsDigit(cur)) ||
				(unicode.IsDigit(prev) && unicode.IsLetter(cur))
			if splitHere {
				parts = append(parts, string(rs[start:i]))
				start = i
			}
		}
		if start < len(rs) {
			parts = append(parts, string(rs[start:]))
		}
	}
	return parts
}

// QueryTerms are the distinct lowercase terms of at least two characters in a query, at most twelve.
// Common English filler stopwords are filtered before the 12-term cap (falling back to unfiltered terms when
// every query word is a stopword), and camelCase/snake_case identifiers are split into searchable sub-terms.
func QueryTerms(query string) []string {
	expanded := expandIdentifierTerms(query)
	seen := map[string]bool{}
	var all, content []string
	for _, t := range expanded {
		if runeLen(t) < 2 || seen[t] {
			continue
		}
		seen[t] = true
		all = append(all, t)
		if !queryStopwords[t] {
			content = append(content, t)
		}
	}
	out := content
	if len(out) == 0 {
		out = all
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// Tokens are the lowercase terms of a chunk's heading and text, including camelCase/snake_case sub-tokens.
func Tokens(c Chunk) []string {
	return expandIdentifierTerms(c.Heading + " " + c.Text)
}

// boilerplateWeight down-weights legal notices, footers, JSON-LD and link-farm chunks so they never outrank content.
func boilerplateWeight(text, heading string) float64 {
	t := strings.TrimSpace(text)
	switch {
	case t == "":
		return 0.1
	case jobs.IsJobLegalBoilerplateChunk(t, heading):
		return 0.18
	case reBoilerFooter.MatchString(t):
		return 0.25
	case reBoilerJSONLD.MatchString(t):
		return 0.2
	case reBoilerHeading.MatchString(strings.TrimSpace(heading)):
		return 0.35
	}
	withoutLinks := reMDLink.ReplaceAllString(t, " ")
	linkRatio := float64(runeLen(t)-runeLen(withoutLinks)) / float64(max(1, runeLen(t)))
	prose := runeLen(strings.TrimSpace(reNonProseChars.ReplaceAllString(withoutLinks, " ")))
	if linkRatio > 0.55 || (runeLen(t) > 120 && prose < 50) {
		return 0.25
	}
	return 1.0
}

// stemToken performs conservative ASCII plural singularization so headings like "CAPTCHAs" or "Adapters" match
// singular query terms like "captcha" or "adapter" without mangling words ending in "ss", "us", "is", or "os".
func stemToken(t string) string {
	n := len(t)
	if n < 5 {
		return t
	}
	for i := 0; i < n; i++ {
		if t[i] < 'a' || t[i] > 'z' {
			return t
		}
	}
	if n >= 6 && strings.HasSuffix(t, "ies") {
		return t[:n-3] + "y"
	}
	if strings.HasSuffix(t, "shes") || strings.HasSuffix(t, "xes") || strings.HasSuffix(t, "zes") ||
		strings.HasSuffix(t, "tches") || strings.HasSuffix(t, "rches") || strings.HasSuffix(t, "nches") || strings.HasSuffix(t, "lches") {
		return t[:n-2]
	}
	if strings.HasSuffix(t, "s") && !strings.HasSuffix(t, "ss") && !strings.HasSuffix(t, "us") && !strings.HasSuffix(t, "is") && !strings.HasSuffix(t, "os") {
		return t[:n-1]
	}
	return t
}

// Rank scores chunks against a query with BM25 (k1 1.5, b 0.75, a 1.35 boost for terms in the heading, times the
// boilerplate weight) and returns the best topK, best first. For multi-term queries with topK > 1, slots after the
// top passage apply greedy uncovered-term novelty so all query concepts are represented instead of repeating one
// frequent compound term. With no usable query terms it returns the first topK, each scored 1.
func Rank(chunks []Chunk, query string, topK int) []Chunk {
	topK = max(1, min(20, topK))
	if len(chunks) == 0 {
		return nil
	}
	terms := QueryTerms(query)
	if len(terms) == 0 {
		out := make([]Chunk, 0, min(topK, len(chunks)))
		for _, c := range chunks[:min(topK, len(chunks))] {
			c.Score = 1
			out = append(out, c)
		}
		return out
	}
	termStems := make([]string, len(terms))
	for i, q := range terms {
		termStems[i] = stemToken(q)
	}
	toks := make([][]string, len(chunks))
	tfs := make([]map[string]int, len(chunks))
	total := 0
	for i, c := range chunks {
		ts := Tokens(c)
		toks[i] = ts
		total += len(ts)
		tf := make(map[string]int, len(ts))
		for _, t := range ts {
			tf[t]++
			if st := stemToken(t); st != t {
				tf[st]++
			}
		}
		tfs[i] = tf
	}
	avgLen := math.Max(1, float64(total)/float64(len(chunks)))
	df := make([]int, len(terms))
	idf := make([]float64, len(terms))
	for qi, q := range terms {
		st := termStems[qi]
		for i := range chunks {
			if tfs[i][q] > 0 || (st != q && tfs[i][st] > 0) {
				df[qi]++
			}
		}
		n := float64(df[qi])
		idf[qi] = math.Log(1 + (float64(len(chunks))-n+0.5)/(n+0.5))
	}
	const k1, b = 1.5, 0.75
	type scoredEntry struct {
		chunk        Chunk
		bw           float64
		matchedTerms []bool
	}
	entries := make([]scoredEntry, len(chunks))
	for i, c := range chunks {
		tf := tfs[i]
		headLower := strings.ToLower(c.Heading)
		raw := 0.0
		matchedTerms := make([]bool, len(terms))
		for qi, q := range terms {
			st := termStems[qi]
			cnt := tf[q]
			if st != q && tf[st] > cnt {
				cnt = tf[st]
			}
			f := float64(cnt)
			if f == 0 {
				continue
			}
			matchedTerms[qi] = true
			norm := (f * (k1 + 1)) / (f + k1*(1-b+b*float64(len(toks[i]))/avgLen))
			boost := 1.0
			if strings.Contains(headLower, q) || (st != q && strings.Contains(headLower, st)) {
				boost = 1.35
			}
			raw += idf[qi] * norm * boost
		}
		bw := boilerplateWeight(c.Text, c.Heading)
		raw *= bw
		c.Score = round4(raw)
		entries[i] = scoredEntry{chunk: c, bw: bw, matchedTerms: matchedTerms}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].chunk.Score != entries[j].chunk.Score {
			return entries[i].chunk.Score > entries[j].chunk.Score
		}
		return entries[i].chunk.Ordinal < entries[j].chunk.Ordinal
	})

	limit := min(topK, len(entries))
	if limit <= 1 || len(terms) <= 1 {
		out := make([]Chunk, limit)
		for i := range limit {
			out[i] = entries[i].chunk
		}
		return out
	}

	used := make([]bool, len(entries))
	selected := make([]Chunk, 0, limit)
	covered := make([]bool, len(terms))
	for len(selected) < limit {
		bestIdx := -1
		bestEff := -1.0
		for i, e := range entries {
			if used[i] || e.chunk.Score <= 0 {
				continue
			}
			eff := e.chunk.Score
			if len(selected) > 0 {
				novelty := 0.0
				for qi := range terms {
					if e.matchedTerms[qi] && !covered[qi] {
						novelty += idf[qi]
					}
				}
				if novelty > 0 {
					eff += 0.85 * novelty * e.bw
				}
			}
			if bestIdx == -1 || eff > bestEff || (eff == bestEff && (e.chunk.Score > entries[bestIdx].chunk.Score || (e.chunk.Score == entries[bestIdx].chunk.Score && e.chunk.Ordinal < entries[bestIdx].chunk.Ordinal))) {
				bestIdx = i
				bestEff = eff
			}
		}
		if bestIdx == -1 {
			break
		}
		used[bestIdx] = true
		for qi := range terms {
			if entries[bestIdx].matchedTerms[qi] {
				covered[qi] = true
			}
		}
		selected = append(selected, entries[bestIdx].chunk)
	}
	for i, e := range entries {
		if len(selected) >= limit {
			break
		}
		if !used[i] {
			selected = append(selected, e.chunk)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Score != selected[j].Score {
			return selected[i].Score > selected[j].Score
		}
		return selected[i].Ordinal < selected[j].Ordinal
	})
	return selected
}

// round4 rounds like JavaScript's Number(x.toFixed(4)).
func round4(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 4, 64), 64)
	return v
}

// RerankDocument splits long Markdown or text into heading-aware passages, ranks them with BM25
// (including heading boost, plural stemming, boilerplate down-weighting, and uncovered-term novelty),
// and reassembles the top passages in original reading order within maxChars bytes.
func RerankDocument(doc, query string, maxChars int) string {
	query = strings.TrimSpace(query)
	if query == "" || len(doc) == 0 {
		return doc
	}
	if maxChars <= 0 {
		maxChars = 12_000
	}
	truncateUTF8 := func(s string, limit int) string {
		if len(s) <= limit {
			return s
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	terms := QueryTerms(query)
	if len(terms) == 0 {
		return truncateUTF8(doc, maxChars)
	}
	target := min(DefaultChunkChars, max(200, maxChars/2))
	chunks := Split(doc, target, 0)
	if len(chunks) <= 1 {
		return truncateUTF8(doc, maxChars)
	}
	ranked := Rank(chunks, query, min(20, len(chunks)))
	var selected []Chunk
	used := 0
	for _, c := range ranked {
		if c.Score <= 0 && len(selected) > 0 {
			break
		}
		if used+len(c.Text)+2 > maxChars && len(selected) > 0 {
			continue
		}
		selected = append(selected, c)
		used += len(c.Text) + 2
		if used >= maxChars {
			break
		}
	}
	if len(selected) == 0 {
		return truncateUTF8(ranked[0].Text, maxChars)
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Ordinal < selected[j].Ordinal })
	parts := make([]string, len(selected))
	for i, c := range selected {
		parts[i] = c.Text
	}
	return truncateUTF8(strings.Join(parts, "\n\n"), maxChars)
}
