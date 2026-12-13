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

func wave2cIpTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2cIpDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2cIpArchivesDispatchModePredicates(t *testing.T) {
	jsonModes := []string{
		"uspto_patentsview_json",
		"uspto_tsdr_json",
		"loc_gov_json",
		"chronicling_america_json",
		"national_archives_json",
		"dpla_json",
		"smithsonian_open_access_json",
		"hathitrust_json",
	}
	for _, m := range jsonModes {
		if !IsWave2cIpArchivesJSONMode(m) {
			t.Fatalf("IsWave2cIpArchivesJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2cIpArchivesJSONMode("unknown_json") {
		t.Fatalf("IsWave2cIpArchivesJSONMode(unknown_json) = true, want false")
	}

	htmlModes := []string{
		"uspto_patentsview_html",
		"uspto_tsdr_html",
		"uspto_ppubs_html",
		"copyright_office_html",
		"loc_gov_html",
		"chronicling_america_html",
		"national_archives_html",
		"dpla_html",
		"smithsonian_open_access_html",
	}
	for _, m := range htmlModes {
		if !IsWave2cIpArchivesHTMLMode(m) {
			t.Fatalf("IsWave2cIpArchivesHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2cIpArchivesHTMLMode("unknown_html") {
		t.Fatalf("IsWave2cIpArchivesHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2cIpArchivesPatentsViewAndTSDR(t *testing.T) {
	// 1. #121 USPTO ODP patentFileWrapperDataBag capped at <= 25 with NextCursor
	var bag []string
	for i := 1; i <= 30; i++ {
		bag = append(bag, fmt.Sprintf(`{"applicationNumberText":"163300%02d","applicationMetaData":{"inventionTitle":"Battery Thermal Control %d","patentNumber":"112233%02d","filingDate":"2020-05-01","grantDate":"2022-03-15","applicationStatusDescriptionText":"Patented Case","firstInventorName":"Alice Inventor","firstApplicantName":"Example Labs Inc."}}`, i, i, i))
	}
	odpPayload := `{"count":30,"patentFileWrapperDataBag":[` + strings.Join(bag, ",") + `]}`
	doc, ok := FormatWave2cIpArchivesJSONDoc("uspto_patentsview_json", []byte(odpPayload), nil, "https://api.uspto.gov/api/v1/patent/applications/search?q=163300")
	if !ok || doc == nil {
		t.Fatalf("uspto_patentsview_json ODP failed")
	}
	if len(doc.Records) != 25 || doc.Total == nil || *doc.Total != 30 || doc.Truncated == nil || !*doc.Truncated || doc.NextCursor != "25" {
		t.Fatalf("unexpected ODP pagination: len=%d total=%v trunc=%v cursor=%q", len(doc.Records), doc.Total, doc.Truncated, doc.NextCursor)
	}
	if !strings.Contains(doc.Markdown, "Battery Thermal Control 1") || !strings.Contains(doc.Markdown, "11223301") {
		t.Fatalf("unexpected ODP markdown: %s", doc.Markdown)
	}

	// Reject {"message":"Unauthorized"} and empty bag
	if _, badAuth := FormatWave2cIpArchivesJSONDoc("uspto_patentsview_json", []byte(`{"message":"Unauthorized"}`), nil, "https://api.uspto.gov/api/v1/patent/applications/16330077"); badAuth {
		t.Fatalf("expected ODP Unauthorized JSON to be rejected")
	}
	if _, emptyBag := FormatWave2cIpArchivesJSONDoc("uspto_patentsview_json", []byte(`{"count":0,"patentFileWrapperDataBag":[]}`), nil, "https://api.uspto.gov/api/v1/patent/applications/search?q=none"); emptyBag {
		t.Fatalf("expected empty patentFileWrapperDataBag to be rejected")
	}

	// Legacy PatentsView shape
	legacyPV := `{"total_patent_count":1,"patents":[{"patent_id":"11223344","patent_title":"Optical Sensor Array","patent_date":"2022-01-11","inventors":[{"inventor_first_name":"Ada","inventor_last_name":"Lovelace"}],"assignees":[{"assignee_organization":"Optics Corp"}]}]}`
	legDoc, legOK := FormatWave2cIpArchivesJSONDoc("uspto_patentsview_json", []byte(legacyPV), nil, "https://api.patentsview.org/api/v1/patent/")
	if !legOK || legDoc == nil || !strings.Contains(legDoc.Markdown, "Optical Sensor Array") {
		t.Fatalf("legacy patentsview_json failed: ok=%v doc=%+v", legOK, legDoc)
	}

	// 2. #122 TSDR JSON + live /statusview/ HTML
	tsdrJSON := `{"trademarks":[{"status":{"serialNumber":"78787878","usRegistrationNumber":"3197184","markIdentification":"MAC MEMPHIS ATHLETIC CAMPUS","tm5StatusDesc":"LIVE/REGISTRATION/Issued and Active","filingDate":"2006-01-09","registrationDate":"2007-01-09"}}]}`
	tsdrDoc, tsdrOK := FormatWave2cIpArchivesJSONDoc("uspto_tsdr_json", []byte(tsdrJSON), nil, "https://tsdrapi.uspto.gov/ts/cd/casestatus/sn78787878/info.json")
	if !tsdrOK || tsdrDoc == nil || !strings.Contains(tsdrDoc.Markdown, "MAC MEMPHIS ATHLETIC CAMPUS") || !strings.Contains(tsdrDoc.Markdown, "78787878") {
		t.Fatalf("uspto_tsdr_json failed: ok=%v doc=%+v", tsdrOK, tsdrDoc)
	}

	tsdrHTML := `<!doctype html><html><head><title>Trademark Status &amp; Document Retrieval</title></head><body><li class="tabCot" id="statusTab"><div id="summary" number="78787878"><div class="row"><div class="key">Mark:</div><div class="value markText">MAC MEMPHIS ATHLETIC CAMPUS</div></div><div class="row"><div class="key">US Serial Number:</div><div class="value">78787878</div></div><div class="row"><div class="key">Application Filing Date:</div><div class="value">Jan. 09, 2006</div></div><div class="row"><div class="key">Register:</div><div class="value single">Principal</div></div><div class="row"><div class="key">Mark Type:</div><div class="value single">Collective Membership Mark</div></div></div></li></body></html>`
	tsdrRaw, tsdrHOK := RunWave2cIpArchivesHTMLMode("uspto_tsdr_html", tsdrHTML, "https://tsdr.uspto.gov/statusview/sn78787878")
	if !tsdrHOK {
		t.Fatalf("uspto_tsdr_html failed")
	}
	tsdrRes := wave2cIpDecodeHTMLResult(t, tsdrRaw)
	if tsdrRes.ExtractorID != "uspto-tsdr" || !strings.Contains(tsdrRes.Title, "MAC MEMPHIS ATHLETIC CAMPUS") || tsdrRes.PublishedTime != "2006-01-09" {
		t.Fatalf("unexpected tsdr_html result: %+v", tsdrRes)
	}
	if _, forbiddenOK := RunWave2cIpArchivesHTMLMode("uspto_tsdr_html", `<html><head><title>Error 403 Forbidden</title></head><body><h1>Error 403 Forbidden</h1></body></html>`, "https://tsdr.uspto.gov/statusview/sn00000000"); forbiddenOK {
		t.Fatalf("expected TSDR 403 page to be rejected")
	}
}

func TestWave2cIpArchivesPPUBSAndCopyrightOffice(t *testing.T) {
	// 1. #123 PPUBS HTML positive & empty <div class="layout"> SPA shell negative
	ppubsBasicHTML := `<!doctype html><html><head><title>Patent Public Search Basic | USPTO</title><meta name="description" content="Search full-text U.S. patents and published applications."></head><body><main><h1>Patent Public Search Basic</h1><p>Enter search terms, patent numbers, or classification codes to retrieve U.S. patent documents.</p></main></body></html>`
	ppRaw, ppOK := RunWave2cIpArchivesHTMLMode("uspto_ppubs_html", ppubsBasicHTML, "https://ppubs.uspto.gov/basic/")
	if !ppOK {
		t.Fatalf("uspto_ppubs_html failed")
	}
	ppRes := wave2cIpDecodeHTMLResult(t, ppRaw)
	if ppRes.ExtractorID != "uspto-ppubs" || !strings.Contains(ppRes.Markdown, "Patent Public Search Basic") {
		t.Fatalf("unexpected ppubs_html result: %+v", ppRes)
	}
	if _, spaOK := RunWave2cIpArchivesHTMLMode("uspto_ppubs_html", `<!doctype html><html><head><title>Patent Public Search</title></head><body><div class="layout"></div><script src="/pubwebapp/main.js"></script></body></html>`, "https://ppubs.uspto.gov/pubwebapp/"); spaOK {
		t.Fatalf("expected PPUBS empty <div class=\"layout\"> SPA shell to be rejected")
	}

	// 2. #124 Copyright Office live JSON shape + negative checks (dsl: 2)
	coRawMan, errCO := os.ReadFile(resolveManifestPath("copyright-office"))
	if errCO != nil {
		t.Fatalf("read copyright-office manifest: %v", errCO)
	}
	coMan, errCOP := ParseDeclarativeYAMLManifest(coRawMan)
	if errCOP != nil {
		t.Fatalf("parse copyright-office manifest: %v", errCOP)
	}
	coURL := "https://api.publicrecords.copyright.gov/search_service_external/simple_search_dsl?query=TX0009000001"
	coPayload := `{"metadata":{"took_ms":27,"hit_count":1},"data":[{"score":1256.6,"hit":{"public_records_id":"voyager_32941460","type_of_record":"registration","registration_number":"TX0009000001","copyright_number_for_display":"TX0009000001","title_concatenated":"Firefighter Kayla.","registration_date":"2021-06-18","first_published_date":"2021-01-01","registration_class":"TX","type_of_work_to_english":"Text","claimants_list":[{"claimant_full_name":"Author Example."}],"author_statement_list":[{"author_full_name":"Author Example;"}],"isbn_list":[{"isbn":"9781515882404"}]}}]}`
	coDoc, coOK := FormatTwinOnManifest(coMan, coURL, coPayload, coURL)
	if !coOK || coDoc == nil || !strings.Contains(coDoc.Markdown, "Firefighter Kayla.") || !strings.Contains(coDoc.Markdown, "TX0009000001") {
		t.Fatalf("copyright-office dsl:2 failed: ok=%v doc=%+v", coOK, coDoc)
	}
	if coDoc.Records[0]["isbn"] != "9781515882404" {
		t.Fatalf("expected valid ISBN 9781515882404, got %v", coDoc.Records[0]["isbn"])
	}
	coEmptyURL := "https://api.publicrecords.copyright.gov/search_service_external/simple_search_dsl?query=none"
	if _, emptyCO := FormatTwinOnManifest(coMan, coEmptyURL, `{"metadata":{"hit_count":0},"data":[]}`, coEmptyURL); emptyCO {
		t.Fatalf("expected empty Copyright Office result to be rejected")
	}
	if _, spaCO := RunWave2cIpArchivesHTMLMode("copyright_office_html", `<!doctype html><html><head><title>Copyright Public Records System</title></head><body><app-root></app-root><script src="/main.js"></script></body></html>`, "https://publicrecords.copyright.gov/detailed-record/voyager_32941460"); spaCO {
		t.Fatalf("expected Copyright Office <app-root> SPA shell to be rejected")
	}
}

func TestWave2cIpArchivesLocGovAndChroniclingAmerica(t *testing.T) {
	// #125 LOC single item ?fo=json
	locItem := `{"item":{"id":"https://www.loc.gov/item/2014645520/","title":"Abraham Lincoln papers: Series 1. General Correspondence.","date":"1863-01-01","call_number":"MSS30189","format_headings":["Manuscripts"],"subject":["Lincoln, Abraham","United States--History--Civil War"],"contributor_names":["Lincoln, Abraham"],"description":["Draft emancipation proclamation correspondence."]}}`
	locDoc, locOK := FormatWave2cIpArchivesJSONDoc("loc_gov_json", []byte(locItem), nil, "https://www.loc.gov/item/2014645520/?fo=json")
	if !locOK || locDoc == nil || !strings.Contains(locDoc.Markdown, "Abraham Lincoln") || !strings.Contains(locDoc.Markdown, "MSS30189") {
		t.Fatalf("loc_gov_json item failed: ok=%v doc=%+v", locOK, locDoc)
	}
	if _, badLoc := FormatWave2cIpArchivesJSONDoc("loc_gov_json", []byte(`{"status":404,"message":"Not found"}`), nil, "https://www.loc.gov/item/missing/?fo=json"); badLoc {
		t.Fatalf("expected LOC 404 JSON to be rejected")
	}

	// #126 Chronicling America: both modern loc.gov collection ?fo=json AND legacy chroniclingamerica JSON
	caModern := `{"title":"Chronicling America","pagination":{"total":2},"results":[{"title":"New-York tribune. [volume]","date":"1866-04-10","id":"https://www.loc.gov/item/sn83030214/","contributor":["New York, N.Y."]}]}`
	caDoc, caOK := FormatWave2cIpArchivesJSONDoc("chronicling_america_json", []byte(caModern), nil, "https://www.loc.gov/collections/chronicling-america/?fo=json")
	if !caOK || caDoc == nil || !strings.Contains(caDoc.Markdown, "New-York tribune") {
		t.Fatalf("chronicling_america_json modern failed: ok=%v doc=%+v", caOK, caDoc)
	}

	caLegacy := `{"lccn":"sn83030214","name":"New-York tribune.","place_of_publication":"New York [N.Y.]","publisher":"Horace Greeley","start_year":"1866","end_year":"1924","issues":[{"date_issued":"1866-04-10","url":"https://chroniclingamerica.loc.gov/lccn/sn83030214/1866-04-10/ed-1.json"}]}`
	caLegDoc, caLegOK := FormatWave2cIpArchivesJSONDoc("chronicling_america_json", []byte(caLegacy), nil, "https://chroniclingamerica.loc.gov/lccn/sn83030214.json")
	if !caLegOK || caLegDoc == nil || !strings.Contains(caLegDoc.Markdown, "sn83030214") || !strings.Contains(caLegDoc.Markdown, "Horace Greeley") {
		t.Fatalf("chronicling_america_json legacy failed: ok=%v doc=%+v", caLegOK, caLegDoc)
	}
}

func TestWave2cIpArchivesNaraDplaSmithsonianHathiTrust(t *testing.T) {
	// #127 National Archives
	naraPayload := `{"body":{"hits":{"total":{"value":1},"hits":[{"_source":{"naId":"1667751","title":"Constitution of the United States","levelOfDescription":"Item","recordGroup":"Record Group 11","scopeAndContentNote":"Original engrossed and signed Constitution."}}]}}}`
	naraDoc, naraOK := FormatWave2cIpArchivesJSONDoc("national_archives_json", []byte(naraPayload), nil, "https://catalog.archives.gov/api/v2/records/search?q=constitution")
	if !naraOK || naraDoc == nil || !strings.Contains(naraDoc.Markdown, "1667751") || !strings.Contains(naraDoc.Markdown, "Constitution of the United States") {
		t.Fatalf("national_archives_json failed: ok=%v doc=%+v", naraOK, naraDoc)
	}
	if _, emptyNara := FormatWave2cIpArchivesJSONDoc("national_archives_json", []byte(`{"body":{"hits":{"total":{"value":0},"hits":[]}}}`), nil, "https://catalog.archives.gov/api/v2/records/search?q=none"); emptyNara {
		t.Fatalf("expected empty NARA hits to be rejected")
	}

	// #128 DPLA
	dplaPayload := `{"count":1,"docs":[{"id":"c3e08f4945e5b7d26386942a4a7f24a2","isShownAt":"https://digitalcollections.nypl.org/items/123","provider":{"name":"The New York Public Library"},"dataProvider":"NYPL","sourceResource":{"title":["Kittens playing"],"creator":["Unknown Studio"],"date":[{"displayDate":"1910"}],"type":["image"]}}]}`
	dplaDoc, dplaOK := FormatWave2cIpArchivesJSONDoc("dpla_json", []byte(dplaPayload), nil, "https://api.dp.la/v2/items?q=kittens")
	if !dplaOK || dplaDoc == nil || !strings.Contains(dplaDoc.Markdown, "Kittens playing") {
		t.Fatalf("dpla_json failed: ok=%v doc=%+v", dplaOK, dplaDoc)
	}
	if _, errDpla := FormatWave2cIpArchivesJSONDoc("dpla_json", []byte(`{"error":"invalid_api_key","message":"Invalid or inactive API key."}`), nil, "https://api.dp.la/v2/items?q=kittens"); errDpla {
		t.Fatalf("expected DPLA invalid_api_key to be rejected")
	}

	// #129 Smithsonian Open Access
	siPayload := `{"status":200,"responseCode":1,"response":{"rowCount":1,"rows":[{"id":"edanmdm-nasm_A19700102000","title":"Command Module, Apollo 11","unitCode":"NASM","type":"edanmdm","url":"apollo-11-command-module-columbia:nasm_A19700102000","content":{"descriptiveNonRepeating":{"data_source":"National Air and Space Museum","record_link":"https://airandspace.si.edu/collection-objects/command-module-apollo-11/nasm_A19700102000"},"freetext":{"date":[{"content":"1969"}],"topic":[{"content":"Spaceflight"}]}}}]}}`
	siDoc, siOK := FormatWave2cIpArchivesJSONDoc("smithsonian_open_access_json", []byte(siPayload), nil, "https://api.si.edu/openaccess/api/v1.0/search?q=apollo")
	if !siOK || siDoc == nil || !strings.Contains(siDoc.Markdown, "Command Module, Apollo 11") || !strings.Contains(siDoc.Markdown, "National Air and Space Museum") {
		t.Fatalf("smithsonian_open_access_json failed: ok=%v doc=%+v", siOK, siDoc)
	}
	if _, errSI := FormatWave2cIpArchivesJSONDoc("smithsonian_open_access_json", []byte(`{"error":{"code":"API_KEY_MISSING","message":"No api_key was supplied."}}`), nil, "https://api.si.edu/openaccess/api/v1.0/search?q=apollo"); errSI {
		t.Fatalf("expected Smithsonian API_KEY_MISSING to be rejected")
	}

	// #130 HathiTrust: valid + Rule 4 validation + empty {"records":{},"items":[]} rejection
	htPayload := `{"records":{"000578050":{"recordURL":"https://catalog.hathitrust.org/Record/000578050","titles":["Infinite series"],"isbns":["9780030110405","BAD-ISBN"],"issns":["0028-0836"],"oclcs":["424023"],"lccns":["62009520"],"publishDates":["1962"]}},"items":[{"orig":"University of Michigan","fromRecord":"000578050","htid":"mdp.39015025315527","itemURL":"https://babel.hathitrust.org/cgi/pt?id=mdp.39015025315527","rightsCode":"ic","lastUpdate":"20260305","usRightsString":"Limited (search-only)"}]}`
	htDoc, htOK := FormatWave2cIpArchivesJSONDoc("hathitrust_json", []byte(htPayload), nil, "https://catalog.hathitrust.org/api/volumes/brief/oclc/424023.json")
	if !htOK || htDoc == nil || !strings.Contains(htDoc.Markdown, "Infinite series") || !strings.Contains(htDoc.Markdown, "2026-03-05") {
		t.Fatalf("hathitrust_json failed: ok=%v doc=%+v", htOK, htDoc)
	}
	var gotISBNs []string
	switch v := htDoc.Records[0]["isbns"].(type) {
	case []string:
		gotISBNs = v
	case []any:
		for _, el := range v {
			if s, ok := el.(string); ok {
				gotISBNs = append(gotISBNs, s)
			}
		}
	}
	if len(gotISBNs) != 1 || gotISBNs[0] != "9780030110405" {
		t.Fatalf("expected invalid ISBN filtered out by Rule 4, got %v", htDoc.Records[0]["isbns"])
	}
	// Crucial empty response check!
	if _, emptyHT := FormatWave2cIpArchivesJSONDoc("hathitrust_json", []byte(`{"records":{},"items":[]}`), nil, "https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999999.json"); emptyHT {
		t.Fatalf("expected HathiTrust empty {\"records\":{},\"items\":[]} to be rejected")
	}
}

func TestWave2cIpArchivesManifestsParseAndRoutingGuards(t *testing.T) {
	groupCSlugs := []string{
		"uspto-patentsview",
		"uspto-tsdr",
		"uspto-ppubs",
		"copyright-office",
		"loc-gov",
		"chronicling-america",
		"national-archives",
		"dpla",
		"smithsonian-open-access",
		"hathitrust",
	}

	// Validate all manifests across manifests/ and adapters/ together for zero M2/H7 collisions!
	var allManifests []DeclarativeAdapterManifest
	byID := make(map[string]*DeclarativeAdapterManifest)
	for _, ent := range readAllManifestYAMLsForTest(t) {
		m, pErr := ParseDeclarativeYAMLManifest(ent.Raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", ent.Label, pErr)
		}
		allManifests = append(allManifests, *m)
		byID[m.ID] = m
	}
	if err := ValidateDeclarativeManifestSetClaims(allManifests); err != nil {
		t.Fatalf("ValidateDeclarativeManifests failed: %v", err)
	}

	for _, slug := range groupCSlugs {
		m, ok := byID[slug]
		if !ok || m == nil {
			t.Fatalf("missing manifest for Group C slug %q", slug)
		}
		// Rule 2: zero {...} in label:
		for _, r := range m.Routes {
			for _, b := range r.Extract.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s bullet label %q contains template braces", slug, b.Label)
				}
			}
		}
	}

	// Specific policy & URL assertions
	ppubs := byID["uspto-ppubs"]
	for _, ex := range ppubs.ExampleURLs {
		if strings.Contains(ex, "patft.uspto.gov") || strings.Contains(ex, "ppubsbasic.html") {
			t.Fatalf("uspto-ppubs exampleUrls must not use retired patft or scheme-downgrading ppubsbasic.html: %s", ex)
		}
	}

	loc := byID["loc-gov"]
	ca := byID["chronicling-america"]
	if !loc.StrictRobots || loc.MinIntervalMs < 5000 {
		t.Fatalf("loc-gov must enforce strict_robots=true and min_interval_ms>=5000, got strict=%v interval=%d", loc.StrictRobots, loc.MinIntervalMs)
	}
	if !ca.StrictRobots || ca.MinIntervalMs < 5000 || !ca.UniversalEngine {
		t.Fatalf("chronicling-america must enforce universalEngine=true, strict_robots=true, min_interval_ms>=5000")
	}

	// #125 vs #126 partition checks
	if locItemMatch, okLoc := wave2cIpTestResolveManifest(t, loc, "https://loc.gov/item/2014645520/"); !okLoc || locItemMatch.FetchURL != "https://www.loc.gov/item/2014645520/?fo=json" {
		t.Fatalf("loc-gov failed rewriting loc.gov/item to www.loc.gov/?fo=json: ok=%v match=%+v", okLoc, locItemMatch)
	}
	if locSearch, okSearch := wave2cIpTestResolveManifest(t, loc, "https://www.loc.gov/search/?q=lincoln"); okSearch || locSearch != nil {
		t.Fatalf("loc-gov must NOT match robots-disallowed /search/, got %+v", locSearch)
	}
	if locCA, okLocCA := wave2cIpTestResolveManifest(t, loc, "https://www.loc.gov/collections/chronicling-america/"); okLocCA || locCA != nil {
		t.Fatalf("loc-gov must reserve chronicling-america collection, got %+v", locLocCAPrint(locCA))
	}
	if caColMatch, okCACol := wave2cIpTestResolveManifest(t, ca, "https://www.loc.gov/collections/chronicling-america/"); !okCACol || caColMatch.FetchURL != "https://www.loc.gov/collections/chronicling-america/?fo=json" {
		t.Fatalf("chronicling-america failed matching www.loc.gov/collections/chronicling-america/: ok=%v match=%+v", okCACol, caColMatch)
	}
	if caLccnMatch, okCALccn := wave2cIpTestResolveManifest(t, ca, "https://chroniclingamerica.loc.gov/lccn/sn83030214.json"); !okCALccn || caLccnMatch.FetchURL != "https://www.loc.gov/item/sn83030214/?fo=json" {
		t.Fatalf("chronicling-america failed rewriting lccn directly to www.loc.gov/item/sn83030214/?fo=json: ok=%v match=%+v", okCALccn, caLccnMatch)
	}

	// #128 DPLA Crawl-delay >= 2000ms
	if byID["dpla"].MinIntervalMs < 2000 {
		t.Fatalf("dpla min_interval_ms=%d, want >= 2000", byID["dpla"].MinIntervalMs)
	}
	// #130 HathiTrust strict_robots false (CF challenge on /robots.txt)
	if byID["hathitrust"].StrictRobots {
		t.Fatalf("hathitrust strict_robots should be false due to CF challenge on /robots.txt")
	}
}

func locLocCAPrint(m *DeclarativeTwinMatch) string {
	if m == nil {
		return "<nil>"
	}
	return m.FetchURL
}

func TestWave2cIpArchivesAdversarialXSSAndLatency(t *testing.T) {
	hostile := `Hostile <script>alert(1)</script> [click](javascript:alert(1))`
	xssDpla := fmt.Sprintf(`{"count":1,"docs":[{"id":"x1","sourceResource":{"title":[%q],"creator":["Test"]}}]}`, hostile)
	doc, ok := FormatWave2cIpArchivesJSONDoc("dpla_json", []byte(xssDpla), nil, "https://api.dp.la/v2/items?q=test")
	if !ok || doc == nil {
		t.Fatalf("expected dpla_json to sanitize hostile input")
	}
	if strings.Contains(strings.ToLower(doc.Markdown), "<script>") || strings.Contains(strings.ToLower(doc.Markdown), "javascript:") {
		t.Fatalf("XSS payload survived in dpla_json output: %s", doc.Markdown)
	}

	unclosed50k := `<p>ok</p>` + strings.Repeat("<x", 50_000)
	unclosedComments30k := strings.Repeat("<!--", 30_000)
	spa12k := `<!doctype html><html><head><meta charset="utf-8"></head><body><app-root></app-root><script>` + strings.Repeat("/*chunk*/", 1400) + `</script></body></html>`
	for _, mode := range []string{
		"uspto_patentsview_html",
		"uspto_tsdr_html",
		"uspto_ppubs_html",
		"copyright_office_html",
		"loc_gov_html",
		"chronicling_america_html",
		"national_archives_html",
		"dpla_html",
		"smithsonian_open_access_html",
	} {
		if _, ok1 := RunWave2cIpArchivesHTMLMode(mode, unclosed50k, "https://example.gov/page"); ok1 {
			t.Fatalf("%s unexpectedly extracted unclosed-pseudo-tags-50k", mode)
		}
		if _, ok2 := RunWave2cIpArchivesHTMLMode(mode, unclosedComments30k, "https://example.gov/page"); ok2 {
			t.Fatalf("%s unexpectedly extracted unclosed-comments-30k", mode)
		}
		if _, ok3 := RunWave2cIpArchivesHTMLMode(mode, spa12k, "https://data.uspto.gov/support/transition-guide/patentsview"); ok3 {
			t.Fatalf("%s unexpectedly extracted 12KB <app-root> SPA shell", mode)
		}
	}
}

func TestWave2cIpArchivesFixturesContentStateAndNegativeGuards(t *testing.T) {
	slugs := []string{
		"uspto-patentsview",
		"uspto-tsdr",
		"uspto-ppubs",
		"copyright-office",
		"loc-gov",
		"chronicling-america",
		"national-archives",
		"dpla",
		"smithsonian-open-access",
		"hathitrust",
	}
	type fixtureNegative struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixtureFile struct {
		AdapterID              string            `json:"adapterId"`
		Mode                   string            `json:"mode"`
		InputURL               string            `json:"inputUrl"`
		ExpectedFetchURL       string            `json:"expectedFetchUrl"`
		MockPayload            string            `json:"mockPayload"`
		ExpectMarkdownIncludes []string          `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNegative `json:"negativeCases"`
	}

	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", slug, err)
		}
		var fx fixtureFile
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s.json: %v", slug, err)
		}
		if fx.AdapterID != slug {
			t.Fatalf("%s.json adapterId=%q, want %q", slug, fx.AdapterID, slug)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s.json has %d negativeCases, want >= 4", slug, len(fx.NegativeCases))
		}
		mRaw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read manifest %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(mRaw)
		if err != nil {
			t.Fatalf("parse manifest %s.yaml: %v", slug, err)
		}

		if fx.Mode == "twin" {
			match, ok := wave2cIpTestResolveManifest(t, m, fx.InputURL)
			if !ok || match == nil {
				t.Fatalf("%s: expected twin match for %s", slug, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && match.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: fetchURL=%q, want %q", slug, match.FetchURL, fx.ExpectedFetchURL)
			}
			var doc *DeclarativeFormattedDoc
			var docOK bool
			if match.route.DSLV2 != nil {
				doc, docOK = FormatTwinOnManifest(m, fx.InputURL, fx.MockPayload, fx.InputURL)
			} else {
				doc, docOK = FormatWave2cIpArchivesJSONDoc(match.ExtractMode(), []byte(fx.MockPayload), match.params, fx.InputURL)
			}
			if !docOK || doc == nil {
				t.Fatalf("%s: positive twin formatting failed", slug)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				if nc.FinalURL == "" {
					var negDoc *DeclarativeFormattedDoc
					var negOK bool
					if match.route.DSLV2 != nil {
						negDoc, negOK = FormatTwinOnManifest(m, fx.InputURL, nc.Payload, fx.InputURL)
					} else {
						negDoc, negOK = FormatWave2cIpArchivesJSONDoc(match.ExtractMode(), []byte(nc.Payload), match.params, fx.InputURL)
					}
					if negOK && negDoc != nil && strings.TrimSpace(negDoc.Markdown) != "" {
						t.Fatalf("%s:%s unexpectedly formatted negative twin payload", slug, nc.Name)
					}
				}
			}
		} else if fx.Mode == "html" {
			runHTML := func(payload, targetURL string) (string, bool) {
				if m.HTMLRoutes[0].EffectiveMode() == "dsl_v2" {
					res := dispatchLegacyHTMLModeToDSLV2(m.ID, payload, targetURL, nil, m.ID)
					if res == nil || strings.TrimSpace(res.Markdown) == "" {
						return "", false
					}
					enc, err := json.Marshal(res)
					if err != nil {
						return "", false
					}
					return string(enc), true
				}
				return RunWave2cIpArchivesHTMLMode(m.HTMLRoutes[0].EffectiveMode(), payload, targetURL)
			}
			hRaw, hOK := runHTML(fx.MockPayload, fx.InputURL)
			if !hOK {
				t.Fatalf("%s: positive HTML extraction failed", slug)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(hRaw, needle) {
					t.Fatalf("%s: HTML markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				u := fx.InputURL
				if nc.FinalURL != "" {
					u = nc.FinalURL
				}
				if negRaw, negOK := runHTML(nc.Payload, u); negOK && strings.TrimSpace(negRaw) != "" {
					t.Fatalf("%s:%s unexpectedly formatted negative HTML payload", slug, nc.Name)
				}
			}
		}

		for _, nc := range fx.NegativeCases {
			st := nc.Status
			if st == 0 {
				st = 200
			}
			if st >= 200 && st < 300 {
				cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
					Status:   st,
					URL:      fx.InputURL,
					FinalURL: nc.FinalURL,
					RawHTML:  nc.Payload,
					Markdown: "",
				})
				if cs.State == "active" {
					t.Fatalf("%s:%s (status=%d) unexpectedly classified as active by ClassifyContentStateFull", slug, nc.Name, st)
				}
			}
		}
	}
}
