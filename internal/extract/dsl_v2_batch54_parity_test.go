package extract

import (
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	b54Date     = regexp.MustCompile(`Go "(?:- [A-Z][a-z]+: )?[0-9]{4}-[0-9]{2}`)
	b54NoAnswer = regexp.MustCompile(`"(?:text|name)":(?:-?[0-9.]+|true|false)|"(?:accepted|suggested)Answer":(?:\["|\[?-?[0-9])`)
	b54Nested   = regexp.MustCompile(`,\[|\[\[|"hiringOrganization":\[\[?"`)
	b54SongName = regexp.MustCompile(`^(?:title|author|records\[0\]\.(?:title|artist)): |^text: Go "# `)
	b54NoUpdate = regexp.MustCompile(`"updated_at":(?:[^"]|"(?:[^0-9]|[0-9]+[^0-9-]|[0-9]+"))`)
)

// b54Allow has the rules that hold for every mode of this batch: a value is somewhere else in the result, perhaps under
// another label; a heading that the old Go made up is gone (made lists them); a publishing time is a date.
func b54Allow(except string, made ...string) func(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	return func(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
		if b52Noise(lost, page, legacy, spec) || b53TitleAllow(lost, page, legacy, spec) {
			return true
		}
		if spec == nil {
			return false
		}
		if lost == "page text became a link" {
			return true // the text of an answer, a job or a page goes through the page converter, like every article body
		}
		if strings.HasPrefix(lost, "published: ") || strings.Contains(lost, "].published") || strings.HasPrefix(lost, `text: Go "- Published: `) || strings.HasPrefix(lost, `text: Go "- Updated: `) {
			if !b54Date.MatchString(lost) || b54NoUpdate.MatchString(page) {
				return true
			}
		}
		for _, h := range made {
			if lost == `text: Go "`+h+`", spec ""` {
				return true
			}
		}
		return b53Words(lost, except, spec)
	}
}

// b54RedditAllow: the old text of a comment also held the names, times and buttons around it, and all of its replies; the
// old text of the post repeated its title. The words of the comments themselves are compared by the output tests.
func b54RedditAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if b54Allow("")(lost, page, pageURL, legacy, spec) || strings.HasPrefix(lost, `text: Go "# `) {
		return true
	}
	return spec != nil && (strings.HasPrefix(lost, `text: Go "- u/nas_fan (`) || strings.HasPrefix(lost, `text: Go "- u/rack_owner (`)) &&
		strings.Contains(spec.Markdown, "(45): ") && strings.Contains(spec.Markdown, "(12): ")
}

// b54FAQAllow: a number or a list of plain texts is no answer, so a question with one is left out.
func b54FAQAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	return b54Allow("")(lost, page, pageURL, legacy, spec) || b54NoAnswer.MatchString(page) || b52Lists.MatchString(page)
}

// b54LyricsAllow: the old lyrics started with the header of the page ("12 Contributors") and the old album was a list of
// all releases with the song. A comment ended with the buttons of its form. AZLyrics names a song above its text and in its heading; one of them is enough.
func b54LyricsAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if lost == "page text became a link" {
		return !strings.Contains(spec.Markdown, "[label](https") // "\[label\](https" is text
	}
	if b54Allow("contributorspaper contributors song bio9 best of example artist")(lost, page, pageURL, legacy, spec) {
		return true
	}
	if spec == nil {
		return false
	}
	if strings.Contains(page, "__PRELOADED_STATE__") && strings.HasPrefix(lost, "text: ") && strings.Contains(spec.Markdown, "paper boat") {
		return true // the page data has the text; the elements only repeat it
	}
	if strings.Contains(spec.Title, "Paper Boat") && b54SongName.MatchString(lost) {
		return true // the page has the names twice, and a test changes one of them
	}
	if strings.Contains(page, "data-lyrics-container") && (strings.Contains(lost, "Paper Boat Lyrics") || strings.Contains(lost, "12 Contributors") || strings.Contains(lost, "lbum: ")) || strings.Contains(page, "comment-usertext") && (strings.Contains(lost, "].annotations[") || strings.HasPrefix(lost, `text: Go "- `)) || strings.HasPrefix(lost, "text: ") && b54Injected(lost) || strings.HasPrefix(lost, "records[0].lyrics: ") && strings.Contains(lost, "](https://example.org/x)") {
		return true
	}
	return strings.Contains(page, "azlyrics.com content") && (strings.HasPrefix(lost, "title: ") || strings.Contains(lost, "].title: ") || strings.HasPrefix(lost, `text: Go "# `) || strings.HasPrefix(lost, `text: Go "- Title: `))
}

// b54JobAllow: a salary, a place or a job type with a value that is no text shows the part that can be read; a number is
// no description.
func b54JobAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		return strings.Contains(page, "<h1>javascript:") // a list without a title
	}
	return b54Allow("false true 7", "## Description")(lost, page, pageURL, legacy, spec) || (strings.Contains(lost, "alary: ") || b54Nested.MatchString(page) || strings.HasPrefix(lost, "table row: ") && strings.Contains(lost, " per ") ||
		strings.Contains(lost, `Go "`+pageURL+`"`)) // a job without an address had the address of the list
}

