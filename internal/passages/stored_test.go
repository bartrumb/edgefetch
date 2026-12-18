package passages

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSearchTerms(t *testing.T) {
	for query, want := range map[string]string{
		`agents" OR NEAR( café`:     "agents café",
		`"unbalanced AND (`:         "unbalanced",
		"rock and roll":             "rock roll",
		"and":                       "and",
		"AND":                       "",
		"(and)":                     "",
		"!!! ???":                   "",
		"":                          "",
		"Go GO go_lang":             "go go_lang",
		"1 2 3 4 5 6 7 8 9 a b c d": "1 2 3 4 5 6 7 8 9 a b c",
	} {
		if got := strings.Join(SearchTerms(query), " "); got != want {
			t.Errorf("SearchTerms(%q) = %q, want %q", query, got, want)
		}
	}
}

func TestRankStored(t *testing.T) {
	long := strings.Repeat("Storage nodes replicate blocks and verify checksums. ", 8) + "Cache-Control headers guide proxies."
	found := []StoredPassage{
		{Title: "Distributed Storage", Text: long, Rank: -0.1},
		{Title: "HTTP Caching", Heading: "Cache-Control", Text: "Caching stores HTTP replies.", Rank: -0.1, Ordinal: 1},
		{Title: "Cooking", Text: "Nothing of the kind.", Rank: -3},
		{Title: "HTTP Caching", Heading: "Cache-Control", Text: "Caching stores HTTP replies.", Rank: -0.1, Ordinal: 0},
	}
	hits := RankStored(found, SearchTerms("HTTP caching cache control"))
	var order []int
	for _, hit := range hits {
		order = append(order, hit.Index)
	}
	if !slices.Equal(order, []int{3, 1, 0}) {
		t.Fatalf("order %v", order)
	}
	if hits[0].Score <= hits[2].Score || hits[0].Snippet != "" || !strings.Contains(hits[2].Snippet, "Cache-Control") {
		t.Errorf("hits %+v", hits)
	}
	if got := RankStored(nil, []string{"x"}); len(got) != 0 {
		t.Errorf("nothing found gave %v", got)
	}
}

func TestSnippet(t *testing.T) {
	if got, shortened := Snippet("one\n\n two", nil); got != "one two" || shortened {
		t.Errorf("short text: %q %v", got, shortened)
	}
	// Lower-casing changes the length of these in bytes.
	for _, filler := range []string{"\xff", "\u0130", "\u212a", "слово ", "word "} {
		got, shortened := Snippet(strings.Repeat(filler, 400)+" НУЖНОЕ place "+strings.Repeat("after ", 60), []string{"нужное"})
		if !shortened || !strings.Contains(got, "НУЖНОЕ") || utf8.RuneCountInString(got) > snippetChars || !utf8.ValidString(got) {
			t.Errorf("after %q: %q", filler, got)
		}
	}
	if got, _ := Snippet(strings.Repeat("word ", 100), []string{"absent"}); !strings.HasPrefix(got, "word") || !strings.HasSuffix(got, "word...") {
		t.Errorf("no term: %q", got)
	}
}
