package agentloop

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

const (
	// pageViewChars is how much of one page the model sees.
	pageViewChars = 6500
	// pageEvidenceChars is how much of one page is kept to write the answer from.
	pageEvidenceChars = 14000
	// pageHeadChars is the opening of a long page, which is always shown: title, introduction, table of contents.
	pageHeadChars = 1500
	// headingMinTerms is how many words of the request a section heading must contain to be shown first.
	headingMinTerms = 2

	longPageNote = "\n\n[Long page: showing its opening and the passages most relevant to the request.]"
)

var (
	reFocusWord    = newLazyRegexp(`[\p{L}\p{N}_]+`)
	reHeadingStart = newLazyRegexp(`^#{1,6}\s+`)

	// focusStopwords never identify the relevant part of a page.
	focusStopwords = wordSet(`a an and are as at be but by can could did do does for from had has have how i in into is it its me my of on or
		our please should so tell than that the their them then there these they this those to us was we were what when
		where which who whom why will with would you your answer answers sentence sentences source sources cite briefly
		short list give find show explain describe summarize about any all also add adds added one two three few
		several some many most more`)
)

func wordSet(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[w] = true
	}
	return out
}

// focusQuery turns the model's query for a page and the user's request into ranking terms, the model's first. The
// ranker keeps 12 terms and does no stemming, so filler words are dropped and simple plurals get their singular.
func focusQuery(modelQuery, request string) string {
	var terms []string
	add := func(t string) {
		if utf8.RuneCountInString(t) >= 2 && !focusStopwords[t] && !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	for _, w := range reFocusWord.get().FindAllString(strings.ToLower(modelQuery+" "+request), -1) {
		if focusStopwords[w] {
			continue
		}
		add(w)
		switch {
		case len(w) > 4 && strings.HasSuffix(w, "ies"):
			add(strings.TrimSuffix(w, "ies") + "y")
		case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
			add(strings.TrimSuffix(w, "s"))
		}
	}
	return strings.Join(terms[:min(12, len(terms))], " ")
}

// clipAtParagraph cuts text to limit characters, at a paragraph or line end when one is near.
func clipAtParagraph(text string, limit int) string {
	cut := sliceRunesMax(text, limit)
	if len(cut) == len(text) {
		return text
	}
	for _, sep := range []string{"\n\n", "\n"} {
		if i := strings.LastIndex(cut, sep); i > len(cut)*6/10 {
			return strings.TrimRight(cut[:i], " \t\r\n")
		}
	}
	return strings.TrimRight(cut, " \t\r\n") + "…"
}

// pageFocus finds the parts of one page that a request is about. The page is split and ranked once, for all its views.
type pageFocus struct {
	markdown, focus  string
	split            bool
	sections, ranked []passages.Chunk
}

// view returns at most budget characters of the page. A longer page is its opening plus, in page order, the start of
// each section whose heading names the request, then the best-ranked passages that still fit. Ranking alone misses
// short sections of links, which it takes for navigation.
func (p *pageFocus) view(budget int) (text string, focused bool) {
	whole := sliceRunesMax(p.markdown, budget)
	if len(whole) == len(p.markdown) || strings.TrimSpace(p.focus) == "" {
		return whole, false
	}
	if !p.split {
		p.split = true
		chunks := passages.Split(p.markdown, passages.DefaultChunkChars, passages.DefaultChunkOverlap)
		p.sections, p.ranked = sectionsNaming(chunks, p.focus), passages.Rank(chunks, p.focus, 20)
	}
	head := sliceRunesMax(p.markdown, pageHeadChars)
	if i := strings.LastIndex(head, "\n\n"); i > len(head)/2 {
		head = head[:i]
	}
	room := budget - utf8.RuneCountInString(head) - utf8.RuneCountInString(longPageNote)
	picked := map[int]passages.Chunk{}
	take := func(c passages.Chunk, limit int) {
		if _, dup := picked[c.Ordinal]; dup {
			return
		}
		c.Text = clipAtParagraph(strings.TrimSpace(c.Text), limit)
		if c.Text == "" || strings.Contains(head, sliceRunesMax(c.Text, 120)) {
			return
		}
		cost := utf8.RuneCountInString(c.Text) + 8
		if c.Heading != "" {
			cost += utf8.RuneCountInString(c.Heading) + 4
		}
		if cost <= room {
			room -= cost
			picked[c.Ordinal] = c
		}
	}
	// One long section must not crowd out short ones.
	for _, c := range p.sections {
		take(c, max(600, budget/8))
	}
	for _, c := range p.ranked {
		if c.Score > 0 {
			take(c, room)
		}
	}
	if len(picked) == 0 {
		return whole, false
	}

	ordinals := make([]int, 0, len(picked))
	for o := range picked {
		ordinals = append(ordinals, o)
	}
	sort.Ints(ordinals)
	parts := []string{strings.TrimSpace(head)}
	for _, o := range ordinals {
		c := picked[o]
		if c.Heading != "" && !reHeadingStart.MatchString(c.Text) {
			c.Text = "## " + c.Heading + "\n" + c.Text
		}
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n\n...\n\n") + longPageNote, true
}

// sectionsNaming returns the first passage of every section whose heading has enough words of the request, the best
// match first.
func sectionsNaming(chunks []passages.Chunk, focus string) []passages.Chunk {
	terms := strings.Fields(strings.ToLower(focus))
	slices.Sort(terms)
	terms = slices.Compact(terms)
	seen := map[string]bool{}
	matched := map[int]int{}
	var out []passages.Chunk
	for _, c := range chunks {
		if c.Heading == "" || seen[c.Heading] {
			continue
		}
		seen[c.Heading] = true
		words := reFocusWord.get().FindAllString(strings.ToLower(c.Heading), -1)
		for _, t := range terms {
			if slices.Contains(words, t) {
				matched[c.Ordinal]++
			}
		}
		if matched[c.Ordinal] >= headingMinTerms {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return matched[out[i].Ordinal] > matched[out[j].Ordinal] })
	return out
}
