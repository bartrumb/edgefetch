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
	want := []string{"pricing", "c1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("QueryTerms = %v, want %v", got, want)
	}
	// All-stopword fallback preserves terms rather than returning empty.
	if fb := QueryTerms("what is this"); strings.Join(fb, ",") != "what,is,this" {
		t.Errorf("all-stopword fallback = %v, want [what is this]", fb)
	}
	// camelCase and snake_case identifiers expand to match hyphenated/spaced prose.
	camel := QueryTerms("IfNoneMatch HTMLParser rate_limit")
	for _, expected := range []string{"ifnonematch", "if", "none", "match", "htmlparser", "html", "parser", "rate_limit", "rate", "limit"} {
		found := false
		for _, tok := range camel {
			if tok == expected {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected %q in QueryTerms(%q), got %v", expected, "IfNoneMatch HTMLParser rate_limit", camel)
		}
	}
}

func TestTitle(t *testing.T) {
	long := strings.Repeat("A", 299)
	for title, want := range map[string]string{
		"Guide":                    "Guide",
		long + "B":                 long + "B",
		long + "\U0001F6B2TAIL":    long,
		long[1:] + " &lt; 5":       long[1:],
		long[1:] + "\u00e9\u00e9x": long[1:] + "\u00e9\u00e9",
	} {
		if got := Title(title); got != want {
			t.Errorf("%q: %q", title, got)
		}
	}
}

func TestSplitKeepsBoldMetricLeadInWithFollowingCard(t *testing.T) {
	md := strings.Join([]string{
		"## Platform",
		"",
		"Edge nodes run extraction close to the caller with bounded latency and strict resource limits across every region deployed worldwide.",
		"",
		"**200 ms**",
		"",
		"Global edge latency description covering median round-trip extraction time for cached and uncached HTML documents across active regions.",
		"",
		"**99.9%**",
		"",
		"Uptime guarantee description detailing automatic failover, health checks, and worker draining during scheduled rolling deployments.",
	}, "\n")
	chunks := Split(md, 175, 40)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d: %+v", len(chunks), chunks)
	}
	if strings.HasSuffix(chunks[0].Text, "**200 ms**") || strings.HasSuffix(chunks[0].Text, "**99.9%**") {
		t.Fatalf("chunk 0 stranded a trailing metric lead-in: %q", chunks[0].Text)
	}
	foundLatency := false
	foundUptime := false
	for _, c := range chunks {
		if strings.Contains(c.Text, "Global edge latency description") {
			foundLatency = true
			if !strings.Contains(c.Text, "**200 ms**") {
				t.Errorf("chunk with latency description lost its **200 ms** lead-in: %q", c.Text)
			}
			if !strings.HasPrefix(strings.TrimSpace(c.Text), "**200 ms**") {
				t.Errorf("expected latency chunk to start with **200 ms**, got: %q", c.Text)
			}
		}
		if strings.Contains(c.Text, "Uptime guarantee description") {
			foundUptime = true
			if !strings.Contains(c.Text, "**99.9%**") {
				t.Errorf("chunk with uptime description lost its **99.9%%** lead-in: %q", c.Text)
			}
		}
	}
	if !foundLatency || !foundUptime {
		t.Fatalf("lost card content: foundLatency=%v foundUptime=%v chunks=%+v", foundLatency, foundUptime, chunks)
	}
}
