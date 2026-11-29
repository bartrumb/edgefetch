package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func wave3CyclingResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3CyclingOEMsManifestsAndDisjointness(t *testing.T) {
	catO2IDs := []struct {
		id       string
		category string
		authMode string
	}{
		{"cargo-ebike-oems", "commerce-social", "html"},
		{"us-ebike-oems", "commerce-social", "html"},
		{"qbp-frame-brands", "commerce-social", "html"},
		{"mtb-geometry-brands", "commerce-social", "html"},
		{"geometrygeeks-99spokes", "commerce-social", "html"},
		{"sheldon-brown", "research-health", "html"},
		{"ul-product-iq", "public-records", "html"},
		{"e-bike-state-laws", "public-records", "html"},
		{"cpsc-ebike-incidents", "public-records", "pub"},
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimed := make(map[string]string)
	for _, spec := range catO2IDs {
		raw, err := os.ReadFile(filepath.Join("manifests", spec.id+".yaml"))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", spec.id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", spec.id, err)
		}
		if m.ID != spec.id {
			t.Fatalf("%s.yaml id mismatch: got %q", spec.id, m.ID)
		}
		if m.Category != spec.category {
			t.Fatalf("%s.yaml category=%q, want %q", spec.id, m.Category, spec.category)
		}
		if m.AuthMode != spec.authMode || m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s.yaml invalid authMode=%q detectOnly=%v", spec.id, m.AuthMode, m.DetectOnly)
		}
		for _, d := range m.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if prev, exists := claimed[ld]; exists {
				t.Fatalf("duplicate domain %q across %s and %s", ld, prev, spec.id)
			}
			claimed[ld] = spec.id
		}
		for _, hr := range m.HTMLRoutes {
			for _, b := range hr.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s.yaml bullet label contains {}: %q", spec.id, b.Label)
				}
			}
		}
		byID[spec.id] = m
	}

	// #356 must NEVER claim ul.com / www.ul.com (owned by cpsc-ebike-battery.yaml).
	for _, d := range byID["ul-product-iq"].Domains {
		ld := strings.ToLower(strings.TrimSpace(d))
		if ld == "ul.com" || ld == "www.ul.com" {
			t.Fatalf("ul-product-iq must not claim %q", ld)
		}
	}

	// Verify strict disjointness of #350-#357 against existing cycling & law manifests.
	for _, existingID := range []string{"ebike-state-laws", "cpsc-ebike-battery", "cornell-lii", "state-legislatures", "specialized", "bike-index"} {
		raw, err := os.ReadFile(filepath.Join("manifests", existingID+".yaml"))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", existingID, err)
		}
		em, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", existingID, err)
		}
		for _, d := range em.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if owner, ok := claimed[ld]; ok {
				t.Fatalf("Cat O2 %s overlaps existing %s domain %q", owner, existingID, ld)
			}
		}
	}

	// #358 cpsc-ebike-incidents path/query-disjointness with cpsc-recalls.yaml.
	rawRecalls, err := os.ReadFile(filepath.Join("manifests", "cpsc-recalls.yaml"))
	if err != nil {
		t.Fatalf("read cpsc-recalls.yaml: %v", err)
	}
	recallsM, err := ParseDeclarativeYAMLManifest(rawRecalls)
	if err != nil {
		t.Fatalf("parse cpsc-recalls.yaml: %v", err)
	}
	incM := byID["cpsc-ebike-incidents"]

	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Bicycle"); !ok || tm.EffectiveMaxBytes() != 2097152 || tm.route.Extract.JSONMode != "cpsc_ebike_incidents_json" {
		t.Fatalf("cpsc-ebike-incidents ProductType route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=ebike"); !ok || tm.FetchURL != "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductDescription=ebike" {
		t.Fatalf("cpsc-ebike-incidents ProductDescription route failed: ok=%v tm=%+v", ok, tm)
	}
	// RecallNumber must NOT match cpsc-ebike-incidents and MUST match cpsc-recalls.
	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123"); ok || tm != nil {
		t.Fatalf("cpsc-ebike-incidents must NOT match RecallNumber queries: %+v", tm)
	}
	if tm, ok := wave3CyclingResolveManifest(t, recallsM, "https://www.saferproducts.gov/RestWebServices/Recall?format=json&RecallNumber=24123"); !ok || tm == nil {
		t.Fatalf("cpsc-recalls must still match RecallNumber queries")
	}
	// Unfiltered Recall dump must match NEITHER.
	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?format=json"); ok || tm != nil {
		t.Fatalf("cpsc-ebike-incidents must NOT match unfiltered Recall dump: %+v", tm)
	}
	if tm, ok := wave3CyclingResolveManifest(t, recallsM, "https://www.saferproducts.gov/RestWebServices/Recall?format=json"); ok || tm != nil {
		t.Fatalf("cpsc-recalls must NOT match unfiltered Recall dump: %+v", tm)
	}
}

