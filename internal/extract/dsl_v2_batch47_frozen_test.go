package extract

import (
	"fmt"
	stdhtml "html"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// Frozen copies of the Go formatters that DSL v2 batch 47 replaced. The parity tests compare the specs with them.
// Lines marked "b47 patch" hold the differences that are intended:
//
//   - Titles: an unusable og:title no longer hides the next candidate, "Forbidden", "Blocked", 406 and 429 refuse only as
//     the whole title, and sign-in and error headings refuse the page.
//   - Title tags over 2,048 bytes are cut at 240 characters instead of ignored.
//   - Text: booleans are not text, numbers lose trailing zeros, a list inside a list of names is skipped, brackets that
//     are already escaped are not escaped twice, and every field from the page is escaped.
//   - Links pass the shared link gate, and a cut-off link in a TMDB rating is neutralized.
//   - TMDB: midnight is dropped from release dates, a TV series uses startDate, and genres are split on commas.
//   - Spotify: the artist is the artist's name, not the URL.
//   - Setlists: songs come from .songPart, or from .songLabel when there is none.
//   - Bugzilla: status, product, component and comments are read from bugzilla.mozilla.org too, without the "show other
//     bugs" link, and comments hold 4,000 characters instead of 1,200.
//   - VS Code and Chrome Web Store: item name, version, users, rating and price come from the page's own data.
//     A user count quoted in the description is not the store's count.
//
// Pages that only one side takes are listed in TestDSLV2Batch47Shells.

// b47LegacyRun is the frozen dispatch: size cap, prefilter, refusal rules, formatter.
func b47LegacyRun(mode, page, pageURL string) *DeclarativePostFetchResult {
	limit := b47MediaMaxHTMLBytes
	switch mode {
	case "threads_html", "farcaster_html", "product_hunt_html":
		limit = b47SocialStdHTMLMaxBytes
	}
	page = truncateUTF8SafeFullDocGo(page, limit)
	if start := strings.TrimLeft(page, " \t\r\n"); start == "" || start[0] == '{' || start[0] == '[' || !strings.Contains(page, "<") || !strings.Contains(page, ">") {
		return nil
	}
	probe, urlLower := asciiLowerExtractString(page[:min(len(page), 65536)]), asciiLowerExtractString(pageURL)
	if b47ShellHeadings(page) { // b47 patch
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "bugzilla_html", "vscode_marketplace_html", "chrome_web_store_html":
		if !b47DevMatchesModePrefilter(mode, page, probe, urlLower) || waveCommonHasNegativeShell(mode, page, probe, urlLower, &b47DevNegShellOpts) {
			return nil
		}
	case "threads_html", "farcaster_html", "product_hunt_html":
		if !b47SocialMatchesModePrefilter(mode, probe, urlLower) || waveCommonHasNegativeShell(mode, page, probe, urlLower, &b47SocialNegShellOpts) {
			return nil
		}
	default:
		if !b47MediaMatchesModePrefilter(mode, probe, urlLower) || waveCommonHasNegativeShell(mode, page, probe, urlLower, &b47MediaNegShellOpts) {
			return nil
		}
	}
	switch mode {
	case "igdb_html":
		res = b47MediaExtractSchemaEntityHTML(mode, page, "igdb")
	case "podcast_index_html":
		res = b47MediaExtractSchemaEntityHTML(mode, page, "podcast-index")
	case "discogs_html":
		res = b47MediaExtractDiscogsHTML(page, pageURL, "discogs")
	case "spotify_html":
		res = b47MediaExtractSpotifyHTML(page, pageURL, "spotify-web-api")
	case "tmdb_html":
		res = b47MediaExtractTMDBHTML(page, pageURL, "tmdb")
	case "setlist_lastfm_html":
		res = b47MediaExtractSetlistLastfmHTML(page, pageURL, urlLower, "setlist-lastfm")
	case "threads_html":
		res = b47SocialExtractThreadsHTML(page, pageURL, "threads-api")
	case "farcaster_html":
		res = b47SocialExtractFarcasterHTML(page, pageURL, "farcaster-hub")
	case "product_hunt_html":
		res = b47SocialExtractProductHuntHTML(page, pageURL, "product-hunt")
	case "bugzilla_html":
		res = b47DevExtractBugzillaHTML(page, pageURL, "bugzilla")
	case "vscode_marketplace_html":
		res = b47DevExtractVSCodeMarketplaceHTML(page, pageURL, "vscode-open-vsx")
	case "chrome_web_store_html":
		res = b47DevExtractCWSHTML(page, probe, pageURL, "browser-addons-amo-cws")
	}
	return res
}

// b47Scalar reads text and numbers; true and false are not text, and 4.50 reads 4.5 (b47 patch).
func b47Scalar(v any) string {
	if _, isBool := v.(bool); isBool {
		return ""
	}
	return strings.TrimSpace(dsl.ScalarToString(v))
}

// b47ShellHeadings refuses an error or sign-in page by its <title> or its first heading, and a page titled only "Home" or
// "Search". The Go looked at the <title> only and let sign-in pages through (b47 patch).
func b47ShellHeadings(page string) bool {
	title, h1 := "", ""
	if doc := ParseHTMLDoc(page, 2<<20); doc != nil {
		h1 = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 240)
		title = doc.Text("title")
	}
	if title == "" {
		title, h1 = h1, ""
	}
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "home", "search", "sign in", "login", "log in", "sign up", "blocked", "forbidden":
		return true
	}
	return strings.EqualFold(h1, "Sign in") || waveCommonIsNegativeTitle(title, nil) || waveCommonIsNegativeTitle(h1, nil)
}

// b47TitleTag is a b47 patch: the Go ignored a title tag over 2,048 bytes and, on some sites, did not cut it at 240.
func b47TitleTag(page string) string {
	doc := ParseHTMLDoc(page, b47MediaMaxHTMLBytes)
	if doc == nil {
		return ""
	}
	return SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("title")), 240)
}