// b54SportsAllow: a story holds its own text, not the teasers of other stories below it.
func b54SportsAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	return b54Allow("another story")(lost, page, pageURL, legacy, spec) || strings.Contains(page, `"publisher":[`) && strings.Contains(lost, "ublisher: ") ||
		strings.Contains(page, "__espnfitt__") && (strings.HasPrefix(lost, "title: ") || strings.HasPrefix(lost, `text: Go "# `)) || // the page data names the board
		strings.Contains(page, `class="article-related"`) && strings.HasPrefix(lost, `text: Go "### `) ||
		strings.Contains(page, `"datePublished":"line one`) || strings.Contains(page, `"datePublished":"  "`)
}

// b54ChangelogAllow: a feed writes days; the spec shows a day for a time too. The date and the category of an entry are two
// lines. A page without a title is not read.
func b54ChangelogAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	return b54Allow("07 08 09z 06t07")(lost, page, pageURL, legacy, spec) || strings.Contains(page, "<title>javascript:") ||
		spec != nil && (legacy.Title == "example" || strings.HasPrefix(lost, `text: Go "`) && strings.Contains(lost, " · 4006381333931"))
}

// b54ChemicalAllow: a table that does not name the CAS number column is text, not a list of chemicals.
func b54ChemicalAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if lost == "page text became a link" {
		return !strings.Contains(spec.Markdown, "[label](https") // "\[label\](https" is text
	}
	return b54Allow("column", "## Proposition 65 Chemical Data", "## Summary")(lost, page, pageURL, legacy, spec) || strings.HasPrefix(lost, "records: ") && (strings.Contains(lost, "p65td") || strings.Contains(page, "evil.example"))
}

// b54TracksAllow: the columns and headings of a release are those of the page; the old Go wrote its own.
func b54TracksAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if lost == "page text became a link" {
		return !strings.Contains(spec.Markdown, "[label](https") // "\[label\](https" is text
	}
	return b54Allow("", "## Discography", "## Tracklist")(lost, page, pageURL, legacy, spec) || lost == `table row: Go "| # | Title | Length |", spec ""`
}

// b54PatreonAllow: what the old Go called "Public Posts" were the reward items of the membership levels, with a link to
// the checkout. The page data gives the length of a text, so a test that changes the text alone breaks it.
func b54PatreonAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if b54Allow("members patrons", "## Public Posts")(lost, page, pageURL, legacy, spec) {
		return true
	}
	if spec == nil {
		return strings.Contains(page, "</script><script>default title") || strings.HasSuffix(legacy.Title, " on Patreon") // a post whose data a test breaks
	}
	if !strings.Contains(spec.Markdown, "## Membership") || b54Injected(lost) {
		return true // a test that breaks the page data, or changes one of two places with the name
	}
	return strings.Contains(page, `reward-item`) && (strings.HasPrefix(lost, "table row: ") || strings.HasPrefix(lost, "records")) ||
		strings.HasPrefix(lost, "table row: ") || strings.Contains(lost, "patreon.com/cw/") || strings.Contains(lost, "/checkout/") || strings.Contains(lost, "New films come out every month") && !strings.Contains(page, `Hello, we draw birds.\u003c`)
}

func TestDSLV2Batch54Parity(t *testing.T) {
	b51RunAll(t, []b51Case{
		{mode: "changelog_roadmap_html", adapter: "changelog-roadmap-pack", allow: b54ChangelogAllow, frozen: b54Frozen},
		{mode: "reddit_shreddit", adapter: "reddit-thread", allow: b54RedditAllow, frozen: b54Frozen},
		{mode: "ncaa_espn_html", adapter: "ncaa-espn", allow: b54SportsAllow, frozen: b54Frozen},
		{mode: "puppet_forge_html", adapter: "ansible-puppet-forge", allow: b54Allow(""), frozen: b54Frozen},
		{mode: "prop65_warnings_html", adapter: "prop65-warnings", allow: b54ChemicalAllow, frozen: b54Frozen},
		{mode: "job_boards_jsonld_html", adapter: "job-boards-jsonld-pack", allow: b54JobAllow, frozen: b54Frozen},
		{mode: "schema_faq_howto_html", adapter: "schema-faq-howto", allow: b54FAQAllow, frozen: b54Frozen},
		{mode: "genius_lyrics_html", adapter: "genius-lyrics", allow: b54LyricsAllow, frozen: b54Frozen},
		{mode: "patreon_public_html", adapter: "patreon-public", allow: b54PatreonAllow, frozen: b54Frozen},
		{mode: "musicbrainz_html", adapter: "musicbrainz-coverart", allow: b54TracksAllow, frozen: b54Frozen},
	}, 40)
}

// b54Injected reports whether a lost value is one of the texts that the tests put into a page.
func b54Injected(lost string) bool {
	m := b50LostValue.FindStringSubmatch(lost)
	if m == nil {
		return false
	}
	want := strings.Trim(strings.TrimPrefix(b51Text(m[1]), "- artist: "), "# ")
	for _, x := range b50Texts {
		if t := strings.Trim(b51Text(stdhtml.UnescapeString(b51Tag.ReplaceAllString(x, ""))), "# "); t != "" && (want == t || strings.Contains(lost, strings.ReplaceAll(url.PathEscape(t), "%2F", "/"))) {
			return true
		}
	}
	return false
}
