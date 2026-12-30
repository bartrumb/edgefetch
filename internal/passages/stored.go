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
		bodyCount         map[string]int
		title, heading    []string
		length, textWords int
	}
	termStems := make([]string, len(terms))
	for i, t := range terms {
		termStems[i] = stemToken(t)
	}
	containsTerm := func(list []string, term, stem string) bool {
		for _, w := range list {
			if w == term || w == stem || (stem != "" && stemToken(w) == stem) {
				return true
			}
		}
		return false
	}
	parsed := make([]passage, len(found))
	holding := make([]int, len(terms)) // how many passages hold a term
	total := 0
	for i, f := range found {
		p := passage{
			count:     map[string]int{},
			bodyCount: map[string]int{},
			title:     words(strings.ToLower(f.Title)),
			heading:   words(strings.ToLower(f.Heading)),
		}
		text := words(strings.ToLower(f.Text))
		for _, word := range slices.Concat(p.title, p.heading, text) {
			p.count[word]++
			if st := stemToken(word); st != word {
				p.count[st]++
			}
		}
		for _, word := range slices.Concat(p.heading, text) {
			p.bodyCount[word]++
			if st := stemToken(word); st != word {
				p.bodyCount[st]++
			}
		}
		p.textWords, p.length = len(text), len(p.title)+len(p.heading)+len(text)
		for ti, term := range terms {
			st := termStems[ti]
			if p.count[term] > 0 || (st != term && p.count[st] > 0) {
				holding[ti]++
			}
		}
		total += p.length
		parsed[i] = p
	}

	const k1, b = 1.5, 0.75
	averageLength := max(1, float64(total)/float64(max(1, len(found))))
	idf := make([]float64, len(terms))
	for ti := range terms {
		n := float64(holding[ti])
		idf[ti] = math.Log(1 + (float64(len(found))-n+0.5)/(n+0.5) + 0.35)
	}
	round2 := func(x float64) float64 {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0.12
		}
		v, _ := strconv.ParseFloat(strconv.FormatFloat(max(0.12, x), 'f', 2, 64), 64)
		return v
	}
	type rankedHit struct {
		hit       StoredHit
		bodyTerms []bool
	}
	ranked := []rankedHit{}
	for i, p := range parsed {
		matched, score := 0.0, 0.0
		bodyTerms := make([]bool, len(terms))
		for ti, term := range terms {
			st := termStems[ti]
			cnt := p.count[term]
			if st != term && p.count[st] > cnt {
				cnt = p.count[st]
			}
			count := float64(cnt)
			if count == 0 {
				continue
			}
			matched++
			if p.bodyCount[term] > 0 || (st != term && p.bodyCount[st] > 0) {
				bodyTerms[ti] = true
			}
			weight := idf[ti]
			if containsTerm(p.title, term, st) {
				weight *= 1.55
			}
			if containsTerm(p.heading, term, st) {
				weight *= 1.35
			}
			score += weight * count * (k1 + 1) / (count + k1*(1-b+b*float64(p.length)/averageLength))
		}
		if matched == 0 {
			continue
		}
		score += 0.65 * matched / float64(len(terms))
		if !math.IsNaN(found[i].Rank) && !math.IsInf(found[i].Rank, 0) {
			score += min(4, 0.25*max(0, -found[i].Rank))
		}
		score += min(0.45, 0.5*matched/math.Sqrt(float64(max(8, p.textWords))))
		hit := StoredHit{Index: i, Score: round2(score)}
		if snippet, shortened := Snippet(found[i].Text, terms); shortened {
			hit.Snippet = snippet
		}
		ranked = append(ranked, rankedHit{hit: hit, bodyTerms: bodyTerms})
	}
	if len(ranked) <= 1 || len(terms) <= 1 {
		slices.SortStableFunc(ranked, func(x, y rankedHit) int {
			a, b := found[x.hit.Index], found[y.hit.Index]
			return cmp.Or(cmp.Compare(y.hit.Score, x.hit.Score), cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.Ordinal, b.Ordinal))
		})
		hits := make([]StoredHit, len(ranked))
		for i, r := range ranked {
			hits[i] = r.hit
		}
		return hits
	}
	used := make([]bool, len(ranked))
	hits := make([]StoredHit, 0, len(ranked))
	covered := make([]bool, len(terms))
	for len(hits) < len(ranked) {
		bestIdx := -1
		bestEff := -1.0
		for i, r := range ranked {
			if used[i] {
				continue
			}
			eff := r.hit.Score
			if len(hits) > 0 {
				novelty := 0.0
				for ti := range terms {
					if r.bodyTerms[ti] && !covered[ti] {
						novelty += idf[ti]
					}
				}
				if novelty > 0 {
					eff += 1.25 * novelty
				}
			}
			if bestIdx == -1 || eff > bestEff {
				bestIdx = i
				bestEff = eff
			} else if eff == bestEff {
				a, b := found[r.hit.Index], found[ranked[bestIdx].hit.Index]
				if cmp.Or(cmp.Compare(r.hit.Score, ranked[bestIdx].hit.Score), cmp.Compare(b.Rank, a.Rank), cmp.Compare(b.Ordinal, a.Ordinal)) > 0 {
					bestIdx = i
				}
			}
		}
		used[bestIdx] = true
		for ti := range terms {
			if ranked[bestIdx].bodyTerms[ti] {
				covered[ti] = true
			}
		}
		chosen := ranked[bestIdx].hit
		if len(hits) > 0 {
			chosen.Score = round2(min(hits[len(hits)-1].Score, bestEff))
		}
		hits = append(hits, chosen)
	}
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
