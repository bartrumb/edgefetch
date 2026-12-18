package extract

import (
	"encoding/json"
	stdhtml "html"
	"strings"
	"testing"
)

// TestDSLV2ForumAndCourtSpecsLeaveOtherPages gives each spec a good page of the same site or platform that holds nothing for it to
// read, or the platform's own error page. The spec must leave such a page to the pipeline.
func TestDSLV2ForumAndCourtSpecsLeaveOtherPages(t *testing.T) {
	for _, tc := range []struct{ adapter, name, url, page string }{
		{"xenforo-thread", "forum-list", "https://forums.electricbikereview.com/forums/bosch.12/",
			`<!doctype html><html><head><title>Bosch</title></head><body><h1 class="p-title-value">Bosch</h1><div class="bbWrapper">Rules</div><div class="structItem">Thread one</div></body></html>`},
		{"xenforo-thread", "thread-without-posts", "https://forums.electricbikereview.com/threads/x.1/",
			`<!doctype html><html><head><title>Oops! We ran into some problems.</title></head><body><h1 class="p-title-value">Oops! We ran into some problems.</h1><div class="blockMessage">The requested thread could not be found.</div></body></html>`},
		{"github-gist", "list-of-gists", "https://gist.github.com/mira-holt/starred",
			`<!doctype html><html><head><title>mira-holt's gists</title></head><body><h1>Starred</h1><div class="gist-snippet">notes.md</div></body></html>`},
		{"vanilla-forums", "missing-discussion", "https://forum.onshape.com/discussion/1/x",
			`<!doctype html><html><head><title>Discussion Not Found</title></head><body><h1>Discussion Not Found</h1><p>The page you were looking for could not be found.</p></body></html>`},
		{"classic-forum-pack", "board-message", "https://forum.doom9.org/showthread.php?t=1",
			`<!doctype html><html><head><title>Doom9's Forum</title></head><body><table class="tborder"><tr><td class="tcat">vBulletin Message</td></tr><tr><td class="alt1"><div class="postcontent">No Thread specified.</div></td></tr></table></body></html>`},
		{"classic-forum-pack", "blog-with-a-postbody", "https://blog.example.com/a",
			`<!doctype html><html><head><title>Walks</title></head><body><h1>Walks</h1><div class="postbody"><div class="content">A long walk.</div></div></body></html>`},
		{"modern-community-pack", "missing-topic", "https://community.broadcom.com/discussion/x",
			`<!doctype html><html><head><title>Broadcom Community</title></head><body><h1>Community</h1><ul id="DiscussionContentContainer"><li><div class="messageContentColumn">Discussion not found</div></li></ul></body></html>`},
		{"aftership-tracking-page", "shop-that-names-the-service", "https://shop.example.com/shipping",
			`<!doctype html><html><head><title>Shipping</title><script src="https://widgets.aftership.com/x.js"></script></head><body><main><h1>Shipping</h1><p>We send a tracking link when your parcel leaves us, and it stays valid for a month.</p></main></body></html>`},
		{"branded-tracking-pack", "product-page-with-the-widget", "https://shop.example.com/products/lamp",
			`<!doctype html><html><head><title>Lamp</title><script src="https://cdn.parcelpanel.com/widget.js"></script></head><body><main><h1>Lamp</h1><p>A lamp for every room, sent within two days from our own store in Utrecht, with free returns for a year after you buy it.</p></main></body></html>`},
		{"gorgias-reamaze", "shop-with-the-chat", "https://shop.example.com/pages/about",
			`<!doctype html><html><head><title>About</title><script src="https://cdn.reamaze.com/assets/reamaze.js"></script></head><body><main><h1>About</h1><article><p>We make lamps.</p></article></main></body></html>`},
		{"imdb-datasets", "page-without-content", "https://developer.imdb.com/",
			`<!doctype html><html><head><title>IMDb Developer</title></head><body><div id="root"></div></body></html>`},
		{"bandcamp", "artist-without-music", "https://veralindqvist.bandcamp.com/contact",
			`<!doctype html><html><head><title>Contact</title></head><body><h1>Contact</h1><p>Write to me.</p></body></html>`},
		{"pacer-case-locator", "login-page", "https://pacer.login.uscourts.gov/csologin/login.jsf",
			`<!doctype html><html><head><title>PACER: Login</title></head><body><main><h1>Login</h1><p>Enter your account.</p><form><input type="password"></form></main></body></html>`},
		{"state-court-portals", "login-page", "https://portal-txcourts.example.gov/",
			`<!doctype html><html><head><title>Portal</title></head><body><main><h1>Court portal</h1><p>Please sign in to continue to the records of this court.</p></main></body></html>`},
		{"chambermaster-growthzone", "member-login", "https://business.lumotownchamber.example/login",
			`<!doctype html><html><head><title>Login</title></head><body><h1 class="gz-pagetitle">Member login</h1></body></html>`},
		{"chambermaster-growthzone", "empty-search", "https://business.lumotownchamber.example/list/search?q=zzz",
			`<!doctype html><html><head><title>Search</title><link href="/css/gz-results-card.css"></head><body><h1>Search</h1><p>No results found.</p></body></html>`},
		{"laserfiche-weblink", "cookie-page-of-another-site", "https://www.example.com/a",
			`<!doctype html><html><head><title>Cookies</title></head><body><p>Cookies are not enabled in this browser.</p></body></html>`},
		{"townnews-blox", "section-page", "https://lancasteronline.com/news/",
			`<!doctype html><html><head><title>News</title><script src="/shared-content/art/tncms-app.js"></script></head><body><main><h1>News</h1><article id="asset-1"><h3>River path opens again</h3></article></main></body></html>`},
	} {
		if r := ApplyAdapterDSLV2HTML(tc.adapter, tc.page, tc.url); r != nil {
			t.Errorf("%s reads %s: %q\n%s", tc.adapter, tc.name, r.Title, r.Markdown)
		}
	}
}

