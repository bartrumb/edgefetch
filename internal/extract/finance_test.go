package extract

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func wave3FinResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3FinanceManifestsAndRouting(t *testing.T) {
	catSIDs := []string{
		"fed-h15-datadownload",
		"nasdaq-data-link",
		"market-quotes-pack",
		"sec-xbrl-frames",
		"msrb-emma",
		"ffiec-cdr",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)

	privPatBytes, _ := base64.StdEncoding.DecodeString("c2hlcGhlcmR8c2hvcGRhd2d8anVpY2Vk")
	privTokens := strings.Split(string(privPatBytes), "|")

	for _, id := range catSIDs {
		raw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		rawLower := strings.ToLower(string(raw))
		for _, tok := range privTokens {
			if tok != "" && strings.Contains(rawLower, tok) {
				t.Fatalf("Rule 9 violation in %s.yaml: %q", id, tok)
			}
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", id, err)
		}
		if m.ID != id {
			t.Fatalf("%s.yaml has mismatched id=%q", id, m.ID)
		}
		if m.Category != "finance" {
			t.Fatalf("%s.yaml must use category finance, got %q", id, m.Category)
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
					t.Fatalf("%s.yaml htmlRoute bullet label contains {}: %q", id, b.Label)
				}
			}
		}
		for _, r := range m.Routes {
			for _, b := range r.Extract.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s.yaml route bullet label contains {}: %q", id, b.Label)
				}
			}
		}
		byID[id] = m
	}

	// Disjointness from existing finance manifests (including sec-edgar.yaml data.sec.gov)
	for _, existingID := range []string{
		"sec-edgar",
		"treasury-fiscal-data",
		"fred",
		"bls",
		"bea",
		"cfpb-complaints",
		"fdic-bankfind",
		"finra-brokercheck",
		"ncua-credit-unions",
		"financial-regulators-enforcement",
		"sba-dsbs-loans",
	} {
		raw, err := os.ReadFile(resolveManifestPath(existingID))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", existingID, err)
		}
		em, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", existingID, err)
		}
		for _, d := range em.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if catOwner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat S %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}

	// Verify #387 fed-h15-datadownload routes + HTML routes
	fed := byID["fed-h15-datadownload"]
	tmFed, okFed := wave3FinResolveManifest(t, fed, "https://www.federalreserve.gov/datadownload/Output.aspx?rel=H15&series=bf17364827e38702b42a58cf8eaa3f78&lastobs=5&filetype=csv")
	if !okFed || tmFed.route.Twin.Kind != "text" || tmFed.route.DSLV2 == nil || tmFed.RouteExtractTextMode() != "" || tmFed.route.Twin.MaxBytes != 2097152 {
		t.Fatalf("fed-h15-datadownload Output.aspx route failed: ok=%v tm=%+v", okFed, tmFed)
	}

	// Verify #388 nasdaq-data-link
	ndl := byID["nasdaq-data-link"]
	if ndl.AuthMode != "key" {
		t.Fatalf("nasdaq-data-link must have auth_mode=key, got %q", ndl.AuthMode)
	}
	for _, u := range []string{
		"https://data.nasdaq.com/api/v3/datasets/FRED/GDP.json?rows=5",
		"https://data.nasdaq.com/api/v3/datatables/ZACKS/FC.json?ticker=AAPL",
	} {
		tm, ok := wave3FinResolveManifest(t, ndl, u)
		if !ok || tm.route.DSLV2 == nil || tm.ExtractMode() != "" || tm.AuthMode != "key" {
			t.Fatalf("nasdaq-data-link route failed for %q: ok=%v tm=%+v", u, ok, tm)
		}
	}

	// Verify #389 market-quotes-pack across all 4 quote hosts
	mq := byID["market-quotes-pack"]
	if mq.AuthMode != "key" {
		t.Fatalf("market-quotes-pack must have auth_mode=key, got %q", mq.AuthMode)
	}
	for _, u := range []string{
		"https://www.alphavantage.co/query?function=GLOBAL_QUOTE&symbol=IBM",
		"https://alphavantage.co/query?function=TIME_SERIES_DAILY&symbol=IBM",
		"https://api.polygon.io/v2/aggs/ticker/AAPL/prev",
		"https://api.massive.com/v2/aggs/ticker/AAPL/prev",
		"https://api.tiingo.com/tiingo/daily/aapl/prices",
	} {
		tm, ok := wave3FinResolveManifest(t, mq, u)
		if !ok || tm.route.DSLV2 == nil {
			t.Fatalf("market-quotes-pack route failed for %q: ok=%v", u, ok)
		}
	}

	// Verify #390 sec-xbrl-frames collision fix + sec-edgar coexistence
	secEdgarRaw, err := os.ReadFile(resolveManifestPath("sec-edgar"))
	if err != nil {
		t.Fatalf("read sec-edgar.yaml: %v", err)
	}
	secEdgar, err := ParseDeclarativeYAMLManifest(secEdgarRaw)
	if err != nil {
		t.Fatalf("parse sec-edgar.yaml: %v", err)
	}
	secXBRL := byID["sec-xbrl-frames"]
	if !secXBRL.UniversalEngine || secXBRL.UserAgentProfile != "sec-edgar" || secXBRL.MinIntervalMs != 200 {
		t.Fatalf("sec-xbrl-frames flags mismatch: %+v", secXBRL)
	}
	for _, xbrlURL := range []string{
		"https://data.sec.gov/api/xbrl/frames/us-gaap/AccountsPayableCurrent/USD/CY2023Q4I.json",
		"https://data.sec.gov/api/xbrl/companyconcept/CIK0000320193/us-gaap/AccountsPayableCurrent.json",
		"https://data.sec.gov/api/xbrl/companyfacts/CIK0000320193.json",
	} {
		// sec-edgar must NOT match /api/xbrl/* so universalEngine falls through to sec-xbrl-frames
		if edgarMatch, okEdgar := wave3FinResolveManifest(t, secEdgar, xbrlURL); okEdgar || edgarMatch != nil {
			t.Fatalf("sec-edgar must NOT claim %q", xbrlURL)
		}
		tm, ok := wave3FinResolveManifest(t, secXBRL, xbrlURL)
		if !ok || tm.ExtractMode() != "sec_xbrl_frames_json" || tm.route.Twin.MaxBytes != 4194304 || tm.UserAgentProfile != "sec-edgar" {
			t.Fatalf("sec-xbrl-frames route failed for %q: ok=%v tm=%+v", xbrlURL, ok, tm)
		}
	}

	// Verify #392 ffiec-cdr JSON + HTML
	ffiec := byID["ffiec-cdr"]
	if tmF, okF := wave3FinResolveManifest(t, ffiec, "https://ffieccdr.azure-api.us/public/v1/RetrieveReportingPeriods"); !okF || (tmF.route.DSLV2 == nil && ffiec.DSLV2 == nil) || tmF.ExtractMode() != "" || tmF.AuthMode != "key" {
		t.Fatalf("ffiec-cdr azure-api.us route failed: ok=%v tm=%+v", okF, tmF)
	}

	// Validate full manifest ruleset coexistence with sec-edgar + our 6 manifests
	var set []DeclarativeAdapterManifest
	set = append(set, *secEdgar)
	for _, id := range catSIDs {
		set = append(set, *byID[id])
	}
	if err := ValidateDeclarativeManifestSetClaims(set); err != nil {
		t.Fatalf("ValidateDeclarativeManifests failed: %v", err)
	}
}

