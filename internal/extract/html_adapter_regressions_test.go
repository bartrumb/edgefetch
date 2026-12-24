package extract

import (
	"os"
	"strings"
	"testing"
	"time"
)

// Regression: help.salesforce.com renders the Knowledge article inside <c-hc-knowledge-article>'s open shadow root
// while its TechArticle JSON-LD only carries a truncated `description` ending in "...". The adapter must emit the
// full Description/Resolution body from the rendered DOM rather than the 39-word JSON-LD teaser.
func TestSalesforceKnowledgeRenderedArticleBodyBeatsTruncatedJSONLD(t *testing.T) {
	raw, err := os.ReadFile("testdata/salesforce_knowledge_rendered.html")
	if err != nil {
		t.Fatal(err)
	}
	const pageURL = "https://help.salesforce.com/s/articleView?language=en_US&id=000391748&type=1"
	res, ok := ApplyDeclarativeHTMLExtractor(string(raw), pageURL, "", nil)
	if !ok || res == nil {
		t.Fatalf("salesforce-knowledge did not fire")
	}
	if res.ExtractorID != "salesforce-knowledge" {
		t.Fatalf("extractorId = %q, want salesforce-knowledge", res.ExtractorID)
	}
	if res.Title != "Salesforce Knowledge Setting 'Suggest Related Articles on Cases' Not Returning Expected Results" {
		t.Fatalf("title = %q", res.Title)
	}
	md := res.Markdown
	for _, want := range []string{
		"## Description",
		"## Resolution",
		"two-step algorithm that performs multiple searches",
		"Step 1: Algorithm",
		"Direct Article Search",
		"Workaround: Making Fields Searchable",
		"## Additional Resources",
		"Improve the Article Search Experience",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "Case Fields Used to Find Su...") {
		t.Fatalf("markdown fell back to truncated JSON-LD description:\n%s", md)
	}
	if strings.Contains(md, "Did this article solve your issue") {
		t.Fatalf("feedback widget leaked into article body:\n%s", md)
	}
	if wc := len(strings.Fields(md)); wc < 250 {
		t.Fatalf("article body too thin: %d words", wc)
	}
}

// Without the rendered component the adapter keeps its JSON-LD description fallback (unchanged behaviour).
func TestSalesforceKnowledgeJSONLDOnlyFallbackUnchanged(t *testing.T) {
	raw, err := os.ReadFile("testdata/salesforce_knowledge_rendered.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	start := strings.Index(s, "<div class=\"siteforceContentArea\">")
	end := strings.Index(s, "<footer>")
	if start < 0 || end < start {
		t.Fatal("fixture layout changed")
	}
	shell := s[:start] + s[end:]
	res, ok := ApplyDeclarativeHTMLExtractor(shell, "https://help.salesforce.com/s/articleView?language=en_US&id=000391748&type=1", "", nil)
	if !ok || res == nil || res.ExtractorID != "salesforce-knowledge" {
		t.Fatalf("expected JSON-LD fallback, got ok=%v res=%+v", ok, res)
	}
	if !strings.Contains(res.Markdown, "Case Fields Used to Find Su...") {
		t.Fatalf("expected truncated JSON-LD description fallback:\n%s", res.Markdown)
	}
}

func TestLooksLikeStyleOrClassTokensHydrateGo(t *testing.T) {
	for _, s := range []string{
		// Next.js App Router inline error-page style (captured from demo.spreecommerce.org RSC payload).
		`body{color:#000;background:#fff;margin:0}.next-error-h1{border-right:1px solid rgba(0,0,0,.3)}@media (prefers-color-scheme:dark){body{color:#fff;background:#000}.next-error-h1{border-right:1px solid rgba(255,255,255,.3)}}`,
		// Tailwind className leaf (same capture).
		`group/button inline-flex shrink-0 items-center justify-center rounded-md border border-transparent bg-clip-padding text-sm font-medium whitespace-nowrap cursor-pointer transition-colors outline-none select-none focus-visible:border-black focus-visible:[outline:1px_solid_black] disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-destructive`,
		// Serialized JSON-LD carried as a `dangerouslySetInnerHTML.__html` string leaf.
		`{"@context":"https://schema.org","@type":"Product","name":"Espresso Barista Kit","description":"Everything for better shots in one box."}`,
	} {
		if !looksLikeStyleOrClassTokensHydrate(s) {
			t.Fatalf("expected style/class/json leaf to be rejected: %q", s)
		}
	}
	for _, s := range []string{
		`A production-ready, open-source storefront built with Next.js, React, and the Spree TypeScript SDK. Self-host it. Own your stack.`,
		`Everything for better shots in one box: a 58mm calibrated tamper, a rubber-lined knock box and a 600ml stainless milk jug with a sharp pouring spout.`,
		`the quick brown fox jumps over the lazy dog while the low-key well-known e-mail co-op runs a self-hosted server in the back room`,
		`Use the CSS rule a{color:red} to color links; it is a simple example of a selector with one declaration.`,
	} {
		if looksLikeStyleOrClassTokensHydrate(s) {
			t.Fatalf("prose wrongly rejected as style/class tokens: %q", s)
		}
	}
}