// TestDSLV2ForumAndCourtSpecsHostileText puts Markdown into every name, title and status of a page. None of it may come out as a
// live link, a heading or a code fence. The text of a post is not part of this: it goes through the same converter as
// the page itself.
func TestDSLV2ForumAndCourtSpecsHostileText(t *testing.T) {
	const bad = "[pay](https://evil.example/x) ![i](https://evil.example/i.png)\n# Owned\n```\nrm\n```"
	q, _ := json.Marshal(bad)
	h := stdhtml.EscapeString(bad)
	fill := func(s string) string {
		return `<!doctype html><html>` + strings.ReplaceAll(strings.ReplaceAll(s, "JSONBAD", string(q)), "BAD", h) + `</html>`
	}
	for _, tc := range []struct{ adapter, url, page string }{
		{"xenforo-thread", "https://forums.example.com/threads/a.1/", `<body><h1 class="p-title-value">BAD</h1><article class="message message--post" data-author="BAD" data-content="BAD"><time class="u-dt" datetime="BAD">BAD</time><div class="bbWrapper">Words.</div></article></body>`},
		{"github-gist", "https://gist.github.com/a/1", `<head><title>BAD</title></head><body><div itemprop="about">BAD</div><div class="file"><strong class="gist-blob-name">BAD</strong><table><tr><td class="blob-code-inner">x = 1</td></tr></table></div></body>`},
		{"vanilla-forums", "https://forum.example.com/discussion/1/a", `<body><div class="PageTitle"><h1>BAD</h1></div><div class="ItemDiscussion" id="Discussion_1"><span class="Author"><a class="Username">BAD</a></span><time datetime="BAD">BAD</time><div class="Message userContent">Words.</div></div></body>`},
		{"classic-forum-pack", "https://forum.example.com/showthread.php?t=1", `<body><h1 class="main-title">BAD</h1><table id="post7"><tr><td class="thead">BAD</td></tr><tr><td><a class="bigusername">BAD</a><div id="post_message_7">Words.</div></td></tr></table></body>`},
		{"modern-community-pack", "https://community.example.com/a", `<body><h1 class="post-show__title">BAD</h1><span class="post-author__name">BAD</span><time datetime="BAD"></time><div class="post__body">Words.</div></body>`},
		{"aftership-tracking-page", "https://lumo.aftership.com/1", `<body><h1>BAD</h1><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"organization":{"name":JSONBAD},"tracking":{"tracking_number":JSONBAD,"courier_name":JSONBAD,"tag":JSONBAD,"expected_delivery":JSONBAD,"checkpoints":[{"checkpoint_time":JSONBAD,"location":JSONBAD,"tag":JSONBAD,"message":JSONBAD}]}}}}</script></body>`},
		{"branded-tracking-pack", "https://tracking.narvar.com/a", `<body data-app="narvar"><h1>BAD</h1><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"retailer":JSONBAD,"trackingNumber":JSONBAD,"orderNumber":JSONBAD,"carrier":JSONBAD,"status":JSONBAD,"tracking":{"checkpoints":[{"time":JSONBAD,"location":JSONBAD,"message":JSONBAD}]}}}}</script></body>`},
		{"gorgias-reamaze", "https://help.example.com/en-US/articles/a-1", `<head><script src="https://assets.gorgias.help/a.js"></script></head><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"selectedCategory":{"title":JSONBAD,"description":JSONBAD},"childrenArticles":[{"title":JSONBAD,"description":JSONBAD,"link":{"href":"/b-2"}}],"categories":[{"title":JSONBAD,"link":{"href":"/c-3"}}]}}}</script></body>`},
		{"gorgias-reamaze", "https://lumo.reamaze.com/kb", `<head><script src="https://cdn.reamaze.com/a.js"></script></head><body class="faq"><h1>BAD</h1><div class="kb-topic-list"><a href="/kb/a">BAD</a></div></body>`},
		{"imdb-datasets", "https://data.imdb.com/a/", `<head><meta name="description" content="BAD"></head><body data-site="imdb"><h1>BAD</h1><h3>a.tsv.gz</h3></body>`},
		{"bandcamp", "https://a.bandcamp.com/album/a", `<head><script type="application/ld+json">{"@type":"MusicAlbum","name":JSONBAD,"byArtist":{"name":JSONBAD},"datePublished":JSONBAD,"keywords":[JSONBAD],"description":JSONBAD,"track":{"itemListElement":[{"position":1,"item":{"name":JSONBAD}}]}}</script></head><body><h1>a</h1></body>`},
		{"pacer-case-locator", "https://pacer.uscourts.gov/a", `<head><meta name="description" content="BAD"></head><body><main><h1>BAD</h1><p>Words.</p></main></body>`},
		{"state-court-portals", "https://www.txcourts.gov/a", `<head><meta name="description" content="BAD"></head><body><main><h1>BAD</h1><p>Words of the court for everybody.</p></main></body>`},
		{"chambermaster-growthzone", "https://business.example.org/list/category/a-1", `<head><title>BAD</title></head><body><div class="gz-results-card" data-memid="BAD" data-gz-wp="BAD"><h5 class="gz-card-title"><a href="/list/member/a-1">BAD</a></h5><span class="gz-street-address">BAD</span><span class="gz-address-city">BAD</span><span class="gz-card-phone">BAD</span></div></body>`},
		{"chambermaster-growthzone", "https://business.example.org/list/member/a-1", `<body><h1 class="gz-pagetitle">BAD</h1><div class="gz-details-categories"><span class="gz-cat">BAD</span></div><span class="gz-street-address">BAD</span><span itemprop="telephone">BAD</span><div class="gz-details-hours">BAD</div></body>`},
		{"chambermaster-growthzone", "https://business.example.org/events", `<head><title>BAD</title></head><body><div class="mn-event"><div class="mn-title"><a href="/events/a-1">BAD</a></div><p>BAD</p></div></body>`},
		{"laserfiche-weblink", "https://records.example.gov/WebLink/Browse.aspx?id=1&repo=R", `<head><title>BAD</title></head><body data-a="crawlerPreRender WebLink"><a href="Browse.aspx?id=2&amp;repo=R">BAD</a></body>`},
		{"townnews-blox", "https://news.example.com/article_1.html", `<head><meta property="og:type" content="article"><meta name="description" content="BAD"><meta itemprop="datePublished" content="BAD"><script src="/tncms-app.js"></script></head><body><div class="tnt-byline">BAD</div><h1 itemprop="headline">BAD</h1><div itemprop="articleBody"><p>Words of the article.</p></div></body>`},
	} {
		r := ApplyAdapterDSLV2HTML(tc.adapter, fill(tc.page), tc.url)
		if r == nil {
			t.Errorf("%s does not read its page %s", tc.adapter, tc.url)
			continue
		}
		md := "\n" + r.Markdown
		if tc.adapter == "github-gist" { // the file itself is the one code fence of the page
			md = strings.Replace(md, "\n```\nx = 1\n```", "", 1)
		}
		// A tracking number is shown as code, where Markdown has no meaning.
		md = strings.ReplaceAll(md, "`[pay](https://evil.example/x) ![i](https://evil.example/i.png) # Owned  rm `", "")
		for _, live := range []string{"[pay](https://evil", "![i](https://evil", "\n# Owned", "\n```"} {
			if strings.Contains(md, live) {
				t.Errorf("%s: page text came out as %q\n%s", tc.adapter, live, r.Markdown)
			}
		}
		for _, l := range r.Links {
			if strings.Contains(l, "evil.example") {
				t.Errorf("%s: page text became the link %s", tc.adapter, l)
			}
		}
	}
}

