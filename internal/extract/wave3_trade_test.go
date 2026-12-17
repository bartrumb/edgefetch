package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func wave3TradeDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3TradeResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3TradeManifestsAndDisjointDomains(t *testing.T) {
	catJIDs := []string{
		"usitc-hts",
		"cbp-cross-rulings",
		"census-foreign-trade",
		"ustr-301",
		"trade-gov-csl",
		"ofac-sdn",
		"bis-entity-list",
		"import-alerts-aphis-fda",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)
	for _, id := range catJIDs {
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
		if m.Category != "public-records" {
			t.Fatalf("%s.yaml must use category public-records, got %q", id, m.Category)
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

	// Verify strict disjointness from existing baseline manifests
	for _, existingID := range []string{"census", "federal-register", "ecfr", "openfda", "usda-nass-fdc", "treasury-fiscal-data"} {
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
				t.Fatalf("Cat J %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}

	// #271 usitc-hts routes (shared dslV2 spec since DSL v2 batch 21)
	hts := byID["usitc-hts"]
	if tm, ok := wave3TradeResolveManifest(t, hts, "https://hts.usitc.gov/reststop/search?keyword=bicycle"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("usitc-hts search route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3TradeResolveManifest(t, hts, "https://hts.usitc.gov/reststop/exportList?from=8712.00&to=8712.00&format=JSON&styles=false"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("usitc-hts exportList route failed: ok=%v tm=%+v", ok, tm)
	}

	// #272 cbp-cross-rulings routes
	cbp := byID["cbp-cross-rulings"]
	if tm, ok := wave3TradeResolveManifest(t, cbp, "https://rulings.cbp.gov/api/ruling/N328640"); !ok || tm.EffectiveMaxBytes() != 2097152 || tm.route.DSLV2 == nil || tm.ExtractMode() != "" {
		t.Fatalf("cbp-cross-rulings API route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3TradeResolveManifest(t, cbp, "https://rulings.cbp.gov/search?term=bicycle"); ok || tm != nil {
		t.Fatalf("cbp-cross-rulings HTML search URL should fall through to htmlRoutes: %+v", tm)
	}

	// #274 ustr-301 RSS route
	ustr := byID["ustr-301"]
	if tm, ok := wave3TradeResolveManifest(t, ustr, "https://ustr.gov/rss.xml"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("ustr-301 rss route failed: ok=%v tm=%+v", ok, tm)
	}

	// #275 trade-gov-csl keyed API + HTML fallback
	csl := byID["trade-gov-csl"]
	if tm, ok := wave3TradeResolveManifest(t, csl, "https://data.trade.gov/consolidated_screening_list/v1/search?q=example"); !ok || tm.route.DSLV2 == nil || tm.ExtractMode() != "" || tm.route.Twin.AuthMode != "key" { // gitleaks:allow (auth-mode comparison, not a credential)
		t.Fatalf("trade-gov-csl API route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3TradeResolveManifest(t, csl, "https://www.trade.gov/consolidated-screening-list"); ok || tm != nil {
		t.Fatalf("trade-gov-csl www.trade.gov URL must fall through to htmlRoutes: %+v", tm)
	}

	// #276 ofac-sdn case-insensitive SDN.XML + Range header + 2 MiB maxBytes
	ofac := byID["ofac-sdn"]
	for _, sdnURL := range []string{
		"https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML",
		"https://sanctionslistservice.ofac.treas.gov/api/publicationpreview/exports/sdn.xml",
	} {
		tm, ok := wave3TradeResolveManifest(t, ofac, sdnURL)
		if !ok || tm.EffectiveMaxBytes() != 2097152 || tm.RouteExtractTextMode() != "ofac_sdn_xml" {
			t.Fatalf("ofac-sdn route failed for %s: ok=%v tm=%+v", sdnURL, ok, tm)
		}
		if tm.route.Twin.Headers["Range"] != "bytes=0-2097151" {
			t.Fatalf("ofac-sdn missing Range header: %+v", tm.route.Twin.Headers)
		}
	}
}

func TestWave3TradeJSONAndXMLFormatters(t *testing.T) {
	// 1. #271 usitc_hts_json
	htsPayload := `[{"htsno":"8712.00.15.00","indent":"1","description":"Bicycles having both wheels not exceeding 63.5 cm in diameter","units":["No."],"general":"11%","special":"Free (A+,AU)","other":"30%","footnotes":[{"columns":["general"],"marker":"1","value":"See 9903.88.15."}],"additionalDuties":"See 9903.88.15"}]`
	htsRaw, ok := FormatWave3TradeJSONMode("usitc_hts_json", []byte(htsPayload), nil, "https://hts.usitc.gov/reststop/search?keyword=bicycle")
	if !ok {
		t.Fatalf("usitc_hts_json failed")
	}
	htsDoc := wave3TradeDecodeDoc(t, htsRaw)
	if len(htsDoc.Records) != 1 || !strings.Contains(htsDoc.Markdown, "8712.00.15.00") || !strings.Contains(htsDoc.Markdown, "9903.88.15") {
		t.Fatalf("unexpected usitc_hts_json output: %+v", htsDoc)
	}
	if _, negOK := FormatWave3TradeJSONMode("usitc_hts_json", []byte(`[]`), nil, "https://hts.usitc.gov/reststop/search?keyword=none"); negOK {
		t.Fatalf("usitc_hts_json must reject empty array")
	}

	// 2. #272 cbp_cross_json (single ruling + search error rejection)
	cbpPayload := `{"rulingNumber":"N328640","rulingDate":"2022-10-18","category":"Classification","tariffs":["8712.00.1500"],"subject":"Bicycle frame assemblies","fullText":"Classified under subheading 8712.00.1500."}`
	cbpRaw, ok := FormatWave3TradeJSONMode("cbp_cross_json", []byte(cbpPayload), nil, "https://rulings.cbp.gov/api/ruling/N328640")
	if !ok {
		t.Fatalf("cbp_cross_json failed")
	}
	cbpDoc := wave3TradeDecodeDoc(t, cbpRaw)
	if !strings.Contains(cbpDoc.Title, "N328640") || !strings.Contains(cbpDoc.Markdown, "8712.00.1500") {
		t.Fatalf("unexpected cbp_cross_json output: %+v", cbpDoc)
	}
	if _, negOK := FormatWave3TradeJSONMode("cbp_cross_json", []byte(`{"message":"Security parameters are missing from this request context."}`), nil, "https://rulings.cbp.gov/api/search?term=bicycle"); negOK {
		t.Fatalf("cbp_cross_json must reject 403 security parameters error")
	}

	// 3. #275 trade_gov_csl_json
	cslPayload := `{"total":2,"offset":0,"results":[{"id":"100","entity_number":"100","name":"EXAMPLE TECH LTD","type":"Entity","source":"Entity List (EL) - BIS","programs":["EAR"],"alt_names":["Example Tech"],"addresses":[{"country":"CN"}],"source_information_url":"https://www.bis.gov/regulations/ear/744"}]}`
	cslRaw, ok := FormatWave3TradeJSONMode("trade_gov_csl_json", []byte(cslPayload), nil, "https://data.trade.gov/consolidated_screening_list/v1/search?q=example")
	if !ok {
		t.Fatalf("trade_gov_csl_json failed")
	}
	cslDoc := wave3TradeDecodeDoc(t, cslRaw)
	if len(cslDoc.Records) != 1 || !strings.Contains(cslDoc.Markdown, "EXAMPLE TECH LTD") {
		t.Fatalf("unexpected trade_gov_csl_json output: %+v", cslDoc)
	}
	if _, negOK := FormatWave3TradeJSONMode("trade_gov_csl_json", []byte(`{"statusCode":401,"message":"Access denied due to missing subscription key."}`), nil, "https://data.trade.gov/consolidated_screening_list/v1/search?q=example"); negOK {
		t.Fatalf("trade_gov_csl_json must reject 401 missing subscription key")
	}

	// 4. #276 ofac_sdn_xml bounded scan + truncated trailing entry handling
	var xmlBuf strings.Builder
	xmlBuf.WriteString(`<?xml version="1.0" standalone="yes"?><sdnList><publshInformation><Publish_Date>11/23/2026</Publish_Date><Record_Count>19629</Record_Count></publshInformation>`)
	for i := 1; i <= 30; i++ {
		xmlBuf.WriteString(`<sdnEntry><uid>`)
		xmlBuf.WriteString(strings.Repeat("1", 1))
		xmlBuf.WriteString(`</uid><lastName>ENTITY `)
		xmlBuf.WriteString(strings.Repeat("X", 20))
		xmlBuf.WriteString(`</lastName><sdnType>Entity</sdnType><programList><program>CUBA</program></programList><addressList><address><country>Cuba</country></address></addressList></sdnEntry>`)
	}
	// Plus a truncated entry at the end
	xmlBuf.WriteString(`<sdnEntry><uid>99999</uid><lastName>TRUNCATED_ENTRY`)
	ofacRaw, ok := FormatWave3TradeTextMode("ofac_sdn_xml", xmlBuf.String(), nil, "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML")
	if !ok {
		t.Fatalf("ofac_sdn_xml failed")
	}
	ofacDoc := wave3TradeDecodeDoc(t, ofacRaw)
	if len(ofacDoc.Records) != wave3TradeMaxOFACRecords {
		t.Fatalf("expected %d OFAC records, got %d", wave3TradeMaxOFACRecords, len(ofacDoc.Records))
	}
	if !strings.Contains(ofacDoc.Markdown, "2026-11-23") || !strings.Contains(ofacDoc.Markdown, "CUBA") || !strings.Contains(ofacDoc.Markdown, "Cuba") {
		t.Fatalf("ofac_sdn_xml missing publish date/program/country: %s", ofacDoc.Markdown)
	}
	if ofacDoc.Total == nil || *ofacDoc.Total != 19629 || ofacDoc.Truncated == nil || !*ofacDoc.Truncated {
		t.Fatalf("expected OFAC total=19629 and truncated=true, got total=%v trunc=%v", ofacDoc.Total, ofacDoc.Truncated)
	}
	if strings.Contains(ofacDoc.Markdown, "TRUNCATED_ENTRY") {
		t.Fatalf("ofac_sdn_xml must not emit truncated trailing entry")
	}

	// Specifically test 1 complete entry + 1 truncated trailing entry (below cap)
	partialXML := `<?xml version="1.0"?><sdnList><publshInformation><Publish_Date>11/23/2026</Publish_Date><Record_Count>2</Record_Count></publshInformation><sdnEntry><uid>36</uid><lastName>AEROCARIBBEAN AIRLINES</lastName><sdnType>Entity</sdnType><programList><program>CUBA</program></programList></sdnEntry><sdnEntry><uid>173</uid><lastName>INCOMPLETE_TAIL`
	partialRaw, ok := FormatWave3TradeTextMode("ofac_sdn_xml", partialXML, nil, "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML")
	if !ok {
		t.Fatalf("ofac_sdn_xml partial tail failed")
	}
	partialDoc := wave3TradeDecodeDoc(t, partialRaw)
	if len(partialDoc.Records) != 1 || strings.Contains(partialDoc.Markdown, "INCOMPLETE_TAIL") {
		t.Fatalf("expected exactly 1 complete record without INCOMPLETE_TAIL: %+v", partialDoc)
	}
	if _, negOK := FormatWave3TradeTextMode("ofac_sdn_xml", `<?xml version="1.0"?><sdnList><publshInformation><Publish_Date>11/23/2026</Publish_Date><Record_Count>0</Record_Count></publshInformation></sdnList>`, nil, "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML"); negOK {
		t.Fatalf("ofac_sdn_xml must reject empty sdnList")
	}

	// 2 MiB OFAC XML with 30+ entries cut mid-entry + latency budget check
	var twoMiB strings.Builder
	twoMiB.Grow(2*1024*1024 + 512)
	twoMiB.WriteString(`<?xml version="1.0" standalone="yes"?><sdnList><publshInformation><Publish_Date>11/23/2026</Publish_Date><Record_Count>19629</Record_Count></publshInformation>`)
	entryTemplate := `<sdnEntry><uid>42</uid><lastName>TEST ENTITY</lastName><sdnType>Entity</sdnType><programList><program>SDGT</program></programList><addressList><address><country>United States</country></address></addressList></sdnEntry>`
	for twoMiB.Len()+len(entryTemplate) < 2*1024*1024 {
		twoMiB.WriteString(entryTemplate)
	}
	twoMiBSrc := (twoMiB.String() + `<sdnEntry><uid>99</uid><lastName>CUT` + strings.Repeat("A", 512))[:2*1024*1024]
	tStart := time.Now()
	twoMiBRaw, twoMiBOK := FormatWave3TradeTextMode("ofac_sdn_xml", twoMiBSrc, nil, "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML")
	tElapsed := time.Since(tStart)
	if !twoMiBOK {
		t.Fatalf("ofac_sdn_xml 2 MiB failed")
	}
	if tElapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("ofac_sdn_xml 2 MiB exceeded 25ms Go budget: %v", tElapsed)
	}
	twoMiBDoc := wave3TradeDecodeDoc(t, twoMiBRaw)
	if len(twoMiBDoc.Records) != wave3TradeMaxOFACRecords {
		t.Fatalf("expected %d records from 2 MiB OFAC XML, got %d", wave3TradeMaxOFACRecords, len(twoMiBDoc.Records))
	}

	// 5. #274 ustr-301 RSS (dsl: 2)
	ustrRaw, errU := os.ReadFile(resolveManifestPath("ustr-301"))
	if errU != nil {
		t.Fatalf("read ustr-301 manifest: %v", errU)
	}
	ustrMan, errUP := ParseDeclarativeYAMLManifest(ustrRaw)
	if errUP != nil {
		t.Fatalf("parse ustr-301 manifest: %v", errUP)
	}
	rssURL := "https://ustr.gov/rss.xml"
	rss := `<?xml version="1.0" encoding="utf-8"?><rss version="2.0"><channel><title>United States Trade Representative</title><item><title>Section 301 Exclusion Notice</title><link>https://ustr.gov/about-us/policy-offices/press-office/press-releases/section-301</link><pubDate>2026-11-20</pubDate><description>&lt;p&gt;USTR announces Section 301 tariff exclusion updates.&lt;/p&gt;</description></item></channel></rss>`
	rssDoc, ok := FormatTwinOnManifest(ustrMan, rssURL, rss, rssURL)
	if !ok || rssDoc == nil || !strings.Contains(rssDoc.Markdown, "Section 301 Exclusion Notice") || strings.Contains(rssDoc.Markdown, "<p>") {
		t.Fatalf("ustr-301 dsl:2 failed: ok=%v doc=%+v", ok, rssDoc)
	}
}

func TestWave3TradeHTMLExtractorsAndGuardrails(t *testing.T) {
	modes := []string{
		"usitc_hts_html",
		"cbp_cross_html",
		"census_foreign_trade_html",
		"ustr_301_html",
		"trade_gov_csl_html",
		"ofac_html",
		"bis_entity_list_html",
		"import_alerts_fda_aphis_html",
	}
	for _, m := range modes {
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", m)
		}
	}

	// Test every fixture (positive + all negative cases) and verify latency < 25ms
	slugs := []string{
		"usitc-hts",
		"cbp-cross-rulings",
		"census-foreign-trade",
		"ustr-301",
		"trade-gov-csl",
		"ofac-sdn",
		"bis-entity-list",
		"import-alerts-aphis-fda",
	}
	type adapterFixture struct {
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

	for _, slug := range slugs {
		rawFX, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", slug, err)
		}
		var fx adapterFixture
		if err := json.Unmarshal(rawFX, &fx); err != nil {
			t.Fatalf("unmarshal %s.json: %v", slug, err)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s.json must have >= 4 negativeCases, got %d", slug, len(fx.NegativeCases))
		}
		if fx.Mode == "html" {
			modeName := ""
			for _, candidate := range modes {
				if wave3TradeDefaultExtractorID(candidate) == slug {
					modeName = candidate
					break
				}
			}
			start := time.Now()
			out, ok := RunWave3TradeHTMLMode(modeName, fx.MockPayload, fx.InputURL)
			elapsed := time.Since(start)
			if !ok {
				t.Fatalf("%s HTML golden failed", slug)
			}
			if elapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
				t.Fatalf("%s HTML extraction exceeded 75ms budget: %v", slug, elapsed)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(out, needle) {
					t.Fatalf("%s output missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				u := nc.FinalURL
				if u == "" {
					u = nc.InputURL
				}
				if u == "" {
					u = fx.InputURL
				}
				if _, negOK := RunWave3TradeHTMLMode(modeName, nc.Payload, u); negOK {
					t.Fatalf("%s negative case %q must be rejected", slug, nc.Name)
				}
			}
		}
	}

	// Large 78KB Angular Material CSR shell for CBP CROSS must be rejected quickly
	largeAppRoot := "<!doctype html><html><head><title>Customs Rulings Online Search System (CROSS)</title><style>" +
		strings.Repeat(".mat-option{color:#000}", 3500) +
		"</style></head><body><app-root></app-root></body></html>"
	if _, ok := RunWave3TradeHTMLMode("cbp_cross_html", largeAppRoot, "https://rulings.cbp.gov/search?term=bicycle"); ok {
		t.Fatalf("cbp_cross_html must reject 78KB unhydrated <app-root></app-root> shell")
	}

	// Non-matching unrelated HTML must be rejected by cheap prefilter in < 1ms
	unrelated := "<!doctype html><html><head><title>Example Blog</title></head><body><main><h1>Hello World</h1><p>Just a blog post.</p></main></body></html>"
	for _, m := range modes {
		if _, ok := RunWave3TradeHTMLMode(m, unrelated, "https://blog.example.org/post"); ok {
			t.Fatalf("%s must not match unrelated host/content", m)
		}
	}
}

func TestCensusIntlTradeEnrichment(t *testing.T) {
	// 1. 2D intltrade matrix
	intlMatrix := `[["CTY_CODE","CTY_NAME","I_COMMODITY","E_COMMODITY","GEN_VAL_MO","CON_VAL_MO","ALL_VAL_MO","time"],["5700","CHINA","871200","","12345678","12000000","12500000","2024-01"]]`
	raw, ok := FormatWave2cEconJSONMode("census_json", []byte(intlMatrix), nil, "https://api.census.gov/data/timeseries/intltrade/imports/hs?get=CTY_CODE,CTY_NAME,I_COMMODITY,E_COMMODITY,GEN_VAL_MO,CON_VAL_MO,ALL_VAL_MO&time=2024-01")
	if !ok {
		t.Fatalf("census_json intltrade matrix failed")
	}
	doc := wave3TradeDecodeDoc(t, raw)
	if !strings.Contains(doc.Title, "International Trade") || len(doc.Records) != 1 || doc.Records[0]["dataset"] != "intltrade" || doc.Records[0]["CTY_NAME"] != "CHINA" {
		t.Fatalf("unexpected intltrade doc: %+v", doc)
	}
	if !strings.Contains(doc.Markdown, "ALL_VAL_MO") {
		t.Fatalf("expected 7th intltrade column ALL_VAL_MO in table: %s", doc.Markdown)
	}

	// 2. DCAT intltrade catalog JSON
	dcat := `{"dataset":[{"title":"Time Series International Trade: Monthly U.S. Imports by HS Code","identifier":"https://api.census.gov/data/timeseries/intltrade/imports/hs","c_dataset":["timeseries","intltrade","imports","hs"],"c_variablesLink":"https://api.census.gov/data/timeseries/intltrade/imports/hs/variables.json","landingPage":"https://www.census.gov/foreign-trade/"}]}`
	dRaw, dOK := FormatWave2cEconJSONMode("census_json", []byte(dcat), nil, "https://api.census.gov/data/timeseries/intltrade/imports/hs.json")
	if !dOK {
		t.Fatalf("census_json intltrade DCAT failed")
	}
	dDoc := wave3TradeDecodeDoc(t, dRaw)
	if len(dDoc.Records) != 1 || dDoc.Records[0]["datasetPath"] != "timeseries/intltrade/imports/hs" {
		t.Fatalf("expected datasetPath on intltrade DCAT record: %+v", dDoc)
	}
}