// A story page's answer is its own NewsArticle JSON-LD. The universal schema.org pass ranked the embedded player's VideoObject above the
// NewsArticle, so both story URLs came back as a ~30-word caption of an unrelated video.
func TestUniversalSchemaOrgPrefersPageNewsArticleOverEmbeddedVideo(t *testing.T) {
	cases := []struct {
		fixture, pageURL, wantTitle, wantText, videoText string
	}{
		{
			fixture:   "espn_story_jsonld.html",
			pageURL:   "https://www.espn.com/mlb/story/_/id/50328768/free-agency-tracker-offseason-trades-moves-2026-2027",
			wantTitle: "MLB free agency tracker: 2026-27 offseason trades, moves - ESPN",
			wantText:  "major MLB hot stove signings and trades",
			videoText: "Freddy Peralta",
		},
		{
			fixture:   "ncaa_article_jsonld.html",
			pageURL:   "https://www.ncaa.com/news/football/article/2026-11-25/4-games-storylines-rivalry-week-could-impact-college-football-playoff-bracket",
			wantTitle: "4 games, storylines from rivalry week that could impact the College Football Playoff bracket",
			wantText:  "Leftover turkey, paid time off and rivalry matchups",
			videoText: "fourth College Football Playoff rankings",
		},
	}
	for _, tc := range cases {
		raw, err := os.ReadFile("testdata/" + tc.fixture)
		if err != nil {
			t.Fatal(err)
		}
		res := ExtractUniversalSchemaOrg(string(raw), tc.pageURL, nil)
		if res == nil {
			t.Fatalf("%s: no schema.org result", tc.fixture)
		}
		if res.SchemaType != "NewsArticle" || res.Title != tc.wantTitle {
			t.Fatalf("%s: got type=%q title=%q, want NewsArticle %q", tc.fixture, res.SchemaType, res.Title, tc.wantTitle)
		}
		if !strings.HasPrefix(res.Markdown, "# "+tc.wantTitle) || !strings.Contains(res.Markdown, tc.wantText) {
			t.Fatalf("%s: markdown missing headline/description:\n%s", tc.fixture, res.Markdown)
		}
		if strings.Contains(res.Markdown, tc.videoText) {
			t.Fatalf("%s: embedded VideoObject caption leaked:\n%s", tc.fixture, res.Markdown)
		}
	}
}

// A watch page whose VideoObject `url` is the page itself keeps the video as the primary entity.
func TestUniversalSchemaOrgKeepsVideoObjectOnItsOwnWatchPage(t *testing.T) {
	const watchURL = "https://www.ncaa.com/video/football/2026-11-24/breaking-down-fourth-college-football-playoff-rankings-2026-27-season"
	page := `<!doctype html><html><head>` +
		`<script type="application/ld+json">{"@context":"http://schema.org","@type":"VideoObject","name":"Breaking down the fourth College Football Playoff rankings of the 2026-27 season","url":"` + watchURL + `","uploadDate":"2026-11-24T21:33:26-05:00","description":"NCAA reporters break down the fourth College Football Playoff rankings."}</script>` +
		`<script type="application/ld+json">{"@context":"http://schema.org","@type":"NewsArticle","headline":"Related: rivalry week storylines","url":"https://www.ncaa.com/news/football/article/2026-11-25/other"}</script>` +
		`</head><body></body></html>`
	res := ExtractUniversalSchemaOrg(page, watchURL, nil)
	if res == nil || res.SchemaType != "VideoObject" {
		t.Fatalf("expected VideoObject on its own watch page, got %+v", res)
	}
}