func TestWave3FinanceModesAndCatS(t *testing.T) {
	registerWave3FinanceHTMLModes()
	RegisterWave3FinanceHTMLModes()

	for _, hm := range []string{"fed_h15_html", "msrb_emma_html", "ffiec_cdr_html"} {
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
		if !IsWave3FinanceHTMLMode(hm) {
			t.Fatalf("IsWave3FinanceHTMLMode(%q) = false", hm)
		}
	}

	// 1. #387 fed_h15_csv (multi-series + >25 rows truncation + HTML rejection)
	var csvBuf strings.Builder
	csvBuf.WriteString("\"Series Description\",\"10-Year Treasury\",\"Federal Funds Effective Rate\"\n")
	csvBuf.WriteString("\"Unit:\",\"Percent:_Per_Year\",\"Percent:_Per_Year\"\n")
	csvBuf.WriteString("\"Multiplier:\",\"1\",\"1\"\n")
	csvBuf.WriteString("\"Currency:\",\"NA\",\"NA\"\n")
	csvBuf.WriteString("\"Unique Identifier:\",\"H15/H15/RIFLGFCY10_N.B\",\"H15/H15/RIFSPFF_N.B\"\n")
	csvBuf.WriteString("\"Time Period\",\"RIFLGFCY10_N.B\",\"RIFSPFF_N.B\"\n")
	for day := 1; day <= 30; day++ {
		csvBuf.WriteString(fmt.Sprintf("2026-10-%02d,4.%02d,4.58\n", day, day))
	}
	csvDoc, okCSV := FormatWave3FinanceTextDoc("fed_h15_csv", csvBuf.String(), nil, "https://www.federalreserve.gov/datadownload/Output.aspx?rel=H15&filetype=csv")
	if !okCSV || csvDoc == nil || len(csvDoc.Records) != 25 || csvDoc.Total == nil || *csvDoc.Total != 30 || csvDoc.Truncated == nil || !*csvDoc.Truncated {
		t.Fatalf("fed_h15_csv bounded multi-series failed: ok=%v doc=%+v", okCSV, csvDoc)
	}
	if !strings.Contains(csvDoc.Markdown, "2026-10-30") || !strings.Contains(csvDoc.Markdown, "RIFSPFF_N.B") {
		t.Fatalf("fed_h15_csv missing latest observation or series column: %s", csvDoc.Markdown)
	}
	if _, negHTML := FormatWave3FinanceTextMode("fed_h15_csv", "<!doctype html><html><body>Unsupported format</body></html>", nil, "https://www.federalreserve.gov/datadownload/Output.aspx?filetype=sdmx"); negHTML {
		t.Fatalf("fed_h15_csv must reject HTML responses")
	}

	// #387 fed_h15_html (#h15table + Choose.aspx)
	h15ReleaseHTML := `<!doctype html><html><head><title>Selected Interest Rates (Daily) - H.15</title></head><body><main><h1>Selected Interest Rates - H.15</h1><table id="h15table"><thead><tr><th>Instruments</th><th>2026 Nov 24</th><th>2026 Nov 25</th></tr></thead><tbody><tr><td>Federal funds (effective)</td><td>4.58</td><td>4.58</td></tr><tr><td>Treasury constant maturities 10-year</td><td>4.28</td><td>4.22</td></tr></tbody></table><a href="/datadownload/Choose.aspx?rel=H15">Data Download Program</a></main></body></html>`
	h15Out := Wave3FinanceRunHTML("fed_h15_html", h15ReleaseHTML, "https://www.federalreserve.gov/releases/h15/", "fed-h15-datadownload")
	if h15Out == nil || len(h15Out.Records) != 2 || !strings.Contains(h15Out.Markdown, "Federal funds (effective)") || !strings.Contains(h15Out.Markdown, "4.22") {
		t.Fatalf("fed_h15_html #h15table failed: %+v", h15Out)
	}
	chooseHTML := `<!doctype html><html><head><title>Data Download Program - H.15</title></head><body><main><h1>Federal Reserve Statistical Release H.15 Data Download</h1><select name="series"><option value="RIFSPFF_N.B">Federal Funds Effective Rate</option><option value="RIFLGFCY10_N.B">10-Year Treasury Constant Maturity</option></select></main></body></html>`
	chooseOut := Wave3FinanceRunHTML("fed_h15_html", chooseHTML, "https://www.federalreserve.gov/datadownload/Choose.aspx?rel=H15", "fed-h15-datadownload")
	if chooseOut == nil || len(chooseOut.Records) != 2 || !strings.Contains(chooseOut.Markdown, "Federal Funds Effective Rate") {
		t.Fatalf("fed_h15_html Choose.aspx failed: %+v", chooseOut)
	}

	// 2. #388 nasdaq_data_link_json (dataset + datatable + error rejection)
	dtJSON := []byte(`{"datatable":{"data":[["AAPL","2026-09-30",94930000],["MSFT","2026-09-30",65585000]],"columns":[{"name":"ticker","type":"String"},{"name":"per_end_date","type":"Date"},{"name":"tot_rev","type":"BigDecimal"}]},"meta":{"next_cursor_id":"abc123"}}`)
	dtDoc, okDT := FormatWave3FinanceJSONDoc("nasdaq_data_link_json", dtJSON, nil, "https://data.nasdaq.com/api/v3/datatables/ZACKS/FC.json")
	if !okDT || dtDoc == nil || len(dtDoc.Records) != 2 || dtDoc.NextCursor != "abc123" || !strings.Contains(dtDoc.Markdown, "ZACKS/FC") {
		t.Fatalf("nasdaq_data_link_json datatable failed: ok=%v doc=%+v", okDT, dtDoc)
	}
	if _, negQ := FormatWave3FinanceJSONMode("nasdaq_data_link_json", []byte(`{"quandl_error":{"code":"QELx01","message":"API key invalid"}}`), nil, "https://data.nasdaq.com/api/v3/datasets/FRED/GDP.json"); negQ {
		t.Fatalf("nasdaq_data_link_json must reject quandl_error")
	}

	// 3. #389 market-quotes-pack dsl:2 (AV Time Series + Polygon + Massive + Tiingo + error rejections)
	mqRaw, errMQ := os.ReadFile(resolveManifestPath("market-quotes-pack"))
	if errMQ != nil {
		t.Fatalf("read market-quotes-pack.yaml: %v", errMQ)
	}
	mqManifest, errMQP := ParseDeclarativeYAMLManifest(mqRaw)
	if errMQP != nil {
		t.Fatalf("parse market-quotes-pack.yaml: %v", errMQP)
	}

	avTS := `{"Meta Data":{"1. Information":"Daily Prices","2. Symbol":"MSFT","3. Last Refreshed":"2026-11-27"},"Time Series (Daily)":{"2026-11-27":{"1. open":"420.00","2. high":"425.00","3. low":"418.50","4. close":"424.10","5. volume":"18000000"},"2026-11-26":{"1. open":"415.00","2. high":"421.00","3. low":"414.00","4. close":"420.20","5. volume":"16500000"}}}`
	avURL := "https://www.alphavantage.co/query?function=TIME_SERIES_DAILY&symbol=MSFT"
	avDoc, okAV := FormatTwinOnManifest(mqManifest, avURL, avTS, avURL)
	if !okAV || avDoc == nil || len(avDoc.Records) != 2 || !strings.Contains(avDoc.Markdown, "424.10") {
		t.Fatalf("market-quotes-pack AV Time Series failed: ok=%v doc=%+v", okAV, avDoc)
	}

	polyAgg := `{"ticker":"AAPL","queryCount":1,"resultsCount":1,"adjusted":true,"results":[{"v":45120000,"vw":230.12,"o":229.0,"c":230.5,"h":231.8,"l":228.4,"t":1732665600000,"n":412000}],"status":"OK"}`
	massiveURL := "https://api.massive.com/v2/aggs/ticker/AAPL/prev"
	massiveDoc, okMassive := FormatTwinOnManifest(mqManifest, massiveURL, polyAgg, massiveURL)
	if !okMassive || massiveDoc == nil || !strings.Contains(massiveDoc.Title, "Massive") || !strings.Contains(massiveDoc.Markdown, "230.5") {
		t.Fatalf("market-quotes-pack Massive aggs failed: ok=%v doc=%+v", okMassive, massiveDoc)
	}

	tiingoArr := `[{"date":"2026-11-27T00:00:00.000Z","close":230.5,"high":231.8,"low":228.4,"open":229.0,"volume":45120000,"adjClose":230.5}]`
	tiingoURL := "https://api.tiingo.com/tiingo/daily/aapl/prices"
	tiingoDoc, okTiingo := FormatTwinOnManifest(mqManifest, tiingoURL, tiingoArr, tiingoURL)
	if !okTiingo || tiingoDoc == nil || !strings.Contains(tiingoDoc.Markdown, "AAPL") || !strings.Contains(tiingoDoc.Markdown, "230.5") {
		t.Fatalf("market-quotes-pack Tiingo array failed: ok=%v doc=%+v", okTiingo, tiingoDoc)
	}

	for _, badQuote := range []struct {
		url  string
		body string
	}{
		{"https://www.alphavantage.co/query?function=GLOBAL_QUOTE&symbol=IBM", `{"Note":"Thank you for using Alpha Vantage!"}`},
		{"https://api.polygon.io/v2/aggs/ticker/AAPL/prev", `{"status":"ERROR","error":"API Key was not provided"}`},
		{"https://api.tiingo.com/tiingo/daily/aapl/prices", `{"detail":"Please supply a token"}`},
		{"https://api.tiingo.com/tiingo/daily/aapl/prices", `[]`},
		{"https://api.polygon.io/v2/aggs/ticker/AAPL/prev", `{}`},
	} {
		if _, badOK := FormatTwinOnManifest(mqManifest, badQuote.url, badQuote.body, badQuote.url); badOK {
			t.Fatalf("market-quotes-pack must reject error/empty payload: %s", badQuote.body)
		}
	}

	// 4. #390 sec_xbrl_frames_json (frames + companyconcept + companyfacts bounded <= 25)
	var factsItems []string
	for i := 0; i < 30; i++ {
		factsItems = append(factsItems, fmt.Sprintf(`"Concept%02d":{"label":"Concept %02d","units":{"USD":[{"end":"2025-12-31","val":%d,"form":"10-K"}]}}`, i, i, 1000+i))
	}
	cfJSON := fmt.Sprintf(`{"cik":320193,"entityName":"Apple Inc.","facts":{"us-gaap":{%s}}}`, strings.Join(factsItems, ","))
	cfDoc, okCF := FormatWave3FinanceJSONDoc("sec_xbrl_frames_json", []byte(cfJSON), nil, "https://data.sec.gov/api/xbrl/companyfacts/CIK0000320193.json")
	if !okCF || cfDoc == nil || len(cfDoc.Records) != 25 || cfDoc.Total == nil || *cfDoc.Total != 30 || cfDoc.Truncated == nil || !*cfDoc.Truncated {
		t.Fatalf("sec_xbrl_frames_json companyfacts bounding failed: ok=%v doc=%+v", okCF, cfDoc)
	}

	ccJSON := []byte(`{"cik":320193,"taxonomy":"us-gaap","tag":"AccountsPayableCurrent","label":"Accounts Payable, Current","entityName":"Apple Inc.","units":{"USD":[{"end":"2023-12-30","val":58146000000,"accn":"0000320193-24-000006","fy":2024,"fp":"Q1","form":"10-Q","filed":"2024-02-02"}]}}`)
	ccDoc, okCC := FormatWave3FinanceJSONDoc("sec_xbrl_frames_json", ccJSON, nil, "https://data.sec.gov/api/xbrl/companyconcept/CIK0000320193/us-gaap/AccountsPayableCurrent.json")
	if !okCC || ccDoc == nil || !strings.Contains(ccDoc.Markdown, "58146000000") {
		t.Fatalf("sec_xbrl_frames_json companyconcept failed: ok=%v doc=%+v", okCC, ccDoc)
	}

	// 5. #391 msrb_emma_html strict 403/awselb rejection
	aws403 := `<html><head><title>403 Forbidden</title></head><body><center><h1>403 Forbidden</h1></center><hr><center>awselb/2.0</center></body></html>`
	if res403 := Wave3FinanceRunHTML("msrb_emma_html", aws403, "https://emma.msrb.org/Home/Index", "msrb-emma"); res403 != nil {
		t.Fatalf("msrb_emma_html must reject awselb/2.0 403 Forbidden")
	}

	// 6. #392 ffiec_cdr_json + ffiec_cdr_html Error.aspx rejection
	cdrPeriods := []byte(`["12/31/2025","09/30/2025","06/30/2025"]`)
	cdrDoc, okCDR := FormatWave3FinanceJSONDoc("ffiec_cdr_json", cdrPeriods, nil, "https://ffieccdr.azure-api.us/public/v1/RetrieveReportingPeriods")
	if !okCDR || cdrDoc == nil || len(cdrDoc.Records) != 3 || !strings.Contains(cdrDoc.Markdown, "12/31/2025") {
		t.Fatalf("ffiec_cdr_json periods failed: ok=%v doc=%+v", okCDR, cdrDoc)
	}
	if resErrAspx := Wave3FinanceRunHTML("ffiec_cdr_html", `<html><head><title>Error</title></head><body><h1>Application Error</h1></body></html>`, "https://cdr.ffiec.gov/public/Error.aspx", "ffiec-cdr"); resErrAspx != nil {
		t.Fatalf("ffiec_cdr_html must reject Error.aspx")
	}
}

