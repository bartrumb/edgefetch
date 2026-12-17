package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

func wave3GTINResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3GTINManifestsAndRouting(t *testing.T) {
	catQIDs := []string{
		"gs1-us-datahub",
		"open-icecat",
		"upcitemdb-barcodelookup",
		"open-product-wikidata-gtin",
		"energy-star",
		"fcc-test-report",
		"prop65-warnings",
	}

	expectedCats := map[string]string{
		"gs1-us-datahub":             "commerce-social",
		"open-icecat":                "commerce-social",
		"upcitemdb-barcodelookup":    "commerce-social",
		"open-product-wikidata-gtin": "commerce-social",
		"energy-star":                "public-records",
		"fcc-test-report":            "public-records",
		"prop65-warnings":            "public-records",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)

	for _, id := range catQIDs {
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
		if m.Category != expectedCats[id] {
			t.Fatalf("%s.yaml category mismatch: got %q want %q", id, m.Category, expectedCats[id])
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

	// Disjointness from existing related manifests (wikidata-openlibrary, fcc-id, fcc-uls, fcc-ecfs, opendatasoft, socrata, openfoodfacts)
	for _, existingID := range []string{"wikidata-openlibrary", "fcc-id", "fcc-uls", "fcc-ecfs", "opendatasoft", "socrata", "openfoodfacts"} {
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
				t.Fatalf("Cat Q %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}
	for _, forbidden := range []string{"wikidata.org", "www.wikidata.org", "pod.opendatasoft.com", "fccid.io", "www.fccid.io", "opendata.fcc.gov"} {
		if owner, exists := claimedDomains[forbidden]; exists {
			t.Fatalf("Cat Q %s must NOT claim colliding/defunct domain %q", owner, forbidden)
		}
	}

	// #368 gs1-us-datahub
	gs1 := byID["gs1-us-datahub"]
	if tmGS1, okGS1 := wave3GTINResolveManifest(t, gs1, "https://api.gs1us.org/gtins/0012000161155"); !okGS1 || tmGS1.route.DSLV2 == nil || tmGS1.route.Twin.AuthMode != "key" { // gitleaks:allow
		t.Fatalf("gs1-us-datahub route failed: ok=%v tm=%+v", okGS1, tmGS1)
	}

	// #369 open-icecat: strict GTIN lengths (8, 12, 13, 14) accepted; 9/10/11-digit, ASIN, SKU rejected
	ice := byID["open-icecat"]
	for _, validGTIN := range []string{"12345678", "012000161155", "8710103792772", "00012000161155"} {
		u := "https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=" + validGTIN
		// DSL v2 batch 17: the twin runs its dslV2 spec instead of legacy/open_icecat_json.
		if tm, ok := wave3GTINResolveManifest(t, ice, u); !ok || tm.route.DSLV2 == nil || tm.route.Twin.AuthMode != "pub" {
			t.Fatalf("open-icecat valid GTIN %q failed: ok=%v", validGTIN, ok)
		}
	}
	for _, invalidGTIN := range []string{"B08N5WRWNW", "1234567", "123456789", "1234567890", "12345678901", "SKU-12345678", "0xdeadbeef12"} {
		u := "https://live.icecat.biz/api?shopname=openicecat-live&lang=en&GTIN=" + invalidGTIN
		if tm, ok := wave3GTINResolveManifest(t, ice, u); ok || tm != nil {
			t.Fatalf("open-icecat must reject invalid GTIN %q, got %+v", invalidGTIN, tm)
		}
	}

	// #370 upcitemdb-barcodelookup: trial=pub, v1=key, barcodelookup=key, strict GTIN
	upc := byID["upcitemdb-barcodelookup"]
	if tmTrial, okTrial := wave3GTINResolveManifest(t, upc, "https://api.upcitemdb.com/prod/trial/lookup?upc=012000161155"); !okTrial || tmTrial.route.Twin.AuthMode != "pub" || tmTrial.route.DSLV2 == nil {
		t.Fatalf("upcitemdb trial failed: ok=%v tm=%+v", okTrial, tmTrial)
	}
	if tmV1, okV1 := wave3GTINResolveManifest(t, upc, "https://api.upcitemdb.com/prod/v1/lookup?upc=012000161155"); !okV1 || tmV1.route.DSLV2 == nil || tmV1.route.Twin.AuthMode != "key" { // gitleaks:allow
		t.Fatalf("upcitemdb v1 failed: ok=%v tm=%+v", okV1, tmV1)
	}
	if tmBL, okBL := wave3GTINResolveManifest(t, upc, "https://api.barcodelookup.com/v3/products?barcode=012000161155"); !okBL || tmBL.route.DSLV2 == nil || tmBL.route.Twin.AuthMode != "key" { // gitleaks:allow
		t.Fatalf("barcodelookup v3 failed: ok=%v tm=%+v", okBL, tmBL)
	}
	if tmBad, okBad := wave3GTINResolveManifest(t, upc, "https://api.upcitemdb.com/prod/trial/lookup?upc=0140328726"); okBad || tmBad != nil {
		t.Fatalf("upcitemdb must reject 10-digit code: %+v", tmBad)
	}

	// #371 open-product-wikidata-gtin
	opw := byID["open-product-wikidata-gtin"]
	if tmOG, okOG := wave3GTINResolveManifest(t, opw, "https://opengtindb.org/?ean=4006381333931&cmd=query&queryid=400000000"); !okOG || tmOG.route.DSLV2 == nil {
		t.Fatalf("opengtindb route failed: ok=%v tm=%+v", okOG, tmOG)
	}
	if tmWD, okWD := wave3GTINResolveManifest(t, opw, "https://query.wikidata.org/sparql?query=SELECT"); !okWD || tmWD.route.DSLV2 == nil {
		t.Fatalf("query.wikidata.org/sparql route failed: ok=%v tm=%+v", okWD, tmWD)
	}

	// #372 energy-star
	es := byID["energy-star"]
	if tmES1, okES1 := wave3GTINResolveManifest(t, es, "https://data.energystar.gov/resource/7p2p-wkbf.json?$limit=2"); !okES1 || tmES1.route.DSLV2 == nil {
		t.Fatalf("energy-star resource route failed: ok=%v tm=%+v", okES1, tmES1)
	}
	if tmES2, okES2 := wave3GTINResolveManifest(t, es, "https://data.energystar.gov/d/7p2p-wkbf"); !okES2 || tmES2.FetchURL != "https://data.energystar.gov/api/views/7p2p-wkbf.json" {
		t.Fatalf("energy-star /d/<4x4> route failed: ok=%v tm=%+v", okES2, tmES2)
	}

	// fcc-id enrichment manifest check
	fccRaw, err := os.ReadFile(resolveManifestPath("fcc-id"))
	if err != nil {
		t.Fatalf("read fcc-id.yaml: %v", err)
	}
	fccM, err := ParseDeclarativeYAMLManifest(fccRaw)
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(fcc-id.yaml): %v", err)
	}
	if len(fccM.HTMLRoutes) != 1 || fccM.HTMLRoutes[0].DSLV2 == nil {
		t.Fatalf("fcc-id.yaml must declare one dslV2 htmlRoute, got %+v", fccM.HTMLRoutes)
	}
}

// wave3GTINTableCodeForTest reads one barcode cell of a UPCitemdb page through the adapter's dslV2 route.
func wave3GTINTableCodeForTest(cell string) string {
	page := `<html><head><title>Lamp</title><meta name="description" content="A lamp."></head><body><table class="detail-list"><tr><td>UPC-A:</td><td>` + cell + `</td></tr></table></body></html>`
	res := ApplyAdapterDSLV2HTML("upcitemdb-barcodelookup", page, "https://www.upcitemdb.com/upc/012000161155")
	if res == nil {
		return ""
	}
	gtin, _ := res.Records[0]["gtin"].(string)
	return gtin
}

func TestStrictGTINValidationAndRejections(t *testing.T) {
	validCases := []string{
		"40112002",       // GTIN-8
		"012000161155",   // GTIN-12 (UPC-A)
		"4006381333931",  // GTIN-13 (EAN-13)
		"00012000161155", // GTIN-14
	}
	for _, g := range validCases {
		if got := NormalizeStrictGTIN(g); got != g {
			t.Fatalf("expected valid GTIN %q, got %q", g, got)
		}
	}

	invalidCases := []string{
		"",
		"B08N5WRWNW",     // ASIN
		"SKU-12345678",   // SKU
		"0xdeadbeef1234", // hex
		"1234567",        // 7 digits
		"123456789",      // 9 digits
		"0140328726",     // 10 digits / ISBN-10
		"12345678901",    // 11 digits
		"123456789012345",
		"0-14-032872-X", // ISBN-10 with X
	}
	for _, bad := range invalidCases {
		if got := NormalizeStrictGTIN(bad); got != "" {
			t.Fatalf("expected strict GTIN rejection for %q, got %q", bad, got)
		}
		if got := wave3GTINTableCodeForTest(bad); got != "" {
			t.Fatalf("expected formatted strict GTIN rejection for %q, got %q", bad, got)
		}
	}
	if got := wave3GTINTableCodeForTest("0 12000 16115 5"); got != "012000161155" {
		t.Fatalf("expected formatted UPC-A '0 12000 16115 5' -> '012000161155', got %q", got)
	}
	if got := wave3GTINTableCodeForTest("0-14-032872-6"); got != "" {
		t.Fatalf("expected 10-digit hyphenated ISBN-10 rejected, got %q", got)
	}

	// Ensure invalid GTINs inside JSON payloads are omitted from records & markdown
	gs1Bad := []byte(`{"gtin":"B08N5WRWNW","companyName":"Acme Corp","gln":"0012000000008"}`)
	gs1Doc, ok := FormatWave3GTINIdentityJSONDoc("gs1_us_json", gs1Bad, nil, "https://api.gs1us.org/gtins/1")
	if !ok || gs1Doc == nil {
		t.Fatal("expected gs1_us_json to format valid companyName/gln while stripping invalid GTIN")
	}
	if _, hasGTIN := gs1Doc.Records[0]["gtin"]; hasGTIN || strings.Contains(gs1Doc.Markdown, "B08N5WRWNW") {
		t.Fatalf("gs1_us_json must omit invalid GTIN B08N5WRWNW: %+v", gs1Doc)
	}
}

func TestWave3GTINIdentityJSONTextAndHTMLModes(t *testing.T) {
	registerWave3GTINIdentityHTMLModes()
	RegisterWave3GTINIdentityHTMLModes()

	expectedHTMLModes := []string{
		"gs1_us_html",
		"open_icecat_html",
		"upcitemdb_barcodelookup_html",
		"open_product_wikidata_html",
		"energy_star_html",
		"fcc_test_report_html",
		"fcc_id_html",
		"prop65_warnings_html",
	}
	for _, hm := range expectedHTMLModes {
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
		if !IsWave3GTINIdentityHTMLMode(hm) {
			t.Fatalf("IsWave3GTINIdentityHTMLMode(%q) = false", hm)
		}
	}

	// #369 Open Icecat error envelopes rejected
	for _, errJSON := range []string{
		`{"StatusCode":14,"Code":404,"Error":"Brand is restricted"}`,
		`{"StatusCode":9,"Code":403,"Error":"app_key is required"}`,
		`{"StatusCode":16,"Code":400,"Message":"GTIN not found"}`,
	} {
		if _, ok := FormatWave3GTINIdentityJSONMode("open_icecat_json", []byte(errJSON), nil, "https://live.icecat.biz/api?GTIN=0194252021453"); ok {
			t.Fatalf("open_icecat_json must reject error envelope %s", errJSON)
		}
	}

	// #370 Barcode Lookup v3 JSON
	blJSON := []byte(`{"products":[{"barcode_number":"012000161155","barcode_formats":"UPC-A 012000161155, EAN-13 0012000161155","title":"LIFEWTR 700mL","brand":"LIFEWTR","mpn":"LW-700","category":"Beverages","stores":[{"name":"Example Store","price":"1.99","currency":"USD","link":"https://example.com/lifewtr"}]}]}`)
	blDoc, okBL := FormatWave3GTINIdentityJSONDoc("barcodelookup_json", blJSON, nil, "https://api.barcodelookup.com/v3/products?barcode=012000161155")
	if !okBL || blDoc == nil || blDoc.Records[0]["gtin"] != "012000161155" || !strings.Contains(blDoc.Markdown, "Example Store") {
		t.Fatalf("barcodelookup_json failed: ok=%v doc=%+v", okBL, blDoc)
	}

	// #370 UPCitemdb HTML table parsing
	upcHTML := `<!doctype html><html><head><title>UPC 012000161155 - LIFEWTR | UPCitemdb</title></head><body><main><h1>LIFEWTR Purified Water</h1><table class="detail-list"><tr><td>UPC-A:</td><td>0 12000 16115 5</td></tr><tr><td>Brand:</td><td>LIFEWTR</td></tr><tr><td>Model:</td><td>700mL</td></tr></table></main></body></html>`
	upcRes := Wave3GTINIdentityRunHTML("upcitemdb_barcodelookup_html", upcHTML, "https://www.upcitemdb.com/upc/012000161155", "upcitemdb-barcodelookup")
	if upcRes == nil || upcRes.Records[0]["gtin"] != "012000161155" || !strings.Contains(upcRes.Markdown, "012000161155") {
		t.Fatalf("upcitemdb_barcodelookup_html failed: %+v", upcRes)
	}

	// #371 Wikidata SPARQL JSON + OpenGTINdb error=1 rejection
	sparqlJSON := []byte(`{"results":{"bindings":[{"item":{"type":"uri","value":"https://www.wikidata.org/entity/Q2813"},"itemLabel":{"type":"literal","value":"Coca-Cola"},"gtin":{"type":"literal","value":"54491472"},"brandLabel":{"type":"literal","value":"The Coca-Cola Company"}}]}}`)
	spDoc, okSP := FormatWave3GTINIdentityJSONDoc("wikidata_gtin_sparql_json", sparqlJSON, nil, "https://query.wikidata.org/sparql")
	if !okSP || spDoc == nil || spDoc.Records[0]["gtin"] != "54491472" {
		t.Fatalf("wikidata_gtin_sparql_json failed: ok=%v doc=%+v", okSP, spDoc)
	}
	if _, okEmptySP := FormatWave3GTINIdentityJSONMode("wikidata_gtin_sparql_json", []byte(`{"results":{"bindings":[]}}`), nil, "https://query.wikidata.org/sparql"); okEmptySP {
		t.Fatal("wikidata_gtin_sparql_json must reject empty bindings")
	}
	if _, okOGErr := FormatWave3GTINIdentityTextMode("opengtindb_text", "error=1\n---\n", nil, "https://opengtindb.org/?ean=4006381333931&cmd=query"); okOGErr {
		t.Fatal("opengtindb_text must reject error=1")
	}

	// #372 ENERGY STAR /api/views/*.json (dsl: 2) + unhydrated SPA rejection
	esRawMan, errESM := os.ReadFile(resolveManifestPath("energy-star"))
	if errESM != nil {
		t.Fatalf("read energy-star manifest: %v", errESM)
	}
	esMan, errESP := ParseDeclarativeYAMLManifest(esRawMan)
	if errESP != nil {
		t.Fatalf("parse energy-star manifest: %v", errESP)
	}
	esViewURL := "https://data.energystar.gov/api/views/7p2p-wkbf.json"
	esViewJSON := `{"id":"7p2p-wkbf","name":"ENERGY STAR Certified Commercial Refrigerators","attribution":"US EPA","category":"Products","description":"Certified commercial refrigerators.","columns":[{"fieldName":":@computed_region","name":"Region","dataTypeName":"number"},{"fieldName":"pd_id","name":"PD ID","dataTypeName":"text"},{"fieldName":"brand_name","name":"Brand","dataTypeName":"text"}]}`
	esViewDoc, okESV := FormatTwinOnManifest(esMan, esViewURL, esViewJSON, esViewURL)
	if !okESV || esViewDoc == nil || !strings.Contains(esViewDoc.Markdown, "pd_id") || strings.Contains(esViewDoc.Markdown, ":@computed_region") {
		t.Fatalf("energy-star dsl:2 view failed: ok=%v doc=%+v", okESV, esViewDoc)
	}
	esUnhydrated := `<!doctype html><html><head><title>ENERGY STAR Product Finder</title></head><body><div id="main" data-basepath="/productfinder/productfinder/api" data-environment="PRODUCTION"></div></body></html>`
	if resESNeg := Wave3GTINIdentityRunHTML("energy_star_html", esUnhydrated, "https://www.energystar.gov/productfinder/product/certified-residential-refrigerators/details/2406498", "energy-star"); resESNeg != nil {
		t.Fatalf("energy_star_html must reject unhydrated ProductFinder SPA shell, got %+v", resESNeg)
	}

	// #373 fcc_id_html compatibility (F23.4 + F23.T2.5 empty table + exhibit links excluding ViewExhibitReport.cfm)
	fccEmptyTable := `<!doctype html><html><head><title>FCC ID ABC-123</title></head><body><main><h1>FCC ID ABC-123</h1><table><tbody></tbody></table></main></body></html>`
	resFccEmpty := Wave3GTINIdentityRunHTML("fcc_id_html", fccEmptyTable, "https://fccid.io/ABC-123/empty-table", "fcc-id")
	if resFccEmpty == nil || !strings.Contains(resFccEmpty.Markdown, "FCC ID ABC-123") {
		t.Fatalf("fcc_id_html F23.T2.5 empty table must succeed: %+v", resFccEmpty)
	}
	fccFull := `<!doctype html><html><head><title>FCC ID BCG-E3542A</title></head><body><main><h1>FCC ID BCG-E3542A</h1><p>Grantee: Apple Inc.</p><table><tr><th>Frequency Range</th><td>2402 - 2480 MHz</td></tr></table><a href="/BCG-E3542A/User-Manual/User-Manual-654321.pdf">User Manual PDF</a><a href="/BCG-E3542A/ViewExhibitReport.cfm?id=99">Disallowed Report</a></main></body></html>`
	resFccFull := Wave3GTINIdentityRunHTML("fcc_id_html", fccFull, "https://fccid.io/BCG-E3542A", "fcc-id")
	if resFccFull == nil || !strings.Contains(resFccFull.Markdown, "2402 - 2480 MHz") || len(resFccFull.Links) != 1 || !strings.Contains(resFccFull.Links[0], "User-Manual-654321.pdf") {
		t.Fatalf("fcc_id_html exhibit extraction failed: %+v", resFccFull)
	}

	// #374 prop65-warnings Incapsula WAF shell rejection + OEHHA table extraction
	incapsulaShell := `<html><head><META NAME="robots" CONTENT="noindex,nofollow"><script src="/_Incapsula_Resource?SWJIYLWA=719d34d31c8e3a6e6fffd425f7e032f3"></script></head><body> </body></html>`
	if resInc := Wave3GTINIdentityRunHTML("prop65_warnings_html", incapsulaShell, "https://oehha.ca.gov/proposition-65/proposition-65-list", "prop65-warnings"); resInc != nil {
		t.Fatalf("prop65_warnings_html must reject Incapsula WAF shell, got %+v", resInc)
	}
	oehhaTableHTML := `<!doctype html><html><head><title>The Proposition 65 List - OEHHA</title></head><body><main><h1>The Proposition 65 List</h1><table><tr><th>Chemical</th><th>Type of Toxicity</th><th>Listing Mechanism</th><th>CAS No.</th><th>Date Listed</th></tr><tr><td>Acrylamide</td><td>cancer, developmental, male</td><td>AB</td><td>79-06-1</td><td>1990-01-01</td></tr></table></main></body></html>`
	resOEHHA := Wave3GTINIdentityRunHTML("prop65_warnings_html", oehhaTableHTML, "https://oehha.ca.gov/proposition-65/proposition-65-list", "prop65-warnings")
	if resOEHHA == nil || len(resOEHHA.Records) != 1 || resOEHHA.Records[0]["casNumber"] != "79-06-1" {
		t.Fatalf("prop65_warnings_html OEHHA table failed: %+v", resOEHHA)
	}
}

func wave3GTINRunRouteForTest(m *DeclarativeAdapterManifest, page, pageURL, id string) *DeclarativePostFetchResult {
	if m.HTMLRoutes[0].DSLV2 != nil {
		return ApplyAdapterDSLV2HTML(id, page, pageURL)
	}
	return Wave3GTINIdentityRunHTML(m.HTMLRoutes[0].EffectiveMode(), page, pageURL, id)
}

type wave3GTINFixture struct {
	AdapterID              string   `json:"adapterId"`
	Mode                   string   `json:"mode"`
	InputURL               string   `json:"inputUrl"`
	ExpectedFetchURL       string   `json:"expectedFetchUrl"`
	MockPayload            string   `json:"mockPayload"`
	ExpectTitleIncludes    string   `json:"expectTitleIncludes"`
	ExpectMarkdownIncludes []string `json:"expectMarkdownIncludes"`
	NegativeCases          []struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	} `json:"negativeCases"`
}

func TestWave3GTINFixturesGoldenAndNegative(t *testing.T) {
	catQIDs := []string{
		"gs1-us-datahub",
		"open-icecat",
		"upcitemdb-barcodelookup",
		"open-product-wikidata-gtin",
		"energy-star",
		"fcc-test-report",
		"prop65-warnings",
	}
	for _, id := range catQIDs {
		rawFx, err := os.ReadFile(resolveAdapterFixturePath(id))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", id, err)
		}
		var fx wave3GTINFixture
		if err := json.Unmarshal(rawFx, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s.json: %v", id, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("fixture %s.json adapterId=%q", id, fx.AdapterID)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("fixture %s.json must have >= 4 negativeCases, got %d", id, len(fx.NegativeCases))
		}

		rawMan, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(rawMan)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", id, err)
		}

		if fx.Mode == "twin" {
			tm, ok := wave3GTINResolveManifest(t, m, fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("%s: expected twin match for %q", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: expectedFetchUrl=%q got %q", id, fx.ExpectedFetchURL, tm.FetchURL)
			}
			var doc *DeclarativeFormattedDoc
			var okDoc bool
			if tm.route.DSLV2 != nil {
				doc, okDoc = FormatTwinOnManifest(m, fx.InputURL, fx.MockPayload, fx.InputURL)
			} else if tm.ExtractMode() != "" {
				doc, okDoc = FormatWave3GTINIdentityJSONDoc(tm.ExtractMode(), []byte(fx.MockPayload), tm.params, fx.InputURL)
			} else if tm.RouteExtractTextMode() != "" {
				doc, okDoc = FormatWave3GTINIdentityTextDoc(tm.RouteExtractTextMode(), fx.MockPayload, tm.params, fx.InputURL)
			}
			if !okDoc || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
				t.Fatalf("%s: golden twin format failed", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q:\n%s", id, needle, doc.Markdown)
				}
			}
		} else {
			if len(m.HTMLRoutes) == 0 {
				t.Fatalf("%s: expected htmlRoutes", id)
			}
			res := wave3GTINRunRouteForTest(m, fx.MockPayload, fx.InputURL, id)
			if res == nil || strings.TrimSpace(res.Markdown) == "" {
				t.Fatalf("%s: golden HTML extraction returned nil/empty", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q:\n%s", id, needle, res.Markdown)
				}
			}
		}

		for _, nc := range fx.NegativeCases {
			ncURL := nc.InputURL
			if ncURL == "" {
				ncURL = fx.InputURL
			}
			if nc.FinalURL != "" {
				ncURL = nc.FinalURL
			}
			if tm, ok := wave3GTINResolveManifest(t, m, ncURL); ok && tm != nil {
				if tm.route.DSLV2 != nil {
					if _, negOK := FormatTwinOnManifest(m, ncURL, nc.Payload, ncURL); negOK {
						t.Fatalf("%s negativeCase %q must NOT succeed in dsl:2 formatter", id, nc.Name)
					}
				} else if tm.ExtractMode() != "" {
					if _, negOK := FormatWave3GTINIdentityJSONDoc(tm.ExtractMode(), []byte(nc.Payload), tm.params, ncURL); negOK {
						t.Fatalf("%s negativeCase %q must NOT succeed in JSON formatter", id, nc.Name)
					}
				} else if tm.RouteExtractTextMode() != "" {
					if _, negOK := FormatWave3GTINIdentityTextDoc(tm.RouteExtractTextMode(), nc.Payload, tm.params, ncURL); negOK {
						t.Fatalf("%s negativeCase %q must NOT succeed in text formatter", id, nc.Name)
					}
				}
			}
			if len(m.HTMLRoutes) > 0 {
				if resNeg := wave3GTINRunRouteForTest(m, nc.Payload, ncURL, id); resNeg != nil {
					t.Fatalf("%s negativeCase %q must NOT succeed in HTML extractor, got %+v", id, nc.Name, resNeg)
				}
			}
		}
	}
}