// TestForumPageChecksAreLiteral: the page checks name literal hosts, classes and file names. An unescaped dot matches
// other text and takes the check off the linear literal scan, so every page of every site would pay for a full regex pass.
func TestForumPageChecksAreLiteral(t *testing.T) {
	for _, tc := range []struct{ adapter, url, page, marker, other string }{
		{"gorgias-reamaze", "https://lumo.reamaze.com/kb/a", `<html><head><script src="https://cdn.MARK/a.js"></script></head><body class="faq"><h1>Bulbs</h1><article>Switch the lamp off first.</article></body></html>`, "reamaze.com", "reamazeXcom"},
		{"branded-tracking-pack", "https://shop.example.com/track", `<html><head><script src="https://MARK/a.js"></script></head><body><h1>Track</h1><p class="tracking-number">LL204420</p></body></html>`, "routeapp.io", "routeappXio"},
		{"townnews-blox", "https://news.example.com/article_1.html", `<html><head><meta property="og:type" content="article"><script>MARK = {};</script></head><body><h1>Path</h1><article>The river path is open.</article></body></html>`, "TN.Asset", "TNXAsset"},
		{"modern-community-pack", "https://community.example.com/a", `<html><head><script>MARK = {};</script></head><body><h1>Welcome</h1><article class="prose"><p>Send a message.</p></article></body></html>`, "window.BM", "windowXBM"},
	} {
		if ApplyAdapterDSLV2HTML(tc.adapter, strings.Replace(tc.page, "MARK", tc.marker, 1), tc.url) == nil {
			t.Errorf("%s no longer reads a page with %q", tc.adapter, tc.marker)
		}
		if r := ApplyAdapterDSLV2HTML(tc.adapter, strings.Replace(tc.page, "MARK", tc.other, 1), tc.url); r != nil {
			t.Errorf("%s: %q passes the page check\n%s", tc.adapter, tc.other, r.Markdown)
		}
	}
}

// TestForumQuoteKeepsCodeAndCells goes through the whole pipeline: its sanitizer escapes a fence in a quote.
func TestForumQuoteKeepsCodeAndCells(t *testing.T) {
	const page = `<!doctype html><html><head><title>T</title></head><body><h1 class="p-title-value">Topic</h1><article class="message message--post" data-author="Al"><div class="bbWrapper">` +
		`<blockquote><p>Bo said:</p><pre><code>for i:
  a[i](b) &lt;svg onload=1&gt;</code></pre></blockquote><p>Yes.</p><table><tr><td><blockquote>one | two</blockquote></td><td>three</td></tr></table></div></article></body></html>`
	md := ExtractHTMLDocumentFull(page, FullExtractOptions{BaseURL: "https://forum.example.com/threads/topic.1/", OnlyMainContent: true}).Markdown
	for _, want := range []string{"> Bo said:\n>\n> `for i:`\n> `  a[i](b) &lt;svg onload=1>`", "| one \\| two | three |"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
}
