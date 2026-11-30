package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"strconv"
	"strings"
)

const (
	wave3MediaMaxHTMLBytes = 2 * 1024 * 1024
	wave3MediaMaxJSONBytes = 4 * 1024 * 1024
	wave3MediaMaxTextBytes = 4 * 1024 * 1024
	wave3MediaMaxRecords   = 25
)

var (
	wave3MediaRxNotFoundTitle   = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|forbidden|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|verifying\s+your\s+browser|security\s+check|blocked|release\s+not\s+found|item\s+currently\s+unavailable)(?:\b|$)`)
	wave3MediaRxMaintTitle      = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3MediaRxErrorTitle      = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|whitelabel\s+error\s+page|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3MediaRxGenericTitle    = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|welcome\s+to\s+steam|search|log\s*in|sign\s*in|the\s+movie\s+database\s*\(tmdb\)|imdb\s+datasets|tvmaze|musicbrainz|discogs|podcast\s+index|spotify|setlist\.fm|last\.fm|igdb|bandcamp|genius|azlyrics|musixmatch|songmeanings)$`)
	wave3MediaRxHTMLTag         = newLazyRegexp(`<[^>]+>`)
	wave3MediaRxBRTag           = newLazyRegexp(`(?i)<br\s*/?>`)
	wave3MediaRxBlockEndTag     = newLazyRegexp(`(?i)</(?:p|div|li|h[1-6]|tr)>`)
	wave3MediaRxSpace           = newLazyRegexp(`[ \t\r\n]+`)
	wave3MediaRxHorizSpace      = newLazyRegexp(`[ \t]+`)
	wave3MediaRxMultiNewline    = newLazyRegexp(`\n{3,}`)
	wave3MediaRxTitleTag        = newLazyRegexp(`(?is)<title\b[^>]*>(.*?)</title>`)
	wave3MediaRxMetaTag         = newLazyRegexp(`(?is)<meta\b[^>]*>`)
	wave3MediaRxNextData        = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3MediaRxDataTralbumDbl  = newLazyRegexp(`(?is)\bdata-tralbum\s*=\s*"([^"]*)"`)
	wave3MediaRxDataTralbumSgl  = newLazyRegexp(`(?is)\bdata-tralbum\s*=\s*'([^']*)'`)
	wave3MediaRxAZLyricsComment = newLazyRegexp(`(?is)(?:<div\b[^>]*>\s*<!--\s*Usage\s+of\s+azlyrics\.com\s+content[^>]*-->(.*?)</div>|<!--\s*Usage\s+of\s+azlyrics\.com\s+content[^>]*-->\s*<div\b[^>]*>(.*?)</div>)`)
	wave3MediaRxPreloadedDirect = newLazyRegexp(`(?is)window\.__PRELOADED_STATE__\s*=\s*(\{.*?\})\s*;?\s*</script>`)
	wave3MediaRxPreloadedParse  = newLazyRegexp(`(?is)window\.__PRELOADED_STATE__\s*=\s*JSON\.parse\(\s*('(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*")\s*\)`)
	wave3MediaRxGeniusTitleDash = newLazyRegexp(`(?i)\s+lyrics\s*(?:\|\s*genius(?:\s+lyrics)?.*)?$`)
	wave3MediaRxAZTitleClean    = newLazyRegexp(`(?i)\s+lyrics\s*(?:\|\s*azlyrics\.com.*)?$`)
	wave3MediaRxImdbGZLink      = newLazyRegexp(`https?://datasets\.imdbws\.com/[A-Za-z0-9._-]+\.tsv\.gz`)
)

// registerBuiltinHTMLModesWave3MediaLyrics registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3MediaLyrics() {
	registerWave3MediaLyricsHTMLModes()
}

// RegisterWave3MediaLyricsHTMLModes registers all Category R Media & Entertainment / Lyrics HTML modes lazily.
func RegisterWave3MediaLyricsHTMLModes() {
	registerWave3MediaLyricsHTMLModes()
}

func registerWave3MediaLyricsHTMLModes() {
	for _, mode := range []string{
		"tmdb_html",
		"imdb_datasets_html",
		"tvmaze_html",
		"musicbrainz_html",
		"discogs_html",
		"podcast_index_html",
		"spotify_html",
		"setlist_lastfm_html",
		"steam_store_html",
		"igdb_html",
		"bandcamp_html",
		"genius_lyrics_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3MediaLyricsRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3MediaLyricsHTMLMode reports whether mode is one of the 12 Category R HTML modes (#375-#386).
func IsWave3MediaLyricsHTMLMode(mode string) bool {
	switch mode {
	case "tmdb_html",
		"imdb_datasets_html",
		"tvmaze_html",
		"musicbrainz_html",
		"discogs_html",
		"podcast_index_html",
		"spotify_html",
		"setlist_lastfm_html",
		"steam_store_html",
		"igdb_html",
		"bandcamp_html",
		"genius_lyrics_html":
		return true
	default:
		return false
	}
}

// IsWave3MediaLyricsJSONMode reports whether mode is one of the Category R JSON formatters.
func IsWave3MediaLyricsJSONMode(mode string) bool {
	switch mode {
	case "tmdb_json",
		"tvmaze_json",
		"musicbrainz_json",
		"coverart_archive_json",
		"discogs_json",
		"podcast_index_json",
		"spotify_api_json",
		"spotify_oembed_json",
		"setlist_fm_json",
		"lastfm_json",
		"steam_store_json",
		"igdb_json":
		return true
	default:
		return false
	}
}

// IsWave3MediaLyricsTextMode reports whether mode is handled by Category R text formatters (`imdb_datasets_tsv`).
func IsWave3MediaLyricsTextMode(mode string) bool {
	return mode == "imdb_datasets_tsv"
}

func wave3MediaDefaultExtractorID(mode string) string {
	switch mode {
	case "tmdb_html", "tmdb_json":
		return "tmdb"
	case "imdb_datasets_html", "imdb_datasets_tsv":
		return "imdb-datasets"
	case "tvmaze_html", "tvmaze_json":
		return "tvmaze"
	case "musicbrainz_html", "musicbrainz_json", "coverart_archive_json":
		return "musicbrainz-coverart"
	case "discogs_html", "discogs_json":
		return "discogs"
	case "podcast_index_html", "podcast_index_json":
		return "podcast-index"
	case "spotify_html", "spotify_api_json", "spotify_oembed_json":
		return "spotify-web-api"
	case "setlist_lastfm_html", "setlist_fm_json", "lastfm_json":
		return "setlist-lastfm"
	case "steam_store_html", "steam_store_json":
		return "steam-store"
	case "igdb_html", "igdb_json":
		return "igdb"
	case "bandcamp_html":
		return "bandcamp"
	case "genius_lyrics_html":
		return "genius-lyrics"
	default:
		return ""
	}
}

// Wave3MediaLyricsRunHTML executes a Category R HTML extractor and returns DeclarativePostFetchResult.
func Wave3MediaLyricsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3MediaLyricsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3MediaMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3MediaMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	if !wave3MediaMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3MediaHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3MediaDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "tmdb_html":
		res = wave3MediaExtractTMDBHTML(rawHTML, baseURL, extractorID)
	case "imdb_datasets_html":
		res = wave3MediaExtractIMDbDatasetsHTML(rawHTML, baseURL, extractorID)
	case "tvmaze_html":
		res = wave3MediaExtractTVmazeHTML(rawHTML, baseURL, extractorID)
	case "musicbrainz_html":
		res = wave3MediaExtractMusicBrainzHTML(rawHTML, baseURL, extractorID)
	case "discogs_html":
		res = wave3MediaExtractDiscogsHTML(rawHTML, baseURL, extractorID)
	case "podcast_index_html":
		res = wave3MediaExtractPodcastIndexHTML(rawHTML, baseURL, extractorID)
	case "spotify_html":
		res = wave3MediaExtractSpotifyHTML(rawHTML, baseURL, extractorID)
	case "setlist_lastfm_html":
		res = wave3MediaExtractSetlistLastfmHTML(rawHTML, baseURL, urlLower, extractorID)
	case "steam_store_html":
		res = wave3MediaExtractSteamStoreHTML(rawHTML, baseURL, extractorID)
	case "igdb_html":
		res = wave3MediaExtractIGDBHTML(rawHTML, baseURL, extractorID)
	case "bandcamp_html":
		res = wave3MediaExtractBandcampHTML(rawHTML, baseURL, extractorID)
	case "genius_lyrics_html":
		res = wave3MediaExtractGeniusLyricsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3MediaFinalizePostFetch(res)
}

// RunWave3MediaLyricsHTMLMode executes a Category R HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3MediaLyricsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3MediaLyricsRunHTML(mode, rawHTML, baseURL, wave3MediaDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3MediaLyricsJSONDoc formats a Category R JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3MediaLyricsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3MediaLyricsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3MediaMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	if obj, isObj := parsed.(map[string]any); isObj && wave3MediaIsGenericJSONError(obj) {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "tmdb_json":
		doc, handled = wave3MediaFormatTMDBJSON(parsed, origURL)
	case "tvmaze_json":
		doc, handled = wave3MediaFormatTVmazeJSON(parsed, origURL)
	case "musicbrainz_json":
		doc, handled = wave3MediaFormatMusicBrainzJSON(parsed, origURL)
	case "coverart_archive_json":
		doc, handled = wave3MediaFormatCoverArtJSON(parsed, origURL)
	case "discogs_json":
		doc, handled = wave3MediaFormatDiscogsJSON(parsed, origURL)
	case "podcast_index_json":
		doc, handled = wave3MediaFormatPodcastIndexJSON(parsed, origURL)
	case "spotify_api_json":
		doc, handled = wave3MediaFormatSpotifyAPIJSON(parsed, origURL)
	case "spotify_oembed_json":
		doc, handled = wave3MediaFormatSpotifyOEmbedJSON(parsed, origURL)
	case "setlist_fm_json":
		doc, handled = wave3MediaFormatSetlistFmJSON(parsed, origURL)
	case "lastfm_json":
		doc, handled = wave3MediaFormatLastfmJSON(parsed, origURL)
	case "steam_store_json":
		doc, handled = wave3MediaFormatSteamStoreJSON(parsed, origURL)
	case "igdb_json":
		doc, handled = wave3MediaFormatIGDBJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3MediaFinalizeDoc(doc), true
}

// FormatWave3MediaLyricsJSONMode formats a Category R JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3MediaLyricsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3MediaLyricsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3MediaLyricsTextDoc formats a Category R text twin payload (`imdb_datasets_tsv`).
func FormatWave3MediaLyricsTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3MediaLyricsTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3MediaMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3MediaMaxTextBytes)
	}
	doc, ok := wave3MediaFormatIMDbDatasetsTSV(rawBody, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3MediaFinalizeDoc(doc), true
}

// FormatWave3MediaLyricsTextMode formats a Category R text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3MediaLyricsTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3MediaLyricsTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3MediaMatchesModePrefilter(mode, probeLower, urlLower string) bool {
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
	case "tvmaze_html":
		return strings.Contains(urlLower, "tvmaze.com") ||
			strings.Contains(probeLower, "tvmaze") ||
			strings.Contains(probeLower, "general-info-panel") ||
			strings.Contains(probeLower, "application/ld+json")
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
	case "steam_store_html":
		return strings.Contains(urlLower, "store.steampowered.com") ||
			strings.Contains(probeLower, "apphubappname") ||
			strings.Contains(probeLower, "game_description_snippet") ||
			strings.Contains(probeLower, "steampowered")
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

func wave3MediaIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "error=true") ||
		strings.Contains(urlLower, "error=1") {
		return true
	}
	pathOnly := urlLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/") ||
		strings.Contains(pathOnly, "/agecheck")
}

func wave3MediaIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3MediaRxNotFoundTitle.MatchString(t) ||
		wave3MediaRxMaintTitle.MatchString(t) ||
		wave3MediaRxErrorTitle.MatchString(t)
}

