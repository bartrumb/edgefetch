package extract

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDomRouteCSSHTMLToMdPreferredOverJSONLDAndFallback(t *testing.T) {
	route := DeclarativeHTMLRouteSpec{
		Mode:        "dom",
		JSONLdTypes: []string{"JobPosting"},
		Vars: map[string]DeclarativeHTMLVarSpec{
			"title": {JSONLdPaths: []string{"title"}},
			"body": {
				JSONLdPaths: []string{"description"},
				CSSHTMLToMd: []string{".job-body"},
			},
		},
		RequireVars:   []string{"title", "body"},
		TitleTemplate: "{title}",
		BodyVar:       "body",
	}
	ctx := &htmlExtractContextDeclHTML{
		baseURL: "https://jobs.example.com/posting/1",
		htmlToMD: func(fragment, base string) (string, []string) {
			doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+fragment+"</body></html>", FullExtractOptions{
				BaseURL:         base,
				OnlyMainContent: false,
				IsFragment:      true,
			})
			return doc.Markdown, doc.Links
		},
	}

	// When both CSS container and JSON-LD description exist, cssHtmlToMd must win.
	ctx.rawHTML = `<!doctype html><html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Staff Engineer","description":"<p>JSON-LD fallback text</p>"}</script></head><body><div class="job-body"><p>Rendered <strong>DOM</strong> body</p></div></body></html>`
	res := runDomRouteDeclHTML(route, ctx, nil, "test-dom")
	if res == nil {
		t.Fatal("expected dom route result when cssHtmlToMd matches")
	}
	if !strings.Contains(res.Markdown, "Rendered **DOM** body") {
		t.Fatalf("expected cssHtmlToMd content to win over JSON-LD, got: %q", res.Markdown)
	}

	// When CSS container is absent, markdownFragment must fall back to converting JSON-LD HTML to Markdown.
	ctx.rawHTML = `<!doctype html><html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Staff Engineer","description":"<p>JSON-LD <em>HTML</em> fallback</p>"}</script></head><body><div class="other">Empty</div></body></html>`
	resFallback := runDomRouteDeclHTML(route, ctx, nil, "test-dom")
	if resFallback == nil {
		t.Fatal("expected dom route JSON-LD HTML fallback result")
	}
	if !strings.Contains(resFallback.Markdown, "JSON-LD *HTML* fallback") {
		t.Fatalf("expected JSON-LD HTML converted via markdownFragment, got: %q", resFallback.Markdown)
	}
}

func TestJSONTwinGuardsRejectHTTPErrorPayloads(t *testing.T) {
	ext := DeclarativeExtractSpec{
		Vars: map[string]DeclarativeVarSpec{
			"title": {Paths: []string{"title"}, Default: "Fallback"},
		},
		TitleTemplate: "{title}",
	}
	payloads := []map[string]any{
		{"error": "not found"},
		{"error": map[string]any{"code": 404, "message": "missing"}},
		{"errors": []any{map[string]any{"message": "bad request"}}},
		{"status": 404, "title": "Not Found"},
		{"success": false, "message": "unauthorized"},
	}
	for i, root := range payloads {
		if jsonTwinGuardsHold(root, ext) {
			t.Fatalf("case %d: expected jsonTwinGuardsHold to reject error envelope %#v", i, root)
		}
	}
}

func TestRerankPassagesUTF8SafeTruncation(t *testing.T) {
	doc := strings.Repeat("日本語テスト", 20)
	// No query tokens branch (punctuation-only query)
	outNoTerms := RerankPassages(doc, "!!!", 10)
	if !utf8.ValidString(outNoTerms) {
		t.Fatalf("RerankPassages (no terms) produced invalid UTF-8: %x", []byte(outNoTerms))
	}
	if len(outNoTerms) > 10 || len(outNoTerms) == 0 {
		t.Fatalf("unexpected truncated length %d for no-terms branch", len(outNoTerms))
	}

	// Single chunk branch
	outSingle := RerankPassages(doc, "query", 10)
	if !utf8.ValidString(outSingle) {
		t.Fatalf("RerankPassages (single chunk) produced invalid UTF-8: %x", []byte(outSingle))
	}
	if len(outSingle) > 10 || len(outSingle) == 0 {
		t.Fatalf("unexpected truncated length %d for single-chunk branch", len(outSingle))
	}
}

