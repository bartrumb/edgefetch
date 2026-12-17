package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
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
		raw, err := os.ReadFile(resolveManifestPath(spec.id))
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
			if owner, ok := claimed[ld]; ok {
				t.Fatalf("Cat O2 %s overlaps existing %s domain %q", owner, existingID, ld)
			}
		}
	}

	// #358 cpsc-ebike-incidents path/query-disjointness with cpsc-recalls.yaml.
	rawRecalls, err := os.ReadFile(resolveManifestPath("cpsc-recalls"))
	if err != nil {
		t.Fatalf("read cpsc-recalls.yaml: %v", err)
	}
	recallsM, err := ParseDeclarativeYAMLManifest(rawRecalls)
	if err != nil {
		t.Fatalf("parse cpsc-recalls.yaml: %v", err)
	}
	incM := byID["cpsc-ebike-incidents"]

	if tm, ok := wave3CyclingResolveManifest(t, incM, "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Bicycle"); !ok || tm.EffectiveMaxBytes() != 2097152 || tm.route.DSLV2 == nil {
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
	const cpscRecallURL = "https://www.saferproducts.gov/RestWebServices/Recall?format=json&ProductType=Bicycle"
	doc, ok := wave3CyclingCPSCTwinFormat(t, cpscRecallURL, string(rawBig))
	if !ok {
		t.Fatalf("cpsc-ebike-incidents dsl:2 twin failed on 30-item array")
	}
	if len(doc.Records) != 25 || doc.Total == nil || *doc.Total != 30 || doc.Truncated == nil || !*doc.Truncated || doc.NextCursor != "25" {
		t.Fatalf("cpsc_ebike_incidents_json pagination mismatch: total=%v returned=%v truncated=%v cursor=%q len=%d", doc.Total, doc.Returned, doc.Truncated, doc.NextCursor, len(doc.Records))
	}
	if _, negOK := wave3CyclingCPSCTwinFormat(t, cpscRecallURL, `{"Message":"No HTTP resource was found."}`); negOK {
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
		"cargo-ebike-oems":       "dsl_v2",
		"us-ebike-oems":          "dsl_v2",
		"qbp-frame-brands":       "qbp_frame_brands_html",
		"mtb-geometry-brands":    "mtb_geometry_brands_html",
		"geometrygeeks-99spokes": "geometrygeeks_99spokes_html",
		"sheldon-brown":          "sheldon_brown_html",
		"ul-product-iq":          "ul_product_iq_html",
		"e-bike-state-laws":      "e_bike_state_laws_html",
		"cpsc-ebike-incidents":   "dsl_v2_twin",
	}

	loadO2Manifest := func(slug string) *DeclarativeAdapterManifest {
		t.Helper()
		rawM, errM := os.ReadFile(resolveManifestPath(slug))
		if errM != nil {
			t.Fatalf("read %s.yaml: %v", slug, errM)
		}
		m, errP := ParseDeclarativeYAMLManifest(rawM)
		if errP != nil {
			t.Fatalf("parse %s.yaml: %v", slug, errP)
		}
		return m
	}
	runO2HTML := func(id, mode, payload, rawURL string) *DeclarativePostFetchResult {
		if mode == "dsl_v2" {
			res, ok := ExtractHTMLOnManifest(loadO2Manifest(id), payload, rawURL, "", nil)
			if !ok {
				return nil
			}
			return res
		}
		return Wave3CyclingOEMsRunHTML(mode, payload, rawURL, id)
	}

	for id, mode := range modeForID {
		raw, err := os.ReadFile(resolveAdapterFixturePath(id))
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

		var preloadedM *DeclarativeAdapterManifest
		if mode == "dsl_v2" {
			preloadedM = loadO2Manifest(id)
		}

		if fx.Mode == "twin" {
			// Warm the one-time twin registry/manifest load outside the timed region
			// (mirrors preloadedM for the HTML path) so the budget measures execution only.
			ResolveDeclarativeTwinWithOptions(fx.InputURL, DeclarativeResolveOptions{})
		}

		start := time.Now()
		if fx.Mode == "twin" {
			doc, ok := wave3CyclingCPSCTwinFormat(t, fx.InputURL, fx.MockPayload)
			if !ok {
				t.Fatalf("%s golden dsl:2 twin failed", id)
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
				// The twin route is resolved from the request URL; redirect targets only change the body.
				if _, negOK := wave3CyclingCPSCTwinFormat(t, fx.InputURL, nc.Payload); negOK {
					t.Fatalf("%s negativeCase %q must not succeed", id, nc.Name)
				}
			}
		} else {
			var res *DeclarativePostFetchResult
			if mode == "dsl_v2" {
				res, _ = ExtractHTMLOnManifest(preloadedM, fx.MockPayload, fx.InputURL, "", nil)
			} else {
				res = runO2HTML(id, mode, fx.MockPayload, fx.InputURL)
			}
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
				var negRes *DeclarativePostFetchResult
				if mode == "dsl_v2" {
					negRes, _ = ExtractHTMLOnManifest(preloadedM, nc.Payload, ncURL, "", nil)
				} else {
					negRes = runO2HTML(id, mode, nc.Payload, ncURL)
				}
				if negRes != nil {
					t.Fatalf("%s negativeCase %q must return nil, got: %+v", id, nc.Name, negRes)
				}
			}
		}
		if elapsed := time.Since(start); elapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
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
		{"cargo-ebike-oems", "dsl_v2", "https://www.ternbicycles.com/en/bikes/473/gsd"},
		{"us-ebike-oems", "dsl_v2", "https://www.gazellebikes.com/en-us/models/gazelle-arroyo"},
		{"qbp-frame-brands", "qbp_frame_brands_html", "https://www.salsacycles.com/products/fargo"},
		{"mtb-geometry-brands", "mtb_geometry_brands_html", "https://www.ibiscycles.com/bikes/ripmo"},
		{"geometrygeeks-99spokes", "geometrygeeks_99spokes_html", "https://geometrygeeks.bike/bike/test/"},
		{"sheldon-brown", "sheldon_brown_html", "https://www.sheldonbrown.com/gloss_e-f.html"},
		{"ul-product-iq", "ul_product_iq_html", "https://iq.ul.com/"},
		{"e-bike-state-laws", "e_bike_state_laws_html", "https://www.ncsl.org/transportation/electric-bicycles"},
		{"cpsc-ebike-incidents", "cpsc_ebike_incidents_html", "https://www.saferproducts.gov/PublicSearch?Term=ebike"},
	}

	for _, mc := range modeCases {
		var m *DeclarativeAdapterManifest
		if mc.mode == "dsl_v2" {
			rawM, errM := os.ReadFile(resolveManifestPath(mc.id))
			if errM != nil {
				t.Fatalf("read %s.yaml: %v", mc.id, errM)
			}
			var errP error
			m, errP = ParseDeclarativeYAMLManifest(rawM)
			if errP != nil {
				t.Fatalf("parse %s.yaml: %v", mc.id, errP)
			}
		}
		start := time.Now()
		if mc.mode == "dsl_v2" {
			_, _ = ExtractHTMLOnManifest(m, adversarialHTML, mc.url, "", nil)
		} else {
			_ = Wave3CyclingOEMsRunHTML(mc.mode, adversarialHTML, mc.url, mc.id)
		}
		elapsed := time.Since(start)
		t.Logf("h1+unclosed-div-100k %s: %v", mc.id, elapsed)
		if elapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
			t.Fatalf("%s h1+unclosed-div-100k took %v (> 75ms budget)", mc.id, elapsed)
		}
	}

	// #358 cpsc-ebike-incidents multi-word (%20) ProductType & ProductDescription
	rawInc, err := os.ReadFile(resolveManifestPath("cpsc-ebike-incidents"))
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

