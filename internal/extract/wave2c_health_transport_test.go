package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2cHTTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2cHTTestMatchHTMLRoute(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) bool {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	for _, hr := range m.HTMLRoutes {
		if _, ok := matchDeclarativeRoute(hr.Match, u, host, rawParts); ok {
			return true
		}
	}
	return false
}

func wave2cHTDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc JSON: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2cHTDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2cHealthTransportModePredicates(t *testing.T) {
	jsonModes := []string{
		"nppes_npi_json",
		"cms_data_json",
		"dailymed_list_json",
		"rxnorm_json",
		"medlineplus_connect_json",
		"cdc_healthdata_json",
		"fmcsa_safer_json",
		"bts_transtats_json",
		"transitland_json",
		"fueleconomy_json",
	}
	for _, m := range jsonModes {
		if !IsWave2cHealthTransportJSONMode(m) {
			t.Fatalf("IsWave2cHealthTransportJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2cHealthTransportJSONMode("unknown_json") {
		t.Fatalf("IsWave2cHealthTransportJSONMode(unknown_json) = true, want false")
	}

	textModes := []string{
		"dailymed_spl_xml",
		"medlineplus_xml",
		"fueleconomy_xml",
	}
	for _, m := range textModes {
		if !IsWave2cHealthTransportTextMode(m) {
			t.Fatalf("IsWave2cHealthTransportTextMode(%q) = false, want true", m)
		}
	}
	if IsWave2cHealthTransportTextMode("unknown_xml") {
		t.Fatalf("IsWave2cHealthTransportTextMode(unknown_xml) = true, want false")
	}

	htmlModes := []string{
		"nppes_npi_html",
		"cms_data_html",
		"dailymed_html",
		"medlineplus_html",
		"cdc_wonder_html",
		"hrsa_samhsa_html",
		"fmcsa_safer_html",
		"bts_transtats_html",
		"transitland_html",
		"auto_dealer_html",
	}
	for _, m := range htmlModes {
		if !IsWave2cHealthTransportHTMLMode(m) {
			t.Fatalf("IsWave2cHealthTransportHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2cHealthTransportHTMLMode("unknown_html") {
		t.Fatalf("IsWave2cHealthTransportHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2cHealthTransportHealthAdapters(t *testing.T) {
	// #95 nppes-npi: positive, invalid NPI rejected, SPA shell rejected
	npiPayload := `{"result_count":1,"results":[{"number":"1003000126","enumeration_type":"NPI-1","basic":{"first_name":"ARDALAN","last_name":"ENKESHAFI","credential":"M.D.","status":"A","enumeration_date":"2007-08-31","last_updated":"2026-11-17"},"addresses":[{"address_purpose":"LOCATION","address_1":"900 23RD ST NW","city":"WASHINGTON","state":"DC","postal_code":"20037"}],"taxonomies":[{"code":"208M00000X","desc":"Hospitalist","primary":true,"state":"DC","license":"MD600003480"}]}]}`
	npiRaw, npiOK := FormatWave2cHealthTransportJSONMode("nppes_npi_json", []byte(npiPayload), nil, "https://npiregistry.cms.hhs.gov/api/?version=2.1&number=1003000126")
	if !npiOK {
		t.Fatalf("nppes_npi_json failed")
	}
	npiDoc := wave2cHTDecodeFormattedDoc(t, npiRaw)
	if !strings.Contains(npiDoc.Title, "1003000126") || !strings.Contains(npiDoc.Markdown, "Hospitalist") {
		t.Fatalf("unexpected nppes output: %+v", npiDoc)
	}
	if _, badNPI := FormatWave2cHealthTransportJSONDoc("nppes_npi_json", []byte(`{"result_count":1,"results":[{"number":"BAD123"}]}`), nil, "https://npiregistry.cms.hhs.gov/api/?version=2.1"); badNPI {
		t.Fatalf("expected invalid NPI to be rejected")
	}
	if _, spaNPI := RunWave2cHealthTransportHTMLMode("nppes_npi_html", `<!doctype html><html><head><title>NPI Registry</title></head><body><app-root></app-root></body></html>`, "https://npiregistry.cms.hhs.gov/provider-view/1003000126"); spaNPI {
		t.Fatalf("expected NPPES Angular SPA shell to be rejected")
	}

	// #96 cms-data: DKAN metastore + datastore + PQDC shell rejected
	cmsMeta := `{"identifier":"mj5m-pzi6","title":"National Downloadable File","description":"CMS Physician Compare dataset.","modified":"2026-11-01","publisher":{"name":"CMS"},"distribution":[{"format":"csv","downloadURL":"https://data.cms.gov/provider-data/sites/default/files/resources/file.csv"}]}`
	cmsDoc, cmsOK := FormatWave2cHealthTransportJSONDoc("cms_data_json", []byte(cmsMeta), nil, "https://data.cms.gov/provider-data/api/1/metastore/schemas/dataset/items/mj5m-pzi6")
	if !cmsOK || !strings.Contains(cmsDoc.Markdown, "National Downloadable File") {
		t.Fatalf("cms_data_json metastore failed: ok=%v doc=%+v", cmsOK, cmsDoc)
	}
	if _, pqdcErr := RunWave2cHealthTransportHTMLMode("cms_data_html", `<!doctype html><html><head><title>PQDC</title></head><body><div id="root"></div></body></html>`, "https://data.cms.gov/provider-data/dataset/mj5m-pzi6"); pqdcErr {
		t.Fatalf("expected CMS PQDC SPA shell to be rejected")
	}

	// #97 dailymed: list JSON + SPL XML + HTML fallback
	dmList := `{"data":[{"spl_version":1,"published_date":"Nov 27, 2026","title":"LIPITOR (ATORVASTATIN CALCIUM) TABLET","setid":"0f3234b2-806e-4fab-99f5-b7d15177565b"}],"metadata":{"total_elements":159018}}`
	dmDoc, dmOK := FormatWave2cHealthTransportJSONDoc("dailymed_list_json", []byte(dmList), nil, "https://dailymed.nlm.nih.gov/dailymed/services/v2/spls.json?pagesize=2")
	if !dmOK || !strings.Contains(dmDoc.Markdown, "2026-11-27") || !strings.Contains(dmDoc.Markdown, "LIPITOR") {
		t.Fatalf("dailymed_list_json failed: ok=%v doc=%+v", dmOK, dmDoc)
	}
	splXML := `<?xml version="1.0" encoding="UTF-8"?><document xmlns="urn:hl7-org:v3"><setId root="0f3234b2-806e-4fab-99f5-b7d15177565b"/><versionNumber value="3"/><effectiveTime value="20261125"/><title>ATORVASTATIN CALCIUM TABLET</title><author><assignedEntity><representedOrganization><name>Pfizer Laboratories</name></representedOrganization></assignedEntity></author><component><structuredBody><component><section><title>INDICATIONS AND USAGE</title><text>Indicated as an adjunct to diet.</text></section></structuredBody></component></document>`
	splDoc, splOK := FormatWave2cHealthTransportTextDoc("dailymed_spl_xml", splXML, nil, "https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/0f3234b2-806e-4fab-99f5-b7d15177565b.xml")
	if !splOK || !strings.Contains(splDoc.Markdown, "Pfizer Laboratories") || splDoc.PublishedTime != "2026-11-25" {
		t.Fatalf("dailymed_spl_xml failed: ok=%v doc=%+v", splOK, splDoc)
	}
	if _, htmlInXML := FormatWave2cHealthTransportTextDoc("dailymed_spl_xml", `<html><title>404 Not Found</title></html>`, nil, "https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/bad.xml"); htmlInXML {
		t.Fatalf("expected HTML error body to be rejected by dailymed_spl_xml")
	}

	// #98 rxnorm-rxnav
	rxProp := `{"properties":{"rxcui":"153165","name":"Lipitor","tty":"BN","language":"ENG","suppress":"N"}}`
	rxDoc, rxOK := FormatWave2cHealthTransportJSONDoc("rxnorm_json", []byte(rxProp), nil, "https://rxnav.nlm.nih.gov/REST/rxcui/153165/properties.json")
	if !rxOK || !strings.Contains(rxDoc.Markdown, "153165") || !strings.Contains(rxDoc.Markdown, "Lipitor") {
		t.Fatalf("rxnorm_json failed: ok=%v doc=%+v", rxOK, rxDoc)
	}
	if _, emptyRx := FormatWave2cHealthTransportJSONDoc("rxnorm_json", []byte(`{"idGroup":{}}`), nil, "https://rxnav.nlm.nih.gov/REST/rxcui.json?name=zzzzzz"); emptyRx {
		t.Fatalf("expected empty rxnorm idGroup to be rejected")
	}

	// #99 medlineplus XML + Connect JSON + HTML
	mlpXML := `<?xml version="1.0" encoding="UTF-8"?><nlmSearchResult><term>diabetes</term><count>295</count><list><document rank="0" url="https://medlineplus.gov/diabetes.html"><content name="title">&lt;span class="qt0"&gt;Diabetes&lt;/span&gt;</content><content name="organizationName">National Library of Medicine</content><content name="FullSummary">&lt;p&gt;Diabetes is a disease in which blood glucose levels are too high.&lt;/p&gt;</content></document></list></nlmSearchResult>`
	mlpDoc, mlpOK := FormatWave2cHealthTransportTextDoc("medlineplus_xml", mlpXML, nil, "https://wsearch.nlm.nih.gov/ws/query?db=healthTopics&term=diabetes&retmax=2")
	if !mlpOK || !strings.Contains(mlpDoc.Markdown, "Diabetes") || strings.Contains(mlpDoc.Markdown, "<span") {
		t.Fatalf("medlineplus_xml failed: ok=%v doc=%+v", mlpOK, mlpDoc)
	}
	if _, sorryMLP := RunWave2cHealthTransportHTMLMode("medlineplus_html", `<html><head><title>Page Not Found</title></head><body><h1>Sorry</h1></body></html>`, "https://medlineplus.gov/sorrypages/generic.html"); sorryMLP {
		t.Fatalf("expected medlineplus sorrypage to be rejected")
	}

	// #100 cdc-wonder-healthdata + #101 hrsa-samhsa-locator
	cdcView := `{"id":"9bhg-hcku","name":"Provisional COVID-19 Deaths by Sex and Age","attribution":"National Center for Health Statistics","category":"NCHS","rowsUpdatedAt":1700000000,"columns":[{"fieldName":"state","name":"State","dataTypeName":"text"},{"fieldName":":@computed_region","name":"Region","dataTypeName":"number"}]}`
	cdcDoc, cdcOK := FormatWave2cHealthTransportJSONDoc("cdc_healthdata_json", []byte(cdcView), nil, "https://data.cdc.gov/api/views/9bhg-hcku.json")
	if !cdcOK || !strings.Contains(cdcDoc.Markdown, "Provisional COVID-19 Deaths") || strings.Contains(cdcDoc.Markdown, ":@computed_region") {
		t.Fatalf("cdc_healthdata_json failed: ok=%v doc=%+v", cdcOK, cdcDoc)
	}
	if _, wonderErr := RunWave2cHealthTransportHTMLMode("cdc_wonder_html", `<html><head><title>CDC WONDER</title></head><body><h1>Results</h1><p>Error</p></body></html>`, "https://wonder.cdc.gov/controller/datarequest"); wonderErr {
		t.Fatalf("expected /controller/datarequest to be rejected by cdc_wonder_html")
	}

	samhsaPayload := `{"page":1,"totalPages":2,"recordCount":3,"rows":[{"name1":"Conifer Park Inc","name2":"Med Sup Withdrawal Inpatient","street1":"79 Glenridge Rd","city":"Schenectady","state":"NY","zip":"12302","phone":"518-399-6446","website":"https://www.coniferpark.com","miles":1.2,"typeFacility":"SA"}]}`
	samhsaMatch, samhsaMatched := ResolveDeclarativeTwin("https://findtreatment.gov/locator/exportsAsJson/v2?sAddr=10001&sType=SA")
	if !samhsaMatched || samhsaMatch == nil {
		t.Fatalf("expected hrsa-samhsa-locator twin match")
	}
	samhsaDoc, samhsaOK := samhsaMatch.Format(samhsaPayload)
	if !samhsaOK || !strings.Contains(samhsaDoc.Markdown, "Conifer Park Inc") {
		t.Fatalf("hrsa-samhsa-locator DSL v2 failed: ok=%v doc=%+v", samhsaOK, samhsaDoc)
	}
}

func TestWave2cHealthTransportTransportAdapters(t *testing.T) {
	// #115 fmcsa-safer JSON + Webkey error rejection + HTML fallback
	fmcsaOKPayload := `{"content":{"carrier":{"dotNumber":44110,"legalName":"GREYHOUND LINES INC","allowedToOperate":"Y","statusCode":"A","phyStreet":"350 N ST PAUL ST","phyCity":"DALLAS","phyState":"TX","phyZipcode":"75201","totalPowerUnits":1400,"totalDrivers":2100,"safetyRating":"Satisfactory"}}}`
	fDoc, fOK := FormatWave2cHealthTransportJSONDoc("fmcsa_safer_json", []byte(fmcsaOKPayload), nil, "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110")
	if !fOK || !strings.Contains(fDoc.Title, "GREYHOUND LINES INC") || !strings.Contains(fDoc.Markdown, "44110") {
		t.Fatalf("fmcsa_safer_json failed: ok=%v doc=%+v", fOK, fDoc)
	}
	for _, errMsg := range []string{`{"content":"Must provide Webkey"}`, `{"content":"Webkey not found"}`} {
		if _, errOK := FormatWave2cHealthTransportJSONDoc("fmcsa_safer_json", []byte(errMsg), nil, "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110"); errOK {
			t.Fatalf("expected FMCSA webkey error %s to be rejected", errMsg)
		}
	}
	saferHTML := `<html><head><title>SAFER Web - Company Snapshot GREYHOUND LINES INC</title></head><body><table><tr><th>Entity Type:</th><td>CARRIER</td></tr><tr><th>USDOT Number:</th><td>44110</td></tr><tr><th>Legal Name:</th><td>GREYHOUND LINES INC</td></tr><tr><th>Power Units:</th><td>1400</td></tr></table></body></html>`
	shRaw, shOK := RunWave2cHealthTransportHTMLMode("fmcsa_safer_html", saferHTML, "https://safer.fmcsa.dot.gov/query.asp?query_param=USDOT&query_string=44110")
	if !shOK {
		t.Fatalf("fmcsa_safer_html failed")
	}
	shRes := wave2cHTDecodeHTMLResult(t, shRaw)
	if shRes.ExtractorID != "fmcsa-safer" || !strings.Contains(shRes.Markdown, "GREYHOUND LINES INC") {
		t.Fatalf("unexpected fmcsa_safer_html output: %+v", shRes)
	}

	// #116 faa-registry HTML + Akamai 403 rejection (migrated to dsl_v2)
	faaRawM, errFAAM := os.ReadFile(resolveManifestPath("faa-registry"))
	if errFAAM != nil {
		t.Fatalf("read faa-registry manifest: %v", errFAAM)
	}
	faaManifest, errFAAP := ParseDeclarativeYAMLManifest(faaRawM)
	if errFAAP != nil {
		t.Fatalf("parse faa-registry manifest: %v", errFAAP)
	}
	faaHTML := `<!doctype html><html><head><title>FAA Registry - Aircraft - N-Number Inquiry</title></head><body><h1>FAA REGISTRY</h1><table><caption class="devkit-table-title">Aircraft Description</caption><tr><td data-label="Serial Number">208B0101</td><td data-label="Manufacturer Name">CESSNA</td><td data-label="Model">208B</td><td data-label="Mfr Year">1989</td><td data-label="Status">Valid</td><td data-label="Mode S Code (Base 16 / Hex)">A0041C</td></tr></table></body></html>`
	faaRes, faaOK := ExtractHTMLOnManifest(faaManifest, faaHTML, "https://registry.faa.gov/aircraftinquiry/Search/NNumberResult?NNumberTxt=N101", "", nil)
	if !faaOK || faaRes == nil {
		t.Fatalf("faa-registry dsl_v2 failed")
	}
	if !strings.Contains(faaRes.Title, "N101") || !strings.Contains(faaRes.Markdown, "CESSNA") || !strings.Contains(faaRes.Markdown, "208B0101") {
		t.Fatalf("unexpected faa-registry dsl_v2 output: %+v", faaRes)
	}
	if _, akamaiErr := ExtractHTMLOnManifest(faaManifest, `<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>You don't have permission to access on this server. Reference #18.abc</p></body></html>`, "https://registry.faa.gov/aircraftinquiry/Search/NNumberResult?NNumberTxt=N101", "", nil); akamaiErr {
		t.Fatalf("expected Akamai 403 Access Denied page to be rejected")
	}

	// #117 bts-transtats JSON + TranStats error page rejection
	btsView := `{"id":"crem-w557","name":"Monthly Transportation Statistics","attribution":"Bureau of Transportation Statistics","columns":[{"fieldName":"date","name":"Date","dataTypeName":"calendar_date"}]}`
	btsDoc, btsOK := FormatWave2cHealthTransportJSONDoc("bts_transtats_json", []byte(btsView), nil, "https://data.bts.gov/api/views/crem-w557.json")
	if !btsOK || !strings.Contains(btsDoc.Markdown, "Monthly Transportation Statistics") {
		t.Fatalf("bts_transtats_json failed: ok=%v doc=%+v", btsOK, btsDoc)
	}
	if _, tsErr := RunWave2cHealthTransportHTMLMode("bts_transtats_html", `<html><head><title>BTS</title><meta name="description" content="TranStats error page"></head><body><h1>An error has occurred</h1></body></html>`, "https://www.transtats.bts.gov/Tables.asp"); tsErr {
		t.Fatalf("expected TranStats error page meta description to be rejected")
	}
	if _, hpErr := RunWave2cHealthTransportHTMLMode("bts_transtats_html", `<html><head><title>TranStats</title></head><body><h1>Home</h1><p>Redirected</p></body></html>`, "https://www.transtats.bts.gov/Homepage.asp"); hpErr {
		t.Fatalf("expected /Homepage.asp redirect to be rejected")
	}

	// #118 transitland-gtfs JSON + {"error":...} rejection + Feed not found HTML rejection
	tlJSON := `{"feeds":[{"onestop_id":"f-9q9-bart","name":"Bay Area Rapid Transit (BART)","spec":"gtfs","urls":{"static_current":"https://www.bart.gov/dev/schedules/google_transit.zip"}}]}`
	tlDoc, tlOK := FormatWave2cHealthTransportJSONDoc("transitland_json", []byte(tlJSON), nil, "https://transit.land/api/v2/rest/feeds/f-9q9-bart")
	if !tlOK || !strings.Contains(tlDoc.Markdown, "f-9q9-bart") {
		t.Fatalf("transitland_json failed: ok=%v doc=%+v", tlOK, tlDoc)
	}
	if _, tlErr := FormatWave2cHealthTransportJSONDoc("transitland_json", []byte(`{"error":"Unauthorized"}`), nil, "https://transit.land/api/v2/rest/feeds?limit=1"); tlErr {
		t.Fatalf("expected Transitland error JSON to be rejected")
	}
	if _, tlNotFound := RunWave2cHealthTransportHTMLMode("transitland_html", `<html><head><title>Transitland</title></head><body><h1>Feed not found</h1></body></html>`, "https://www.transit.land/data/feeds/f-missing"); tlNotFound {
		t.Fatalf("expected Transitland Feed not found HTML to be rejected")
	}

	// #119 epa-fueleconomy JSON + XML + MPG cap check
	feJSON := `{"id":"41276","make":"Nissan","model":"Leaf (62 kW-hr battery pack)","year":"2019","city08":"118","highway08":"97","comb08":"108","fuelType":"Electricity","drive":"Front-Wheel Drive","range":"226","co2":"0"}`
	feDoc, feOK := FormatWave2cHealthTransportJSONDoc("fueleconomy_json", []byte(feJSON), nil, "https://www.fueleconomy.gov/ws/rest/vehicle/41276")
	if !feOK || !strings.Contains(feDoc.Title, "2019 Nissan Leaf") || !strings.Contains(feDoc.Markdown, "226 mi") {
		t.Fatalf("fueleconomy_json failed: ok=%v doc=%+v", feOK, feDoc)
	}
	feXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><vehicle><id>41276</id><make>Nissan</make><model>Leaf</model><year>2019</year><comb08>108</comb08><range>226</range></vehicle>`
	if fexDoc, fexOK := FormatWave2cHealthTransportTextDoc("fueleconomy_xml", feXML, nil, "https://www.fueleconomy.gov/ws/rest/vehicle/41276"); !fexOK || !strings.Contains(fexDoc.Title, "Nissan Leaf") {
		t.Fatalf("fueleconomy_xml failed: ok=%v doc=%+v", fexOK, fexDoc)
	}

	// #120 auto-dealer-inventory SRP CollectionPage + VIN validation + cap <= 25
	var items []string
	for i := 0; i < 30; i++ {
		vin := fmt.Sprintf("1HGCV1F30MA%06d", 100000+i)
		if i == 1 {
			vin = "INVALID_VIN_WITH_I_O_Q" // must be omitted by Rule 4
		}
		items = append(items, fmt.Sprintf(`{"@type":["Product","Car"],"name":"2025 Honda CR-V Hybrid #%d","vehicleIdentificationNumber":%q,"sku":"STK%03d","vehicleModelDate":"2025","brand":{"name":"Honda"},"model":"CR-V Hybrid","color":"Platinum White","offers":{"price":%d,"priceCurrency":"USD"}}`, i, vin, i, 35000+i*100))
	}
	srpHTML := fmt.Sprintf(`<!doctype html><html><head><title>Used Vehicles | Example Honda</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"CollectionPage","about":{"@type":"AutoDealer","name":"Example Honda","offers":{"itemOffered":[%s]}}}</script></head><body><h1>Used Inventory</h1></body></html>`, strings.Join(items, ","))
	adRaw, adOK := RunWave2cHealthTransportHTMLMode("auto_dealer_html", srpHTML, "https://www.johneaglehonda.com/used-inventory/index.htm")
	if !adOK {
		t.Fatalf("auto_dealer_html failed")
	}
	adRes := wave2cHTDecodeHTMLResult(t, adRaw)
	if len(adRes.Records) != 25 {
		t.Fatalf("auto_dealer_html records cap = %d, want 25", len(adRes.Records))
	}
	if _, hasInvalidVIN := adRes.Records[1]["vin"]; hasInvalidVIN {
		t.Fatalf("invalid VIN must be omitted by Rule 4 validation")
	}
	if adRes.Records[0]["vin"] != "1HGCV1F30MA100000" {
		t.Fatalf("expected valid 17-char VIN on record 0, got %v", adRes.Records[0]["vin"])
	}
	// Non-dealer page on /used/ without vehicle data must return false
	if _, nonDealer := RunWave2cHealthTransportHTMLMode("auto_dealer_html", `<html><head><title>Used Books</title></head><body><h1>Used Books</h1><p>No vehicles here.</p></body></html>`, "https://example.com/used/books"); nonDealer {
		t.Fatalf("non-dealer page without vehicle JSON-LD/cards must not match auto_dealer_html")
	}
}

func TestWave2cHealthTransportManifestsAndCollisionGuards(t *testing.T) {
	groupASlugs := []string{
		"nppes-npi",
		"cms-data",
		"dailymed",
		"rxnorm-rxnav",
		"medlineplus",
		"cdc-wonder-healthdata",
		"hrsa-samhsa-locator",
		"fmcsa-safer",
		"faa-registry",
		"bts-transtats",
		"transitland-gtfs",
		"epa-fueleconomy",
		"auto-dealer-inventory",
	}

	parsedByID := make(map[string]*DeclarativeAdapterManifest)
	var allManifests []DeclarativeAdapterManifest

	for _, ent := range readAllManifestYAMLsForTest(t) {
		m, pErr := ParseDeclarativeYAMLManifest(ent.Raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", ent.Label, pErr)
		}
		allManifests = append(allManifests, *m)
		parsedByID[m.ID] = m
	}

	// Verify zero duplicate domain / cross-domain collisions across ALL manifests including socrata.yaml
	if errV := ValidateDeclarativeManifests(allManifests); errV != nil {
		t.Fatalf("ValidateDeclarativeManifests failed: %v", errV)
	}

	for _, slug := range groupASlugs {
		m, ok := parsedByID[slug]
		if !ok {
			t.Fatalf("missing manifest %q", slug)
		}
		if len(m.ExampleURLs) == 0 {
			t.Fatalf("%s missing exampleUrls", slug)
		}
	}

	// #97 dailymed: .json SPL single-doc MUST NOT match (415!); .xml MUST match
	dm := parsedByID["dailymed"]
	if badDM, ok := wave2cHTTestResolveManifest(t, dm, "https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/0f3234b2-806e-4fab-99f5-b7d15177565b.json"); ok || badDM != nil {
		t.Fatalf("dailymed must NOT match /spls/<setid>.json (returns 415!), got %+v", badDM)
	}
	if goodDM, ok := wave2cHTTestResolveManifest(t, dm, "https://dailymed.nlm.nih.gov/dailymed/drugInfo.cfm?setid=0f3234b2-806e-4fab-99f5-b7d15177565b"); !ok || !strings.HasSuffix(goodDM.FetchURL, ".xml") || goodDM.Accept != "text/html" {
		t.Fatalf("dailymed drugInfo.cfm must upgrade to .xml twin with text/html Accept (avoiding 406), got ok=%v twin=%+v", ok, goodDM)
	}

	// #100 cdc-wonder-healthdata & socrata coexistence
	cdc := parsedByID["cdc-wonder-healthdata"]
	soc := parsedByID["socrata"]
	if soc == nil {
		t.Fatalf("missing socrata manifest")
	}
	if mCDC, ok := wave2cHTTestResolveManifest(t, cdc, "https://data.cdc.gov/api/views/9bhg-hcku.json"); !ok || mCDC.ID != "cdc-wonder-healthdata" {
		t.Fatalf("cdc-wonder-healthdata failed to match data.cdc.gov/api/views: ok=%v", ok)
	}
	if badSoc, ok := wave2cHTTestResolveManifest(t, soc, "https://data.cdc.gov/api/views/9bhg-hcku.json"); ok || badSoc != nil {
		t.Fatalf("socrata must NOT intercept data.cdc.gov/api/views/9bhg-hcku.json")
	}
	if goodSoc, ok := wave2cHTTestResolveManifest(t, soc, "https://data.cdc.gov/d/9bhg-hcku"); !ok || goodSoc.ID != "socrata" {
		t.Fatalf("socrata must still handle data.cdc.gov/d/9bhg-hcku")
	}

	// #116 faa-registry: .asp disallowed; Search MVC route allowed
	faa := parsedByID["faa-registry"]
	if wave2cHTTestMatchHTMLRoute(t, faa, "https://registry.faa.gov/aircraftinquiry/NNum_results.asp?NNumbertxt=N101") {
		t.Fatalf("faa-registry must NOT match disallowed .asp route")
	}
	if !wave2cHTTestMatchHTMLRoute(t, faa, "https://registry.faa.gov/aircraftinquiry/Search/NNumberResult?NNumberTxt=N101") {
		t.Fatalf("faa-registry must match /aircraftinquiry/Search/NNumberResult")
	}

	// #118 transitland-gtfs: www.transit.land/data/feeds/{id} upgrades to apex transit.land/api/v2/rest/feeds/{id}
	tl := parsedByID["transitland-gtfs"]
	if mTL, ok := wave2cHTTestResolveManifest(t, tl, "https://www.transit.land/data/feeds/f-9q9-bart"); !ok || mTL.FetchURL != "https://transit.land/api/v2/rest/feeds/f-9q9-bart" {
		t.Fatalf("transitland web feed must upgrade to apex API URL, got ok=%v twin=%+v", ok, mTL)
	}
}

func TestWave2cHealthTransportAdversarialXSSAndLatency(t *testing.T) {
	hostile := `Hostile <script>alert(1)</script> [click](javascript:alert(1))`
	xssNPI := fmt.Sprintf(`{"result_count":1,"results":[{"number":"1003000126","basic":{"organization_name":%q}}]}`, hostile)
	rawDoc, ok := FormatWave2cHealthTransportJSONMode("nppes_npi_json", []byte(xssNPI), nil, "https://npiregistry.cms.hhs.gov/api/?version=2.1&number=1003000126")
	if !ok {
		t.Fatalf("expected nppes_npi_json to format sanitized hostile string")
	}
	if strings.Contains(strings.ToLower(rawDoc), "javascript:") || strings.Contains(strings.ToLower(rawDoc), "<script>") {
		t.Fatalf("XSS payload survived in nppes_npi_json output: %s", rawDoc)
	}

	unclosed50k := `<p>ok</p>` + strings.Repeat("<x", 50_000)
	unclosedComments30k := strings.Repeat("<!--", 30_000)
	for _, mode := range []string{
		"nppes_npi_html",
		"cms_data_html",
		"dailymed_html",
		"medlineplus_html",
		"cdc_wonder_html",
		"hrsa_samhsa_html",
		"fmcsa_safer_html",
		"bts_transtats_html",
		"transitland_html",
		"auto_dealer_html",
	} {
		if _, ok1 := RunWave2cHealthTransportHTMLMode(mode, unclosed50k, "https://example.gov/page"); ok1 {
			t.Fatalf("%s unexpectedly extracted unclosed-pseudo-tags-50k", mode)
		}
		if _, ok2 := RunWave2cHealthTransportHTMLMode(mode, unclosedComments30k, "https://example.gov/page"); ok2 {
			t.Fatalf("%s unexpectedly extracted unclosed-comments-30k", mode)
		}
	}
	faaRawM, errFAAM := os.ReadFile(resolveManifestPath("faa-registry"))
	if errFAAM != nil {
		t.Fatalf("read faa-registry manifest: %v", errFAAM)
	}
	faaM, errFAAP := ParseDeclarativeYAMLManifest(faaRawM)
	if errFAAP != nil {
		t.Fatalf("parse faa-registry manifest: %v", errFAAP)
	}
	if _, ok1 := ExtractHTMLOnManifest(faaM, unclosed50k, "https://registry.faa.gov/aircraftinquiry/Search/NNumberResult?NNumberTxt=N101", "", nil); ok1 {
		t.Fatalf("faa-registry dsl_v2 unexpectedly extracted unclosed-pseudo-tags-50k")
	}
	if _, ok2 := ExtractHTMLOnManifest(faaM, unclosedComments30k, "https://registry.faa.gov/aircraftinquiry/Search/NNumberResult?NNumberTxt=N101", "", nil); ok2 {
		t.Fatalf("faa-registry dsl_v2 unexpectedly extracted unclosed-comments-30k")
	}
}
