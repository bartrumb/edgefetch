package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wave3CycDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3CycResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3CyclingComponentsManifestsAndRouting(t *testing.T) {
	catO1IDs := []string{
		"fox-ridefox",
		"park-tool",
		"ifixit",
		"ebike-drive-systems",
		"specialized-turbo-support",
		"bicycle-tire-specs",
		"wheel-hub-specs",
		"bicycle-brake-docs",
		"suspension-cockpit-compat",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)
	for _, id := range catO1IDs {
		raw, err := os.ReadFile(filepath.Join("manifests", id+".yaml"))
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
		if len(m.ExampleURLs) == 0 {
			t.Fatalf("%s.yaml missing exampleUrls", id)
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

	// Verify strict disjointness from existing cycling/help manifests
	for _, existingID := range []string{
		"specialized", "sram-docs", "sram-models", "bosch-ebike-help",
		"giant-liv-bikes", "tq-ebike", "ebike-state-laws", "cpsc-ebike-battery",
	} {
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
			if catOwner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat O1 %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}

	// #347 owns hopetech.com / www.hopetech.com exclusively; #348 must NOT claim it
	if owner := claimedDomains["hopetech.com"]; owner != "wheel-hub-specs" {
		t.Fatalf("expected hopetech.com owner wheel-hub-specs, got %q", owner)
	}
	if owner := claimedDomains["www.hopetech.com"]; owner != "wheel-hub-specs" {
		t.Fatalf("expected www.hopetech.com owner wheel-hub-specs, got %q", owner)
	}
	for _, d := range byID["bicycle-brake-docs"].Domains {
		if strings.Contains(strings.ToLower(d), "hopetech") {
			t.Fatalf("bicycle-brake-docs must not claim %q", d)
		}
	}

	// #345 specialized-turbo-support claims support.specialized.com ONLY
	sts := byID["specialized-turbo-support"]
	if len(sts.Domains) != 1 || sts.Domains[0] != "support.specialized.com" {
		t.Fatalf("specialized-turbo-support must claim support.specialized.com only, got %v", sts.Domains)
	}

	// #343 ifixit twin route resolution for guides & wikis
	ifx := byID["ifixit"]
	if tm, ok := wave3CycResolveManifest(t, ifx, "https://www.ifixit.com/api/2.0/guides/1"); !ok || tm.route.Extract.JSONMode != "ifixit_json" {
		t.Fatalf("ifixit /api/2.0/guides/1 route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3CycResolveManifest(t, ifx, "https://www.ifixit.com/api/2.0/wikis/CATEGORY/Bicycle"); !ok || tm.route.Extract.JSONMode != "ifixit_json" {
		t.Fatalf("ifixit /api/2.0/wikis/CATEGORY/Bicycle route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3CycResolveManifest(t, ifx, "https://www.ifixit.com/Guide/Bicycle+Chain+Replacement/41537"); ok || tm != nil {
		t.Fatalf("ifixit HTML guide URL should fall through to htmlRoutes: %+v", tm)
	}
}

func TestWave3CyclingComponentsModeRegistrationAndIFixitJSON(t *testing.T) {
	registerWave3CyclingComponentsHTMLModes()
	RegisterWave3CyclingComponentsHTMLModes()

	htmlModes := []string{
		"fox_ridefox_html",
		"park_tool_html",
		"ifixit_html",
		"ebike_drive_systems_html",
		"specialized_turbo_support_html",
		"bicycle_tire_specs_html",
		"wheel_hub_specs_html",
		"bicycle_brake_docs_html",
		"suspension_cockpit_compat_html",
	}
	for _, hm := range htmlModes {
		if !IsWave3CyclingComponentsHTMLMode(hm) {
			t.Fatalf("IsWave3CyclingComponentsHTMLMode(%q) = false", hm)
		}
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
	}
	if !IsWave3CyclingComponentsJSONMode("ifixit_json") || IsWave3CyclingComponentsJSONMode("unknown_json") {
		t.Fatalf("IsWave3CyclingComponentsJSONMode check failed")
	}

	// Guide JSON
	guidePayload := `{"guideid":41537,"title":"Bicycle Chain Replacement","category":"Bicycle","subject":"Chain","difficulty":"Moderate","time_required":"15 - 30 minutes","summary":"Replace a worn chain.","url":"https://www.ifixit.com/Guide/Bicycle+Chain+Replacement/41537","tools":[{"text":"Chain Tool"}],"parts":[{"text":"11-Speed Chain"}],"steps":[{"stepid":1,"title":"Break Chain","lines":[{"text_raw":"Use chain tool to push pin."}]}]}`
	rawDoc, ok := FormatWave3CyclingComponentsJSONMode("ifixit_json", []byte(guidePayload), nil, "https://www.ifixit.com/api/2.0/guides/41537")
	if !ok {
		t.Fatalf("ifixit_json guide formatting failed")
	}
	doc := wave3CycDecodeDoc(t, rawDoc)
	if doc.Title != "Bicycle Chain Replacement" || !strings.Contains(doc.Markdown, "Chain Tool") || !strings.Contains(doc.Markdown, "Break Chain") {
		t.Fatalf("unexpected ifixit guide output: %+v", doc)
	}

	// Wiki JSON
	wikiPayload := `{"wikiid":12,"namespace":"CATEGORY","title":"Bicycle","description":"Bicycle repair hub","ancestors":["Root"],"contents_rendered":"<p>Maintain drivetrains, brakes, and wheels.</p>","url":"https://www.ifixit.com/Wiki/Bicycle"}`
	wikiRaw, okW := FormatWave3CyclingComponentsJSONMode("ifixit_json", []byte(wikiPayload), nil, "https://www.ifixit.com/api/2.0/wikis/CATEGORY/Bicycle")
	if !okW || !strings.Contains(wikiRaw, "Maintain drivetrains") {
		t.Fatalf("ifixit_json wiki formatting failed: ok=%v raw=%s", okW, wikiRaw)
	}

	// Error JSON rejection
	if _, negOK := FormatWave3CyclingComponentsJSONMode("ifixit_json", []byte(`{"error":true,"message":"Guide not found"}`), nil, "https://www.ifixit.com/api/2.0/guides/99999999"); negOK {
		t.Fatalf("ifixit_json must reject error JSON")
	}
}

func TestWave3CyclingComponentsETRTOAndAllNineHTMLExtractors(t *testing.T) {
	// 1. Strict ISO 5775 ETRTO validation unit checks
	validETRTOTests := []string{"23-622", "28-622", "40-622", "63-622", "58-584", "63-584", "57-559", "61-406", "37-349", "42-635"}
	for _, tc := range validETRTOTests {
		if norm, ok := IsValidISO5775ETRTO(tc); !ok || norm != tc {
			t.Fatalf("expected valid ISO 5775 ETRTO %q, got ok=%v norm=%q", tc, ok, norm)
		}
	}
	invalidETRTOTests := []string{"25-145", "96-160", "40-700", "45-700", "11-654", "17-622", "131-622", "19-999", "60-600"}
	for _, tc := range invalidETRTOTests {
		if norm, ok := IsValidISO5775ETRTO(tc); ok {
			t.Fatalf("expected invalid ETRTO %q to be rejected, got %q", tc, norm)
		}
	}

	// 2. #346 Teravail data-row ("700 x 40-700") & Maxxis false-positive ETRTO rejection
	teravailHTML := `<!doctype html><html><head><title>Cannonball Gen 2 Tire | Teravail</title><script type="application/ld+json">{"@type":"Product","name":"Cannonball","sku":"TR7040","gtin":"1234567","gtin12":"708752291100","offers":{"price":"65.00","priceCurrency":"USD"}}</script></head><body><main><h1>Cannonball Gen 2</h1><div data-row="Black-Tan / Light &amp; Supple / 700 x 40-700">60 TPI / Light &amp; Supple / Tubeless Ready</div><p>Valid ETRTO 42-622, non-ETRTO SKU 25-145.</p></main></body></html>`
	tRes := Wave3CyclingComponentsRunHTML("bicycle_tire_specs_html", teravailHTML, "https://www.teravail.com/products/cannonball-gen-2-tire", "bicycle-tire-specs")
	if tRes == nil {
		t.Fatalf("teravail bicycle_tire_specs_html returned nil")
	}
	if !strings.Contains(tRes.Markdown, "42-622") || strings.Contains(tRes.Markdown, "ETRTO (ISO 5775): 40-700") || strings.Contains(tRes.Markdown, "25-145,") {
		t.Fatalf("unexpected ETRTO filtering in teravail output: %s", tRes.Markdown)
	}
	if !strings.Contains(tRes.Markdown, "700 x 40") || !strings.Contains(tRes.Markdown, "60 TPI") || !strings.Contains(tRes.Markdown, "Light & Supple") {
		t.Fatalf("missing Teravail imperial/TPI/compound specs: %s", tRes.Markdown)
	}
	if tRes.Records[0]["gtin"] != "708752291100" {
		t.Fatalf("expected strict 12-digit GTIN fallback (ignoring 7-digit), got %+v", tRes.Records[0])
	}

	// 3. #341 FOX RideFOX
	foxHTML := `<!doctype html><html><head><title>2019 FACTORY SERIES FLOAT</title></head><body><main><h1>2019 FACTORY SERIES FLOAT</h1><p>Tune ID: DKC6, GRIP2 damper, 160 mm travel.</p><dl><dt>Service Interval</dt><dd>125 hours</dd></dl></main></body></html>`
	foxRes, okFox := RunWave3CyclingComponentsHTMLMode("fox_ridefox_html", foxHTML, "https://tech.ridefox.com/bike/search/code/DKC6")
	if !okFox || !strings.Contains(foxRes, "DKC6") || !strings.Contains(foxRes, "125 hours") {
		t.Fatalf("fox_ridefox_html failed: ok=%v res=%s", okFox, foxRes)
	}

	// 4. #342 Park Tool
	ptHTML := `<!doctype html><html><head><title>Rear Derailleur Adjustment</title></head><body><article><h1>Rear Derailleur Adjustment</h1><ul class="tools-needed"><li>4mm Hex</li></ul><ol><li>Shift to smallest cog.</li><li>Set H-limit screw.</li></ol></article></body></html>`
	ptRes, okPT := RunWave3CyclingComponentsHTMLMode("park_tool_html", ptHTML, "https://www.parktool.com/en-us/blog/repair-help/rear-derailleur-adjustment")
	if !okPT || !strings.Contains(ptRes, "4mm Hex") || !strings.Contains(ptRes, "H-limit screw") {
		t.Fatalf("park_tool_html failed: ok=%v res=%s", okPT, ptRes)
	}

	// 5. #343 iFixit HTML fallback
	ifxHTML := `<!doctype html><html><head><title>Chain Replacement - iFixit</title></head><body><main><h1>Bicycle Chain Replacement</h1><ul class="tools-list"><li>Chain Tool</li></ul><ol class="steps"><li>Open quick link.</li></ol></main></body></html>`
	if ifxRes, okIfx := RunWave3CyclingComponentsHTMLMode("ifixit_html", ifxHTML, "https://www.ifixit.com/Guide/Bicycle+Chain+Replacement/41537"); !okIfx || !strings.Contains(ifxRes, "Chain Tool") {
		t.Fatalf("ifixit_html failed: ok=%v res=%s", okIfx, ifxRes)
	}

	// 6. #344 E-Bike Drive Systems (including QORE with salesforce/aura + valid JSON-LD & content)
	qoreHTML := `<!doctype html><html><head><title>QORE by YMESG Drive System</title><script type="application/ld+json">{"@type":"Product","name":"QORE Drive Unit"}</script><script src="/aura/salesforce/aura.js"></script></head><body><main><h1>QORE Drive Unit</h1><p>95 Nm torque, 36 V, 725 Wh battery integration.</p></main></body></html>`
	if qRes, okQ := RunWave3CyclingComponentsHTMLMode("ebike_drive_systems_html", qoreHTML, "https://www.qore-system.de/"); !okQ || !strings.Contains(qRes, "95") || !strings.Contains(qRes, "725") {
		t.Fatalf("ebike_drive_systems_html QORE failed: ok=%v res=%s", okQ, qRes)
	}

	// 7. #345 Specialized Turbo Support (rendered KB article succeeds; eGain launcher & API-GW 403 fail)
	stsHTML := `<!doctype html><html><head><title>Turbo Diagnostic Codes</title></head><body><article class="kb-article"><h1>Turbo Diagnostic Codes</h1><p>Inspect MasterMind TCU battery LED codes.</p></article></body></html>`
	if stsRes, okSTS := RunWave3CyclingComponentsHTMLMode("specialized_turbo_support_html", stsHTML, "https://support.specialized.com/kb/sp_en-us/diagnostics"); !okSTS || !strings.Contains(stsRes, "MasterMind TCU") {
		t.Fatalf("specialized_turbo_support_html failed: ok=%v res=%s", okSTS, stsRes)
	}
	egainShell := `<!doctype html><html><head><title></title><script>var egGlobal={};parseLaunchParams();saveParamsAndLoadPage();</script></head><body><p class="loading_container"><span>.</span></p></body></html>`
	if bad := Wave3CyclingComponentsRunHTML("specialized_turbo_support_html", egainShell, "https://support.specialized.com/kb/sp_en-us/home", "specialized-turbo-support"); bad != nil {
		t.Fatalf("specialized_turbo_support_html must reject eGain launcher shell, got %+v", bad)
	}
	if badGW := Wave3CyclingComponentsRunHTML("specialized_turbo_support_html", `{"message":"Missing Authentication Token"}`, "https://support.specialized.com/home", "specialized-turbo-support"); badGW != nil {
		t.Fatalf("specialized_turbo_support_html must reject API Gateway 403 JSON, got %+v", badGW)
	}

	// 8. #347, #348, #349 Cloudflare Turnstile script tag inside valid 200 product page MUST succeed,
	// while minimal "Just a moment..." challenge page MUST be rejected.
	i9WithCF := `<!doctype html><html><head><title>Sector AL | Industry Nine</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></head><body><main><h1>Industry Nine Hydra Sector AL</h1><p>148 mm Boost spacing, 690 POE engagement, 28H, XD and Micro Spline freehubs.</p></main></body></html>`
	if i9Res, okI9 := RunWave3CyclingComponentsHTMLMode("wheel_hub_specs_html", i9WithCF, "https://industrynine.com/products/sector-al"); !okI9 || !strings.Contains(i9Res, "148") || !strings.Contains(i9Res, "Micro Spline") {
		t.Fatalf("wheel_hub_specs_html must allow valid 200 product page with CF script tags: ok=%v res=%s", okI9, i9Res)
	}

	tektroWithCF := `<!doctype html><html><head><title>Tektro HD-M275</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><main><h1>Tektro HD-M275 Hydraulic Disc Brake</h1><p>2-piston caliper, Mineral Oil, 160 mm and 180 mm rotors (1.8 mm thickness).</p></main></body></html>`
	if tkRes, okTK := RunWave3CyclingComponentsHTMLMode("bicycle_brake_docs_html", tektroWithCF, "https://tektro.com/en/product/315"); !okTK || !strings.Contains(tkRes, "Mineral Oil") || !strings.Contains(tkRes, "180") {
		t.Fatalf("bicycle_brake_docs_html must allow valid 200 product page with CF script tags: ok=%v res=%s", okTK, tkRes)
	}

	wtWithCF := `<!doctype html><html><head><title>Drop-Stop Chainrings | Wolf Tooth</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><main><h1>Direct Mount Drop-Stop Chainring</h1><p>Compatible with 104 BCD, 110 BCD, and Cinch cranks; SHIS IS41 headset spacers.</p></main></body></html>`
	if wtRes, okWT := RunWave3CyclingComponentsHTMLMode("suspension_cockpit_compat_html", wtWithCF, "https://www.wolftoothcomponents.com/collections/chainrings"); !okWT || !strings.Contains(wtRes, "104 BCD") || !strings.Contains(wtRes, "IS41") {
		t.Fatalf("suspension_cockpit_compat_html must allow valid 200 product page with CF script tags: ok=%v res=%s", okWT, wtRes)
	}

	cfChallenge := `<!doctype html><html><head><title>Just a moment...</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><div id="cf-browser-verification">Checking your browser</div></body></html>`
	for _, hm := range []string{"wheel_hub_specs_html", "bicycle_brake_docs_html", "suspension_cockpit_compat_html"} {
		if badCF := Wave3CyclingComponentsRunHTML(hm, cfChallenge, "https://example.com/", ""); badCF != nil {
			t.Fatalf("%s must reject minimal Cloudflare challenge page, got %+v", hm, badCF)
		}
	}

	// 9. Adversarial 100 KB HTML latency check (<50ms across all 9 HTML modes)
	adv := `<!doctype html><html><head><title>Home</title></head><body>` + strings.Repeat("<div><span>noise</span></div>", 4500) + `</body></html>`
	for _, hm := range []string{
		"fox_ridefox_html",
		"park_tool_html",
		"ifixit_html",
		"ebike_drive_systems_html",
		"specialized_turbo_support_html",
		"bicycle_tire_specs_html",
		"wheel_hub_specs_html",
		"bicycle_brake_docs_html",
		"suspension_cockpit_compat_html",
	} {
		t0 := time.Now()
		if got := Wave3CyclingComponentsRunHTML(hm, adv, "https://example.org/", ""); got != nil {
			t.Fatalf("%s adversarial noise shell returned non-nil: %+v", hm, got)
		}
		if elapsed := time.Since(t0); elapsed > 50*time.Millisecond*time.Duration(extractRaceSlowdown) {
			t.Fatalf("%s adversarial 100KB payload took %v (>50ms)", hm, elapsed)
		}
	}
}

func TestWave3CyclingComponentsFixturesParity(t *testing.T) {
	type fixtureNegative struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type adapterFixture struct {
		AdapterID              string            `json:"adapterId"`
		Mode                   string            `json:"mode"`
		InputURL               string            `json:"inputUrl"`
		ExpectedFetchURL       string            `json:"expectedFetchUrl"`
		MockPayload            string            `json:"mockPayload"`
		ExpectTitleIncludes    string            `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string          `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNegative `json:"negativeCases"`
	}

	modeByID := map[string]string{
		"fox-ridefox":               "fox_ridefox_html",
		"park-tool":                 "park_tool_html",
		"ifixit":                    "ifixit_json",
		"ebike-drive-systems":       "ebike_drive_systems_html",
		"specialized-turbo-support": "specialized_turbo_support_html",
		"bicycle-tire-specs":        "bicycle_tire_specs_html",
		"wheel-hub-specs":           "wheel_hub_specs_html",
		"bicycle-brake-docs":        "bicycle_brake_docs_html",
		"suspension-cockpit-compat": "suspension_cockpit_compat_html",
	}

	for id, mode := range modeByID {
		fxPath := filepath.Join("..", "..", "hub", "test", "fixtures", "adapters", id+".json")
		raw, err := os.ReadFile(fxPath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", fxPath, err)
		}
		var fx adapterFixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", fxPath, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("%s: adapterId=%q want %q", fxPath, fx.AdapterID, id)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s: expected >= 4 negativeCases, got %d", fxPath, len(fx.NegativeCases))
		}

		if fx.Mode == "twin" {
			docRaw, ok := FormatWave3CyclingComponentsJSONMode(mode, []byte(fx.MockPayload), nil, fx.InputURL)
			if !ok {
				t.Fatalf("%s: golden twin format failed", id)
			}
			doc := wave3CycDecodeDoc(t, docRaw)
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q\nmd=%s", id, needle, doc.Markdown)
				}
			}
		} else {
			res := Wave3CyclingComponentsRunHTML(mode, fx.MockPayload, fx.InputURL, id)
			if res == nil {
				t.Fatalf("%s: golden HTML extraction returned nil", id)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q\nmd=%s", id, needle, res.Markdown)
				}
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
			if fx.Mode == "twin" {
				if _, ok := FormatWave3CyclingComponentsJSONMode(mode, []byte(nc.Payload), nil, ncURL); ok {
					t.Fatalf("%s negativeCase %q must not succeed as JSON", id, nc.Name)
				}
				if bad := Wave3CyclingComponentsRunHTML("ifixit_html", nc.Payload, ncURL, id); bad != nil {
					t.Fatalf("%s negativeCase %q must not succeed as HTML", id, nc.Name)
				}
			} else {
				if bad := Wave3CyclingComponentsRunHTML(mode, nc.Payload, ncURL, id); bad != nil {
					t.Fatalf("%s negativeCase %q must not succeed, got %+v", id, nc.Name, bad)
				}
			}
		}
	}
}

