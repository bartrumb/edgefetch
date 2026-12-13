package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"maps"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// b47Seed is a good page. Text between § marks is a slot: the tests replace it with every stress value.
type b47Seed struct {
	ld, head, body, url string
}

type b47Mode struct {
	mode, adapterDir string
	seeds            []b47Seed
}

func (s b47Seed) page(ld string) string {
	script := ""
	if ld != "" {
		script = `<script type="application/ld+json">` + ld + `</script>`
	}
	return `<!doctype html><html lang="en"><head>` + s.head + script + `</head><body>` + s.body + `</body></html>`
}

func b47Unmark(page string) string { return strings.ReplaceAll(page, "§", "") }

// b47Texts are slot values. In the head they are escaped, because they stand inside attributes; in the body they are markup.
var b47Texts = []string{
	"", "  ", "Plain text", "a | b", "[label](https://example.org/x)", "# not a heading", "- dash", "1. one", "*star* _under_ `tick`", "<b>Bold</b> and <i>italic</i>",
	"Tom &amp; Jerry &lt;3", "line one\nline two\n\n\nline three", `x\[y\]`, strings.Repeat("long words here ", 900), strings.Repeat("é", 290), "http://insecure.example.com/a",
	"https://example.com/a (1).pdf", "/files/my data.csv", "{name}", "{{x}}", "\u200bzero\u200bwidth", "<script>alert(1)</script>", "0", "12", "4.50", "true", "2026-01-02T00:00:00Z",
	"Page not found", "Sign in", "Search", "Home", "Forbidden Planet", "7,000 users", "~ Group",
}

func b47Result(res *DeclarativePostFetchResult) string {
	if res != nil {
		c := *res
		c.Returned = nil // the social formatters always set it to the one record they return
		res = &c
	}
	return b46Result(res)
}

func (m b47Mode) compare(t *testing.T, label, page, pageURL string) bool {
	t.Helper()
	page = b47Unmark(page)
	want := b47Result(b47LegacyRun(m.mode, page, pageURL))
	res := dispatchLegacyHTMLModeToDSLV2(filepath.Base(m.adapterDir), page, pageURL, nil, "")
	if res != nil && m.mode == "discogs_html" {
		for _, rec := range res.Records {
			delete(rec, "artist") // the Go had the artist only in the text
		}
	}
	got := b47Result(res)
	if want != got {
		if len(page) > 3000 {
			page = page[:1500] + " ... " + page[len(page)-1500:]
		}
		t.Errorf("%s %s (%s): output differs\n%s\n--- page\n%s", m.mode, label, pageURL, b46Diff(want, got), page)
	}
	return want != ""
}

// b47Slots calls fn with the page once for every slot and stress value.
func (s b47Seed) sweepSlots(fn func(label, page string)) {
	for _, part := range []string{"head", "body"} {
		src := s.head
		if part == "body" {
			src = s.body
		}
		pieces := strings.Split(src, "§")
		for i := 1; i < len(pieces); i += 2 {
			for _, x := range b47Texts {
				if strings.HasPrefix(pieces[i], "https://") && strings.ContainsAny(x, "<&\n") {
					continue // markup inside a URL: the Go stripped it, the shared link gate encodes or drops it
				}
				p := slices.Clone(pieces)
				if p[i] = x; part == "head" {
					p[i] = stdhtml.EscapeString(x)
				}
				v := s
				if part == "head" {
					v.head = strings.Join(p, "")
				} else {
					v.body = strings.Join(p, "")
				}
				fn(fmt.Sprintf("%s slot %q = %.40q", part, pieces[i], x), v.page(s.ld))
			}
		}
	}
}

func TestDSLV2Batch47Sweep(t *testing.T) {
	for _, m := range b47Modes {
		t.Run(m.mode, func(t *testing.T) {
			for i, s := range m.seeds {
				if !m.compare(t, fmt.Sprintf("seed %d", i), s.page(s.ld), s.url) {
					t.Errorf("seed %d must produce a card", i)
				}
				s.sweepSlots(func(label, page string) { m.compare(t, fmt.Sprintf("seed %d %s", i, label), page, s.url) })
				if s.ld == "" {
					continue
				}
				ld, ok := decodeJSONWithNumbers([]byte(s.ld))
				if !ok {
					t.Fatalf("seed %d is not JSON", i)
				}
				n := 0
				b46SweepLD(ld, func() {
					if n++; n%extractRaceSlowdown != 0 {
						return
					}
					raw, err := json.Marshal(ld)
					if err != nil {
						t.Fatal(err)
					}
					m.compare(t, fmt.Sprintf("seed %d JSON-LD sweep %d", i, n), s.page(string(raw)), s.url)
				})
			}
		})
	}
}