// b47DocTitle is waveCommonExtractDocTitle with b47TitleTag.
func b47DocTitle(doc *HTMLDoc, rawHTML string, titleOpts *waveNegativeTitleOpts, checkNeg, fallbackH2 bool) string {
	okTitle := func(s string) bool {
		if s == "" || waveCommonIsGenericTitle(s, titleOpts) {
			return false
		}
		if checkNeg && waveCommonIsNegativeTitle(s, titleOpts) {
			return false
		}
		return true
	}
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 240); okTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240); okTitle(og) {
		return og
	}
	if t := b47TitleTag(rawHTML); okTitle(t) {
		return t
	}
	if fallbackH2 && doc != nil {
		if h2 := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h2")), 240); okTitle(h2) {
			return h2
		}
	}
	return ""
}

func b47CleanTitle(title string) string {
	if waveCommonIsNegativeTitle(title, &b47SocialTitleOpts) || waveCommonIsGenericTitle(title, &b47SocialTitleOpts) {
		return ""
	}
	return title
}

func b47MediaMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "tmdb_html":
		return strings.Contains(urlLower, "themoviedb.org") ||
			strings.Contains(probeLower, "themoviedb") ||
			strings.Contains(probeLower, "original_header") ||
			strings.Contains(probeLower, "application/ld+json")
	case "imdb_datasets_html":
		return strings.Contains(urlLower, "imdb.com") ||
			strings.Contains(probeLower, "imdb") ||
			strings.Contains(probeLower, "datasets.imdbws.com") ||
			strings.Contains(probeLower, "__next_data__")
	case "musicbrainz_html":
		return strings.Contains(urlLower, "musicbrainz.org") ||
			strings.Contains(probeLower, "musicbrainz") ||
			strings.Contains(probeLower, "__meb_verify") ||
			strings.Contains(probeLower, "releaseheader")
	case "discogs_html":
		return strings.Contains(urlLower, "discogs.com") ||
			strings.Contains(probeLower, "discogs") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(probeLower, "application/ld+json")
	case "podcast_index_html":
		return strings.Contains(urlLower, "podcastindex.org") ||
			strings.Contains(probeLower, "podcastindex") ||
			strings.Contains(probeLower, "podcast") ||
			strings.Contains(probeLower, "application/ld+json")
	case "spotify_html":
		return strings.Contains(urlLower, "open.spotify.com") ||
			strings.Contains(probeLower, "open.spotify.com") ||
			strings.Contains(probeLower, "spotify") ||
			strings.Contains(probeLower, "podcastseries") ||
			strings.Contains(probeLower, "musicrecording") ||
			strings.Contains(probeLower, "og:title")
	case "setlist_lastfm_html":
		return strings.Contains(urlLower, "setlist.fm") ||
			strings.Contains(urlLower, "last.fm") ||
			strings.Contains(probeLower, "setlistheadline") ||
			strings.Contains(probeLower, "songlabel") ||
			strings.Contains(probeLower, "songpart") ||
			strings.Contains(probeLower, "last.fm") ||
			strings.Contains(probeLower, "music:")
	case "igdb_html":
		return strings.Contains(urlLower, "igdb.com") ||
			strings.Contains(probeLower, "igdb") ||
			strings.Contains(probeLower, "game_details") ||
			strings.Contains(probeLower, "application/ld+json")
	case "bandcamp_html":
		return strings.Contains(urlLower, "bandcamp.com") ||
			strings.Contains(probeLower, "data-tralbum") ||
			strings.Contains(probeLower, "bc-page-properties") ||
			strings.Contains(probeLower, "musicalbum") ||
			strings.Contains(probeLower, "musicrecording")
	case "genius_lyrics_html":
		return strings.Contains(probeLower, "data-lyrics-container") ||
			strings.Contains(probeLower, "__preloaded_state__") ||
			strings.Contains(probeLower, "azlyrics.com content") ||
			strings.Contains(probeLower, "editlyricsbody") ||
			strings.Contains(probeLower, "mxm-lyrics") ||
			strings.Contains(probeLower, "lyrics__content") ||
			strings.Contains(probeLower, "lyric-box") ||
			strings.Contains(probeLower, "musicrecording") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(urlLower, "genius.com") ||
			strings.Contains(urlLower, "azlyrics.com") ||
			strings.Contains(urlLower, "musixmatch.com") ||
			strings.Contains(urlLower, "songmeanings.com")
	default:
		return false
	}
}

func b47MediaExtractTMDBHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var entity map[string]any
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "Movie", "TVSeries", "Person", "TVEpisode") {
			entity = obj
			break
		}
	}
	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, b47MediaMaxHTMLBytes)
		}
		return doc
	}
	title := b47DocTitle(nil, rawHTML, &b47MediaTitleOpts, true, false)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1") || strings.Contains(rawHTML, "<h2") || strings.Contains(rawHTML, "<H2")) {
		d := ensureDoc()
		title = b47DocTitle(d, rawHTML, &b47MediaTitleOpts, true, false)
		if title == "" && d != nil {
			title = SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".title h2, section.header h2")), 240)
		}
	}
	if entity != nil {
		if n := b47MediaPlain(entity["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" || waveCommonIsGenericTitle(title, &b47MediaTitleOpts) || waveCommonIsNegativeTitle(title, &b47MediaTitleOpts) {
		return nil
	}

	var bullets []string
	rec := map[string]any{"title": title}
	desc := waveCommonExtractMetaDesc(rawHTML)
	relDate := ""
	var genres []string
	var rating string

	if entity != nil {
		if d := b47MediaPlain(entity["description"], 1600); d != "" {
			desc = d
		}
		relDate = b47MediaPlain(entity["datePublished"], 32)
		if g := b47MediaNameField(entity["genre"], 120); g != "" {
			for _, part := range strings.Split(g, ",") {
				if p := strings.TrimSpace(part); p != "" {
					genres = append(genres, p)
				}
			}
		}
		if agg := b47MediaNestedMap(entity, "aggregateRating"); agg != nil {
			rating = b47MediaPlain(agg["ratingValue"], 16)
		}
	}

	if d := ensureDoc(); d != nil {
		if ov := SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".overview p, .overview")), 1600); ov != "" {
			desc = ov
		}
		if rel := SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".facts .release")), 40); rel != "" && relDate == "" {
			relDate = rel
		}
		if rt := SanitizeSchemaPlainField(waveCommonCleanText(d.Text(".facts .runtime")), 32); rt != "" {
			bullets = append(bullets, "- **Runtime**: "+escapeDeclMarkdownBrackets(rt))
		}
		if len(genres) == 0 {
			for _, gNode := range d.Select(".facts .genres a", 8) {
				if gn := SanitizeSchemaPlainField(waveCommonCleanText(gNode.Text()), 48); gn != "" {
					genres = append(genres, gn)
				}
			}
		}
	}

	relDate = strings.TrimSuffix(relDate, "T00:00:00Z") // b47 patch: a midnight time is not part of a release date
	if relDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
		rec["releaseDate"] = relDate
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
		rec["genres"] = strings.Split(strings.ReplaceAll(strings.Join(genres, ","), ", ", ","), ",") // b47 patch: split like the JSON-LD genre
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(rating))
		rec["rating"] = strings.Replace(rating, "](https://", "](#)", 1) // b47 patch: a cut-off link is neutralized
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}

	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 260),
		PublishedTime: relDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

