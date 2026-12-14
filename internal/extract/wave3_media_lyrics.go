package extract

import (
	"bytes"
	"encoding/json"
	"strings"
)

const (
	wave3MediaMaxJSONBytes = maxSiteJSONBytes
	wave3MediaMaxTextBytes = 4 * 1024 * 1024
)

var wave3MediaJSONErrOpts = waveJSONErrorOpts{
	AllowNumericSuccessZero: true,
	CheckStatusCodeSmallSet: true,
	CustomCheck: func(obj map[string]any) bool {
		for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
			if v, ok := obj[k]; ok && v != nil {
				if f, okF := jsonValueToFloat(v); okF && f != 0 {
					return true
				}
			}
		}
		if len(obj) <= 5 {
			for _, mk := range []string{"message", "status_message", "detail", "description"} {
				if msg := SanitizeSchemaPlainField(waveCommonCleanText(jsonScalarToString(obj[mk])), 240); msg != "" {
					lm := strings.ToLower(msg)
					for _, sub := range []string{
						"not found", "unauthorized", "invalid api key",
						"authorization header", "must authenticate", "forbidden", "does not exist",
					} {
						if strings.Contains(lm, sub) {
							return true
						}
					}
				}
			}
		}
		return false
	},
}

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
		"musicbrainz_html",
		"discogs_html",
		"podcast_index_html",
		"spotify_html",
		"setlist_lastfm_html",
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

