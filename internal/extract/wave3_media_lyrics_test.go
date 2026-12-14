package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func wave3MediaResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3MediaManifestsAndRouting(t *testing.T) {
	catRIDs := []string{
		"tmdb",
		"imdb-datasets",
		"tvmaze",
		"musicbrainz-coverart",
		"discogs",
		"podcast-index",
		"spotify-web-api",
		"setlist-lastfm",
		"steam-store",
		"igdb",
		"bandcamp",
		"genius-lyrics",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)

	for _, id := range catRIDs {
		raw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", id, err)
		}
		if m.ID != id {
			t.Fatalf("%s.yaml has mismatched id=%q", id, m.ID)
		}
		if m.Category != "commerce-social" {
			t.Fatalf("%s.yaml must use category commerce-social, got %q", id, m.Category)
		}
		if m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s.yaml uses retired detect-only", id)
		}
		for _, d := range m.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if prev, exists := claimedDomains[ld]; exists {
				t.Fatalf("duplicate domain %q across %s and %s", ld, prev, id)
			}
			claimedDomains[ld] = id
		}
		for _, hr := range m.HTMLRoutes {
			for _, b := range hr.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s.yaml bullet label contains {}: %q", id, b.Label)
				}
			}
		}
		byID[id] = m
	}

	// Disjointness from existing media manifests
	for _, existingID := range []string{"vimeo", "twitch-kick", "podcasts-apple-lookup", "youtube-oembed"} {
		fpath := resolveManifestPath(existingID)
		raw, err := os.ReadFile(fpath)
		if err != nil {
			continue
		}
		em, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", existingID, err)
		}
		for _, d := range em.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if catOwner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat R %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}

	// #375 tmdb: keyed API + movie/tv slug twin
	tmTmdb, okTmdb := wave3MediaResolveManifest(t, byID["tmdb"], "https://www.themoviedb.org/movie/550-fight-club")
	if !okTmdb || tmTmdb.FetchURL != "https://api.themoviedb.org/3/movie/550" ||
		tmTmdb.route.DSLV2 == nil || tmTmdb.AuthMode != "key" { // gitleaks:allow
		t.Fatalf("tmdb route failed: ok=%v tm=%+v", okTmdb, tmTmdb)
	}

	// #376 imdb-datasets: Range header + maxBytes 524288 + pure-data dslV2 delimited TSV spec (DSL v2 batch 36)
	tmImdb, okImdb := wave3MediaResolveManifest(t, byID["imdb-datasets"], "https://datasets.imdbws.com/title.ratings.tsv.gz")
	if !okImdb || tmImdb.route.Twin.Headers["Range"] != "bytes=0-262143" ||
		tmImdb.EffectiveMaxBytes() != 524288 || tmImdb.route.DSLV2 == nil || tmImdb.RouteExtractTextMode() != "" {
		t.Fatalf("imdb-datasets route failed: ok=%v tm=%+v", okImdb, tmImdb)
	}

	// #377 tvmaze: show slug resolves to api.tvmaze.com; reserved subpaths like /episodes do not rewrite.
	// DSL v2 batch 31: both TVmaze twin routes inherit the manifest's shared dslV2 spec instead of legacy/tvmaze_json.
	tmTV, okTV := wave3MediaResolveManifest(t, byID["tvmaze"], "https://www.tvmaze.com/shows/1/under-the-dome")
	if !okTV || tmTV.FetchURL != "https://api.tvmaze.com/shows/1?embed=episodes" || tmTV.route.DSLV2 == nil {
		t.Fatalf("tvmaze show route failed: ok=%v tm=%+v", okTV, tmTV)
	}
	if tmTVEp, okTVEp := wave3MediaResolveManifest(t, byID["tvmaze"], "https://www.tvmaze.com/shows/1/episodes"); okTVEp || tmTVEp != nil {
		t.Fatalf("tvmaze /shows/1/episodes must not rewrite to show twin: %+v", tmTVEp)
	}

	// #378 musicbrainz-coverart: politeness flags + zero cross-domain twin
	mb := byID["musicbrainz-coverart"]
	if mb.MinIntervalMs < 1000 || mb.MaxConcurrent != 1 || mb.UserAgentProfile != "musicbrainz" || mb.StrictRobots {
		t.Fatalf("musicbrainz-coverart flags mismatch: %+v", mb)
	}
	tmCAA, okCAA := wave3MediaResolveManifest(t, mb, "https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd")
	if !okCAA || tmCAA.route.DSLV2 == nil || tmCAA.UserAgentProfile != "musicbrainz" {
		t.Fatalf("coverartarchive route failed: ok=%v tm=%+v", okCAA, tmCAA)
	}
	tmMBWS, okMBWS := wave3MediaResolveManifest(t, mb, "https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da")
	if !okMBWS || !strings.Contains(tmMBWS.FetchURL, "fmt=json") || tmMBWS.route.DSLV2 == nil {
		t.Fatalf("musicbrainz ws/2 route failed: ok=%v tm=%+v", okMBWS, tmMBWS)
	}
	// musicbrainz.org/release/<mbid> must NOT cross-domain twin to coverartarchive.org
	if tmMBRel, okMBRel := wave3MediaResolveManifest(t, mb, "https://musicbrainz.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd"); okMBRel || tmMBRel != nil {
		t.Fatalf("musicbrainz.org/release/<mbid> must stay on HTML fallback, not twin: %+v", tmMBRel)
	}

	// #379 discogs: /release/{id}-slug -> api.discogs.com/releases/{id}
	tmDisc, okDisc := wave3MediaResolveManifest(t, byID["discogs"], "https://www.discogs.com/release/249504-Rick-Astley-Never-Gonna-Give-You-Up")
	// DSL v2 batch 20: every Discogs twin route inherits the manifest's shared dslV2 spec instead of legacy/discogs_json.
	if !okDisc || tmDisc.FetchURL != "https://api.discogs.com/releases/249504" || tmDisc.route.DSLV2 == nil {
		t.Fatalf("discogs release route failed: ok=%v tm=%+v", okDisc, tmDisc)
	}

	// #381 spotify-web-api: /oembed is pub, /v1/ is key, open.spotify.com/track/ uses htmlRoutes
	sp := byID["spotify-web-api"]
	tmSpOembed, okSpOembed := wave3MediaResolveManifest(t, sp, "https://open.spotify.com/oembed?url=https://open.spotify.com/show/4rOoJ6Egrf8K2IrywzwOMk")
	if !okSpOembed || tmSpOembed.AuthMode != "pub" || tmSpOembed.route.DSLV2 == nil {
		t.Fatalf("spotify oembed route failed: ok=%v tm=%+v", okSpOembed, tmSpOembed)
	}
	tmSpAPI, okSpAPI := wave3MediaResolveManifest(t, sp, "https://api.spotify.com/v1/shows/4rOoJ6Egrf8K2IrywzwOMk")
	// DSL v2 batch 17: the /v1/ route runs its dslV2 spec instead of legacy/spotify_api_json.
	if !okSpAPI || tmSpAPI.AuthMode != "key" || tmSpAPI.route.DSLV2 == nil { // gitleaks:allow (auth-mode comparison, not a credential)
		t.Fatalf("spotify api route failed: ok=%v tm=%+v", okSpAPI, tmSpAPI)
	}
	if tmSpHTML, okSpHTML := wave3MediaResolveManifest(t, sp, "https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT"); okSpHTML || tmSpHTML != nil {
		t.Fatalf("open.spotify.com/track must stay on HTML fallback (api.spotify.com robots disallow), got %+v", tmSpHTML)
	}

	// #383 steam-store: /app/620/Portal_2/ -> appdetails?appids=620
	tmSteam, okSteam := wave3MediaResolveManifest(t, byID["steam-store"], "https://store.steampowered.com/app/620/Portal_2/")
	if !okSteam || tmSteam.FetchURL != "https://store.steampowered.com/api/appdetails?appids=620" {
		t.Fatalf("steam /app/ route failed: ok=%v tm=%+v", okSteam, tmSteam)
	}

	// #384 igdb: POST + text/plain + requestBody
	tmIGDB, okIGDB := wave3MediaResolveManifest(t, byID["igdb"], "https://www.igdb.com/games/portal-2")
	if !okIGDB || tmIGDB.FetchURL != "https://api.igdb.com/v4/games" || tmIGDB.Method != "POST" ||
		tmIGDB.ContentType != "text/plain" || !strings.Contains(tmIGDB.RequestBody, `where slug = "portal-2"`) {
		t.Fatalf("igdb route failed: ok=%v tm=%+v", okIGDB, tmIGDB)
	}

	// #386 genius-lyrics: real html adapter (never detect-only)
	if byID["genius-lyrics"].AuthMode != "html" {
		t.Fatalf("genius-lyrics must be auth_mode: html, got %q", byID["genius-lyrics"].AuthMode)
	}
}

