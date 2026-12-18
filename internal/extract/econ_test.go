package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2cEconTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2cEconDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc JSON: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2cEconDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func wave2cEconLoadManifest(t *testing.T, slug string) *DeclarativeAdapterManifest {
	t.Helper()
	raw, err := os.ReadFile(resolveManifestPath(slug))
	if err != nil {
		t.Fatalf("read %s manifest: %v", slug, err)
	}
	m, err := ParseDeclarativeYAMLManifest(raw)
	if err != nil {
		t.Fatalf("parse %s manifest: %v", slug, err)
	}
	return m
}

func TestWave2cEconDispatchModePredicates(t *testing.T) {
	jsonModes := []string{
		"bls_json",
		"census_json",
		"eia_json",
		"usda_fdc_json",
		"usda_nass_json",
	}
	for _, m := range jsonModes {
		if !IsWave2cEconJSONMode(m) {
			t.Fatalf("IsWave2cEconJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2cEconJSONMode("unknown_json") {
		t.Fatalf("IsWave2cEconJSONMode(unknown_json) = true, want false")
	}

	htmlModes := []string{
		"fred_html",
		"bls_html",
		"bea_html",
		"census_html",
		"eia_html",
		"usda_fdc_html",
		"college_scorecard_html",
		"nces_ipeds_html",
	}
	for _, m := range htmlModes {
		if !IsWave2cEconHTMLMode(m) {
			t.Fatalf("IsWave2cEconHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2cEconHTMLMode("unknown_html") {
		t.Fatalf("IsWave2cEconHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2cEconFredJSONAndHTML(t *testing.T) {
	fredManifest := wave2cEconLoadManifest(t, "fred")

	// 1. Observations array capped at <= 25 with cursor
	var obs []string
	for i := 1; i <= 30; i++ {
		obs = append(obs, fmt.Sprintf(`{"realtime_start":"2026-10-01","realtime_end":"2026-10-01","date":"2024-%02d-01","value":"%d.5"}`, (i%12)+1, 28000+i))
	}
	obsPayload := `{"realtime_start":"2026-10-01","observation_start":"2020-01-01","observation_end":"2026-07-01","units":"lin","count":30,"observations":[` + strings.Join(obs, ",") + `]}`
	obsURL := "https://api.stlouisfed.org/fred/series/observations?series_id=GDP&file_type=json"
	doc, ok := FormatTwinOnManifest(fredManifest, obsURL, obsPayload, obsURL)
	if !ok || doc == nil {
		t.Fatalf("fred dsl:2 observations failed")
	}
	if len(doc.Records) != 25 || doc.Total == nil || *doc.Total != 30 || doc.Truncated == nil || !*doc.Truncated || doc.NextCursor != "25" {
		t.Fatalf("unexpected fred pagination: len=%d total=%v trunc=%v cursor=%q", len(doc.Records), doc.Total, doc.Truncated, doc.NextCursor)
	}
	if !strings.Contains(doc.Markdown, "GDP") || !strings.Contains(doc.Markdown, "28001.5") {
		t.Fatalf("unexpected fred markdown: %s", doc.Markdown)
	}

	// 2. Reject error JSON
	errURL := "https://api.stlouisfed.org/fred/series?series_id=GDP&file_type=json"
	if _, errOK := FormatTwinOnManifest(fredManifest, errURL, `{"error_code":400,"error_message":"Bad Request. Variable api_key is not set."}`, errURL); errOK {
		t.Fatalf("expected FRED error JSON to be rejected")
	}

	// 3. HTML fallback + 404 Error - St. Louis Fed negative
	fredHTML := `<!doctype html><html><head><title>Gross Domestic Product (GDP) | FRED</title><meta name="description" content="Quarterly nominal GDP from BEA."></head><body><main><h1>Gross Domestic Product (GDP)</h1><dl><dt>Units</dt><dd>Billions of Dollars</dd><dt>Frequency</dt><dd>Quarterly</dd></dl></main></body></html>`
	hRaw, hOK := RunWave2cEconHTMLMode("fred_html", fredHTML, "https://fred.stlouisfed.org/series/GDP")
	if !hOK {
		t.Fatalf("fred_html failed")
	}
	hRes := wave2cEconDecodeHTMLResult(t, hRaw)
	if hRes.ExtractorID != "fred" || !strings.Contains(hRes.Markdown, "Billions of Dollars") {
		t.Fatalf("unexpected fred_html output: %+v", hRes)
	}

	if _, badOK := RunWave2cEconHTMLMode("fred_html", `<html><head><title>Error - St. Louis Fed</title></head><body><h1>404 Not Found</h1></body></html>`, "https://fred.stlouisfed.org/series/NONEXISTENT999999"); badOK {
		t.Fatalf("expected FRED 404 page to be rejected")
	}
}

func TestWave2cEconBlsJSONAndHTML(t *testing.T) {
	blsPayload := `{"status":"REQUEST_SUCCEEDED","responseTime":12,"message":[],"Results":{"series":[{"seriesID":"CUUR0000SA0","catalog":{"series_title":"All items in U.S. city average, all urban consumers","survey_name":"Consumer Price Index"},"data":[{"year":"2026","period":"M10","periodName":"October","latest":"true","value":"337.511","footnotes":[{}]}]}]}}`
	rawDoc, ok := FormatWave2cEconJSONMode("bls_json", []byte(blsPayload), nil, "https://api.bls.gov/publicAPI/v1/timeseries/data/CUUR0000SA0")
	if !ok {
		t.Fatalf("bls_json failed")
	}
	doc := wave2cEconDecodeFormattedDoc(t, rawDoc)
	if !strings.Contains(doc.Markdown, "CUUR0000SA0") || !strings.Contains(doc.Markdown, "337.511") {
		t.Fatalf("unexpected bls markdown: %s", doc.Markdown)
	}

	// Reject REQUEST_NOT_SUCCEEDED
	if _, errOK := FormatWave2cEconJSONMode("bls_json", []byte(`{"status":"REQUEST_NOT_SUCCEEDED","message":["Invalid series"]}`), nil, "https://api.bls.gov/publicAPI/v2/timeseries/data/BAD"); errOK {
		t.Fatalf("expected REQUEST_NOT_SUCCEEDED to be rejected")
	}

	// Reject 403 WAF HTML
	wafHTML := `<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>You don't have permission to access on this server.</p></body></html>`
	if _, badOK := RunWave2cEconHTMLMode("bls_html", wafHTML, "https://www.bls.gov/cpi/"); badOK {
		t.Fatalf("expected BLS 403 Access Denied HTML to be rejected")
	}

	// Rule 5: Never emit generic "Home" as title or records[0].title on https://www.bls.gov/ooh/
	oohHTML := `<!doctype html><html><head>` +
		`<title>    Home :     Occupational Outlook Handbook: :     U.S. Bureau of Labor Statistics</title>` +
		`<meta property="og:title" content="Home">` +
		`<meta name="description" content="The Occupational Outlook Handbook is the government's premier source of career guidance.">` +
		`</head><body><main><h1>    Home</h1><h2>OCCUPATION GROUPS</h2><p>Explore hundreds of occupations and employment projections.</p></main></body></html>`
	oohRaw, oohOK := RunWave2cEconHTMLMode("bls_html", oohHTML, "https://www.bls.gov/ooh/")
	if !oohOK {
		t.Fatalf("bls_html failed on /ooh/ page")
	}
	oohRes := wave2cEconDecodeHTMLResult(t, oohRaw)
	if strings.EqualFold(oohRes.Title, "Home") || !strings.Contains(oohRes.Title, "Occupational Outlook Handbook") {
		t.Fatalf("expected non-generic OOH title, got %q", oohRes.Title)
	}
	if len(oohRes.Records) == 0 {
		t.Fatalf("expected OOH record")
	}
	if recTitle, _ := oohRes.Records[0]["title"].(string); strings.EqualFold(recTitle, "Home") || recTitle != oohRes.Title {
		t.Fatalf("expected records[0].title=%q (not Home), got %q", oohRes.Title, recTitle)
	}

	// All-generic H1/og:title/title falls back to URL slug, never "Home"
	allGenericHTML := `<!doctype html><html><head><title>Home</title><meta property="og:title" content="Home"><meta name="description" content="Bureau of Labor Statistics career outlook handbook."></head><body><main><h1>Home</h1></main></body></html>`
	agRaw, agOK := RunWave2cEconHTMLMode("bls_html", allGenericHTML, "https://www.bls.gov/ooh/")
	if !agOK {
		t.Fatalf("bls_html failed on all-generic /ooh/ fallback")
	}
	agRes := wave2cEconDecodeHTMLResult(t, agRaw)
	if strings.EqualFold(agRes.Title, "Home") || agRes.Title == "" {
		t.Fatalf("expected URL fallback title when all headings are generic Home, got %q", agRes.Title)
	}
}

func TestWave2cEconBeaJSONAndHTML(t *testing.T) {
	beaManifest := wave2cEconLoadManifest(t, "bea")

	// Reject 0 B empty body (observed live when UserID omitted)
	emptyURL := "https://apps.bea.gov/api/data?method=GetDataSetList&ResultFormat=JSON"
	if _, emptyOK := FormatTwinOnManifest(beaManifest, emptyURL, "", emptyURL); emptyOK {
		t.Fatalf("expected 0 B BEA response to be rejected")
	}
	// Reject BEAAPI.Error
	errURL := "https://apps.bea.gov/api/data"
	if _, errOK := FormatTwinOnManifest(beaManifest, errURL, `{"BEAAPI":{"Error":{"APIErrorCode":"1","APIErrorDescription":"Invalid UserID"}}}`, errURL); errOK {
		t.Fatalf("expected BEAAPI.Error to be rejected")
	}

	beaData := `{"BEAAPI":{"Results":{"Statistic":"NIPA Table T10101","UTCProductionTime":"2026-10-01T12:00:00","Data":[{"TableName":"T10101","SeriesCode":"A191RL","LineDescription":"Gross domestic product","TimePeriod":"2026Q2","DataValue":"3.1","CL_UNIT":"Percent change"}]}}}`
	dataURL := "https://apps.bea.gov/api/data?method=GetData&DatasetName=NIPA"
	doc, ok := FormatTwinOnManifest(beaManifest, dataURL, beaData, dataURL)
	if !ok || doc == nil {
		t.Fatalf("bea dsl:2 failed")
	}
	if !strings.Contains(doc.Markdown, "Gross domestic product") || !strings.Contains(doc.Markdown, "3.1") {
		t.Fatalf("unexpected bea markdown: %s", doc.Markdown)
	}

	// HTML fallback
	beaHTML := `<!doctype html><html><head><title>Gross Domestic Product | BEA</title></head><body><main><h1>Gross Domestic Product</h1><p>BEA produces official U.S. national income and product accounts.</p></main></body></html>`
	if hRaw, hOK := RunWave2cEconHTMLMode("bea_html", beaHTML, "https://www.bea.gov/data/gdp/gross-domestic-product"); !hOK || !strings.Contains(hRaw, "Gross Domestic Product") {
		t.Fatalf("bea_html failed: ok=%v raw=%s", hOK, hRaw)
	}
}

func TestWave2cEconCensusJSONAndHTML(t *testing.T) {
	matrix := `[["NAME","B01001_001E","state"],["California","38965193","06"],["Texas","30503301","48"]]`
	rawDoc, ok := FormatWave2cEconJSONMode("census_json", []byte(matrix), nil, "https://api.census.gov/data/2023/acs/acs1?get=NAME,B01001_001E&for=state:*")
	if !ok {
		t.Fatalf("census_json matrix failed")
	}
	doc := wave2cEconDecodeFormattedDoc(t, rawDoc)
	if len(doc.Records) != 2 || !strings.Contains(doc.Markdown, "California") || !strings.Contains(doc.Markdown, "38965193") {
		t.Fatalf("unexpected census matrix output: %s", doc.Markdown)
	}

	// DCAT /data.json
	dcat := `{"dataset":[{"title":"2023 ACS 1-Year Estimates","identifier":"https://api.census.gov/data/2023/acs/acs1","c_vintage":2023,"modified":"2024-09-12","landingPage":"https://data.census.gov/"}]}`
	dRaw, dOK := FormatWave2cEconJSONMode("census_json", []byte(dcat), nil, "https://api.census.gov/data.json")
	if !dOK || !strings.Contains(dRaw, "2023 ACS 1-Year Estimates") {
		t.Fatalf("census_json /data.json failed: ok=%v raw=%s", dOK, dRaw)
	}

	// Reject missing_key.html / HTML body
	if _, htmlErr := FormatWave2cEconJSONMode("census_json", []byte(`<html><title>Invalid Key</title><body>missing_key.html</body></html>`), nil, "https://api.census.gov/data/2023/acs/acs1"); htmlErr {
		t.Fatalf("expected missing_key.html body to be rejected by census_json")
	}
	if _, htmlShellErr := RunWave2cEconHTMLMode("census_html", `<html><head><title>Invalid Key</title></head><body><p>Redirected to missing_key.html</p></body></html>`, "https://api.census.gov/data/missing_key.html"); htmlShellErr {
		t.Fatalf("expected missing_key.html URL/body to be rejected by census_html")
	}

	// Valid JSON-LD Website fallback on data.census.gov
	censusLD := `<!doctype html><html><head><title>California Profile</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"WebSite","name":"California - Census Bureau Profile","description":"Population and economic statistics for California.","url":"https://data.census.gov/profile/California?g=040XX00US06"}</script></head><body><app-root></app-root></body></html>`
	cRaw, cOK := RunWave2cEconHTMLMode("census_html", censusLD, "https://data.census.gov/profile/California?g=040XX00US06")
	if !cOK || !strings.Contains(cRaw, "California - Census Bureau Profile") {
		t.Fatalf("census_html JSON-LD fallback failed: ok=%v raw=%s", cOK, cRaw)
	}
}

func TestWave2cEconEiaUsdaScorecardAndNces(t *testing.T) {
	// 1. EIA v2
	eiaPayload := `{"response":{"total":1,"dateFormat":"YYYY-MM-DD","frequency":"weekly","data":[{"period":"2026-10-26","series-description":"U.S. Regular All Formulations Retail Gasoline Prices","area-name":"U.S.","value":"3.145","units":"$/GAL"}]}}`
	eiaRaw, eiaOK := FormatWave2cEconJSONMode("eia_json", []byte(eiaPayload), nil, "https://api.eia.gov/v2/petroleum/pri/gnd/data/")
	if !eiaOK || !strings.Contains(eiaRaw, "3.145") {
		t.Fatalf("eia_json failed: ok=%v raw=%s", eiaOK, eiaRaw)
	}
	if _, eiaErr := FormatWave2cEconJSONMode("eia_json", []byte(`{"error":{"code":"API_KEY_MISSING","message":"No api_key was supplied."}}`), nil, "https://api.eia.gov/v2/petroleum/pri/gnd/data/"); eiaErr {
		t.Fatalf("expected EIA API_KEY_MISSING error to be rejected")
	}

	// 2. USDA FDC & NASS
	fdcPayload := `{"fdcId":171705,"description":"Avocados, raw, all commercial varieties","dataType":"SR Legacy","publicationDate":"4/1/2019","foodNutrients":[{"nutrient":{"id":1008,"number":"208","name":"Energy","unitName":"kcal"},"amount":160}]}`
	fdcRaw, fdcOK := FormatWave2cEconJSONMode("usda_fdc_json", []byte(fdcPayload), nil, "https://api.nal.usda.gov/fdc/v1/food/171705")
	if !fdcOK || !strings.Contains(fdcRaw, "Avocados, raw") || !strings.Contains(fdcRaw, "2019-04-01") {
		t.Fatalf("usda_fdc_json failed: ok=%v raw=%s", fdcOK, fdcRaw)
	}
	if _, badSpa := RunWave2cEconHTMLMode("usda_fdc_html", `<!doctype html><html><head><title>FoodData Central</title></head><body><app-root></app-root><script src="/main.js"></script></body></html>`, "https://fdc.nal.usda.gov/food-details/171705/nutrients"); badSpa {
		t.Fatalf("expected Angular empty SPA shell to be rejected")
	}

	nassPayload := `{"data":[{"commodity_desc":"CORN","statisticcat_desc":"PRODUCTION","state_alpha":"IA","year":"2023","Value":"2,523,600,000","unit_desc":"BU"}]}`
	if nassRaw, nassOK := FormatWave2cEconJSONMode("usda_nass_json", []byte(nassPayload), nil, "https://quickstats.nass.usda.gov/api/api_GET/"); !nassOK || !strings.Contains(nassRaw, "CORN") {
		t.Fatalf("usda_nass_json failed: ok=%v raw=%s", nassOK, nassRaw)
	}
	if _, nassErr := FormatWave2cEconJSONMode("usda_nass_json", []byte(`{"error":["unauthorized"]}`), nil, "https://quickstats.nass.usda.gov/api/api_GET/"); nassErr {
		t.Fatalf("expected NASS error array to be rejected")
	}

	// 3. College Scorecard (dsl: 2): BOTH flat dotted keys AND nested latest.school.name
	scManifest := wave2cEconLoadManifest(t, "college-scorecard")
	scURL := "https://api.data.gov/ed/collegescorecard/v1/schools?id=166027"
	flatScorecard := `{"metadata":{"page":0,"total":1,"per_page":10},"results":[{"id":166027,"school.name":"Harvard University","school.city":"Cambridge","school.state":"MA","school.school_url":"www.harvard.edu/","latest.student.size":7601,"latest.admissions.admission_rate.overall":0.0365,"latest.cost.tuition.in_state":64796,"latest.cost.tuition.out_of_state":64796,"latest.earnings.10_yrs_after_entry.median":121957}]}`
	scFlatDoc, scFlatOK := FormatTwinOnManifest(scManifest, scURL, flatScorecard, scURL)
	if !scFlatOK || scFlatDoc == nil || !strings.Contains(scFlatDoc.Markdown, "Harvard University") || (!strings.Contains(scFlatDoc.Markdown, "3.6%") && !strings.Contains(scFlatDoc.Markdown, "3.7%")) {
		t.Fatalf("college-scorecard dsl:2 flat dotted failed: ok=%v doc=%+v", scFlatOK, scFlatDoc)
	}
	nestedScorecard := `{"metadata":{"page":0,"total":1,"per_page":20},"results":[{"id":166027,"latest":{"school":{"name":"Harvard University","city":"Cambridge","state":"MA","school_url":"www.harvard.edu/"},"student":{"size":7601},"admissions":{"admission_rate":{"overall":0.0365}},"cost":{"tuition":{"in_state":64796,"out_of_state":64796}},"earnings":{"10_yrs_after_entry":{"median":121957}}}}]}`
	scNestDoc, scNestOK := FormatTwinOnManifest(scManifest, scURL, nestedScorecard, scURL)
	if !scNestOK || scNestDoc == nil || !strings.Contains(scNestDoc.Markdown, "Harvard University") || !strings.Contains(scNestDoc.Markdown, "$121,957") {
		t.Fatalf("college-scorecard dsl:2 nested failed: ok=%v doc=%+v", scNestOK, scNestDoc)
	}

	// 4. NCES IPEDS (dsl: 2) + /collegenavigator/ disallow guard
	ipManifest := wave2cEconLoadManifest(t, "nces-ipeds")
	ipURL := "https://educationdata.urban.org/api/v1/college-university/ipeds/directory/2021/?unitid=166027"
	ipedsPayload := `{"count":1,"next":null,"previous":null,"results":[{"year":2021,"unitid":166027,"inst_name":"Harvard University","city":"Cambridge","state_abbr":"MA","opeid":"00215500","url_school":"www.harvard.edu/"}]}`
	if ipDoc, ipOK := FormatTwinOnManifest(ipManifest, ipURL, ipedsPayload, ipURL); !ipOK || ipDoc == nil || !strings.Contains(ipDoc.Markdown, "166027") {
		t.Fatalf("nces-ipeds dsl:2 failed: ok=%v doc=%+v", ipOK, ipDoc)
	}
	if _, navBlocked := RunWave2cEconHTMLMode("nces_ipeds_html", `<html><body><h1>College Navigator</h1><p>Search colleges.</p></body></html>`, "https://nces.ed.gov/collegenavigator/?id=166027"); navBlocked {
		t.Fatalf("expected /collegenavigator/ to be rejected by nces_ipeds_html")
	}
}

func TestWave2cEconManifestsParseAndRoutingGuards(t *testing.T) {
	slugs := []string{
		"fred",
		"bls",
		"bea",
		"census",
		"eia",
		"usda-nass-fdc",
		"college-scorecard",
		"nces-ipeds",
	}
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
		if slug == "nces-ipeds" {
			if !m.StrictRobots || m.MinIntervalMs < 1000 {
				t.Fatalf("nces-ipeds must enforce strict_robots=true and min_interval_ms>=1000, got strict=%v interval=%d", m.StrictRobots, m.MinIntervalMs)
			}
			for _, ex := range m.ExampleURLs {
				if strings.Contains(strings.ToLower(ex), "/collegenavigator/") {
					t.Fatalf("nces-ipeds exampleUrls must NEVER contain /collegenavigator/: %s", ex)
				}
			}
		}
		if slug == "college-scorecard" {
			// Verify pathPrefix /ed/collegescorecard scopes api.data.gov cleanly
			matchedScorecard, okSC := wave2cEconTestResolveManifest(t, m, "https://api.data.gov/ed/collegescorecard/v1/schools?id=166027")
			if !okSC || matchedScorecard == nil {
				t.Fatalf("college-scorecard failed to match /ed/collegescorecard")
			}
			if !strings.Contains(matchedScorecard.FetchURL, "fields=") || !strings.Contains(matchedScorecard.FetchURL, "per_page=10") {
				t.Fatalf("college-scorecard must inject default fields= and per_page=10, got %q", matchedScorecard.FetchURL)
			}
			if unrelated, okUnrel := wave2cEconTestResolveManifest(t, m, "https://api.data.gov/nasa/planetary/apod"); okUnrel || unrelated != nil {
				t.Fatalf("college-scorecard must NOT match unrelated api.data.gov paths, got %+v", unrelated)
			}
		}
		if slug == "fred" {
			matchedFred, okFred := wave2cEconTestResolveManifest(t, m, "https://api.stlouisfed.org/fred/series?series_id=GDP")
			if !okFred || matchedFred == nil || !strings.Contains(matchedFred.FetchURL, "file_type=json") {
				t.Fatalf("fred api route must force file_type=json, got %+v ok=%v", matchedFred, okFred)
			}
		}
		if slug == "census" {
			if missing, okMiss := wave2cEconTestResolveManifest(t, m, "https://api.census.gov/data/missing_key.html"); okMiss || missing != nil {
				t.Fatalf("census must NOT match /data/missing_key.html as API twin, got %+v", missing)
			}
			if acsPub, okPub := wave2cEconTestResolveManifest(t, m, "https://api.census.gov/data/2023/acs/acs1.json"); !okPub || acsPub == nil || acsPub.AuthMode != "pub" {
				t.Fatalf("census /data/2023/acs/acs1.json must match pub route, got ok=%v match=%+v", okPub, acsPub)
			}
		}
	}
}

func TestWave2cEconAdversarialXSSAndLatency(t *testing.T) {
	fredManifest := wave2cEconLoadManifest(t, "fred")
	hostile := `Hostile <script>alert(1)</script> [click](javascript:alert(1))`
	xssFred := fmt.Sprintf(`{"observations":[{"date":"2026-07-01","value":%q}]}`, hostile)
	xssURL := "https://api.stlouisfed.org/fred/series/observations?series_id=GDP"
	xssDoc, ok := FormatTwinOnManifest(fredManifest, xssURL, xssFred, xssURL)
	if !ok || xssDoc == nil {
		t.Fatalf("expected fred dsl:2 to format sanitized hostile string")
	}
	rawBytes, _ := json.Marshal(xssDoc)
	rawDoc := string(rawBytes)
	if strings.Contains(strings.ToLower(rawDoc), "javascript:") || strings.Contains(strings.ToLower(rawDoc), "<script>") {
		t.Fatalf("XSS payload survived in fred dsl:2 output: %s", rawDoc)
	}

	unclosed50k := `<p>ok</p>` + strings.Repeat("<x", 50_000)
	unclosedComments30k := strings.Repeat("<!--", 30_000)
	for _, mode := range []string{
		"fred_html",
		"bls_html",
		"bea_html",
		"census_html",
		"eia_html",
		"usda_fdc_html",
		"college_scorecard_html",
		"nces_ipeds_html",
	} {
		if _, ok1 := RunWave2cEconHTMLMode(mode, unclosed50k, "https://example.gov/page"); ok1 {
			t.Fatalf("%s unexpectedly extracted unclosed-pseudo-tags-50k", mode)
		}
		if _, ok2 := RunWave2cEconHTMLMode(mode, unclosedComments30k, "https://example.gov/page"); ok2 {
			t.Fatalf("%s unexpectedly extracted unclosed-comments-30k", mode)
		}
	}
}