func wave3MediaIsGenericTitle(title string) bool {
	return wave3MediaRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3MediaContainsASCIIFold(haystack, needleLower string) bool {
	n := len(needleLower)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		matched := true
		for j := 0; j < n; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 32
			}
			if hc != needleLower[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func wave3MediaExtractTitleBounded(rawHTML string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if !wave3MediaContainsASCIIFold(head, "<title") {
		return ""
	}
	if m := wave3MediaRxTitleTag.FindStringSubmatch(head); len(m) >= 2 {
		return wave3MediaCleanText(m[1])
	}
	return ""
}

func wave3MediaExtractMetaBounded(rawHTML, targetKey string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if !wave3MediaContainsASCIIFold(head, "<meta") || !wave3MediaContainsASCIIFold(head, strings.ToLower(targetKey)) {
		return ""
	}
	for _, tag := range wave3MediaRxMetaTag.FindAllString(head, 90) {
		attrs := parseHTMLTagAttrsGo(tag)
		k := strings.ToLower(wave3MediaFirstNonEmpty(attrs["property"], attrs["name"]))
		if strings.EqualFold(k, targetKey) {
			if c := strings.TrimSpace(attrs["content"]); c != "" {
				return stdhtml.UnescapeString(c)
			}
		}
	}
	return ""
}

func wave3MediaHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3MediaIsNegativeURL(urlLower) {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-mitigated",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"checking your browser",
		"verifying your browser",
		"/__meb_verify",
		"/_fs-ch-",
		"fastly client challenge",
		"errors.edgesuite.net",
		"error from cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"the requested url was rejected",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"vercel security checkpoint",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
		"site maintenance",
		"whitelabel error page",
		"oops! we can't find the page",
		"we couldn't find that",
		"sorry, that something isn't here",
		"<error><code",
		"<code\x3enosuchkey",
		"app_agegate",
		"please enter your birth date to continue",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}

	title := wave3MediaExtractTitleBounded(rawHTML)
	if wave3MediaIsNegativeTitle(title) {
		return true
	}
	if mode == "steam_store_html" && strings.EqualFold(strings.TrimSpace(title), "Welcome to Steam") {
		return true
	}
	if mode == "genius_lyrics_html" && strings.EqualFold(strings.TrimSpace(title), "Genius") {
		if !strings.Contains(probeLower, "data-lyrics-container") && !strings.Contains(probeLower, "__preloaded_state__") &&
			!wave3MediaContainsASCIIFold(rawHTML, "data-lyrics-container") && !wave3MediaContainsASCIIFold(rawHTML, "__preloaded_state__") {
			return true
		}
	}
	if canon := strings.ToLower(wave3MediaExtractMetaBounded(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}

	rawLower := probeLower
	if len(rawHTML) > len(probeLower) && len(rawHTML) <= 256*1024 {
		rawLower = asciiLowerExtractString(rawHTML)
	}
	hasRichMarkers := hasJSONLDScriptToken(rawLower) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "__next_data__") ||
		strings.Contains(rawLower, "__preloaded_state__") ||
		strings.Contains(rawLower, "data-lyrics-container") ||
		strings.Contains(rawLower, "azlyrics.com content") ||
		strings.Contains(rawLower, "editlyricsbody") ||
		strings.Contains(rawLower, "mxm-lyrics") ||
		strings.Contains(rawLower, "data-tralbum") ||
		strings.Contains(rawLower, "setlistheadline") ||
		strings.Contains(rawLower, "apphubappname")
	if !hasRichMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRichMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0 ||
			indexFoldASCIIExtract(tail, "data-lyrics-container") >= 0 ||
			indexFoldASCIIExtract(tail, "data-tralbum") >= 0 ||
			indexFoldASCIIExtract(tail, "azlyrics.com content") >= 0
	}
	if (strings.Contains(probeLower, "challenge-platform") || strings.Contains(probeLower, "cf-turnstile")) &&
		len(rawHTML) < 16384 && !hasRichMarkers {
		return true
	}
	if (wave3HasEmptyRootDivShell(rawHTML, probeLower, true) ||
		strings.Contains(rawLower, `<div id="main"></div>`) ||
		strings.Contains(rawLower, `<div id="application"></div>`)) && !hasRichMarkers {
		return true
	}
	return false
}

func wave3MediaIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	if succNum, ok := wave3MediaFloatVal(obj["success"]); ok && succNum == 0 {
		return true
	}
	if statusStr, ok := obj["status"].(string); ok && strings.EqualFold(strings.TrimSpace(statusStr), "false") {
		return true
	}
	if statusBool, ok := obj["status"].(bool); ok && !statusBool {
		return true
	}
	if errFlag, ok := obj["error"].(bool); ok && errFlag {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case float64, int, int64, json.Number:
				if f, ok := wave3MediaFloatVal(tv); ok && f != 0 {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, k := range []string{"code", "error_code", "statusCode", "status_code", "status"} {
		if f, ok := wave3MediaFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if sc, ok := wave3MediaFloatVal(obj["status_code"]); ok && (sc == 7 || sc == 34 || sc == 6 || sc >= 400) {
		return true
	}
	for _, mk := range []string{"message", "status_message", "detail", "description"} {
		if msg := wave3MediaPlain(obj[mk], 240); msg != "" && len(obj) <= 5 {
			lm := strings.ToLower(msg)
			if strings.Contains(lm, "not found") ||
				strings.Contains(lm, "unauthorized") ||
				strings.Contains(lm, "invalid api key") ||
				strings.Contains(lm, "authorization header") ||
				strings.Contains(lm, "must authenticate") ||
				strings.Contains(lm, "forbidden") ||
				strings.Contains(lm, "does not exist") {
				return true
			}
		}
	}
	return false
}

func wave3MediaIntPtr(n int) *int    { return &n }
func wave3MediaBoolPtr(b bool) *bool { return &b }

func wave3MediaFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3MediaMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3MediaIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3MediaMaxRecords]
		doc.Returned = wave3MediaIntPtr(len(doc.Records))
		doc.Truncated = wave3MediaBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3MediaFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3MediaMaxRecords {
		if res.Total == nil {
			res.Total = wave3MediaIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3MediaMaxRecords]
		res.Returned = wave3MediaIntPtr(len(res.Records))
		res.Truncated = wave3MediaBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3MediaCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3MediaRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3MediaRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3MediaRxSpace.ReplaceAllString(s, " "))
}

func wave3MediaHTMLToLines(frag string) string {
	if frag == "" {
		return ""
	}
	s := strings.ReplaceAll(frag, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = wave3MediaRxBRTag.ReplaceAllString(s, "\n")
	s = wave3MediaRxBlockEndTag.ReplaceAllString(s, "\n")
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3MediaRxHTMLTag.ReplaceAllString(s, "")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	prevBlank := false
	for _, ln := range lines {
		ln = strings.TrimSpace(wave3MediaRxHorizSpace.ReplaceAllString(ln, " "))
		if ln == "" {
			if len(cleaned) > 0 && !prevBlank {
				cleaned = append(cleaned, "")
				prevBlank = true
			}
			continue
		}
		cleaned = append(cleaned, ln)
		prevBlank = false
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	out := strings.Join(cleaned, "\n")
	return wave3MediaRxMultiNewline.ReplaceAllString(out, "\n\n")
}

func wave3MediaStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3MediaFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(tv), "$"), ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3MediaPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3MediaCleanText(wave3MediaStringVal(v)), maxLen)
}

func wave3MediaFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3MediaAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3MediaNestedMap(obj map[string]any, keys ...string) map[string]any {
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

func wave3MediaExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text("h1")), 240); h1 != "" && !wave3MediaIsGenericTitle(h1) && !wave3MediaIsNegativeTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "og:title"), 240); og != "" && !wave3MediaIsGenericTitle(og) && !wave3MediaIsNegativeTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(wave3MediaExtractTitleBounded(rawHTML), 240); t != "" && !wave3MediaIsGenericTitle(t) && !wave3MediaIsNegativeTitle(t) {
		return t
	}
	return ""
}

func wave3MediaExtractMetaDesc(rawHTML string) string {
	return wave3MediaFirstNonEmpty(
		SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "description"), 600),
	)
}

func wave3MediaHasSchemaType(obj map[string]any, wanted ...string) bool {
	if obj == nil {
		return false
	}
	check := func(s string) bool {
		low := strings.ToLower(strings.TrimSpace(s))
		if idx := strings.LastIndexByte(low, '/'); idx >= 0 {
			low = low[idx+1:]
		}
		for _, w := range wanted {
			if low == strings.ToLower(w) {
				return true
			}
		}
		return false
	}
	switch t := obj["@type"].(type) {
	case string:
		return check(t)
	case []any:
		for _, it := range t {
			if s, ok := it.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

func wave3MediaNameField(v any, maxLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(wave3MediaCleanText(tv), maxLen)
	case map[string]any:
		return wave3MediaPlain(tv["name"], maxLen)
	case []any:
		var names []string
		for _, el := range tv {
			if n := wave3MediaNameField(el, maxLen); n != "" {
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

func wave3MediaExtractNextDataObj(rawHTML string) map[string]any {
	if !strings.Contains(rawHTML, "__NEXT_DATA__") && !wave3MediaContainsASCIIFold(rawHTML, "__next_data__") {
		return nil
	}
	m := wave3MediaRxNextData.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return nil
	}
	raw := strings.TrimSpace(m[1])
	if raw == "" || raw[0] != '{' {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(raw))
	if !ok {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func wave3MediaJoinNamesArray(arr []any, key string, limit int) []string {
	var out []string
	seen := make(map[string]bool)
	for _, el := range arr {
		if len(out) >= limit {
			break
		}
		switch tv := el.(type) {
		case string:
			if s := SanitizeSchemaPlainField(wave3MediaCleanText(tv), 100); s != "" && !seen[s] {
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

// ── #375 TMDB (`tmdb_json`, `tmdb_html`) ─────────────────────────────────────────────────────────

func wave3MediaFormatTMDBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	// Search / list results (`results[]`)
	if results, hasRes := obj["results"].([]any); hasRes {
		if len(results) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range results {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			name := wave3MediaFirstNonEmpty(wave3MediaPlain(m["title"], 200), wave3MediaPlain(m["name"], 200))
			if name == "" {
				continue
			}
			idStr := wave3MediaPlain(m["id"], 24)
			mediaType := wave3MediaFirstNonEmpty(wave3MediaPlain(m["media_type"], 32), "item")
			relDate := wave3MediaFirstNonEmpty(wave3MediaPlain(m["release_date"], 32), wave3MediaPlain(m["first_air_date"], 32))
			vote := wave3MediaPlain(m["vote_average"], 16)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(name),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
				escapeDeclMarkdownBrackets(mediaType),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(relDate), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(vote), "-"),
			})
			rec := map[string]any{"title": name}
			if idStr != "" {
				rec["id"] = idStr
			}
			if relDate != "" {
				rec["releaseDate"] = relDate
			}
			if vote != "" {
				rec["voteAverage"] = vote
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "TMDB Search Results"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "ID", "Type", "Date", "Rating"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
		}, true
	}

	title := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["title"], 240), wave3MediaPlain(obj["name"], 240))
	idStr := wave3MediaPlain(obj["id"], 24)
	if title == "" || idStr == "" {
		return nil, false
	}
	origTitle := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["original_title"], 240), wave3MediaPlain(obj["original_name"], 240))
	tagline := wave3MediaPlain(obj["tagline"], 240)
	relDate := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["release_date"], 32), wave3MediaPlain(obj["first_air_date"], 32), wave3MediaPlain(obj["birthday"], 32))
	status := wave3MediaPlain(obj["status"], 64)
	runtime := wave3MediaPlain(obj["runtime"], 24)
	if runtime == "" {
		if ert, okE := obj["episode_run_time"].([]any); okE && len(ert) > 0 {
			runtime = wave3MediaPlain(ert[0], 24)
		}
	}
	seasons := wave3MediaPlain(obj["number_of_seasons"], 16)
	episodes := wave3MediaPlain(obj["number_of_episodes"], 16)
	voteAvg := wave3MediaPlain(obj["vote_average"], 16)
	voteCnt := wave3MediaPlain(obj["vote_count"], 16)
	imdbID := wave3MediaPlain(obj["imdb_id"], 32)
	knownFor := wave3MediaPlain(obj["known_for_department"], 80)
	placeOfBirth := wave3MediaPlain(obj["place_of_birth"], 140)
	overview := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["overview"], 2000), wave3MediaPlain(obj["biography"], 2000))

	var genres []string
	if gArr, okG := obj["genres"].([]any); okG {
		genres = wave3MediaJoinNamesArray(gArr, "name", 10)
	}
	var networks []string
	if nArr, okN := obj["networks"].([]any); okN {
		networks = wave3MediaJoinNamesArray(nArr, "name", 8)
	}

	var bullets []string
	bullets = append(bullets, "- **TMDB ID**: "+escapeDeclMarkdownBrackets(idStr))
	if origTitle != "" && origTitle != title {
		bullets = append(bullets, "- **Original Title**: "+escapeDeclMarkdownBrackets(origTitle))
	}
	if tagline != "" {
		bullets = append(bullets, "- **Tagline**: "+escapeDeclMarkdownBrackets(tagline))
	}
	if relDate != "" {
		bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(relDate))
	}
	if runtime != "" {
		bullets = append(bullets, "- **Runtime**: "+escapeDeclMarkdownBrackets(runtime)+" min")
	}
	if seasons != "" {
		bullets = append(bullets, "- **Seasons / Episodes**: "+escapeDeclMarkdownBrackets(seasons)+" / "+wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(episodes), "-"))
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
	}
	if len(networks) > 0 {
		bullets = append(bullets, "- **Networks**: "+escapeDeclMarkdownBrackets(strings.Join(networks, ", ")))
	}
	if voteAvg != "" {
		ratingDisp := voteAvg
		if voteCnt != "" {
			ratingDisp += fmt.Sprintf(" (%s votes)", voteCnt)
		}
		bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(ratingDisp))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if imdbID != "" {
		bullets = append(bullets, "- **IMDb ID**: "+escapeDeclMarkdownBrackets(imdbID))
	}
	if knownFor != "" {
		bullets = append(bullets, "- **Known For**: "+escapeDeclMarkdownBrackets(knownFor))
	}
	if placeOfBirth != "" {
		bullets = append(bullets, "- **Place of Birth**: "+escapeDeclMarkdownBrackets(placeOfBirth))
	}

	var links []string
	seen := make(map[string]bool)
	if hp := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["homepage"]), origURL); hp != "" {
		wave3MediaAddLink(&links, seen, hp, origURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if overview != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclPlainTextPreservingNewlines(overview))
	}
	if parts, okP := obj["parts"].([]any); okP && len(parts) > 0 {
		var rows [][]string
		for _, rp := range parts {
			if len(rows) >= wave3MediaMaxRecords {
				break
			}
			if pm, okPM := rp.(map[string]any); okPM {
				pt := wave3MediaPlain(pm["title"], 180)
				if pt != "" {
					rows = append(rows, []string{
						escapeDeclMarkdownBrackets(pt),
						wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(wave3MediaPlain(pm["release_date"], 24)), "-"),
						wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(wave3MediaPlain(pm["vote_average"], 16)), "-"),
					})
				}
			}
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Parts\n\n"+formatDeclarativeGFMTable([]string{"Title", "Release Date", "Rating"}, rows))
		}
	}

	rec := map[string]any{
		"id":    idStr,
		"title": title,
	}
	if relDate != "" {
		rec["releaseDate"] = relDate
	}
	if len(genres) > 0 {
		rec["genres"] = genres
	}
	if voteAvg != "" {
		rec["voteAverage"] = voteAvg
	}
	if imdbID != "" {
		rec["imdbId"] = imdbID
	}
	if status != "" {
		rec["status"] = status
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(overview, 260),
		PublishedTime: relDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3MediaExtractTMDBHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var entity map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "Movie", "TVSeries", "Person", "TVEpisode") {
			entity = obj
			break
		}
	}
	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		}
		return doc
	}
	title := wave3MediaExtractTitle(nil, rawHTML)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1") || strings.Contains(rawHTML, "<h2") || strings.Contains(rawHTML, "<H2")) {
		d := ensureDoc()
		title = wave3MediaExtractTitle(d, rawHTML)
		if title == "" && d != nil {
			title = SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".title h2, section.header h2")), 240)
		}
	}
	if entity != nil {
		if n := wave3MediaPlain(entity["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" || wave3MediaIsGenericTitle(title) || wave3MediaIsNegativeTitle(title) {
		return nil
	}

	var bullets []string
	rec := map[string]any{"title": title}
	desc := wave3MediaExtractMetaDesc(rawHTML)
	relDate := ""
	var genres []string
	var rating string

	if entity != nil {
		if d := wave3MediaPlain(entity["description"], 1600); d != "" {
			desc = d
		}
		relDate = wave3MediaPlain(entity["datePublished"], 32)
		if g := wave3MediaNameField(entity["genre"], 120); g != "" {
			for _, part := range strings.Split(g, ",") {
				if p := strings.TrimSpace(part); p != "" {
					genres = append(genres, p)
				}
			}
		}
		if agg := wave3MediaNestedMap(entity, "aggregateRating"); agg != nil {
			rating = wave3MediaPlain(agg["ratingValue"], 16)
		}
	}

	if d := ensureDoc(); d != nil {
		if ov := SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".overview p, .overview")), 1600); ov != "" {
			desc = ov
		}
		if rel := SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".facts .release")), 40); rel != "" && relDate == "" {
			relDate = rel
		}
		if rt := SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".facts .runtime")), 32); rt != "" {
			bullets = append(bullets, "- **Runtime**: "+escapeDeclMarkdownBrackets(rt))
		}
		if len(genres) == 0 {
			for _, gNode := range d.Select(".facts .genres a", 8) {
				if gn := SanitizeSchemaPlainField(wave3MediaCleanText(gNode.Text()), 48); gn != "" {
					genres = append(genres, gn)
				}
			}
		}
	}

	if relDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
		rec["releaseDate"] = relDate
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
		rec["genres"] = genres
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(rating))
		rec["rating"] = rating
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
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