func b47MediaExtractDiscogsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var musicObj map[string]any
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "MusicAlbum", "MusicRelease", "MusicGroup", "MusicRecording") {
			musicObj = obj
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, b47MediaMaxHTMLBytes)
	title := b47DocTitle(doc, rawHTML, &b47MediaTitleOpts, true, false)
	if musicObj != nil {
		if n := b47MediaPlain(musicObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	artist := ""
	if musicObj != nil {
		artist = b47MediaNameField(musicObj["byArtist"], 140)
	}
	if artist == "" && desc == "" && doc == nil {
		return nil
	}
	var bullets []string
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      artist,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

func b47MediaExtractSchemaEntityHTML(mode, rawHTML, extractorID string) *DeclarativePostFetchResult {
	wanted := []string{"VideoGame"}
	if mode == "podcast_index_html" {
		wanted = []string{"PodcastSeries", "PodcastEpisode"}
	}
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 12)
	var entityObj map[string]any
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, wanted...) {
			entityObj = obj
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, b47MediaMaxHTMLBytes)
	title := b47DocTitle(doc, rawHTML, &b47MediaTitleOpts, true, false)
	if entityObj != nil {
		if n := b47MediaPlain(entityObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	if entityObj != nil {
		if d := b47MediaPlain(entityObj["description"], 1600); d != "" {
			desc = d
		}
	}
	if desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    "# " + escapeUnescapedMarkdownBracketsGo(title) + "\n\n" + escapeDeclPlainTextPreservingNewlines(desc),
		Records:     []map[string]any{{"title": title}},
	}
}

func b47MediaExtractSpotifyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var spObj map[string]any
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "PodcastSeries", "PodcastEpisode", "MusicRecording", "MusicAlbum", "MusicGroup", "MusicPlaylist") {
			spObj = obj
			break
		}
	}
	ogTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240)
	ogType := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:type"), 64)
	ogDesc := waveCommonExtractMetaDesc(rawHTML)
	musician := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "music:musician"), 160)
	musicRelDate := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "music:release_date"), 32)
	musicDur := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "music:duration"), 24)

	if spObj == nil && ogTitle == "" {
		return nil
	}
	title := ogTitle
	if spObj != nil {
		if n := b47MediaPlain(spObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" || waveCommonIsGenericTitle(title, &b47MediaTitleOpts) || waveCommonIsNegativeTitle(title, &b47MediaTitleOpts) {
		return nil
	}

	desc := ogDesc
	author := musician
	if spObj != nil {
		if d := b47MediaPlain(spObj["description"], 1600); d != "" {
			desc = d
		}
		if a := b47MediaFirstNonEmpty(b47MediaNameField(spObj["byArtist"], 140), b47MediaNameField(spObj["author"], 140)); a != "" {
			author = a
		}
		if dp := b47MediaPlain(spObj["datePublished"], 32); dp != "" && musicRelDate == "" {
			musicRelDate = dp
		}
	}

	var bullets []string
	if ogType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(ogType))
	}
	if author != "" {
		bullets = append(bullets, "- **Artist / Creator**: "+escapeDeclMarkdownBrackets(author))
	}
	if musicRelDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(musicRelDate))
	}
	if musicDur != "" {
		bullets = append(bullets, "- **Duration (s)**: "+escapeDeclMarkdownBrackets(musicDur))
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
	}
	rec := map[string]any{"title": title}
	if author != "" {
		rec["artist"] = author
	}
	if ogType != "" {
		rec["type"] = ogType
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        author,
		PublishedTime: musicRelDate,
		Description:   sliceRunesMax(desc, 260),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

func b47MediaExtractSetlistLastfmHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b47MediaMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := b47DocTitle(doc, rawHTML, &b47MediaTitleOpts, true, false)
	if title == "" {
		if hl := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".setlistHeadline")), 240); hl != "" {
			title = hl
		}
	}
	if title == "" {
		return nil
	}

	// Setlist.fm DOM extraction
	songNodes := doc.Select(".songLabel, .songPart", 40)
	if len(songNodes) > 0 || strings.Contains(urlLower, "setlist.fm") || strings.Contains(rawHTML, "setlistHeadline") {
		var rows [][]string
		var songs []string
		for _, sn := range songNodes {
			if len(songs) >= b47MediaMaxRecords {
				break
			}
			s := SanitizeSchemaPlainField(waveCommonCleanText(sn.Text()), 160)
			if s == "" {
				continue
			}
			songs = append(songs, s)
			rows = append(rows, []string{strconv.Itoa(len(songs)), escapeDeclMarkdownBrackets(s)})
		}
		if len(songs) > 0 {
			headline := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".setlistHeadline")), 240)
			if headline != "" {
				title = headline
			}
			dateText := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".dateBlock")), 48)
			var bullets []string
			if dateText != "" {
				bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(dateText))
			}
			blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
			if len(bullets) > 0 {
				blocks = append(blocks, strings.Join(bullets, "\n"))
			}
			blocks = append(blocks, "## Setlist\n\n"+formatDeclarativeGFMTable([]string{"#", "Song"}, rows))
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Markdown:    strings.Join(blocks, "\n\n"),
				Records:     []map[string]any{{"title": title, "songs": songs}},
			}
		}
	}

	// Last.fm SSR HTML fallback
	desc := waveCommonExtractMetaDesc(rawHTML)
	var bullets []string
	if lfmTitle := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".header-new-title")), 200); lfmTitle != "" {
		title = lfmTitle
	}
	for _, row := range doc.Select(".chartlist-name", 15) {
		if tn := SanitizeSchemaPlainField(waveCommonCleanText(row.Text()), 140); tn != "" {
			bullets = append(bullets, "- "+escapeDeclMarkdownBrackets(tn))
		}
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, "## Tracks\n\n"+strings.Join(bullets, "\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

var b47MediaNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectLoginPaths:    true,
		ExtraPathSubstrings: []string{"/agecheck"},
	},
	Title:                 b47MediaTitleOpts,
	GateChallengePlatform: true,
	CheckOGURL404:         true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	ExtraSPAShellMarkers:  []string{`<div id="main"></div>`, `<div id="application"></div>`},
	ExtraRichBodyMarkers: []string{
		"__preloaded_state__", "data-lyrics-container", "azlyrics.com content",
		"editlyricsbody", "mxm-lyrics", "data-tralbum", "setlistheadline", "apphubappname",
	},
	HardBodyMarkers: []string{
		"cf-mitigated", "just a moment...", "checking your browser", "verifying your browser",
		"/__meb_verify", "/_fs-ch-", "fastly client challenge", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"geo.captcha-delivery.com", "captcha-delivery.com", "vercel security checkpoint",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "whitelabel error page", "oops! we can't find the page",
		"we couldn't find that", "sorry, that something isn't here",
		"<error><code", "<code\x3enosuchkey", "app_agegate",
		"please enter your birth date to continue",
	},
	CustomCheck: func(mode, rawHTML, probeLower, _, title string, _ bool) bool {
		if mode == "genius_lyrics_html" && strings.EqualFold(strings.TrimSpace(title), "Genius") {
			if !strings.Contains(probeLower, "data-lyrics-container") && !strings.Contains(probeLower, "__preloaded_state__") &&
				indexFoldASCIIExtract(rawHTML, "data-lyrics-container") < 0 && indexFoldASCIIExtract(rawHTML, "__preloaded_state__") < 0 {
				return true
			}
		}
		return false
	},
}