func TestWave3FinanceFixturesGoldenAndNegativeShells(t *testing.T) {
	registerWave3FinanceHTMLModes()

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
		"fed-h15-datadownload",
		"nasdaq-data-link",
		"market-quotes-pack",
		"sec-xbrl-frames",
		"msrb-emma",
		"ffiec-cdr",
	}

	for _, id := range ids {
		fpath := resolveAdapterFixturePath(id)
		raw, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", fpath, err)
		}
		var fx fixtureDoc
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal %s: %v", fpath, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("%s adapterId mismatch: %q", id, fx.AdapterID)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s must have >= 4 negativeCases, got %d", id, len(fx.NegativeCases))
		}

		if fx.Mode == "twin" {
			var doc *DeclarativeFormattedDoc
			var ok bool
			switch id {
			case "fed-h15-datadownload":
				doc, ok = FormatWave3FinanceTextDoc("fed_h15_csv", fx.MockPayload, nil, fx.InputURL)
			case "nasdaq-data-link":
				doc, ok = FormatWave3FinanceJSONDoc("nasdaq_data_link_json", []byte(fx.MockPayload), nil, fx.InputURL)
			case "market-quotes-pack":
				mqRaw, errM := os.ReadFile(resolveManifestPath("market-quotes-pack"))
				if errM != nil {
					t.Fatalf("read market-quotes-pack.yaml: %v", errM)
				}
				mqMan, errMP := ParseDeclarativeYAMLManifest(mqRaw)
				if errMP != nil {
					t.Fatalf("parse market-quotes-pack.yaml: %v", errMP)
				}
				doc, ok = FormatTwinOnManifest(mqMan, fx.InputURL, fx.MockPayload, fx.InputURL)
			case "sec-xbrl-frames":
				doc, ok = FormatWave3FinanceJSONDoc("sec_xbrl_frames_json", []byte(fx.MockPayload), nil, fx.InputURL)
			}
			if !ok || doc == nil {
				t.Fatalf("%s golden twin extraction failed", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", id, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s markdown missing %q\nMarkdown:\n%s", id, needle, doc.Markdown)
				}
			}
			if len(doc.Records) > 25 {
				t.Fatalf("%s records > 25: %d", id, len(doc.Records))
			}
		} else {
			htmlMode := ""
			switch id {
			case "msrb-emma":
				htmlMode = "msrb_emma_html"
			case "ffiec-cdr":
				htmlMode = "ffiec_cdr_html"
			}
			res := Wave3FinanceRunHTML(htmlMode, fx.MockPayload, fx.InputURL, id)
			if res == nil || strings.TrimSpace(res.Markdown) == "" {
				t.Fatalf("%s golden HTML extraction failed", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", id, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s markdown missing %q\nMarkdown:\n%s", id, needle, res.Markdown)
				}
			}
			if len(res.Records) > 25 {
				t.Fatalf("%s records > 25: %d", id, len(res.Records))
			}
		}

		for _, nc := range fx.NegativeCases {
			ncURL := nc.InputURL
			if ncURL == "" {
				ncURL = fx.InputURL
			}
			checkURL := ncURL
			if nc.FinalURL != "" {
				checkURL = nc.FinalURL
			}
			if fx.Mode == "twin" {
				var negOK bool
				switch id {
				case "fed-h15-datadownload":
					_, negOK = FormatWave3FinanceTextMode("fed_h15_csv", nc.Payload, nil, checkURL)
				case "nasdaq-data-link":
					_, negOK = FormatWave3FinanceJSONMode("nasdaq_data_link_json", []byte(nc.Payload), nil, checkURL)
				case "market-quotes-pack":
					mqRaw, errM := os.ReadFile(resolveManifestPath("market-quotes-pack"))
					if errM != nil {
						t.Fatalf("read market-quotes-pack.yaml: %v", errM)
					}
					mqMan, errMP := ParseDeclarativeYAMLManifest(mqRaw)
					if errMP != nil {
						t.Fatalf("parse market-quotes-pack.yaml: %v", errMP)
					}
					_, negOK = FormatTwinOnManifest(mqMan, checkURL, nc.Payload, checkURL)
				case "sec-xbrl-frames":
					_, negOK = FormatWave3FinanceJSONMode("sec_xbrl_frames_json", []byte(nc.Payload), nil, checkURL)
				}
				if negOK {
					t.Fatalf("%s:%s twin formatter must reject negative payload", id, nc.Name)
				}
			} else {
				htmlMode := "msrb_emma_html"
				if id == "ffiec-cdr" {
					htmlMode = "ffiec_cdr_html"
				}
				if negRes := Wave3FinanceRunHTML(htmlMode, nc.Payload, checkURL, id); negRes != nil {
					t.Fatalf("%s:%s HTML extractor must reject negative payload, got %+v", id, nc.Name, negRes)
				}
			}

			status := nc.Status
			if status == 0 {
				status = 200
			}
			trimmedPayload := strings.TrimSpace(nc.Payload)
			isJSONPayload := strings.HasPrefix(trimmedPayload, "{") || strings.HasPrefix(trimmedPayload, "[")
			if status >= 200 && status < 300 && !isJSONPayload {
				ext := ExtractHTMLDocumentFull(nc.Payload, FullExtractOptions{
					BaseURL:                 checkURL,
					OnlyMainContent:         true,
					SkipUniversalExtractors: true,
					SkipPlainText:           true,
				})
				cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
					Status:   status,
					RawHTML:  nc.Payload,
					Markdown: ext.Markdown,
					URL:      ncURL,
					FinalURL: nc.FinalURL,
					Title:    waveCommonExtractTitleBounded(nc.Payload),
				})
				if cs.State == "active" {
					t.Fatalf("%s:%s negative case must never classify as active (got %+v)", id, nc.Name, cs)
				}
			}
		}
	}
}