// ── #376 IMDb Datasets (`imdb_datasets_tsv`, `imdb_datasets_html`) ──────────────────────────────

func wave3MediaFormatIMDbDatasetsTSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	probeLen := len(trimmed)
	if probeLen > 2048 {
		probeLen = 2048
	}
	low := asciiLowerExtractString(trimmed[:probeLen])
	if strings.HasPrefix(low, "<!doctype") || strings.HasPrefix(low, "<html") ||
		strings.Contains(low, "<error><code") || strings.Contains(low, "nosuchkey") || strings.Contains(low, "accessdenied") {
		return nil, false
	}

	lines := strings.Split(trimmed, "\n")
	if len(lines) < 2 {
		return nil, false
	}
	headerLine := strings.TrimRight(lines[0], "\r")
	headers := strings.Split(headerLine, "\t")
	if len(headers) < 2 {
		return nil, false
	}
	cleanHeaders := make([]string, len(headers))
	for i, h := range headers {
		cleanHeaders[i] = SanitizeSchemaPlainField(strings.TrimSpace(h), 64)
		if cleanHeaders[i] == "" {
			cleanHeaders[i] = fmt.Sprintf("col_%d", i+1)
		}
	}

	var rows [][]string
	var recs []map[string]any
	for _, rawLine := range lines[1:] {
		if len(recs) >= wave3MediaMaxRecords {
			break
		}
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < len(cleanHeaders) {
			// Truncated final line from Range fetch — ignore partial trailing row
			continue
		}
		rowCells := make([]string, len(cleanHeaders))
		rec := map[string]any{
			"nonCommercialLicense": true,
			"license":              "IMDb Non-Commercial Datasets",
		}
		for i, hdr := range cleanHeaders {
			val := strings.TrimSpace(cols[i])
			if val == `\N` || val == "" {
				rowCells[i] = "-"
			} else {
				cleanVal := SanitizeSchemaPlainField(val, 140)
				rowCells[i] = escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(cleanVal, "-"))
				rec[hdr] = cleanVal
			}
		}
		rows = append(rows, rowCells)
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	datasetName := "IMDb Non-Commercial Dataset"
	if idx := strings.LastIndexByte(origURL, '/'); idx >= 0 && idx+1 < len(origURL) {
		filePart := origURL[idx+1:]
		if q := strings.IndexByte(filePart, '?'); q >= 0 {
			filePart = filePart[:q]
		}
		if cleanFile := SanitizeSchemaPlainField(filePart, 80); cleanFile != "" {
			datasetName = "IMDb Non-Commercial Datasets: " + cleanFile
		}
	}

	escapedHeaders := make([]string, len(cleanHeaders))
	for i, h := range cleanHeaders {
		escapedHeaders[i] = escapeDeclMarkdownBrackets(h)
	}
	notice := "- **License**: IMDb Non-Commercial Datasets (`nonCommercialLicense: true`) — Personal and non-commercial use only per IMDb Non-Commercial Datasets terms."
	md := "# " + escapeDeclMarkdownBrackets(datasetName) + "\n\n" + notice + "\n\n" + formatDeclarativeGFMTable(escapedHeaders, rows)
	return &DeclarativeFormattedDoc{
		Title:       datasetName,
		Description: "IMDb Non-Commercial Datasets TSV sample (nonCommercialLicense: true).",
		Markdown:    md,
		Records:     recs,
	}, true
}

func wave3MediaExtractIMDbDatasetsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var links []string
	seen := make(map[string]bool)
	for _, match := range wave3MediaRxImdbGZLink.FindAllString(rawHTML, 25) {
		wave3MediaAddLink(&links, seen, match, baseURL)
	}

	var recs []map[string]any
	var rows [][]string
	for _, l := range links {
		if len(recs) >= wave3MediaMaxRecords {
			break
		}
		fname := l
		if slash := strings.LastIndexByte(l, '/'); slash >= 0 && slash+1 < len(l) {
			fname = l[slash+1:]
		}
		rows = append(rows, []string{escapeDeclMarkdownBrackets(fname), l})
		recs = append(recs, map[string]any{
			"dataset":              fname,
			"url":                  l,
			"nonCommercialLicense": true,
			"license":              "IMDb Non-Commercial Datasets",
		})
	}

	nextObj := wave3MediaExtractNextDataObj(rawHTML)
	var doc *HTMLDoc
	if len(recs) == 0 {
		doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		if doc != nil {
			for _, a := range doc.Select("a[href]", 60) {
				href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), baseURL)
				if strings.Contains(href, "datasets.imdbws.com") && strings.HasSuffix(strings.ToLower(href), ".tsv.gz") {
					wave3MediaAddLink(&links, seen, href, baseURL)
					fname := href[strings.LastIndexByte(href, '/')+1:]
					rows = append(rows, []string{escapeDeclMarkdownBrackets(fname), href})
					recs = append(recs, map[string]any{
						"dataset":              fname,
						"url":                  href,
						"nonCommercialLicense": true,
						"license":              "IMDb Non-Commercial Datasets",
					})
				}
			}
		}
	}

	title := wave3MediaExtractTitle(doc, rawHTML)
	if title == "" {
		if nextObj != nil {
			if pp := wave3MediaNestedMap(nextObj, "props", "pageProps"); pp != nil {
				title = wave3MediaPlain(pp["title"], 200)
			}
		}
	}
	if len(recs) == 0 && title == "" {
		return nil
	}
	if title == "" {
		title = "IMDb Non-Commercial Datasets"
	}

	desc := wave3MediaExtractMetaDesc(rawHTML)
	if len(recs) == 0 && desc == "" && doc != nil {
		desc = SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text("main p, article p")), 600)
	}
	if len(recs) == 0 && desc == "" {
		return nil
	}
	if len(recs) == 0 {
		recs = []map[string]any{{
			"title":                title,
			"nonCommercialLicense": true,
			"license":              "IMDb Non-Commercial Datasets",
		}}
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"- **License**: IMDb Non-Commercial Datasets (`nonCommercialLicense: true`) — Personal and non-commercial use only per IMDb Non-Commercial Datasets terms.",
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Available Dataset Files\n\n"+formatDeclarativeGFMTable([]string{"File", "URL"}, rows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #377 TVmaze (`tvmaze_json`, `tvmaze_html`) ───────────────────────────────────────────────────

func wave3MediaFormatTVmazeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range arr {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := el.(map[string]any)
			if !okM {
				continue
			}
			target := m
			if showMap := wave3MediaNestedMap(m, "show"); showMap != nil {
				target = showMap
			}
			name := wave3MediaPlain(target["name"], 200)
			if name == "" {
				continue
			}
			idStr := wave3MediaPlain(target["id"], 24)
			premiered := wave3MediaFirstNonEmpty(wave3MediaPlain(target["premiered"], 32), wave3MediaPlain(target["airdate"], 32))
			status := wave3MediaPlain(target["status"], 48)
			itemURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(target["url"]), origURL)
			wave3MediaAddLink(&links, seen, itemURL, origURL)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(name),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(premiered), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(status), "-"),
			})
			rec := map[string]any{"title": name}
			if idStr != "" {
				rec["id"] = idStr
			}
			if premiered != "" {
				rec["premiered"] = premiered
			}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "TVmaze Results"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "ID", "Date", "Status"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Links:    links,
			Records:  recs,
		}, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	name := wave3MediaPlain(obj["name"], 240)
	idStr := wave3MediaPlain(obj["id"], 24)
	if name == "" || idStr == "" {
		return nil, false
	}

	showType := wave3MediaPlain(obj["type"], 64)
	lang := wave3MediaPlain(obj["language"], 48)
	status := wave3MediaPlain(obj["status"], 64)
	runtime := wave3MediaPlain(obj["runtime"], 24)
	premiered := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["premiered"], 32), wave3MediaPlain(obj["airdate"], 32))
	ended := wave3MediaPlain(obj["ended"], 32)
	summary := wave3MediaPlain(obj["summary"], 1800)
	var genres []string
	if gArr, okG := obj["genres"].([]any); okG {
		genres = wave3MediaJoinNamesArray(gArr, "name", 10)
	}
	rating := ""
	if rm := wave3MediaNestedMap(obj, "rating"); rm != nil {
		rating = wave3MediaPlain(rm["average"], 16)
	}
	network := ""
	if nm := wave3MediaNestedMap(obj, "network"); nm != nil {
		network = wave3MediaPlain(nm["name"], 100)
	} else if wc := wave3MediaNestedMap(obj, "webChannel"); wc != nil {
		network = wave3MediaPlain(wc["name"], 100)
	}
	imdbID := ""
	if ext := wave3MediaNestedMap(obj, "externals"); ext != nil {
		imdbID = wave3MediaPlain(ext["imdb"], 32)
	}

	var links []string
	seen := make(map[string]bool)
	pageURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["url"]), origURL)
	wave3MediaAddLink(&links, seen, pageURL, origURL)

	var bullets []string
	bullets = append(bullets, "- **TVmaze ID**: "+escapeDeclMarkdownBrackets(idStr))
	if showType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(showType))
	}
	if lang != "" {
		bullets = append(bullets, "- **Language**: "+escapeDeclMarkdownBrackets(lang))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if premiered != "" {
		bullets = append(bullets, "- **Premiered / Airdate**: "+escapeDeclMarkdownBrackets(premiered))
	}
	if ended != "" {
		bullets = append(bullets, "- **Ended**: "+escapeDeclMarkdownBrackets(ended))
	}
	if runtime != "" {
		bullets = append(bullets, "- **Runtime**: "+escapeDeclMarkdownBrackets(runtime)+" min")
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(rating))
	}
	if network != "" {
		bullets = append(bullets, "- **Network**: "+escapeDeclMarkdownBrackets(network))
	}
	if imdbID != "" {
		bullets = append(bullets, "- **IMDb**: "+escapeDeclMarkdownBrackets(imdbID))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(summary))
	}

	rec := map[string]any{
		"id":    idStr,
		"title": name,
	}
	if premiered != "" {
		rec["premiered"] = premiered
	}
	if status != "" {
		rec["status"] = status
	}
	if len(genres) > 0 {
		rec["genres"] = genres
	}
	if network != "" {
		rec["network"] = network
	}
	if imdbID != "" {
		rec["imdbId"] = imdbID
	}
	if pageURL != "" {
		rec["url"] = pageURL
	}

	if emb := wave3MediaNestedMap(obj, "_embedded"); emb != nil {
		if eps, okE := emb["episodes"].([]any); okE && len(eps) > 0 {
			var rows [][]string
			for _, re := range eps {
				if len(rows) >= wave3MediaMaxRecords {
					break
				}
				if em, okEM := re.(map[string]any); okEM {
					epName := wave3MediaPlain(em["name"], 160)
					if epName == "" {
						continue
					}
					sNum := wave3MediaPlain(em["season"], 8)
					eNum := wave3MediaPlain(em["number"], 8)
					air := wave3MediaPlain(em["airdate"], 24)
					code := fmt.Sprintf("S%sE%s", wave3MediaFirstNonEmpty(sNum, "?"), wave3MediaFirstNonEmpty(eNum, "?"))
					rows = append(rows, []string{escapeDeclMarkdownBrackets(code), escapeDeclMarkdownBrackets(epName), wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(air), "-")})
				}
			}
			if len(rows) > 0 {
				blocks = append(blocks, "## Episodes\n\n"+formatDeclarativeGFMTable([]string{"Episode", "Title", "Airdate"}, rows))
			}
		}
	}

	return &DeclarativeFormattedDoc{
		Title:         name,
		Description:   sliceRunesMax(summary, 260),
		PublishedTime: premiered,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3MediaExtractTVmazeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var tvObj map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "TVSeries", "TVEpisode", "Person") {
			tvObj = obj
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	title := wave3MediaExtractTitle(doc, rawHTML)
	if tvObj != nil {
		if n := wave3MediaPlain(tvObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}
	desc := wave3MediaExtractMetaDesc(rawHTML)
	var bullets []string
	if tvObj != nil {
		if d := wave3MediaPlain(tvObj["description"], 1600); d != "" {
			desc = d
		}
		if dp := wave3MediaPlain(tvObj["datePublished"], 32); dp != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(dp))
		}
	}
	if doc != nil {
		if sum := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text("#general-info-panel p, .show-summary")), 1600); sum != "" && desc == "" {
			desc = sum
		}
		if info := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text("#general-info-panel")), 600); info != "" && len(bullets) == 0 {
			bullets = append(bullets, "- **Info**: "+escapeDeclMarkdownBrackets(info))
		}
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