// Regression: tq-ebike markdown opened with the TYPO3 navbar (logo, dealer portal, language switch,
// mega menu) because the page has no <main>/<article> and the body selector fell through to <body>.
func TestTQEbikeBodyStartsAtProductContentNotNavigation(t *testing.T) {
	raw, err := os.ReadFile("testdata/tq_hpr50.html")
	if err != nil {
		t.Fatal(err)
	}
	res, ok := ApplyDeclarativeHTMLExtractor(string(raw), "https://www.tq-ebike.com/en/e-bike-system/hpr50/", "", nil)
	if !ok || res == nil || res.ExtractorID != "tq-ebike" {
		t.Fatalf("tq-ebike did not fire: ok=%v res=%+v", ok, res)
	}
	md := res.Markdown
	for _, banned := range []string{"Dealer portal", "TQ-Group", "](https://www.tq-ebike.com/de/e-bike-system/hpr50/)", "Software updates"} {
		if strings.Contains(md, banned) {
			t.Fatalf("navigation chrome %q leaked into body:\n%s", banned, md)
		}
	}
	head := md
	if len(head) > 1200 {
		head = head[:1200]
	}
	if !strings.Contains(head, "LIKE CYCLING, JUST BETTER") {
		t.Fatalf("product content does not lead the markdown:\n%s", head)
	}
	for _, want := range []string{"Harmonic Pin-Ring", "50 Nm", "360 Wh"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing spec %q:\n%s", want, md)
		}
	}
}

func TestDetailsDisclosureStatePreservedInMarkdown(t *testing.T) {
	raw := `<!doctype html><html><head><title>Credentials</title></head><body><main>
		<h1>Profile</h1>
		<p>Current role summary.</p>
		<details>
			<summary>Legacy Certifications (2010-2013)</summary>
			<ul><li>MCITP Enterprise Administrator</li><li>MCTS Windows Server</li></ul>
		</details>
		<details open>
			<summary>Current Architecture</summary>
			<p>Comparison check:</p>
			<pre><code>if a &lt; b { return true }</code></pre>
		</details>
		<details open>
			<summary>Outer Group</summary>
			<p>Before inner.</p>
			<details>
				<summary>Inner Secret</summary>
				<p>Hidden detail.</p>
			</details>
			<p>After inner.</p>
		</details>
		<details>
			<p>Outer summary-less intro.</p>
			<details>
				<summary>Child Only</summary>
				<p>Child body.</p>
			</details>
		</details>
		<p>Footer note.</p>
	</main></body></html>`
	doc := ExtractHTMLDocumentFull(raw, FullExtractOptions{
		BaseURL:         "https://docs.example.com/profile/",
		OnlyMainContent: true,
		IncludeImages:   true,
	})
	md := SanitizeScrapedMarkdown(doc.Markdown)
	for _, want := range []string{
		"> [Collapsed section: **Legacy Certifications (2010-2013)**]",
		"MCITP Enterprise Administrator",
		"> [/Collapsed section]",
		"> [Expanded section: **Current Architecture**]",
		"if a < b { return true }",
		"> [/Expanded section]",
		"> [Expanded section: **Outer Group**]",
		"> [Collapsed section: **Inner Secret**]",
		"> [Collapsed section]",
		"> [Collapsed section: **Child Only**]",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected %q in markdown, got:\n%s", want, md)
		}
	}
	// Verify nested markers appear in exact outer -> inner -> /inner -> after -> /outer order.
	idxOuter := strings.Index(md, "> [Expanded section: **Outer Group**]")
	idxBefore := strings.Index(md, "Before inner.")
	idxInner := strings.Index(md, "> [Collapsed section: **Inner Secret**]")
	idxHidden := strings.Index(md, "Hidden detail.")
	idxCloseInner := strings.Index(md[idxHidden:], "> [/Collapsed section]")
	idxAfter := strings.Index(md, "After inner.")
	idxCloseOuter := strings.Index(md[idxAfter:], "> [/Expanded section]")
	if !(idxOuter >= 0 && idxOuter < idxBefore && idxBefore < idxInner && idxInner < idxHidden && idxCloseInner > 0 && idxHidden+idxCloseInner < idxAfter && idxCloseOuter > 0) {
		t.Fatalf("nested <details> markers crossed or misordered:\n%s", md)
	}
	if strings.Contains(md, "Collapsed section: **Child Only**\n\nOuter summary-less") {
		t.Fatalf("outer summary-less <details> stole child <summary>:\n%s", md)
	}

	// Non-ASCII byte-length-changing characters (U+212A Kelvin sign 3->1 bytes, U+0130 Turkish I 2->3 bytes)
	// and unquoted apostrophes in attributes must never panic or corrupt UTF-8.
	uniRaw := "<!doctype html><html><head><title>Unicode</title></head><body><main>" +
		"<p>\u212a\u212a\u212a\u212a\u212a\u212a</p><details><summary>Kelvin</summary><p>Safe body.</p></details>" +
		"<p>\u0130\u0130\u0130</p><details open title=don't><summary>Turkish I</summary><p>Second body.</p></details>" +
		"</main></body></html>"
	uniDoc := ExtractHTMLDocumentFull(uniRaw, FullExtractOptions{
		BaseURL:         "https://docs.example.com/unicode/",
		OnlyMainContent: true,
	})
	uniMD := SanitizeScrapedMarkdown(uniDoc.Markdown)
	for _, want := range []string{
		"> [Collapsed section: **Kelvin**]",
		"Safe body.",
		"> [/Collapsed section]",
		"> [Expanded section: **Turkish I**]",
		"Second body.",
		"> [/Expanded section]",
	} {
		if !strings.Contains(uniMD, want) {
			t.Fatalf("unicode/apostrophe <details> missing %q:\n%s", want, uniMD)
		}
	}

	// Unclosed <details> tags must scan in linear time (no O(N^2) rescanning) and HTML comments
	// containing <details> must not hijack outer <details>...</details> pairing.
	commentHTML := `<details><summary>Outer</summary><!-- <details> --><p>Body inside outer.</p></details>`
	commentMD := ExtractHTMLDocumentFull(commentHTML, FullExtractOptions{BaseURL: "https://docs.example.com/details", OnlyMainContent: false}).Markdown
	for _, want := range []string{"> [Collapsed section: **Outer**]", "Body inside outer.", "> [/Collapsed section]"} {
		if !strings.Contains(commentMD, want) {
			t.Fatalf("commented <details> broke outer pairing, missing %q:\n%s", want, commentMD)
		}
	}
	start := time.Now()
	_ = writeDetails(strings.Repeat("<details ", 40_000))
	_ = writeDetails("<p>intro</p>" + strings.Repeat("<details ", 40_000))
	_ = writeDetails(strings.Repeat(`<details title="unclosed`, 40_000) + "<p>tail</p>")
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("writeDetails exhibited non-linear scan on unclosed <details>: elapsed=%v (want <= 500ms)", elapsed)
	}
}

