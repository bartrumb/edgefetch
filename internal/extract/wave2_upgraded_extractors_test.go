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

func wave2UpgradedDecodeHTML(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal DeclarativePostFetchResult: %v\nraw=%s", err, raw)
	}
	return &res
}

func wave2UpgradedDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2UpgradedResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave2UpgradedAllDiskManifestsZeroDetectOnlyAndValid(t *testing.T) {
	entries := readAllManifestYAMLsForTest(t)
	var all []DeclarativeAdapterManifest
	byID := make(map[string]*DeclarativeAdapterManifest)
	for _, ent := range entries {
		m, pErr := ParseDeclarativeYAMLManifest(ent.Raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", ent.Label, pErr)
		}
		if m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s still contains retired detect-only configuration (auth_mode=%q)", ent.Label, m.AuthMode)
		}
		all = append(all, *m)
		mCopy := *m
		byID[m.ID] = &mCopy
	}
	if vErr := ValidateDeclarativeManifestSetClaims(all); vErr != nil {
		t.Fatalf("ValidateDeclarativeManifests failed: %v", vErr)
	}

	// Verify specific Rule 1 / Domain Coordination / Politeness invariants for all 7 upgraded manifests
	costco := byID["costco-sams-club"]
	if costco == nil || costco.AuthMode != "html" || costco.MinIntervalMs < 3000 || costco.MaxConcurrent != 1 || !costco.StrictRobots {
		t.Fatalf("costco-sams-club policy mismatch: %+v", costco)
	}

	dining := byID["dining-reservations"]
	if dining == nil || dining.AuthMode != "html" || dining.MinIntervalMs < 2000 || dining.MaxConcurrent != 1 || !dining.StrictRobots {
		t.Fatalf("dining-reservations policy mismatch: %+v", dining)
	}
	for _, d := range dining.Domains {
		if d == "order.toasttab.com" || strings.Contains(d, "*") {
			t.Fatalf("dining-reservations must keep order.toasttab.com and *.toasttab.com unclaimed (found %q)", d)
		}
	}

	target := byID["target"]
	if target == nil || target.AuthMode != "html" || target.MinIntervalMs < 2000 || target.MaxConcurrent != 1 || !target.StrictRobots || len(target.Routes) != 0 {
		t.Fatalf("target policy/routes mismatch: %+v", target)
	}

	espn := byID["ncaa-espn"]
	if espn == nil || espn.AuthMode != "pub" || !espn.StrictRobots || len(espn.Routes) == 0 || len(espn.HTMLRoutes) == 0 {
		t.Fatalf("ncaa-espn contract mismatch: %+v", espn)
	}
	if tm, ok := wave2UpgradedResolveManifest(t, espn, "https://www.espn.com/mlb/story/_/id/50328768/free-agency"); ok || tm != nil {
		t.Fatalf("ncaa-espn must NOT rewrite www.espn.com HTML to site.api.espn.com, got %+v", tm)
	}
	if tm, ok := wave2UpgradedResolveManifest(t, espn, "https://sports.core.api.espn.com/v2/sports/football/leagues/nfl"); !ok || tm.route.DSLV2 == nil || tm.ExtractMode() != "" {
		t.Fatalf("ncaa-espn sports.core.api.espn.com twin mismatch: ok=%v tm=%+v", ok, tm)
	}

	finra := byID["finra-brokercheck"]
	if finra == nil || finra.AuthMode != "pub" || finra.MinIntervalMs < 1000 || len(finra.Routes) < 3 || len(finra.HTMLRoutes) == 0 {
		t.Fatalf("finra-brokercheck contract mismatch: %+v", finra)
	}
	if tm, ok := wave2UpgradedResolveManifest(t, finra, "https://brokercheck.finra.org/individual/summary/810315"); !ok || tm.FetchURL != "https://api.brokercheck.finra.org/search/individual/810315" || tm.route.DSLV2 == nil || tm.ExtractMode() != "" {
		t.Fatalf("finra individual twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave2UpgradedResolveManifest(t, finra, "https://brokercheck.finra.org/firm/summary/79"); !ok || tm.FetchURL != "https://api.brokercheck.finra.org/search/firm/79" {
		t.Fatalf("finra firm twin mismatch: ok=%v tm=%+v", ok, tm)
	}

	pacer := byID["pacer-case-locator"]
	if pacer == nil || pacer.AuthMode != "html" || pacer.MinIntervalMs < 1500 || !pacer.StrictRobots {
		t.Fatalf("pacer-case-locator policy mismatch: %+v", pacer)
	}

	sc := byID["state-court-portals"]
	if sc == nil || sc.AuthMode != "html" || sc.MinIntervalMs < 2000 || sc.MaxConcurrent != 1 || !sc.StrictRobots {
		t.Fatalf("state-court-portals policy mismatch: %+v", sc)
	}
	for _, d := range sc.Domains {
		if d == "search.txcourts.gov" {
			t.Fatalf("state-court-portals must NEVER claim search.txcourts.gov (robots.txt Disallow: /)")
		}
	}
}