// TestDSLV2Batch47Parity compares the specs with the frozen Go on the fixtures and on pages whose slots and JSON-LD are
// varied at random.
func TestDSLV2Batch47Parity(t *testing.T) {
	trials := 4000 / extractRaceSlowdown
	for _, m := range b47Modes {
		t.Run(m.mode, func(t *testing.T) {
			rng := rand.New(rand.NewSource(4700))
			cards := 0
			for i := range trials {
				s := m.seeds[i%len(m.seeds)]
				vary := func(src string, escape bool) string {
					p := strings.Split(src, "§")
					for j := 1; j < len(p); j += 2 {
						if rng.Intn(5) == 0 && !strings.HasPrefix(p[j], "https://") {
							if p[j] = b47Texts[rng.Intn(len(b47Texts))]; escape {
								p[j] = stdhtml.EscapeString(p[j])
							}
						}
					}
					return strings.Join(p, "")
				}
				s.head, s.body = vary(s.head, true), vary(s.body, false)
				if s.ld != "" {
					ld, _ := decodeJSONWithNumbers([]byte(s.ld))
					raw, err := json.Marshal(b46MutateLD(rng, ld, 0))
					if err != nil {
						t.Fatal(err)
					}
					s.ld = string(raw)
				}
				if m.compare(t, fmt.Sprintf("trial %d", i), s.page(s.ld), s.url) {
					cards++
				}
			}
			if cards < trials/4 {
				t.Errorf("only %d of %d pages produced a card; the fuzz is too destructive to prove parity", cards, trials)
			}
		})
	}
}

var b47PageTitles = []string{
	"Page not found", "404 Not Found", "404", "403 Forbidden", "Access Denied", "Service Unavailable", "Under Maintenance", "Error", "Forbidden", "Blocked", "Sign in", "Login", "Log in", "Sign up",
	"User not found", "Profile not found", "Post not found", "Release not found", "Item currently unavailable", "Extension not found", "Content isn't available",
	"404 page is not styled", "Security check basics", "Forbidden Planet", "HTTP 429 handling", "Sign in button does nothing", "Login page broken on mobile", "Error when saving a bug",
}

// b47ShellTexts are sentences and markers of challenge, outage, sign-in and not-found pages.
var b47ShellTexts = []string{
	"cf-browser-verification", "_cf_chl_opt", "Attention Required! | Cloudflare", "errors.edgesuite.net", "You don't have permission to access", "challenge-platform", `<div class="cf-turnstile"></div>`,
	"window.kpsdk", "_Incapsula_Resource", "Making sure you're not a bot!", "Just a moment...", "Checking your browser", "cf-mitigated", "verifying your browser", "/__meb_verify", "/_fs-ch-", "Fastly client challenge",
	"error from cloudfront", "The request could not be satisfied", "The requested URL was rejected", "Your support ID is", "geo.captcha-delivery.com", "Vercel Security Checkpoint", "failed to verify your browser",
	"whitelabel error page", "<error><code>NoSuchKey", "sorry, you have been blocked", "hashcash_config", "/__challenge/challenge.js", "datadome", "px-captcha",
	"scheduled maintenance", "down for maintenance", "temporarily unavailable", "site maintenance", "oops! we can't find the page", "we couldn't find that", "sorry, that something isn't here",
	"sorry, this content isn't available", "log in to threads", `<form id="login_form">`, "you are not authorized to access bug", "invalid bug id", "this item is no longer available", "item not available",
	"the extension could not be found", `<div id="root"></div>`, `<div id="app"></div>`, `<div id="__next"></div>`, "<app-root></app-root>",
}

var b47URLSuffixes = []string{"/404", "/404.html", "/error", "/errors", "/login", "/signin", "/signup", "/register", "/not-found", "/page-not-found", "/403", "/500", "/404-club", "/4045678", "/login-problems", "?error=1"}