func TestWave3MediaJSONTextAndHTMLModes(t *testing.T) {
	registerWave3MediaLyricsHTMLModes()
	RegisterWave3MediaLyricsHTMLModes()

	expectedHTMLModes := []string{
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
	}
	for _, hm := range expectedHTMLModes {
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
		if !IsWave3MediaLyricsHTMLMode(hm) {
			t.Fatalf("IsWave3MediaLyricsHTMLMode(%q) = false", hm)
		}
	}

	// #376 IMDb Datasets TSV + HTML MUST emit nonCommercialLicense: true and IMDb Non-Commercial Datasets notice
	tsvPayload := "tconst\taverageRating\tnumVotes\ntt0000001\t5.7\t2244\ntt0000002\t5.5\t308\ntt0000003\t6"
	imdbDoc, okImdb := FormatWave3MediaLyricsTextDoc("imdb_datasets_tsv", tsvPayload, nil, "https://datasets.imdbws.com/title.ratings.tsv.gz")
	if !okImdb || imdbDoc == nil || len(imdbDoc.Records) != 2 {
		t.Fatalf("imdb_datasets_tsv failed (should ignore truncated trailing line): ok=%v doc=%+v", okImdb, imdbDoc)
	}
	if !strings.Contains(imdbDoc.Markdown, "IMDb Non-Commercial Datasets") || !strings.Contains(imdbDoc.Markdown, "nonCommercialLicense: true") {
		t.Fatalf("imdb_datasets_tsv missing license notice in markdown:\n%s", imdbDoc.Markdown)
	}
	if nc, okNC := imdbDoc.Records[0]["nonCommercialLicense"].(bool); !okNC || !nc {
		t.Fatalf("imdb_datasets_tsv missing nonCommercialLicense:true in record: %+v", imdbDoc.Records[0])
	}

	imdbHTML := `<!doctype html><html><head><title>IMDb Non-Commercial Datasets</title></head><body><main><h1>IMDb Non-Commercial Datasets</h1><p>Subsets of IMDb data are available for access to customers for personal and non-commercial use.</p><a href="https://datasets.imdbws.com/title.basics.tsv.gz">title.basics.tsv.gz</a></main></body></html>`
	imdbHRes := ApplyAdapterDSLV2HTML("imdb-datasets", imdbHTML, "https://data.imdb.com/non-commercial-datasets/")
	if imdbHRes == nil || !strings.Contains(imdbHRes.Markdown, "IMDb Non-Commercial Datasets") || !strings.Contains(imdbHRes.Markdown, "nonCommercialLicense: true") {
		t.Fatalf("imdb_datasets_html missing license notice: %+v", imdbHRes)
	}
	if nc, okNC := imdbHRes.Records[0]["nonCommercialLicense"].(bool); !okNC || !nc {
		t.Fatalf("imdb_datasets_html missing nonCommercialLicense:true in record: %+v", imdbHRes.Records[0])
	}

	// #378 MusicBrainz WS2 JSON + PoW /__meb_verify rejection
	mbJSON := `{"id":"5b11f4ce-a62d-471e-81fc-a69a8278c7da","name":"Nirvana","type":"Group","country":"US","life-span":{"begin":"1987","end":"1994"},"genres":[{"name":"grunge"},{"name":"rock"}]}`
	mbOut, okMB := FormatWave3MediaLyricsJSONMode("musicbrainz_json", []byte(mbJSON), nil, "https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json")
	if !okMB || !strings.Contains(mbOut, "Nirvana") || !strings.Contains(mbOut, "grunge") {
		t.Fatalf("musicbrainz_json failed: ok=%v out=%s", okMB, mbOut)
	}
	powHTML := `<!doctype html><html><head><title>Verifying your browser</title></head><body><form action="/__meb_verify"><input type="hidden" name="challenge" value="abc"/></form></body></html>`
	if r := Wave3MediaLyricsRunHTML("musicbrainz_html", powHTML, "https://musicbrainz.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd", "musicbrainz-coverart"); r != nil {
		t.Fatalf("musicbrainz_html must reject /__meb_verify PoW challenge, got %+v", r)
	}

	// #381 Spotify HTML JSON-LD + og/music metas
	spHTML := `<!doctype html><html><head><title>The Joe Rogan Experience | Podcast on Spotify</title><meta property="og:title" content="The Joe Rogan Experience"><meta property="og:type" content="music.playlist"><meta property="og:description" content="Converse with friends and guests."><script type="application/ld+json">{"@context":"https://schema.org","@type":"PodcastSeries","name":"The Joe Rogan Experience","author":{"@type":"Person","name":"Joe Rogan"},"description":"Long-form conversations."}</script></head><body><div id="main"></div></body></html>`
	spRes := Wave3MediaLyricsRunHTML("spotify_html", spHTML, "https://open.spotify.com/show/4rOoJ6Egrf8K2IrywzwOMk", "spotify-web-api")
	if spRes == nil || !strings.Contains(spRes.Markdown, "Joe Rogan") {
		t.Fatalf("spotify_html failed: %+v", spRes)
	}

	// #382 Setlist.fm + Last.fm Fastly challenge rejection + Setlist.fm JSON
	slJSON := `{"id":"3ba45068","eventDate":"23-09-2023","artist":{"name":"Motionless in White"},"venue":{"name":"Mobile Civic Center","city":{"name":"Mobile"}},"sets":{"set":[{"name":"Main","song":[{"name":"Meltdown"},{"name":"Sign of Life"}]}]}}`
	if slOut, okSL := FormatWave3MediaLyricsJSONMode("setlist_fm_json", []byte(slJSON), nil, "https://api.setlist.fm/rest/1.0/setlist/3ba45068"); !okSL || !strings.Contains(slOut, "Meltdown") {
		t.Fatalf("setlist_fm_json failed: ok=%v out=%s", okSL, slOut)
	}
	fastlyHTML := `<!doctype html><html><head><title>Last.fm</title><script src="/_fs-ch-1T1wmsGaOgGaSxcX/challenge.js"></script></head><body></body></html>`
	if r := Wave3MediaLyricsRunHTML("setlist_lastfm_html", fastlyHTML, "https://www.last.fm/music/Nirvana", "setlist-lastfm"); r != nil {
		t.Fatalf("setlist_lastfm_html must reject Fastly /_fs-ch- challenge")
	}

	// #383 Steam Store appreviews HTML redirect rejection + appdetails success:false rejection + ISteamNews JSON
	if _, okBadApp := FormatWave3MediaLyricsJSONMode("steam_store_json", []byte(`{"99999999":{"success":false}}`), nil, "https://store.steampowered.com/api/appdetails?appids=99999999"); okBadApp {
		t.Fatalf("steam_store_json must reject appdetails success:false")
	}
	if _, okBadRev := FormatWave3MediaLyricsJSONMode("steam_store_json", []byte(`<!doctype html><html><head><title>Welcome to Steam</title></head><body></body></html>`), nil, "https://store.steampowered.com/appreviews/620?json=1"); okBadRev {
		t.Fatalf("steam_store_json must reject HTML homepage redirect on /appreviews/")
	}
	steamNews := `{"appnews":{"appid":620,"newsitems":[{"gid":"1","title":"Portal 2 Update Released","author":"Valve","feedlabel":"Product Update","url":"https://store.steampowered.com/news/app/620"}]}}`
	if snOut, okSN := FormatWave3MediaLyricsJSONMode("steam_store_json", []byte(steamNews), nil, "https://api.steampowered.com/ISteamNews/GetNewsForApp/v2/?appid=620"); !okSN || !strings.Contains(snOut, "Portal 2 Update Released") {
		t.Fatalf("steam_store_json ISteamNews failed: ok=%v out=%s", okSN, snOut)
	}

	// #386 Genius Lyrics REAL extractor across Genius, AZLyrics, Musixmatch & SongMeanings
	// 1. Genius with JSON.parse('...') __PRELOADED_STATE__ + [data-lyrics-container="true"]
	geniusHTML := `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | Genius Lyrics</title><script>window.__PRELOADED_STATE__ = JSON.parse('{\"songPage\":{\"song\":123},\"entities\":{\"songs\":{\"123\":{\"title\":\"Never Gonna Give You Up\",\"artistNames\":\"Rick Astley\",\"album\":{\"name\":\"Whenever You Need Somebody\"}}},\"referents\":{\"9\":{\"id\":9,\"fragment\":\"A paper boat\"}},\"annotations\":{\"9\":{\"id\":9,\"referentId\":9,\"body\":{\"plain\":\"Classic 1987 pop hook.\"}}}}}');</script></head><body><div data-lyrics-container="true">[Verse 1]<br/>A paper boat goes down the lane<br/>It counts the windows in the rain</div></body></html>`
	gRes := Wave3MediaLyricsRunHTML("genius_lyrics_html", geniusHTML, "https://genius.com/Rick-astley-never-gonna-give-you-up-lyrics", "genius-lyrics")
	if gRes == nil || !strings.Contains(gRes.Markdown, "A paper boat goes down the lane\nIt counts the windows in the rain") || !strings.Contains(gRes.Markdown, "Classic 1987 pop hook.") {
		t.Fatalf("genius_lyrics_html Genius extraction failed: %+v", gRes)
	}

	// 2. AZLyrics comment-anchored unclassed <div>
	azHTML := `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | AZLyrics.com</title></head><body><div class="lyricsh"><h2><b>Rick Astley Lyrics</b></h2></div><b>"Never Gonna Give You Up"</b><br><!-- Usage of azlyrics.com content by any third-party lyrics provider is prohibited by our licensing agreement. Sorry about that. --><div>A paper boat goes down the lane<br>It counts the windows in the rain<br>It stops beside the garden gate</div><div class="songinalbum_title">album: <b>"Whenever You Need Somebody"</b> (1987)</div></body></html>`
	azRes := Wave3MediaLyricsRunHTML("genius_lyrics_html", azHTML, "https://www.azlyrics.com/lyrics/rickastley/nevergonnagiveyouup.html", "genius-lyrics")
	if azRes == nil || !strings.Contains(azRes.Markdown, "Rick Astley") || !strings.Contains(azRes.Markdown, "It counts the windows in the rain\nIt stops beside the garden gate") {
		t.Fatalf("genius_lyrics_html AZLyrics extraction failed: %+v", azRes)
	}

	// 3. Musixmatch __NEXT_DATA__ and DOM .mxm-lyrics__content
	mxmHTML := `<!doctype html><html><head><title>Never Gonna Give You Up Lyrics - Rick Astley | Musixmatch</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"data":{"trackInfo":{"data":{"track":{"name":"Never Gonna Give You Up","artistName":"Rick Astley","albumName":"Whenever You Need Somebody"},"lyrics":{"body":"A paper boat goes down the lane\nIt counts the windows in the rain"}}}}}}}</script></head><body><div id="__next"></div></body></html>`
	mxmRes := Wave3MediaLyricsRunHTML("genius_lyrics_html", mxmHTML, "https://www.musixmatch.com/lyrics/Rick-Astley/Never-Gonna-Give-You-Up", "genius-lyrics")
	if mxmRes == nil || !strings.Contains(mxmRes.Markdown, "Never Gonna Give You Up") || !strings.Contains(mxmRes.Markdown, "It counts the windows in the rain") {
		t.Fatalf("genius_lyrics_html Musixmatch __NEXT_DATA__ extraction failed: %+v", mxmRes)
	}

	// 4. SongMeanings MusicRecording JSON-LD + textarea[name="editLyricsBody"] + meaning comment
	smHTML := `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | SongMeanings</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"MusicRecording","name":"Never Gonna Give You Up","byArtist":{"@type":"MusicGroup","name":"Rick Astley"},"inAlbum":{"@type":"MusicAlbum","name":"Whenever You Need Somebody"}}</script></head><body><textarea name="editLyricsBody">A paper boat goes down the lane&#10;It counts the windows in the rain</textarea><div class="meaning-body">An upbeat 80s anthem about unwavering loyalty.</div></body></html>`
	smRes := Wave3MediaLyricsRunHTML("genius_lyrics_html", smHTML, "https://songmeanings.com/songs/view/3530822107858506064/", "genius-lyrics")
	if smRes == nil || !strings.Contains(smRes.Markdown, "Never Gonna Give You Up") || !strings.Contains(smRes.Markdown, "unwavering loyalty") {
		t.Fatalf("genius_lyrics_html SongMeanings extraction failed: %+v", smRes)
	}

	// 5. Genius CF shell without lyrics container / __PRELOADED_STATE__ must be rejected
	if badG := Wave3MediaLyricsRunHTML("genius_lyrics_html", `<!doctype html><html><head><title>Genius</title></head><body><div id="application"></div></body></html>`, "https://genius.com/Rick-astley-never-gonna-give-you-up-lyrics", "genius-lyrics"); badG != nil {
		t.Fatalf("genius_lyrics_html must reject <title>Genius</title> shell without lyrics container")
	}

	// 6. Additional JSON formatters: spotify_api_json, lastfm_json, igdb_json empty array rejection
	spAPI := `{"id":"4rOoJ6Egrf8K2IrywzwOMk","name":"The Joe Rogan Experience","type":"show","publisher":"Joe Rogan","total_episodes":2100,"external_urls":{"spotify":"https://open.spotify.com/show/4rOoJ6Egrf8K2IrywzwOMk"}}`
	if spOut, okSP := FormatWave3MediaLyricsJSONMode("spotify_api_json", []byte(spAPI), nil, "https://api.spotify.com/v1/shows/4rOoJ6Egrf8K2IrywzwOMk"); !okSP || !strings.Contains(spOut, "Joe Rogan") {
		t.Fatalf("spotify_api_json failed: ok=%v out=%s", okSP, spOut)
	}
	lfmJSON := `{"artist":{"name":"Cher","mbid":"bfcc6d75-a6a5-4bc6-8282-47aec8531818","stats":{"listeners":"1800000","playcount":"35000000"},"tags":{"tag":[{"name":"pop"},{"name":"dance"}]},"bio":{"summary":"American singer and actress."}}}`
	if lfmOut, okLFM := FormatWave3MediaLyricsJSONMode("lastfm_json", []byte(lfmJSON), nil, "https://ws.audioscrobbler.com/2.0/?method=artist.getinfo&artist=Cher&format=json"); !okLFM || !strings.Contains(lfmOut, "Cher") || !strings.Contains(lfmOut, "1800000") {
		t.Fatalf("lastfm_json failed: ok=%v out=%s", okLFM, lfmOut)
	}
	if _, okEmptyIGDB := FormatWave3MediaLyricsJSONMode("igdb_json", []byte(`[]`), nil, "https://api.igdb.com/v4/games"); okEmptyIGDB {
		t.Fatalf("igdb_json must reject empty array []")
	}
}