func TestWave2UpgradedHTMLExtractorsAndModeRegistration(t *testing.T) {
	modes := []string{
		"costco_sams_club_html",
		"target_html",
		"ncaa_espn_html",
		"pacer_case_locator_html",
		"state_court_portals_html",
	}
	for _, m := range modes {
		if !IsWave2UpgradedHTMLMode(m) {
			t.Fatalf("IsWave2UpgradedHTMLMode(%q) = false", m)
		}
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing mode %q", m)
		}
	}

	// FINRA BrokerCheck HTML route migrated to pure-data dsl:2 (mode: dsl_v2)
	finraRaw, errFinra := os.ReadFile(resolveManifestPath("finra-brokercheck"))
	if errFinra != nil {
		t.Fatalf("read finra-brokercheck.yaml: %v", errFinra)
	}
	finraManifest, errFinraP := ParseDeclarativeYAMLManifest(finraRaw)
	if errFinraP != nil {
		t.Fatalf("parse finra-brokercheck.yaml: %v", errFinraP)
	}
	finraHTML := `<!doctype html><html><head><title>GOLDMAN SACHS &amp; CO. LLC | BrokerCheck</title></head><body><h1>GOLDMAN SACHS &amp; CO. LLC</h1><main><p>Registered broker-dealer and investment adviser summary report with CRD #361 regulatory disclosures.</p></main></body></html>`
	finraHTMLRes, okFinraHTML := ExtractHTMLOnManifest(finraManifest, finraHTML, "https://brokercheck.finra.org/firm/summary/361", "", nil)
	if !okFinraHTML || finraHTMLRes == nil || finraHTMLRes.Title != "GOLDMAN SACHS & CO. LLC" || !strings.Contains(finraHTMLRes.Markdown, "CRD #361") {
		t.Fatalf("finra-brokercheck dsl_v2 HTML failed: ok=%v res=%+v", okFinraHTML, finraHTMLRes)
	}
	if _, okFinraShell := ExtractHTMLOnManifest(finraManifest, `<!doctype html><html><head><title>BrokerCheck</title></head><body><app-root></app-root></body></html>`, "https://brokercheck.finra.org/firm/summary/361", "", nil); okFinraShell {
		t.Fatalf("finra-brokercheck dsl_v2 HTML must reject empty <app-root> CSR shell")
	}

	// 1. Costco Product JSON-LD + Sam's Club __NEXT_DATA__ + invalid GTIN rejected
	samsNext := `<!doctype html><html><head><title>Widget - Samsclub.com</title></head><body><h1>Sam's Widget</h1><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"initialData":{"data":{"product":{"usItemId":"20020700393","name":"Sam's Trail Cooler","brand":"MemberMark","upc":"INVALID123","availabilityStatus":"IN_STOCK","priceInfo":{"currentPrice":{"price":129.99,"currencyUnit":"USD"}}}}}}}}</script></body></html>`
	rawSams, okSams := RunWave2UpgradedHTMLMode("costco_sams_club_html", samsNext, "https://www.samsclub.com/ip/trail-cooler/20020700393")
	if !okSams {
		t.Fatalf("costco_sams_club_html failed on Sam's __NEXT_DATA__")
	}
	resSams := wave2UpgradedDecodeHTML(t, rawSams)
	if resSams.Title != "Sam's Trail Cooler" || resSams.Records[0]["price"] != "129.99" {
		t.Fatalf("unexpected Sam's result: %+v", resSams)
	}
	if _, hasGTIN := resSams.Records[0]["gtin"]; hasGTIN {
		t.Fatalf("invalid GTIN should be omitted per Rule 4: %+v", resSams.Records[0])
	}

	// 2. Target: BOTH entity-encoded ld&#x2B;json AND live SSR HTML without JSON-LD
	targetLD := `<!doctype html><html><head><title>Target Demo</title><script type="application/ld&#x2B;json">{"@type":"Product","name":"Target Coffee Maker","sku":"136001","gtin12":"012345678905","offers":{"price":"49.99","priceCurrency":"USD"}}</script></head><body><div id="root"></div></body></html>`
	rawTLD, okTLD := RunWave2UpgradedHTMLMode("target_html", targetLD, "https://www.target.com/p/coffee/-/A-136001")
	if !okTLD || !strings.Contains(rawTLD, "Target Coffee Maker") || !strings.Contains(rawTLD, "012345678905") {
		t.Fatalf("target_html failed on ld&#x2B;json: ok=%v raw=%s", okTLD, rawTLD)
	}
	targetSSR := `<!doctype html><html><head><title>Pull-Over Hoodie : Target</title><link rel="canonical" href="https://www.target.com/p/uam-hoodie/-/A-1000000076"><meta name="description" content="Official collegiate pullover hoodie."></head><body><h1>Men's UAM Pull-Over Hoodie</h1><script>window.__TGT_DATA__={"primary_brand":{"name":"NCAA"},"formatted_current_price":"$44.99"};</script></body></html>`
	rawTSSR, okTSSR := RunWave2UpgradedHTMLMode("target_html", targetSSR, "https://www.target.com/p/uam-hoodie/-/A-1000000076")
	if !okTSSR || !strings.Contains(rawTSSR, "1000000076") || !strings.Contains(rawTSSR, "NCAA") || !strings.Contains(rawTSSR, "44.99 USD") {
		t.Fatalf("target_html failed on live SSR without JSON-LD: ok=%v raw=%s", okTSSR, rawTSSR)
	}

	// 3. NCAA/ESPN __espnfitt__ scoreboard hydration (capped at 25) + NCAA turner_metadata
	var evts []string
	for i := 1; i <= 28; i++ {
		evts = append(evts, fmt.Sprintf(`{"id":"%d","shortName":"TEAM%d @ HOME%d","date":"2026-11-28T18:00Z","status":{"detail":"Final"},"competitors":[{"abbrev":"T%d","score":"21"},{"abbrev":"H%d","score":"17"}]}`, 4000+i, i, i, i, i))
	}
	espnBoard := `<!doctype html><html><head><title>NFL Scoreboard - ESPN</title></head><body><h1>NFL Scoreboard</h1><script>window['__espnfitt__']={"page":{"content":{"scoreboard":{"evts":[` + strings.Join(evts, ",") + `]}}}};` + `</script></body></html>`
	rawBoard, okBoard := RunWave2UpgradedHTMLMode("ncaa_espn_html", espnBoard, "https://www.espn.com/nfl/scoreboard")
	if !okBoard {
		t.Fatalf("ncaa_espn_html failed on __espnfitt__ scoreboard")
	}
	resBoard := wave2UpgradedDecodeHTML(t, rawBoard)
	if len(resBoard.Records) != 25 || *resBoard.Total != 28 || !*resBoard.Truncated {
		t.Fatalf("espn scoreboard cap mismatch: len=%d total=%v trunc=%v", len(resBoard.Records), resBoard.Total, resBoard.Truncated)
	}

	ncaaHTML := `<!doctype html><html><head><title>College Football Playoff Bracket</title><script type="application/ld+json">{"@type":"NewsArticle","headline":"Rivalry Week Playoff Impact","description":"Key games shaping the bracket."}</script></head><body><h1>Rivalry Week Playoff Impact</h1><script>var turner_metadata={"title":"Rivalry Week Playoff Impact","publishDate":"2026-11-25"};</script><main><p>Four major rivalry matchups will decide conference championship berths.</p></main></body></html>`
	if rawNCAA, okNCAA := RunWave2UpgradedHTMLMode("ncaa_espn_html", ncaaHTML, "https://www.ncaa.com/news/football/article/2026-11-25/rivalry"); !okNCAA || !strings.Contains(rawNCAA, "Rivalry Week Playoff Impact") {
		t.Fatalf("ncaa_espn_html failed on NCAA article: ok=%v raw=%s", okNCAA, rawNCAA)
	}

	// 4. PACER public page strips header "Log In" chrome -> ClassifyContentState == active; login-gated page -> nil -> login_wall
	pacerPubHTML := `<!doctype html><html><head><title>Find a Case | PACER</title><meta name="description" content="Find federal court cases."></head><body><header><a href="/user/login">Log In</a></header><main><h1>Find a Case</h1><p>Search federal court case dockets and electronic filing records across U.S. district, bankruptcy, and appellate courts using the PACER Case Locator.</p></main></body></html>`
	rawPacer, okPacer := RunWave2UpgradedHTMLMode("pacer_case_locator_html", pacerPubHTML, "https://pacer.uscourts.gov/find-case")
	if !okPacer {
		t.Fatalf("pacer_case_locator_html failed on public pacer.uscourts.gov")
	}
	resPacer := wave2UpgradedDecodeHTML(t, rawPacer)
	csPub := classify.ClassifyContentState(200, pacerPubHTML, resPacer.Markdown, "https://pacer.uscourts.gov/find-case", resPacer.Title)
	if csPub.State != "active" {
		t.Fatalf("public pacer.uscourts.gov classified as %q (%s), want active", csPub.State, csPub.Reason)
	}

	pacerLoginHTML := `<!doctype html><html><head><title>PACER: Login</title></head><body><h1>Log in to PACER Systems</h1><form><input type="text" name="login"/><input type="password" name="pw"/></form><p>Please log in to access PACER Case Locator.</p></body></html>`
	if _, okLogin := RunWave2UpgradedHTMLMode("pacer_case_locator_html", pacerLoginHTML, "https://pacer.login.uscourts.gov/csologin/login.jsf"); okLogin {
		t.Fatalf("pacer_case_locator_html must return false on login gate")
	}
	csLogin := classify.ClassifyContentState(200, pacerLoginHTML, "Log in to PACER Systems\nPlease log in to access PACER Case Locator.", "https://pacer.login.uscourts.gov/csologin/login.jsf", "PACER: Login")
	if csLogin.State != "login_wall" {
		t.Fatalf("login-gated PACER classified as %q (%s), want login_wall", csLogin.State, csLogin.Reason)
	}

	// M7: Public pacer.uscourts.gov Drupal page with header nav link to csologin/login.jsf must extract cleanly
	pacerHeaderNavHTML := `<!doctype html><html><head><title>Find a Case | PACER</title></head><body><header><nav><a href="https://pacer.login.uscourts.gov/csologin/login.jsf">Log in</a></nav></header><main><h1>Find a Case</h1><p>Use the PACER Case Locator to search federal appellate, district, and bankruptcy court dockets nationwide.</p></main></body></html>`
	if rawPN, okPN := RunWave2UpgradedHTMLMode("pacer_case_locator_html", pacerHeaderNavHTML, "https://pacer.uscourts.gov/find-case"); !okPN || !strings.Contains(rawPN, "Find a Case") {
		t.Fatalf("pacer_case_locator_html must ignore csologin/login.jsf in header nav: ok=%v", okPN)
	}

	// M7: txcourts.gov >= 16 KB Umbraco court page with passive challenge-platform script must extract cleanly
	txCourtsHTML := `<!doctype html><html><head><title>Orders &amp; Opinions | Texas Judicial Branch</title><script src="/cdn-cgi/challenge-platform/h/b/scripts/jsd/main.js"></script></head><body><main><div id="content"><h1>Orders &amp; Opinions</h1><p>` + strings.Repeat("The Supreme Court of Texas issued orders and opinions on pending appellate dockets today. ", 200) + `</p></div></main></body></html>`
	rawTX, okTX := RunWave2UpgradedHTMLMode("state_court_portals_html", txCourtsHTML, "https://www.txcourts.gov/supreme/orders-opinions/")
	if !okTX {
		t.Fatalf("state_court_portals_html must not false-positive on passive challenge-platform in >=16KB txcourts.gov page: ok=%v", okTX)
	}
	resTX := wave2UpgradedDecodeHTML(t, rawTX)
	if !strings.Contains(resTX.Markdown, "Orders & Opinions") {
		t.Fatalf("expected decoded txcourts.gov markdown to contain Orders & Opinions, got %q", resTX.Markdown)
	}
}