func TestSanitizePlainMetadataTextStripsC1Controls(t *testing.T) {
	in := "Hello\u0080\u0084World\u0085Next\u009B[31mRed\u009F"
	got := SanitizePlainMetadataText(in, 200)
	if got != "HelloWorld Next[31mRed" {
		t.Fatalf("expected C1 controls stripped and NEL collapsed to space, got %q", got)
	}
}

func TestSanitizeScrapedMetadataFieldPreservesUTF8AndEscapedEntities(t *testing.T) {
	// Multi-byte UTF-8 within rune budget must not be byte-truncated.
	jp := "東京タワー展望台ガイド" // 10 runes, 30 bytes
	if got := SanitizeScrapedMetadataField(jp, 12); got != jp {
		t.Fatalf("multi-byte UTF-8 was over-truncated: got %q, want %q", got, jp)
	}
	// Escaped `<` (`&lt;`) within rune budget must never be sliced mid-entity.
	withLT := "abc < d" // 7 runes raw; `abc &lt; d` is 10 bytes/runes
	gotLT := SanitizeScrapedMetadataField(withLT, 10)
	if gotLT != "abc &lt; d" {
		t.Fatalf("escaped entity was corrupted: got %q", gotLT)
	}
}

func TestSECCompanyFactsStreamHandlesNonObjectTaxonomiesAndObjectErrors(t *testing.T) {
	// Non-object taxonomy values (null, scalar, array) must not desync subsequent taxonomies.
	payload := `{
		"cik": "0000320193",
		"entityName": "Example Corp",
		"facts": {
			"meta_null": null,
			"meta_scalar": "ignored",
			"meta_array": [1, {"nested": [2, 3]}, "x"],
			"us-gaap": {
				"Assets": {
					"label": "Assets",
					"units": {
						"USD": [{"end": "2025-12-31", "val": 1000000, "form": "10-K"}]
					}
				}
			}
		}
	}`
	doc, ok := financeFormatSECCompanyFactsStream([]byte(payload), "https://data.sec.gov/api/xbrl/companyfacts/CIK0000320193.json")
	if !ok || doc == nil {
		t.Fatal("expected SEC companyfacts stream to parse after non-object taxonomy entries")
	}
	if len(doc.Records) != 1 || doc.Records[0]["tag"] != "Assets" {
		t.Fatalf("unexpected records after non-object taxonomies: %#v", doc.Records)
	}

	// Truthy object/array error envelopes must be rejected.
	for _, errJSON := range []string{
		`{"error":{"code":403,"message":"forbidden"},"facts":{"us-gaap":{"Assets":{"units":{"USD":[{"end":"2025-12-31","val":1,"form":"10-K"}]}}}}}`,
		`{"errors":["rate limited"],"facts":{"us-gaap":{"Assets":{"units":{"USD":[{"end":"2025-12-31","val":1,"form":"10-K"}]}}}}}`,
	} {
		if _, ok := financeFormatSECCompanyFactsStream([]byte(errJSON), "https://data.sec.gov/api/xbrl/companyfacts/CIK0000320193.json"); ok {
			t.Fatalf("expected SEC stream formatter to reject object/array error envelope: %s", errJSON)
		}
	}
}

func TestWebCompatRejectsObjectAndArrayErrorEnvelopes(t *testing.T) {
	for _, errJSON := range []string{
		`{"error":{"code":500,"message":"internal"}}`,
		`{"errors":[{"message":"failed"}]}`,
	} {
		if _, ok := devInfraFormatWebCompatText(errJSON, "https://api.webstatus.dev/v1/features"); ok {
			t.Fatalf("expected web-compat formatter to reject error envelope: %s", errJSON)
		}
	}
}