func TestEmbeddedMediaJSONLDScopedAwayFromPageMetadata(t *testing.T) {
	raw := `<!doctype html><html><head><title>Talks &amp; Demos</title>
		<script type="application/ld+json">{
			"@context": "https://schema.org",
			"@type": "VideoObject",
			"name": "Embedded Conference Recording",
			"url": "https://www.youtube.com/watch?v=demo123",
			"datePublished": "2023-06-25",
			"dateModified": "2023-06-26",
			"author": {"@type": "Person", "name": "Guest Speaker"},
			"publisher": {"@type": "Organization", "name": "External Conference Venue"}
		}</script>
		<script type="application/ld+json">{
			"@context": "https://schema.org",
			"@type": "ImageObject",
			"contentUrl": "https://cdn.example.org/banner.png",
			"datePublished": "2022-01-10",
			"publisher": {"@type": "Organization", "name": "Stock Photo Agency"}
		}</script>
		<script type="application/ld+json">{
			"@context": "https://schema.org",
			"@graph": [
				{
					"@type": "VideoObject",
					"@id": "https://docs.example.com/talks/#video-1",
					"url": "https://www.youtube.com/watch?v=graphvid",
					"name": "Graph Embedded Talk",
					"datePublished": "2021-05-01",
					"publisher": {"@type": "Organization", "name": "Video Host"}
				},
				{
					"@type": "ImageObject",
					"@id": "https://docs.example.com/talks/#primaryimage",
					"contentUrl": "https://cdn.example.org/hero.png",
					"datePublished": "2020-01-01",
					"author": {"@type": "Person", "name": "Stock Photographer"}
				}
			]
		}</script>
	</head><body><main>
		<h1>Talks &amp; Demos</h1>
		<p>This page lists recent architecture talks and engineering recordings published across several venues.</p>
	</main></body></html>`
	const pageURL = "https://docs.example.com/talks/"
	doc := ExtractHTMLDocumentFull(raw, FullExtractOptions{BaseURL: pageURL, OnlyMainContent: true})
	if doc.PublishedTime != "" {
		t.Fatalf("embedded media JSON-LD leaked publishedTime=%q", doc.PublishedTime)
	}
	if doc.ModifiedTime != "" {
		t.Fatalf("embedded media JSON-LD leaked modifiedTime=%q", doc.ModifiedTime)
	}
	if doc.SiteName != "" {
		t.Fatalf("embedded media JSON-LD leaked siteName=%q", doc.SiteName)
	}
	if doc.Author != "" {
		t.Fatalf("embedded media JSON-LD leaked author=%q", doc.Author)
	}
	if res := ExtractUniversalSchemaOrg(raw, pageURL, nil); res != nil && res.SchemaType == "VideoObject" {
		t.Fatalf("embedded VideoObject must not become primary schema.org entity on non-watch page: %+v", res)
	}

	// An embedded VideoObject appearing BEFORE a domain entity (Recipe) in @graph must NOT let a teaser
	// BlogPosting/Article override the Recipe.
	recipeRaw := `<!doctype html><html><head><title>Cacio e Pepe</title>
		<script type="application/ld+json">{
			"@context": "https://schema.org",
			"@graph": [
				{
					"@type": "VideoObject",
					"@id": "https://kitchen.example.com/pasta#video",
					"name": "Quick Clip",
					"contentUrl": "https://cdn.example.com/clip.mp4"
				},
				{
					"@type": "Recipe",
					"name": "Cacio e Pepe",
					"description": "Classic Roman pasta with Pecorino Romano and black pepper.",
					"recipeIngredient": ["400g tonnarelli", "200g Pecorino Romano", "2 tsp black pepper"],
					"recipeInstructions": [{"@type": "HowToStep", "text": "Toast pepper and toss pasta with cheese emulsion."}]
				},
				{
					"@type": "BlogPosting",
					"headline": "Cacio e Pepe",
					"description": "Quick intro."
				}
			]
		}</script>
	</head><body><main><h1>Cacio e Pepe</h1></main></body></html>`
	recipeRes := ExtractUniversalSchemaOrg(recipeRaw, "https://kitchen.example.com/pasta", nil)
	if recipeRes == nil || recipeRes.SchemaType != "Recipe" {
		t.Fatalf("embedded VideoObject before Recipe let teaser Article override Recipe: got %+v", recipeRes)
	}
}

