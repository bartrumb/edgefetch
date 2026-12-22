package passages

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxSearchTerms = 12
	// A passage longer than fullTextChars is shown as a snippet of at most snippetChars.
	fullTextChars = 280
	snippetChars  = 200
)

// StoredPassage is a passage that full-text search found in a collection. Rank is the search engine's own score: lower
// is better.
type StoredPassage struct {
	Title   string  `json:"title"`
	Heading string  `json:"heading"`
	Text    string  `json:"text"`
	Ordinal int     `json:"ordinal"`
	Rank    float64 `json:"rank"`
}

// StoredHit is the place of one StoredPassage in the results. Snippet is empty when the text is short enough to show.
type StoredHit struct {
	Index   int     `json:"index"`
	Score   float64 `json:"score"`
	Snippet string  `json:"snippet,omitempty"`
}

func words(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

// SearchTerms returns the distinct words to look for, in lower case. A caller's AND, OR, NOT and NEAR are not words to
// look for, unless one of them in lower case is the whole query.
func SearchTerms(query string) []string {
	all := words(query)
	hasOperators := len(all) > 1 || strings.ContainsAny(query, `()"^*:`)
	var terms []string
	for _, word := range all {
		term := strings.ToLower(word)
		isOperator := term == "and" || term == "or" || term == "not" || term == "near"
		if isOperator && (hasOperators || word == strings.ToUpper(word)) || slices.Contains(terms, term) {
			continue
		}
		if terms = append(terms, term); len(terms) == maxSearchTerms {
			break
		}
	}
	return terms
}

// ClampSearchLimit bounds a collection search limit to [1, 50], defaulting to 10 when absent or non-finite.
func ClampSearchLimit(limit *float64) int {
	if limit == nil || math.IsNaN(*limit) || math.IsInf(*limit, 0) {
		return 10
	}
	f := math.Floor(*limit)
	if f < 1 {
		return 1
	}
	if f > 50 {
		return 50
	}
	return int(f)
}

// FTSMatchQuery formats sanitized search terms into an SQLite FTS5 OR MATCH expression.
func FTSMatchQuery(terms []string) string {
	if len(terms) == 0 {
		return ""
	}
	quoted := make([]string, len(terms))
	for i, term := range terms {
		quoted[i] = `"` + term + `"`
	}
	return strings.Join(quoted, " OR ")
}

// RankStored orders what full-text search found, best first. It scores the passages against each other, because the
// engine's own scores are all close to zero in a small collection. A passage without any of the terms is left out.
func RankStored(found []StoredPassage, terms []string) []StoredHit {
	type passage struct {
		count             map[string]int
		title, heading    []string
		length, textWords int
	}
	parsed := make([]passage, len(found))
	holding := map[string]int{} // how many passages hold a term
	total := 0
	for i, f := range found {
		p := passage{count: map[string]int{}, title: words(strings.ToLower(f.Title)), heading: words(strings.ToLower(f.Heading))}
		text := words(strings.ToLower(f.Text))
		for _, word := range slices.Concat(p.title, p.heading, text) {
			p.count[word]++
		}
		p.textWords, p.length = len(text), len(p.title)+len(p.heading)+len(text)
		for _, term := range terms {
			if p.count[term] > 0 {
				holding[term]++
			}
		}
		total += p.length
		parsed[i] = p
	}

	const k1, b = 1.5, 0.75
	averageLength := max(1, float64(total)/float64(max(1, len(found))))
	hits := []StoredHit{}
	for i, p := range parsed {
		matched, score := 0.0, 0.0
		for _, term := range terms {
			count := float64(p.count[term])
			if count == 0 {
				continue
			}
			matched++
			n := float64(holding[term])
			weight := math.Log(1 + (float64(len(found))-n+0.5)/(n+0.5) + 0.35)
			if slices.Contains(p.title, term) {
				weight *= 1.55
			}
			if slices.Contains(p.heading, term) {
				weight *= 1.35
			}
			score += weight * count * (k1 + 1) / (count + k1*(1-b+b*float64(p.length)/averageLength))
		}
		if matched == 0 {
			continue
		}
		score += 0.65 * matched / float64(len(terms))
		score += min(4, 0.25*max(0, -found[i].Rank))
		score += min(0.45, 0.5*matched/math.Sqrt(float64(max(8, p.textWords))))
		rounded, _ := strconv.ParseFloat(strconv.FormatFloat(max(0.12, score), 'f', 2, 64), 64)
		hit := StoredHit{Index: i, Score: rounded}
		if snippet, shortened := Snippet(found[i].Text, terms); shortened {
			hit.Snippet = snippet
		}
		hits = append(hits, hit)
	}
	slices.SortStableFunc(hits, func(x, y StoredHit) int {
		a, b := found[x.Index], found[y.Index]
		return cmp.Or(cmp.Compare(y.Score, x.Score), cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.Ordinal, b.Ordinal))
	})
	return hits
}

// Snippet returns text on one line. A long text is shortened to the part around the first of the terms, which are in
// lower case.
func Snippet(text string, terms []string) (snippet string, shortened bool) {
	line := []rune(strings.Join(strings.Fields(text), " "))
	if len(line) <= fullTextChars {
		return string(line), false
	}
	// Rune by rune, so that a place in lower is the same place in line.
	lower := make([]rune, len(line))
	for i, r := range line {
		lower[i] = unicode.ToLower(r)
	}
	lowered, first := string(lower), -1
	for _, term := range terms {
		if at := strings.Index(lowered, term); term != "" && at >= 0 && (first < 0 || at < first) {
			first = at
		}
	}
	if first >= 0 {
		first = runeLen(lowered[:first])
	}

	const room = snippetChars - 2*len("...")
	start := max(0, first-room/2)
	if start > 0 {
		if space := slices.Index(line[start:], ' '); space >= 0 && space < 24 {
			start += space + 1
		}
	}
	end := min(len(line), start+room)
	if end < len(line) {
		for cut := end; cut > start+40; cut-- {
			if line[cut] == ' ' {
				end = cut
				break
			}
		}
	}
	snippet = strings.TrimSpace(string(line[start:end]))
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(line) {
		snippet += "..."
	}
	return snippet, true
}