// ── #378 MusicBrainz & Cover Art Archive ─────────────────────────────────────────────────────────

func wave3MediaFormatMusicBrainzJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	// Search wrapper (`artists`, `releases`, `recordings`, `release-groups`)
	for _, listKey := range []string{"artists", "releases", "recordings", "release-groups"} {
		if arr, okL := obj[listKey].([]any); okL {
			if len(arr) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, it := range arr {
				if len(recs) >= wave3MediaMaxRecords {
					break
				}
				m, okM := it.(map[string]any)
				if !okM {
					continue
				}
				name := wave3MediaFirstNonEmpty(wave3MediaPlain(m["title"], 200), wave3MediaPlain(m["name"], 200))
				mbid := wave3MediaPlain(m["id"], 64)
				if name == "" || mbid == "" {
					continue
				}
				dateStr := wave3MediaPlain(m["date"], 32)
				country := wave3MediaPlain(m["country"], 16)
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(name),
					escapeDeclMarkdownBrackets(mbid),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(dateStr), "-"),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(country), "-"),
				})
				recs = append(recs, map[string]any{
					"id":   mbid,
					"name": name,
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "MusicBrainz Search (" + listKey + ")"
			md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "MBID", "Date", "Country"}, rows)
			return &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: md,
				Records:  recs,
			}, true
		}
	}

	mbid := wave3MediaPlain(obj["id"], 64)
	title := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["title"], 240), wave3MediaPlain(obj["name"], 240))
	if mbid == "" || title == "" {
		return nil, false
	}

	entityType := wave3MediaPlain(obj["type"], 64)
	country := wave3MediaPlain(obj["country"], 32)
	date := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["date"], 32), wave3MediaPlain(obj["first-release-date"], 32))
	status := wave3MediaPlain(obj["status"], 48)
	barcode := wave3MediaPlain(obj["barcode"], 48)
	disamb := wave3MediaPlain(obj["disambiguation"], 180)

	var artists []string
	if ac, okAC := obj["artist-credit"].([]any); okAC {
		for _, el := range ac {
			if am, okAM := el.(map[string]any); okAM {
				if n := wave3MediaFirstNonEmpty(wave3MediaPlain(am["name"], 120), wave3MediaPlain(wave3MediaNestedMap(am, "artist")["name"], 120)); n != "" {
					artists = append(artists, n)
				}
			}
		}
	}
	var tags []string
	for _, tk := range []string{"genres", "tags"} {
		if tArr, okT := obj[tk].([]any); okT {
			tags = append(tags, wave3MediaJoinNamesArray(tArr, "name", 10)...)
		}
	}
	var lifeSpan string
	if ls := wave3MediaNestedMap(obj, "life-span"); ls != nil {
		beg := wave3MediaPlain(ls["begin"], 32)
		end := wave3MediaPlain(ls["end"], 32)
		if beg != "" || end != "" {
			lifeSpan = wave3MediaFirstNonEmpty(beg, "?") + " - " + wave3MediaFirstNonEmpty(end, "present")
		}
	}
	areaName := ""
	if area := wave3MediaNestedMap(obj, "area"); area != nil {
		areaName = wave3MediaPlain(area["name"], 100)
	}

	var bullets []string
	bullets = append(bullets, "- **MBID**: "+escapeDeclMarkdownBrackets(mbid))
	if len(artists) > 0 {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(strings.Join(artists, ", ")))
	}
	if entityType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(entityType))
	}
	if date != "" {
		bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(date))
	}
	if lifeSpan != "" {
		bullets = append(bullets, "- **Active**: "+escapeDeclMarkdownBrackets(lifeSpan))
	}
	if country != "" {
		bullets = append(bullets, "- **Country**: "+escapeDeclMarkdownBrackets(country))
	}
	if areaName != "" {
		bullets = append(bullets, "- **Area**: "+escapeDeclMarkdownBrackets(areaName))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if barcode != "" {
		bullets = append(bullets, "- **Barcode**: "+escapeDeclMarkdownBrackets(barcode))
	}
	if disamb != "" {
		bullets = append(bullets, "- **Disambiguation**: "+escapeDeclMarkdownBrackets(disamb))
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags / Genres**: "+escapeDeclMarkdownBrackets(strings.Join(tags, ", ")))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}

	if media, okM := obj["media"].([]any); okM && len(media) > 0 {
		var rows [][]string
		for _, rm := range media {
			mm, okMM := rm.(map[string]any)
			if !okMM {
				continue
			}
			tracks, _ := mm["tracks"].([]any)
			for _, rt := range tracks {
				if len(rows) >= wave3MediaMaxRecords {
					break
				}
				tm, okTM := rt.(map[string]any)
				if !okTM {
					continue
				}
				tNum := wave3MediaPlain(tm["number"], 12)
				tTitle := wave3MediaPlain(tm["title"], 180)
				if tTitle == "" {
					continue
				}
				lenMs := ""
				if f, okF := wave3MediaFloatVal(tm["length"]); okF && f > 0 {
					sec := int(f / 1000)
					lenMs = fmt.Sprintf("%d:%02d", sec/60, sec%60)
				}
				rows = append(rows, []string{wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(tNum), "-"), escapeDeclMarkdownBrackets(tTitle), wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(lenMs), "-")})
			}
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"#", "Track", "Length"}, rows))
		}
	}

	rec := map[string]any{
		"mbid":  mbid,
		"title": title,
	}
	if len(artists) > 0 {
		rec["artist"] = strings.Join(artists, ", ")
	}
	if date != "" {
		rec["date"] = date
	}
	if country != "" {
		rec["country"] = country
	}
	if barcode != "" {
		rec["barcode"] = barcode
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        strings.Join(artists, ", "),
		PublishedTime: date,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}, true
}

func wave3MediaFormatCoverArtJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	images, okI := obj["images"].([]any)
	if !okI || len(images) == 0 {
		return nil, false
	}

	releaseURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["release"]), origURL)
	var links []string
	seen := make(map[string]bool)
	wave3MediaAddLink(&links, seen, releaseURL, origURL)

	var recs []map[string]any
	var rows [][]string
	for _, rawImg := range images {
		if len(recs) >= wave3MediaMaxRecords {
			break
		}
		im, okIM := rawImg.(map[string]any)
		if !okIM {
			continue
		}
		imgID := wave3MediaPlain(im["id"], 48)
		imgURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(im["image"]), origURL)
		var types []string
		if tArr, okT := im["types"].([]any); okT {
			types = wave3MediaJoinNamesArray(tArr, "", 6)
		}
		front := wave3MediaPlain(im["front"], 12)
		approved := wave3MediaPlain(im["approved"], 12)
		comment := wave3MediaPlain(im["comment"], 120)
		wave3MediaAddLink(&links, seen, imgURL, origURL)

		typesDisp := wave3MediaFirstNonEmpty(strings.Join(types, ", "), "-")
		rows = append(rows, []string{
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(imgID), "-"),
			escapeDeclMarkdownBrackets(typesDisp),
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(front), "-"),
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(approved), "-"),
			wave3MediaFirstNonEmpty(imgURL, "-"),
		})
		rec := map[string]any{
			"id":    imgID,
			"types": types,
			"front": front == "true",
		}
		if imgURL != "" {
			rec["image"] = imgURL
		}
		if comment != "" {
			rec["comment"] = comment
		}
		if releaseURL != "" {
			rec["release"] = releaseURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "Cover Art Archive Release Images"
	var bullets []string
	if releaseURL != "" {
		bullets = append(bullets, "- **Release**: "+releaseURL)
	}
	bullets = append(bullets, fmt.Sprintf("- **Images**: %d", len(images)))

	md := "# " + title + "\n\n" + strings.Join(bullets, "\n") + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Types", "Front", "Approved", "Image URL"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
	}, true
}

func wave3MediaExtractMusicBrainzHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	title := wave3MediaExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	var bullets []string
	var rows [][]string
	if doc != nil {
		if sub := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".releaseheader .subheader, .artistheader .subheader")), 200); sub != "" {
			bullets = append(bullets, "- **Details**: "+escapeDeclMarkdownBrackets(sub))
		}
		for _, tr := range doc.Select("table.tbl tbody tr", wave3MediaMaxRecords) {
			tds := tr.Select("td", 6)
			if len(tds) >= 2 {
				pos := SanitizeSchemaPlainField(wave3MediaCleanText(tds[0].Text()), 16)
				trk := SanitizeSchemaPlainField(wave3MediaCleanText(tds[1].Text()), 180)
				if trk != "" {
					dur := "-"
					if len(tds) >= 3 {
						dur = wave3MediaFirstNonEmpty(SanitizeSchemaPlainField(wave3MediaCleanText(tds[len(tds)-1].Text()), 24), "-")
					}
					rows = append(rows, []string{wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(pos), "-"), escapeDeclMarkdownBrackets(trk), escapeDeclMarkdownBrackets(dur)})
				}
			}
		}
	}
	desc := wave3MediaExtractMetaDesc(rawHTML)
	if len(bullets) == 0 && len(rows) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"#", "Title", "Length"}, rows))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

// ── #379 Discogs (`discogs_json`, `discogs_html`) ────────────────────────────────────────────────

