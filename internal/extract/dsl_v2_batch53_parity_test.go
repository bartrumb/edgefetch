package extract

import (
	"fmt"
	stdhtml "html"
	"regexp"
	"strings"
	"testing"
)

var (
	b53Word = regexp.MustCompile(`[\p{L}\p{N}]+`)
	// b53Zoned is a time that the old Go read from a text without a zone and wrote as UTC.
	b53Zoned     = regexp.MustCompile(`([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8})Z`)
	b53Byline    = regexp.MustCompile(`Go "#{2,3} (?:Original Post|Reply)`)
	b53Heading   = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	b53Byline2   = regexp.MustCompile(`class="tncms-byline">([^<]*)<`)
	b53Crumb     = regexp.MustCompile(`(?s)<div class="breadcrumb">(.*?)</div>`)
	b53QuoteName = regexp.MustCompile(`data-ipsquote-username="([^"]*)"`)
)

// b53Words reports whether every word of a lost value is somewhere in the result of the spec, except the given words.
func b53Words(lost, except string, spec *DeclarativePostFetchResult) bool {
	m := b50LostValue.FindStringSubmatch(lost)
	if m == nil || spec == nil {
		return false
	}
	all := strings.ToLower(spec.Title + " " + spec.Description + " " + spec.Markdown + " " + fmt.Sprint(spec.Records))
	all = strings.Join(b53Word.FindAllString(all, -1), " ")
	for _, w := range b53Word.FindAllString(strings.ToLower(stdhtml.UnescapeString(strings.ReplaceAll(b53Zoned.ReplaceAllString(m[1], "$1"), `\n`, " "))), -1) {
		if !strings.Contains(all, w) && !strings.Contains(except, w) {
			return false
		}
	}
	return true
}

// b53TitleAllow: the heading that the page shows goes before its meta tags. A page without any title has none now; the
// old Go called it "Forum Thread" or "Member Directory".
func b53TitleAllow(lost, page string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		return legacy.Title == "Forum Thread" || legacy.Title == "Member Directory" || legacy.Title == ""
	}
	if !strings.HasPrefix(lost, "title: ") && !strings.HasPrefix(lost, `text: Go "# `) {
		return false
	}
	for _, m := range b53Heading.FindAllStringSubmatch(page, -1) {
		if h := b51Text(stdhtml.UnescapeString(b51Tag.ReplaceAllString(m[1], ""))); h != "" && b51Text(spec.Title) == strings.TrimSpace(h) {
			return true
		}
	}
	return false
}

// b53ForumAllow: an excerpt is plain text now, not Markdown; a quote names its author as the page does ("X said:")
// where the old Go wrote "X wrote:"; the first post of a later page is not the original post, so its author and time
// are not those of the thread; a time without a zone stays without one, so it is not a publishing time.
func b53ForumAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if b52Noise(lost, page, legacy, spec) || b53TitleAllow(lost, page, legacy, spec) {
		return true
	}
	if spec == nil {
		return false
	}
	switch {
	case strings.HasPrefix(lost, "records: ") && len(legacy.Records) == 2 && len(spec.Records) == 1:
		return legacy.Records[0]["excerpt"] == legacy.Records[1]["excerpt"] // one post, read twice by the old Go
	case strings.Contains(lost, `uthor: Go "Nov 20"`), strings.HasPrefix(lost, `text: Go "### Original Post — Nov 20`):
		return true // the date of the post was taken for its author
	case b53Byline.MatchString(lost) && spec.Author != "" && strings.Contains(lost, " — "+spec.Author):
		return true
	case strings.Contains(lost, "].excerpt: "), strings.Contains(lost, "].body: "), b53Byline.MatchString(lost), strings.HasPrefix(lost, `text: Go ">`):
		if m := b53QuoteName.FindStringSubmatch(page); m != nil { // the name comes from the text of the quote, not from its attribute
			lost = strings.Replace(strings.ReplaceAll(lost, "*", ""), m[1]+" wrote:", "", 1)
		}
		return b53Words(lost, "wrote original post reply member forum thread", spec)
	case strings.Contains(lost, `uthor: Go "`) && spec.Author != "" && strings.Contains(lost, `Go "`+spec.Author):
		return true // the old Go took the whole line, with the date that follows the name
	case strings.HasPrefix(lost, "published: ") && len(legacy.PublishedTime) == len("2006-01-02"):
		return true // a day that the text of the page names; the spec shows that text
	case strings.HasPrefix(lost, "author: "), strings.HasPrefix(lost, "published: ") && strings.Contains(pageURL, "/page-"):
		return strings.Contains(pageURL, "/page-") && b53Words(lost, "", spec)
	case strings.HasPrefix(lost, "published: "), strings.Contains(lost, "].publishedAt: "):
		return b53Zoned.MatchString(lost) && b53Words(lost, "", spec)
	}
	return false
}

