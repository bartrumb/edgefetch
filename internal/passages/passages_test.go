package passages

import (
	"strings"
	"testing"
)

func TestSplitKeepsSectionsAndHeadings(t *testing.T) {
	md := "# Title\n\nIntro text.\n\n## Install\n\nRun the installer.\n\n```sh\n# not a heading\ngo install\n```\n\n## Use\n\nCall it."
	chunks := Split(md, DefaultChunkChars, DefaultChunkOverlap)
	if len(chunks) != 3 {
		t.Fatalf("want 3 sections, got %d: %+v", len(chunks), chunks)
	}
	for i, want := range []string{"Title", "Install", "Use"} {
		if chunks[i].Heading != want || chunks[i].Ordinal != i {
			t.Errorf("chunk %d: heading %q ordinal %d, want %q %d", i, chunks[i].Heading, chunks[i].Ordinal, want, i)
		}
	}
	if !strings.Contains(chunks[1].Text, "# not a heading") {
		t.Error("a # line inside a code fence must not start a section")
	}
}

func TestSplitLongSectionNeverCutsLinksOrCode(t *testing.T) {
	var b strings.Builder
	b.WriteString("## Long\n\n")
	for i := 0; i < 60; i++ {
		b.WriteString("Sentence number one with a [link to the docs](https://example.com/a/very/long/path) and `inline code`. ")
	}
	chunks := Split(b.String(), 400, 100)
	if len(chunks) < 3 {
		t.Fatalf("want several chunks, got %d", len(chunks))
	}
	for _, c := range chunks {
		if strings.Count(c.Text, "[") != strings.Count(c.Text, "](") || strings.Count(c.Text, "`")%2 != 0 {
			t.Fatalf("chunk cuts a link or inline code: %q", c.Text)
		}
		if c.Heading != "Long" {
			t.Errorf("heading %q", c.Heading)
		}
		if first := []rune(strings.TrimSpace(c.Text))[0]; first >= 'a' && first <= 'z' {
			t.Errorf("chunk starts mid-sentence: %.40q", c.Text)
		}
	}
	// Consecutive prose chunks share overlap.
	if !strings.HasPrefix(chunks[1].Text, "Sentence") {
		t.Errorf("second chunk should start on a sentence: %.40q", chunks[1].Text)
	}
}

func TestSplitLongFenceStaysFenced(t *testing.T) {
	var b strings.Builder
	b.WriteString("## Code\n\n```go\n")
	for i := 0; i < 80; i++ {
		b.WriteString("fmt.Println(\"line\")\n")
	}
	b.WriteString("```\n")
	chunks := Split(b.String(), 300, 50)
	if len(chunks) < 3 {
		t.Fatalf("want the long block split, got %d chunks", len(chunks))
	}
	for _, c := range chunks {
		// Every piece of the block opens and closes its own fence (a heading may lead the first piece).
		if strings.Count(c.Text, "```")%2 != 0 || !strings.HasSuffix(c.Text, "```") {
			t.Fatalf("a piece of a long code block must be fenced on both ends: %q", c.Text)
		}
	}
}

func TestRankPrefersMatchesAndPenalizesBoilerplate(t *testing.T) {
	chunks := []Chunk{
		{Ordinal: 0, Heading: "Intro", Text: "General overview of the product."},
		{Ordinal: 1, Heading: "Pricing", Text: "Pricing starts at ten dollars. Pricing is monthly."},
		{Ordinal: 2, Heading: "Footer", Text: "Pricing. All rights reserved."},
	}
	got := Rank(chunks, "pricing plans", 3)
	if got[0].Ordinal != 1 {
		t.Fatalf("best chunk should be the pricing section: %+v", got)
	}
	if got[0].Score <= got[1].Score {
		t.Errorf("scores must be descending: %+v", got)
	}
	var footer Chunk
	for _, c := range got {
		if c.Ordinal == 2 {
			footer = c
		}
	}
	if footer.Score >= got[0].Score/2 {
		t.Errorf("footer boilerplate should be heavily down-weighted: %+v", got)
	}
	if none := Rank(chunks, "a", 2); len(none) != 2 || none[0].Score != 1 || none[0].Ordinal != 0 {
		t.Errorf("no usable terms returns the first chunks scored 1: %+v", none)
	}
}

func TestQueryTerms(t *testing.T) {
	got := QueryTerms("What is the Pricing, pricing? a b c1")
	want := []string{"what", "is", "the", "pricing", "c1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("QueryTerms = %v, want %v", got, want)
	}
}

func TestTextRulesFollowJavaScript(t *testing.T) {
	if got := trimSpace("\ufeff\u00a0x\u0085\u3000"); got != "x\u0085" {
		t.Errorf("trimSpace = %q", got)
	}
	if got := lower("ΟΔΟΣ ΣΑΣ. İ Σ"); got != "οδος σας. i\u0307 σ" {
		t.Errorf("lower = %q", got)
	}
	if got := utf16Len("aé€😀"); got != 5 {
		t.Errorf("utf16Len = %d, want 5", got)
	}
	// 0.03125 is an exact tie: toFixed(4) rounds it up, strconv would give 0.0312.
	for in, want := range map[float64]float64{0.03125: 0.0313, 0.09375: 0.0938, 1.00005: 1.0001, 0.5: 0.5, 0: 0} {
		if got := round4(in); got != want {
			t.Errorf("round4(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestSplitNeverCutsACharacterInHalf(t *testing.T) {
	for _, pad := range []string{"", "x"} {
		text := pad + strings.Repeat("😀", 1000)
		var joined strings.Builder
		for _, c := range Split(text, 301, 0) {
			if strings.ContainsRune(c.Text, '\ufffd') {
				t.Fatalf("broken character in %q", c.Text)
			}
			joined.WriteString(c.Text)
		}
		if joined.String() != text {
			t.Fatal("the chunks do not add up to the text")
		}
	}
}