func b47SocialMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "threads_html":
		return strings.Contains(urlLower, "threads.net") ||
			strings.Contains(urlLower, "threads.com") ||
			strings.Contains(probeLower, "threads") ||
			strings.Contains(probeLower, "og:title")
	case "farcaster_html":
		return strings.Contains(urlLower, "farcaster.xyz") ||
			strings.Contains(probeLower, "farcaster") ||
			strings.Contains(probeLower, "og:title")
	case "product_hunt_html":
		return strings.Contains(urlLower, "producthunt.com") ||
			strings.Contains(probeLower, "producthunt") ||
			strings.Contains(probeLower, "product hunt") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(probeLower, "application/ld+json")
	case "patreon_public_html":
		return strings.Contains(urlLower, "patreon.com") ||
			strings.Contains(probeLower, "structured-data") ||
			strings.Contains(probeLower, "patreonusercontent.com") ||
			strings.Contains(probeLower, "patreon") ||
			strings.Contains(probeLower, "__next_f")
	default:
		return false
	}
}

func b47SocialExtractThreadsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	ogTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	metaDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "description"), 1000)
	titleTag := b47TitleTag(rawHTML)

	title := b47SocialFirstNonEmpty(b47CleanTitle(ogTitle), b47CleanTitle(titleTag)) // b47 patch: an unusable title no longer hides the next one
	if title != "" && (waveCommonIsNegativeTitle(title, &b47SocialTitleOpts) || waveCommonIsGenericTitle(title, &b47SocialTitleOpts)) {
		title = ""
	}

	var ldAuthor, ldBody, ldDate string
	for _, ld := range ldObjs {
		if tp := b47SocialPlain(ld["@type"], 40); tp == "SocialMediaPosting" || tp == "DiscussionForumPosting" || tp == "ProfilePage" || tp == "Person" {
			ldBody = b47SocialFirstNonEmpty(ldBody, b47SocialPlain(ld["articleBody"], 2000), b47SocialPlain(ld["text"], 2000), b47SocialPlain(ld["description"], 1600))
			ldDate = b47SocialFirstNonEmpty(ldDate, b47SocialPlain(ld["datePublished"], 48))
			if aMap, ok := ld["author"].(map[string]any); ok {
				ldAuthor = b47SocialFirstNonEmpty(ldAuthor, b47SocialPlain(aMap["name"], 120), b47SocialPlain(aMap["alternateName"], 80))
			}
			if me, ok := ld["mainEntity"].(map[string]any); ok {
				ldAuthor = b47SocialFirstNonEmpty(ldAuthor, b47SocialPlain(me["name"], 120), b47SocialPlain(me["alternateName"], 80))
				ldBody = b47SocialFirstNonEmpty(ldBody, b47SocialPlain(me["description"], 1600))
			}
			if title == "" {
				title = b47SocialPlain(ld["headline"], 240)
			}
		}
	}

	body := b47SocialFirstNonEmpty(ldBody, ogDesc, metaDesc)
	if title == "" || body == "" {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	if ogURL := waveCommonExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		b47SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}

	rec := map[string]any{"title": title, "content": body}
	if ldAuthor != "" {
		rec["author"] = ldAuthor
	}
	if ldDate != "" {
		rec["publishedTime"] = ldDate
	}

	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if ldAuthor != "" || ldDate != "" {
		var bullets []string
		if ldAuthor != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(ldAuthor))
		}
		if ldDate != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(ldDate))
		}
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(body))

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(body, 260),
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