func TestPostmanAndMitreTruncatedOmitsTotal(t *testing.T) {
	// Postman: 26 items exceeds devMaxRecords (25) => Truncated=true, Total=nil.
	var items26 []string
	for i := 0; i < 26; i++ {
		items26 = append(items26, fmt.Sprintf(`{"name":"Op %d","request":{"method":"GET","url":"https://api.example.com/v1/item/%d"}}`, i, i))
	}
	pm26 := fmt.Sprintf(`{"info":{"_postman_id":"abc","name":"Big API","schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},"item":[%s]}`, strings.Join(items26, ","))
	doc26, ok := formatOpenAPIOrPostman(pm26, nil, "https://example.com/postman.json")
	if !ok || doc26 == nil {
		t.Fatal("expected Postman collection to format")
	}
	if doc26.Truncated == nil || !*doc26.Truncated {
		t.Fatalf("expected Postman 26-item collection Truncated=true, got %#v", doc26.Truncated)
	}
	if doc26.Total != nil {
		t.Fatalf("expected Postman truncated collection to omit Total (nil), got %d", *doc26.Total)
	}

	// Postman: exact 25 items => Truncated=false, Total=25.
	pm25 := fmt.Sprintf(`{"info":{"_postman_id":"abc","name":"Exact API","schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},"item":[%s]}`, strings.Join(items26[:25], ","))
	doc25, ok := formatOpenAPIOrPostman(pm25, nil, "https://example.com/postman.json")
	if !ok || doc25 == nil {
		t.Fatal("expected 25-item Postman collection to format")
	}
	if doc25.Truncated == nil || *doc25.Truncated {
		t.Fatalf("expected 25-item Postman collection Truncated=false, got %#v", doc25.Truncated)
	}
	if doc25.Total == nil || *doc25.Total != 25 {
		t.Fatalf("expected 25-item Postman collection Total=25, got %#v", doc25.Total)
	}

	// MITRE ATT&CK truncated bundle => Truncated=true, Total=nil.
	truncMitre := `{"type":"bundle","id":"bundle--1","objects":[{"type":"x-mitre-collection","name":"Enterprise ATT&CK","x_mitre_version":"15.0"},{"type":"attack-pattern","name":"Phishing","external_references":[{"source_name":"mitre-attack","external_id":"T1566","url":"https://attack.mitre.org/techniques/T1566"}]}]`
	// Cut off without closing `}` so reachedArrayEnd is false.
	truncMitre = strings.TrimSuffix(truncMitre, "]") + `,{"type":"attack-pattern","name":"Cut`
	mDoc, ok := secFormatMitreAttackSTIXBundle(truncMitre, "https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json")
	if !ok || mDoc == nil {
		t.Fatal("expected truncated MITRE ATT&CK bundle to format")
	}
	if mDoc.Truncated == nil || !*mDoc.Truncated {
		t.Fatalf("expected MITRE truncated bundle Truncated=true, got %#v", mDoc.Truncated)
	}
	if mDoc.Total != nil {
		t.Fatalf("expected MITRE truncated bundle to omit Total (nil), got %d", *mDoc.Total)
	}
}