// b47ShellDiffs lists every page the spec takes or refuses differently from the Go, as "label | modes". The base page
// is a good card, so "takes" means the marker was only quoted beside real content.
const b47ShellTakes = `
heading: 404 page is not styled | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace
heading: Extension not found | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla
heading: Post not found | bugzilla vscode_marketplace
heading: Profile not found | bugzilla vscode_marketplace
heading: Release not found | bugzilla vscode_marketplace
heading: Security check basics | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace
heading: User not found | bugzilla vscode_marketplace
long page: <div class="cf-turnstile"></div> | farcaster bugzilla vscode_marketplace chrome_web_store
long page: <form id="login_form"> | threads farcaster product_hunt
long page: The request could not be satisfied | bugzilla
long page: The requested URL was rejected | bugzilla
long page: Vercel Security Checkpoint | bugzilla
long page: Your support ID is | bugzilla
long page: challenge-platform | bugzilla vscode_marketplace chrome_web_store
long page: down for maintenance | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
long page: error from cloudfront | bugzilla
long page: failed to verify your browser | bugzilla
long page: geo.captcha-delivery.com | bugzilla
long page: invalid bug id | bugzilla vscode_marketplace chrome_web_store
long page: item not available | bugzilla vscode_marketplace
long page: log in to threads | threads farcaster product_hunt
long page: oops! we can't find the page | igdb podcast_index discogs spotify tmdb setlist_lastfm
long page: scheduled maintenance | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
long page: site maintenance | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt
long page: sorry, that something isn't here | igdb podcast_index discogs spotify tmdb setlist_lastfm
long page: sorry, this content isn't available | threads farcaster product_hunt
long page: temporarily unavailable | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
long page: the extension could not be found | bugzilla vscode_marketplace
long page: this item is no longer available | bugzilla vscode_marketplace
long page: we couldn't find that | igdb podcast_index discogs spotify tmdb setlist_lastfm
long page: you are not authorized to access bug | bugzilla vscode_marketplace chrome_web_store
path: /404-club | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /404.html | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /4045678 | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /signup | threads farcaster product_hunt
path: ?error=1 | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
short page: <div class="cf-turnstile"></div> | bugzilla vscode_marketplace chrome_web_store
short page: challenge-platform | bugzilla vscode_marketplace chrome_web_store
short page: invalid bug id | vscode_marketplace chrome_web_store
short page: item not available | bugzilla
short page: the extension could not be found | bugzilla
short page: this item is no longer available | bugzilla
short page: you are not authorized to access bug | vscode_marketplace chrome_web_store
title: 404 page is not styled | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
title: Blocked | bugzilla
title: Extension not found | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla
title: Post not found | bugzilla vscode_marketplace chrome_web_store
title: Profile not found | bugzilla vscode_marketplace chrome_web_store
title: Release not found | bugzilla vscode_marketplace chrome_web_store
title: Security check basics | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
title: Sign up | bugzilla
title: User not found | bugzilla vscode_marketplace chrome_web_store
`

const b47ShellRefuses = `
heading: Content isn't available | threads farcaster product_hunt
heading: Forbidden | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
heading: Item currently unavailable | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt
heading: Log in | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
heading: Login | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /403 | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /500 | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /errors | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
path: /signin | igdb podcast_index discogs spotify tmdb setlist_lastfm bugzilla vscode_marketplace chrome_web_store
short page: <div class="cf-turnstile"></div> | setlist_lastfm
short page: _Incapsula_Resource | igdb podcast_index discogs spotify tmdb setlist_lastfm threads farcaster product_hunt bugzilla vscode_marketplace chrome_web_store
short page: challenge-platform | setlist_lastfm
short page: site maintenance | bugzilla vscode_marketplace chrome_web_store
title: Item currently unavailable | threads farcaster product_hunt
`

