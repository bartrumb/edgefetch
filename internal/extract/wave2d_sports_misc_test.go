package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func wave2dSportsTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2dSportsTestMatchHTMLRoute(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (string, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	for _, hr := range m.HTMLRoutes {
		if _, ok := matchDeclarativeRoute(hr.Match, u, host, rawParts); ok {
			return hr.EffectiveMode(), true
		}
	}
	return "", false
}

func wave2dSportsDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc JSON: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2dSportsDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2dSportsMiscDispatchModePredicates(t *testing.T) {
	jsonModes := []string{
		"mlb_statsapi_json",
		"nhl_api_json",
		"strava_segments_json",
		"typeform_json",
	}
	for _, m := range jsonModes {
		if !IsWave2dSportsMiscJSONMode(m) {
			t.Fatalf("IsWave2dSportsMiscJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2dSportsMiscJSONMode("unknown_sports_json") {
		t.Fatalf("IsWave2dSportsMiscJSONMode(unknown_sports_json) = true, want false")
	}

	if !IsWave2dSportsMiscTextMode("public_share_csv") {
		t.Fatalf("IsWave2dSportsMiscTextMode(public_share_csv) = false, want true")
	}
	if IsWave2dSportsMiscTextMode("unknown_sports_text") {
		t.Fatalf("IsWave2dSportsMiscTextMode(unknown_sports_text) = true, want false")
	}

	htmlModes := []string{
		"mlb_statsapi_html",
		"nhl_api_html",
		"slideshare_html",
		"speakerdeck_html",
		"public_share_html",
		"typeform_html",
		"jotform_html",
	}
	for _, m := range htmlModes {
		if !IsWave2dSportsMiscHTMLMode(m) {
			t.Fatalf("IsWave2dSportsMiscHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2dSportsMiscHTMLMode("unknown_sports_html") {
		t.Fatalf("IsWave2dSportsMiscHTMLMode(unknown_sports_html) = true, want false")
	}
}

func TestWave2dSportsMiscManifestsParseAndRoutingGuards(t *testing.T) {
	slugs := []string{
		"mlb-statsapi",
		"nhl-api",
		"ncaa-espn",
		"strava-segments",
		"slide-decks",
		"public-share-links",
		"public-forms",
		"public-booking",
	}

	parsed := make(map[string]*DeclarativeAdapterManifest, len(slugs))
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("failed reading %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml) failed: %v", slug, err)
		}
		if m.ID != slug {
			t.Fatalf("%s.yaml ID=%q, want %q", slug, m.ID, slug)
		}
		for _, d := range m.Domains {
			if strings.Contains(d, "*") {
				t.Fatalf("%s.yaml has Rule 7 wildcard domain %q", slug, d)
			}
		}
		parsed[slug] = m
	}

	// #193 mlb-statsapi
	if m, ok := wave2dSportsTestResolveManifest(t, parsed["mlb-statsapi"], "https://statsapi.mlb.com/api/v1/schedule?sportId=1&date=2024-10-30"); !ok || m.route.DSLV2 == nil || m.ExtractMode() != "" {
		t.Fatalf("mlb-statsapi twin mismatch: ok=%v", ok)
	}
	if mode, ok := wave2dSportsTestMatchHTMLRoute(t, parsed["mlb-statsapi"], "https://www.mlb.com/dodgers"); !ok || mode != "dsl_v2" {
		t.Fatalf("mlb-statsapi html route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #194 nhl-api
	if m, ok := wave2dSportsTestResolveManifest(t, parsed["nhl-api"], "https://api-web.nhle.com/v1/standings/now"); !ok || m.route.DSLV2 == nil || m.ExtractMode() != "" {
		t.Fatalf("nhl-api twin mismatch: ok=%v", ok)
	}
	if mode, ok := wave2dSportsTestMatchHTMLRoute(t, parsed["nhl-api"], "https://www.nhl.com/standings"); !ok || mode != "dsl_v2" {
		t.Fatalf("nhl-api html route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #195 ncaa-espn (upgraded to auth_mode: pub with direct API JSON routes + ncaa_espn_html; never rewrites www.espn.com to site.api.espn.com)
	espn := parsed["ncaa-espn"]
	if espn.AuthMode != "pub" || !espn.StrictRobots || len(espn.Routes) < 4 || len(espn.HTMLRoutes) == 0 || espn.HTMLRoutes[0].EffectiveMode() != "ncaa_espn_html" {
		t.Fatalf("ncaa-espn upgraded contract mismatch: %+v", espn)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, espn, "https://www.espn.com/mlb/story/_/id/50328768/free-agency"); ok || m != nil {
		t.Fatalf("www.espn.com HTML must NOT twin-rewrite to site.api.espn.com, got %+v", m)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, espn, "https://sports.core.api.espn.com/v2/sports/football/leagues/nfl"); !ok || m.route.DSLV2 == nil || m.ExtractMode() != "" {
		t.Fatalf("ncaa-espn sports.core.api.espn.com route mismatch: ok=%v m=%+v", ok, m)
	}
	if res := classify.ClassifyDetectOnly("https://site.api.espn.com/apis/site/v2/sports/baseball/mlb/scoreboard", ""); res.Matched {
		t.Fatalf("expected retired ClassifyDetectOnly to return Matched=false, got %+v", res)
	}

	// #196 strava-segments
	strava := parsed["strava-segments"]
	if strava.AuthMode != "key" || !strava.StrictRobots {
		t.Fatalf("strava-segments policy mismatch: %+v", strava)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, strava, "https://www.strava.com/api/v3/segments/229781"); !ok || m.route.DSLV2 == nil || m.ExtractMode() != "" || m.AuthMode != "key" { // gitleaks:allow (auth-mode comparison, not a credential)
		t.Fatalf("strava-segments key twin mismatch: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, strava, "https://www.strava.com/segments/229781"); ok || m != nil {
		t.Fatalf("www.strava.com/segments/229781 must fall back to HTML, not API twin")
	}
	if mode, ok := wave2dSportsTestMatchHTMLRoute(t, strava, "https://www.strava.com/segments/229781"); !ok || mode != "dsl_v2" {
		t.Fatalf("strava-segments html route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #197 slide-decks (SpeakerDeck oEmbed twin + NO SlideShare /api/ twin per robots.txt)
	sd := parsed["slide-decks"]
	if m, ok := wave2dSportsTestResolveManifest(t, sd, "https://speakerdeck.com/csswizardry/well-thats-weird"); !ok || m.FetchURL != "https://speakerdeck.com/oembed.json?url=https%3A%2F%2Fspeakerdeck.com%2Fcsswizardry%2Fwell-thats-weird" {
		t.Fatalf("speakerdeck twin mismatch: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, sd, "https://www.slideshare.net/slideshow/slideshare-rebrand-announcement-deck-2025/283262633"); ok || m != nil {
		t.Fatalf("slideshare must NOT have /api/ twin (robots.txt Disallow: /api/)")
	}
	if mode, ok := wave2dSportsTestMatchHTMLRoute(t, sd, "https://www.slideshare.net/slideshow/deck/123"); !ok || mode != "dsl_v2" {
		t.Fatalf("slideshare html route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #198 public-share-links (same-origin /gviz/tq?tqx=out:csv, never /export)
	psl := parsed["public-share-links"]
	if !psl.StrictRobots || psl.MinIntervalMs != 1000 {
		t.Fatalf("public-share-links policy mismatch: %+v", psl)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, psl, "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/edit"); !ok || m.FetchURL != "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/gviz/tq?tqx=out:csv" {
		t.Fatalf("google sheets csv twin mismatch: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, psl, "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/htmlview"); !ok || m.route.DSLV2 == nil || m.RouteExtractTextMode() != "" {
		t.Fatalf("google sheets htmlview twin mismatch: ok=%v", ok)
	}

	// #199 public-forms (universalEngine + hostSubdomain .typeform.com)
	pf := parsed["public-forms"]
	if !pf.UniversalEngine {
		t.Fatalf("public-forms must set universalEngine: true")
	}
	if m, ok := wave2dSportsTestResolveManifest(t, pf, "https://tfsales.typeform.com/to/PxcVKQGb"); !ok || m.FetchURL != "https://api.typeform.com/forms/PxcVKQGb" {
		t.Fatalf("typeform subdomain twin mismatch: ok=%v m=%+v", ok, m)
	}
	if mode, ok := wave2dSportsTestMatchHTMLRoute(t, pf, "https://form.jotform.com/240912145384959"); !ok || mode != "dsl_v2" {
		t.Fatalf("jotform html route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #200 public-booking (queryless calendly.com/{profile} -> /api/booking/profiles/{profile}/event_types)
	pb := parsed["public-booking"]
	if m, ok := wave2dSportsTestResolveManifest(t, pb, "https://calendly.com/demo"); !ok || m.FetchURL != "https://calendly.com/api/booking/profiles/demo/event_types" || strings.Contains(m.FetchURL, "?") {
		t.Fatalf("calendly queryless twin mismatch: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dSportsTestResolveManifest(t, pb, "https://calendly.com/app/login"); ok || m != nil {
		t.Fatalf("reserved calendly path /app/login must not match profile twin")
	}
}

func TestWave2dSportsMiscJSONTextCapsAndGuards(t *testing.T) {
	// 1. MLB 30 games -> capped at 25 + messageNumber error rejected
	var mlbGames []string
	for i := 1; i <= 30; i++ {
		mlbGames = append(mlbGames, fmt.Sprintf(`{"gamePk":%d,"officialDate":"2024-10-30","status":{"detailedState":"Final"},"teams":{"away":{"score":%d,"team":{"name":"Away %d"}},"home":{"score":%d,"team":{"name":"Home %d"}}},"venue":{"name":"Stadium %d"}}`, 770000+i, i%5, i, (i+1)%5, i, i))
	}
	mlbPayload := `{"dates":[{"date":"2024-10-30","games":[` + strings.Join(mlbGames, ",") + `]}]}`
	rawMLB, okMLB := FormatWave2dSportsMiscJSONMode("mlb_statsapi_json", []byte(mlbPayload), nil, "https://statsapi.mlb.com/api/v1/schedule")
	if !okMLB {
		t.Fatalf("mlb_statsapi_json failed")
	}
	docMLB := wave2dSportsDecodeFormattedDoc(t, rawMLB)
	if len(docMLB.Records) != 25 || docMLB.Total == nil || *docMLB.Total != 30 || docMLB.Truncated == nil || !*docMLB.Truncated {
		t.Fatalf("mlb_statsapi_json 25-cap mismatch: len=%d total=%v trunc=%v", len(docMLB.Records), docMLB.Total, docMLB.Truncated)
	}
	if _, okErr := FormatWave2dSportsMiscJSONMode("mlb_statsapi_json", []byte(`{"messageNumber":10,"message":"Object not found"}`), nil, "https://statsapi.mlb.com/api/v1/teams/99999999"); okErr {
		t.Fatalf("MLB messageNumber error JSON must be rejected")
	}

	// 2. NHL 28 standings rows -> capped at 25
	var nhlRows []string
	for i := 1; i <= 28; i++ {
		nhlRows = append(nhlRows, fmt.Sprintf(`{"placeName":{"default":"City %d"},"teamName":{"default":"Team %d"},"teamAbbrev":{"default":"T%02d"},"divisionName":"Atlantic","gamesPlayed":20,"wins":%d,"losses":5,"otLosses":1,"points":%d}`, i, i, i, i, i*2))
	}
	nhlPayload := `{"standingsDateTimeUtc":"2026-11-28T08:00:00Z","standings":[` + strings.Join(nhlRows, ",") + `]}`
	rawNHL, okNHL := FormatWave2dSportsMiscJSONMode("nhl_api_json", []byte(nhlPayload), nil, "https://api-web.nhle.com/v1/standings/now")
	if !okNHL {
		t.Fatalf("nhl_api_json failed")
	}
	docNHL := wave2dSportsDecodeFormattedDoc(t, rawNHL)
	if len(docNHL.Records) != 25 || docNHL.Total == nil || *docNHL.Total != 28 || docNHL.Truncated == nil || !*docNHL.Truncated {
		t.Fatalf("nhl_api_json 25-cap mismatch: len=%d total=%v trunc=%v", len(docNHL.Records), docNHL.Total, docNHL.Truncated)
	}

	// 3. Google Sheets CSV 30 rows -> capped at 25, HTML sign-in rejected
	var csvLines []string
	csvLines = append(csvLines, "Name,Role,City")
	for i := 1; i <= 30; i++ {
		csvLines = append(csvLines, fmt.Sprintf("Person %d,Engineer,City %d", i, i))
	}
	rawCSV, okCSV := FormatWave2dSportsMiscTextMode("public_share_csv", strings.Join(csvLines, "\n"), map[string]string{"sheetId": "1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms"}, "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/gviz/tq?tqx=out:csv")
	if !okCSV {
		t.Fatalf("public_share_csv failed")
	}
	docCSV := wave2dSportsDecodeFormattedDoc(t, rawCSV)
	if len(docCSV.Records) != 25 || docCSV.Total == nil || *docCSV.Total != 30 || docCSV.Truncated == nil || !*docCSV.Truncated {
		t.Fatalf("public_share_csv 25-cap mismatch: len=%d total=%v trunc=%v", len(docCSV.Records), docCSV.Total, docCSV.Truncated)
	}
	if _, okSignIn := FormatWave2dSportsMiscTextMode("public_share_csv", "<!doctype html><html><head><title>Sign in - Google Accounts</title></head></html>", nil, "https://docs.google.com/spreadsheets/d/abc/gviz/tq?tqx=out:csv"); okSignIn {
		t.Fatalf("HTML Sign-in page must be rejected by public_share_csv")
	}

	// 4. Calendly dsl:2 unavailability_reason rejection + 26 event types cap + SpeakerDeck dsl:2 oEmbed
	pbRaw, errPB := os.ReadFile(resolveManifestPath("public-booking"))
	if errPB != nil {
		t.Fatalf("read public-booking.yaml: %v", errPB)
	}
	pbManifest, errPBM := ParseDeclarativeYAMLManifest(pbRaw)
	if errPBM != nil {
		t.Fatalf("parse public-booking.yaml: %v", errPBM)
	}
	if _, okUR := FormatTwinOnManifest(pbManifest, "https://calendly.com/api/booking/profiles/acmesales", `{"name":"Acme Sales","unavailability_reason":{"code":"profile_no_active"}}`, "https://calendly.com/api/booking/profiles/acmesales"); okUR {
		t.Fatalf("Calendly dsl:2 unavailability_reason JSON must be rejected")
	}
	var calItems []string
	for i := 1; i <= 26; i++ {
		calItems = append(calItems, fmt.Sprintf(`{"name":"Meeting %d","slug":"meeting-%d","uuid":"uuid-%d","duration":30}`, i, i, i))
	}
	calURL := "https://calendly.com/api/booking/profiles/demo/event_types"
	docCal, okCal := FormatTwinOnManifest(pbManifest, calURL, `[`+strings.Join(calItems, ",")+`]`, calURL)
	if !okCal || docCal == nil {
		t.Fatalf("public-booking dsl:2 failed")
	}
	if len(docCal.Records) != 25 || docCal.Total == nil || *docCal.Total != 26 || docCal.Truncated == nil || !*docCal.Truncated {
		t.Fatalf("public-booking dsl:2 25-cap mismatch: len=%d total=%v trunc=%v", len(docCal.Records), docCal.Total, docCal.Truncated)
	}
	sdRaw, errSD := os.ReadFile(resolveManifestPath("slide-decks"))
	if errSD != nil {
		t.Fatalf("read slide-decks.yaml: %v", errSD)
	}
	sdManifest, errSDM := ParseDeclarativeYAMLManifest(sdRaw)
	if errSDM != nil {
		t.Fatalf("parse slide-decks.yaml: %v", errSDM)
	}
	sdURL := "https://speakerdeck.com/csswizardry/well-thats-weird"
	if docSD, okSD := FormatTwinOnManifest(sdManifest, sdURL, `{"title":"Well, That's Weird","author_name":"Author One","author_url":"https://speakerdeck.com/csswizardry","provider_name":"Speaker Deck","width":710,"height":399,"ratio":1.77,"html":"<iframe src=\"https://speakerdeck.com/player/abc\"></iframe>"}`, sdURL); !okSD || docSD == nil || !strings.Contains(docSD.Markdown, "710x399") {
		t.Fatalf("slide-decks dsl:2 failed: ok=%v doc=%+v", okSD, docSD)
	}
}

func TestWave2dSportsMiscHTMLExtractorsAndRule3Guards(t *testing.T) {
	// 1. Strava /register/free redirect shell MUST be rejected (migrated to dsl_v2)
	stravaRaw, errStrava := os.ReadFile(resolveManifestPath("strava-segments"))
	if errStrava != nil {
		t.Fatalf("read strava-segments.yaml: %v", errStrava)
	}
	stravaManifest, errStravaP := ParseDeclarativeYAMLManifest(stravaRaw)
	if errStravaP != nil {
		t.Fatalf("parse strava-segments.yaml: %v", errStravaP)
	}
	if _, ok := ExtractHTMLOnManifest(stravaManifest, `<!doctype html><html><head><title>Sign Up | Strava</title></head><body><h1>Join Strava for Free</h1><p>Explore millions of routes and segments.</p></body></html>`, "https://www.strava.com/register/free", "", nil); ok {
		t.Fatalf("Strava /register/free must be rejected")
	}

	// 2. Typeform /explore?content=typeform-incorrectURL soft-404 redirect MUST be rejected
	if _, ok := RunWave2dSportsMiscHTMLMode("typeform_html", `<!doctype html><html><head><title>Explore Typeform</title></head><body><h1>Explore Typeform</h1><p>Create beautiful forms and surveys.</p></body></html>`, "https://www.typeform.com/explore?utm_source=typeform.com&content=typeform-incorrectURL"); ok {
		t.Fatalf("Typeform typeform-incorrectURL redirect must be rejected")
	}

	// 3. OneDrive authkey= URL rejected per robots.txt
	if _, ok := RunWave2dSportsMiscHTMLMode("public_share_html", `<!doctype html><html><head><title>Budget Sheet</title><meta property="og:title" content="Budget Sheet"></head><body><p>Public spreadsheet</p></body></html>`, "https://onedrive.live.com/embed?cid=123&authkey=SECRET"); ok {
		t.Fatalf("OneDrive authkey= URL must be rejected per robots.txt")
	}

	// 4. Dropbox ?dl=0 -> ?dl=1 canonical transform
	dbHTML := `<!doctype html><html><head><title>Q4 Report.pdf</title><meta property="og:title" content="Q4 Report.pdf"><meta property="og:description" content="Shared financial summary PDF."></head><body><main><p>Shared with Dropbox public link.</p></main></body></html>`
	rawDB, okDB := RunWave2dSportsMiscHTMLMode("public_share_html", dbHTML, "https://www.dropbox.com/scl/fi/abc123/Q4-Report.pdf?rlkey=xyz&dl=0")
	if !okDB {
		t.Fatalf("public_share_html Dropbox failed")
	}
	resDB := wave2dSportsDecodeHTMLResult(t, rawDB)
	if !strings.Contains(resDB.Markdown, "dl=1") {
		t.Fatalf("expected ?dl=1 transform in Dropbox markdown, got:\n%s", resDB.Markdown)
	}

	// 5. Typeform rendererData HTML extraction
	tfHTML := `<!doctype html><html><head><title>Demo Quiz</title></head><body><script>window.rendererData = {"form":{"id":"PxcVKQGb","type":"quiz","title":"Product Fit Quiz","fields":[{"id":"q1","title":"Team size?","type":"multiple_choice","validations":{"required":true},"properties":{"choices":[{"label":"1-10"},{"label":"11-50"}]}}]}};</script></body></html>`
	rawTF, okTF := RunWave2dSportsMiscHTMLMode("typeform_html", tfHTML, "https://tfsales.typeform.com/to/PxcVKQGb")
	if !okTF {
		t.Fatalf("typeform_html failed")
	}
	resTF := wave2dSportsDecodeHTMLResult(t, rawTF)
	if resTF.Title != "Product Fit Quiz" || !strings.Contains(resTF.Markdown, "Team size?") {
		t.Fatalf("typeform_html mismatch: %+v", resTF)
	}

	// 6. Jotform HTML extraction
	jfHTML := `<!doctype html><html><head><title>Contact Us Form</title></head><body><h1 class="form-header">Contact Us Form</h1><form><label class="form-label">Full Name *</label><script>JotForm.paymentExtrasOnTheFly([{"name":"fullName","text":"Full Name","type":"control_fullname","required":"Yes"}]);</script></form></body></html>`
	rawJF, okJF := RunWave2dSportsMiscHTMLMode("jotform_html", jfHTML, "https://form.jotform.com/240912145384959")
	if !okJF || !strings.Contains(rawJF, "Full Name") {
		t.Fatalf("jotform_html failed: ok=%v raw=%s", okJF, rawJF)
	}
}

func TestWave2dSportsMiscFixtures(t *testing.T) {
	type fixtureFile struct {
		AdapterID              string   `json:"adapterId"`
		Mode                   string   `json:"mode"`
		InputURL               string   `json:"inputUrl"`
		ExpectedFetchURL       string   `json:"expectedFetchUrl"`
		MockPayload            string   `json:"mockPayload"`
		MockJsonLdHtml         string   `json:"mockJsonLdHtml"`
		ApiUrl                 string   `json:"apiUrl"`
		MockApiPayload         string   `json:"mockApiPayload"`
		SlideshareUrl          string   `json:"slideshareUrl"`
		MockSlideshareHtml     string   `json:"mockSlideshareHtml"`
		JotformUrl             string   `json:"jotformUrl"`
		MockJotformHtml        string   `json:"mockJotformHtml"`
		ExpectTitleIncludes    string   `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string `json:"expectMarkdownIncludes"`
		NegativeCases          []struct {
			Name     string `json:"name"`
			Status   int    `json:"status"`
			FinalURL string `json:"finalUrl"`
			Payload  string `json:"payload"`
		} `json:"negativeCases"`
	}

	slugs := []string{
		"mlb-statsapi",
		"nhl-api",
		"ncaa-espn",
		"strava-segments",
		"slide-decks",
		"public-share-links",
		"public-forms",
		"public-booking",
	}

	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("reading fixture %s: %v", slug, err)
		}
		var fx fixtureFile
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", slug, err)
		}
		if fx.AdapterID != slug {
			t.Fatalf("%s adapterId=%q", slug, fx.AdapterID)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s must have >= 4 negativeCases, got %d", slug, len(fx.NegativeCases))
		}

		manifestRaw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("reading manifest %s.yaml: %v", slug, err)
		}
		manifest, err := ParseDeclarativeYAMLManifest(manifestRaw)
		if err != nil {
			t.Fatalf("parsing manifest %s.yaml: %v", slug, err)
		}

		switch fx.Mode {
		case "detect-only":
			if manifest.DetectOnly == nil || !manifest.DetectOnly.AllowJSONLDFallback {
				t.Fatalf("%s must define detect_only with allow_json_ld_fallback: true", slug)
			}
			if fx.MockJsonLdHtml == "" {
				t.Fatalf("%s missing mockJsonLdHtml", slug)
			}
			lds := waveCommonExtractJSONLDObjects(fx.MockJsonLdHtml, 40, nil, false)
			if len(lds) == 0 {
				t.Fatalf("%s failed to extract JSON-LD from mockJsonLdHtml", slug)
			}
			for _, nc := range fx.NegativeCases {
				if !waveCommonHasNegativeShell("", nc.Payload, "", nc.FinalURL, &wave2dSportsNegShellOpts) && len(waveCommonExtractJSONLDObjects(nc.Payload, 40, nil, false)) > 0 {
					t.Fatalf("%s:%s negative case unexpectedly produced JSON-LD", slug, nc.Name)
				}
			}

		case "twin":
			m, ok := wave2dSportsTestResolveManifest(t, manifest, fx.InputURL)
			if !ok {
				t.Fatalf("%s failed twin resolution for %s", slug, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && m.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s FetchURL=%q, want %q", slug, m.FetchURL, fx.ExpectedFetchURL)
			}
			var doc *DeclarativeFormattedDoc
			var okDoc bool
			if m.route.DSLV2 != nil {
				doc, okDoc = m.Format(fx.MockPayload)
			} else if m.RouteExtractTextMode() != "" {
				doc, okDoc = FormatWave2dSportsMiscTextDoc(m.RouteExtractTextMode(), fx.MockPayload, m.params, fx.InputURL)
			} else {
				doc, okDoc = FormatWave2dSportsMiscJSONDoc(m.ExtractMode(), []byte(fx.MockPayload), m.params, fx.InputURL)
			}
			if !okDoc || doc == nil {
				t.Fatalf("%s positive formatter failed", slug)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", slug, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				if nc.FinalURL != "" && nc.FinalURL != fx.InputURL {
					if m.ValidateRedirectTarget(nc.FinalURL) && !strings.Contains(nc.FinalURL, "/error") && !strings.Contains(nc.FinalURL, "/not-found") {
						t.Fatalf("%s:%s redirect to %s unexpectedly accepted", slug, nc.Name, nc.FinalURL)
					}
					continue
				}
				if m.route.DSLV2 != nil {
					if _, okNeg := m.Format(nc.Payload); okNeg {
						t.Fatalf("%s:%s negative dsl:2 case returned active output", slug, nc.Name)
					}
				} else if m.RouteExtractTextMode() != "" {
					if _, okNeg := FormatWave2dSportsMiscTextDoc(m.RouteExtractTextMode(), nc.Payload, m.params, fx.InputURL); okNeg {
						t.Fatalf("%s:%s negative text case returned active output", slug, nc.Name)
					}
				} else {
					if _, okNeg := FormatWave2dSportsMiscJSONDoc(m.ExtractMode(), []byte(nc.Payload), m.params, fx.InputURL); okNeg {
						t.Fatalf("%s:%s negative JSON case returned active output", slug, nc.Name)
					}
				}
			}

		case "html":
			htmlMode, okMode := wave2dSportsTestMatchHTMLRoute(t, manifest, fx.InputURL)
			if !okMode {
				t.Fatalf("%s failed HTML route match for %s", slug, fx.InputURL)
			}
			var res *DeclarativePostFetchResult
			if htmlMode == "dsl_v2" {
				gotRes, okD := ExtractHTMLOnManifest(manifest, fx.MockPayload, fx.InputURL, "", nil)
				if !okD || gotRes == nil {
					t.Fatalf("%s dsl_v2 HTML extractor failed", slug)
				}
				res = gotRes
			} else {
				var outRaw string
				var okHTML bool
				if IsWave2UpgradedHTMLMode(htmlMode) {
					outRaw, okHTML = RunWave2UpgradedHTMLMode(htmlMode, fx.MockPayload, fx.InputURL)
				} else {
					outRaw, okHTML = RunWave2dSportsMiscHTMLMode(htmlMode, fx.MockPayload, fx.InputURL)
				}
				if !okHTML {
					t.Fatalf("%s HTML extractor failed", slug)
				}
				res = wave2dSportsDecodeHTMLResult(t, outRaw)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", slug, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s markdown missing %q", slug, needle)
				}
			}
			if fx.ApiUrl != "" && fx.MockApiPayload != "" {
				mAPI, okAPI := wave2dSportsTestResolveManifest(t, manifest, fx.ApiUrl)
				if !okAPI {
					t.Fatalf("%s failed API twin resolution for %s", slug, fx.ApiUrl)
				}
				var okDoc bool
				if mAPI.route.DSLV2 != nil {
					_, okDoc = mAPI.Format(fx.MockApiPayload)
				} else if IsWave2UpgradedJSONMode(mAPI.ExtractMode()) {
					_, okDoc = FormatWave2UpgradedJSONDoc(mAPI.ExtractMode(), []byte(fx.MockApiPayload), mAPI.params, fx.ApiUrl)
				} else {
					_, okDoc = FormatWave2dSportsMiscJSONDoc(mAPI.ExtractMode(), []byte(fx.MockApiPayload), mAPI.params, fx.ApiUrl)
				}
				if !okDoc {
					t.Fatalf("%s API JSON formatter failed", slug)
				}
			}
			for _, nc := range fx.NegativeCases {
				targetURL := fx.InputURL
				if nc.FinalURL != "" {
					targetURL = nc.FinalURL
				}
				var okNeg bool
				if htmlMode == "dsl_v2" {
					negRes, okD := ExtractHTMLOnManifest(manifest, nc.Payload, targetURL, "", nil)
					okNeg = okD && negRes != nil
				} else if IsWave2UpgradedHTMLMode(htmlMode) {
					_, okNeg = RunWave2UpgradedHTMLMode(htmlMode, nc.Payload, targetURL)
				} else {
					_, okNeg = RunWave2dSportsMiscHTMLMode(htmlMode, nc.Payload, targetURL)
				}
				if okNeg {
					t.Fatalf("%s:%s negative HTML case returned active output", slug, nc.Name)
				}
			}
		}

		// Secondary HTML fixtures embedded in slide-decks & public-forms
		if fx.SlideshareUrl != "" && fx.MockSlideshareHtml != "" {
			mode, ok := wave2dSportsTestMatchHTMLRoute(t, manifest, fx.SlideshareUrl)
			if !ok || mode != "dsl_v2" {
				t.Fatalf("slideshare route mismatch: ok=%v mode=%q", ok, mode)
			}
			if resSS, okSS := ExtractHTMLOnManifest(manifest, fx.MockSlideshareHtml, fx.SlideshareUrl, "", nil); !okSS || resSS == nil || !strings.Contains(resSS.Markdown, "SlideShare Rebrand") {
				t.Fatalf("slideshare fixture failed: ok=%v res=%+v", okSS, resSS)
			}
		}
		if fx.JotformUrl != "" && fx.MockJotformHtml != "" {
			mode, ok := wave2dSportsTestMatchHTMLRoute(t, manifest, fx.JotformUrl)
			if !ok || mode != "dsl_v2" {
				t.Fatalf("jotform route mismatch: ok=%v mode=%q", ok, mode)
			}
			if resJF, okJF := ExtractHTMLOnManifest(manifest, fx.MockJotformHtml, fx.JotformUrl, "", nil); !okJF || resJF == nil || !strings.Contains(resJF.Markdown, "Contact Us Form") {
				t.Fatalf("jotform fixture failed: ok=%v res=%+v", okJF, resJF)
			}
		}
	}
}

func TestPublicShareLinksGvizCSVAndMainExtraction(t *testing.T) {
	manifestRaw, err := os.ReadFile(resolveManifestPath("public-share-links"))
	if err != nil {
		t.Fatalf("reading public-share-links.yaml: %v", err)
	}
	manifest, err := ParseDeclarativeYAMLManifest(manifestRaw)
	if err != nil {
		t.Fatalf("parsing public-share-links.yaml: %v", err)
	}
	gvizURL := "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/gviz/tq?tqx=out:csv"
	m, ok := wave2dSportsTestResolveManifest(t, manifest, gvizURL)
	if !ok || m == nil || m.FetchURL != gvizURL {
		t.Fatalf("expected gviz/tq?tqx=out:csv to resolve public-share-links twin, got ok=%v m=%+v", ok, m)
	}
	// Ensure disallow value for tqx does not match
	if mBad, okBad := wave2dSportsTestResolveManifest(t, manifest, "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/gviz/tq?tqx=out:json"); okBad || mBad != nil {
		t.Fatalf("expected tqx=out:json not to match CSV route, got %+v", mBad)
	}

	// News/Sports main-scoped extraction preserves main prose while ignoring nav bloat
	nav := "<nav>" + strings.Repeat(`<a href="/x">Menu Item</a>`, 50) + "</nav>"
	mlbHTML := `<!doctype html><html><head><title>Los Angeles Dodgers</title></head><body>` + nav + `<main><h1>Los Angeles Dodgers</h1><p>Official Dodgers club news, roster moves, and game recaps for the current season.</p></main></body></html>`
	outRaw, okHTML := RunWave2dSportsMiscHTMLMode("mlb_statsapi_html", mlbHTML, "https://www.mlb.com/dodgers")
	if !okHTML || !strings.Contains(outRaw, "Official Dodgers club news") {
		t.Fatalf("mlb_html main extraction failed: ok=%v out=%s", okHTML, outRaw)
	}
}