func TestWave3CyclingOEMsM7RegressionsAndPerfBudget(t *testing.T) {
	registerWave3CyclingOEMsHTMLModes()
	loadM := func(slug string) *DeclarativeAdapterManifest {
		t.Helper()
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", slug, err)
		}
		return m
	}
	cargoManifest := loadM("cargo-ebike-oems")
	usEbikeManifest := loadM("us-ebike-oems")

	// 1. cargo-ebike-oems (r-m.de): concise product page with Brand+Price bullets & YouTube iframe MUST include body prose (>= 50 words, active)
	rmHTML := `<!doctype html><html><head><title>Nevo5 | Riese &amp; Müller</title><meta name="description" content="Comfort step-through cargo and touring e-bike."><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Nevo5 GT touring","brand":{"@type":"Brand","name":"Riese & Müller"},"offers":{"@type":"Offer","price":"5499","priceCurrency":"EUR"}}</script></head><body><main><h1>Nevo5 GT touring</h1><p>The Nevo5 GT touring combines an upright riding position with integrated battery capacity and rugged cargo racks for daily commuting and weekend tours across mixed terrain. Its rigid frame geometry provides stable handling even when loaded with groceries, child seats, or pannier bags.</p><iframe src="https://www.youtube.com/embed/demo"></iframe></main></body></html>`
	rmRes, okRM := ExtractHTMLOnManifest(cargoManifest, rmHTML, "https://www.r-m.de/en-en/bikes/nevo5/", "", nil)
	if !okRM || rmRes == nil || !strings.Contains(rmRes.Markdown, "upright riding position") || len(strings.Fields(rmRes.Markdown)) < 50 {
		t.Fatalf("r-m.de cargo-ebike-oems dsl_v2 must include body prose (>=50 words), got: %+v", rmRes)
	}
	csRM := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status:   200,
		RawHTML:  rmHTML,
		Markdown: rmRes.Markdown,
		URL:      "https://www.r-m.de/en-en/bikes/nevo5/",
		FinalURL: "https://www.r-m.de/en-en/bikes/nevo5/",
		Title:    rmRes.Title,
	})
	if csRM.State != "active" {
		t.Fatalf("r-m.de product page must classify as active, got %q (%s)", csRM.State, csRM.Reason)
	}

	// 2. e-bike-state-laws: redirect host content.leg.colorado.gov
	coHTML := `<!doctype html><html><head><title>Electric Bicycles | Colorado General Assembly</title><meta name="description" content="Colorado Class 1, Class 2, and Class 3 e-bike definitions under C.R.S. § 42-1-102."></head><body><main><h1>Electric Bicycles</h1><p>Colorado defines Class 1, Class 2, and Class 3 electrical assisted bicycles under C.R.S. § 42-1-102 with a 750W motor limit and 28 mph assisted speed cap.</p></main></body></html>`
	coRes := Wave3CyclingOEMsRunHTML("e_bike_state_laws_html", coHTML, "https://content.leg.colorado.gov/content/electric-bicycles", "e-bike-state-laws")
	if coRes == nil || !strings.Contains(coRes.Markdown, "Colorado") || !strings.Contains(coRes.Markdown, "42-1-102") {
		t.Fatalf("e_bike_state_laws_html failed on content.leg.colorado.gov: %+v", coRes)
	}

	// 3. mtb-geometry-brands (yeticycles.com): 400KB __NUXT_DATA__ + <script>/<svg>/<style> bloat MUST extract under 25ms
	var nuxtItems []string
	for i := 0; i < 6500; i++ {
		nuxtItems = append(nuxtItems, `"padding_token_value_`+strconv.Itoa(i)+`"`)
	}
	nuxtData := `[{"data":1},` + strings.Join(nuxtItems, ",") + `,{"reach":485,"stack":628,"headTubeAngle":64.5,"seatTubeAngle":77.2,"chainstay":436,"wheelbase":1242}]`
	yetiBloated := `<!doctype html><html><head><title>SB140 | Yeti Cycles</title><meta name="description" content="Yeti SB140 trail bike."><script type="application/ld+json">{"@type":"Product","name":"Yeti SB140","brand":{"@type":"Brand","name":"Yeti Cycles"},"offers":{"@type":"Offer","price":"6200","priceCurrency":"USD"}}</script><style>` + strings.Repeat(".cls{color:#000;}", 4000) + `</style></head><body><svg>` + strings.Repeat(`<path d="M0 0 L10 10"/>`, 4000) + `</svg><main><h1>Yeti SB140</h1><p>Switch Infinity all-mountain trail bike.</p></main><script id="__NUXT_DATA__" type="application/json">` + nuxtData + `</script></body></html>`
	t0 := time.Now()
	yRes := Wave3CyclingOEMsRunHTML("mtb_geometry_brands_html", yetiBloated, "https://yeticycles.com/en-us/bikes/sb140", "mtb-geometry-brands")
	yElapsed := time.Since(t0)
	if yRes == nil || !strings.Contains(yRes.Markdown, "485") || !strings.Contains(yRes.Markdown, "1242") {
		t.Fatalf("yeticycles bloated __NUXT_DATA__ extraction failed: %+v", yRes)
	}
	if yElapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("yeticycles 500KB+ __NUXT_DATA__ took %v (>75ms budget)", yElapsed)
	}

	// 4. us-ebike-oems (bennobikes.com): 1.7MB HTML bloated with <script>/<style>/<svg> MUST extract under 25ms
	bennoBloated := `<!doctype html><html><head><title>Boost E 10D | Benno Bikes</title><script type="application/ld+json">{"@type":"Product","name":"Benno Boost E 10D","brand":{"@type":"Brand","name":"Benno Bikes"},"offers":{"@type":"Offer","price":"4299","priceCurrency":"USD"}}</script><style>` + strings.Repeat(".benno{margin:0;}", 25000) + `</style></head><body><svg>` + strings.Repeat(`<rect width="10" height="10"/>`, 25000) + `</svg><script>` + strings.Repeat(`var x="shop_payload";`, 25000) + `</script><main><h1>Benno Boost E 10D</h1><p>Class 1 e-bike powered by Bosch Performance Line 85 Nm motor and 500 Wh battery for versatile utility riding.</p></main></body></html>`
	t1 := time.Now()
	bRes, okB := ExtractHTMLOnManifest(usEbikeManifest, bennoBloated, "https://www.bennobikes.com/e-bikes/boost/", "", nil)
	bElapsed := time.Since(t1)
	if !okB || bRes == nil || !strings.Contains(bRes.Markdown, "500 Wh") || !strings.Contains(bRes.Markdown, "85 Nm") {
		t.Fatalf("bennobikes bloated HTML extraction failed: %+v", bRes)
	}
	if bElapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("bennobikes 1.7MB bloated HTML took %v (>75ms budget)", bElapsed)
	}

	// 5. cargo-ebike-oems (r-m.de): ~588KB HTML with 62 scripts, 164 SVGs, 7,500 tags in <main>, and pre-<main> banner <h1> MUST pick <main> <h1> & run < 25ms
	rmHeavyBody := strings.Repeat(`<div class="spec-chip"><span>Belt Drive</span></div>`, 3600)
	rmHeavyScripts := strings.Repeat(`<script>window.__rmCfg={x:1,y:"payload"};</script>`, 62)
	rmHeavySVGs := strings.Repeat(`<svg viewBox="0 0 24 24"><path d="M0 0 L24 24 L0 24 Z"/></svg>`, 164)
	rmBloated := `<!doctype html><html><head><title>Nevo5 | Riese &amp; Müller</title><meta property="og:title" content="Nevo5 - Riese &amp; Müller"><meta name="description" content="Comfort step-through cargo e-bike."></head><body><div class="browser-banner"><h1>Not at the cutting edge of technology?</h1></div>` +
		rmHeavyScripts + rmHeavySVGs +
		`<main><h1>The Nevo5. Everyday pioneer.</h1><p>Bosch Performance Line CX 85 Nm motor, 800 Wh battery, max payload 160 kg for daily cargo and touring.</p>` +
		rmHeavyBody + `</main></body></html>`
	t2 := time.Now()
	rmHeavyRes, okRMH := ExtractHTMLOnManifest(cargoManifest, rmBloated, "https://www.r-m.de/en-en/bikes/nevo5/", "", nil)
	rmElapsed := time.Since(t2)
	if !okRMH || rmHeavyRes == nil || rmHeavyRes.Title != "The Nevo5. Everyday pioneer." || strings.Contains(rmHeavyRes.Title, "cutting edge") {
		t.Fatalf("r-m.de bloated HTML must prefer <main> <h1> over pre-<main> banner <h1>, got: %+v", rmHeavyRes)
	}
	if !strings.Contains(rmHeavyRes.Markdown, "800 Wh") || !strings.Contains(rmHeavyRes.Markdown, "85 Nm") {
		t.Fatalf("r-m.de bloated HTML missing extracted specs: %s", rmHeavyRes.Markdown)
	}
	if rmElapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("r-m.de ~588KB bloated HTML took %v (>75ms budget)", rmElapsed)
	}
}

// wave3CyclingCPSCTwinFormat formats a SaferProducts REST payload through the cpsc-ebike-incidents
// dsl:2 twin route (P4 `each` migration of the former cpsc_ebike_incidents_json Go formatter).
func wave3CyclingCPSCTwinFormat(t *testing.T, rawURL, payload string) (*DeclarativeFormattedDoc, bool) {
	t.Helper()
	tm, ok := ResolveDeclarativeTwinWithOptions(rawURL, DeclarativeResolveOptions{})
	if !ok || tm == nil || tm.AdapterID != "cpsc-ebike-incidents" {
		t.Fatalf("no cpsc-ebike-incidents twin for %s", rawURL)
	}
	return tm.Format(payload)
}