func wave3MediaFormatDiscogsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	if results, hasRes := obj["results"].([]any); hasRes {
		if len(results) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, it := range results {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := it.(map[string]any)
			if !okM {
				continue
			}
			title := wave3MediaPlain(m["title"], 200)
			if title == "" {
				continue
			}
			idStr := wave3MediaPlain(m["id"], 32)
			rType := wave3MediaPlain(m["type"], 32)
			yr := wave3MediaPlain(m["year"], 16)
			country := wave3MediaPlain(m["country"], 32)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(title),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(rType), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(yr), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(country), "-"),
			})
			recs = append(recs, map[string]any{
				"id":    idStr,
				"title": title,
				"type":  rType,
				"year":  yr,
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		md := "# Discogs Search Results\n\n" + formatDeclarativeGFMTable([]string{"Title", "ID", "Type", "Year", "Country"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    "Discogs Search Results",
			Markdown: md,
			Records:  recs,
		}, true
	}

	title := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["title"], 240), wave3MediaPlain(obj["name"], 240))
	idStr := wave3MediaPlain(obj["id"], 32)
	if title == "" || idStr == "" {
		return nil, false
	}

	artist := wave3MediaPlain(obj["artists_sort"], 160)
	if artist == "" {
		if aArr, okA := obj["artists"].([]any); okA {
			artist = strings.Join(wave3MediaJoinNamesArray(aArr, "name", 6), ", ")
		}
	}
	year := wave3MediaPlain(obj["year"], 16)
	country := wave3MediaPlain(obj["country"], 48)
	released := wave3MediaPlain(obj["released"], 32)
	notes := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["notes"], 1800), wave3MediaPlain(obj["profile"], 1800))
	lowestPrice := wave3MediaPlain(obj["lowest_price"], 24)
	numForSale := wave3MediaPlain(obj["num_for_sale"], 24)

	var genres, styles, labels []string
	if gArr, okG := obj["genres"].([]any); okG {
		genres = wave3MediaJoinNamesArray(gArr, "", 8)
	}
	if sArr, okS := obj["styles"].([]any); okS {
		styles = wave3MediaJoinNamesArray(sArr, "", 8)
	}
	if lArr, okL := obj["labels"].([]any); okL {
		for _, rl := range lArr {
			if lm, okLM := rl.(map[string]any); okLM {
				ln := wave3MediaPlain(lm["name"], 80)
				cat := wave3MediaPlain(lm["catno"], 40)
				if ln != "" {
					if cat != "" {
						labels = append(labels, ln+" ("+cat+")")
					} else {
						labels = append(labels, ln)
					}
				}
			}
		}
	}

	var links []string
	seen := make(map[string]bool)
	uri := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["uri"]), origURL)
	wave3MediaAddLink(&links, seen, uri, origURL)

	var bullets []string
	bullets = append(bullets, "- **Discogs ID**: "+escapeDeclMarkdownBrackets(idStr))
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if year != "" && year != "0" {
		bullets = append(bullets, "- **Year**: "+escapeDeclMarkdownBrackets(year))
	}
	if released != "" {
		bullets = append(bullets, "- **Released**: "+escapeDeclMarkdownBrackets(released))
	}
	if country != "" {
		bullets = append(bullets, "- **Country**: "+escapeDeclMarkdownBrackets(country))
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
	}
	if len(styles) > 0 {
		bullets = append(bullets, "- **Styles**: "+escapeDeclMarkdownBrackets(strings.Join(styles, ", ")))
	}
	if len(labels) > 0 {
		bullets = append(bullets, "- **Labels**: "+escapeDeclMarkdownBrackets(strings.Join(labels, ", ")))
	}
	if lowestPrice != "" {
		bullets = append(bullets, "- **Lowest Price**: $"+escapeDeclMarkdownBrackets(lowestPrice))
	}
	if numForSale != "" {
		bullets = append(bullets, "- **For Sale**: "+escapeDeclMarkdownBrackets(numForSale))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if notes != "" {
		blocks = append(blocks, "## Notes\n\n"+escapeDeclPlainTextPreservingNewlines(notes))
	}

	if tl, okTL := obj["tracklist"].([]any); okTL && len(tl) > 0 {
		var rows [][]string
		for _, rt := range tl {
			if len(rows) >= wave3MediaMaxRecords {
				break
			}
			tm, okTM := rt.(map[string]any)
			if !okTM {
				continue
			}
			tTitle := wave3MediaPlain(tm["title"], 180)
			if tTitle == "" {
				continue
			}
			rows = append(rows, []string{
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(wave3MediaPlain(tm["position"], 16)), "-"),
				escapeDeclMarkdownBrackets(tTitle),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(wave3MediaPlain(tm["duration"], 24)), "-"),
			})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"Pos", "Title", "Duration"}, rows))
		}
	}

	rec := map[string]any{
		"id":    idStr,
		"title": title,
	}
	if artist != "" {
		rec["artist"] = artist
	}
	if year != "" && year != "0" {
		rec["year"] = year
	}
	if len(genres) > 0 {
		rec["genres"] = genres
	}
	if uri != "" {
		rec["url"] = uri
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        artist,
		PublishedTime: released,
		Description:   sliceRunesMax(notes, 260),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3MediaExtractDiscogsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var musicObj map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "MusicAlbum", "MusicRelease", "MusicGroup", "MusicRecording") {
			musicObj = obj
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	title := wave3MediaExtractTitle(doc, rawHTML)
	if musicObj != nil {
		if n := wave3MediaPlain(musicObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}
	desc := wave3MediaExtractMetaDesc(rawHTML)
	artist := ""
	if musicObj != nil {
		artist = wave3MediaNameField(musicObj["byArtist"], 140)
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
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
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

// ── #380 Podcast Index (`podcast_index_json`, `podcast_index_html`) ──────────────────────────────

func wave3MediaFormatPodcastIndexJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	var links []string
	seen := make(map[string]bool)

	if feed := wave3MediaNestedMap(obj, "feed"); feed != nil {
		title := wave3MediaPlain(feed["title"], 240)
		idStr := wave3MediaPlain(feed["id"], 32)
		if title == "" {
			return nil, false
		}
		author := wave3MediaFirstNonEmpty(wave3MediaPlain(feed["author"], 160), wave3MediaPlain(feed["ownerName"], 160))
		feedURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(feed["url"]), origURL)
		siteURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(feed["link"]), origURL)
		wave3MediaAddLink(&links, seen, feedURL, origURL)
		wave3MediaAddLink(&links, seen, siteURL, origURL)
		lang := wave3MediaPlain(feed["language"], 32)
		epCount := wave3MediaPlain(feed["episodeCount"], 24)
		itunesID := wave3MediaPlain(feed["itunesId"], 32)
		desc := wave3MediaPlain(feed["description"], 1800)

		var cats []string
		if cm, okC := feed["categories"].(map[string]any); okC {
			for _, v := range cm {
				if c := wave3MediaPlain(v, 64); c != "" {
					cats = append(cats, c)
				}
			}
		}

		var bullets []string
		if idStr != "" {
			bullets = append(bullets, "- **Podcast Index ID**: "+escapeDeclMarkdownBrackets(idStr))
		}
		if author != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if lang != "" {
			bullets = append(bullets, "- **Language**: "+escapeDeclMarkdownBrackets(lang))
		}
		if epCount != "" {
			bullets = append(bullets, "- **Episodes**: "+escapeDeclMarkdownBrackets(epCount))
		}
		if itunesID != "" {
			bullets = append(bullets, "- **iTunes ID**: "+escapeDeclMarkdownBrackets(itunesID))
		}
		if len(cats) > 0 {
			bullets = append(bullets, "- **Categories**: "+escapeDeclMarkdownBrackets(strings.Join(cats, ", ")))
		}
		if feedURL != "" {
			bullets = append(bullets, "- **RSS Feed**: "+feedURL)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
		}
		rec := map[string]any{"title": title}
		if idStr != "" {
			rec["id"] = idStr
		}
		if author != "" {
			rec["author"] = author
		}
		if feedURL != "" {
			rec["feedUrl"] = feedURL
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Author:      author,
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     []map[string]any{rec},
		}, true
	}

	// Feeds / Items list
	for _, listKey := range []string{"feeds", "items"} {
		if arr, okL := obj[listKey].([]any); okL {
			if len(arr) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, it := range arr {
				if len(recs) >= wave3MediaMaxRecords {
					break
				}
				m, okM := it.(map[string]any)
				if !okM {
					continue
				}
				t := wave3MediaPlain(m["title"], 200)
				if t == "" {
					continue
				}
				idStr := wave3MediaPlain(m["id"], 32)
				auth := wave3MediaFirstNonEmpty(wave3MediaPlain(m["author"], 120), wave3MediaPlain(m["datePublishedPretty"], 48))
				u := SanitizeSchemaHTTPSURL(wave3MediaFirstNonEmpty(wave3MediaStringVal(m["link"]), wave3MediaStringVal(m["enclosureUrl"]), wave3MediaStringVal(m["url"])), origURL)
				wave3MediaAddLink(&links, seen, u, origURL)
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(t),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(auth), "-"),
				})
				rec := map[string]any{"title": t}
				if idStr != "" {
					rec["id"] = idStr
				}
				if u != "" {
					rec["url"] = u
				}
				recs = append(recs, rec)
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "Podcast Index " + strings.ToUpper(listKey[:1]) + listKey[1:]
			md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "ID", "Author / Date"}, rows)
			return &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: md,
				Links:    links,
				Records:  recs,
			}, true
		}
	}

	return nil, false
}

func wave3MediaExtractPodcastIndexHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 12)
	var podObj map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "PodcastSeries", "PodcastEpisode") {
			podObj = obj
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	title := wave3MediaExtractTitle(doc, rawHTML)
	if podObj != nil {
		if n := wave3MediaPlain(podObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}
	desc := wave3MediaExtractMetaDesc(rawHTML)
	if podObj != nil {
		if d := wave3MediaPlain(podObj["description"], 1600); d != "" {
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
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + escapeDeclPlainTextPreservingNewlines(desc),
		Records:     []map[string]any{{"title": title}},
	}
}

// ── #381 Spotify (`spotify_api_json`, `spotify_oembed_json`, `spotify_html`) ─────────────────────

func wave3MediaFormatSpotifyAPIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	name := wave3MediaPlain(obj["name"], 240)
	idStr := wave3MediaPlain(obj["id"], 64)
	if name == "" || idStr == "" {
		return nil, false
	}

	spType := wave3MediaPlain(obj["type"], 32)
	publisher := wave3MediaPlain(obj["publisher"], 160)
	relDate := wave3MediaPlain(obj["release_date"], 32)
	durMs := ""
	if f, okF := wave3MediaFloatVal(obj["duration_ms"]); okF && f > 0 {
		sec := int(f / 1000)
		durMs = fmt.Sprintf("%d:%02d", sec/60, sec%60)
	}
	totEps := wave3MediaPlain(obj["total_episodes"], 16)
	totTracks := wave3MediaPlain(obj["total_tracks"], 16)
	desc := wave3MediaPlain(obj["description"], 1800)

	var artists []string
	if aArr, okA := obj["artists"].([]any); okA {
		artists = wave3MediaJoinNamesArray(aArr, "name", 8)
	}
	albumName := ""
	if alb := wave3MediaNestedMap(obj, "album"); alb != nil {
		albumName = wave3MediaPlain(alb["name"], 200)
	}
	showName := ""
	if sh := wave3MediaNestedMap(obj, "show"); sh != nil {
		showName = wave3MediaPlain(sh["name"], 200)
	}
	var links []string
	seen := make(map[string]bool)
	extURL := ""
	if eu := wave3MediaNestedMap(obj, "external_urls"); eu != nil {
		extURL = SanitizeSchemaHTTPSURL(wave3MediaStringVal(eu["spotify"]), origURL)
		wave3MediaAddLink(&links, seen, extURL, origURL)
	}

	var bullets []string
	bullets = append(bullets, "- **Spotify ID**: "+escapeDeclMarkdownBrackets(idStr))
	if spType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(spType))
	}
	if len(artists) > 0 {
		bullets = append(bullets, "- **Artists**: "+escapeDeclMarkdownBrackets(strings.Join(artists, ", ")))
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
	}
	if albumName != "" {
		bullets = append(bullets, "- **Album**: "+escapeDeclMarkdownBrackets(albumName))
	}
	if showName != "" {
		bullets = append(bullets, "- **Show**: "+escapeDeclMarkdownBrackets(showName))
	}
	if relDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
	}
	if durMs != "" {
		bullets = append(bullets, "- **Duration**: "+escapeDeclMarkdownBrackets(durMs))
	}
	if totEps != "" {
		bullets = append(bullets, "- **Total Episodes**: "+escapeDeclMarkdownBrackets(totEps))
	}
	if totTracks != "" {
		bullets = append(bullets, "- **Total Tracks**: "+escapeDeclMarkdownBrackets(totTracks))
	}
	if extURL != "" {
		bullets = append(bullets, "- **Spotify URL**: "+extURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
	}
	rec := map[string]any{
		"id":    idStr,
		"title": name,
	}
	if spType != "" {
		rec["type"] = spType
	}
	if len(artists) > 0 {
		rec["artists"] = artists
	}
	if publisher != "" {
		rec["publisher"] = publisher
	}
	if extURL != "" {
		rec["url"] = extURL
	}
	return &DeclarativeFormattedDoc{
		Title:         name,
		Author:        wave3MediaFirstNonEmpty(strings.Join(artists, ", "), publisher),
		PublishedTime: relDate,
		Description:   sliceRunesMax(desc, 260),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3MediaFormatSpotifyOEmbedJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	title := wave3MediaPlain(obj["title"], 240)
	if title == "" {
		return nil, false
	}
	provider := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["provider_name"], 64), "Spotify")
	oType := wave3MediaPlain(obj["type"], 32)
	iframeURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["iframe_url"]), origURL)
	thumbURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["thumbnail_url"]), origURL)

	var links []string
	seen := make(map[string]bool)
	wave3MediaAddLink(&links, seen, iframeURL, origURL)
	wave3MediaAddLink(&links, seen, thumbURL, origURL)

	var bullets []string
	bullets = append(bullets, "- **Provider**: "+escapeDeclMarkdownBrackets(provider))
	if oType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(oType))
	}
	if iframeURL != "" {
		bullets = append(bullets, "- **Embed URL**: "+iframeURL)
	}
	if thumbURL != "" {
		bullets = append(bullets, "- **Thumbnail**: "+thumbURL)
	}
	rec := map[string]any{
		"title":    title,
		"provider": provider,
	}
	if iframeURL != "" {
		rec["embedUrl"] = iframeURL
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:    links,
		Records:  []map[string]any{rec},
	}, true
}