func b47SocialExtractFarcasterHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ogTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	twTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "twitter:title"), 240)
	twDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "twitter:description"), 1600)
	titleTag := b47TitleTag(rawHTML)

	title := b47SocialFirstNonEmpty(b47CleanTitle(ogTitle), b47CleanTitle(twTitle), b47CleanTitle(titleTag)) // b47 patch
	if title != "" && (waveCommonIsNegativeTitle(title, &b47SocialTitleOpts) || waveCommonIsGenericTitle(title, &b47SocialTitleOpts)) {
		title = ""
	}
	body := b47SocialFirstNonEmpty(ogDesc, twDesc)
	if body == "" {
		doc := ParseHTMLDoc(rawHTML, b47SocialStdHTMLMaxBytes)
		if doc != nil {
			body = SanitizeSchemaPlainField(waveCommonCleanText(stripInvisibleAndNUL(doc.Text("main, article"))), 1200)
		}
	}
	if title == "" || body == "" {
		return nil
	}
	var links []string
	seenLinks := make(map[string]bool)
	if ogURL := waveCommonExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		b47SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}
	rec := map[string]any{"title": title, "content": body}
	md := "# " + escapeUnescapedMarkdownBracketsGo(title) + "\n\n" + escapeDeclPlainTextPreservingNewlines(body)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(body, 260),
		Markdown:    md,
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

func b47SocialExtractProductHuntHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	ogTitle := b47SocialRxPHSuffix.ReplaceAllString(SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := b47SocialRxPHSuffix.ReplaceAllString(b47TitleTag(rawHTML), "")

	var name, desc, maker, datePub, votes string
	for _, ld := range ldObjs {
		tp := b47SocialPlain(ld["@type"], 48)
		if tp == "SoftwareApplication" || tp == "Product" || tp == "WebApplication" || tp == "MobileApplication" {
			name = b47SocialFirstNonEmpty(name, b47SocialPlain(ld["name"], 200))
			desc = b47SocialFirstNonEmpty(desc, b47SocialPlain(ld["description"], 1600))
			datePub = b47SocialFirstNonEmpty(datePub, b47SocialPlain(ld["datePublished"], 48))
			if aMap, ok := ld["author"].(map[string]any); ok {
				maker = b47SocialFirstNonEmpty(maker, b47SocialPlain(aMap["name"], 120))
			}
			if ar, ok := ld["aggregateRating"].(map[string]any); ok {
				votes = b47SocialFirstNonEmpty(votes, b47SocialPlain(ar["ratingCount"], 24), b47SocialPlain(ar["reviewCount"], 24))
			}
		}
	}

	if name == "" || desc == "" {
		if root := waveCommonExtractNextDataObj(rawHTML); root != nil {
			{
				{
					if props, ok := root["props"].(map[string]any); ok {
						if pp, ok := props["pageProps"].(map[string]any); ok {
							if post, ok := pp["post"].(map[string]any); ok {
								name = b47SocialFirstNonEmpty(name, b47SocialPlain(post["name"], 200))
								desc = b47SocialFirstNonEmpty(desc, b47SocialPlain(post["tagline"], 280), b47SocialPlain(post["description"], 1600))
								votes = b47SocialFirstNonEmpty(votes, b47SocialPlain(post["votesCount"], 24))
							}
						}
					}
				}
			}
		}
	}

	title := b47SocialFirstNonEmpty(name, b47CleanTitle(ogTitle), b47CleanTitle(titleTag)) // b47 patch
	if title != "" && (waveCommonIsNegativeTitle(title, &b47SocialTitleOpts) || waveCommonIsGenericTitle(title, &b47SocialTitleOpts)) {
		title = ""
	}
	desc = b47SocialFirstNonEmpty(desc, ogDesc)
	if title == "" || desc == "" {
		return nil
	}

	rec := map[string]any{"name": title, "description": desc}
	var bullets []string
	if maker != "" {
		bullets = append(bullets, "- **Maker**: "+escapeDeclMarkdownBrackets(maker))
		rec["maker"] = maker
	}
	if votes != "" {
		bullets = append(bullets, "- **Votes**: "+escapeDeclMarkdownBrackets(votes))
		rec["votesCount"] = votes
	}
	if datePub != "" {
		bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(datePub))
		rec["publishedTime"] = datePub
	}
	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 260),
		Author:        maker,
		PublishedTime: datePub,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

var b47SocialNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectErrorAspx:     true,
		RejectLoginPaths:    true,
		RejectSigninSignup:  true,
		RejectSignupPath:    true,
		ExtraPathSubstrings: []string{"/__challenge/"},
	},
	Title:                 b47SocialTitleOpts,
	GateChallengePlatform: true,
	SPAShellMaxBytes:      -1, // handled in CustomCheck with og:title / og:description exemption
	HardBodyMarkers: []string{
		"/__challenge/challenge.js", "hashcash_config", "cf-mitigated",
		"just a moment...", "checking your browser", "sorry, you have been blocked",
		"error from cloudfront", "the request could not be satisfied",
		"the requested url was rejected", "your support id is",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "sorry, this content isn't available",
		"log in to patreon", "log in to threads", `id="login_form"`, `name="login_form"`,
	},
	CustomCheck: func(_, rawHTML, probeLower, _, title string, _ bool) bool {
		hasRichPayload := indexFoldASCIIExtract(rawHTML, "application/ld+json") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "___initial_state___") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "preloads-json") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "window._preloads") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "__next_data__") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "__next_f") >= 0 ||
			indexFoldASCIIExtract(rawHTML, `itemprop="articlebody"`) >= 0 ||
			indexFoldASCIIExtract(rawHTML, `itemprop='articlebody'`) >= 0
		if !hasRichPayload && (strings.Contains(probeLower, "cf-turnstile") ||
			strings.Contains(probeLower, "challenges.cloudflare.com") ||
			strings.Contains(probeLower, `id="challenge-platform"`) ||
			strings.Contains(probeLower, `id='challenge-platform'`)) {
			return true
		}
		if len(rawHTML) < 32*1024 && !hasRichPayload {
			ogTitle := waveCommonExtractMetaBounded(rawHTML, "og:title")
			ogDesc := waveCommonExtractMetaBounded(rawHTML, "og:description")
			isSpaShell := strings.Contains(probeLower, `<div id="root"></div>`) ||
				strings.Contains(probeLower, `<div id='root'></div>`) ||
				strings.Contains(probeLower, `<div id="app"></div>`) ||
				strings.Contains(probeLower, `<div id='app'></div>`) ||
				strings.Contains(probeLower, `<div id="__next"></div>`) ||
				strings.Contains(probeLower, `<div id="entry"></div>`) ||
				strings.Contains(probeLower, `<div id="mount_0_0"></div>`) ||
				strings.Contains(probeLower, `<div id="splash-screen"></div>`) ||
				strings.Contains(probeLower, `<div id="renderpagecontentwrapper"></div>`) ||
				strings.Contains(probeLower, `<app-root></app-root>`)
			if isSpaShell && ogDesc == "" && (ogTitle == "" || waveCommonIsGenericTitle(ogTitle, &b47SocialTitleOpts)) {
				return true
			}
			if (waveCommonIsGenericTitle(title, &b47SocialTitleOpts) || title == "") && ogDesc == "" && ogTitle == "" &&
				!strings.Contains(probeLower, "<article") {
				plainBody := waveCommonCleanText(stripInvisibleAndNUL(rawHTML))
				return len(plainBody) == 0 // b47 patch: was under 80 characters
			}
		}
		return false
	},
}