// TestDSLV2Batch47Shells puts refusal markers, titles and paths on a good page and on an empty one.
func TestDSLV2Batch47Shells(t *testing.T) {
	takes, refuses := map[string][]string{}, map[string][]string{}
	for _, m := range b47Modes {
		run := func(label, page, pageURL string) {
			page = b47Unmark(page)
			legacy := b47LegacyRun(m.mode, page, pageURL) != nil
			spec := dispatchLegacyHTMLModeToDSLV2(filepath.Base(m.adapterDir), page, pageURL, nil, "") != nil
			if spec && !legacy {
				takes[label] = append(takes[label], strings.TrimSuffix(m.mode, "_html"))
			} else if legacy && !spec {
				refuses[label] = append(refuses[label], strings.TrimSuffix(m.mode, "_html"))
			}
		}
		good := m.seeds[0]
		for _, text := range b47ShellTexts {
			v := good
			v.body += "<p>" + text + "</p>"
			run("short page: "+text, v.page(v.ld), v.url)
			v.body += strings.Repeat("<p>Filler text for a long page.</p>\n", 1500)
			run("long page: "+text, v.page(v.ld), v.url)
			run("empty page: "+text, "<html><head><title>Some page</title></head><body><p>"+text+"</p></body></html>", v.url)
		}
		for _, mount := range []string{`<div id="root"></div>`, `<div id="__next"></div>`, "<app-root></app-root>"} {
			v := good
			v.body = mount
			run("head and "+mount+" only", v.page(""), v.url)
		}
		for _, title := range b47PageTitles {
			v := good
			v.head = "<title>" + title + "</title>" + v.head
			run("title: "+title, v.page(v.ld), v.url)
			v = good
			v.body = "<h1>" + title + "</h1>" + v.body
			run("heading: "+title, v.page(v.ld), v.url)
		}
		for _, suffix := range b47URLSuffixes {
			run("path: "+suffix, good.page(good.ld), strings.Join(strings.SplitN(good.url, "/", 4)[:3], "/")+suffix)
		}
	}
	list := func(m map[string][]string) string {
		var sb strings.Builder
		for _, k := range slices.Sorted(maps.Keys(m)) {
			fmt.Fprintf(&sb, "\n%s | %s", k, strings.Join(m[k], " "))
		}
		return sb.String() + "\n"
	}
	if got := list(takes); got != b47ShellTakes {
		t.Errorf("pages only the spec takes changed:\n%s", got)
	}
	if got := list(refuses); got != b47ShellRefuses {
		t.Errorf("pages only the spec refuses changed:\n%s", got)
	}
}

// Item IDs and names that look like error paths are still items.
func TestDSLV2Batch47ItemPaths(t *testing.T) {
	seeds := map[string]b47Seed{}
	for _, m := range b47Modes {
		seeds[filepath.Base(m.adapterDir)] = m.seeds[0]
	}
	for _, c := range [][2]string{
		{"tmdb", "https://www.themoviedb.org/movie/500"}, {"tmdb", "https://www.themoviedb.org/tv/404"}, {"discogs", "https://www.discogs.com/release/404"}, {"discogs", "https://www.discogs.com/artist/403"},
		{"podcast-index", "https://podcastindex.org/podcast/500"}, {"igdb", "https://www.igdb.com/games/error"}, {"setlist-lastfm", "https://www.last.fm/music/Error"}, {"product-hunt", "https://www.producthunt.com/posts/login"},
	} {
		s := seeds[c[0]]
		if dispatchLegacyHTMLModeToDSLV2(c[0], b47Unmark(s.page(s.ld)), c[1], nil, "") == nil {
			t.Errorf("%s: %s must produce a card", c[0], c[1])
		}
	}
}

const b47Meta = `<title>§Example title§</title><meta property="og:title" content="§Example og title§"><meta property="og:description" content="§Example og description§"><meta name="description" content="§Example description§">`