func TestDeterministicMapIterationAPIsGuruAndCMSCSV(t *testing.T) {
	// APIs.guru fallback when `preferred` is absent must pick sorted key deterministically.
	apisBody := `{"example.com":{"versions":{"2.0":{"info":{"title":"Second API"}},"1.0":{"info":{"title":"First API"}},"3.0":{"info":{"title":"Third API"}}}}}`
	var firstTitle string
	for i := 0; i < 20; i++ {
		doc, ok := devInfraFormatAPIsGuruListBounded(apisBody, "https://api.apis.guru/v2/list.json")
		if !ok || doc == nil || len(doc.Records) != 1 {
			t.Fatalf("run %d: unexpected APIs.guru result", i)
		}
		got, _ := doc.Records[0]["title"].(string)
		if i == 0 {
			firstTitle = got
		} else if got != firstTitle {
			t.Fatalf("non-deterministic APIs.guru version pick: got %q vs %q", got, firstTitle)
		}
	}
	if firstTitle != "First API" {
		t.Fatalf("expected sorted first version '1.0' -> 'First API', got %q", firstTitle)
	}

	// CMS MRF CSV metadata prefix match must be deterministic and sanitize fields.
	csvBody := "hospital_name|2,hospital_name|1,last_updated_on,version,location_name\n" +
		"Beta Hospital,Alpha\x00<b>Hospital</b>,2026-01-01,2.0.0,Main\u200BCampus\n" +
		"description,code|1,code|1|type,standard_charge|gross,standard_charge|discounted_cash\n" +
		"MRI <i>Brain</i> [bad](javascript:alert(1)),70551,CPT,1200.00,600.00\n"
	var firstCSVTitle string
	for i := 0; i < 20; i++ {
		doc, ok := regulatorsHealthFormatCMSMRFCSV(csvBody, "https://hospital.example.org/charges.csv")
		if !ok || doc == nil {
			t.Fatalf("run %d: expected CMS MRF CSV to format", i)
		}
		if i == 0 {
			firstCSVTitle = doc.Title
		} else if doc.Title != firstCSVTitle {
			t.Fatalf("non-deterministic CMS CSV header pick: got %q vs %q", doc.Title, firstCSVTitle)
		}
		if strings.Contains(doc.Markdown, "javascript:") || strings.Contains(doc.Markdown, "\u200B") || strings.Contains(doc.Title, "<b>") {
			t.Fatalf("unsanitized CMS CSV content leaked: title=%q md=%q", doc.Title, doc.Markdown)
		}
	}
	if !strings.HasPrefix(firstCSVTitle, "Alpha") {
		t.Fatalf("expected deterministic hospital_name|1 ('Alpha...'), got %q", firstCSVTitle)
	}
}