func b47DevMatchesModePrefilter(mode, rawHTML, probeLower, urlLower string) bool {
	switch mode {
	case "bugzilla_html":
		return strings.Contains(urlLower, "show_bug.cgi") ||
			strings.Contains(urlLower, "bugzilla") ||
			strings.Contains(probeLower, "bugzilla") ||
			strings.Contains(probeLower, "short_desc_nonedit_display") ||
			strings.Contains(probeLower, "bz_comment")
	case "vscode_marketplace_html":
		return strings.Contains(urlLower, "marketplace.visualstudio.com") ||
			strings.Contains(probeLower, "vss-extension") ||
			strings.Contains(probeLower, "jicontent") ||
			strings.Contains(probeLower, "visual studio marketplace")
	case "chrome_web_store_html":
		if strings.Contains(urlLower, "chromewebstore.google.com") ||
			strings.Contains(probeLower, "chromewebstoreconsumerfeui") ||
			strings.Contains(probeLower, "af_initdatacallback") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "af_initdatacallback") >= 0 ||
				indexFoldASCIIExtract(tail, "chromewebstoreconsumerfeui") >= 0
		}
		return false
	case "puppet_forge_html":
		return strings.Contains(urlLower, "forge.puppet.com") ||
			(strings.Contains(probeLower, "__next_data__") &&
				(strings.Contains(probeLower, "puppet") || strings.Contains(probeLower, "pageprops")))
	case "bundle_packagephobia_html":
		return strings.Contains(urlLower, "bundlephobia.com") ||
			strings.Contains(urlLower, "packagephobia.com") ||
			strings.Contains(probeLower, "bundlephobia") ||
			strings.Contains(probeLower, "packagephobia") ||
			strings.Contains(probeLower, "vercel security checkpoint")
	default:
		return false
	}
}

func b47DevExtractBugzillaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b47DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	shortDesc := b47DevBugzillaSummary(doc)
	title := b47DevFirstNonEmpty(shortDesc, b47DocTitle(doc, rawHTML, &b47DevTitleOpts, true, false))
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	status := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("#static_bug_status")), 80)
	if status == "" { // b47 patch: the status always comes first
		status = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "twitter:data1"), 80)
	}
	product := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("#field_container_product")), 160)
	component := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("#field_container_component")), 160)

	var bullets []string
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if product != "" {
		bullets = append(bullets, "- **Product**: "+escapeDeclMarkdownBrackets(product))
	}
	if component != "" {
		bullets = append(bullets, "- **Component**: "+escapeDeclMarkdownBrackets(component))
	}

	var comments []string
	for i, cEl := range doc.Select(".bz_comment_text, pre.bz_comment_text", 8) {
		txt := SanitizeSchemaPlainField(waveCommonCleanText(cEl.Text()), 4000) // b47 patch: was 1200
		if txt != "" {
			comments = append(comments, fmt.Sprintf("### Comment %d\n\n%s", i, escapeDeclPlainTextPreservingNewlines(txt)))
		}
	}

	if len(bullets) == 0 && len(comments) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
	}
	blocks = append(blocks, comments...)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

func b47DevExtractVSCodeMarketplaceHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var title, publisher, itemID, ver, desc string
	if m := b47DevRxVSSExtScript.FindStringSubmatch(rawHTML); len(m) >= 2 {
		if parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(m[1]))); ok {
			if obj, okObj := parsed.(map[string]any); okObj {
				extName := b47DevPlain(obj["extensionName"], 120)
				pubName := b47DevPlain(obj["publisherName"], 120)
				if pubName == "" {
					if pm := b47DevNestedMap(obj, "publisher"); pm != nil {
						pubName = b47DevPlain(pm["publisherName"], 120)
						publisher = b47DevFirstNonEmpty(b47DevPlain(pm["displayName"], 120), pubName)
					}
				}
				if pubName != "" && extName != "" {
					itemID = pubName + "." + extName
				}
				title = b47DevPlain(obj["displayName"], 180)
				desc = b47DevPlain(obj["shortDescription"], 800)
				if vers, okV := obj["versions"].([]any); okV && len(vers) > 0 {
					if vm, okVM := vers[0].(map[string]any); okVM {
						ver = b47DevValidVersion(b47DevStringVal(vm["version"]))
					}
				}
			}
		}
	}
	doc := ParseHTMLDoc(rawHTML, b47DevMaxHTMLBytes)
	if title == "" {
		title = b47DocTitle(doc, rawHTML, &b47DevTitleOpts, true, false)
	}
	if title == "" {
		return nil
	}
	if desc == "" {
		desc = waveCommonExtractMetaDesc(rawHTML)
	}
	if publisher == "" && doc != nil {
		publisher = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".ux-item-publisher, .publisher-name")), 120)
	}
	var bodyMD string
	if doc != nil {
		bodyMD = b47DevFragToMD(doc.HTML("#overview, .ux-item-details"), baseURL)
	}
	if desc == "" && bodyMD == "" && itemID == "" {
		return nil
	}
	var bullets []string
	if itemID != "" {
		bullets = append(bullets, "- **Item Name**: `"+itemID+"`")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher)) // b47 patch
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc)) // b47 patch
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	}
	rec := map[string]any{"title": title}
	if itemID != "" {
		rec["itemName"] = itemID
	}
	if ver != "" {
		rec["version"] = ver
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      publisher,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

func b47DevExtractCWSHTML(rawHTML, _ string, baseURL, extractorID string) *DeclarativePostFetchResult {
	// CWS HTML places <title>, <h1>, and AF_initDataCallback past byte 262144 (~844 KB - 1.63 MB total).
	// Search using bounded SIMD-accelerated index scans without full-doc lowercasing or full-doc regexes.
	ogTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 600)
	if ogDesc == "" {
		ogDesc = SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "description"), 600)
	}
	var rawTitle string // b47 patch: the title is decoded once, like the heading
	if _, rest, ok := strings.Cut(rawHTML, "<title>"); ok {
		rest, _, _ = strings.Cut(rest, "</title>")
		if utf8.RuneCountInString(rest) <= 1000 {
			rawTitle = SanitizeSchemaPlainField(rest, 240)
		}
	}
	rawTitle = strings.TrimSpace(strings.TrimSuffix(rawTitle, "- Chrome Web Store"))
	var h1Text string
	if idx := indexFoldASCIIExtract(rawHTML, "<h1"); idx >= 0 {
		end := strings.IndexByte(rawHTML[idx:], '>')
		if end > 0 {
			rest := rawHTML[idx+end+1:]
			if closeIdx := indexFoldASCIIExtract(rest, "</h1>"); closeIdx > 0 && closeIdx < 1024 {
				h1Text = SanitizeSchemaPlainField(waveCommonCleanText(rest[:closeIdx]), 240)
			}
		}
	}
	title := b47DevFirstNonEmpty(h1Text, ogTitle, rawTitle)
	if title == "" || waveCommonIsGenericTitle(title, &b47DevTitleOpts) || waveCommonIsNegativeTitle(title, &b47DevTitleOpts) {
		return nil
	}

	users := b47DevFindCWSUsersBounded(rawHTML)
	ver := b47DevFindCWSVersionBounded(rawHTML)

	if ogDesc == "" && ver == "" && users == "" {
		return nil // b47 patch: a title alone is not a card
	}
	var bullets []string
	bullets = append(bullets, "- **Store**: Chrome Web Store")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if users != "" {
		bullets = append(bullets, "- **Users**: "+users+"+")
	}
	if canonical := SanitizeSchemaHTTPSURL(baseURL, baseURL); canonical != "" {
		bullets = append(bullets, "- **URL**: "+canonical)
	}

	blocks := []string{"# " + escapeUnescapedMarkdownBracketsGo(title), strings.Join(bullets, "\n")}
	if ogDesc != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclPlainTextPreservingNewlines(ogDesc)) // b47 patch
	}
	rec := map[string]any{"name": title, "store": "chrome-web-store"}
	if ver != "" {
		rec["version"] = ver
	}
	if users != "" {
		rec["users"] = users
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: ogDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

var b47DevNegShellOpts = waveNegativeShellOpts{
	CheckOGURL404:    true,
	SPAShellMaxBytes: -1,
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
	},
	Title: b47DevTitleOpts,
	HardBodyMarkers: []string{
		"just a moment...", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"your support id is", "geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"packagenotfounderror", "whoops, we couldn't find that page",
		"no project found", "you are not authorized to access bug",
		"invalid bug id", "issue does not exist", "you can't view this issue",
		`id="login-form"`, "log in to jira",
		"the extension could not be found", "this item is no longer available",
		"item not available", "plugin not found", "module not found",
	},
	CustomCheck: func(mode, rawHTML, probeLower, _ string, title string, _ bool) bool {
		if mode == "chrome_web_store_html" && len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			if indexFoldASCIIExtract(tail, "this item is no longer available") >= 0 ||
				indexFoldASCIIExtract(tail, "item not available") >= 0 ||
				indexFoldASCIIExtract(tail, "the extension could not be found") >= 0 {
				return true
			}
		}
		rawLower := probeLower
		if mode != "chrome_web_store_html" && len(rawHTML) > len(probeLower) {
			rawLower = asciiLowerExtractString(rawHTML)
		}
		hasRealBodyMarkers := hasJSONLDScriptToken(rawLower) ||
			strings.Contains(rawLower, "<h1") ||
			strings.Contains(rawLower, "<article") ||
			strings.Contains(rawLower, "<table") ||
			strings.Contains(rawLower, "__next_data__") ||
			(mode == "chrome_web_store_html" && len(rawHTML) > 65536 && indexFoldASCIIExtract(rawHTML[65536:], "<h1") >= 0)
		if mode != "artifact_hub_html" {
			if (strings.Contains(rawLower, "<app-root></app-root>") || strings.Contains(rawLower, "<gr-app")) && !hasRealBodyMarkers {
				return true
			}
			if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && !hasRealBodyMarkers {
				return true
			}
		} else if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && (strings.TrimSpace(title) == "" || waveCommonIsGenericTitle(title, &b47DevTitleOpts)) {
			return true
		}
		return false
	},
}

const b47MediaMaxHTMLBytes = 2 * 1024 * 1024

var b47MediaTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"release not found", "item currently unavailable",
	},
	ExtraGenericTitles: []string{
		"welcome to steam", "search", "login", "log in", "signin", "sign in",
		"the movie database (tmdb)", "imdb datasets", "tvmaze", "musicbrainz",
		"discogs", "podcast index", "spotify", "setlist.fm", "last.fm", "igdb",
		"bandcamp", "genius", "azlyrics", "musixmatch", "songmeanings",
	},
}

func b47MediaPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(waveCommonCleanText(b47MediaStringVal(v)), maxLen)
}