func TestWave3CyclingOEMsModesAndExtractors(t *testing.T) {
	registerWave3CyclingOEMsHTMLModes()
	RegisterWave3CyclingOEMsHTMLModes()

	expectedHTMLModes := []string{
		"cargo_ebike_oems_html",
		"us_ebike_oems_html",
		"qbp_frame_brands_html",
		"mtb_geometry_brands_html",
		"geometrygeeks_99spokes_html",
		"sheldon_brown_html",
		"ul_product_iq_html",
		"e_bike_state_laws_html",
		"cpsc_ebike_incidents_html",
	}
	for _, hm := range expectedHTMLModes {
		if !IsWave3CyclingOEMsHTMLMode(hm) {
			t.Fatalf("IsWave3CyclingOEMsHTMLMode(%q) = false", hm)
		}
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
	}

	// #353 Yeti __NUXT_DATA__ & window.__NUXT__ hydration extraction
	yetiNuxt := `<!doctype html><html><head><title>Yeti Cycles SB140 | 140mm All-Mountain Bike</title><meta name="description" content="Yeti SB140 trail bike."></head><body><main><p>C2 90 $5,000.00 SRAM 90</p></main><script>window.__NUXT__=(function(){return {reach:480,stack:622,headTubeAngle:65.4,seatTubeAngle:77.5,chainstay:437,wheelbase:1239};})();</script></body></html>`
	yRes := Wave3CyclingOEMsRunHTML("mtb_geometry_brands_html", yetiNuxt, "https://yeticycles.com/en-us/bikes/sb140", "mtb-geometry-brands")
	if yRes == nil || !strings.Contains(yRes.Markdown, "480") || !strings.Contains(yRes.Markdown, "1239") {
		t.Fatalf("Yeti __NUXT__ extraction failed: %+v", yRes)
	}

	// #354 GeometryGeeks (skipping <noscript> and .compare-select-bar) + 99spokes __NEXT_DATA__
	ggHTML := `<!doctype html><html><head><title>Geometry Details: Specialized Stumpjumper EVO 2021</title></head><body><h1>Specialized Stumpjumper EVO 2021</h1><table class="table bike-geometry-table"><thead><tr><th>&nbsp;</th><th><strong>S3</strong></th><th><strong>S4</strong></th></tr><noscript><tr><th colspan="3">To view geometry data you must use a web browser</th></tr></noscript></thead><tbody><tr class="compare-select-bar"><td><strong>Add to Compare</strong></td><td></td><td></td></tr><tr><td>Reach</td><td>448</td><td>475</td></tr><tr><td>Stack</td><td>620</td><td>629</td></tr><tr><td>Head Angle</td><td>64.5</td><td>64.5</td></tr><tr><td>Chainstay</td><td>438</td><td>443</td></tr><tr><td>Wheelbase</td><td>1218</td><td>1253</td></tr></tbody></table></body></html>`
	ggRes := Wave3CyclingOEMsRunHTML("geometrygeeks_99spokes_html", ggHTML, "https://geometrygeeks.bike/bike/specialized-stumpjumper-evo-2021/", "geometrygeeks-99spokes")
	if ggRes == nil || !strings.Contains(ggRes.Markdown, "448") || !strings.Contains(ggRes.Markdown, "1253") || strings.Contains(ggRes.Markdown, "Add to Compare") || strings.Contains(ggRes.Markdown, "must use a web browser") {
		t.Fatalf("GeometryGeeks extraction failed: %+v", ggRes)
	}

	spokesHTML := `<!doctype html><html><head><title>2024 Specialized Stumpjumper Comp – 99 Spokes</title></head><body><div id="__next"></div><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"bike":{"name":"2024 Specialized Stumpjumper Comp","maker":"Specialized","year":2024,"category":"trail","msrp":4000,"sizes":[{"name":"S3","reach":455,"stack":621,"headTubeAngle":65.0,"seatTubeAngle":76.5,"chainstayLength":432,"wheelbase":1205}],"components":{"fork":"FOX FLOAT 34 Rhythm","drivetrain":"Shimano SLX 12-speed"}}}}}</script></body></html>`
	spRes := Wave3CyclingOEMsRunHTML("geometrygeeks_99spokes_html", spokesHTML, "https://99spokes.com/bikes/specialized/2024/stumpjumper-comp", "geometrygeeks-99spokes")
	if spRes == nil || !strings.Contains(spRes.Markdown, "455") || !strings.Contains(spRes.Markdown, "FOX FLOAT 34 Rhythm") {
		t.Fatalf("99spokes __NEXT_DATA__ extraction failed: %+v", spRes)
	}

	// #354 negative WAF / empty __next checks
	for _, neg := range []struct {
		name string
		html string
		url  string
	}{
		{"cf-attention", `<html><head><title>Attention Required! | Cloudflare</title></head><body><h1>Sorry, you have been blocked</h1></body></html>`, "https://99spokes.com/bikes/specialized/2024/stumpjumper-comp"},
		{"cf-mitigated", `<html><head><title>Blocked</title></head><body><p>cf-mitigated challenge</p></body></html>`, "https://99spokes.com/bikes/specialized/2024/stumpjumper-comp"},
		{"empty-next", `<html><head><title>99 Spokes</title></head><body><div id="__next"></div><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{}}}</script></body></html>`, "https://99spokes.com/bikes/specialized/2024/stumpjumper-comp"},
	} {
		if r := Wave3CyclingOEMsRunHTML("geometrygeeks_99spokes_html", neg.html, neg.url, "geometrygeeks-99spokes"); r != nil {
			t.Fatalf("#354 must reject %s, got: %+v", neg.name, r)
		}
	}

	// #356 UL Product iQ negative WAF & CNAME checks
	for _, neg := range []string{
		`<html><head><title>Warning: Blocked - UL Prospector</title></head><body><h1>Access Denied</h1></body></html>`,
		`<html><head><title>CNAME Cross-User Banned | Cloudflare</title></head><body><p>Error 1014</p></body></html>`,
	} {
		if r := Wave3CyclingOEMsRunHTML("ul_product_iq_html", neg, "https://productiq.ulprospector.com/", "ul-product-iq"); r != nil {
			t.Fatalf("#356 must reject blocked shell, got: %+v", r)
		}
	}

	// #358 SaferProducts bounded JSON (> 25 records truncated cleanly) & PublicSearch HTML shell rejection
	var items []map[string]any
	for i := 1; i <= 30; i++ {
		items = append(items, map[string]any{
			"RecallID":     1000 + i,
			"RecallNumber": "25" + strconv.Itoa(100+i),
			"RecallDate":   "2025-05-01T00:00:00",
			"Title":        "E-Bike Battery Recall #" + strconv.Itoa(i),
			"URL":          "https://www.cpsc.gov/Recalls/2025/Item-" + strconv.Itoa(i),
			"Products":     []any{map[string]any{"Name": "Electric Bike Model " + strconv.Itoa(i)}},
			"Hazards":      []any{map[string]any{"Name": "Lithium-ion fire hazard"}},
		})
	}
	rawBig, _ := json.Marshal(items)
	rawDoc, ok := FormatWave3CyclingOEMsJSONMode("cpsc_ebike_incidents_json", rawBig, nil, "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Bicycle")
	if !ok {
		t.Fatalf("cpsc_ebike_incidents_json failed on 30-item array")
	}
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(rawDoc), &doc); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}
	if len(doc.Records) != 25 || doc.Total == nil || *doc.Total != 30 || doc.Truncated == nil || !*doc.Truncated || doc.NextCursor != "25" {
		t.Fatalf("cpsc_ebike_incidents_json pagination mismatch: total=%v returned=%v truncated=%v cursor=%q len=%d", doc.Total, doc.Returned, doc.Truncated, doc.NextCursor, len(doc.Records))
	}
	if _, negOK := FormatWave3CyclingOEMsJSONMode("cpsc_ebike_incidents_json", []byte(`{"Message":"No HTTP resource was found."}`), nil, "https://www.saferproducts.gov/RestWebServices/Incident"); negOK {
		t.Fatalf("cpsc_ebike_incidents_json must reject error object")
	}
	if r := Wave3CyclingOEMsRunHTML("cpsc_ebike_incidents_html", `<html><head><title>Search Result - SaferProducts</title></head><body><form id="searchResult"><div id="tableResultsRefresh">Refreshing table results. Please wait.</div></form></body></html>`, "https://www.saferproducts.gov/PublicSearch?Term=Hoverboards", "cpsc-ebike-incidents"); r != nil {
		t.Fatalf("cpsc_ebike_incidents_html must reject unhydrated PublicSearch form shell: %+v", r)
	}
	spHTML := `<html><head><title>Search Result - SaferProducts</title></head><body><main><h1>SaferProducts Search Results</h1><table><thead><tr><th>Report #</th><th>Product</th><th>Hazard</th></tr></thead><tbody><tr><td>20250501-ABC</td><td>48V E-Bike Battery</td><td>Overheating and smoke</td></tr></tbody></table></main></body></html>`
	if r := Wave3CyclingOEMsRunHTML("cpsc_ebike_incidents_html", spHTML, "https://www.saferproducts.gov/PublicSearch?Term=ebike", "cpsc-ebike-incidents"); r == nil || !strings.Contains(r.Markdown, "20250501-ABC") {
		t.Fatalf("cpsc_ebike_incidents_html failed on populated result table: %+v", r)
	}
}

