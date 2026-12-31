package extract

import (
	"strings"
	"testing"
)

func TestDropLeadingPageChrome(t *testing.T) {
	const page = "https://example.com/docs/guide/install"
	tests := []struct{ name, in, want string }{
		{"logo", "[![](https://example.com/logo.gif)](https://example.com/index.html)\n\nJuly 2023\n\nText.", "July 2023\n\nText."},
		{"breadcrumb list", "- [Docs](https://example.com/docs/)\n\n- [Install](https://example.com/docs/guide/install)\n\n# Install\n\nText.", "# Install\n\nText."},
		{"version links", "[Docs](/docs) → [v3](/v3)\n\nSupported versions:\n\n[Current](/a)\n/\n[18](/18)\n/\n[17](/17)\n/\n[16](/16)\n\n# SELECT\n\nText.", "# SELECT\n\nText."},
		{"one parent link", "[Guide](https://example.com/docs/guide)\n\n# Install\n\nText.", "# Install\n\nText."},
		{"one other link stays", "[Jane Doe](https://example.com/people/jane)\n\n# Install\n\nText.", ""},
		{"byline stays", "By [Jane Doe](/jane) and [Al](/al), 16 December 2026, 5 minute read\n\n# Install\n\nText.", ""},
		{"summary stays", "A short summary with [one](/docs) and [two](/b).\n\n# Install", ""},
		{"section above stays", "## News\n\n[One](/1) [Two](/2)\n\n# Install", ""},
		{"picture stays", "![A harbour](https://example.com/h.jpg)\n\n[One](/1) [Two](/2)\n\n# Install", ""},
		{"links without heading stay", "- [One](https://example.com/1)\n- [Two](https://example.com/2)\n\nText.", ""},
		{"hash in code is no heading", "[One](/1) [Two](/2)\n\n```sh\n# comment\n```\n\nText.", ""},
		{"version menu, no level-1 heading", "[Docs](/docs)\n\nOther versions:\n\n[3](/v3/guide/install)\n/\n[2](/v2/guide/install)\n/\n[1](/v1/guide/install)\n\n## Install\n\nText.", "## Install\n\nText."},
		{"link list before a section stays", "- [One](/1)\n- [Two](/2)\n- [Three](/3)\n\n## More\n\nText.", ""},
		{"only a logo", "[Home](https://example.com/)", ""},
		{"home link in a sentence stays", "Go [home](https://example.com/) now.\n\nText.", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.in
			}
			if got := dropLeadingPageChrome(tc.in, page); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestPageTitleIsNotTheSiteName(t *testing.T) {
	body := strings.Repeat("<p>This paragraph is long enough to count as the main text of the post.</p>", 6)
	raw := `<html><body><header><h1><a href="/">Jane's Blog</a></h1></header><article><header><h1>Useful settings</h1></header><main>` + body + `</main></article></body></html>`
	md := ExtractHTMLDocumentFull(raw, FullExtractOptions{BaseURL: "https://example.com/2026/settings/", OnlyMainContent: true}).Markdown
	if !strings.HasPrefix(md, "# Useful settings\n") {
		t.Fatalf("title should be the post's: %.80q", md)
	}
	only := `<html><body><header><h1><a href="/">Jane's Blog</a></h1></header><main>` + body + `</main></body></html>`
	md = ExtractHTMLDocumentFull(only, FullExtractOptions{BaseURL: "https://example.com/", OnlyMainContent: true}).Markdown
	if !strings.HasPrefix(md, "# Jane's Blog\n") {
		t.Fatalf("a page with one heading keeps it: %.80q", md)
	}
}

func TestHackerNewsListHasNoMenu(t *testing.T) {
	raw := `<html><body><table id="hnmain"><tr><td><table><tr><td><a href="https://news.ycombinator.com"><img src="y18.svg"></a></td><td><span class="pagetop"><b class="hnname"><a href="news">Hacker News</a></b><a href="newest">new</a></span></td></tr></table></td></tr>
<tr id="bigbox"><td><table><tr><td><span class="rank">1.</span></td><td><a href="https://example.com/a">A story about compilers</a></td></tr></table></td></tr>
<tr><td><span class="yclinks"><a href="newsguidelines.html">Guidelines</a></span></td></tr></table></body></html>`
	md := ExtractHTMLDocumentFull(raw, FullExtractOptions{BaseURL: "https://news.ycombinator.com/", OnlyMainContent: true}).Markdown
	if !strings.Contains(md, "A story about compilers") || strings.Contains(md, "newest") || strings.Contains(md, "Guidelines") {
		t.Fatalf("got %q", md)
	}
}

func TestOriginMarkdownKeepsFrontMatterTitle(t *testing.T) {
	title, desc, body := OriginMarkdown("---\ntitle: Quick Start\ndescription: First steps\n---\n\nWelcome.\n\n```sh\n# comment\n```\n")
	if title != "Quick Start" || desc != "First steps" || !strings.HasPrefix(body, "# Quick Start\n\nWelcome.") {
		t.Fatalf("got %q %q %q", title, desc, body)
	}
	if _, _, body = OriginMarkdown("---\ntitle: Quick Start\n---\n# Start here\n\nWelcome."); strings.Contains(body, "Quick Start") {
		t.Fatalf("a text with its own heading keeps it: %q", body)
	}
	if title, _, body = OriginMarkdown("# Plain\n\nText."); title != "" || body != "# Plain\n\nText." {
		t.Fatalf("got %q %q", title, body)
	}
}

func TestDocContentContainerAndVersionPagerStrip(t *testing.T) {
	pgHTML := `<!doctype html><html><head><title>PostgreSQL: Documentation: 19: SELECT</title></head><body>
		<div id="pgContentWrap">
			<div id="docHeader">
				<p>November 19, 2026: <a href="/about/news/pg19/">PostgreSQL 19 Released!</a></p>
				<div>Supported Versions: <a href="/docs/19/sql-select.html">19</a> / <a href="/docs/18/sql-select.html">18</a> / <a href="/docs/17/sql-select.html">17</a> / <a href="/docs/16/sql-select.html">16</a></div>
			</div>
			<div id="docContent">
				<h2>SELECT</h2>
				<p>SELECT, TABLE, WITH — retrieve rows from a table or view.</p>
				<h2>Synopsis</h2>
				<pre><code>SELECT * FROM table_name;</code></pre>
			</div>
			<div id="docComments"><p>Submit correction</p></div>
		</div>
	</body></html>`
	doc := ExtractHTMLDocumentFull(pgHTML, FullExtractOptions{
		BaseURL:         "https://www.postgresql.org/docs/current/sql-select.html",
		OnlyMainContent: true,
	})
	if !strings.Contains(doc.Markdown, "## SELECT") || !strings.Contains(doc.Markdown, "retrieve rows from a table or view") {
		t.Fatalf("expected docContent preserved:\n%s", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "Supported Versions") || strings.Contains(doc.Markdown, "Submit correction") {
		t.Fatalf("expected docHeader version bar and docComments excluded:\n%s", doc.Markdown)
	}

	leadWithPager := "[Docs](/docs)\n\nSupported Versions:\n[18](/docs/18/sql-select.html) / [17](/docs/17/sql-select.html) / [16](/docs/16/sql-select.html)\n\n| SELECT | | |\n| --- | --- | --- |\n| [Prev](/prev) | [Up](/up) | [Next](/next) |\n\n---\n\n## SELECT\n\nBody text."
	stripped := dropLeadingPageChrome(leadWithPager, "https://www.postgresql.org/docs/current/sql-select.html")
	if stripped != "## SELECT\n\nBody text." {
		t.Fatalf("expected version menu with DocBook pager stripped, got %q", stripped)
	}
}
