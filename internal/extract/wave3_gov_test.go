package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func wave3GovDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3GovResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3GovManifestsOnDiskAndArcGISNarrowed(t *testing.T) {
	catAIDs := []string{
		"civicplus",
		"granicus-govdelivery",
		"municipal-cms-pack",
		"boarddocs",
		"civicclerk",
		"primegov",
		"agenda-portal-pack",
		"laserfiche-weblink",
		"accela-citizen-access",
		"tyler-energov",
		"opengov-portals",
		"public-bid-portals",
		"arcgis-hub",
		"dkan",
		"opendatasoft",
		"junar-tyler-data",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	for _, id := range catAIDs {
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
		if m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s.yaml uses retired detect-only", id)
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

	// Verify arcgis.yaml narrowed off *.arcgis.com while keeping universalEngine & arcgisRestLayer intact
	rawArc, err := os.ReadFile(resolveManifestPath("arcgis"))
	if err != nil {
		t.Fatalf("read arcgis.yaml: %v", err)
	}
	arcM, err := ParseDeclarativeYAMLManifest(rawArc)
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(arcgis.yaml): %v", err)
	}
	if !arcM.UniversalEngine || arcM.Match == nil || !arcM.Match.ArcgisRestLayer {
		t.Fatalf("arcgis.yaml must preserve universalEngine and arcgisRestLayer: %+v", arcM)
	}
	for _, d := range arcM.Domains {
		if d == "*.arcgis.com" {
			t.Fatalf("arcgis.yaml must narrow off *.arcgis.com")
		}
	}

	// #214 dkan must NOT claim data.cms.gov or healthdata.gov (owned by cms-data & cdc-wonder-healthdata)
	dkan := byID["dkan"]
	for _, d := range dkan.Domains {
		if d == "data.cms.gov" || d == "healthdata.gov" {
			t.Fatalf("dkan.yaml must NOT claim %q", d)
		}
	}
	if !dkan.UniversalEngine {
		t.Fatalf("dkan.yaml must set universalEngine: true")
	}

	// #215 opendatasoft must set strict_robots: true and support direct /api/explore/v2.1/catalog/datasets
	ods := byID["opendatasoft"]
	if !ods.StrictRobots {
		t.Fatalf("opendatasoft.yaml must set strict_robots: true")
	}
	if tm, ok := wave3GovResolveManifest(t, ods, "https://public.opendatasoft.com/explore/assets/geonames-all-cities-with-a-population-1000/"); ok || tm != nil {
		t.Fatalf("opendatasoft must NOT rewrite HTML /explore/assets/ to /api/: %+v", tm)
	}
	if tm, ok := wave3GovResolveManifest(t, ods, "https://data.townofcary.org/api/explore/v2.1/catalog/datasets?limit=3"); !ok || tm.ExtractMode() != "opendatasoft_dataset_json" {
		t.Fatalf("opendatasoft direct API route failed: ok=%v tm=%+v", ok, tm)
	}

	// #202 granicus-govdelivery must NOT rewrite HTML bulletins to .rss
	gd := byID["granicus-govdelivery"]
	if tm, ok := wave3GovResolveManifest(t, gd, "https://content.govdelivery.com/accounts/ILEVANSTON/bulletins/4345149"); ok || tm != nil {
		t.Fatalf("granicus-govdelivery must NOT rewrite HTML bulletin to .rss: %+v", tm)
	}

	// #205 civicclerk portal -> same-eTLD+1 api twin
	cc := byID["civicclerk"]
	if tm, ok := wave3GovResolveManifest(t, cc, "https://mauicounty.portal.civicclerk.com/"); !ok || tm.FetchURL != "https://mauicounty.api.civicclerk.com/v1/Events?$top=25" {
		t.Fatalf("civicclerk portal twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3GovResolveManifest(t, cc, "https://mauicounty.portal.civicclerk.com/event/1023/overview"); !ok || tm.FetchURL != "https://mauicounty.api.civicclerk.com/v1/Events/1023" {
		t.Fatalf("civicclerk event twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	// The dsl: 2 events-list spec drops unpublished events, so a page holding
	// only unpublished events must not render (legacy civicclerk_json parity).
	// This lives here rather than as a fixture negativeCase: the hub's
	// raw-payload content classifier rightly reads a named event as active.
	if tm, ok := wave3GovResolveManifest(t, cc, "https://mauicounty.portal.civicclerk.com/events"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("civicclerk events list must resolve to a dslV2 spec: ok=%v tm=%+v", ok, tm)
	} else if doc, ok := tm.Format(`{"value":[{"id":1,"eventName":"Hidden","isPublished":false}]}`); ok {
		t.Fatalf("civicclerk events list rendered an only-unpublished page: %+v", doc)
	}

	// #213 arcgis-hub sparse fields[datasets] defaultQueryParams & 4 MiB maxBytes
	ah := byID["arcgis-hub"]
	if tm, ok := wave3GovResolveManifest(t, ah, "https://opendata.dc.gov/api/v3/datasets?page[size]=1"); !ok || tm.EffectiveMaxBytes() != 4*1024*1024 || !strings.Contains(tm.FetchURL, "fields%5Bdatasets%5D=") {
		t.Fatalf("arcgis-hub /api/v3/datasets twin mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #216 junar-tyler-data must NOT claim *.socrata.com
	jt := byID["junar-tyler-data"]
	for _, d := range jt.Domains {
		if strings.Contains(d, "socrata.com") {
			t.Fatalf("junar-tyler-data must NOT claim socrata.com: %q", d)
		}
	}
}

func TestWave3GovHTMLExtractorsAndGuardrails(t *testing.T) {
	modes := []string{
		"govdelivery_html",
		"municipal_cms_html",
		"boarddocs_html",
		"civicclerk_html",
		"primegov_html",
		"agenda_portal_html",
		"accela_html",
		"tyler_energov_html",
		"opengov_html",
		"public_bid_html",
		"arcgis_hub_html",
		"junar_tyler_html",
	}
	for _, m := range modes {
		if !IsWave3GovHTMLMode(m) {
			t.Fatalf("IsWave3GovHTMLMode(%q) = false", m)
		}
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", m)
		}
	}

	// 1. #201 CivicPlus DocumentCenter & CivicAlerts HTML delta on civicplus_agenda_html
	cpDocHTML := `<!doctype html><html><head><title>Document Center • Brownwood, TX • CivicEngage</title></head><body><div data-cpRole="structuralContainer"><h1>Document Center</h1><a href="/DocumentCenter/View/9988/Budget-FY27">FY27 Adopted Budget Packet</a></div></body></html>`
	cpRes := Round2RunHTML("civicplus_agenda_html", cpDocHTML, "https://www.brownwoodtexas.gov/DocumentCenter", "civicplus")
	if cpRes == nil || !strings.Contains(cpRes.Markdown, "FY27 Adopted Budget Packet") {
		t.Fatalf("civicplus_agenda_html DocumentCenter failed: res=%+v", cpRes)
	}
	cpAlertsHTML := `<!doctype html><html><head><title>CivicAlerts • Springfield, MO • CivicEngage</title></head><body><div data-cpRole="structuralContainer"><h1>CivicAlerts</h1><a href="/CivicAlerts.aspx?AID=412">Winter Weather Advisory</a></div></body></html>`
	cpAlertRes := Round2RunHTML("civicplus_agenda_html", cpAlertsHTML, "https://www.springfieldmo.gov/CivicAlerts.aspx", "civicplus")
	if cpAlertRes == nil || !strings.Contains(cpAlertRes.Markdown, "Winter Weather Advisory") {
		t.Fatalf("civicplus_agenda_html CivicAlerts failed: res=%+v", cpAlertRes)
	}

	// 2. #202 GovDelivery bulletin HTML & 406 negative guard
	gdHTML := `<!doctype html><html><head><title>Evanston City Updates</title></head><body><div id="shared_bulletin" class="bulletin_display"><div id="bulletin_header">City of Evanston • 11/24/2026</div><h1 class="bulletin_subject">Winter Snow Operations Update</h1><div id="bulletin_body"><p>Crews are prepared for winter snow clearing operations across municipal arterials and neighborhood routes.</p><a href="https://www.cityofevanston.org/snow">Snow Map</a></div></div></body></html>`
	rawGD, okGD := RunWave3GovHTMLMode("govdelivery_html", gdHTML, "https://content.govdelivery.com/accounts/ILEVANSTON/bulletins/4345149")
	if !okGD || !strings.Contains(rawGD, "Winter Snow Operations Update") {
		t.Fatalf("govdelivery_html failed: ok=%v raw=%s", okGD, rawGD)
	}
	if _, ok406 := RunWave3GovHTMLMode("govdelivery_html", `<html><head><title>Not Acceptable</title></head><body><h1>406</h1></body></html>`, "https://content.govdelivery.com/accounts/ILEVANSTON/bulletins/4345149"); ok406 {
		t.Fatalf("govdelivery_html must reject 406 Not Acceptable")
	}

	// 3. #203 Municipal CMS Pack (Revize + OpenCities)
	revizeHTML := `<!doctype html><html><head><title>Meetings - Maple Valley WA</title><link rel="stylesheet" href="/revize/plugins/setup/css/revize.css"></head><body><main id="main"><h1>City Council Agendas and Minutes</h1><p>Access city council meeting packets and approved minutes.</p><a href="/revize/plugins/document_center/files/agenda_2026_11.pdf">November 2026 Council Agenda</a></main></body></html>`
	rawMC, okMC := RunWave3GovHTMLMode("municipal_cms_html", revizeHTML, "https://www.maplevalleywa.gov/government/city_council_meetings_agendas_and_minutes.php")
	if !okMC || !strings.Contains(rawMC, "revize") {
		t.Fatalf("municipal_cms_html failed: ok=%v raw=%s", okMC, rawMC)
	}

	// 4. #204 BoardDocs CloudFront 403 rejection
	if _, okBD := RunWave3GovHTMLMode("boarddocs_html", `<html><head><title>ERROR: The request could not be satisfied</title></head><body><h1>403 ERROR</h1><p>Error from cloudfront</p></body></html>`, "https://go.boarddocs.com/ca/sandi/Board.nsf/Public"); okBD {
		t.Fatalf("boarddocs_html must reject CloudFront 403")
	}

	// 5. #208 Laserfiche WebLink missing-repo CookieCheck error guidance
	lfMissing := `<!doctype html><html><head><title>STR_ERROR_PAGE_TITLE</title></head><body><p id="ErrorMsg">INDEX_COOKIE_WARNING</p></body></html>`
	if lfRes := Round2RunHTML("laserfiche_missing_repo_html", lfMissing, "https://records.hawaiicounty.gov/WebLink/DocView.aspx?id=991357&dbid=1&cr=1", "laserfiche-weblink"); lfRes == nil || !strings.Contains(lfRes.Markdown, "repo=") {
		t.Fatalf("laserfiche_missing_repo_html failed: res=%+v", lfRes)
	}

	// 6. #209 Accela Citizen Access: extracts CapDetail spans, rejects Default.aspx "Message Bar" without permit fields
	accGood := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><span id="ctl00_PlaceHolderMain_lblPermitNumber">PMT-3398658</span><span id="ctl00_PlaceHolderMain_lblPermitType">Combination Building Permit</span><span id="ctl00_PlaceHolderMain_lblRecordStatus">Closed</span><div id="ctl00_PlaceHolderMain_divWorkLocation">1200 Third Ave, San Diego, CA</div></body></html>`
	rawAcc, okAcc := RunWave3GovHTMLMode("accela_html", accGood, "https://aca-prod.accela.com/SANDIEGO/Cap/CapDetail.aspx?Module=DSD&capID1=REC26")
	if !okAcc || !strings.Contains(rawAcc, "PMT-3398658") || !strings.Contains(rawAcc, "Combination Building Permit") {
		t.Fatalf("accela_html positive failed: ok=%v raw=%s", okAcc, rawAcc)
	}
	accBad := `<!doctype html><html><head><title>Accela Citizen Access</title></head><body><h1>Message Bar</h1><form id="aspnetForm"><input name="txtSearch" /></form></body></html>`
	if _, ok := RunWave3GovHTMLMode("accela_html", accBad, "https://aca-prod.accela.com/SANDIEGO/Default.aspx"); ok {
		t.Fatalf("accela_html must reject Default.aspx without permit fields")
	}

	// 7. #210 Tyler EnerGov rejects unhydrated AngularJS SPA shell "Welcome to portal home"
	egBad := `<!doctype html><html ng-app="app.main"><head><title>SelfService Public Site</title></head><body><h1>Welcome to portal home</h1><div ui-view></div></body></html>`
	if _, ok := RunWave3GovHTMLMode("tyler_energov_html", egBad, "https://energovweb.capecoral.gov/EnerGovProd/selfservice"); ok {
		t.Fatalf("tyler_energov_html must reject unhydrated AngularJS SelfService shell")
	}

	// 8. #211 OpenGov rejects "OpenGov — Page Not Found" and Cloudflare challenge; extracts window.gon
	ogBad := `<!doctype html><html><head><title>OpenGov — Page Not Found</title></head><body><h1>Page Not Found</h1></body></html>`
	if _, ok := RunWave3GovHTMLMode("opengov_html", ogBad, "https://stories.opengov.com/missing"); ok {
		t.Fatalf("opengov_html must reject OpenGov — Page Not Found")
	}
	ogGood := `<!doctype html><html><head><title>City of Torrance Transparency</title></head><body><script>window.gon = {"entity":{"name":"City of Torrance"},"currentFiscalYear":"2026","views":[{"id":"v1","title":"Annual Operating Budget"}]};</script><div id="App"><p>Explore annual operating budgets, capital projects, and department expenditures.</p></div></body></html>`
	if rawOG, ok := RunWave3GovHTMLMode("opengov_html", ogGood, "https://torranceca.opengov.com/transparency"); !ok || !strings.Contains(rawOG, "City of Torrance") {
		t.Fatalf("opengov_html positive failed: ok=%v raw=%s", ok, rawOG)
	}

	// 9. #212 Public Bid Portals: public BidNet page WITH header .loginWindow + real bid fields SUCCEEDS; login-gated page returns nil
	bidPublic := `<!doctype html><html><head><title>W. 38th Ave Multimodal Improvements</title><script type="application/ld+json">{"@type":"Organization","name":"City and County of Denver"}</script></head><body><header><div class="loginWindow"><input type="password" name="pwd" /><a href="/login">Login</a></div></header><main><h1>202686685 - W. 38th Ave. Multimodal Improvements Design Services</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443656</div></div><div class="mets-field"><div class="mets-field-label">Closing Date</div><div class="mets-field-body">2026-12-15 14:00 MST</div></div></main></body></html>`
	rawBid, okBid := RunWave3GovHTMLMode("public_bid_html", bidPublic, "https://www.bidnetdirect.com/colorado/solicitations/open-bids/W-38th-Ave-Multimodal-Improvements-Design-Services/0000443656")
	if !okBid || !strings.Contains(rawBid, "0000443656") || !strings.Contains(rawBid, "City and County of Denver") {
		t.Fatalf("public_bid_html must extract public BidNet page with header loginWindow: ok=%v raw=%s", okBid, rawBid)
	}
	bidGated := `<!doctype html><html><head><title>BidNet Direct</title></head><body><main><h1>Sign In to View Documents</h1><p>You must be logged in and register to download solicitation attachments.</p><form><input type="password" name="password" /></form></main></body></html>`
	if _, ok := RunWave3GovHTMLMode("public_bid_html", bidGated, "https://www.bidnetdirect.com/colorado/solicitations/download/0000443656"); ok {
		t.Fatalf("public_bid_html must return nil on login-gated download page")
	}

	// 11. #207 Agenda Portal Pack (eScribe positive + empty WebForms shell rejected)
	escribeHTML := `<!doctype html><html><head><title>London City Council - eSCRIBE</title></head><body><div id="ctl00_MainContent_MeetingListUpdateProgress"><select id="MeetingTypeListbox"></select><a href="/Meeting.aspx?Id=44120&Agenda=Merged">City Council 2026-12-01</a></div></body></html>`
	if rawAG, okAG := RunWave3GovHTMLMode("agenda_portal_html", escribeHTML, "https://pub-london.escribemeetings.com/"); !okAG || !strings.Contains(rawAG, "escribe") {
		t.Fatalf("agenda_portal_html positive failed: ok=%v raw=%s", okAG, rawAG)
	}
	if _, okEmptyAG := RunWave3GovHTMLMode("agenda_portal_html", `<!doctype html><html><head><title>Search Meetings</title></head><body><div id="ctl00_ContentPlaceHolder1_SearchAgendasMeetings"><span class="agendasearch-message">Select criteria</span></div></body></html>`, "https://houston.novusagenda.com/agendapublic/"); okEmptyAG {
		t.Fatalf("agenda_portal_html must reject empty search view without meeting rows")
	}

	// 12. #205 CivicClerk empty SPA shell rejected vs hydrated article accepted
	if _, okCCEmpty := RunWave3GovHTMLMode("civicclerk_html", `<!doctype html><html><head><title>Public Portal • CivicClerk</title></head><body><div id="root"></div><script src="/assets/apis-123.js"></script></body></html>`, "https://mauicounty.portal.civicclerk.com/"); okCCEmpty {
		t.Fatalf("civicclerk_html must reject unhydrated Vite SPA shell")
	}

	// 13. #213 ArcGIS Hub thin SPA shell rejected vs Dataset JSON-LD accepted
	if _, okArcEmpty := RunWave3GovHTMLMode("arcgis_hub_html", `<!doctype html><html><head><title>ArcGIS Hub</title></head><body><div id="root"></div></body></html>`, "https://cityofwichita.hub.arcgis.com/"); okArcEmpty {
		t.Fatalf("arcgis_hub_html must reject thin ArcGIS Hub SPA shell")
	}
	arcHTML := `<!doctype html><html><head><title>DC Open Data</title><script type="application/ld+json">{"@type":"Dataset","name":"Street Centerlines","description":"Washington DC street centerlines GIS dataset."}</script></head><body><h1>Street Centerlines</h1></body></html>`
	if rawArc, okArc := RunWave3GovHTMLMode("arcgis_hub_html", arcHTML, "https://opendata.dc.gov/datasets/street-centerlines"); !okArc || !strings.Contains(rawArc, "Street Centerlines") {
		t.Fatalf("arcgis_hub_html positive failed: ok=%v raw=%s", okArc, rawArc)
	}

	// 14. #216 Junar HTML
	junarHTML := `<!doctype html><html><head><title>Business Registry 2018</title></head><body><div class="dataStreamBox"><h1>Business Registry 2018</h1><p>Municipal business registry records.</p><a href="/dataviews/251890/business-registry-2018/data.csv">CSV</a></div></body></html>`
	if rawJH, okJH := RunWave3GovHTMLMode("junar_tyler_html", junarHTML, "https://data.paloalto.gov/dataviews/251890/business-registry-2018/"); !okJH || !strings.Contains(rawJH, "Business Registry 2018") {
		t.Fatalf("junar_tyler_html positive failed: ok=%v raw=%s", okJH, rawJH)
	}
}

func TestWave3GovJSONAndTextFormatters(t *testing.T) {
	// 1. #205 CivicClerk OData list & single event
	ccList := `{"@odata.context":"https://mauicounty.api.civicclerk.com/v1/$metadata#Events","value":[{"id":1023,"eventName":"County Council Regular Meeting","eventDate":"2026-12-04T09:00:00Z","startDateTime":"2026-12-04T09:00:00Z","isPublished":true,"agendaName":"Regular Agenda","categoryName":"Council"}]}`
	rawCC, okCC := FormatWave3GovJSONMode("civicclerk_json", []byte(ccList), nil, "https://mauicounty.api.civicclerk.com/v1/Events?$top=3")
	if !okCC || !strings.Contains(rawCC, "County Council Regular Meeting") {
		t.Fatalf("civicclerk_json failed: ok=%v raw=%s", okCC, rawCC)
	}

	// 2. #210 EnerGov, #211 OpenGov JSON (#206 PrimeGov JSON is `dsl: 2`, covered by the batch-1 goldens)
	if rawEGJ, okEGJ := FormatWave3GovJSONMode("tyler_energov_json", []byte(`{"Result":{"Entities":[{"CaseNumber":"BLDR-2026-0412","CaseType":"Building","CaseStatus":"Issued","AddressDisplay":"1015 Cultural Park Blvd"}]}}`), nil, "https://energovweb.capecoral.gov/EnerGovProd/selfservice/api/energov/permits"); !okEGJ || !strings.Contains(rawEGJ, "BLDR-2026-0412") {
		t.Fatalf("tyler_energov_json failed: ok=%v raw=%s", okEGJ, rawEGJ)
	}
	if rawOGJ, okOGJ := FormatWave3GovJSONMode("opengov_json", []byte(`{"data":[{"id":"b1","title":"FY26 Budget"}]}`), nil, "https://torranceca.opengov.com/api/v1/reports"); !okOGJ || !strings.Contains(rawOGJ, "FY26 Budget") {
		t.Fatalf("opengov_json failed: ok=%v raw=%s", okOGJ, rawOGJ)
	}

	// 3. #213 ArcGIS Hub OGC GeoJSON & /api/v3/datasets (28 items -> capped at 25)
	var dsItems []string
	for i := 1; i <= 28; i++ {
		dsItems = append(dsItems, fmt.Sprintf(`{"id":"ds-%d","attributes":{"name":"DC Dataset %d","owner":"DCGIS","modified":1732500000}}`, i, i))
	}
	ahJSON := `{"data":[` + strings.Join(dsItems, ",") + `],"meta":{"stats":{"totalCount":28}}}`
	rawAH, okAH := FormatWave3GovJSONMode("arcgis_hub_json", []byte(ahJSON), nil, "https://opendata.dc.gov/api/v3/datasets?page[size]=28")
	if !okAH {
		t.Fatalf("arcgis_hub_json failed")
	}
	docAH := wave3GovDecodeDoc(t, rawAH)
	if len(docAH.Records) != 25 || *docAH.Total != 28 || !*docAH.Truncated {
		t.Fatalf("arcgis_hub_json cap mismatch: len=%d total=%v trunc=%v", len(docAH.Records), docAH.Total, docAH.Truncated)
	}
	ogcJSON := `{"type":"FeatureCollection","numberMatched":10,"numberReturned":1,"features":[{"id":"f1","properties":{"title":"Parks Polygons","owner":"ArcGIS"}}],"links":[]}`
	if rawOGC, okOGC := FormatWave3GovJSONMode("arcgis_hub_json", []byte(ogcJSON), nil, "https://hub.arcgis.com/api/search/v1/collections/all/items"); !okOGC || !strings.Contains(rawOGC, "Parks Polygons") {
		t.Fatalf("arcgis_hub_json OGC GeoJSON failed: ok=%v raw=%s", okOGC, rawOGC)
	}

	// 4. #214 DKAN single item & #215 OpenDataSoft catalog list via FormatRound2JSONDoc
	dkanItem := `{"@type":"dcat:Dataset","title":"Agent Broker Registration Tracker","identifier":"e4rr-zk4i","description":"Registration tracker.","modified":"2026-11-27T14:43:00+00:00","license":"https://www.usa.gov/publicdomain/label/1.0/","publisher":{"data":{"name":"data.healthcare.gov"}},"distribution":[{"data":{"downloadURL":"https://data.healthcare.gov/sites/default/files/AB.csv"}}]}`
	docDK, okDK := FormatRound2JSONDoc("dkan_metastore_json", []byte(dkanItem), nil, "https://data.healthcare.gov/api/1/metastore/schemas/dataset/items/e4rr-zk4i")
	if !okDK || docDK == nil || !strings.Contains(docDK.Markdown, "Agent Broker Registration Tracker") {
		t.Fatalf("dkan_metastore_json failed: ok=%v doc=%+v", okDK, docDK)
	}
	odsJSON := `{"total_count":1,"results":[{"dataset_id":"geonames-cities","metas":{"default":{"title":"Geonames Cities","publisher":"OpenDataSoft","modified":"2026-11-01"}}}]}`
	if docODS, okODSJ := FormatRound2JSONDoc("opendatasoft_dataset_json", []byte(odsJSON), nil, "https://data.townofcary.org/api/explore/v2.1/catalog/datasets"); !okODSJ || docODS == nil || !strings.Contains(docODS.Markdown, "Geonames Cities") {
		t.Fatalf("opendatasoft_dataset_json catalog list failed: ok=%v doc=%+v", okODSJ, docODS)
	}

	// 5. #216 Junar NotAuthenticated rejected & Tyler catalog v1 accepted
	if _, okJT := FormatWave3GovJSONMode("junar_tyler_json", []byte(`{"status":403,"error":"NotAuthenticated"}`), nil, "https://escazu.cloudapi.junar.com/api/v2/datastreams/"); okJT {
		t.Fatalf("junar_tyler_json must reject NotAuthenticated 403")
	}
	tylerCat := `{"resultSetSize":1,"results":[{"resource":{"id":"abc-123","name":"Tyler Sample Dataset","type":"dataset"},"permalink":"https://data.tylertech.com/d/abc-123"}]}`
	if rawTC, okTC := FormatWave3GovJSONMode("junar_tyler_json", []byte(tylerCat), nil, "https://data.tylertech.com/api/catalog/v1"); !okTC || !strings.Contains(rawTC, "Tyler Sample Dataset") {
		t.Fatalf("junar_tyler_json Tyler catalog v1 failed: ok=%v raw=%s", okTC, rawTC)
	}

	// 6. #204 BoardDocs Domino XML & CloudFront 403 rejection
	bdXML := `<meetings><meeting><id>M1</id><name>Regular Board Meeting</name><date>2026-12-10</date></meeting></meetings>`
	if rawBD, okBD := FormatWave3GovTextMode("boarddocs_text", bdXML, map[string]string{"org": "sandi"}, "https://go.boarddocs.com/ca/sandi/Board.nsf/BD-GetMeetingsList"); !okBD || !strings.Contains(rawBD, "Regular Board Meeting") {
		t.Fatalf("boarddocs_text XML failed: ok=%v raw=%s", okBD, rawBD)
	}
	if _, okBD403 := FormatWave3GovTextMode("boarddocs_text", `<html><head><title>ERROR: The request could not be satisfied</title></head><body><h1>403 ERROR</h1><p>Error from cloudfront</p></body></html>`, nil, "https://go.boarddocs.com/ca/sandi/Board.nsf/BD-GetMeetingsList"); okBD403 {
		t.Fatalf("boarddocs_text must reject CloudFront 403")
	}
}

func TestWave3GovFixturesJSONValid(t *testing.T) {
	catAIDs := []string{
		"civicplus", "granicus-govdelivery", "municipal-cms-pack", "boarddocs",
		"civicclerk", "primegov", "agenda-portal-pack", "laserfiche-weblink",
		"accela-citizen-access", "tyler-energov", "opengov-portals", "public-bid-portals",
		"arcgis-hub", "dkan", "opendatasoft", "junar-tyler-data",
	}
	for _, id := range catAIDs {
		raw, err := os.ReadFile(resolveAdapterFixturePath(id))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", id, err)
		}
		var fx struct {
			AdapterID      string   `json:"adapterId"`
			Mode           string   `json:"mode"`
			InputURL       string   `json:"inputUrl"`
			MockPayload    string   `json:"mockPayload"`
			ExpectIncludes []string `json:"expectMarkdownIncludes"`
			NegativeCases  []struct {
				Name    string `json:"name"`
				Status  int    `json:"status"`
				Payload string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("invalid JSON in %s.json: %v", id, err)
		}
		if fx.AdapterID != id || (fx.Mode != "twin" && fx.Mode != "html") || fx.InputURL == "" || fx.MockPayload == "" || len(fx.NegativeCases) < 4 {
			t.Fatalf("fixture %s.json contract failed: id=%q mode=%q neg=%d", id, fx.AdapterID, fx.Mode, len(fx.NegativeCases))
		}
	}
}

func TestWave3GovDKANExcludedHostsAndPublicBidHeader(t *testing.T) {
	// #214 DKAN must NEVER match data.cms.gov, healthdata.gov, or www.healthdata.gov
	excludedTwinURLs := []string{
		"https://data.cms.gov/dataset/mj5m-pzi6",
		"https://data.cms.gov/api/1/metastore/schemas/dataset/items/mj5m-pzi6",
		"https://healthdata.gov/dataset/my-dataset",
		"https://healthdata.gov/api/1/metastore/schemas/dataset/items/my-dataset",
		"https://www.healthdata.gov/dataset/my-dataset",
	}
	for _, u := range excludedTwinURLs {
		if m, ok := ResolveDeclarativeTwin(u); ok && m != nil && m.AdapterID == "dkan" {
			t.Fatalf("dkan must NEVER match excluded host URL %s (got %+v)", u, m)
		}
	}
	if m, ok := ResolveDeclarativeTwin("https://data.healthcare.gov/dataset/e4rr-zk4i"); !ok || m == nil || m.AdapterID != "dkan" {
		t.Fatalf("dkan must match data.healthcare.gov: ok=%v m=%+v", ok, m)
	}
	if m, ok := ResolveDeclarativeTwin("https://data.medicaid.gov/dataset/ae4d5347-5137-5f6c-b66c-3420fa0316d8"); !ok || m == nil || m.AdapterID != "medicaid-nadac" {
		t.Fatalf("medicaid-nadac must match data.medicaid.gov: ok=%v m=%+v", ok, m)
	}

	// #212 Public Bid Portals: concise (<65w) BidNet solicitation with header .loginWindow password input extracts cleanly
	conciseBidNet := `<!doctype html><html><head><title>RFP-2026-101 - Snow Plowing</title></head><body><header><div class="loginWindow"><input type="password" name="pwd"/><a href="/login">Login</a></div></header><main><h1>RFP-2026-101 - Snow Plowing</h1><div class="mets-field"><div class="mets-field-label">Reference Number</div><div class="mets-field-body">0000443657</div></div><div class="mets-field"><div class="mets-field-label">Closing Date</div><div class="mets-field-body">2026-12-20</div></div><div class="mets-field"><div class="mets-field-label">Location</div><div class="mets-field-body">Denver, CO</div></div></main></body></html>`
	rawBid, okBid := RunWave3GovHTMLMode("public_bid_html", conciseBidNet, "https://www.bidnetdirect.com/colorado/solicitations/open-bids/rfp/0000443657")
	if !okBid || !strings.Contains(rawBid, "0000443657") || !strings.Contains(rawBid, "Snow Plowing") {
		t.Fatalf("public_bid_html concise solicitation with header .loginWindow failed: ok=%v raw=%s", okBid, rawBid)
	}
}

func TestWave3GovM7PreemptionsAndLatency(t *testing.T) {
	// 1. #211 opengov-portals: <title>-less page with window.gon.launchDarklyKey before window.gon = {...} and /reporting-classic-app/ must match opengov-portals (never canvas-public-courses!)
	ogNoTitleHTML := `<!doctype html><html><head><meta name="description" content="City of Torrance Financial Transparency Portal"><script src="/reporting-classic-app/assets/@opengov/ovid/app.js"></script><script>window.gon = window.gon || {}; window.gon.launchDarklyKey = "ld-123"; window.__OG_ZEUS_GLOBAL_VARS = { LAUNCH_DARKLY_ENV_KEY: window.gon.launchDarklyKey }; window.gon = {"entity":{"name":"City of Torrance"},"currentFiscalYear":"2026","views":[{"id":"v1","title":"Annual Budget"}]};</script></head><body><div id="App"></div><a href="https://torranceca.opengov.com/transparency#/1">Budget</a></body></html>`
	declOG, okDeclOG := ApplyDeclarativeHTMLExtractor(ogNoTitleHTML, "https://torranceca.opengov.com/transparency", "", nil)
	if !okDeclOG || declOG == nil || declOG.ExtractorID != "opengov-portals" {
		t.Fatalf("expected opengov-portals without canvas-public-courses preemption, got ok=%v res=%+v", okDeclOG, declOG)
	}
	// Also test <title>-less page without entity.name falling back cleanly to meta[name="description"] / host
	ogHostFallbackHTML := `<!doctype html><html><head><meta name="description" content="Explore San Bernardino municipal budgets and spending."><script src="/reporting-classic-app/assets/app.js"></script><script>window.gon.launchDarklyKey="abc"; window.gon={};</script></head><body><div id="App"></div></body></html>`
	if resFB, okFB := ApplyDeclarativeHTMLExtractor(ogHostFallbackHTML, "https://sanbernardinoca.opengov.com/transparency", "", nil); !okFB || resFB == nil || resFB.ExtractorID != "opengov-portals" {
		t.Fatalf("expected opengov-portals meta/host fallback to succeed, got ok=%v res=%+v", okFB, resFB)
	}

	// 2. #202 granicus-govdelivery: unclosed <div> inside #bulletin_body email HTML still extracts cleanly
	gdUnclosedHTML := `<!doctype html><html><head><title>Press Release: Evanston Police Update</title></head><body><div id="bulletin_header">City of Evanston</div><div class="bulletin_body" id="bulletin_body"><table><tr><td><div><p>Evanston Police Department issued a community traffic safety advisory for the weekend.</p></td></tr></table></div><div id="bulletin_footer">Published Nov 2026</div></body></html>`
	if rawGD, okGD := RunWave3GovHTMLMode("govdelivery_html", gdUnclosedHTML, "https://content.govdelivery.com/accounts/ILEVANSTON/bulletins/4345149"); !okGD || !strings.Contains(rawGD, "traffic safety advisory") {
		t.Fatalf("govdelivery_html failed on unclosed email div in #bulletin_body: ok=%v raw=%s", okGD, rawGD)
	}

	// 3. #203 municipal-cms-pack: <h1>Home</h1> falls back to <title> before wave3GovIsGenericTitle AND 1.4 MiB HTML runs < 25ms
	muniHTML := `<!doctype html><html><head><title>City of Culver City - Home</title><meta name="generator" content="OpenCities"><script>` + strings.Repeat("var s=1;", 120000) + `</script><style>` + strings.Repeat(".x{margin:0}", 25000) + `</style></head><body><h1>Home</h1><main id="main"><p>Welcome to Culver City municipal services, agendas, and public notices for residents and businesses.</p><a href="/Document_Center/Agenda_11242026.pdf">Council Agenda PDF</a></main></body></html>`
	startM := time.Now()
	rawMuni, okMuni := RunWave3GovHTMLMode("municipal_cms_html", muniHTML, "https://www.culvercity.gov/Home")
	elapsedM := time.Since(startM)
	if !okMuni || !strings.Contains(rawMuni, "City of Culver City") {
		t.Fatalf("municipal_cms_html failed on <h1>Home</h1> + 1.4 MiB HTML: ok=%v", okMuni)
	}
	if elapsedM > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("municipal_cms_html exceeded 25ms latency budget: %v", elapsedM)
	}

	// 4. #202 granicus-govdelivery: email layout <td style="font-size: 0;"> wrapping .abe-column-block MUST NOT be dropped
	gdFontZeroHTML := `<!doctype html><html><head><title>Press Release: Evanston Police Update</title></head><body><div id="bulletin_header">City of Evanston • 11/28/2026</div><h1 class="bulletin_subject">Evanston Police Apprehend Suspect</h1><div class="bulletin_body" id="bulletin_body"><table class="abe-section-row"><tr><td style="text-align: center; vertical-align: top; font-size: 0; padding: 0;"><div class="abe-column-block" style="display: inline-block; font-size: 16px; text-align: left;"><p>Evanston Police Department detectives apprehended a suspect following a joint regional investigation with neighboring municipalities.</p></div></td></tr></table></div><div id="bulletin_footer">City of Evanston</div></body></html>`
	if rawGD0, okGD0 := RunWave3GovHTMLMode("govdelivery_html", gdFontZeroHTML, "https://content.govdelivery.com/accounts/ILEVANSTON/bulletins/4345149"); !okGD0 || !strings.Contains(rawGD0, "apprehended a suspect") {
		t.Fatalf("govdelivery_html dropped email layout font-size:0 td subtree: ok=%v raw=%s", okGD0, rawGD0)
	}

	// 5. #203 municipal-cms-pack: OpenCities <div id="main" role="main">...<div id="main-content"> on culvercity.gov & >440KB offset on glendaleaz.gov
	culverDivHTML := `<!doctype html><html><head><title>Home | City of Culver City</title><meta name="generator" content="OpenCities"></head><body><div id="main" role="main" class="main-outer-container"><div class="content-main-container"><div id="main-content"><h1>City of Culver City</h1><p>Welcome to Culver City municipal services, city council meetings, building permits, and neighborhood announcements.</p><a href="/Document_Center/Agenda.pdf">Agenda PDF</a></div></div></div></body></html>`
	if rawCulver, okCulver := RunWave3GovHTMLMode("municipal_cms_html", culverDivHTML, "https://www.culvercity.gov/Home"); !okCulver || !strings.Contains(rawCulver, "building permits") {
		t.Fatalf("municipal_cms_html failed on OpenCities div#main-content: ok=%v raw=%s", okCulver, rawCulver)
	}
	glendalePad := strings.Repeat(`<div class="nav-megamenu-item"><span>Department Link</span></div>`, 8500) // ~450KB before #main-content
	glendaleHTML := `<!doctype html><html><head><title>Home | City of Glendale</title><meta name="generator" content="OpenCities"></head><body><header>` + glendalePad + `</header><div id="main" role="main" class="main-outer-container"><div class="content-main-container"><div id="main-content"><h1>City of Glendale</h1><p>Explore Glendale AZ city services, utility billing, public safety updates, and council meeting agendas online.</p><a href="/Document_Center/Glendale_Agenda.pdf">Glendale Agenda PDF</a></div></div></div></body></html>`
	if rawGlendale, okGlendale := RunWave3GovHTMLMode("municipal_cms_html", glendaleHTML, "https://www.glendaleaz.gov/Home"); !okGlendale || !strings.Contains(rawGlendale, "utility billing") {
		t.Fatalf("municipal_cms_html failed on >440KB OpenCities #main-content (glendaleaz.gov): ok=%v raw=%s", okGlendale, rawGlendale)
	}
	// Large >250KB #main-content body is bounded cleanly so extraction finishes well under 25ms
	glendaleLargeBody := strings.Repeat(`<p>City of Glendale municipal services, public meetings, parks, and neighborhood programs. </p>`, 2800)
	glendaleLargeHTML := `<!doctype html><html><head><title>Home | City of Glendale</title><meta name="generator" content="OpenCities"><meta name="description" content="Official City of Glendale portal."></head><body><div id="main" role="main"><div id="main-content"><h1>City of Glendale</h1>` + glendaleLargeBody + `<a href="/Document_Center/Glendale_Agenda.pdf">Glendale Agenda PDF</a></div></div></body></html>`
	startGL := time.Now()
	rawGL, okGL := RunWave3GovHTMLMode("municipal_cms_html", glendaleLargeHTML, "https://www.glendaleaz.gov/Home")
	elapsedGL := time.Since(startGL)
	if !okGL || !strings.Contains(rawGL, "Official City of Glendale portal.") || len(rawGL) > 100_000 {
		t.Fatalf("municipal_cms_html large body cap failed: ok=%v len=%d", okGL, len(rawGL))
	}
	if elapsedGL > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("municipal_cms_html large body exceeded 25ms budget: %v", elapsedGL)
	}

	// 6. #208 laserfiche-weblink: Browse.aspx with empty <title> + CrawlerPreRender + repoName fallback + STR_* nav filtering
	lfBrowseHTML := `<!doctype html><html><head><title>
</title><script>run({ str_json: {"rootFolder":1,"repoName":"PublicDocuments"} });</script></head><body><browse-app>Loading...</browse-app><span id="CrawlerPreRender"><a href="/WebLink/Browse.aspx">STR_HOME</a><a href="/WebLink/Search.aspx">STR_SEARCH</a><a href="/WebLink/MyWebLink.aspx">STR_MY_WEBLINK</a><a href="/WebLink/About.aspx">STR_ABOUT</a><a href="/WebLink/Browse.aspx?id=100&dbid=1&repo=PublicDocuments">Agendas and Minutes</a><a href="/WebLink/DocView.aspx?id=143206&dbid=1&repo=PublicDocuments">Ordinance 26-15</a></span></body></html>`
	resLFBrowse, okLFBrowse := ApplyDeclarativeHTMLExtractor(lfBrowseHTML, "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1", "", nil)
	if !okLFBrowse || resLFBrowse == nil || resLFBrowse.ExtractorID != "laserfiche-weblink" ||
		!strings.Contains(resLFBrowse.Markdown, "PublicDocuments") || !strings.Contains(resLFBrowse.Markdown, "Agendas and Minutes") ||
		strings.Contains(resLFBrowse.Markdown, "STR_HOME") || strings.Contains(resLFBrowse.Markdown, "STR_SEARCH") {
		t.Fatalf("laserfiche-weblink Browse.aspx empty-title/repoName fallback failed: ok=%v res=%+v", okLFBrowse, resLFBrowse)
	}
	lfBrowseNoRepo := `<!doctype html><html><head><title></title></head><body><span id="CrawlerPreRender"><a href="/WebLink/Browse.aspx?id=100&dbid=1">Public Records Folder</a></span></body></html>`
	if resLFNoRepo, okLFNoRepo := ApplyDeclarativeHTMLExtractor(lfBrowseNoRepo, "https://records.hawaiicounty.gov/WebLink/Browse.aspx?dbid=1", "", nil); !okLFNoRepo || resLFNoRepo == nil || !strings.Contains(resLFNoRepo.Markdown, "Laserfiche WebLink Repository") {
		t.Fatalf("laserfiche-weblink generic repo fallback failed: ok=%v res=%+v", okLFNoRepo, resLFNoRepo)
	}
}