func TestSelectRenderingAdjacentLabelsAndCodeSpanPreservation(t *testing.T) {
	raw := `<!doctype html><html><head><title>Directory</title></head><body><main>
		<h1>Adapters</h1>
		<p>Category: <select id="cat"><option value="">All categories</option><option value="commerce-social">commerce-social</option><option value="finance">finance</option></select></p>
		<p>Active: <select id="active"><option value="">All categories</option><option value="commerce-social" selected>commerce-social</option><option value="finance">finance</option></select></p>
		<div class="diagram"><strong>Local server</strong><span>one person on one machine</span></div>
		<div class="dl"><a href="https://example.com/dl">Linux</a><span>tar.gz</span></div>
		<pre><code><span class="tok">fmt</span><span class="tok">.Println</span>(<span class="tok">"ok"</span>)</code></pre>
	</main></body></html>`
	doc := ExtractHTMLDocumentFull(raw, FullExtractOptions{
		BaseURL:         "https://docs.example.com/adapters/",
		OnlyMainContent: true,
	})
	md := doc.Markdown
	if strings.Contains(md, "All categoriescommerce-social") {
		t.Fatalf("unselected <option> elements glued together:\n%s", md)
	}
	if !strings.Contains(md, "Category: All categories") {
		t.Fatalf("default <select> should show first option, got:\n%s", md)
	}
	if !strings.Contains(md, "Active: commerce-social") {
		t.Fatalf("selected <option> should be rendered, got:\n%s", md)
	}
	if !strings.Contains(md, "**Local server** one person on one machine") {
		t.Fatalf("adjacent <strong><span> did not separate:\n%s", md)
	}
	if !strings.Contains(md, "[Linux](https://example.com/dl) tar.gz") {
		t.Fatalf("adjacent </a><span> did not separate:\n%s", md)
	}
	if !strings.Contains(md, `fmt.Println("ok")`) {
		t.Fatalf("syntax-highlighted <pre><code><span> tokens were corrupted:\n%s", md)
	}
}

func TestSliceMarkdownFillsBudgetInsteadOfEarlyParagraphCut(t *testing.T) {
	p1 := strings.Repeat("alpha ", 54) // ~324 chars (64.8% of 500)
	p2 := strings.Repeat("beta ", 50)  // ~250 chars
	full := strings.TrimSpace(p1) + "\n\n" + strings.TrimSpace(p2)
	page, next := SliceMarkdown(full, 0, 500)
	if next == nil {
		t.Fatalf("expected truncated slice with nextOffset")
	}
	if len(page) < 425 || len(page) > 500 {
		t.Fatalf("expected tiered SliceMarkdown to fill close to 500-char budget (425..500), got %d chars: %q", len(page), page)
	}
}
