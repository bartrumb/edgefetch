package extract

import (
	"bytes"
)

const (
	mediaMaxJSONBytes = maxSiteJSONBytes
	mediaMaxTextBytes = 4 * 1024 * 1024
)

// registerBuiltinHTMLModesMediaLyrics registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesMediaLyrics() {
	registerMediaLyricsHTMLModes()
}

func registerMediaLyricsHTMLModes() {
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
			return MediaLyricsRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsMediaLyricsJSONMode reports whether mode is one of the media and lyrics JSON formatters.
func IsMediaLyricsJSONMode(mode string) bool {
	switch mode {
	case "tmdb_json",
		"tvmaze_json",
		"musicbrainz_json",
		"coverart_archive_json", // runs the musicbrainz-coverart adapter's dslV2 route (PRIMITIVES-RFC P1)
		"discogs_json",
		"podcast_index_json",
		"spotify_api_json", // runs the spotify-web-api adapter's api.spotify.com dslV2 route
		"setlist_fm_json",
		"lastfm_json",
		"steam_store_json",
		"igdb_json":
		return true
	default:
		return false
	}
}

// IsMediaLyricsTextMode reports whether mode is handled by media and lyrics text formatters (`imdb_datasets_tsv`).
func IsMediaLyricsTextMode(mode string) bool {
	return mode == "imdb_datasets_tsv"
}

func mediaDefaultExtractorID(mode string) string {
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

// MediaLyricsRunHTML executes a media and lyrics HTML extractor and returns DeclarativePostFetchResult.
func MediaLyricsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	switch mode {
	case "tmdb_html", "discogs_html", "podcast_index_html", "spotify_html", "setlist_lastfm_html", "igdb_html", "imdb_datasets_html", "bandcamp_html",
		"musicbrainz_html", "genius_lyrics_html":
		// Migrated to the adapter's `mode: dsl_v2` htmlRoute; the mode name stays as a dispatcher.
		if extractorID == "" {
			extractorID = mediaDefaultExtractorID(mode)
		}
		return dispatchLegacyHTMLModeToDSLV2(mediaDefaultExtractorID(mode), rawHTML, baseURL, nil, extractorID)
	}
	return nil
}

// FormatMediaLyricsJSONDoc formats a media and lyrics JSON twin payload into DeclarativeFormattedDoc.
func FormatMediaLyricsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsMediaLyricsJSONMode(mode) || len(raw) == 0 || len(raw) > mediaMaxJSONBytes {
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
		// Migrated to the spotify-web-api adapter's api.spotify.com dslV2 route; its guard mirrors
		// the media JSON error rules. The mode name stays for packs and manifests that still say `uses:
		// legacy/spotify_api_json`.
		return formatAdapterDSLV2HostRouteJSON("spotify-web-api", "api.spotify.com", trimmed, origURL)
	}
	if mode == "discogs_json" {
		// Migrated to the discogs adapter's shared dslV2 spec (all five twin routes inherit it). The guard mirrors
		// the media JSON error rules. The mode name stays for packs and manifests that still say `uses:
		// legacy/discogs_json`.
		return formatAdapterDSLV2CompanionJSON("discogs", trimmed, origURL)
	}
	if mode == "steam_store_json" {
		// Migrated to the steam-store adapter's shared dslV2 spec: the appreviews and ISteamNews routes inherit it,
		// and its appdetails variant reuses the appdetails route's spec. The guard mirrors the media JSON error rules. The
		// mode name stays for packs and manifests that still say `uses: legacy/steam_store_json`.
		return formatAdapterDSLV2HostRouteJSON("steam-store", "api.steampowered.com", trimmed, origURL)
	}
	if mode == "lastfm_json" {
		// Migrated to the setlist-lastfm adapter's ws.audioscrobbler.com dslV2 route; its guard mirrors
		// the media JSON error rules. The mode name stays for packs and manifests that still say `uses:
		// legacy/lastfm_json`.
		return formatAdapterDSLV2HostRouteJSON("setlist-lastfm", "ws.audioscrobbler.com", trimmed, origURL)
	}
	if mode == "setlist_fm_json" {
		// Migrated to the setlist-lastfm adapter's api.setlist.fm dslV2 route (songs are a P6 unnest numbered by the
		// section rowNumberVar). Its guard mirrors the media JSON error rules. The mode name stays for packs and manifests
		// that still say `uses: legacy/setlist_fm_json`.
		return formatAdapterDSLV2HostRouteJSON("setlist-lastfm", "api.setlist.fm", trimmed, origURL)
	}
	if mode == "igdb_json" {
		// Migrated to the igdb adapter's shared dslV2 spec (both twin routes inherit it). Its `games` collection
		// filter mirrors the media JSON error rules per element. The mode name stays for packs and manifests that still
		// say `uses: legacy/igdb_json`.
		return formatAdapterDSLV2CompanionJSON("igdb", trimmed, origURL)
	}
	if mode == "tvmaze_json" {
		// commerce-social/tvmaze is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("tvmaze", trimmed, origURL)
	}
	switch mode {
	case "tmdb_json":
		// Both TMDB twin routes share the manifest's pure-data dslV2 spec; keep the legacy mode name compiled in for
		// signed packs and older manifests.
		return formatAdapterDSLV2CompanionJSON("tmdb", trimmed, origURL)
	case "musicbrainz_json":
		// musicbrainz-coverart's musicbrainz.org /ws/2/ route runs its pure-data dslV2 spec.
		return formatAdapterDSLV2HostRouteJSON("musicbrainz-coverart", "musicbrainz.org", trimmed, origURL)
	case "podcast_index_json":
		// Both podcast-index twin routes inherit the manifest's shared pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("podcast-index", trimmed, origURL)
	}
	return nil, false
}

// FormatMediaLyricsTextDoc formats a media and lyrics text twin payload (`imdb_datasets_tsv`).
func FormatMediaLyricsTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsMediaLyricsTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > mediaMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, mediaMaxTextBytes)
	}
	// imdb-datasets TSV twin route runs on pure-data dslV2 (`source.delimited` raw TSV mode).
	return formatAdapterDSLV2DelimitedRouteParams("imdb-datasets", rawBody, origURL, params)
}