func TestWave3CyclingComponentsM7PerfBudget(t *testing.T) {
	registerWave3CyclingComponentsHTMLModes()
	scriptBloat := `<script>` + strings.Repeat(`window.__themeData={a:1,b:"chainring"};`, 15000) + `</script>`
	styleBloat := `<style>` + strings.Repeat(`.product-card{display:flex;padding:8px;}`, 15000) + `</style>`
	svgBloat := `<svg>` + strings.Repeat(`<path d="M1 1 L20 20"/>`, 15000) + `</svg>`

	// 1. suspension-cockpit-compat (wolftoothcomponents.com ~1.6MB bloated HTML) -> < 25ms
	wtBloated := `<!doctype html><html><head><title>Drop-Stop Chainrings | Wolf Tooth</title><script type="application/ld+json">{"@type":"Product","name":"Wolf Tooth Drop-Stop Chainring","brand":{"@type":"Brand","name":"Wolf Tooth"},"offers":{"@type":"Offer","price":"79.95","priceCurrency":"USD"}}</script>` + styleBloat + `</head><body>` + svgBloat + scriptBloat + `<main><h1>Wolf Tooth Drop-Stop Chainrings</h1><p>Fits 104 BCD and 110 BCD cranks; IS41 headset compatibility.</p></main></body></html>`
	t0 := time.Now()
	wtRes := Wave3CyclingComponentsRunHTML("suspension_cockpit_compat_html", wtBloated, "https://www.wolftoothcomponents.com/collections/chainrings", "suspension-cockpit-compat")
	wtElapsed := time.Since(t0)
	if wtRes == nil || !strings.Contains(wtRes.Markdown, "104 BCD") || !strings.Contains(wtRes.Markdown, "IS41") {
		t.Fatalf("wolftooth bloated HTML extraction failed: %+v", wtRes)
	}
	if wtElapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("wolftooth bloated HTML took %v (>25ms budget)", wtElapsed)
	}

	// 2. bicycle-tire-specs (continental-tires.com bloated HTML) -> < 25ms
	contiBloated := `<!doctype html><html><head><title>Grand Prix 5000 S TR | Continental</title><script type="application/ld+json">{"@type":"Product","name":"Continental Grand Prix 5000 S TR","brand":{"@type":"Brand","name":"Continental"}}</script>` + styleBloat + `</head><body>` + svgBloat + scriptBloat + `<main><h1>Grand Prix 5000 S TR</h1><p>BlackChili compound, 220 TPI, Tubeless Ready, ETRTO 28-622 (700x28C).</p></main></body></html>`
	t1 := time.Now()
	ctRes := Wave3CyclingComponentsRunHTML("bicycle_tire_specs_html", contiBloated, "https://www.continental-tires.com/products/b2c/bicycle/tires/grand-prix-5000-s-tr/", "bicycle-tire-specs")
	ctElapsed := time.Since(t1)
	if ctRes == nil || !strings.Contains(ctRes.Markdown, "28-622") || !strings.Contains(ctRes.Markdown, "BlackChili") {
		t.Fatalf("continental bloated HTML extraction failed: %+v", ctRes)
	}
	if ctElapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("continental bloated HTML took %v (>25ms budget)", ctElapsed)
	}

	// 3. suspension-cockpit-compat (pushindustries.com Shopify+Shogun shell with Product JSON-LD + var meta)
	pushHTML := `<!doctype html><html><head><title>ELEVENSIX (S-Series) | PUSH Industries</title><meta name="description" content=""/><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"ELEVENSIX (S-Series)","brand":{"@type":"Brand","name":"PUSH Industries"},"description":"<div class=\"shogun-root\"> </div>","offers":{"@type":"Offer","priceCurrency":"USD","price":1300.0,"availability":"http://schema.org/InStock"}}</script><script>var meta = {"product":{"id":12345,"type":"ELEVENSIX Rear Shock","vendor":"PUSH Industries"}};</script></head><body><h1>ELEVENSIX (S-Series)</h1><div class="shogun-root"></div></body></html>`
	pushRes := Wave3CyclingComponentsRunHTML("suspension_cockpit_compat_html", pushHTML, "https://www.pushindustries.com/products/elevensix", "suspension-cockpit-compat")
	if pushRes == nil || pushRes.ExtractorID != "suspension-cockpit-compat" ||
		!strings.Contains(pushRes.Markdown, "PUSH Industries") ||
		!strings.Contains(pushRes.Markdown, "1300.00") ||
		!strings.Contains(pushRes.Markdown, "ELEVENSIX Rear Shock") {
		t.Fatalf("suspension-cockpit-compat failed on Shopify+Shogun Product JSON-LD page: %+v", pushRes)
	}
	// Negative page without Product JSON-LD / specs MUST still return nil
	pushEmpty := `<!doctype html><html><head><title>Empty Page</title></head><body><h1>Empty Page</h1><div class="shogun-root"></div></body></html>`
	if negPush := Wave3CyclingComponentsRunHTML("suspension_cockpit_compat_html", pushEmpty, "https://www.pushindustries.com/products/empty", "suspension-cockpit-compat"); negPush != nil {
		t.Fatalf("suspension-cockpit-compat must return nil without Product JSON-LD or specs, got: %+v", negPush)
	}
}