func TestWave3CyclingOEMsFixturesGoldenAndNegative(t *testing.T) {
	type negCase struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		AdapterID              string    `json:"adapterId"`
		Mode                   string    `json:"mode"`
		InputURL               string    `json:"inputUrl"`
		ExpectedFetchURL       string    `json:"expectedFetchUrl"`
		MockPayload            string    `json:"mockPayload"`
		ExpectTitleIncludes    string    `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string  `json:"expectMarkdownIncludes"`
		NegativeCases          []negCase `json:"negativeCases"`
	}

	modeForID := map[string]string{
		"cargo-ebike-oems":       "cargo_ebike_oems_html",
		"us-ebike-oems":          "us_ebike_oems_html",
		"qbp-frame-brands":       "qbp_frame_brands_html",
		"mtb-geometry-brands":    "mtb_geometry_brands_html",
		"geometrygeeks-99spokes": "geometrygeeks_99spokes_html",
		"sheldon-brown":          "sheldon_brown_html",
		"ul-product-iq":          "ul_product_iq_html",
		"e-bike-state-laws":      "e_bike_state_laws_html",
		"cpsc-ebike-incidents":   "cpsc_ebike_incidents_json",
	}

	for id, mode := range modeForID {
		raw, err := os.ReadFile(filepath.Join("..", "..", "hub", "test", "fixtures", "adapters", id+".json"))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", id, err)
		}
		var fx fixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s.json: %v", id, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("%s.json adapterId=%q", id, fx.AdapterID)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s.json must have >= 4 negativeCases, got %d", id, len(fx.NegativeCases))
		}

		start := time.Now()
		if fx.Mode == "twin" {
			rawDoc, ok := FormatWave3CyclingOEMsJSONMode(mode, []byte(fx.MockPayload), nil, fx.InputURL)
			if !ok {
				t.Fatalf("%s golden JSON mode failed", id)
			}
			var doc DeclarativeFormattedDoc
			if err := json.Unmarshal([]byte(rawDoc), &doc); err != nil {
				t.Fatalf("%s unmarshal golden doc: %v", id, err)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", id, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s markdown missing %q:\n%s", id, needle, doc.Markdown)
				}
			}
			for _, nc := range fx.NegativeCases {
				ncURL := nc.FinalURL
				if ncURL == "" {
					ncURL = nc.InputURL
				}
				if ncURL == "" {
					ncURL = fx.InputURL
				}
				if _, negOK := FormatWave3CyclingOEMsJSONMode(mode, []byte(nc.Payload), nil, ncURL); negOK {
					t.Fatalf("%s negativeCase %q must not succeed", id, nc.Name)
				}
			}
		} else {
			res := Wave3CyclingOEMsRunHTML(mode, fx.MockPayload, fx.InputURL, id)
			if res == nil {
				t.Fatalf("%s golden HTML mode returned nil", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", id, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s markdown missing %q:\n%s", id, needle, res.Markdown)
				}
			}
			for _, nc := range fx.NegativeCases {
				ncURL := nc.FinalURL
				if ncURL == "" {
					ncURL = nc.InputURL
				}
				if ncURL == "" {
					ncURL = fx.InputURL
				}
				if negRes := Wave3CyclingOEMsRunHTML(mode, nc.Payload, ncURL, id); negRes != nil {
					t.Fatalf("%s negativeCase %q must return nil, got: %+v", id, nc.Name, negRes)
				}
			}
		}
		if elapsed := time.Since(start); elapsed > 75*time.Millisecond {
			t.Fatalf("%s fixture execution took %v (> 75ms budget)", id, elapsed)
		}
	}
}

func TestWave3CyclingOEMsAdversarialUnclosedDiv100KLatencyAndCPSCQueryTerm(t *testing.T) {
	registerWave3CyclingOEMsHTMLModes()

	adversarialHTML := "<!doctype html><html><head><title>Bike</title></head><body><h1>Bike</h1>" +
		strings.Repeat(`<div class="x" `, 6500) + "</body></html>"

	modeCases := []struct {
		id   string
		mode string
		url  string
	}{
		{"cargo-ebike-oems", "cargo_ebike_oems_html", "https://www.ternbicycles.com/en/bikes/473/gsd"},
		{"us-ebike-oems", "us_ebike_oems_html", "https://www.gazellebikes.com/en-us/models/gazelle-arroyo"},
		{"qbp-frame-brands", "qbp_frame_brands_html", "https://www.salsacycles.com/products/fargo"},
		{"mtb-geometry-brands", "mtb_geometry_brands_html", "https://www.ibiscycles.com/bikes/ripmo"},
		{"geometrygeeks-99spokes", "geometrygeeks_99spokes_html", "https://geometrygeeks.bike/bike/test/"},
		{"sheldon-brown", "sheldon_brown_html", "https://www.sheldonbrown.com/gloss_e-f.html"},
		{"ul-product-iq", "ul_product_iq_html", "https://iq.ul.com/"},
		{"e-bike-state-laws", "e_bike_state_laws_html", "https://www.ncsl.org/transportation/electric-bicycles"},
		{"cpsc-ebike-incidents", "cpsc_ebike_incidents_html", "https://www.saferproducts.gov/PublicSearch?Term=ebike"},
	}

	for _, mc := range modeCases {
		start := time.Now()
		_ = Wave3CyclingOEMsRunHTML(mc.mode, adversarialHTML, mc.url, mc.id)
		elapsed := time.Since(start)
		t.Logf("h1+unclosed-div-100k %s: %v", mc.id, elapsed)
		if elapsed > 75*time.Millisecond {
			t.Fatalf("%s h1+unclosed-div-100k took %v (> 75ms budget)", mc.id, elapsed)
		}
	}

	// #358 cpsc-ebike-incidents multi-word (%20) ProductType & ProductDescription
	rawInc, err := os.ReadFile(filepath.Join("manifests", "cpsc-ebike-incidents.yaml"))
	if err != nil {
		t.Fatalf("read cpsc-ebike-incidents.yaml: %v", err)
	}
	incM, err := ParseDeclarativeYAMLManifest(rawInc)
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(cpsc-ebike-incidents.yaml): %v", err)
	}
	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?ProductType=Electric%20Scooter"); !ok || tm == nil || tm.FetchURL != "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Electric%20Scooter" {
		t.Fatalf("cpsc-ebike-incidents Electric%%20Scooter failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=lithium%20battery"); !ok || tm == nil || tm.FetchURL != "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductDescription=lithium%20battery" {
		t.Fatalf("cpsc-ebike-incidents lithium%%20battery failed: ok=%v tm=%+v", ok, tm)
	}
	for _, bad := range []string{
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=a",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=%20a%20",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=..",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=a..b",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%26bar",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%3Fbar",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%3Dbar",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%3Cscript%3E",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductType=foo%22bar",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=a",
		"https://www.saferproducts.gov/RestWebServices/Recall?ProductDescription=bad%27quote",
	} {
		if tm, ok := wave3CyclingResolveManifest(t, incM, bad); ok || tm != nil {
			t.Fatalf("cpsc-ebike-incidents must reject invalid query %q, got %+v", bad, tm)
		}
	}
}