func TestWave3FinanceR7MarkdownHardening(t *testing.T) {
	registerWave3FinanceHTMLModes()
	reInjectedHeading := regexp.MustCompile(`(?m)^#{1,6}[ \t]+.*(?:Injected|Pwned|EvilHeading)`)

	// 1. fed_h15_csv (heading, bullets, table header)
	fedCSV := strings.Join([]string{
		`"Series Description","10Y Rate [Phish](https://evil.example/h15)"`,
		`"Unit:","Percent"`,
		`"Multiplier:","1"`,
		`"Currency:","USD"`,
		`"Unique Identifier:","H15/[Phish](https://evil.example/h15id)"`,
		`"Time Period","Col [Phish](https://evil.example/h15col)"`,
		`"2026-10-01","4.25"`,
	}, "\n")
	fedDoc, okFed := FormatWave3FinanceTextDoc("fed_h15_csv", fedCSV, nil, "https://www.federalreserve.gov/datadownload/Output.aspx?rel=H15&filetype=csv")
	if !okFed || fedDoc == nil {
		t.Fatal("expected FormatWave3FinanceTextDoc(fed_h15_csv) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(fedDoc.Markdown) || strings.Contains(fedDoc.Markdown, "[Phish](") || !strings.Contains(fedDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("fed_h15_csv leaked unescaped clickable link in Markdown:\n%s", fedDoc.Markdown)
	}
	if reInjectedHeading.MatchString(fedDoc.Markdown) {
		t.Fatalf("fed_h15_csv allowed injected ATX heading:\n%s", fedDoc.Markdown)
	}
	if !strings.Contains(fedDoc.Title, "[Phish]") {
		t.Fatalf("fed_h15_csv Title must remain unescaped plain text, got %q", fedDoc.Title)
	}

	// 2. sec_xbrl_frames_json (Frames label/entityName + CompanyFacts entityName/cik backtick sanitization)
	framesJSON := []byte(`{"taxonomy":"us-gaap","tag":"Assets","label":"Assets [Phish](https://evil.example/sec)","description":"Desc [Phish](https://evil.example/secdesc)","ccp":"CY2025Q4I","uom":"USD","pts":1,"data":[{"entityName":"Acme [Phish](https://evil.example/secent)","cik":12345,"loc":"US","end":"2025-12-31","val":1000,"accn":"0001-25-000001"}]}`)
	framesDoc, okFrames := FormatWave3FinanceJSONDoc("sec_xbrl_frames_json", framesJSON, nil, "https://data.sec.gov/api/xbrl/frames/us-gaap/Assets/USD/CY2025Q4I.json")
	if !okFrames || framesDoc == nil {
		t.Fatal("expected FormatWave3FinanceJSONDoc(sec_xbrl_frames_json frames) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(framesDoc.Markdown) || strings.Contains(framesDoc.Markdown, "[Phish](") || !strings.Contains(framesDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("sec_xbrl_frames_json frames leaked unescaped clickable link:\n%s", framesDoc.Markdown)
	}
	if !strings.Contains(framesDoc.Title, "[Phish]") {
		t.Fatalf("sec_xbrl_frames_json frames Title must remain unescaped plain text, got %q", framesDoc.Title)
	}

	factsJSON := []byte(`{"cik":"123` + "`45`" + `","entityName":"Acme [Phish](https://evil.example/secf)","facts":{"us-gaap":{"Assets":{"label":"Assets","units":{"USD":[{"end":"2025-12-31","val":1000,"form":"10-K"}]}}}}}`)
	factsDoc, okFacts := FormatWave3FinanceJSONDoc("sec_xbrl_frames_json", factsJSON, nil, "https://data.sec.gov/api/xbrl/companyfacts/CIK0000012345.json")
	if !okFacts || factsDoc == nil {
		t.Fatal("expected FormatWave3FinanceJSONDoc(sec_xbrl_frames_json companyfacts) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(factsDoc.Markdown) || strings.Contains(factsDoc.Markdown, "[Phish](") || !strings.Contains(factsDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("sec_xbrl_frames_json companyfacts leaked unescaped clickable link:\n%s", factsDoc.Markdown)
	}
	if !strings.Contains(factsDoc.Markdown, "`123'45'`") {
		t.Fatalf("sec_xbrl_frames_json companyfacts must sanitize backticks in CIK inline code span:\n%s", factsDoc.Markdown)
	}

	// 3. msrb_emma_html (h1, dl, table)
	emmaHTML := `<!doctype html><html><head><title>Bond [Phish](https://evil.example/emma)</title></head><body><main><h1>Bond [Phish](https://evil.example/emma)</h1><dl><dt>Issuer [Phish](https://evil.example/emmadt)</dt><dd>City [Phish](https://evil.example/emmadd)</dd></dl><table><tr><th>Field [Phish](https://evil.example/emmath)</th><th>Value</th></tr><tr><td>Series [Phish](https://evil.example/emmatd)</td><td>2026A</td></tr></table></main></body></html>`
	emmaRes := Wave3FinanceRunHTML("msrb_emma_html", emmaHTML, "https://emma.msrb.org/Security/Details/123456789", "msrb-emma")
	if emmaRes == nil {
		t.Fatal("expected Wave3FinanceRunHTML(msrb_emma_html) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(emmaRes.Markdown) || strings.Contains(emmaRes.Markdown, "[Phish](") || !strings.Contains(emmaRes.Markdown, `\[Phish\]`) {
		t.Fatalf("msrb_emma_html leaked unescaped clickable link in Markdown:\n%s", emmaRes.Markdown)
	}
	if reInjectedHeading.MatchString(emmaRes.Markdown) {
		t.Fatalf("msrb_emma_html allowed injected ATX heading:\n%s", emmaRes.Markdown)
	}
	if !strings.Contains(emmaRes.Title, "[Phish]") {
		t.Fatalf("msrb_emma_html Title must remain unescaped plain text, got %q", emmaRes.Title)
	}
}

func TestWave3FinanceM7SECCompanyFactsStreamingLatency(t *testing.T) {
	// Simulate a 3.86 MiB SEC EDGAR companyfacts JSON payload and verify json.NewDecoder streaming stops after 25 concepts in < 25ms.
	var sb strings.Builder
	sb.WriteString(`{"cik":320193,"entityName":"Apple Inc.","facts":{"us-gaap":{`)
	obsChunk := strings.Repeat(`{"end":"2025-12-31","val":1000000,"accn":"0000320193-26-000001","fy":2025,"fp":"FY","form":"10-K","filed":"2026-01-30"},`, 60) +
		`{"end":"2026-03-31","val":1234567,"accn":"0000320193-26-000010","fy":2026,"fp":"Q1","form":"10-Q","filed":"2026-05-01"}`
	for i := 0; i < 540; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(fmt.Sprintf(`"Concept%03d":{"label":"Concept %03d","units":{"USD":[%s]}}`, i, i, obsChunk))
	}
	sb.WriteString(`}}}`)
	payload := []byte(sb.String())
	if len(payload) < 3_500_000 {
		t.Fatalf("expected >3.5 MiB test payload, got %d", len(payload))
	}
	start := time.Now()
	doc, ok := FormatWave3FinanceJSONDoc("sec_xbrl_frames_json", payload, nil, "https://data.sec.gov/api/xbrl/companyfacts/CIK0000320193.json")
	elapsed := time.Since(start)
	if !ok || doc == nil || len(doc.Records) != 25 || doc.Truncated == nil || !*doc.Truncated {
		t.Fatalf("sec_xbrl_frames_json streaming companyfacts failed: ok=%v doc=%+v", ok, doc)
	}
	if !strings.Contains(doc.Title, "Apple Inc.") || !strings.Contains(doc.Markdown, "320193") || !strings.Contains(doc.Markdown, "Concept000") {
		t.Fatalf("unexpected streaming companyfacts doc: title=%q md=\n%s", doc.Title, doc.Markdown)
	}
	if budget := 25 * time.Millisecond * time.Duration(extractRaceSlowdown); elapsed > budget {
		t.Fatalf("sec_xbrl_frames_json 3.86 MiB streaming exceeded %v budget: %v", budget, elapsed)
	}
}