func TestWave3GTINR7MarkdownHardening(t *testing.T) {
	registerWave3GTINIdentityHTMLModes()
	reInjectedHeading := regexp.MustCompile(`(?m)^#{1,6}[ \t]+.*(?:Injected|Pwned|EvilHeading)`)

	// 1. fcc_id_html (both direct and via ApplyDeclarativeHTMLExtractor)
	fccHTML := `<!doctype html><html><head><title>FCC [Phish](https://evil.example/dom)</title></head><body><main><h1>FCC [Phish](https://evil.example/dom)</h1><p>Details [Phish](https://evil.example/p) for device testing.</p><p># InjectedHeading details [Phish](https://evil.example/p2)</p><table><tr><th>Key [Phish](https://evil.example/th)</th><td>Val [Phish](https://evil.example/td)</td></tr></table><a href="/BCG-E3542A/Report.pdf">[Phish](https://evil.example/ex)Test Report</a></main></body></html>`
	fccDoc, okFcc := ApplyDeclarativeHTMLExtractor(fccHTML, "https://fccid.io/BCG-E3542A", "", nil)
	if !okFcc || fccDoc == nil {
		t.Fatal("expected ApplyDeclarativeHTMLExtractor(fcc_id_html) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(fccDoc.Markdown) || strings.Contains(fccDoc.Markdown, "[Phish](") || !strings.Contains(fccDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("fcc_id_html leaked unescaped clickable link in Markdown:\n%s", fccDoc.Markdown)
	}
	if reInjectedHeading.MatchString(fccDoc.Markdown) {
		t.Fatalf("fcc_id_html allowed injected ATX heading:\n%s", fccDoc.Markdown)
	}
	if !strings.Contains(fccDoc.Title, "[Phish]") {
		t.Fatalf("fcc_id_html Title must remain unescaped plain text, got %q", fccDoc.Title)
	}

	// 2. open_icecat_json (Title, Brand, BrandPartCode backtick sanitization, FeaturesGroups)
	icePayload := []byte(`{
		"StatusCode": 0,
		"msg": "OK",
		"data": {
			"GeneralInfo": {
				"IcecatId": "12345",
				"Title": "Monitor [Phish](https://evil.example/ice)",
				"Brand": "Acme [Phish](https://evil.example/icebrand)",
				"BrandPartCode": "M` + "`bad`" + `",
				"GTIN": ["012000161155"],
				"Category": {"Name": {"Value": "Displays [Phish](https://evil.example/icecat)"}},
				"SummaryDescription": {"LongSummaryDescription": "Summary [Phish](https://evil.example/icesum)"}
			},
			"FeaturesGroups": [{
				"FeatureGroup": {"Name": {"Value": "Group [Phish](https://evil.example/icegrp)"}},
				"Features": [{
					"Feature": {"Name": {"Value": "Feat [Phish](https://evil.example/icefeat)"}},
					"PresentationValue": "Val [Phish](https://evil.example/iceval)"
				}]
			}]
		}
	}`)
	iceDoc, okIce := FormatWave3GTINIdentityJSONDoc("open_icecat_json", icePayload, nil, "https://live.icecat.biz/api?GTIN=012000161155")
	if !okIce || iceDoc == nil {
		t.Fatal("expected FormatWave3GTINIdentityJSONDoc(open_icecat_json) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(iceDoc.Markdown) || strings.Contains(iceDoc.Markdown, "[Phish](") || !strings.Contains(iceDoc.Markdown, `\[Phish\]`) {
		t.Fatalf("open_icecat_json leaked unescaped clickable link in Markdown:\n%s", iceDoc.Markdown)
	}
	if !strings.Contains(iceDoc.Markdown, "`M'bad'`") {
		t.Fatalf("open_icecat_json must sanitize backticks in BrandPartCode inline code span:\n%s", iceDoc.Markdown)
	}
	if !strings.Contains(iceDoc.Title, "[Phish]") {
		t.Fatalf("open_icecat_json Title must remain unescaped plain text, got %q", iceDoc.Title)
	}

	// 3. prop65_warnings_html (h1, th, td, dl, multi-p)
	p65HTML := `<!doctype html><html><head><title>Prop 65 [Phish](https://evil.example/p65)</title></head><body><main><h1>Prop 65 [Phish](https://evil.example/p65)</h1><dl><dt>Endpoint [Phish](https://evil.example/p65dt)</dt><dd>Toxicity [Phish](https://evil.example/p65dd)</dd></dl><table><tr><th>Chemical [Phish](https://evil.example/p65th)</th><th>CAS No.</th></tr><tr><td>Lead [Phish](https://evil.example/p65td)</td><td>7439-92-1</td></tr></table><p>Proposition 65 warning details for test item.</p><p># InjectedHeading [Phish](https://evil.example/p65p)</p></main></body></html>`
	p65Res := Wave3GTINIdentityRunHTML("prop65_warnings_html", p65HTML, "https://oehha.ca.gov/proposition-65/chemicals/lead", "prop65-warnings")
	if p65Res == nil {
		t.Fatal("expected Wave3GTINIdentityRunHTML(prop65_warnings_html) to succeed")
	}
	if hasUnescapedClickableEvilLinkR10(p65Res.Markdown) || strings.Contains(p65Res.Markdown, "[Phish](") || !strings.Contains(p65Res.Markdown, `\[Phish\]`) {
		t.Fatalf("prop65_warnings_html leaked unescaped clickable link in Markdown:\n%s", p65Res.Markdown)
	}
	if reInjectedHeading.MatchString(p65Res.Markdown) {
		t.Fatalf("prop65_warnings_html allowed injected ATX heading:\n%s", p65Res.Markdown)
	}
	if !strings.Contains(p65Res.Title, "[Phish]") {
		t.Fatalf("prop65_warnings_html Title must remain unescaped plain text, got %q", p65Res.Title)
	}
}