// IsWave3MediaLyricsHTMLMode reports whether mode is one of the Category R HTML modes (#375-#386).
func IsWave3MediaLyricsHTMLMode(mode string) bool {
	switch mode {
	case "tmdb_html",
		"imdb_datasets_html",
		"musicbrainz_html",
		"discogs_html",
		"podcast_index_html",
		"spotify_html",
		"setlist_lastfm_html",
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
		"coverart_archive_json", // runs the musicbrainz-coverart adapter's dslV2 route (PRIMITIVES-RFC P1)
		"discogs_json",
		"podcast_index_json",
		"spotify_api_json", // runs the spotify-web-api adapter's api.spotify.com dslV2 route (DSL v2 batch 17)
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
	case "tvmaze_json":
		return "tvmaze"
	case "musicbrainz_html", "musicbrainz_json":
		return "musicbrainz-coverart"
	case "discogs_html", "discogs_json":
		return "discogs"
	case "podcast_index_html", "podcast_index_json":
		return "podcast-index"
	case "spotify_html", "spotify_api_json":
		return "spotify-web-api"
	case "setlist_lastfm_html", "setlist_fm_json", "lastfm_json":
		return "setlist-lastfm"
	case "steam_store_json":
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
	switch mode {
	case "tmdb_html", "discogs_html", "podcast_index_html", "spotify_html", "setlist_lastfm_html", "igdb_html", "imdb_datasets_html", "bandcamp_html",
		"musicbrainz_html", "genius_lyrics_html":
		// Migrated to the adapter's `mode: dsl_v2` htmlRoute (DSL v2 batches 47, 53 and 54); the mode name stays as a dispatcher.
		if extractorID == "" {
			extractorID = wave3MediaDefaultExtractorID(mode)
		}
		return dispatchLegacyHTMLModeToDSLV2(wave3MediaDefaultExtractorID(mode), rawHTML, baseURL, nil, extractorID)
	}
	return nil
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
	if mode == "coverart_archive_json" {
		// Migrated to the musicbrainz-coverart adapter's coverartarchive.org dslV2 route (PRIMITIVES-RFC P1). The mode
		// name stays so packs and manifests that still say `uses: legacy/coverart_archive_json` (the frozen pack baseline) validate.
		return formatAdapterDSLV2HostRouteJSON("musicbrainz-coverart", "coverartarchive.org", trimmed, origURL)
	}
	if mode == "spotify_api_json" {
		// Migrated to the spotify-web-api adapter's api.spotify.com dslV2 route (DSL v2 batch 17); its guard mirrors
		// wave3MediaJSONErrOpts. The mode name stays for packs and manifests that still say `uses: legacy/spotify_api_json`.
		return formatAdapterDSLV2HostRouteJSON("spotify-web-api", "api.spotify.com", trimmed, origURL)
	}
	if mode == "discogs_json" {
		// Migrated to the discogs adapter's shared dslV2 spec (DSL v2 batch 20; all five twin routes inherit it).
		// The guard mirrors wave3MediaJSONErrOpts. The mode name stays for packs and manifests that still say
		// `uses: legacy/discogs_json`.
		return formatAdapterDSLV2CompanionJSON("discogs", trimmed, origURL)
	}
	if mode == "steam_store_json" {
		// Migrated to the steam-store adapter's shared dslV2 spec (DSL v2 batch 21): the appreviews and ISteamNews
		// routes inherit it, and its appdetails variant reuses the appdetails route's spec. The guard mirrors
		// wave3MediaJSONErrOpts. The mode name stays for packs and manifests that still say `uses: legacy/steam_store_json`.
		return formatAdapterDSLV2HostRouteJSON("steam-store", "api.steampowered.com", trimmed, origURL)
	}
	if mode == "lastfm_json" {
		// Migrated to the setlist-lastfm adapter's ws.audioscrobbler.com dslV2 route (DSL v2 batch 21); its guard
		// mirrors wave3MediaJSONErrOpts. The mode name stays for packs and manifests that still say `uses: legacy/lastfm_json`.
		return formatAdapterDSLV2HostRouteJSON("setlist-lastfm", "ws.audioscrobbler.com", trimmed, origURL)
	}
	if mode == "setlist_fm_json" {
		// Migrated to the setlist-lastfm adapter's api.setlist.fm dslV2 route (DSL v2 batch 22; songs are a P6 unnest
		// numbered by the section rowNumberVar). Its guard mirrors wave3MediaJSONErrOpts. The mode name stays for packs
		// and manifests that still say `uses: legacy/setlist_fm_json`.
		return formatAdapterDSLV2HostRouteJSON("setlist-lastfm", "api.setlist.fm", trimmed, origURL)
	}
	if mode == "igdb_json" {
		// Migrated to the igdb adapter's shared dslV2 spec (DSL v2 batch 22; both twin routes inherit it). Its
		// `games` collection filter mirrors wave3MediaJSONErrOpts per element. The mode name stays for packs and
		// manifests that still say `uses: legacy/igdb_json`.
		return formatAdapterDSLV2CompanionJSON("igdb", trimmed, origURL)
	}
	if mode == "tvmaze_json" {
		// DSL v2 batch 31: commerce-social/tvmaze is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("tvmaze", trimmed, origURL)
	}
	switch mode {
	case "tmdb_json":
		// DSL v2 batch 33: both TMDB twin routes share the manifest's pure-data dslV2 spec; keep the legacy mode name
		// compiled in for signed packs and older manifests.
		return formatAdapterDSLV2CompanionJSON("tmdb", trimmed, origURL)
	case "musicbrainz_json":
		// DSL v2 batch 34: musicbrainz-coverart's musicbrainz.org /ws/2/ route runs its pure-data dslV2 spec.
		return formatAdapterDSLV2HostRouteJSON("musicbrainz-coverart", "musicbrainz.org", trimmed, origURL)
	case "podcast_index_json":
		// DSL v2 batch 34: both podcast-index twin routes inherit the manifest's shared pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("podcast-index", trimmed, origURL)
	}
	return nil, false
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
	// DSL v2 batch 36: imdb-datasets TSV twin route runs on pure-data dslV2 (`source.delimited` raw TSV mode).
	return formatAdapterDSLV2DelimitedRouteParams("imdb-datasets", rawBody, origURL, params)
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

// ── #376 IMDb Datasets (`imdb_datasets_html`) ────────────────────────────────────────────────────

// ── #378 MusicBrainz & Cover Art Archive ─────────────────────────────────────────────────────────

// ── #385 Bandcamp (`bandcamp_html`) ──────────────────────────────────────────────────────────────

// ── #386 Genius, AZLyrics, Musixmatch & SongMeanings (`genius_lyrics_html`) ──────────────────────