func wave3MediaExtractSpotifyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var spObj map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "PodcastSeries", "PodcastEpisode", "MusicRecording", "MusicAlbum", "MusicGroup", "MusicPlaylist") {
			spObj = obj
			break
		}
	}
	ogTitle := SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "og:title"), 240)
	ogType := SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "og:type"), 64)
	ogDesc := wave3MediaExtractMetaDesc(rawHTML)
	musician := SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "music:musician"), 160)
	musicRelDate := SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "music:release_date"), 32)
	musicDur := SanitizeSchemaPlainField(wave3MediaExtractMetaBounded(rawHTML, "music:duration"), 24)

	if spObj == nil && ogTitle == "" {
		return nil
	}
	title := ogTitle
	if spObj != nil {
		if n := wave3MediaPlain(spObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" || wave3MediaIsGenericTitle(title) || wave3MediaIsNegativeTitle(title) {
		return nil
	}

	desc := ogDesc
	author := musician
	if spObj != nil {
		if d := wave3MediaPlain(spObj["description"], 1600); d != "" {
			desc = d
		}
		if a := wave3MediaFirstNonEmpty(wave3MediaNameField(spObj["byArtist"], 140), wave3MediaNameField(spObj["author"], 140)); a != "" {
			author = a
		}
		if dp := wave3MediaPlain(spObj["datePublished"], 32); dp != "" && musicRelDate == "" {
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
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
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

// ── #382 Setlist.fm & Last.fm (`setlist_fm_json`, `lastfm_json`, `setlist_lastfm_html`) ──────────

func wave3MediaFormatSetlistFmJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	if slArr, hasSL := obj["setlist"].([]any); hasSL {
		if len(slArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, it := range slArr {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := it.(map[string]any)
			if !okM {
				continue
			}
			art := wave3MediaPlain(wave3MediaNestedMap(m, "artist")["name"], 140)
			ven := wave3MediaPlain(wave3MediaNestedMap(m, "venue")["name"], 140)
			evDate := wave3MediaPlain(m["eventDate"], 32)
			idStr := wave3MediaPlain(m["id"], 32)
			if art == "" && ven == "" {
				continue
			}
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(art, "-")),
				escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(ven, "-")),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(evDate), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
			})
			recs = append(recs, map[string]any{"id": idStr, "artist": art, "venue": ven, "eventDate": evDate})
		}
		if len(recs) == 0 {
			return nil, false
		}
		md := "# Setlist.fm Search Results\n\n" + formatDeclarativeGFMTable([]string{"Artist", "Venue", "Date", "ID"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    "Setlist.fm Search Results",
			Markdown: md,
			Records:  recs,
		}, true
	}

	idStr := wave3MediaPlain(obj["id"], 32)
	artist := wave3MediaPlain(wave3MediaNestedMap(obj, "artist")["name"], 160)
	if artist == "" {
		artist = wave3MediaPlain(obj["name"], 160)
	}
	if idStr == "" && artist == "" {
		return nil, false
	}
	evDate := wave3MediaPlain(obj["eventDate"], 32)
	venueMap := wave3MediaNestedMap(obj, "venue")
	venueName := wave3MediaPlain(venueMap["name"], 160)
	cityName := wave3MediaPlain(wave3MediaNestedMap(venueMap, "city")["name"], 100)
	tourName := wave3MediaPlain(wave3MediaNestedMap(obj, "tour")["name"], 160)
	pageURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["url"]), origURL)
	var links []string
	seen := make(map[string]bool)
	wave3MediaAddLink(&links, seen, pageURL, origURL)

	var songs []string
	var rows [][]string
	if setsMap := wave3MediaNestedMap(obj, "sets"); setsMap != nil {
		if setArr, okS := setsMap["set"].([]any); okS {
			for _, rs := range setArr {
				sm, okSM := rs.(map[string]any)
				if !okSM {
					continue
				}
				setName := wave3MediaFirstNonEmpty(wave3MediaPlain(sm["name"], 64), "Main Set")
				if sArr, okSongs := sm["song"].([]any); okSongs {
					for _, rSong := range sArr {
						if len(songs) >= wave3MediaMaxRecords {
							break
						}
						sg, okSG := rSong.(map[string]any)
						if !okSG {
							continue
						}
						sName := wave3MediaPlain(sg["name"], 160)
						if sName == "" {
							continue
						}
						songs = append(songs, sName)
						rows = append(rows, []string{strconv.Itoa(len(songs)), escapeDeclMarkdownBrackets(setName), escapeDeclMarkdownBrackets(sName)})
					}
				}
			}
		}
	}

	title := artist
	if venueName != "" {
		title = fmt.Sprintf("%s at %s", artist, venueName)
		if evDate != "" {
			title += " (" + evDate + ")"
		}
	}
	var bullets []string
	if idStr != "" {
		bullets = append(bullets, "- **Setlist ID**: "+escapeDeclMarkdownBrackets(idStr))
	}
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if venueName != "" {
		loc := venueName
		if cityName != "" {
			loc += ", " + cityName
		}
		bullets = append(bullets, "- **Venue**: "+escapeDeclMarkdownBrackets(loc))
	}
	if evDate != "" {
		bullets = append(bullets, "- **Event Date**: "+escapeDeclMarkdownBrackets(evDate))
	}
	if tourName != "" {
		bullets = append(bullets, "- **Tour**: "+escapeDeclMarkdownBrackets(tourName))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if len(rows) > 0 {
		blocks = append(blocks, "## Setlist\n\n"+formatDeclarativeGFMTable([]string{"#", "Set", "Song"}, rows))
	}
	rec := map[string]any{
		"id":     idStr,
		"artist": artist,
	}
	if venueName != "" {
		rec["venue"] = venueName
	}
	if evDate != "" {
		rec["eventDate"] = evDate
	}
	if len(songs) > 0 {
		rec["songs"] = songs
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        artist,
		PublishedTime: evDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3MediaFormatLastfmJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	if art := wave3MediaNestedMap(obj, "artist"); art != nil {
		name := wave3MediaPlain(art["name"], 200)
		if name == "" {
			return nil, false
		}
		mbid := wave3MediaPlain(art["mbid"], 64)
		stats := wave3MediaNestedMap(art, "stats")
		listeners := wave3MediaPlain(stats["listeners"], 32)
		playcount := wave3MediaPlain(stats["playcount"], 32)
		bio := wave3MediaPlain(wave3MediaNestedMap(art, "bio")["summary"], 1600)
		var tags []string
		if tArr, okT := wave3MediaNestedMap(art, "tags")["tag"].([]any); okT {
			tags = wave3MediaJoinNamesArray(tArr, "name", 8)
		}
		var bullets []string
		if mbid != "" {
			bullets = append(bullets, "- **MBID**: "+escapeDeclMarkdownBrackets(mbid))
		}
		if listeners != "" {
			bullets = append(bullets, "- **Listeners**: "+escapeDeclMarkdownBrackets(listeners))
		}
		if playcount != "" {
			bullets = append(bullets, "- **Playcount**: "+escapeDeclMarkdownBrackets(playcount))
		}
		if len(tags) > 0 {
			bullets = append(bullets, "- **Tags**: "+escapeDeclMarkdownBrackets(strings.Join(tags, ", ")))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
		if bio != "" {
			blocks = append(blocks, "## Biography\n\n"+escapeDeclPlainTextPreservingNewlines(bio))
		}
		rec := map[string]any{"name": name}
		if listeners != "" {
			rec["listeners"] = listeners
		}
		if playcount != "" {
			rec["playcount"] = playcount
		}
		return &DeclarativeFormattedDoc{
			Title:       name,
			Description: sliceRunesMax(bio, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}, true
	}

	for _, k := range []string{"track", "album"} {
		if sub := wave3MediaNestedMap(obj, k); sub != nil {
			name := wave3MediaPlain(sub["name"], 200)
			if name == "" {
				continue
			}
			artist := wave3MediaFirstNonEmpty(wave3MediaPlain(sub["artist"], 160), wave3MediaPlain(wave3MediaNestedMap(sub, "artist")["name"], 160))
			listeners := wave3MediaPlain(sub["listeners"], 32)
			playcount := wave3MediaPlain(sub["playcount"], 32)
			var bullets []string
			if artist != "" {
				bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
			}
			if listeners != "" {
				bullets = append(bullets, "- **Listeners**: "+escapeDeclMarkdownBrackets(listeners))
			}
			if playcount != "" {
				bullets = append(bullets, "- **Playcount**: "+escapeDeclMarkdownBrackets(playcount))
			}
			return &DeclarativeFormattedDoc{
				Title:    name,
				Author:   artist,
				Markdown: "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
				Records:  []map[string]any{{"title": name, "artist": artist}},
			}, true
		}
	}

	return nil, false
}

func wave3MediaExtractSetlistLastfmHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3MediaExtractTitle(doc, rawHTML)
	if title == "" {
		if hl := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".setlistHeadline")), 240); hl != "" {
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
			if len(songs) >= wave3MediaMaxRecords {
				break
			}
			s := SanitizeSchemaPlainField(wave3MediaCleanText(sn.Text()), 160)
			if s == "" {
				continue
			}
			songs = append(songs, s)
			rows = append(rows, []string{strconv.Itoa(len(songs)), escapeDeclMarkdownBrackets(s)})
		}
		if len(songs) > 0 {
			headline := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".setlistHeadline")), 240)
			if headline != "" {
				title = headline
			}
			dateText := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".dateBlock")), 48)
			var bullets []string
			if dateText != "" {
				bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(dateText))
			}
			blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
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
	desc := wave3MediaExtractMetaDesc(rawHTML)
	var bullets []string
	if lfmTitle := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".header-new-title")), 200); lfmTitle != "" {
		title = lfmTitle
	}
	for _, row := range doc.Select(".chartlist-name", 15) {
		if tn := SanitizeSchemaPlainField(wave3MediaCleanText(row.Text()), 140); tn != "" {
			bullets = append(bullets, "- "+escapeDeclMarkdownBrackets(tn))
		}
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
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

// ── #383 Steam Store (`steam_store_json`, `steam_store_html`) ────────────────────────────────────

func wave3MediaFormatSteamStoreJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	// 1. ISteamNews GetNewsForApp/v2 (`appnews.newsitems[]`)
	if appNews := wave3MediaNestedMap(obj, "appnews"); appNews != nil {
		appid := wave3MediaPlain(appNews["appid"], 24)
		items, _ := appNews["newsitems"].([]any)
		if len(items) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range items {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := it.(map[string]any)
			if !okM {
				continue
			}
			t := wave3MediaPlain(m["title"], 200)
			if t == "" {
				continue
			}
			author := wave3MediaPlain(m["author"], 100)
			feedLabel := wave3MediaPlain(m["feedlabel"], 64)
			itemURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(m["url"]), origURL)
			wave3MediaAddLink(&links, seen, itemURL, origURL)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(t),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(author), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(feedLabel), "-"),
			})
			rec := map[string]any{"title": t, "appid": appid}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("Steam App %s News", appid)
		md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Headline", "Author", "Feed"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Links:    links,
			Records:  recs,
		}, true
	}

	// 2. Steam appreviews (`query_summary` + `reviews[]`)
	if qs := wave3MediaNestedMap(obj, "query_summary"); qs != nil {
		scoreDesc := wave3MediaPlain(qs["review_score_desc"], 80)
		totPos := wave3MediaPlain(qs["total_positive"], 24)
		totNeg := wave3MediaPlain(qs["total_negative"], 24)
		totRev := wave3MediaPlain(qs["total_reviews"], 24)
		var recs []map[string]any
		var rows [][]string
		if revs, okR := obj["reviews"].([]any); okR {
			for _, rr := range revs {
				if len(recs) >= wave3MediaMaxRecords {
					break
				}
				rm, okRM := rr.(map[string]any)
				if !okRM {
					continue
				}
				rid := wave3MediaPlain(rm["recommendationid"], 32)
				votedUp := wave3MediaPlain(rm["voted_up"], 12)
				text := wave3MediaPlain(rm["review"], 220)
				rows = append(rows, []string{
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(rid), "-"),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(votedUp), "-"),
					escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(text, "-")),
				})
				recs = append(recs, map[string]any{
					"recommendationId": rid,
					"votedUp":          votedUp == "true",
					"review":           text,
				})
			}
		}
		if len(recs) == 0 && scoreDesc == "" {
			return nil, false
		}
		if len(recs) == 0 {
			recs = []map[string]any{{"reviewScoreDesc": scoreDesc, "totalReviews": totRev}}
		}
		title := "Steam App Reviews"
		var bullets []string
		if scoreDesc != "" {
			bullets = append(bullets, "- **Summary**: "+escapeDeclMarkdownBrackets(scoreDesc))
		}
		if totPos != "" || totNeg != "" {
			bullets = append(bullets, fmt.Sprintf("- **Positive / Negative**: %s / %s (Total: %s)", escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(totPos, "0")), escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(totNeg, "0")), escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(totRev, "0"))))
		}
		blocks := []string{"# " + title, strings.Join(bullets, "\n")}
		if len(rows) > 0 {
			blocks = append(blocks, formatDeclarativeGFMTable([]string{"Review ID", "Recommended", "Excerpt"}, rows))
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.Join(blocks, "\n\n"),
			Records:  recs,
		}, true
	}

	// 3. Steam appdetails (`{"620":{"success":true,"data":{...}}}`)
	for appKey, rawVal := range obj {
		entry, okE := rawVal.(map[string]any)
		if !okE {
			continue
		}
		if succ, okS := entry["success"].(bool); !okS || !succ {
			return nil, false
		}
		data := wave3MediaNestedMap(entry, "data")
		if data == nil {
			return nil, false
		}
		name := wave3MediaPlain(data["name"], 240)
		if name == "" {
			return nil, false
		}
		appid := wave3MediaFirstNonEmpty(wave3MediaPlain(data["steam_appid"], 24), SanitizeSchemaPlainField(appKey, 24))
		appType := wave3MediaPlain(data["type"], 32)
		isFree, _ := data["is_free"].(bool)
		shortDesc := wave3MediaPlain(data["short_description"], 1200)
		var devs, pubs, genres []string
		if dArr, okD := data["developers"].([]any); okD {
			devs = wave3MediaJoinNamesArray(dArr, "", 6)
		}
		if pArr, okP := data["publishers"].([]any); okP {
			pubs = wave3MediaJoinNamesArray(pArr, "", 6)
		}
		if gArr, okG := data["genres"].([]any); okG {
			genres = wave3MediaJoinNamesArray(gArr, "description", 8)
		}
		relDate := ""
		if rd := wave3MediaNestedMap(data, "release_date"); rd != nil {
			relDate = wave3MediaPlain(rd["date"], 48)
		}
		priceDisp := ""
		if isFree {
			priceDisp = "Free"
		} else if po := wave3MediaNestedMap(data, "price_overview"); po != nil {
			priceDisp = wave3MediaPlain(po["final_formatted"], 40)
			if priceDisp == "" {
				if fin, okF := wave3MediaFloatVal(po["final"]); okF {
					cur := wave3MediaPlain(po["currency"], 8)
					priceDisp = fmt.Sprintf("%.2f %s", fin/100.0, cur)
				}
			}
		}
		metacritic := ""
		if mc := wave3MediaNestedMap(data, "metacritic"); mc != nil {
			metacritic = wave3MediaPlain(mc["score"], 16)
		}

		var bullets []string
		bullets = append(bullets, "- **Steam App ID**: "+escapeDeclMarkdownBrackets(appid))
		if appType != "" {
			bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(appType))
		}
		if len(devs) > 0 {
			bullets = append(bullets, "- **Developers**: "+escapeDeclMarkdownBrackets(strings.Join(devs, ", ")))
		}
		if len(pubs) > 0 {
			bullets = append(bullets, "- **Publishers**: "+escapeDeclMarkdownBrackets(strings.Join(pubs, ", ")))
		}
		if relDate != "" {
			bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
		}
		if priceDisp != "" {
			bullets = append(bullets, "- **Price**: "+escapeDeclMarkdownBrackets(priceDisp))
		}
		if len(genres) > 0 {
			bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
		}
		if metacritic != "" {
			bullets = append(bullets, "- **Metacritic**: "+escapeDeclMarkdownBrackets(metacritic))
		}

		blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
		if shortDesc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(shortDesc))
		}
		rec := map[string]any{
			"appid": appid,
			"title": name,
		}
		if priceDisp != "" {
			rec["price"] = priceDisp
		}
		if len(devs) > 0 {
			rec["developers"] = devs
		}
		if len(genres) > 0 {
			rec["genres"] = genres
		}
		return &DeclarativeFormattedDoc{
			Title:         name,
			Author:        strings.Join(devs, ", "),
			PublishedTime: relDate,
			Description:   sliceRunesMax(shortDesc, 260),
			Markdown:      strings.Join(blocks, "\n\n"),
			Records:       []map[string]any{rec},
		}, true
	}

	return nil, false
}

func wave3MediaExtractSteamStoreHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text("#appHubAppName, .apphub_AppName")), 240)
	if title == "" {
		title = wave3MediaExtractTitle(doc, rawHTML)
	}
	if title == "" {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".game_description_snippet")), 1200)
	if desc == "" {
		desc = wave3MediaExtractMetaDesc(rawHTML)
	}
	price := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".game_purchase_price, .discount_final_price")), 48)
	relDate := SanitizeSchemaPlainField(wave3MediaCleanText(doc.Text(".release_date .date")), 48)

	var bullets []string
	if price != "" {
		bullets = append(bullets, "- **Price**: "+escapeDeclMarkdownBrackets(price))
	}
	if relDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
	}
	rec := map[string]any{"title": title}
	if price != "" {
		rec["price"] = price
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		PublishedTime: relDate,
		Description:   sliceRunesMax(desc, 260),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

// ── #384 IGDB (`igdb_json`, `igdb_html`) ─────────────────────────────────────────────────────────

func wave3MediaFormatIGDBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	switch tv := parsed.(type) {
	case []any:
		items = tv
	case map[string]any:
		items = []any{tv}
	default:
		return nil, false
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	var firstTitle, firstDesc string

	var rows [][]string
	for _, rawIt := range items {
		if len(recs) >= wave3MediaMaxRecords {
			break
		}
		m, okM := rawIt.(map[string]any)
		if !okM || wave3MediaIsGenericJSONError(m) {
			continue
		}
		name := wave3MediaPlain(m["name"], 240)
		if name == "" {
			continue
		}
		idStr := wave3MediaPlain(m["id"], 32)
		slug := wave3MediaPlain(m["slug"], 160)
		summary := wave3MediaPlain(m["summary"], 1800)
		rating := ""
		if f, okF := wave3MediaFloatVal(m["rating"]); okF && f > 0 {
			rating = fmt.Sprintf("%.1f", f)
		}
		var genres, platforms []string
		if gArr, okG := m["genres"].([]any); okG {
			genres = wave3MediaJoinNamesArray(gArr, "name", 8)
		}
		if pArr, okP := m["platforms"].([]any); okP {
			platforms = wave3MediaJoinNamesArray(pArr, "name", 10)
		}
		itemURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(m["url"]), origURL)
		wave3MediaAddLink(&links, seen, itemURL, origURL)

		if firstTitle == "" {
			firstTitle = name
			firstDesc = summary
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(rating), "-"),
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(strings.Join(genres, ", ")), "-"),
			wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(strings.Join(platforms, ", ")), "-"),
		})
		rec := map[string]any{"title": name}
		if idStr != "" {
			rec["id"] = idStr
		}
		if slug != "" {
			rec["slug"] = slug
		}
		if rating != "" {
			rec["rating"] = rating
		}
		if len(genres) > 0 {
			rec["genres"] = genres
		}
		if len(platforms) > 0 {
			rec["platforms"] = platforms
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	if len(recs) == 1 {
		rec := recs[0]
		var bullets []string
		if idStr, _ := rec["id"].(string); idStr != "" {
			bullets = append(bullets, "- **IGDB ID**: "+escapeDeclMarkdownBrackets(idStr))
		}
		if slug, _ := rec["slug"].(string); slug != "" {
			bullets = append(bullets, "- **Slug**: "+escapeDeclMarkdownBrackets(slug))
		}
		if rat, _ := rec["rating"].(string); rat != "" {
			bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(rat))
		}
		if gs, _ := rec["genres"].([]string); len(gs) > 0 {
			bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(gs, ", ")))
		}
		if ps, _ := rec["platforms"].([]string); len(ps) > 0 {
			bullets = append(bullets, "- **Platforms**: "+escapeDeclMarkdownBrackets(strings.Join(ps, ", ")))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(firstTitle), strings.Join(bullets, "\n")}
		if firstDesc != "" {
			blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(firstDesc))
		}
		return &DeclarativeFormattedDoc{
			Title:       firstTitle,
			Description: sliceRunesMax(firstDesc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     recs,
		}, true
	}

	title := "IGDB Games"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Game", "ID", "Rating", "Genres", "Platforms"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
	}, true
}