func TestWave2UpgradedJSONFormattersAndNegatives(t *testing.T) {
	if !IsWave2UpgradedJSONMode("finra_brokercheck_json") || !IsWave2UpgradedJSONMode("ncaa_espn_json") || IsWave2UpgradedJSONMode("unknown") {
		t.Fatalf("IsWave2UpgradedJSONMode predicate mismatch")
	}

	// 1. FINRA individual + firm detail (stringified _source.content) + search list
	finraInd := `{"hits":{"total":1,"hits":[{"_source":{"content":"{\"basicInformation\":{\"individualId\":810315,\"firstName\":\"Jane\",\"lastName\":\"Advisor\",\"bcScope\":\"Active\",\"iaScope\":\"Active\",\"daysInIndustry\":4200},\"currentEmployments\":[{\"firmId\":79,\"firmName\":\"Summit Wealth Advisors LLC\"}],\"disclosureFlag\":\"N\",\"examsCount\":3,\"registeredStates\":[{\"state\":\"CA\"},{\"state\":\"NY\"}]}"}}]}}`
	rawInd, okInd := FormatWave2UpgradedJSONMode("finra_brokercheck_json", []byte(finraInd), map[string]string{"crd": "810315"}, "https://brokercheck.finra.org/individual/summary/810315")
	if !okInd {
		t.Fatalf("finra_brokercheck_json individual failed")
	}
	docInd := wave2UpgradedDecodeDoc(t, rawInd)
	if docInd.Title != "Jane Advisor" || !strings.Contains(docInd.Markdown, "Summit Wealth Advisors LLC") || docInd.Records[0]["crd"] != "810315" {
		t.Fatalf("unexpected FINRA individual doc: %+v", docInd)
	}

	finraFirm := `{"hits":{"total":1,"hits":[{"_source":{"content":"{\"basicInformation\":{\"firmId\":79,\"firmName\":\"J.P. MORGAN SECURITIES LLC\",\"bcScope\":\"Active\",\"iaScope\":\"Active\",\"firmStatus\":\"Active\",\"bdSECNumber\":\"8-35008\",\"formedState\":\"DE\",\"districtName\":\"New York\"},\"disclosures\":[]}"}}]}}`
	rawFirm, okFirm := FormatWave2UpgradedJSONMode("finra_brokercheck_json", []byte(finraFirm), map[string]string{"crd": "79"}, "https://brokercheck.finra.org/firm/summary/79")
	if !okFirm || !strings.Contains(rawFirm, "J.P. MORGAN SECURITIES LLC") || !strings.Contains(rawFirm, "8-35008") {
		t.Fatalf("finra_brokercheck_json firm failed: ok=%v raw=%s", okFirm, rawFirm)
	}

	// 2. ESPN Core API JSON
	espnCore := `{"$ref":"http://sports.core.api.espn.com/v2/sports/football/leagues/nfl","id":"28","name":"National Football League","displayName":"National Football League","abbreviation":"NFL","slug":"nfl","season":{"year":2026,"displayName":"2026"}}`
	rawCore, okCore := FormatWave2UpgradedJSONMode("ncaa_espn_json", []byte(espnCore), nil, "https://sports.core.api.espn.com/v2/sports/football/leagues/nfl")
	if !okCore || !strings.Contains(rawCore, "National Football League") || !strings.Contains(rawCore, "NFL") {
		t.Fatalf("ncaa_espn_json core league failed: ok=%v raw=%s", okCore, rawCore)
	}

	// Negative JSON rejection
	for _, neg := range []struct {
		mode string
		body string
	}{
		{"finra_brokercheck_json", `{"hits":{"total":0,"hits":[]}}`},
		{"finra_brokercheck_json", `{"message":"Forbidden"}`},
		{"ncaa_espn_json", `{"error":{"code":404,"message":"Not found"}}`},
		{"ncaa_espn_json", `{"events":[]}`},
	} {
		if _, ok := FormatWave2UpgradedJSONMode(neg.mode, []byte(neg.body), nil, "https://example.org/"); ok {
			t.Fatalf("%s unexpectedly accepted negative JSON %s", neg.mode, neg.body)
		}
	}
}