var b47Modes = []b47Mode{
	{"igdb_html", "commerce-social/igdb", []b47Seed{
		{`{"@graph":[{"@type":"WebSite","name":"Site"},{"@type":"VideoGame","name":"Hades II","description":"Battle beyond the Underworld."},{"@type":"VideoGame","name":"Other","description":"Second."}]}`, b47Meta, "<h1>§Hades II§</h1>", "https://www.igdb.com/games/hades-ii"},
		{`[{"@type":["Product","VideoGame"],"name":"Two types"}]`, b47Meta, "<h1>§Page heading§</h1>", "https://www.igdb.com/games/two"},
		{"", b47Meta, "<h1>§Page heading§</h1>", "https://www.igdb.com/games/meta-only"},
	}},
	{"podcast_index_html", "commerce-social/podcast-index", []b47Seed{
		{`{"@type":"PodcastSeries","name":"Batman University","description":"A seasonal podcast."}`, b47Meta, "<h1>§Batman University§</h1>", "https://podcastindex.org/podcast/75075"},
		{`{"@type":"https://schema.org/PodcastEpisode","name":"Episode 1","description":"First."}`, b47Meta, "", "https://podcastindex.org/podcast/75075?episode=1"},
	}},
	{"discogs_html", "commerce-social/discogs", []b47Seed{
		{`{"@type":"MusicRelease","name":"Never Gonna Give You Up","byArtist":[{"@type":"MusicGroup","name":"Rick Astley"},"Guest"]}`, b47Meta, "<h1>§Rick Astley – Never Gonna Give You Up§</h1>", "https://www.discogs.com/release/249504"},
		{`{"@type":"MusicAlbum","byArtist":"One Artist"}`, b47Meta, "<h1>§Album§</h1>", "https://www.discogs.com/master/96559"},
	}},
	{"spotify_html", "commerce-social/spotify-web-api", []b47Seed{
		{`{"@type":"MusicRecording","name":"Song","description":"Listen to Song.","datePublished":"1987-11-12","byArtist":{"name":"Artist A"},"author":{"name":"Author B"}}`, b47Meta + `<meta property="og:type" content="§music.song§"><meta name="music:musician" content="§Artist C§"><meta name="music:release_date" content="§1987-11-13§"><meta name="music:duration" content="§214§">`, "", "https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT"},
		{`{"@type":"PodcastSeries","name":"Show","author":"Host"}`, b47Meta, "", "https://open.spotify.com/show/4rOoJ6Egrf8K2IrywzwOMk"},
		{"", b47Meta + `<meta name="music:musician" content="§Artist C§">`, "", "https://open.spotify.com/album/1"},
	}},
	{"tmdb_html", "commerce-social/tmdb", []b47Seed{
		{`{"@type":"Movie","name":"Fight Club","description":"An insomniac.","datePublished":"1999-10-15","genre":["Drama","Thriller"],"aggregateRating":{"ratingValue":8.4}}`, b47Meta, `<section class="header"><div class="title"><h2>§Fight Club§</h2><div class="facts"><span class="release">§10/15/1999 (US)§</span><span class="genres"><a>§Drama§</a>, <a>Thriller</a></span><span class="runtime">§2h 19m§</span></div></div><div class="overview"><p>§A ticking-time-bomb insomniac.§</p></div></section>`, "https://www.themoviedb.org/movie/550-fight-club"},
		{`{"@type":"TVSeries","name":"Breaking Bad","genre":"Drama, Crime"}`, b47Meta, "", "https://www.themoviedb.org/tv/1396-breaking-bad"},
		{"", "", `<section class="header"><div class="title"><h2>§Fight Club§</h2></div><div class="facts"><span class="release">§10/15/1999§</span><span class="genres"><a>§Drama§</a><a>§Thriller§</a></span></div></section>`, "https://www.themoviedb.org/movie/550"},
	}},
	{"setlist_lastfm_html", "commerce-social/setlist-lastfm", []b47Seed{
		{"", b47Meta, `<div class="setlistHeadline">§Nirvana at Reading§</div><div class="dateBlock">§Aug 30 1992§</div><ol><li><div class="songPart">§Breed§</div></li><li><div class="songPart">§Drain You§</div></li></ol>`, "https://www.setlist.fm/setlist/nirvana/1992/reading-1.html"},
		{"", b47Meta, `<h1>§Nirvana Setlist§</h1><ol><li><a class="songLabel">§Breed§</a></li></ol>`, "https://www.setlist.fm/setlist/nirvana/1992/x.html"},
		{"", b47Meta, `<h1 class="header-new-title">§Nirvana§</h1><table><tr><td class="chartlist-name"><a>§Come as You Are§</a></td></tr><tr><td class="chartlist-name"><a>§Lithium§</a></td></tr></table>`, "https://www.last.fm/music/Nirvana"},
	}},
	{"threads_html", "commerce-social/threads-api", []b47Seed{
		{`{"@type":"SocialMediaPosting","articleBody":"Post body","text":"Post text","description":"Post description","datePublished":"2026-01-02","headline":"Headline","author":{"name":"Builder","alternateName":"@builder"}}`, b47Meta + `<meta property="og:url" content="§https://www.threads.net/@builder/post/1§">`, "", "https://www.threads.net/@builder/post/1"},
		{`[{"@type":"ProfilePage","mainEntity":{"name":"Builder","alternateName":"@builder","description":"Bio"}},{"@type":"Person","description":"Second","author":{"name":"Other"}}]`, b47Meta, "", "https://www.threads.net/@builder"},
		{"", b47Meta, "", "https://www.threads.com/@builder"},
	}},
	{"farcaster_html", "commerce-social/farcaster-hub", []b47Seed{
		{"", b47Meta + `<meta name="twitter:title" content="§dwr§"><meta name="twitter:description" content="§Founder§"><meta property="og:url" content="§https://farcaster.xyz/dwr§">`, "<main>§Cast text§</main>", "https://farcaster.xyz/dwr"},
		{"", `<title>§dwr on Farcaster§</title><meta name="twitter:title" content="§dwr§">`, "<main>§Cast text from the page body§</main>", "https://farcaster.xyz/dwr/0x1"},
	}},
	{"product_hunt_html", "commerce-social/product-hunt", []b47Seed{
		{`{"@type":"SoftwareApplication","name":"Claude","description":"An assistant.","datePublished":"2026-06-20","author":{"name":"Maker"},"aggregateRating":{"ratingCount":120,"reviewCount":30}}`, b47Meta, "", "https://www.producthunt.com/posts/claude"},
		{`[{"@type":"Product","name":"First"},{"@type":"WebApplication","name":"Second","description":"Second text","author":{"name":"M2"},"aggregateRating":{"reviewCount":"7"}}]`, b47Meta, "", "https://www.producthunt.com/products/first"},
		{"", `<title>§Claude - Product Hunt§</title><meta property="og:title" content="§Claude | Product Hunt§">`, `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"post":{"name":"Claude","tagline":"A tagline","description":"Text","votesCount":321}}}}</script>`, "https://www.producthunt.com/posts/claude-2"},
	}},
	{"bugzilla_html", "developer/bugzilla", []b47Seed{
		{"", b47Meta + `<meta name="twitter:data1" content="§RESOLVED FIXED§">`, `<h1><span id="short_desc_nonedit_display">§Improve buffer validation§</span></h1><div id="static_bug_status">§RESOLVED FIXED§</div><div id="field_container_product">§Core§</div><div id="field_container_component">§Graphics§</div><pre class="bz_comment_text">§Add bounds checks.§</pre><pre class="bz_comment_text">§Second comment§</pre>`, "https://bugzilla.example.org/show_bug.cgi?id=7"},
		{"", `<title>§7 - Broken page§</title><meta name="twitter:data1" content="§NEW§">`, `<header><h1>Bugzilla</h1></header><h1 id="field-value-short_desc">§Broken page§</h1><span id="field-value-short_desc">§Broken page§</span>`, "https://bugzilla.example.org/show_bug.cgi?id=8"},
	}},
	{"vscode_marketplace_html", "developer/vscode-open-vsx", []b47Seed{
		{"", b47Meta, `<h1>§Prettier§</h1><span class="ux-item-publisher">§Prettier Inc§</span><script class="vss-extension" type="application/json">{"extensionName":"prettier-vscode","publisher":{"publisherName":"esbenp","displayName":"Prettier"},"displayName":"Prettier - Code formatter","shortDescription":"Formatter","versions":[{"version":"12.4.0"}]}</script><div id="overview"><h2>Install</h2><p>§Search for Prettier.§</p></div>`, "https://marketplace.visualstudio.com/items?itemName=esbenp.prettier-vscode"},
		{"", b47Meta, `<h1>§Prettier§</h1><span class="ux-item-publisher">§Prettier Inc§</span><div class="ux-item-details"><p>§Details§</p></div>`, "https://marketplace.visualstudio.com/items?itemName=esbenp.prettier"},
	}},
	{"chrome_web_store_html", "developer/browser-addons-amo-cws", []b47Seed{
		{"", b47Meta, `<h1>§Bitwarden§</h1><div>§7,000,000 users§</div><div>Version</div><div>§2026.11.1§</div><script>AF_initDataCallback({key: 'ds:1', hash: '1', data:[], sideChannel: {}});</script>`, "https://chromewebstore.google.com/detail/bitwarden/nngceckbapebfimnlniiiahkandclblb"},
		{"", b47Meta, `<p>no heading</p>`, "https://chromewebstore.google.com/detail/x/cjpalhdlnbpafiamejdnhcphjbkeiagm"},
	}},
}