func wave3MediaExtractIGDBHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 12)
	var gameObj map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "VideoGame") {
			gameObj = obj
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
	title := wave3MediaExtractTitle(doc, rawHTML)
	if gameObj != nil {
		if n := wave3MediaPlain(gameObj["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}
	desc := wave3MediaExtractMetaDesc(rawHTML)
	if gameObj != nil {
		if d := wave3MediaPlain(gameObj["description"], 1600); d != "" {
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
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + escapeDeclPlainTextPreservingNewlines(desc),
		Records:     []map[string]any{{"title": title}},
	}
}

// ── #385 Bandcamp (`bandcamp_html`) ──────────────────────────────────────────────────────────────

func wave3MediaExtractBandcampHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var ldMusic map[string]any
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "MusicAlbum", "MusicRecording") {
			ldMusic = obj
			break
		}
	}

	var tralbum map[string]any
	rawAttr := ""
	if m := wave3MediaRxDataTralbumDbl.FindStringSubmatch(rawHTML); len(m) >= 2 {
		rawAttr = m[1]
	} else if m := wave3MediaRxDataTralbumSgl.FindStringSubmatch(rawHTML); len(m) >= 2 {
		rawAttr = m[1]
	}
	if rawAttr != "" {
		unescaped := strings.TrimSpace(stdhtml.UnescapeString(rawAttr))
		if strings.HasPrefix(unescaped, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(unescaped)); ok {
				tralbum, _ = parsed.(map[string]any)
			}
		}
	}

	if ldMusic == nil && tralbum == nil {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		}
		return doc
	}

	var title, artist, relDate, priceDisp, about string
	var tracks [][]string
	var trackNames []string
	var tags []string

	if tralbum != nil {
		artist = wave3MediaPlain(tralbum["artist"], 160)
		relDate = wave3MediaPlain(tralbum["album_release_date"], 48)
		if cur := wave3MediaNestedMap(tralbum, "current"); cur != nil {
			title = wave3MediaPlain(cur["title"], 240)
			if relDate == "" {
				relDate = wave3MediaPlain(cur["release_date"], 48)
			}
			about = wave3MediaPlain(cur["about"], 1600)
			if mp, okM := wave3MediaFloatVal(cur["minimum_price"]); okM {
				curCode := wave3MediaPlain(cur["currency"], 8)
				if mp == 0 {
					priceDisp = "Name Your Price / Free"
				} else if curCode != "" {
					priceDisp = fmt.Sprintf("%.2f %s", mp, curCode)
				} else {
					priceDisp = fmt.Sprintf("%.2f", mp)
				}
			}
		}
		if tArr, okT := tralbum["trackinfo"].([]any); okT {
			for idx, rt := range tArr {
				if len(tracks) >= wave3MediaMaxRecords {
					break
				}
				tm, okTM := rt.(map[string]any)
				if !okTM {
					continue
				}
				tn := wave3MediaPlain(tm["title"], 180)
				if tn == "" {
					continue
				}
				num := wave3MediaPlain(tm["track_num"], 12)
				if num == "" {
					num = strconv.Itoa(idx + 1)
				}
				dur := "-"
				if dSec, okD := wave3MediaFloatVal(tm["duration"]); okD && dSec > 0 {
					sec := int(dSec)
					dur = fmt.Sprintf("%d:%02d", sec/60, sec%60)
				}
				trackNames = append(trackNames, tn)
				tracks = append(tracks, []string{escapeDeclMarkdownBrackets(num), escapeDeclMarkdownBrackets(tn), escapeDeclMarkdownBrackets(dur)})
			}
		}
	}

	if ldMusic != nil {
		if title == "" {
			title = wave3MediaPlain(ldMusic["name"], 240)
		}
		if artist == "" {
			artist = wave3MediaNameField(ldMusic["byArtist"], 160)
		}
		if relDate == "" {
			relDate = wave3MediaPlain(ldMusic["datePublished"], 48)
		}
		if about == "" {
			about = wave3MediaPlain(ldMusic["description"], 1600)
		}
		if len(tags) == 0 {
			if kw := wave3MediaNameField(ldMusic["keywords"], 200); kw != "" {
				for _, k := range strings.Split(kw, ",") {
					if ck := strings.TrimSpace(k); ck != "" {
						tags = append(tags, ck)
					}
				}
			}
		}
		if len(tracks) == 0 {
			if trkObj := wave3MediaNestedMap(ldMusic, "track"); trkObj != nil {
				if els, okE := trkObj["itemListElement"].([]any); okE {
					for idx, el := range els {
						if len(tracks) >= wave3MediaMaxRecords {
							break
						}
						em, okEM := el.(map[string]any)
						if !okEM {
							continue
						}
						item := em
						if sub := wave3MediaNestedMap(em, "item"); sub != nil {
							item = sub
						}
						tn := wave3MediaPlain(item["name"], 180)
						if tn == "" {
							continue
						}
						pos := wave3MediaFirstNonEmpty(wave3MediaPlain(em["position"], 12), strconv.Itoa(idx+1))
						trackNames = append(trackNames, tn)
						tracks = append(tracks, []string{escapeDeclMarkdownBrackets(pos), escapeDeclMarkdownBrackets(tn), "-"})
					}
				}
			}
		}
	}

	if len(tags) == 0 && strings.Contains(rawHTML, "tag") {
		if d := ensureDoc(); d != nil {
			for _, tn := range d.Select(".tralbum-tags .tag, a.tag", 12) {
				if ts := SanitizeSchemaPlainField(wave3MediaCleanText(tn.Text()), 48); ts != "" {
					tags = append(tags, ts)
				}
			}
		}
	}

	if title == "" {
		title = wave3MediaExtractTitle(ensureDoc(), rawHTML)
	}
	if title == "" {
		return nil
	}

	var bullets []string
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if relDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
	}
	if priceDisp != "" {
		bullets = append(bullets, "- **Price**: "+escapeDeclMarkdownBrackets(priceDisp))
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+escapeDeclMarkdownBrackets(strings.Join(tags, ", ")))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if about != "" {
		blocks = append(blocks, "## About\n\n"+escapeDeclPlainTextPreservingNewlines(about))
	}
	if len(tracks) > 0 {
		blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"#", "Track", "Duration"}, tracks))
	}

	rec := map[string]any{"title": title}
	if artist != "" {
		rec["artist"] = artist
	}
	if relDate != "" {
		rec["releaseDate"] = relDate
	}
	if priceDisp != "" {
		rec["price"] = priceDisp
	}
	if len(trackNames) > 0 {
		rec["tracks"] = trackNames
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        artist,
		PublishedTime: relDate,
		Description:   sliceRunesMax(about, 260),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

// ── #386 Genius, AZLyrics, Musixmatch & SongMeanings (`genius_lyrics_html`) ──────────────────────

func wave3MediaExtractGeniusPreloaded(rawHTML string) map[string]any {
	if !wave3MediaContainsASCIIFold(rawHTML, "__preloaded_state__") {
		return nil
	}
	if m := wave3MediaRxPreloadedParse.FindStringSubmatch(rawHTML); len(m) >= 2 {
		quoted := m[1]
		var unescaped string
		if strings.HasPrefix(quoted, `'`) && len(quoted) >= 2 {
			inner := quoted[1 : len(quoted)-1]
			inner = strings.ReplaceAll(inner, `\'`, `'`)
			inner = strings.ReplaceAll(inner, `\"`, `"`)
			inner = strings.ReplaceAll(inner, `\\`, `\`)
			unescaped = inner
		} else if err := json.Unmarshal([]byte(quoted), &unescaped); err != nil {
			unescaped = ""
		}
		unescaped = strings.TrimSpace(unescaped)
		if strings.HasPrefix(unescaped, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(unescaped)); ok {
				if obj, okObj := parsed.(map[string]any); okObj {
					return obj
				}
			}
		}
	}
	if m := wave3MediaRxPreloadedDirect.FindStringSubmatch(rawHTML); len(m) >= 2 {
		raw := strings.TrimSpace(m[1])
		if strings.HasPrefix(raw, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(raw)); ok {
				if obj, okObj := parsed.(map[string]any); okObj {
					return obj
				}
			}
		}
	}
	return nil
}

func wave3MediaExtractGeniusLyricsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	var title, artist, album, releaseDate, lyrics string
	var annotations []string

	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	for _, obj := range ldObjs {
		if wave3MediaHasSchemaType(obj, "MusicRecording", "CreativeWork") {
			if t := wave3MediaPlain(obj["name"], 220); t != "" && title == "" {
				title = t
			}
			if a := wave3MediaNameField(obj["byArtist"], 160); a != "" && artist == "" {
				artist = a
			}
			if al := wave3MediaNameField(obj["inAlbum"], 180); al != "" && album == "" {
				album = al
			}
			if dp := wave3MediaPlain(obj["datePublished"], 32); dp != "" && releaseDate == "" {
				releaseDate = dp
			}
			if txt := wave3MediaHTMLToLines(wave3MediaStringVal(obj["text"])); txt != "" && lyrics == "" {
				lyrics = txt
			}
		}
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		}
		return doc
	}

	// 1. AZLyrics comment-anchored unclassed <div>
	if strings.Contains(urlLower, "azlyrics.com") || wave3MediaContainsASCIIFold(rawHTML, "azlyrics.com content") {
		searchSlice := rawHTML
		if idx := indexFoldASCIIExtract(rawHTML, "azlyrics.com content"); idx >= 0 {
			start := idx - 256
			if start < 0 {
				start = 0
			}
			end := idx + 32*1024
			if end > len(rawHTML) {
				end = len(rawHTML)
			}
			searchSlice = rawHTML[start:end]
		}
		// Both alternatives of the regex contain the literal `azlyrics.com`; without it in the page (only in the URL)
		// the regex cannot match, so it is not run over the whole page.
		if indexFoldASCIIExtract(searchSlice, "azlyrics.com") < 0 {
			searchSlice = ""
		}
		if m := wave3MediaRxAZLyricsComment.FindStringSubmatch(searchSlice); searchSlice != "" && len(m) >= 2 {
			rawLyrics := m[1]
			if rawLyrics == "" && len(m) >= 3 {
				rawLyrics = m[2]
			}
			if l := wave3MediaHTMLToLines(rawLyrics); l != "" {
				lyrics = l
			}
		}
		if d := ensureDoc(); d != nil {
			if h := SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".lyricsh h2, .lyricsh b")), 140); h != "" && artist == "" {
				artist = strings.TrimSuffix(h, " Lyrics")
			}
			if al := SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".songinalbum_title b, .album-panel .album-title")), 160); al != "" && album == "" {
				album = strings.Trim(al, `"`)
			}
			if bTitle := SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".ringtone + b, div.col-xs-12 > b")), 200); bTitle != "" && title == "" {
				title = strings.Trim(bTitle, `"`)
			}
		}
		if title == "" {
			if rawT := wave3MediaExtractTitleBounded(rawHTML); rawT != "" {
				cleanT := wave3MediaRxAZTitleClean.ReplaceAllString(rawT, "")
				if parts := strings.SplitN(cleanT, " - ", 2); len(parts) == 2 {
					if artist == "" {
						artist = SanitizeSchemaPlainField(parts[0], 140)
					}
					title = SanitizeSchemaPlainField(parts[1], 200)
				} else {
					title = SanitizeSchemaPlainField(cleanT, 200)
				}
			}
		}
	}

	// 2. Genius (`[data-lyrics-container="true"]` + `__PRELOADED_STATE__`)
	if strings.Contains(urlLower, "genius.com") || wave3MediaContainsASCIIFold(rawHTML, "data-lyrics-container") || wave3MediaContainsASCIIFold(rawHTML, "__preloaded_state__") {
		if d := ensureDoc(); d != nil {
			containers := d.Select(`[data-lyrics-container="true"]`, 16)
			if len(containers) > 0 {
				var parts []string
				for _, c := range containers {
					inner := c.HTML()
					if inner == "" {
						inner = c.Text()
					}
					if ln := wave3MediaHTMLToLines(inner); ln != "" {
						parts = append(parts, ln)
					}
				}
				if len(parts) > 0 {
					lyrics = strings.Join(parts, "\n\n")
				}
			}
			if title == "" {
				title = SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(`[class*="SongHeader"][class*="Title"], h1[class*="SongHeader"], h1`)), 220)
			}
			if artist == "" {
				artist = SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(`[class*="HeaderArtistAndTracklist"] a, [class*="SongHeader"] a[href*="/artists/"]`)), 160)
			}
		}
		if pre := wave3MediaExtractGeniusPreloaded(rawHTML); pre != nil {
			if songPage := wave3MediaNestedMap(pre, "songPage"); songPage != nil {
				songID := wave3MediaStringVal(songPage["song"])
				if entities := wave3MediaNestedMap(pre, "entities"); entities != nil {
					if songsMap := wave3MediaNestedMap(entities, "songs"); songsMap != nil {
						if songObj := wave3MediaNestedMap(songsMap, songID); songObj != nil {
							if t := wave3MediaPlain(songObj["title"], 220); t != "" && title == "" {
								title = t
							}
							if a := wave3MediaPlain(songObj["artistNames"], 160); a != "" && artist == "" {
								artist = a
							}
							if a2 := wave3MediaPlain(songObj["artist_names"], 160); a2 != "" && artist == "" {
								artist = a2
							}
							if rd := wave3MediaPlain(songObj["releaseDateForDisplay"], 40); rd != "" && releaseDate == "" {
								releaseDate = rd
							}
							if alb := wave3MediaPlain(wave3MediaNestedMap(songObj, "album")["name"], 180); alb != "" && album == "" {
								album = alb
							}
						}
					}
					if refsMap := wave3MediaNestedMap(entities, "referents"); refsMap != nil {
						for _, rawRef := range refsMap {
							if len(annotations) >= 10 {
								break
							}
							if rm, okRM := rawRef.(map[string]any); okRM {
								frag := wave3MediaPlain(rm["fragment"], 120)
								var annText string
								if annArr, okA := rm["annotations"].([]any); okA && len(annArr) > 0 {
									if am, okAM := annArr[0].(map[string]any); okAM {
										if bm := wave3MediaNestedMap(am, "body"); bm != nil {
											annText = wave3MediaFirstNonEmpty(wave3MediaPlain(bm["plain"], 320), wave3MediaPlain(bm["html"], 320))
										} else {
											annText = wave3MediaPlain(am["body"], 320)
										}
									}
								}
								if annText == "" {
									annText = wave3MediaPlain(rm["annotationText"], 320)
								}
								if annText != "" {
									annotations = append(annotations, fmt.Sprintf("%s: %s", wave3MediaFirstNonEmpty(frag, "Note"), annText))
								}
							}
						}
					}
				}
			}
			// Direct flat song object fallback inside __PRELOADED_STATE__
			if songObj := wave3MediaNestedMap(pre, "song"); songObj != nil {
				if t := wave3MediaPlain(songObj["title"], 220); t != "" && title == "" {
					title = t
				}
				if a := wave3MediaFirstNonEmpty(wave3MediaPlain(songObj["artist_names"], 160), wave3MediaPlain(wave3MediaNestedMap(songObj, "primary_artist")["name"], 160)); a != "" && artist == "" {
					artist = a
				}
				if alb := wave3MediaPlain(wave3MediaNestedMap(songObj, "album")["name"], 180); alb != "" && album == "" {
					album = alb
				}
				if lyr := wave3MediaHTMLToLines(wave3MediaStringVal(songObj["lyrics"])); lyr != "" && lyrics == "" {
					lyrics = lyr
				}
			}
		}
		if d := ensureDoc(); d != nil && len(annotations) == 0 {
			for _, an := range d.Select(`[class*="Annotation__Container"], [class*="SongDescription__Container"]`, 6) {
				if txt := SanitizeSchemaPlainField(wave3MediaCleanText(an.Text()), 360); txt != "" {
					annotations = append(annotations, txt)
				}
			}
		}
	}

	// 3. Musixmatch (`__NEXT_DATA__` / `.mxm-lyrics__content` / `span.lyrics__content__ok`)
	if strings.Contains(urlLower, "musixmatch.com") || wave3MediaContainsASCIIFold(rawHTML, "mxm-lyrics") || wave3MediaContainsASCIIFold(rawHTML, "lyrics__content__ok") {
		if nextObj := wave3MediaExtractNextDataObj(rawHTML); nextObj != nil {
			if dataObj := wave3MediaNestedMap(nextObj, "props", "pageProps", "data", "trackInfo", "data"); dataObj != nil {
				if trk := wave3MediaNestedMap(dataObj, "track"); trk != nil {
					if t := wave3MediaPlain(trk["name"], 220); t != "" && title == "" {
						title = t
					}
					if a := wave3MediaPlain(trk["artistName"], 160); a != "" && artist == "" {
						artist = a
					}
					if al := wave3MediaPlain(trk["albumName"], 180); al != "" && album == "" {
						album = al
					}
				}
				if lyr := wave3MediaNestedMap(dataObj, "lyrics"); lyr != nil {
					if body := wave3MediaHTMLToLines(wave3MediaStringVal(lyr["body"])); body != "" && lyrics == "" {
						lyrics = body
					}
				}
			}
		}
		if lyrics == "" {
			if d := ensureDoc(); d != nil {
				var parts []string
				for _, node := range d.Select(".mxm-lyrics__content, span.lyrics__content__ok", 20) {
					inner := node.HTML()
					if inner == "" {
						inner = node.Text()
					}
					if ln := wave3MediaHTMLToLines(inner); ln != "" {
						parts = append(parts, ln)
					}
				}
				if len(parts) > 0 {
					lyrics = strings.Join(parts, "\n")
				}
				if title == "" {
					title = SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".mxm-track-title__track, h1")), 220)
				}
				if artist == "" {
					artist = SanitizeSchemaPlainField(wave3MediaCleanText(d.Text(".mxm-track-title__artist")), 160)
				}
			}
		}
	}

	// 4. SongMeanings (`textarea[name="editLyricsBody"]`, `.lyric-box`, `#lyrics-body`, meanings/comments)
	if strings.Contains(urlLower, "songmeanings.com") || wave3MediaContainsASCIIFold(rawHTML, "editlyricsbody") || wave3MediaContainsASCIIFold(rawHTML, "lyric-box") {
		if d := ensureDoc(); d != nil {
			if lyrics == "" {
				if ta := d.First(`textarea[name="editLyricsBody"], #editLyricsBody`); ta != nil {
					if ln := wave3MediaHTMLToLines(ta.HTML()); ln != "" {
						lyrics = ln
					} else if ln := wave3MediaHTMLToLines(ta.Text()); ln != "" {
						lyrics = ln
					}
				}
			}
			if lyrics == "" {
				if box := d.First(`.lyric-box, #lyrics-body`); box != nil {
					inner := box.HTML()
					if inner == "" {
						inner = box.Text()
					}
					if ln := wave3MediaHTMLToLines(inner); ln != "" {
						lyrics = ln
					}
				}
			}
			for _, cm := range d.Select(`.comment-body, .meaning-body, #comments .text`, 8) {
				if txt := SanitizeSchemaPlainField(wave3MediaCleanText(cm.Text()), 360); txt != "" {
					annotations = append(annotations, txt)
				}
			}
		}
	}

	if title == "" {
		rawT := wave3MediaExtractTitle(ensureDoc(), rawHTML)
		rawT = wave3MediaRxGeniusTitleDash.ReplaceAllString(rawT, "")
		title = SanitizeSchemaPlainField(rawT, 220)
	}
	if title == "" || strings.TrimSpace(lyrics) == "" {
		return nil
	}

	docTitle := title
	if artist != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(artist)) {
		docTitle = artist + " - " + title
	}

	var bullets []string
	bullets = append(bullets, "- **Title**: "+escapeDeclMarkdownBrackets(title))
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if album != "" {
		bullets = append(bullets, "- **Album**: "+escapeDeclMarkdownBrackets(album))
	}
	if releaseDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(releaseDate))
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		strings.Join(bullets, "\n"),
		"## Lyrics\n\n" + escapeDeclPlainTextPreservingNewlines(lyrics),
	}
	if len(annotations) > 0 {
		var annBullets []string
		for _, a := range annotations {
			annBullets = append(annBullets, "- "+escapeDeclMarkdownBrackets(a))
		}
		blocks = append(blocks, "## Annotations & Meanings\n\n"+strings.Join(annBullets, "\n"))
	}

	rec := map[string]any{
		"title":  title,
		"lyrics": sliceRunesMax(lyrics, 4000),
	}
	if artist != "" {
		rec["artist"] = artist
	}
	if album != "" {
		rec["album"] = album
	}
	if releaseDate != "" {
		rec["releaseDate"] = releaseDate
	}
	if len(annotations) > 0 {
		rec["annotations"] = annotations
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         docTitle,
		Author:        artist,
		PublishedTime: releaseDate,
		Description:   sliceRunesMax(strings.ReplaceAll(lyrics, "\n", " "), 240),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}
