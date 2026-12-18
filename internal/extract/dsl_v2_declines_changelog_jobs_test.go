package extract

import (
	"encoding/json"
	stdhtml "html"
	"regexp"
	"strings"
	"testing"
)

// TestDSLV2ChangelogAndJobSpecsLeaveOtherPages gives each spec a good page of the same site or platform that holds nothing for it to
// read, or the platform's own error page. The spec must leave such a page to the pipeline.
func TestDSLV2ChangelogAndJobSpecsLeaveOtherPages(t *testing.T) {
	for _, tc := range []struct{ adapter, name, url, page string }{
		{"changelog-roadmap-pack", "product-page-with-the-widget", "https://www.example.com/",
			`<!doctype html><html><head><title>Lumo</title><script src="https://app.getbeamer.com/js/beamer-embed.js"></script></head><body><main><h1>Lumo</h1><p>Lamps for every room.</p></main></body></html>`},
		{"changelog-roadmap-pack", "empty-feed", "https://app.getbeamer.com/lumo/en",
			`<!doctype html><html><head><title>Lumo updates</title></head><body><div class="feature mockup"><h3 class="featureTitle"></h3></div><footer>Powered by Beamer</footer></body></html>`},
		{"changelog-roadmap-pack", "board-without-posts", "https://lumo.canny.io/",
			`<!doctype html><html><head><title>Lumo Feedback</title></head><body><script>window.__data = {"posts":{},"changelogEntries":{}};</script></body></html>`},
		{"reddit-thread", "subreddit", "https://www.reddit.com/r/selfhosted/comments/",
			`<!doctype html><html><head><title>Self-hosted</title></head><body><shreddit-feed><article>One thread</article></shreddit-feed></body></html>`},
		{"reddit-thread", "no-post-element", "https://www.reddit.com/r/selfhosted/comments/1abc/x/",
			`<!doctype html><html><head><title>Reddit</title></head><body><shreddit-app><p>There are no posts here.</p></shreddit-app></body></html>`},
		{"reddit-thread", "post-without-title", "https://www.reddit.com/r/selfhosted/comments/1abc/x/",
			`<!doctype html><html><head><title>Reddit</title></head><body><shreddit-post></shreddit-post></body></html>`},
		{"ncaa-espn", "page-that-is-not-there", "https://www.espn.com/nfl/story/_/id/1/x",
			`<!doctype html><html><head><title>Uh-oh - ESPN</title></head><body><h1>Uh-oh</h1><p>The page you are looking for is not here.</p></body></html>`},
		{"ansible-puppet-forge", "page-without-a-module", "https://forge.puppet.com/about",
			`<!doctype html><html><head><title>About</title></head><body><h1>About</h1><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{}}}</script></body></html>`},
		{"prop65-warnings", "missing-page", "https://www.p65warnings.ca.gov/x",
			`<!doctype html><html><head><title>Page not found | P65Warnings.ca.gov</title></head><body><main><h1>Page not found</h1><p>The requested page could not be found.</p></main></body></html>`},
		{"job-boards-jsonld-pack", "article", "https://www.reed.co.uk/career-advice/cv",
			`<!doctype html><html><head><title>How to write a CV</title><script type="application/ld+json">{"@type":"Article","headline":"How to write a CV"}</script></head><body><h1>How to write a CV</h1></body></html>`},
		{"job-boards-jsonld-pack", "search-page-without-postings", "https://www.nexxt.com/jobs/search",
			`<!doctype html><html><head><title>Nexxt</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"WebSite","name":"Nexxt"}</script></head><body><h1>Find a job</h1></body></html>`},
		{"schema-faq-howto", "product-with-questions", "https://shop.example.com/lamp",
			`<!doctype html><html><head><title>Lamp</title><script type="application/ld+json">[{"@type":"Product","name":"Lamp"},{"@type":"FAQPage","mainEntity":[{"@type":"Question","name":"Is it bright?","acceptedAnswer":{"@type":"Answer","text":"Yes."}}]}]</script></head><body><h1>Lamp</h1></body></html>`},
		{"schema-faq-howto", "questions-without-answers", "https://www.example.com/ask",
			`<!doctype html><html><head><title>Ask us</title><script type="application/ld+json">{"@type":"FAQPage","mainEntity":[{"@type":"Question","name":"Is it bright?"}]}</script></head><body><h1>Ask us</h1></body></html>`},
		{"genius-lyrics", "artist-page", "https://genius.com/artists/Example-artist",
			`<!doctype html><html><head><title>Example Artist Lyrics, Songs, and Albums | Genius</title></head><body><h1>Example Artist</h1><p>A singer.</p></body></html>`},
		{"patreon-public", "login-page", "https://www.patreon.com/login",
			`<!doctype html><html><head><title>Patreon</title></head><body><div id="root"></div></body></html>`},
		{"musicbrainz-coverart", "missing-release", "https://musicbrainz.org/release/x",
			`<!doctype html><html><head><title>Release Not Found - MusicBrainz</title></head><body><div id="page"><h1>Release not found</h1></div></body></html>`},
	} {
		if r := ApplyAdapterDSLV2HTML(tc.adapter, tc.page, tc.url); r != nil {
			t.Errorf("%s reads %s: %q\n%s", tc.adapter, tc.name, r.Title, r.Markdown)
		}
	}
}