func b47MediaNameField(v any, maxLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(waveCommonCleanText(tv), maxLen)
	case map[string]any:
		return b47MediaPlain(tv["name"], maxLen)
	case []any:
		var names []string
		for _, el := range tv {
			if _, nested := el.([]any); nested {
				continue // b47 patch: no list inside a list
			}
			if n := b47MediaNameField(el, maxLen); n != "" {
				names = append(names, n)
			}
			if len(names) >= 8 {
				break
			}
		}
		return strings.Join(names, ", ")
	}
	return ""
}

func b47MediaNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func b47MediaFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

const b47MediaMaxRecords = 25

func b47SocialFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

var b47SocialTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"event not found", "note not found",
		"post not found", "profile not found", "user not found",
		"content isn't available", "content isnt available",
	},
	ExtraGenericTitles: []string{
		"search", "login", "log in", "signin", "sign in", "signup", "sign up",
		"threads", "threads \u2022 log in", "threads | log in", "threads - log in",
		"threads \u2022 login", "threads | login", "threads - login",
		"tumblr", "farcaster", "producthunt", "product hunt", "substack", "patreon", "njump",
	},
}

func b47SocialPlain(v any, maxLen int) string {
	s := b47Scalar(v) // b47 patch
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return SanitizeSchemaPlainField(s, maxLen)
}

func b47SocialAddLink(links *[]string, seen map[string]bool, raw, baseURL string) {
	u := b46URL(raw, baseURL) // b47 patch: the shared link gate
	if u == "" || seen[u] {
		return
	}
	seen[u] = true
	*links = append(*links, u)
}

const b47SocialStdHTMLMaxBytes = 1 * 1024 * 1024

var b47SocialRxPHSuffix = newLazyRegexp(`(?i)\s*[-|]\s*Product Hunt\s*$`)

const b47DevMaxHTMLBytes = 2 * 1024 * 1024

func b47DevBugzillaSummary(doc *HTMLDoc) string {
	for _, sel := range []string{"#short_desc_nonedit_display, #summary-val", "span#field-value-short_desc", "#field-value-short_desc", "h1"} {
		txt := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(sel)), 240)
		if txt != "" && !strings.EqualFold(txt, "Bugzilla") {
			return txt
		}
	}
	return ""
}

func b47DevFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

var b47DevTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"item not available",
		"extension not found", "module not found", "plugin not found",
	},
	ExtraGenericTitles: []string{
		"bugzilla", "search", "bitbucket", "artifact hub", "chrome web store",
		"visual studio marketplace", "wordpress plugins", "puppet forge",
	},
	ExtraGenericTitlePrefixes: []string{
		"can i use... support tables", "can i use...support tables",
	},
}

var b47DevRxVSSExtScript = newLazyRegexp(`(?is)<script\b[^>]*\bclass\s*=\s*["'][^"']*vss-extension[^"']*["'][^>]*>(.*?)</script>`)

func b47DevPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(b47DevStringVal(v), maxLen)
}

func b47DevNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func b47DevValidVersion(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if b47DevRxVersion.MatchString(s) {
		return s
	}
	return ""
}

func b47DevStringVal(v any) string {
	return b47Scalar(v) // b47 patch
}

func b47DevFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func b47DevFindCWSUsersBounded(rawHTML string) string {
	searchFrom := 0
	for tries := 0; tries < 8 && searchFrom < len(rawHTML); tries++ {
		rel := indexFoldASCIIExtract(rawHTML[searchFrom:], " users")
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		wStart := idx - 24
		if wStart < 0 {
			wStart = 0
		}
		wEnd := idx + 12
		if wEnd > len(rawHTML) {
			wEnd = len(rawHTML)
		}
		if um := b47DevRxCWSUsers.FindStringSubmatch(rawHTML[wStart:wEnd]); len(um) >= 2 {
			return SanitizeSchemaPlainField(um[1], 32)
		}
		searchFrom = idx + 6
	}
	return ""
}

func b47DevFindCWSVersionBounded(rawHTML string) string {
	searchFrom := 0
	for tries := 0; tries < 512 && searchFrom < len(rawHTML); tries++ {
		rel := indexFoldASCIIExtract(rawHTML[searchFrom:], "version")
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		after := idx + 7
		for after < len(rawHTML) && after < idx+24 && (rawHTML[after] == ' ' || rawHTML[after] == '\t' || rawHTML[after] == '\n' || rawHTML[after] == '\r') {
			after++
		}
		if after+1 < len(rawHTML) && rawHTML[after] == '<' && rawHTML[after+1] == '/' {
			wEnd := idx + 128
			if wEnd > len(rawHTML) {
				wEnd = len(rawHTML)
			}
			if vm := b47DevRxCWSVersion.FindStringSubmatch(rawHTML[idx:wEnd]); len(vm) >= 2 {
				if ver := b47DevValidVersion(vm[1]); ver != "" {
					return ver
				}
			}
		}
		searchFrom = idx + 7
	}
	return ""
}

func b47MediaStringVal(v any) string {
	return b47Scalar(v) // b47 patch
}

var b47DevRxVersion = newLazyRegexp(`^[vV]?\d+(?:\.\d+){0,3}(?:[-+_][0-9A-Za-z._-]+)?$`)

var b47DevRxCWSUsers = newLazyRegexp(`>\s*([0-9][0-9,]{1,12})\+?\s+users\b`) // b47 patch: a count in its own element, not one quoted in the description

var b47DevRxCWSVersion = newLazyRegexp(`(?i)Version\s*</[^>]+>\s*<[^>]+>\s*([0-9][0-9A-Za-z._+-]{0,32})`)

// The next two helpers are gone from the package; the frozen formatters of older batches still use them.

func wave3MediaJoinNamesArray(arr []any, key string, limit int) []string {
	var out []string
	seen := make(map[string]bool)
	for _, el := range arr {
		if len(out) >= limit {
			break
		}
		switch tv := el.(type) {
		case string:
			if s := SanitizeSchemaPlainField(waveCommonCleanText(tv), 100); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		case map[string]any:
			if s := wave3MediaPlain(tv[key], 100); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func wave3SocialFormatEpochUTC(sec int64) string {
	if sec <= 0 || sec > 4102444800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}