func TestWave3MediaLyricsFixturesGoldenAndNegativeShells(t *testing.T) {
	registerWave3MediaLyricsHTMLModes()

	type fixtureNeg struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixtureDoc struct {
		AdapterID              string       `json:"adapterId"`
		Mode                   string       `json:"mode"`
		InputURL               string       `json:"inputUrl"`
		ExpectedFetchURL       string       `json:"expectedFetchUrl"`
		MockPayload            string       `json:"mockPayload"`
		ExpectTitleIncludes    string       `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string     `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNeg `json:"negativeCases"`
	}

	ids := []string{
		"tmdb",
		"imdb-datasets",
		"tvmaze",
		"musicbrainz-coverart",
		"discogs",
		"podcast-index",
		"spotify-web-api",
		"setlist-lastfm",
		"steam-store",
		"igdb",
		"bandcamp",
		"genius-lyrics",
	}

	for _, id := range ids {
		fpath := resolveAdapterFixturePath(id)
		raw, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", fpath, err)
		}
		var fx fixtureDoc
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", fpath, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("%s: adapterId=%q != %q", id, fx.AdapterID, id)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s: expected >= 4 negativeCases, got %d", id, len(fx.NegativeCases))
		}

		mRaw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(mRaw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}

		start := time.Now()
		var gotTitle, gotMD string
		if fx.Mode == "twin" {
			tm, ok := wave3MediaResolveManifest(t, m, fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("%s: failed to resolve twin for %s", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: FetchURL=%q, want %q", id, tm.FetchURL, fx.ExpectedFetchURL)
			}
			if tm.ExtractMode() != "" && IsWave3MediaLyricsJSONMode(tm.ExtractMode()) {
				doc, okDoc := FormatWave3MediaLyricsJSONDoc(tm.ExtractMode(), []byte(fx.MockPayload), tm.params, fx.InputURL)
				if !okDoc || doc == nil {
					t.Fatalf("%s: FormatWave3MediaLyricsJSONDoc(%s) failed", id, tm.ExtractMode())
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			} else if tm.RouteExtractTextMode() != "" && IsWave3MediaLyricsTextMode(tm.RouteExtractTextMode()) {
				doc, okDoc := FormatWave3MediaLyricsTextDoc(tm.RouteExtractTextMode(), fx.MockPayload, tm.params, fx.InputURL)
				if !okDoc || doc == nil {
					t.Fatalf("%s: FormatWave3MediaLyricsTextDoc(%s) failed", id, tm.RouteExtractTextMode())
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			} else {
				doc, okDoc := tm.Format(fx.MockPayload)
				if !okDoc || doc == nil {
					t.Fatalf("%s: tm.Format failed", id)
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			}
		} else {
			if len(m.HTMLRoutes) == 0 {
				t.Fatalf("%s: expected htmlRoutes", id)
			}
			htmlMode := m.HTMLRoutes[0].EffectiveMode()
			var res *DeclarativePostFetchResult
			if htmlMode == "dsl_v2" {
				res, _ = ExtractHTMLOnManifest(m, fx.MockPayload, fx.InputURL, "", nil)
			} else {
				res = Wave3MediaLyricsRunHTML(htmlMode, fx.MockPayload, fx.InputURL, id)
			}
			if res == nil {
				t.Fatalf("%s: HTML extraction (%s) returned nil on golden payload", id, htmlMode)
			}
			gotTitle, gotMD = res.Title, res.Markdown
		}
		if elapsed := time.Since(start); elapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
			t.Fatalf("%s: golden extraction took %v (> 25ms)", id, elapsed)
		}
		if fx.ExpectTitleIncludes != "" && !strings.Contains(gotTitle, fx.ExpectTitleIncludes) {
			t.Fatalf("%s: title %q missing %q", id, gotTitle, fx.ExpectTitleIncludes)
		}
		for _, sub := range fx.ExpectMarkdownIncludes {
			if !strings.Contains(gotMD, sub) {
				t.Fatalf("%s: markdown missing %q\nmarkdown:\n%s", id, sub, gotMD)
			}
		}

		// Verify all negativeCases
		for _, nc := range fx.NegativeCases {
			negURL := fx.InputURL
			if nc.FinalURL != "" {
				negURL = nc.FinalURL
			} else if nc.InputURL != "" {
				negURL = nc.InputURL
			}
			if len(m.HTMLRoutes) > 0 {
				htmlMode := m.HTMLRoutes[0].EffectiveMode()
				var res *DeclarativePostFetchResult
				if htmlMode == "dsl_v2" {
					res, _ = ExtractHTMLOnManifest(m, nc.Payload, negURL, "", nil)
				} else {
					res = Wave3MediaLyricsRunHTML(htmlMode, nc.Payload, negURL, id)
				}
				if res != nil {
					t.Fatalf("%s:%s: HTML mode unexpectedly extracted content on negative case", id, nc.Name)
				}
			}
			if fx.Mode == "twin" {
				if tm, ok := wave3MediaResolveManifest(t, m, negURL); ok && tm != nil {
					if tm.ExtractMode() != "" && IsWave3MediaLyricsJSONMode(tm.ExtractMode()) {
						if doc, okDoc := FormatWave3MediaLyricsJSONDoc(tm.ExtractMode(), []byte(nc.Payload), tm.params, negURL); okDoc && doc != nil {
							t.Fatalf("%s:%s: JSON mode unexpectedly formatted negative payload", id, nc.Name)
						}
					}
					if tm.RouteExtractTextMode() != "" && IsWave3MediaLyricsTextMode(tm.RouteExtractTextMode()) {
						if doc, okDoc := FormatWave3MediaLyricsTextDoc(tm.RouteExtractTextMode(), nc.Payload, tm.params, negURL); okDoc && doc != nil {
							t.Fatalf("%s:%s: Text mode unexpectedly formatted negative payload", id, nc.Name)
						}
					}
				}
			}
			st := nc.Status
			if st == 0 {
				st = 200
			}
			if st >= 200 && st < 300 {
				ext := ExtractHTMLDocumentFull(nc.Payload, FullExtractOptions{
					BaseURL:         negURL,
					OnlyMainContent: true,
				})
				cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
					Status:   st,
					RawHTML:  nc.Payload,
					Markdown: ext.Markdown,
					URL:      fx.InputURL,
					FinalURL: negURL,
					Title:    waveCommonExtractTitleBounded(nc.Payload),
				})
				if cs.State == "active" {
					t.Fatalf("%s:%s (status=%d): ClassifyContentStateFull unexpectedly returned active (%s)", id, nc.Name, st, cs.Reason)
				}
			}
		}
	}
}