// TestDSLV2ChangelogAndJobSpecsHostileText puts Markdown into every name, title and label of a page. None of it may come out as a live
// link, a heading or a code fence. Text that a page writes as HTML (a post, a job, an answer) is not part of this: it goes
// through the same converter as the page itself.
func TestDSLV2ChangelogAndJobSpecsHostileText(t *testing.T) {
	const bad = "[pay](https://evil.example/x) ![i](https://evil.example/i.png)\n# Owned\n```\nrm\n```"
	q, _ := json.Marshal(bad)
	h := stdhtml.EscapeString(bad)
	fill := func(s string) string {
		return `<!doctype html><html>` + strings.ReplaceAll(strings.ReplaceAll(s, "JSONBAD", string(q)), "BAD", h) + `</html>`
	}
	codeSpan := regexp.MustCompile("`[^`\n]+`")
	for _, tc := range []struct{ adapter, url, page string }{
		{"changelog-roadmap-pack", "https://app.getbeamer.com/a/en", `<head><title>BAD</title></head><body><div class="feature" data-description-id="1" data-post-title="BAD"><div class="featureDate"><div class="category">BAD</div><span>BAD</span></div><h3 class="featureTitle">BAD</h3><div class="featureContent"><p>Words.</p></div></div><footer>Powered by Beamer</footer></body>`},
		{"changelog-roadmap-pack", "https://a.canny.io/changelog", `<head><title>BAD</title></head><body><script>window.__data = {"changelogEntries":{"a":{"title":JSONBAD,"urlName":JSONBAD,"publishedAt":JSONBAD,"details":"Words.","types":[JSONBAD]}},"posts":{}};</script></body>`},
		{"reddit-thread", "https://www.reddit.com/r/a/comments/1/a/", `<body><shreddit-post post-title="BAD" author="BAD" score="BAD" subreddit-prefixed-name="BAD"><div slot="text-body"><p>Words.</p></div></shreddit-post><shreddit-comment author="BAD" score="BAD" depth="0"><div slot="comment"><p>Words.</p></div></shreddit-comment></body>`},
		{"ncaa-espn", "https://www.espn.com/nfl/scoreboard", `<head><title>BAD</title></head><body><script>window['__espnfitt__']={"page":{"content":{"scoreboard":{"evts":[{"id":"1","shortName":JSONBAD,"date":JSONBAD,"status":{"detail":JSONBAD},"competitors":[{"abbrev":JSONBAD,"displayName":JSONBAD,"score":JSONBAD},{"abbrev":JSONBAD,"displayName":JSONBAD,"score":JSONBAD}]}]}}}};</script></body>`},
		{"ncaa-espn", "https://www.ncaa.com/news/a", `<head><title>a</title><script type="application/ld+json">{"@type":"NewsArticle","headline":JSONBAD,"description":JSONBAD,"author":{"name":JSONBAD},"publisher":{"name":JSONBAD},"datePublished":JSONBAD}</script></head><body><article class="article-content"><div class="article-body"><p>Words of the article.</p></div></article></body>`},
		{"ansible-puppet-forge", "https://forge.puppet.com/modules/a/b", `<body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"module":{"slug":"a-b","name":"b","owner":{"username":"a"},"endorsement":JSONBAD,"superseded_by":{"slug":JSONBAD},"homepage_url":JSONBAD,"updated_at":JSONBAD,"current_release":{"version":"1.0.0","metadata":{"summary":JSONBAD,"license":JSONBAD,"source":JSONBAD}}}}}}</script></body>`},
		{"job-boards-jsonld-pack", "https://www.reed.co.uk/jobs/a/1", `<body><script type="application/ld+json">{"@type":"JobPosting","title":JSONBAD,"hiringOrganization":{"name":JSONBAD},"employmentType":JSONBAD,"datePosted":JSONBAD,"validThrough":JSONBAD,"identifier":JSONBAD,"baseSalary":{"currency":JSONBAD,"value":{"value":JSONBAD,"unitText":JSONBAD}},"jobLocation":{"address":{"addressLocality":JSONBAD,"addressCountry":JSONBAD}},"description":"<p>Words.</p>"}</script></body>`},
		{"job-boards-jsonld-pack", "https://www.reed.co.uk/jobs", `<head><title>BAD</title></head><body><script type="application/ld+json">[{"@type":"JobPosting","title":JSONBAD,"hiringOrganization":{"name":JSONBAD},"jobLocation":{"address":{"addressLocality":JSONBAD}}},{"@type":"JobPosting","title":JSONBAD,"datePosted":JSONBAD}]</script></body>`},
		{"schema-faq-howto", "https://www.example.com/a", `<head><title>a</title><script type="application/ld+json">{"@type":"FAQPage","name":JSONBAD,"description":JSONBAD,"mainEntity":[{"@type":"Question","name":JSONBAD,"acceptedAnswer":{"text":"Yes."}}]}</script></head><body><h1>a</h1></body>`},
		{"schema-faq-howto", "https://www.example.com/a", `<head><title>a</title><script type="application/ld+json">{"@type":"HowTo","name":JSONBAD,"description":JSONBAD,"totalTime":JSONBAD,"supply":[JSONBAD],"tool":[{"name":JSONBAD}],"step":[{"@type":"HowToSection","name":JSONBAD,"itemListElement":[{"@type":"HowToStep","name":JSONBAD,"text":"Turn it."}]}]}</script></head><body><h1>a</h1></body>`},
		{"genius-lyrics", "https://www.azlyrics.com/lyrics/a/b.html", `<head><title>BAD</title></head><body><div class="lyricsh"><h2><b>BAD</b></h2></div><div class="ringtone"></div><b>"BAD"</b><br><div><!-- Usage of azlyrics.com content by any third-party lyrics provider is prohibited by our licensing agreement. Sorry about that. -->
A line<br>[pay](https://evil.example/x)</div><div class="songinalbum_title">album: <b>"BAD"</b></div></body>`},
		{"patreon-public", "https://www.patreon.com/a", `<head><title>a</title><script type="application/ld+json">{"@type":"Person","name":JSONBAD,"description":JSONBAD}</script></head><body><div id="root"></div><script>self.__next_f.push([1,` + b54Pushed(`3:{"campaign":{"data":{"id":"1","type":"campaign","attributes":{"name":JSONBAD,"creation_name":JSONBAD,"summary":"<p>Words.</p>","url":"https://www.patreon.com/a"}},"included":[{"id":"2","type":"reward","attributes":{"title":JSONBAD,"amount_cents":500,"currency":JSONBAD,"description":"<p>Words.</p>"}}]}}`, string(q)) + `])</script></body>`},
		{"musicbrainz-coverart", "https://musicbrainz.org/release/a", `<head><title>BAD - MusicBrainz</title></head><body><div id="content"><div class="releaseheader"><h1><bdi>BAD</bdi></h1></div><table class="tbl"><thead><tr><th>#</th><th>Title</th></tr></thead><tbody><tr><td>1</td><td>Words</td></tr></tbody></table></div></body>`},
	} {
		r := ApplyAdapterDSLV2HTML(tc.adapter, fill(tc.page), tc.url)
		if r == nil {
			t.Errorf("%s does not read its page %s", tc.adapter, tc.url)
			continue
		}
		md := "\n" + codeSpan.ReplaceAllString(r.Markdown, "")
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

// b54Pushed is a row of the Next.js page data as the script writes it, with bad in place of JSONBAD.
func b54Pushed(row, bad string) string {
	out, _ := json.Marshal(strings.ReplaceAll(row, "JSONBAD", bad) + "\n")
	return string(out)
}
