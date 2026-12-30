package passages

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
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

func TestRankMultiTermPolitenessDiversification(t *testing.T) {
	// Real sections from edgefetch-site concepts/politeness.mdx.
	politenessMD := strings.Join([]string{
		"# robots.txt and politeness",
		"",
		"EdgeFetch fetches a page because a person or their agent asked for it. It does not crawl the web on its own, and it does not collect training data.",
		"",
		"## Who can skip robots.txt",
		"",
		"Someone who calls a tool or the API cannot turn the `robots.txt` check off. The owner of a hub or node can list hosts they run or have permission to crawl. For those hosts, a request with `respectRobots: false` skips `robots.txt`. The optional browser extension does not read `robots.txt` at all. For any other host, `respectRobots: false` gets `400 robots_required`.",
		"",
		"## robots.txt",
		"",
		"Matching follows RFC 9309: the longest rule wins, and a tie goes to `Allow`. The user agent token is `EdgeFetch`. The check runs before the first request, on every redirect, for each API address an adapter uses, and for each page a browser opens. Answer for `/robots.txt` is cached up to 24 hours.",
		"",
		"## Speed",
		"",
		"- Each node waits at least 1 second between requests to one host, plus up to 0.4 seconds at random. The owner can make this longer, not shorter. A longer `Crawl-delay` wins, up to 30 seconds.",
		"- On the Cloudflare hub, at most 5 calls to one host run at once across all nodes, and they start at least 1 second apart.",
		"- After a `429`, a node respects `Retry-After` up to 5 minutes.",
		"",
		"## CAPTCHAs, bot checks and payment",
		"",
		"When a page turns out to be a CAPTCHA or a bot challenge, EdgeFetch stops and reports it. It does not solve it, and it does not retry from another address, in a browser or through an outside service. A `402 Payment Required` is reported with its price and terms.",
		"",
		"## Wikipedia",
		"",
		"Wikimedia's `robots.txt` allows articles and disallows the search page and most API paths, so EdgeFetch reads articles only. To find one, use search.",
	}, "\n")

	chunks := Split(politenessMD, DefaultChunkChars, DefaultChunkOverlap)
	got := Rank(chunks, "robots.txt Crawl-delay CAPTCHA", 3)
	if len(got) != 3 {
		t.Fatalf("expected 3 ranked chunks, got %d", len(got))
	}
	var hasRobots, hasCrawlDelay, hasCaptcha bool
	for i, c := range got {
		if i > 0 && got[i-1].Score < c.Score {
			t.Errorf("scores must be non-increasing: %+v", got)
		}
		if strings.Contains(c.Text, "robots.txt") {
			hasRobots = true
		}
		if strings.Contains(c.Text, "Crawl-delay") {
			hasCrawlDelay = true
		}
		if strings.Contains(c.Text, "CAPTCHA") {
			hasCaptcha = true
		}
	}
	if !hasRobots || !hasCrawlDelay || !hasCaptcha {
		t.Fatalf("top 3 for 'robots.txt Crawl-delay CAPTCHA' must cover all 3 concepts (robots=%v crawlDelay=%v captcha=%v); got headings: [%q, %q, %q]",
			hasRobots, hasCrawlDelay, hasCaptcha, got[0].Heading, got[1].Heading, got[2].Heading)
	}

	// Stored collection ranking on the same real sections must also include Crawl-delay and CAPTCHA in top 3.
	stored := make([]StoredPassage, len(chunks))
	for i, c := range chunks {
		stored[i] = StoredPassage{Title: "robots.txt and politeness", Heading: c.Heading, Text: c.Text, Ordinal: c.Ordinal, Rank: -1.0}
	}
	terms := SearchTerms("robots.txt Crawl-delay CAPTCHA")
	hits := RankStored(stored, terms)
	if len(hits) < 3 {
		t.Fatalf("expected >=3 stored hits, got %d", len(hits))
	}
	for i := 1; i < len(hits); i++ {
		if hits[i-1].Score < hits[i].Score {
			t.Errorf("stored hit scores must be non-increasing: hits[%d]=%.2f < hits[%d]=%.2f (%+v)", i-1, hits[i-1].Score, i, hits[i].Score, hits)
		}
	}
	var sRobots, sCrawlDelay, sCaptcha bool
	for _, h := range hits[:3] {
		txt := stored[h.Index].Text
		if strings.Contains(txt, "robots.txt") {
			sRobots = true
		}
		if strings.Contains(txt, "Crawl-delay") {
			sCrawlDelay = true
		}
		if strings.Contains(txt, "CAPTCHA") {
			sCaptcha = true
		}
	}
	if !sRobots || !sCrawlDelay || !sCaptcha {
		t.Fatalf("top 3 stored hits must cover all 3 concepts (robots=%v crawlDelay=%v captcha=%v); got headings: [%q, %q, %q]",
			sRobots, sCrawlDelay, sCaptcha, stored[hits[0].Index].Heading, stored[hits[1].Index].Heading, stored[hits[2].Index].Heading)
	}
}

func TestStemTokenAndHighTermCountNovelty(t *testing.T) {
	for in, want := range map[string]string{
		"caches":   "cache",
		"matches":  "match",
		"searches": "search",
		"captchas": "captcha",
		"adapters": "adapter",
		"policies": "policy",
		"status":   "status",
		"access":   "access",
	} {
		if got := stemToken(in); got != want {
			t.Errorf("stemToken(%q) = %q, want %q", in, got, want)
		}
	}

	// Exported RankStored with >16 terms must not overflow a 16-bit mask and must keep monotonic scores.
	terms := []string{
		"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel",
		"india", "juliet", "kilo", "lima", "mike", "november", "oscar", "papa",
		"quebec", "romeo", "sierra", "tango",
	}
	found := []StoredPassage{
		{Title: "Doc", Heading: "Alpha", Text: "alpha alpha alpha alpha bravo", Ordinal: 0, Rank: -1},
		{Title: "Doc", Heading: "Alpha 2", Text: "alpha alpha alpha bravo", Ordinal: 1, Rank: -1},
		{Title: "Doc", Heading: "Sierra", Text: "sierra unique concept past bit sixteen", Ordinal: 2, Rank: -1},
	}
	hits := RankStored(found, terms)
	if len(hits) != 3 {
		t.Fatalf("expected 3 hits, got %d", len(hits))
	}
	if hits[0].Index != 0 || hits[1].Index != 2 {
		t.Fatalf("expected term #19 (index 18 'sierra') novelty to promote passage 2 to slot 1, got %+v", hits)
	}
	for i := 1; i < len(hits); i++ {
		if hits[i-1].Score < hits[i].Score {
			t.Fatalf("scores not monotonic for >16 terms: %+v", hits)
		}
	}
}

func TestRerankDocumentAndRegisteredExtractScorer(t *testing.T) {
	doc := strings.Join([]string{
		"# Intro",
		strings.Repeat("General overview prose without relevant keywords. ", 8),
		"",
		"## Rear Axle Spec",
		"Tighten the rear axle torque to 120 Nm using a calibrated wrench.",
		"",
		"## Legal Notice",
		"All rights reserved. Cookie preferences and privacy policy | terms apply everywhere.",
	}, "\n")
	got := extract.RerankPassages(doc, "rear axle torque", 240)
	if !strings.Contains(got, "120 Nm") {
		t.Fatalf("expected registered passage scorer to select torque section, got %q", got)
	}
	if len(got) > 240 {
		t.Fatalf("expected output <= 240 bytes, got %d", len(got))
	}
}