func TestWave2UpgradedFixturesPositiveAndFourNegatives(t *testing.T) {
	type fxNeg struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fxFile struct {
		AdapterID              string   `json:"adapterId"`
		Mode                   string   `json:"mode"`
		InputURL               string   `json:"inputUrl"`
		ExpectedFetchURL       string   `json:"expectedFetchUrl"`
		MockPayload            string   `json:"mockPayload"`
		ExpectTitleIncludes    string   `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string `json:"expectMarkdownIncludes"`
		NegativeCases          []fxNeg  `json:"negativeCases"`
	}

	slugs := []string{
		"costco-sams-club",
		"dining-reservations",
		"target",
		"ncaa-espn",
		"finra-brokercheck",
		"pacer-case-locator",
		"state-court-portals",
	}
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("read fixture %s: %v", slug, err)
		}
		var fx fxFile
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", slug, err)
		}
		if fx.AdapterID != slug {
			t.Fatalf("%s adapterId=%q", slug, fx.AdapterID)
		}
		if fx.Mode == "detect-only" {
			t.Fatalf("%s fixture still has mode=detect-only", slug)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s fixture needs >= 4 negativeCases, got %d", slug, len(fx.NegativeCases))
		}

		manifestRaw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read manifest %s.yaml: %v", slug, err)
		}
		manifest, err := ParseDeclarativeYAMLManifest(manifestRaw)
		if err != nil {
			t.Fatalf("parse manifest %s.yaml: %v", slug, err)
		}

		if fx.Mode == "twin" {
			m, ok := wave2UpgradedResolveManifest(t, manifest, fx.InputURL)
			if !ok || (fx.ExpectedFetchURL != "" && m.FetchURL != fx.ExpectedFetchURL) {
				t.Fatalf("%s twin mismatch: ok=%v m=%+v", slug, ok, m)
			}
			doc, okDoc := FormatTwinOnManifest(manifest, fx.InputURL, fx.MockPayload, fx.InputURL)
			if !okDoc || doc == nil {
				t.Fatalf("%s FormatTwinOnManifest failed", slug)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", slug, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				if nc.FinalURL != "" && nc.FinalURL != fx.InputURL {
					if m.ValidateRedirectTarget(nc.FinalURL) && !strings.Contains(nc.FinalURL, "/error") {
						t.Fatalf("%s:%s redirect unexpectedly accepted", slug, nc.Name)
					}
					continue
				}
				if _, okNeg := FormatTwinOnManifest(manifest, fx.InputURL, nc.Payload, fx.InputURL); okNeg {
					t.Fatalf("%s:%s negative JSON case returned active output", slug, nc.Name)
				}
			}
			continue
		}

		// HTML fixture
		if len(manifest.HTMLRoutes) == 0 {
			t.Fatalf("%s manifest missing htmlRoutes", slug)
		}
		htmlMode := manifest.HTMLRoutes[0].EffectiveMode()
		var res *DeclarativePostFetchResult
		if htmlMode == "dsl_v2" {
			gotRes, okD := ExtractHTMLOnManifest(manifest, fx.MockPayload, fx.InputURL, "", nil)
			if !okD || gotRes == nil {
				t.Fatalf("%s ExtractHTMLOnManifest(dsl_v2) failed", slug)
			}
			res = gotRes
		} else {
			outRaw, okHTML := RunWave2UpgradedHTMLMode(htmlMode, fx.MockPayload, fx.InputURL)
			if !okHTML {
				t.Fatalf("%s RunWave2UpgradedHTMLMode(%s) failed", slug, htmlMode)
			}
			res = wave2UpgradedDecodeHTML(t, outRaw)
		}
		if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
			t.Fatalf("%s title %q missing %q", slug, res.Title, fx.ExpectTitleIncludes)
		}
		for _, needle := range fx.ExpectMarkdownIncludes {
			if !strings.Contains(res.Markdown, needle) {
				t.Fatalf("%s markdown missing %q", slug, needle)
			}
		}
		for _, nc := range fx.NegativeCases {
			targetURL := fx.InputURL
			if nc.FinalURL != "" {
				targetURL = nc.FinalURL
			}
			if htmlMode == "dsl_v2" {
				if negRes, okNeg := ExtractHTMLOnManifest(manifest, nc.Payload, targetURL, "", nil); okNeg || negRes != nil {
					t.Fatalf("%s:%s negative HTML case returned active output", slug, nc.Name)
				}
			} else if _, okNeg := RunWave2UpgradedHTMLMode(htmlMode, nc.Payload, targetURL); okNeg {
				t.Fatalf("%s:%s negative HTML case returned active output", slug, nc.Name)
			}
		}
	}
}

func TestWave2StateCourtPortalsNestedDivContent(t *testing.T) {
	txHTML := `<!doctype html><html><head><title>TJB | SC | Orders &amp; Opinions</title></head><body><div class="container-fluid" id="content"><div id="pageName" class="subsite-name">Supreme Court</div><div class="orders-section"><h1>Orders &amp; Opinions</h1><p>The Supreme Court of Texas issues weekly orders and opinions on Friday mornings throughout the term.</p></div></div></body></html>`
	outRaw, ok := RunWave2UpgradedHTMLMode("state_court_portals_html", txHTML, "https://www.txcourts.gov/supreme/orders-opinions/")
	if !ok {
		t.Fatalf("state_court_portals_html failed on nested div#content (txcourts.gov)")
	}
	res := wave2UpgradedDecodeHTML(t, outRaw)
	if !strings.Contains(res.Markdown, "weekly orders and opinions") {
		t.Fatalf("state_court_portals_html truncated nested div#content prematurely: %s", res.Markdown)
	}
}