func TestCMSPriceFileJSONRecognizedAndEmptyFileNameFallback(t *testing.T) {
	// Non-array `blobs` must NOT recognize the payload as a CMS price file.
	if _, ok := regulatorsHealthFormatCMSMRFJSON([]byte(`{"blobs":"not-an-array"}`), "https://example.org/index.json"); ok {
		t.Fatal("expected non-array blobs payload to be rejected")
	}
	if _, ok := regulatorsHealthFormatCMSMRFJSON([]byte(`{"standard_charge_information":{"bad":true}}`), "https://example.org/charges.json"); ok {
		t.Fatal("expected object standard_charge_information payload to be rejected")
	}

	// Empty `name` with valid `downloadUrl` must not emit `[](https://...)`.
	uhcBody := `{"blobs":[{"name":"","downloadUrl":"https://mrf.example.org/file1.json.gz","size":1024}]}`
	doc, ok := regulatorsHealthFormatCMSMRFJSON([]byte(uhcBody), "https://mrf.example.org/index.json")
	if !ok || doc == nil {
		t.Fatal("expected UHC blobs index to format")
	}
	if strings.Contains(doc.Markdown, "[](https://") {
		t.Fatalf("empty markdown link label emitted: %q", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "[https://mrf.example.org/file1.json.gz](https://mrf.example.org/file1.json.gz)") {
		t.Fatalf("expected downloadUrl fallback link label, got: %q", doc.Markdown)
	}
}

func TestAMOAdapterDeduplicatesIdenticalSummaryAndDescription(t *testing.T) {
	sameText := "A concise privacy content blocker for modern browsers."
	payload := fmt.Sprintf(`{"slug":"example-addon","name":{"en-US":"Example Addon"},"summary":{"en-US":%q},"description":{"en-US":%q},"url":"https://addons.mozilla.org/en-US/firefox/addon/example-addon/"}`, sameText, sameText)
	tm, ok := ResolveDeclarativeTwin("https://addons.mozilla.org/api/v5/addons/addon/example-addon/")
	if !ok {
		t.Fatal("expected AMO twin route to match")
	}
	doc, ok := tm.Format(payload)
	if !ok || doc == nil {
		t.Fatal("expected AMO payload to format")
	}
	if strings.Contains(doc.Markdown, "## Description") {
		t.Fatalf("expected duplicate Description section to be omitted when description == summary, got:\n%s", doc.Markdown)
	}
}

func TestFlathubRoutesHandleDefaultTypeAndSortReleases(t *testing.T) {
	urls := []string{
		"https://flathub.org/api/v2/appstream/org.example.App",
		"https://flathub.org/apps/org.example.App",
	}
	// Mix of omitted type (AppStream default stable), older stable, beta, and newer development release.
	mixedPayload := `{
		"id": "org.example.App",
		"name": "Example App",
		"summary": "An example desktop app",
		"releases": [
			{"version": "1.0.0", "type": "stable", "timestamp": "1700000000"},
			{"version": "2.0.0", "timestamp": "1750000000"},
			{"version": "2.1.0b1", "type": "beta", "timestamp": "1780000000"},
			{"version": "3.0.0-dev", "type": "development", "timestamp": "1790000000"}
		]
	}`
	// Only development releases -> fallback picks newest development release.
	devOnlyPayload := `{
		"id": "org.example.App",
		"name": "Example App",
		"summary": "An example desktop app",
		"releases": [
			{"version": "0.1.0-dev", "type": "development", "timestamp": "1700000000"},
			{"version": "0.2.0-dev", "type": "development", "timestamp": "1780000000"}
		]
	}`

	for _, u := range urls {
		tm, ok := ResolveDeclarativeTwin(u)
		if !ok {
			t.Fatalf("expected Flathub twin route for %s", u)
		}
		doc, ok := tm.Format(mixedPayload)
		if !ok || doc == nil {
			t.Fatalf("%s: expected mixed releases payload to format", u)
		}
		if !strings.Contains(doc.Title, "2.0.0") {
			t.Fatalf("%s: expected newest non-development release 2.0.0 (omitted type), got title %q", u, doc.Title)
		}

		docDev, ok := tm.Format(devOnlyPayload)
		if !ok || docDev == nil {
			t.Fatalf("%s: expected dev-only releases payload to format", u)
		}
		if !strings.Contains(docDev.Title, "0.2.0-dev") {
			t.Fatalf("%s: expected fallback to newest development release 0.2.0-dev, got title %q", u, docDev.Title)
		}
	}
}

func TestTightenedAdapterJSONGuardsRejectErrorAndGenericPayloads(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		payload string
	}{
		{
			name:    "arcgis-generic-json",
			url:     "https://services.arcgis.com/P3ePLMYs2RVChkJx/ArcGIS/rest/services/Sample/FeatureServer/0",
			payload: `{"foo":"bar"}`,
		},
		{
			name:    "arcgis-http-error",
			url:     "https://services.arcgis.com/P3ePLMYs2RVChkJx/ArcGIS/rest/services/Sample/FeatureServer/0",
			payload: `{"status":404,"title":"Not Found"}`,
		},
		{
			name:    "nhtsa-vpic-message-only",
			url:     "https://vpic.nhtsa.dot.gov/api/vehicles/decodevinvalues/1HGCM82633A004352?format=json",
			payload: `{"Message":"Error decoding VIN"}`,
		},
		{
			name:    "nhtsa-recalls-capitalized-Results-mismatch",
			url:     "https://api.nhtsa.gov/recalls/recallsByVehicle?make=honda&model=accord&modelYear=2020",
			payload: `{"Count":1,"Results":[{"NHTSACampaignNumber":"20V771000"}]}`,
		},
		{
			name:    "nhtsa-complaints-capitalized-Results-mismatch",
			url:     "https://api.nhtsa.gov/complaints/complaintsByVehicle?make=honda&model=accord&modelYear=2020",
			payload: `{"count":1,"Results":[{"odiNumber":"123"}]}`,
		},
		{
			name:    "govinfo-title-only-error",
			url:     "https://www.govinfo.gov/wssearch/getContentDetail?packageId=CFR-2024-title12-vol1",
			payload: `{"title":"Not Found"}`,
		},
		{
			name:    "peertube-json-error",
			url:     "https://video.blender.org/api/v1/videos/v3kudnbEWnLVG5Fzormny6",
			payload: `{"status":404,"name":"Not Found","errors":["video missing"]}`,
		},
		{
			name:    "khoros-json-error",
			url:     "https://community.qlik.com/t5/general/sample-thread/td-p/12345",
			payload: `{"status":500,"subject":"Internal Server Error","error":{"code":500}}`,
		},
		{
			name:    "townnews-json-error",
			url:     "https://lancasteronline.com/news/sample_article.html",
			payload: `{"status":404,"title":"Not Found","errors":["missing asset"]}`,
		},
		{
			name:    "edx-json-error",
			url:     "https://courses.edx.org/api/courses/v1/courses/course-v1:HarvardX+CS50+X/",
			payload: `{"status":404,"error":"Not Found"}`,
		},
	}

	for _, tc := range cases {
		tm, ok := ResolveDeclarativeTwin(tc.url)
		if !ok {
			t.Fatalf("%s: expected twin route to match %s", tc.name, tc.url)
		}
		if doc, ok := tm.Format(tc.payload); ok {
			t.Fatalf("%s: expected error/generic payload to be rejected, got title=%q", tc.name, doc.Title)
		}
	}
}