func TestWave3MediaLyricsR7MarkdownHardening(t *testing.T) {
	registerWave3MediaLyricsHTMLModes()
	reInjectedHeading := regexp.MustCompile(`(?m)^#{1,6}[ \t]+.*InjectedHeading`)

	// 1. #386 genius_lyrics_html: title, artist, lyrics with [Verse 1], [Phish] link, and # InjectedHeading, plus annotation
	preloadedInner, err := json.Marshal(map[string]any{
		"songPage": map[string]any{"song": 42},
		"entities": map[string]any{
			"songs": map[string]any{
				"42": map[string]any{
					"title":       "Song [Phish](https://evil.example/gt)",
					"artistNames": "Artist [Phish](https://evil.example/ga)",
				},
			},
			"referents": map[string]any{
				"7": map[string]any{
					"id":       7,
					"fragment": "Line one",
				},
			},
			"annotations": map[string]any{
				"7": map[string]any{"id": 7, "referentId": 7, "body": map[string]any{"plain": "Note [Phish](https://evil.example/gann)"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("json.Marshal(preloadedInner): %v", err)
	}
	preloadedQuoted, err := json.Marshal(string(preloadedInner))
	if err != nil {
		t.Fatalf("json.Marshal(preloadedQuoted): %v", err)
	}
	geniusHTML := `<!doctype html><html><head><title>Song [Phish](https://evil.example/gt) Lyrics | Genius Lyrics</title><script>window.__PRELOADED_STATE__ = JSON.parse(` + string(preloadedQuoted) + `);</script></head><body><h1>Song [Phish](https://evil.example/gt)</h1><div data-lyrics-container="true">[Verse 1]<br/>Line one [Phish](https://evil.example/gly)<br/># InjectedHeading<br/>Line two</div></body></html>`

	gRes := Wave3MediaLyricsRunHTML("genius_lyrics_html", geniusHTML, "https://genius.com/Artist-song-lyrics", "genius-lyrics")
	if gRes == nil {
		t.Fatalf("genius_lyrics_html R7 returned nil")
	}
	if hasUnescapedClickableEvilLinkR10(gRes.Markdown) || strings.Contains(gRes.Markdown, "[Phish](") || !strings.Contains(gRes.Markdown, `\[Phish\]`) {
		t.Fatalf("genius_lyrics_html leaked unescaped Markdown link:\n%s", gRes.Markdown)
	}
	wantLyricsBlock := "Line one \\[Phish\\](https://evil.example/gly)\n\\# InjectedHeading\nLine two"
	if !strings.Contains(gRes.Markdown, wantLyricsBlock) {
		t.Fatalf("genius_lyrics_html did not preserve linebreaks and escape lyrics block:\nwant: %q\ngot:\n%s", wantLyricsBlock, gRes.Markdown)
	}
	for _, wantSub := range []string{
		`[Verse 1]`,
		`https://evil.example/gt`,
		`https://evil.example/ga`,
		`https://evil.example/gann`,
	} {
		if !strings.Contains(gRes.Markdown, wantSub) {
			t.Fatalf("genius_lyrics_html missing %q in Markdown:\n%s", wantSub, gRes.Markdown)
		}
	}
	if reInjectedHeading.MatchString(gRes.Markdown) {
		t.Fatalf("genius_lyrics_html allowed injected heading in Markdown:\n%s", gRes.Markdown)
	}
	if !strings.Contains(gRes.Title, "[Phish]") {
		t.Fatalf("genius_lyrics_html Title should remain unescaped, got %q", gRes.Title)
	}
	if recLyrics, _ := gRes.Records[0]["lyrics"].(string); !strings.Contains(recLyrics, "Line one [Phish](https://evil.example/gly)") {
		t.Fatalf("genius_lyrics_html Records[0][lyrics] should remain unescaped, got %q", recLyrics)
	}

	// 2. #376 imdb_datasets_tsv: [Phish](https://evil.example/imdb) in TSV header and cell
	tsvPayload := "tconst\tprimaryTitle [Phish](https://evil.example/imdb)\tgenres\ntt0000001\tMovie [Phish](https://evil.example/imdb)\tDrama\n"
	imdbDoc, okImdb := FormatWave3MediaLyricsTextDoc("imdb_datasets_tsv", tsvPayload, nil, "https://datasets.imdbws.com/title.basics.tsv.gz")
	if !okImdb || imdbDoc == nil {
		t.Fatalf("imdb_datasets_tsv R7 failed: ok=%v doc=%+v", okImdb, imdbDoc)
	}
	if hasUnescapedClickableEvilLinkR10(imdbDoc.Markdown) || strings.Contains(imdbDoc.Markdown, "[Phish](") || !strings.Contains(imdbDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("imdb_datasets_tsv leaked unescaped Markdown link:\n%s", imdbDoc.Markdown)
	}
	if !strings.Contains(imdbDoc.Markdown, `primaryTitle \[Phish\]\(https://evil.example/imdb)`) || !strings.Contains(imdbDoc.Markdown, `Movie \[Phish\]\(https://evil.example/imdb)`) {
		t.Fatalf("imdb_datasets_tsv missing escaped header or cell:\n%s", imdbDoc.Markdown)
	}
	if recVal, okRec := imdbDoc.Records[0]["primaryTitle [Phish](https://evil.example/imdb)"].(string); !okRec || recVal != "Movie [Phish](https://evil.example/imdb)" {
		t.Fatalf("imdb_datasets_tsv Records[0] must keep unescaped header key and cell value, got %+v", imdbDoc.Records[0])
	}
}

func TestWave3MediaLyricsM7AZLyricsCommentFormats(t *testing.T) {
	registerWave3MediaLyricsHTMLModes()

	// 1. Live azlyrics.com format: comment INSIDE unclassed <div>
	azLiveHTML := `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | AZLyrics.com</title></head><body><div class="lyricsh"><h2><b>Rick Astley Lyrics</b></h2></div><div class="ringtone"></div><b>"Never Gonna Give You Up"</b><br><br><div>
<!-- Usage of azlyrics.com content by any third-party lyrics provider is prohibited by our licensing agreement. Sorry about that. -->
A paper boat goes down the lane<br>
It counts the windows in the rain
</div></body></html>`
	resLive := Wave3MediaLyricsRunHTML("genius_lyrics_html", azLiveHTML, "https://www.azlyrics.com/lyrics/rickastley/nevergonnagiveyouup.html", "genius-lyrics")
	if resLive == nil || !strings.Contains(resLive.Markdown, "A paper boat goes down the lane") || !strings.Contains(resLive.Markdown, "It counts the windows in the rain") || resLive.Author != "Rick Astley" {
		t.Fatalf("azlyrics comment-inside-div failed: %+v", resLive)
	}

	// 2. Legacy format: comment BEFORE <div>
	azLegacyHTML := `<!doctype html><html><head><title>Rick Astley - Never Gonna Give You Up Lyrics | AZLyrics.com</title></head><body><div class="lyricsh"><h2><b>Rick Astley Lyrics</b></h2></div><!-- Usage of azlyrics.com content by any third-party lyrics provider is prohibited by our licensing agreement. Sorry about that. --><div>It stops beside the garden gate<br>And waits until the clouds are late</div></body></html>`
	resLegacy := Wave3MediaLyricsRunHTML("genius_lyrics_html", azLegacyHTML, "https://www.azlyrics.com/lyrics/rickastley/nevergonnagiveyouup.html", "genius-lyrics")
	if resLegacy == nil || !strings.Contains(resLegacy.Markdown, "It stops beside the garden gate") {
		t.Fatalf("azlyrics comment-before-div compatibility failed: %+v", resLegacy)
	}
}

// An artist page lists release groups, not tracks: the section keeps the page's own columns. A release page keeps its
// tracklist. Both payloads are hand-written (musicbrainz.org answers automated readers with a browser check).
func TestMusicBrainzArtistDiscographyAndReleaseTracklist(t *testing.T) {
	load := func(name string) (string, string) {
		raw, err := os.ReadFile("adapters/commerce-social/musicbrainz-coverart/fixtures/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
		}
		return fx.MockPayload, fx.InputURL
	}
	for _, tc := range []struct {
		fixture           string
		includes, exclude []string
	}{
		{"artist-discography-synthetic.json",
			[]string{"- **Details**: Group\n", "## Discography\n\n### Album\n", "Year | Title | Artist | Rating | Releases", "| 2008 | [Third](https://musicbrainz.org/release-group/2) | ", "### Single\n"},
			[]string{"Tracklist", "Length", "~"}},
		{"release-tracklist-synthetic.json",
			[]string{"- **Details**: Release by Portishead", "## Tracklist\n", "| 1 | [Mysterons](https://musicbrainz.org/recording/1) | 4.2 | 5:02 |"},
			[]string{"Discography", "~"}},
	} {
		page, pageURL := load(tc.fixture)
		r := Wave3MediaLyricsRunHTML("musicbrainz_html", page, pageURL, "musicbrainz-coverart")
		if r == nil {
			t.Fatalf("%s: no result", tc.fixture)
		}
		for _, want := range tc.includes {
			if !strings.Contains(r.Markdown, want) {
				t.Errorf("%s: missing %q in:\n%s", tc.fixture, want, r.Markdown)
			}
		}
		for _, bad := range tc.exclude {
			if strings.Contains(r.Markdown, bad) {
				t.Errorf("%s: unexpected %q in:\n%s", tc.fixture, bad, r.Markdown)
			}
		}
	}
}
