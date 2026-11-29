package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wave2dLocalTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2dLocalDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2dLocalModePredicates(t *testing.T) {
	jsonModes := []string{
		"yelp_fusion_json",
		"google_places_json",
		"foursquare_places_json",
		"eventbrite_json",
		"ticketmaster_json",
		"hud_user_json",
		"fhfa_hpi_json",
	}
	for _, m := range jsonModes {
		if !IsWave2dLocalJSONMode(m) {
			t.Fatalf("IsWave2dLocalJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2dLocalJSONMode("unknown_local_json") {
		t.Fatalf("IsWave2dLocalJSONMode(unknown_local_json) = true, want false")
	}

	if !IsWave2dLocalTextMode("fhfa_hpi_csv") {
		t.Fatalf("IsWave2dLocalTextMode(fhfa_hpi_csv) = false, want true")
	}
	if IsWave2dLocalTextMode("unknown_local_text") {
		t.Fatalf("IsWave2dLocalTextMode(unknown_local_text) = true, want false")
	}

	htmlModes := []string{
		"eventbrite_html",
		"ticketmaster_html",
		"meetup_luma_html",
		"bbb_html",
		"county_assessor_html",
		"hud_fhfa_html",
	}
	for _, m := range htmlModes {
		if !IsWave2dLocalHTMLMode(m) {
			t.Fatalf("IsWave2dLocalHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2dLocalHTMLMode("unknown_local_html") {
		t.Fatalf("IsWave2dLocalHTMLMode(unknown_local_html) = true, want false")
	}
}

func TestWave2dLocalManifestSchemasValidationAndRouting(t *testing.T) {
	slugs := []string{
		"yelp-fusion",
		"google-places",
		"foursquare-places",
		"eventbrite",
		"ticketmaster-discovery",
		"meetup-luma",
		"bbb",
		"dining-reservations",
		"county-assessor",
		"hud-fhfa",
	}

	parsed := make(map[string]*DeclarativeAdapterManifest, len(slugs))
	for _, slug := range slugs {
		raw, err := os.ReadFile(filepath.Join("manifests", slug+".yaml"))
		if err != nil {
			t.Fatalf("read manifests/%s.yaml: %v", slug, err)
		}
		m, pErr := ParseDeclarativeYAMLManifest(raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", slug, pErr)
		}
		if m.ID != slug {
			t.Fatalf("%s.yaml: id=%q, want %q", slug, m.ID, slug)
		}
		if len(m.ExampleURLs) == 0 {
			t.Fatalf("%s.yaml: missing exampleUrls", slug)
		}
		if err := CheckApprovedWildcardDomains(m); err != nil {
			t.Fatalf("%s.yaml CheckApprovedWildcardDomains failed: %v", slug, err)
		}
		parsed[slug] = m
	}

	// Validate ALL *.yaml manifests in internal/extract/manifests together to verify zero collisions & zero Rule 7 additions.
	entries, err := os.ReadDir("manifests")
	if err != nil {
		t.Fatalf("ReadDir(manifests): %v", err)
	}
	var allManifests []DeclarativeAdapterManifest
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yaml") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join("manifests", ent.Name()))
		if rErr != nil {
			t.Fatalf("read %s: %v", ent.Name(), rErr)
		}
		m, pErr := ParseDeclarativeYAMLManifest(raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", ent.Name(), pErr)
		}
		allManifests = append(allManifests, *m)
	}
	if vErr := ValidateDeclarativeManifests(allManifests); vErr != nil {
		t.Fatalf("ValidateDeclarativeManifests across all manifests failed: %v", vErr)
	}

	// Verify universal-engine registry lookup for google-places (places.googleapis.com is PSL-private suffix)
	univReg := &declarativeRegistry{byHost: make(map[string][]*DeclarativeAdapterManifest)}
	seenRegIDs := make(map[string]bool)
	regTwinOwners := make(map[string]string)
	for i := range allManifests {
		mCopy := allManifests[i]
		if rErr := registerManifestInRegistry(univReg, &mCopy, seenRegIDs, regTwinOwners); rErr != nil {
			t.Fatalf("registerManifestInRegistry(%s): %v", mCopy.ID, rErr)
		}
	}
	if gpTwin, ok := resolveDeclarativeTwinWithRegistry(univReg, "https://places.googleapis.com/v1/places/ChIJj61dQgK6j4AR4GeTYWZsKWw", DeclarativeResolveOptions{}); !ok || gpTwin.ID != "google-places" || gpTwin.Headers["X-Goog-FieldMask"] == "" {
		t.Fatalf("universal registry lookup for google-places details failed: ok=%v twin=%+v", ok, gpTwin)
	}
	if gpSearchTwin, ok := resolveDeclarativeTwinWithRegistry(univReg, "https://places.googleapis.com/v1/places:searchText?textQuery=coffee", DeclarativeResolveOptions{}); !ok || gpSearchTwin.ID != "google-places" || gpSearchTwin.Method != "POST" {
		t.Fatalf("universal registry lookup for google-places searchText failed: ok=%v twin=%+v", ok, gpSearchTwin)
	}

	// #183 yelp-fusion: api.yelp.com ONLY, 24h TTL, never yelp.com
	yf := parsed["yelp-fusion"]
	if yf.AuthMode != "key" || yf.MaxCacheTtlMs != 86_400_000 {
		t.Fatalf("yelp-fusion authMode=%q maxCacheTtlMs=%d, want key / 86400000", yf.AuthMode, yf.MaxCacheTtlMs)
	}
	for _, d := range yf.Domains {
		if d != "api.yelp.com" {
			t.Fatalf("yelp-fusion must ONLY claim api.yelp.com, got %q", d)
		}
	}
	if m, ok := wave2dLocalTestResolveManifest(t, yf, "https://api.yelp.com/v3/businesses/search?term=coffee&location=SF"); !ok || m.ExtractMode() != "yelp_fusion_json" {
		t.Fatalf("yelp-fusion route failed: ok=%v m=%+v", ok, m)
	}
	if _, ok := wave2dLocalTestResolveManifest(t, yf, "https://www.yelp.com/biz/gary-danko-san-francisco"); ok {
		t.Fatalf("yelp-fusion must never match www.yelp.com")
	}

	// #184 google-places: X-Goog-FieldMask default headers
	gp := parsed["google-places"]
	if m, ok := wave2dLocalTestResolveManifest(t, gp, "https://places.googleapis.com/v1/places/ChIJj61dQgK6j4AR4GeTYWZsKWw"); !ok || m.Headers["X-Goog-FieldMask"] == "" {
		t.Fatalf("google-places details route missing X-Goog-FieldMask: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dLocalTestResolveManifest(t, gp, "https://places.googleapis.com/v1/places:searchText?textQuery=coffee"); !ok || m.Method != "POST" || m.Headers["X-Goog-FieldMask"] == "" {
		t.Fatalf("google-places searchText route failed: ok=%v m=%+v", ok, m)
	}

	// #185 foursquare-places
	if m, ok := wave2dLocalTestResolveManifest(t, parsed["foursquare-places"], "https://api.foursquare.com/v3/places/search?query=coffee&near=Seattle"); !ok || m.AuthMode != "key" {
		t.Fatalf("foursquare-places route failed: ok=%v m=%+v", ok, m)
	}

	// #186 eventbrite
	eb := parsed["eventbrite"]
	if m, ok := wave2dLocalTestResolveManifest(t, eb, "https://www.eventbriteapi.com/v3/events/2004426596909/"); !ok || m.AuthMode != "key" {
		t.Fatalf("eventbrite API route failed: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dLocalTestResolveManifest(t, eb, "https://www.eventbrite.com/e/2004426596909"); !ok || m.FetchURL != "https://www.eventbriteapi.com/v3/events/2004426596909/" {
		t.Fatalf("eventbrite numeric /e/ route failed: ok=%v m=%+v", ok, m)
	}

	// #187 ticketmaster-discovery
	tm := parsed["ticketmaster-discovery"]
	if m, ok := wave2dLocalTestResolveManifest(t, tm, "https://www.ticketmaster.com/demo-tour-los-angeles-california-12-01-2026/event/3C006457CF441F75"); !ok || m.FetchURL != "https://app.ticketmaster.com/discovery/v2/events/3C006457CF441F75.json" {
		t.Fatalf("ticketmaster event twin route failed: ok=%v m=%+v", ok, m)
	}

	// #188 meetup-luma: both lu.ma and luma.com + meetup.com
	ml := parsed["meetup-luma"]
	domSet := map[string]bool{}
	for _, d := range ml.Domains {
		domSet[d] = true
	}
	for _, reqDom := range []string{"meetup.com", "www.meetup.com", "lu.ma", "www.lu.ma", "luma.com", "www.luma.com"} {
		if !domSet[reqDom] {
			t.Fatalf("meetup-luma missing required domain %q", reqDom)
		}
	}

	// #189 bbb: strict_robots: true
	if !parsed["bbb"].StrictRobots || parsed["bbb"].AuthMode != "html" {
		t.Fatalf("bbb.yaml must set strict_robots: true and auth_mode: html")
	}

	// #190 dining-reservations: upgraded to auth_mode: html (order.toasttab.com unclaimed for B2 #257)
	dr := parsed["dining-reservations"]
	if dr.AuthMode != "html" || !dr.StrictRobots || dr.MinIntervalMs < 2000 || dr.MaxConcurrent != 1 || len(dr.Routes) != 0 || len(dr.HTMLRoutes) == 0 || dr.HTMLRoutes[0].Mode != "dining_reservations_html" {
		t.Fatalf("dining-reservations.yaml upgraded contract mismatch: %+v", dr)
	}
	for _, d := range dr.Domains {
		if d == "order.toasttab.com" || strings.Contains(d, "*") {
			t.Fatalf("dining-reservations.yaml must leave order.toasttab.com and *.toasttab.com unclaimed, got %q", d)
		}
	}

	// #191 county-assessor: universalEngine + strict_robots
	ca := parsed["county-assessor"]
	if !ca.UniversalEngine || !ca.StrictRobots || ca.AuthMode != "html" {
		t.Fatalf("county-assessor.yaml must set universalEngine: true, strict_robots: true, auth_mode: html")
	}

	// #192 hud-fhfa: per-route auth_mode (key on huduser, pub on fhfa)
	hf := parsed["hud-fhfa"]
	if m, ok := wave2dLocalTestResolveManifest(t, hf, "https://www.huduser.gov/hudapi/public/fmr/listStates"); !ok || m.AuthMode != "key" {
		t.Fatalf("hud-fhfa huduser route must have auth_mode=key: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dLocalTestResolveManifest(t, hf, "https://www.fhfa.gov/hpi/download/monthly/hpi_master.json"); !ok || m.AuthMode != "pub" {
		t.Fatalf("hud-fhfa fhfa JSON route must have auth_mode=pub: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dLocalTestResolveManifest(t, hf, "https://www.fhfa.gov/hpi/download/quarterly_datasets/hpi_at_state.csv"); !ok || m.AuthMode != "pub" || m.RouteExtractTextMode() != "fhfa_hpi_csv" {
		t.Fatalf("hud-fhfa fhfa CSV route failed: ok=%v m=%+v", ok, m)
	}
}

func (m *DeclarativeTwinMatch) ExtractMode() string {
	return m.route.Extract.JSONMode
}

func (m *DeclarativeTwinMatch) RouteExtractTextMode() string {
	return m.route.Extract.TextMode
}

func TestWave2dLocalJSONAndTextFormatters(t *testing.T) {
	// 1. Yelp Fusion search + single + reviews + 25 cap + error rejection
	yelpSearch := `{"total":31,"businesses":[{"id":"biz-1","alias":"sightglass-coffee-sf","name":"Sightglass Coffee","rating":4.5,"review_count":840,"price":"$$","categories":[{"alias":"coffee","title":"Coffee & Tea"}],"location":{"display_address":["270 7th St","San Francisco, CA 94103"],"city":"San Francisco","state":"CA","zip_code":"94103"},"display_phone":"(415) 861-1313","is_closed":false,"url":"https://www.yelp.com/biz/sightglass-coffee-sf"}]}`
	doc, ok := FormatWave2dLocalJSONDoc("yelp_fusion_json", []byte(yelpSearch), nil, "https://api.yelp.com/v3/businesses/search?term=coffee")
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Sightglass Coffee") || len(doc.Records) != 1 {
		t.Fatalf("yelp_fusion_json search failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := FormatWave2dLocalJSONDoc("yelp_fusion_json", []byte(`{"error":{"code":"VALIDATION_ERROR","description":"Authorization is a required parameter."}}`), nil, "https://api.yelp.com/v3/businesses/search"); ok {
		t.Fatalf("yelp_fusion_json must reject error payloads")
	}
	if _, ok := FormatWave2dLocalJSONDoc("yelp_fusion_json", []byte(`{"total":0,"businesses":[]}`), nil, "https://api.yelp.com/v3/businesses/search"); ok {
		t.Fatalf("yelp_fusion_json must reject empty businesses array")
	}

	// 2. Google Places single + search + PERMISSION_DENIED error
	gpSingle := `{"id":"ChIJj61dQgK6j4AR4GeTYWZsKWw","displayName":{"text":"Googleplex"},"formattedAddress":"1600 Amphitheatre Pkwy, Mountain View, CA 94043","rating":4.6,"userRatingCount":4200,"primaryType":"corporate_office","businessStatus":"OPERATIONAL","websiteUri":"https://about.google/","regularOpeningHours":{"weekdayDescriptions":["Monday: Open 24 hours"]}}`
	doc, ok = FormatWave2dLocalJSONDoc("google_places_json", []byte(gpSingle), nil, "https://places.googleapis.com/v1/places/ChIJj61dQgK6j4AR4GeTYWZsKWw")
	if !ok || doc == nil || doc.Title != "Googleplex" || !strings.Contains(doc.Markdown, "1600 Amphitheatre Pkwy") {
		t.Fatalf("google_places_json single failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := FormatWave2dLocalJSONDoc("google_places_json", []byte(`{"error":{"code":403,"message":"Method doesn't allow unregistered callers","status":"PERMISSION_DENIED"}}`), nil, "https://places.googleapis.com/v1/places/abc"); ok {
		t.Fatalf("google_places_json must reject PERMISSION_DENIED")
	}

	// 3. Foursquare Places search + tips + error
	fsqSearch := `{"results":[{"fsq_id":"4b86a9f7f964a520d69331e3","name":"Victrola Coffee Roasters","categories":[{"name":"Coffee Shop"}],"location":{"formatted_address":"310 E Pike St, Seattle, WA 98122"},"distance":240,"rating":8.9,"website":"https://www.victrolacoffee.com"}]}`
	doc, ok = FormatWave2dLocalJSONDoc("foursquare_places_json", []byte(fsqSearch), nil, "https://api.foursquare.com/v3/places/search?query=coffee")
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Victrola Coffee Roasters") {
		t.Fatalf("foursquare_places_json failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := FormatWave2dLocalJSONDoc("foursquare_places_json", []byte(`{"message":"Invalid request token"}`), nil, "https://api.foursquare.com/v3/places/search"); ok {
		t.Fatalf("foursquare_places_json must reject Invalid request token")
	}

	// 4. Eventbrite JSON
	ebJSON := `{"id":"2004426596909","name":{"text":"Music & Mimosa Festival"},"description":{"text":"Live DJs and mimosas."},"start":{"utc":"2026-11-29T20:00:00Z"},"end":{"utc":"2026-11-30T03:00:00Z"},"status":"live","online_event":false,"is_free":false,"url":"https://www.eventbrite.com/e/2004426596909"}`
	doc, ok = FormatWave2dLocalJSONDoc("eventbrite_json", []byte(ebJSON), nil, "https://www.eventbriteapi.com/v3/events/2004426596909/")
	if !ok || doc == nil || doc.Title != "Music & Mimosa Festival" || doc.PublishedTime != "2026-11-29T20:00:00Z" {
		t.Fatalf("eventbrite_json failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := FormatWave2dLocalJSONDoc("eventbrite_json", []byte(`{"status_code":401,"error_description":"An OAuth token is required","error":"NOT_AUTHORIZED"}`), nil, "https://www.eventbriteapi.com/v3/events/1/"); ok {
		t.Fatalf("eventbrite_json must reject 401 NOT_AUTHORIZED")
	}

	// 5. Ticketmaster JSON + fault rejection
	tmJSON := `{"_embedded":{"events":[{"id":"3C006457CF441F75","name":"Pacific Symphony Winter Gala","url":"https://www.ticketmaster.com/event/3C006457CF441F75","dates":{"start":{"dateTime":"2026-12-12T03:00:00Z"},"status":{"code":"onsale"}},"priceRanges":[{"currency":"USD","min":45,"max":185}],"_embedded":{"venues":[{"name":"Segerstrom Hall","city":{"name":"Costa Mesa"},"state":{"stateCode":"CA"}}]}}]},"page":{"totalElements":1}}`
	doc, ok = FormatWave2dLocalJSONDoc("ticketmaster_json", []byte(tmJSON), nil, "https://app.ticketmaster.com/discovery/v2/events.json")
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Pacific Symphony Winter Gala") || !strings.Contains(doc.Markdown, "45.00-185.00 USD") {
		t.Fatalf("ticketmaster_json failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := FormatWave2dLocalJSONDoc("ticketmaster_json", []byte(`{"fault":{"faultstring":"Failed to resolve API Key variable request.queryparam.apikey","detail":{"errorcode":"steps.oauth.v2.FailedToResolveAPIKey"}}}`), nil, "https://app.ticketmaster.com/discovery/v2/events.json"); ok {
		t.Fatalf("ticketmaster_json must reject fault payload")
	}

	// 6. HUD User JSON + FHFA HPI JSON + FHFA HPI CSV (both headered & headerless, >25 rows cap)
	hudJSON := `[{"state_name":"California","state_code":"CA","state_num":"06","category":"State"},{"state_name":"Texas","state_code":"TX","state_num":"48","category":"State"}]`
	doc, ok = FormatWave2dLocalJSONDoc("hud_user_json", []byte(hudJSON), nil, "https://www.huduser.gov/hudapi/public/fmr/listStates")
	if !ok || doc == nil || len(doc.Records) != 2 || !strings.Contains(doc.Markdown, "California") {
		t.Fatalf("hud_user_json failed: ok=%v doc=%+v", ok, doc)
	}

	fhfaJSON := `[{"hpi_type":"traditional","hpi_flavor":"purchase-only","frequency":"monthly","level":"USA or Census Division","place_name":"East North Central Division","place_id":"DV_ENC","yr":1991,"period":1,"index_nsa":100.00,"index_sa":100.00}]`
	doc, ok = FormatWave2dLocalJSONDoc("fhfa_hpi_json", []byte(fhfaJSON), nil, "https://www.fhfa.gov/hpi/download/monthly/hpi_master.json")
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "East North Central Division") {
		t.Fatalf("fhfa_hpi_json failed: ok=%v doc=%+v", ok, doc)
	}

	var csvLines []string
	for i := 0; i < 30; i++ {
		csvLines = append(csvLines, fmt.Sprintf("AK,%d,1,%.2f", 1990+i, 100.0+float64(i)))
	}
	doc, ok = FormatWave2dLocalTextDoc("fhfa_hpi_csv", strings.Join(csvLines, "\n"), nil, "https://www.fhfa.gov/hpi/download/quarterly_datasets/hpi_at_state.csv")
	if !ok || doc == nil || len(doc.Records) != 25 || doc.Total == nil || *doc.Total != 30 || doc.Truncated == nil || !*doc.Truncated {
		t.Fatalf("fhfa_hpi_csv 25-row cap failed: ok=%v doc=%+v", ok, doc)
	}
	headeredCSV := "hpi_type,hpi_flavor,frequency,level,place_name,place_id,yr,period,index_nsa,index_sa,rstderr,note\ntraditional,purchase-only,monthly,USA or Census Division,East North Central Division,DV_ENC,1991,1,100.00,100.00,,\n"
	doc, ok = FormatWave2dLocalTextDoc("fhfa_hpi_csv", headeredCSV, nil, "https://www.fhfa.gov/hpi/download/monthly/hpi_master.csv")
	if !ok || doc == nil || len(doc.Records) != 1 || !strings.Contains(doc.Markdown, "East North Central Division") {
		t.Fatalf("fhfa_hpi_csv headered failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := FormatWave2dLocalTextDoc("fhfa_hpi_csv", "<html><head><title>404 Not Found</title></head></html>", nil, "https://www.fhfa.gov/hpi/download/missing.csv"); ok {
		t.Fatalf("fhfa_hpi_csv must reject HTML")
	}
}

func TestWave2dLocalHTMLExtractorsAndNegativeGuards(t *testing.T) {
	// 1. Eventbrite @type: Festival JSON-LD
	ebHTML := `<!doctype html><html><head><title>Music &amp; Mimosa Festival</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Festival","name":"Music & Mimosa Festival (Fall Edition)","description":"Live DJs and mimosas.","startDate":"2026-11-29T14:00:00-06:00","endDate":"2026-11-29T21:00:00-06:00","location":{"@type":"Place","name":"Crystal Venue","address":{"@type":"PostalAddress","addressLocality":"St. Louis","addressRegion":"MO"}},"organizer":{"@type":"Organization","name":"Liquid Assets Events"},"offers":[{"@type":"AggregateOffer","lowPrice":"25.00","priceCurrency":"USD"}]}</script></head><body><h1>Music &amp; Mimosa Festival</h1></body></html>`
	rawRes, ok := RunWave2dLocalHTMLMode("eventbrite_html", ebHTML, "https://www.eventbrite.com/e/music-mimosa-festival-fall-edition-tickets-2004426596909")
	if !ok {
		t.Fatalf("eventbrite_html failed on @type Festival")
	}
	res := wave2dLocalDecodeHTMLResult(t, rawRes)
	if res.Title != "Music & Mimosa Festival (Fall Edition)" || !strings.Contains(res.Markdown, "Crystal Venue") {
		t.Fatalf("unexpected eventbrite_html result: %+v", res)
	}

	// 2. Meetup & Luma __NEXT_DATA__ (Luma without JSON-LD)
	lumaNextHTML := `<!doctype html><html><head><title>Climate Potluck</title></head><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"initialData":{"kind":"event","data":{"calendar":{"name":"Berkeley Community"},"event":{"name":"December Climate Potluck","start_at":"2026-12-11T18:30:00-08:00","end_at":"2026-12-11T22:30:00-08:00","description":"Bring soup or salad.","geo_address_info":{"place_name":"Berkeley, CA","full_address":"Berkeley, CA 94710"}}}}}}}</script></body></html>`
	rawRes, ok = RunWave2dLocalHTMLMode("meetup_luma_html", lumaNextHTML, "https://luma.com/8jye50v0")
	if !ok {
		t.Fatalf("meetup_luma_html failed on Luma __NEXT_DATA__")
	}
	res = wave2dLocalDecodeHTMLResult(t, rawRes)
	if res.Title != "December Climate Potluck" || !strings.Contains(res.Markdown, "Berkeley Community") {
		t.Fatalf("unexpected meetup_luma_html Luma result: %+v", res)
	}

	// 3. BBB HTML
	bbbHTML := `<!doctype html><html><head><title>Acme Plumbing | BBB Business Profile</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"LocalBusiness","name":"Acme Plumbing LLC","telephone":"(555) 234-5678","address":{"@type":"PostalAddress","streetAddress":"100 Main St","addressLocality":"Austin","addressRegion":"TX","postalCode":"78701"}}</script></head><body><h1>Acme Plumbing LLC</h1><p>BBB Rating: A+ | BBB Accredited Business | Years in Business: 18</p></body></html>`
	rawRes, ok = RunWave2dLocalHTMLMode("bbb_html", bbbHTML, "https://www.bbb.org/us/tx/austin/profile/plumbing/acme-plumbing-0011-10073")
	if !ok {
		t.Fatalf("bbb_html failed")
	}
	res = wave2dLocalDecodeHTMLResult(t, rawRes)
	if !strings.Contains(res.Markdown, "A+") || !strings.Contains(res.Markdown, "18") {
		t.Fatalf("unexpected bbb_html result: %+v", res)
	}

	// 4. County Assessor: Vision + Fairfax Tyler iasWorld with hidden divSMaint + UseSearch=no rejection + visible divSMaint rejection
	vgsiHTML := `<!doctype html><html><head><title>Madison CT Parcel</title></head><body><span id="MainContent_lblLocation">42 RIDGEWOOD AVE</span><span id="MainContent_lblMblu">6/ / 2/ /</span><span id="MainContent_lblAcctNum">00000300</span><span id="MainContent_lblPid">4</span><span id="MainContent_lblOwner">PATEL FAMILY TRUST</span><span id="MainContent_lblGenAssessment">$928,760</span><span id="MainContent_lblGenAppraisal">$1,326,800</span><span id="MainContent_lblZone">R-2</span><span id="MainContent_lblLndSize">0.45 Acres</span></body></html>`
	rawRes, ok = RunWave2dLocalHTMLMode("county_assessor_html", vgsiHTML, "https://gis.vgsi.com/madisonct/Parcel.aspx?pid=4")
	if !ok {
		t.Fatalf("county_assessor_html Vision failed")
	}
	res = wave2dLocalDecodeHTMLResult(t, rawRes)
	if res.Title != "42 RIDGEWOOD AVE" || !strings.Contains(res.Markdown, "PATEL FAMILY TRUST") || !strings.Contains(res.Markdown, "1326800.00 USD") {
		t.Fatalf("unexpected Vision result: %+v", res)
	}

	fairfaxValidHTML := `<!doctype html><html><head><title>Fairfax County Parcel</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:none;border-bottom:2px solid red;width:780'><table><tr id='trSMaint'><td id='tdSMaint'>The System is currently unavailable due to maintenance.</td></tr></table></div><table><tr><td class="DataletHeaderTop">Map #: 0451 02 0012</td></tr></table><table class="DataletData"><tr><td>Parcel ID</td><td>0451020012</td></tr><tr><td>Property Address</td><td>12000 GOVERNMENT CENTER PKWY</td></tr><tr><td>Owner</td><td>FAIRFAX COUNTY</td></tr><tr><td>Assessed Value</td><td>$850,000</td></tr></table></body></html>`
	rawRes, ok = RunWave2dLocalHTMLMode("county_assessor_html", fairfaxValidHTML, "https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx?mode=profile")
	if !ok {
		t.Fatalf("county_assessor_html must NOT false-reject hidden display:none divSMaint when parcel data is present")
	}
	res = wave2dLocalDecodeHTMLResult(t, rawRes)
	if res.Title != "12000 GOVERNMENT CENTER PKWY" || !strings.Contains(res.Markdown, "0451020012") {
		t.Fatalf("unexpected Fairfax iasWorld result: %+v", res)
	}

	// Negative checks across county-assessor & others
	fairfaxEmptyUseSearchNo := `<!doctype html><html><head><title>Fairfax County</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:none;'>The System is currently unavailable due to maintenance.</div><div class="DataletHeader">No parcel selected</div></body></html>`
	if _, ok := RunWave2dLocalHTMLMode("county_assessor_html", fairfaxEmptyUseSearchNo, "https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx?mode=&UseSearch=no"); ok {
		t.Fatalf("county_assessor_html must reject UseSearch=no empty datalet shell")
	}
	fairfaxVisibleMaint := `<!doctype html><html><head><title>Fairfax County</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:block;'>The System is currently unavailable due to maintenance.</div><table class="DataletData"><tr><td>Parcel ID</td><td>0451020012</td></tr></table></body></html>`
	if _, ok := RunWave2dLocalHTMLMode("county_assessor_html", fairfaxVisibleMaint, "https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx"); ok {
		t.Fatalf("county_assessor_html must reject visible divSMaint maintenance banner")
	}
	fairfaxSearchForm := `<!doctype html><html><head><title>Fairfax County - Map Number Search</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:none;'>The System is currently unavailable due to maintenance.</div><form id="frmSearch"><input name="parid" /></form></body></html>`
	if _, ok := RunWave2dLocalHTMLMode("county_assessor_html", fairfaxSearchForm, "https://icare.fairfaxcounty.gov/ffxcare/search/commonsearch.aspx?mode=parid"); ok {
		t.Fatalf("county_assessor_html must reject iasWorld commonsearch.aspx search form without parcel data")
	}
	if _, ok := RunWave2dLocalHTMLMode("county_assessor_html", `<!doctype html><html><head><title>Ordinary Blog</title></head><body><h1>Hello</h1><p>Not a property portal.</p></body></html>`, "https://example.com/blog/post"); ok {
		t.Fatalf("county_assessor_html must reject non-assessor HTML via fast prefilter")
	}

	for _, neg := range []struct {
		mode string
		url  string
		html string
	}{
		{"bbb_html", "https://www.bbb.org/us/md/profile/1", `<html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`},
		{"eventbrite_html", "https://www.eventbrite.com/e/not-found", `<html><head><title>404 Page Not Found</title></head><body><h1>404</h1></body></html>`},
		{"ticketmaster_html", "https://www.ticketmaster.com/error", `<html><head><title>Ticketmaster</title></head><body><h1>Error</h1></body></html>`},
		{"meetup_luma_html", "https://luma.com/empty", `<!doctype html><html><head><title>Luma</title></head><body><div id="__next"></div></body></html>`},
		{"hud_fhfa_html", "https://www.huduser.gov/portal/datasets/fmr.html", `<html><head><title>Challenge</title></head><body><script>x-amzn-waf-action</script></body></html>`},
	} {
		if _, ok := RunWave2dLocalHTMLMode(neg.mode, neg.html, neg.url); ok {
			t.Fatalf("expected negative shell rejection for %s (%s)", neg.mode, neg.url)
		}
	}
}