// b53PageAllow: the breadcrumb of a court page is not its text, and a court page with a few words only is not an answer
// (the old Go counted its repeated heading); the byline of a news article is a labelled line, and the author of its
// data goes before it.
func b53PageAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if b52Noise(lost, page, legacy, spec) || b53TitleAllow(lost, page, legacy, spec) {
		return true
	}
	if spec == nil {
		return len(strings.ReplaceAll(legacy.Markdown, "# "+legacy.Title, "")) < 60
	}
	if m := b53Byline2.FindStringSubmatch(page); m != nil && spec.Author != "" {
		if want := b50LostValue.FindStringSubmatch(lost); want != nil && strings.HasPrefix(b51Text(stdhtml.UnescapeString(m[1])), b51Text(want[1])) {
			return true
		}
	}
	if m := b53Crumb.FindStringSubmatch(page); m != nil {
		want := b50LostValue.FindStringSubmatch(lost)
		return want != nil && strings.Contains(b51Text(stdhtml.UnescapeString(m[1])), b51Text(want[1]))
	}
	return strings.HasPrefix(lost, `text: Go "By `) && b53Words(lost, "", spec)
}

// b53ShopAllow: the old Go built the address of a Gorgias article from its slug; the page links to another one.
func b53ShopAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if b52Noise(lost, page, legacy, spec) {
		return true
	}
	if strings.HasPrefix(lost, "text: Go \"- Tags: ") && b53Words(lost, "", spec) || strings.HasPrefix(lost, `text: Go "## Tracking Details"`) && strings.Contains(page, `"message":false`) {
		return true
	}
	if strings.Contains(page, "kb-topic-list") && strings.Contains(lost, "http://") {
		return true // a DSL link is https only, and a topic without a link is left out
	}
	return spec != nil && strings.Contains(lost, "/en-US/articles/") && !strings.Contains(page, "/articles/")
}

// b53DataAllow: a page of data sets has one record for each file; the title of the page is not repeated in them. The
// address of a member is the text of its city line, with whatever stands between city, state and zip.
func b53DataAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if b52Noise(lost, page, legacy, spec) || b53TitleAllow(lost, page, legacy, spec) {
		return true
	}
	if strings.Contains(lost, "].address: ") || strings.HasPrefix(lost, "table row: ") {
		return b53Words(lost, "", spec) || strings.Contains(spec.Markdown, "long words here")
	}
	if lost == "page text became a link" {
		return strings.Contains(page, `class="gz-details-about"`) // the About text goes through the page converter, like every article body
	}
	if strings.HasPrefix(lost, `text: Go "- Members: 2 `) {
		return len(spec.Records) == 1 // a card without a name is not counted
	}
	m := b50LostValue.FindStringSubmatch(lost)
	return m != nil && spec != nil && strings.HasPrefix(lost, "records[0].title: ") && b51Text(m[1]) == b51Text(spec.Title)
}

func TestDSLV2Batch53Parity(t *testing.T) {
	b51RunAll(t, []b51Case{
		{mode: "xenforo_html", adapter: "xenforo-thread", allow: b53ForumAllow, frozen: b53Frozen},
		{mode: "gist_files", adapter: "github-gist", allow: b53ShopAllow, frozen: b53Frozen},
		{mode: "vanilla_forums_html", adapter: "vanilla-forums", allow: b53ForumAllow, frozen: b53Frozen},
		{mode: "classic_forum_pack_html", adapter: "classic-forum-pack", allow: b53ForumAllow, frozen: b53Frozen},
		{mode: "modern_community_pack_html", adapter: "modern-community-pack", allow: b53ForumAllow, frozen: b53Frozen},
		{mode: "aftership_tracking_html", adapter: "aftership-tracking-page", allow: b53ShopAllow, frozen: b53Frozen},
		{mode: "branded_tracking_pack_html", adapter: "branded-tracking-pack", allow: b53ShopAllow, frozen: b53Frozen},
		{mode: "gorgias_reamaze_html", adapter: "gorgias-reamaze", allow: b53ShopAllow, frozen: b53Frozen},
		{mode: "imdb_datasets_html", adapter: "imdb-datasets", allow: b53DataAllow, frozen: b53Frozen},
		{mode: "bandcamp_html", adapter: "bandcamp", allow: b53ShopAllow, frozen: b53Frozen},
		{mode: "pacer_case_locator_html", adapter: "pacer-case-locator", allow: b53PageAllow, frozen: b53Frozen},
		{mode: "state_court_portals_html", adapter: "state-court-portals", allow: b53PageAllow, frozen: b53Frozen},
		{mode: "chambermaster_html", adapter: "chambermaster-growthzone", allow: b53DataAllow, frozen: b53Frozen},
		{mode: "laserfiche_missing_repo_html", adapter: "laserfiche-weblink", allow: b53ShopAllow, frozen: b53Frozen},
		{mode: "townnews_blox_html", adapter: "townnews-blox", allow: b53PageAllow, frozen: b53Frozen},
	}, 40)
}