func TestProseTruncationUsesWordBoundaryAndEllipsis(t *testing.T) {
	longWords := strings.Repeat("wonderful ", 250) // 2500 chars

	// RubyGems
	rgTm, ok := ResolveDeclarativeTwin("https://rubygems.org/gems/example")
	if !ok {
		t.Fatal("expected rubygems route")
	}
	rgDoc, ok := rgTm.Format(fmt.Sprintf(`{"name":"example","version":"1.0.0","info":%q}`, longWords))
	if !ok || !strings.HasSuffix(rgDoc.Description, "wonderful…") {
		t.Fatalf("rubygems description did not truncate on word boundary with ellipsis: %q", rgDoc.Description)
	}

	// ArcGIS
	agTm, ok := ResolveDeclarativeTwin("https://services.arcgis.com/P3ePLMYs2RVChkJx/ArcGIS/rest/services/Sample/FeatureServer/0")
	if !ok {
		t.Fatal("expected arcgis route")
	}
	agDoc, ok := agTm.Format(fmt.Sprintf(`{"name":"Layer","description":%q}`, longWords))
	if !ok || !strings.HasSuffix(agDoc.Description, "wonderful…") {
		t.Fatalf("arcgis description did not truncate on word boundary with ellipsis: %q", agDoc.Description)
	}

	// PeerTube
	ptTm, ok := ResolveDeclarativeTwin("https://video.blender.org/api/v1/videos/v3kudnbEWnLVG5Fzormny6")
	if !ok {
		t.Fatal("expected peertube route")
	}
	ptDoc, ok := ptTm.Format(fmt.Sprintf(`{"name":"Demo Video","description":%q}`, longWords))
	if !ok || !strings.Contains(ptDoc.Markdown, "wonderful…") {
		t.Fatalf("peertube description did not truncate on word boundary with ellipsis: %q", ptDoc.Markdown)
	}

	// EveryCRSReport
	crsTm, ok := ResolveDeclarativeTwin("https://www.everycrsreport.com/reports/R12345.json")
	if !ok {
		t.Fatal("expected everycrsreport route")
	}
	crsDoc, ok := crsTm.Format(fmt.Sprintf(`{"number":"R12345","versions":[{"title":"Test Report","date":"2026-01-01","summary":%q}]}`, longWords))
	if !ok || !strings.HasSuffix(crsDoc.Description, "wonderful…") {
		t.Fatalf("everycrsreport description did not truncate on word boundary with ellipsis: %q", crsDoc.Description)
	}
}
