package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func wave3ResaleResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3ResaleManifestsAndRouting(t *testing.T) {
	catPIDs := []string{
		"reverb",
		"pinkbike-buysell",
		"used-bikes-shopify",
		"bicycle-blue-book",
		"back-market-swappa",
		"peer-resale-fashion",
		"local-classifieds-marketplaces",
		"creator-digital-stores",
		"chairish-1stdibs",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)

	for _, id := range catPIDs {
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
		if m.Category != "commerce-social" {
			t.Fatalf("%s.yaml must use category commerce-social, got %q", id, m.Category)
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

	// Disjointness from existing commerce/cycling manifests
	for _, existingID := range []string{"ebay", "etsy", "shopify", "bike-index", "specialized", "giant-liv-bikes", "smartetailing", "ebike-state-laws"} {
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
				t.Fatalf("Cat P %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
	}

	// #359 reverb: pub, min_interval_ms=1000, no strict_robots, Accept-Version: 3.0, application/hal+json
	rev := byID["reverb"]
	if rev.AuthMode != "pub" || rev.MinIntervalMs != 1000 || rev.StrictRobots {
		t.Fatalf("reverb manifest flags mismatch: %+v", rev)
	}
	tmRev, okRev := wave3ResaleResolveManifest(t, rev, "https://reverb.com/item/36356670-fender-stratocaster-knob-set-black")
	if !okRev || tmRev.FetchURL != "https://api.reverb.com/api/listings/36356670" ||
		tmRev.route.Twin.Headers["Accept-Version"] != "3.0" ||
		tmRev.route.Twin.Accept != "application/hal+json" ||
		tmRev.route.DSLV2 == nil {
		t.Fatalf("reverb /item/ route failed: ok=%v tm=%+v", okRev, tmRev)
	}
	if tmDir, okDir := wave3ResaleResolveManifest(t, rev, "https://api.reverb.com/api/listings/36356670"); !okDir || tmDir.route.DSLV2 == nil {
		t.Fatalf("reverb /api/listings/{id} failed: ok=%v", okDir)
	}
	if tmSearch, okSearch := wave3ResaleResolveManifest(t, rev, "https://api.reverb.com/api/listings?query=fender&per_page=2"); !okSearch || tmSearch.route.DSLV2 == nil {
		t.Fatalf("reverb /api/listings search failed: ok=%v", okSearch)
	}

	// #360 pinkbike-buysell: min_interval_ms=2000, max_concurrent=1, strict_robots=true
	pb := byID["pinkbike-buysell"]
	if pb.MinIntervalMs != 2000 || pb.MaxConcurrent != 1 || !pb.StrictRobots {
		t.Fatalf("pinkbike-buysell flags mismatch: %+v", pb)
	}

	// #361 used-bikes-shopify: routes ONLY on theproscloset.com, NEVER on upway.co
	ubs := byID["used-bikes-shopify"]
	if ubs.AuthMode != "pub" || ubs.MinIntervalMs != 2000 || !ubs.StrictRobots {
		t.Fatalf("used-bikes-shopify flags mismatch: %+v", ubs)
	}
	if tmTPC, okTPC := wave3ResaleResolveManifest(t, ubs, "https://www.theproscloset.com/products/10226226168000-cervelo-p-series-red-axs-time-trial-bike-2022-58cm"); !okTPC ||
		tmTPC.FetchURL != "https://www.theproscloset.com/products/10226226168000-cervelo-p-series-red-axs-time-trial-bike-2022-58cm.js" ||
		tmTPC.CommerceMode() != "shopify_product_js" {
		t.Fatalf("TPC product route failed: ok=%v tm=%+v", okTPC, tmTPC)
	}
	if tmTPCJson, okTPCJson := wave3ResaleResolveManifest(t, ubs, "https://www.theproscloset.com/products/10226226168000-cervelo.json"); !okTPCJson || tmTPCJson.CommerceMode() != "shopify_product" {
		t.Fatalf("TPC .json route failed: ok=%v tm=%+v", okTPCJson, tmTPCJson)
	}
	if tmTPCCat, okTPCCat := wave3ResaleResolveManifest(t, ubs, "https://www.theproscloset.com/products.json?limit=5&page=1"); !okTPCCat || tmTPCCat.CommerceMode() != "shopify_catalog_page" {
		t.Fatalf("TPC catalog route failed: ok=%v", okTPCCat)
	}
	for _, upwayURL := range []string{
		"https://upway.co/products/lane-lane-express-uaa01",
		"https://upway.co/products/lane-lane-express-uaa01.js",
		"https://upway.co/products.json?limit=2",
	} {
		if tmUp, okUp := wave3ResaleResolveManifest(t, ubs, upwayURL); okUp || tmUp != nil {
			t.Fatalf("upway.co URL %q must NOT match routes twin: %+v", upwayURL, tmUp)
		}
	}

	// #364 & #365 must be real adapters, and #365 must have NO ?format=rss route
	if byID["peer-resale-fashion"].AuthMode != "html" || byID["local-classifieds-marketplaces"].AuthMode != "html" {
		t.Fatalf("#364 and #365 must be real html adapters")
	}
	if len(byID["local-classifieds-marketplaces"].Routes) != 0 {
		t.Fatalf("#365 must not define any ?format=rss twin routes")
	}

	// #366 creator-digital-stores: matches *.sellfy.store/p/* via hostSubdomain + universalEngine
	cds := byID["creator-digital-stores"]
	sellfyHTML := `<!doctype html><html><head><title>LUT Pack | Demo Sellfy</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Cinema LUT Pack","offers":{"@type":"Offer","price":"19.00","priceCurrency":"USD"}}</script></head><body><h1>Cinema LUT Pack</h1></body></html>`
	resSellfy, okSellfy := ExtractHTMLOnManifest(cds, sellfyHTML, "https://demo.sellfy.store/p/cinema-lut-pack/", "", nil)
	if !okSellfy || resSellfy == nil || !strings.Contains(resSellfy.Markdown, "19.00 USD") {
		t.Fatalf("creator-digital-stores failed on *.sellfy.store: ok=%v res=%+v", okSellfy, resSellfy)
	}
	if resOther, okOther := ExtractHTMLOnManifest(cds, sellfyHTML, "https://other.example.com/p/cinema-lut-pack/", "", nil); okOther || resOther != nil {
		t.Fatalf("creator-digital-stores must NOT match unrelated universal domain")
	}
}

func TestWave3ResaleJSONAndHTMLModes(t *testing.T) {
	registerWave3ResaleHTMLModes()
	RegisterWave3ResaleHTMLModes()

	expectedHTMLModes := []string{
		"used_bikes_shopify_html",
	}
	for _, hm := range expectedHTMLModes {
		if getExternalHTMLModeLazy(hm) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", hm)
		}
		if !IsWave3ResaleHTMLMode(hm) {
			t.Fatalf("IsWave3ResaleHTMLMode(%q) = false", hm)
		}
	}

	loadResaleManifest := func(slug string) *DeclarativeAdapterManifest {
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

	// #359 Reverb listing + search JSON
	revListing := []byte(`{"id":36356670,"make":"Fender","model":"Stratocaster Knob Set","finish":"Black","year":"2023","title":"Fender Stratocaster Knob Set - Black","shop_name":"Tone Vault Music","description":"<p>Genuine Fender control knobs.</p>","condition":{"display_name":"Brand New"},"price":{"amount":"14.99","currency":"USD"},"shipping":{"rate":{"amount":"5.00","currency":"USD"}},"categories":[{"full_name":"Parts / Knobs"}],"inventory":8,"state":{"slug":"live","description":"Live"},"upc":"885978102037","location":{"display_location":"Nashville, TN, United States"},"_links":{"web":{"href":"https://reverb.com/item/36356670-fender-stratocaster-knob-set-black"}}}`)
	revDoc, okRev := FormatWave3ResaleJSONDoc("reverb_listing_json", revListing, nil, "https://api.reverb.com/api/listings/36356670")
	if !okRev || revDoc == nil || !strings.Contains(revDoc.Markdown, "14.99 USD") || !strings.Contains(revDoc.Markdown, "885978102037") {
		t.Fatalf("reverb_listing_json failed: ok=%v doc=%+v", okRev, revDoc)
	}
	// Invalid UPC (non-8/12/13/14 digit) must be stripped by Rule 4 validation
	revBadUPC := []byte(`{"id":36356670,"title":"Fender Knob","upc":"ABC-123","price":{"amount":"14.99","currency":"USD"}}`)
	revBadDoc, okBadUPC := FormatWave3ResaleJSONDoc("reverb_listing_json", revBadUPC, nil, "https://api.reverb.com/api/listings/36356670")
	if !okBadUPC || strings.Contains(revBadDoc.Markdown, "ABC-123") {
		t.Fatalf("reverb_listing_json must omit invalid UPC ABC-123: %+v", revBadDoc)
	}

	revSearch := []byte(`{"total":42,"current_page":1,"per_page":2,"total_pages":21,"humanized_params":{"query":"fender stratocaster"},"listings":[{"id":101,"title":"Fender American Pro Strat","shop_name":"Guitar Shop","condition":{"display_name":"Mint"},"price":{"amount":"1299.00","currency":"USD"},"state":{"description":"Live"},"_links":{"web":{"href":"https://reverb.com/item/101-strat"}}}]}`)
	revSearchRaw, okRS := FormatWave3ResaleJSONMode("reverb_search_json", revSearch, nil, "https://api.reverb.com/api/listings?query=fender+stratocaster")
	if !okRS || !strings.Contains(revSearchRaw, "Fender American Pro Strat") || !strings.Contains(revSearchRaw, "1299.00 USD") {
		t.Fatalf("reverb_search_json failed: ok=%v raw=%s", okRS, revSearchRaw)
	}
	if _, negOK := FormatWave3ResaleJSONMode("reverb_listing_json", []byte(`{"message":"Accept-Version header is required"}`), nil, "https://api.reverb.com/api/listings/36356670"); negOK {
		t.Fatalf("reverb_listing_json must reject missing Accept-Version error JSON")
	}

	// #361 Upway Hydrogen + TPC HTML fallback + Upway .js 404 homepage rejection
	upwayHTML := `<!doctype html><html><head><title>2023 Specialized Turbo Vado 4.0 | Upway</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Specialized Turbo Vado 4.0","brand":{"@type":"Brand","name":"Specialized"},"sku":"UPW-1001","offers":{"@type":"Offer","price":"2499","priceCurrency":"USD","availability":"https://schema.org/InStock","itemCondition":"https://schema.org/UsedCondition"}}</script></head><body data-upway-hydrogen=""><h1>2023 Specialized Turbo Vado 4.0</h1><dl><dt>Motor</dt><dd>Specialized 2.0 70Nm</dd><dt>Battery</dt><dd>710Wh</dd></dl></body></html>`
	resUp := Wave3ResaleRunHTML("used_bikes_shopify_html", upwayHTML, "https://upway.co/products/specialized-turbo-vado-4", "used-bikes-shopify")
	if resUp == nil || !strings.Contains(resUp.Markdown, "2499.00 USD") || !strings.Contains(resUp.Markdown, "710Wh") {
		t.Fatalf("used_bikes_shopify_html Upway failed: %+v", resUp)
	}
	if negUpJS := Wave3ResaleRunHTML("used_bikes_shopify_html", upwayHTML, "https://upway.co/products/specialized-turbo-vado-4.js", "used-bikes-shopify"); negUpJS != nil {
		t.Fatalf("used_bikes_shopify_html must reject .js paths")
	}
	if negUpHome := Wave3ResaleRunHTML("used_bikes_shopify_html", `<html><head><title>Electric Bikes for Sale | Up to 60% Off</title></head><body data-upway-hydrogen=""><h1>Electric Bikes for Sale</h1></body></html>`, "https://upway.co/products/missing", "used-bikes-shopify"); negUpHome != nil {
		t.Fatalf("used_bikes_shopify_html must reject Upway homepage fallback")
	}

	// #362 Bicycle Blue Book model list + detail (migrated to dsl_v2)
	bbbListHTML := `<!doctype html><html><head><title>All-City Cyclocross Bikes - Bicycle Blue Book</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"ItemList","itemListElement":[{"@type":"ListItem","name":"2017 All-City Macho King LTD","url":"https://www.bicyclebluebook.com/value-guide/cyclocross/all-city/macho-king-ltd/2017"}]}</script></head><body><h1>All-City Cyclocross</h1></body></html>`
	resBBBList, okBBB := ExtractHTMLOnManifest(loadResaleManifest("bicycle-blue-book"), bbbListHTML, "https://www.bicyclebluebook.com/value-guide/cyclocross/all-city", "", nil)
	if !okBBB || resBBBList == nil || len(resBBBList.Records) != 1 || !strings.Contains(resBBBList.Markdown, "Macho King LTD") {
		t.Fatalf("bicycle-blue-book model list failed: %+v", resBBBList)
	}

	// #364 Poshmark category ItemList (migrated to dsl_v2)
	poshCatHTML := `<!doctype html><html><head><title>Women's Fashion | Poshmark</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@type":"Product","name":"Patagonia Better Sweater Jacket","url":"https://poshmark.com/listing/patagonia-123","offers":{"@type":"Offer","price":"65","priceCurrency":"USD"}}}]}</script></head><body><h1>Women</h1></body></html>`
	resPoshCat, okPC := ExtractHTMLOnManifest(loadResaleManifest("peer-resale-fashion"), poshCatHTML, "https://poshmark.com/category/Women", "", nil)
	if !okPC || resPoshCat == nil || len(resPoshCat.Records) != 1 || !strings.Contains(resPoshCat.Markdown, "Patagonia Better Sweater") {
		t.Fatalf("peer-resale-fashion category failed: %+v", resPoshCat)
	}

	// #365 OfferUp ItemList + Facebook login_wall/CSR checks (migrated to dsl_v2)
	lcManifest := loadResaleManifest("local-classifieds-marketplaces")
	offerUpHTML := `<!doctype html><html><head><title>Bikes & Cycling on OfferUp</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@type":"Product","name":"2022 Trek Domane AL 3","url":"https://offerup.com/item/detail/123","offers":{"@type":"Offer","price":"750","priceCurrency":"USD"}}}]}</script></head><body><h1>Bikes &amp; Cycling</h1></body></html>`
	resOfferUp, okOU := ExtractHTMLOnManifest(lcManifest, offerUpHTML, "https://offerup.com/c/bikes-and-cycling", "", nil)
	if !okOU || resOfferUp == nil || len(resOfferUp.Records) != 1 || !strings.Contains(resOfferUp.Markdown, "Trek Domane AL 3") {
		t.Fatalf("local-classifieds-marketplaces OfferUp failed: %+v", resOfferUp)
	}

	fbLoginHTML := `<!doctype html><html><head><title>Log in to Facebook</title></head><body><h1>Log in to Facebook</h1><form id="login_form"><input type="text" name="email"/><input type="password" name="pass"/></form></body></html>`
	if resFBLogin, okFBL := ExtractHTMLOnManifest(lcManifest, fbLoginHTML, "https://www.facebook.com/marketplace/sanfrancisco/bicycles", "", nil); okFBL || resFBLogin != nil {
		t.Fatalf("Facebook login wall must return nil from HTML extractor")
	}
	csFBLogin := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status:   200,
		RawHTML:  fbLoginHTML,
		Markdown: "Log in to Facebook",
		URL:      "https://www.facebook.com/marketplace/sanfrancisco/bicycles",
		FinalURL: "https://www.facebook.com/login/",
		Title:    "Log in to Facebook",
	})
	if csFBLogin.State != "login_wall" {
		t.Fatalf("expected Facebook login page state=login_wall, got %q (%s)", csFBLogin.State, csFBLogin.Reason)
	}
}

func TestWave3ResaleFixturesGoldenAndNegativeShells(t *testing.T) {
	registerWave3ResaleHTMLModes()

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
		"reverb",
		"pinkbike-buysell",
		"used-bikes-shopify",
		"bicycle-blue-book",
		"back-market-swappa",
		"peer-resale-fashion",
		"local-classifieds-marketplaces",
		"creator-digital-stores",
		"chairish-1stdibs",
	}

	for _, id := range ids {
		fpath := resolveAdapterFixturePath(id)
		raw, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", fpath, err)
		}
		var fx fixtureDoc
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", fpath, err)
		}
		if fx.AdapterID != id {
			t.Fatalf("%s: adapterId=%q != %q", id, fx.AdapterID, id)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s: expected >= 4 negativeCases, got %d", id, len(fx.NegativeCases))
		}

		// Load manifest to match htmlRoute or twin route
		mRaw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(mRaw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}

		start := time.Now()
		var gotTitle, gotMD string
		formattedElsewhere := false
		if fx.Mode == "twin" {
			tm, ok := wave3ResaleResolveManifest(t, m, fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("%s: failed to resolve twin for %s", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: FetchURL=%q, want %q", id, tm.FetchURL, fx.ExpectedFetchURL)
			}
			if tm.ExtractMode() != "" && IsWave3ResaleJSONMode(tm.ExtractMode()) {
				doc, okDoc := FormatWave3ResaleJSONDoc(tm.ExtractMode(), []byte(fx.MockPayload), tm.params, fx.InputURL)
				if !okDoc || doc == nil {
					t.Fatalf("%s: FormatWave3ResaleJSONDoc(%s) failed", id, tm.ExtractMode())
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			} else if tm.CommerceMode() != "" {
				// commerceMode twins format with internal/catalog, which this package cannot import; the formatted
				// fixture (title and Markdown expectations included) is pinned by TestCommerceTwinAdapterFixtures in
				// internal/catalog. The negative cases below still run here.
				formattedElsewhere = true
			} else {
				doc, okDoc := tm.Format(fx.MockPayload)
				if !okDoc || doc == nil {
					t.Fatalf("%s: tm.Format failed", id)
				}
				gotTitle, gotMD = doc.Title, doc.Markdown
			}
		} else {
			if len(m.HTMLRoutes) == 0 {
				t.Fatalf("%s: expected htmlRoutes", id)
			}
			htmlMode := m.HTMLRoutes[0].EffectiveMode()
			var res *DeclarativePostFetchResult
			if htmlMode == "dsl_v2" {
				res, _ = ExtractHTMLOnManifest(m, fx.MockPayload, fx.InputURL, "", nil)
			} else {
				res = Wave3ResaleRunHTML(htmlMode, fx.MockPayload, fx.InputURL, id)
			}
			if res == nil {
				t.Fatalf("%s: HTML extraction (%s) returned nil on golden payload", id, htmlMode)
			}
			gotTitle, gotMD = res.Title, res.Markdown
		}
		if elapsed := time.Since(start); elapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
			t.Fatalf("%s: golden extraction took %v (> 25ms)", id, elapsed)
		}
		if !formattedElsewhere && fx.ExpectTitleIncludes != "" && !strings.Contains(gotTitle, fx.ExpectTitleIncludes) {
			t.Fatalf("%s: title %q missing %q", id, gotTitle, fx.ExpectTitleIncludes)
		}
		for _, sub := range fx.ExpectMarkdownIncludes {
			if !formattedElsewhere && !strings.Contains(gotMD, sub) {
				t.Fatalf("%s: markdown missing %q\nmarkdown:\n%s", id, sub, gotMD)
			}
		}

		// Verify all negativeCases
		for _, nc := range fx.NegativeCases {
			negURL := fx.InputURL
			if nc.FinalURL != "" {
				negURL = nc.FinalURL
			} else if nc.InputURL != "" {
				negURL = nc.InputURL
			}
			if len(m.HTMLRoutes) > 0 {
				htmlMode := m.HTMLRoutes[0].EffectiveMode()
				var res *DeclarativePostFetchResult
				if htmlMode == "dsl_v2" {
					res, _ = ExtractHTMLOnManifest(m, nc.Payload, negURL, "", nil)
				} else {
					res = Wave3ResaleRunHTML(htmlMode, nc.Payload, negURL, id)
				}
				if res != nil {
					t.Fatalf("%s:%s: HTML mode unexpectedly extracted content on negative case", id, nc.Name)
				}
			}
			if fx.Mode == "twin" {
				if tm, ok := wave3ResaleResolveManifest(t, m, negURL); ok && tm != nil && tm.ExtractMode() != "" && IsWave3ResaleJSONMode(tm.ExtractMode()) {
					if doc, okDoc := FormatWave3ResaleJSONDoc(tm.ExtractMode(), []byte(nc.Payload), tm.params, negURL); okDoc && doc != nil {
						t.Fatalf("%s:%s: JSON mode unexpectedly formatted negative payload", id, nc.Name)
					}
				}
			}
			st := nc.Status
			if st == 0 {
				st = 200
			}
			if st >= 200 && st < 300 {
				ext := ExtractHTMLDocumentFull(nc.Payload, FullExtractOptions{
					BaseURL:         negURL,
					OnlyMainContent: true,
				})
				cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
					Status:   st,
					RawHTML:  nc.Payload,
					Markdown: ext.Markdown,
					URL:      fx.InputURL,
					FinalURL: negURL,
					Title:    waveCommonExtractTitleBounded(nc.Payload),
				})
				if cs.State == "active" {
					t.Fatalf("%s:%s (status=%d): ClassifyContentStateFull unexpectedly returned active (%s)", id, nc.Name, st, cs.Reason)
				}
			}
		}
	}
}

func TestWave3ResalePassiveCloudflareAndLemmyOfferUp(t *testing.T) {
	registerWave3ResaleHTMLModes()

	// 1. 200 OK full resale product pages with passive /cdn-cgi/challenge-platform/ script + Product JSON-LD extract cleanly as active
	cfScript := `<script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script>`
	for _, tc := range []struct {
		id   string
		mode string
		url  string
		html string
	}{
		{
			id:   "used-bikes-shopify",
			mode: "used_bikes_shopify_html",
			url:  "https://upway.co/products/specialized-turbo-vado-4",
			html: `<!doctype html><html><head><title>2023 Specialized Turbo Vado 4.0 | Upway</title>` + cfScript + `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Specialized Turbo Vado 4.0","brand":{"@type":"Brand","name":"Specialized"},"offers":{"@type":"Offer","price":"2499","priceCurrency":"USD"}}</script></head><body data-upway-hydrogen="1"><h1>2023 Specialized Turbo Vado 4.0</h1><p>Certified pre-owned e-bike.</p></body></html>`,
		},
		{
			id:   "back-market-swappa",
			mode: "dsl_v2",
			url:  "https://swappa.com/buy/apple-iphone-14",
			html: `<!doctype html><html><head><title>Apple iPhone 14 | Swappa</title>` + cfScript + `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Apple iPhone 14","brand":{"@type":"Brand","name":"Apple"},"offers":{"@type":"AggregateOffer","lowPrice":"349","highPrice":"499","priceCurrency":"USD","offerCount":"12"}}</script></head><body><h1>Apple iPhone 14</h1></body></html>`,
		},
		{
			id:   "pinkbike-buysell",
			mode: "dsl_v2",
			url:  "https://www.pinkbike.com/buysell/3910001/",
			html: `<!doctype html><html><head><title>2023 Santa Cruz Bronson | Pinkbike</title>` + cfScript + `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"2023 Santa Cruz Bronson","offers":{"@type":"Offer","price":"3800","priceCurrency":"USD"}}</script></head><body><h1>2023 Santa Cruz Bronson</h1></body></html>`,
		},
		{
			id:   "chairish-1stdibs",
			mode: "dsl_v2",
			url:  "https://www.chairish.com/product/99887766/mid-century-chair",
			html: `<!doctype html><html><head><title>Mid-Century Lounge Chair | Chairish</title>` + cfScript + `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Mid-Century Lounge Chair","offers":{"@type":"Offer","price":"1250","priceCurrency":"USD"}}</script></head><body><h1>Mid-Century Lounge Chair</h1></body></html>`,
		},
	} {
		var res *DeclarativePostFetchResult
		if tc.mode == "dsl_v2" {
			rawM, errM := os.ReadFile(resolveManifestPath(tc.id))
			if errM != nil {
				t.Fatalf("read %s.yaml: %v", tc.id, errM)
			}
			m, errP := ParseDeclarativeYAMLManifest(rawM)
			if errP != nil {
				t.Fatalf("parse %s.yaml: %v", tc.id, errP)
			}
			res, _ = ExtractHTMLOnManifest(m, tc.html, tc.url, "", nil)
		} else {
			res = Wave3ResaleRunHTML(tc.mode, tc.html, tc.url, tc.id)
		}
		if res == nil || res.ExtractorID != tc.id {
			t.Fatalf("%s with passive challenge-platform script must extract cleanly, got %+v", tc.id, res)
		}
		cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
			Status:   200,
			RawHTML:  tc.html,
			Markdown: res.Markdown,
			URL:      tc.url,
			FinalURL: tc.url,
			Title:    res.Title,
		})
		if cs.State != "active" {
			t.Fatalf("%s with passive challenge-platform script got contentState=%q (%s), want active", tc.id, cs.State, cs.Reason)
		}
	}

	// Small challenge shells without real body markers or with challenge titles/cf-mitigated must still be rejected
	for _, neg := range []struct {
		name string
		html string
	}{
		{"small-challenge-platform", `<html><head><title>Verify</title></head><body><div id="challenge-platform"></div></body></html>`},
		{"small-cf-turnstile", `<html><head><title>Security</title></head><body><div class="cf-turnstile"></div></body></html>`},
		{"just-a-moment-with-h1", `<html><head><title>Just a moment...</title></head><body><h1>upway.co</h1><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></body></html>`},
		{"attention-required-with-ld", `<html><head><title>Attention Required! | Cloudflare</title><script type="application/ld+json">{"@type":"Product","name":"Fake"}</script></head><body><h1>Sorry, you have been blocked</h1></body></html>`},
		{"cf-mitigated", `<html><head><title>Swappa</title></head><body><h1>Blocked</h1><p>cf-mitigated challenge</p></body></html>`},
	} {
		if r := Wave3ResaleRunHTML("used_bikes_shopify_html", neg.html, "https://upway.co/products/test", "used-bikes-shopify"); r != nil {
			t.Fatalf("%s must still be rejected, got %+v", neg.name, r)
		}
	}

	// 2. lemmy.yaml Route 4 (post/{postId}) must exclude offerup.com / www.offerup.com
	lemmyRaw, err := os.ReadFile(resolveManifestPath("lemmy"))
	if err != nil {
		t.Fatalf("read lemmy.yaml: %v", err)
	}
	lemmyM, err := ParseDeclarativeYAMLManifest(lemmyRaw)
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(lemmy.yaml): %v", err)
	}
	for _, ouURL := range []string{
		"https://offerup.com/post/123456",
		"https://www.offerup.com/post/123456",
	} {
		if tm, ok := wave3ResaleResolveManifest(t, lemmyM, ouURL); ok || tm != nil {
			t.Fatalf("lemmy Route 4 must NOT match %q, got %+v", ouURL, tm)
		}
	}
	if tm, ok := wave3ResaleResolveManifest(t, lemmyM, "https://lemmy.world/post/54926010"); !ok || tm == nil || tm.FetchURL != "https://lemmy.world/api/v3/post?id=54926010" {
		t.Fatalf("lemmy Route 4 must still match lemmy.world/post/54926010: ok=%v tm=%+v", ok, tm)
	}
}

func TestWave3ResaleM7RegressionsAndPerfBudget(t *testing.T) {
	registerWave3ResaleHTMLModes()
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
	prfManifest := loadM("peer-resale-fashion")
	cdsManifest := loadM("creator-digital-stores")

	// 1. peer-resale-fashion (poshmark.com/category/Women): ItemList ListItems omitting `name` must derive titles from listing URL slugs (not drop all 48 items)
	var listElems []string
	for i := 1; i <= 48; i++ {
		listElems = append(listElems, fmt.Sprintf(`{"@type":"ListItem","position":%d,"url":"https://poshmark.com/listing/Patagonia-Better-Sweater-Jacket-%d-65a1b2c3d4e5f60123456789"}`, i, i))
	}
	poshNoNameCat := `<!doctype html><html><head><title>Women's Fashion | Poshmark</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"ItemList","itemListElement":[` + strings.Join(listElems, ",") + `]}</script></head><body><h1>Women</h1></body></html>`
	resNoName, okNN := ExtractHTMLOnManifest(prfManifest, poshNoNameCat, "https://poshmark.com/category/Women", "", nil)
	if !okNN || resNoName == nil || len(resNoName.Records) != 25 || !strings.Contains(resNoName.Markdown, "Patagonia Better Sweater Jacket 1") {
		t.Fatalf("poshmark category ItemList without name must derive slug titles (25 capped), got: %+v", resNoName)
	}

	// 1b. Poshmark DOM tile fallback when ItemList has numeric-only URLs without names
	poshDOMCat := `<!doctype html><html><head><title>Women | Poshmark</title><script type="application/ld+json">{"@type":"ItemList","itemListElement":[{"@type":"ListItem","position":1,"url":"https://poshmark.com/listing/998877"}]}</script></head><body><h1>Women</h1><div class="tile"><a class="tile__title" href="/listing/998877">Lululemon Align Leggings Size 6</a><span class="price">$54</span></div></body></html>`
	resDOMCat, okDC := ExtractHTMLOnManifest(prfManifest, poshDOMCat, "https://poshmark.com/category/Women", "", nil)
	if !okDC || resDOMCat == nil || len(resDOMCat.Records) != 1 || !strings.Contains(resDOMCat.Markdown, "Lululemon Align Leggings Size 6") {
		t.Fatalf("poshmark DOM tile fallback failed: %+v", resDOMCat)
	}

	// 2. peer-resale-fashion (poshmark.com/listing/...): ~500KB __INITIAL_STATE__ + <script>/<style>/<svg> bloat -> < 25ms
	bigState := `{"$_feed":{"items":[` + strings.Repeat(`{"id":"abc","title":"noise"},`, 14000) + `{"id":"last"}]},"$_listing":{"listing":{"title":"Arc'teryx Beta LT Jacket","brand":"Arc'teryx","size":"M","condition":"NWT","description":"Waterproof Gore-Tex shell jacket.","creator_username":"alpine_gear","price_amount":{"val":"395.00","currency_code":"USD"}}}}`
	poshBloated := `<!doctype html><html><head><title>Arc'teryx Beta LT Jacket | Poshmark</title><style>` + strings.Repeat(".card{display:block;}", 8000) + `</style></head><body><svg>` + strings.Repeat(`<path d="M0 0 L5 5"/>`, 8000) + `</svg><script>window.__INITIAL_STATE__ = ` + bigState + `;</script><main><h1>Arc'teryx Beta LT Jacket</h1></main></body></html>`
	t0 := time.Now()
	resPosh, okPB := ExtractHTMLOnManifest(prfManifest, poshBloated, "https://poshmark.com/listing/Arcteryx-Beta-LT-Jacket-65a1b2c3d4e5f60123456789", "", nil)
	poshElapsed := time.Since(t0)
	if !okPB || resPosh == nil || !strings.Contains(resPosh.Markdown, "Arc'teryx") || !strings.Contains(resPosh.Markdown, "395.00 USD") {
		t.Fatalf("poshmark bloated __INITIAL_STATE__ extraction failed: %+v", resPosh)
	}
	if poshElapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("poshmark 900KB+ __INITIAL_STATE__ took %v (>25ms budget)", poshElapsed)
	}

	// 3. used-bikes-shopify (upway.co): bloated <script>/<style>/<svg> HTML -> < 25ms
	upwayBloated := `<!doctype html><html><head><title>Gazelle Ultimate C8+ | Upway</title><script type="application/ld+json">{"@type":"Product","name":"Gazelle Ultimate C8+","brand":{"@type":"Brand","name":"Gazelle"},"offers":{"@type":"Offer","price":"2199","priceCurrency":"USD"}}</script><style>` + strings.Repeat(".u{margin:0;}", 15000) + `</style></head><body data-upway-hydrogen=""><svg>` + strings.Repeat(`<circle cx="1" cy="1" r="1"/>`, 15000) + `</svg><script>` + strings.Repeat(`var h={k:"v"};`, 15000) + `</script><main><h1>Gazelle Ultimate C8+</h1><dl><dt>Motor</dt><dd>Bosch Active Line Plus</dd></dl></main></body></html>`
	t1 := time.Now()
	resUp := Wave3ResaleRunHTML("used_bikes_shopify_html", upwayBloated, "https://upway.co/products/gazelle-ultimate-c8", "used-bikes-shopify")
	upElapsed := time.Since(t1)
	if resUp == nil || !strings.Contains(resUp.Markdown, "2199.00 USD") || !strings.Contains(resUp.Markdown, "Bosch Active Line Plus") {
		t.Fatalf("upway bloated HTML extraction failed: %+v", resUp)
	}
	if upElapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("upway bloated HTML took %v (>25ms budget)", upElapsed)
	}

	// 4. creator-digital-stores (gumroad.com/discover): Inertia data-page products
	inertiaPayload := `{"component":"Discover/Index","props":{"products":[{"name":"Pro Notion Finance OS","permalink":"notion-finance-os","price_cents":2900,"currency_code":"USD","seller":{"name":"TemplateCraft"}},{"name":"Blender Shader Pack","url":"https://creator.gumroad.com/l/blender-shaders","price_formatted":"$15.00","seller":{"name":"3DStudio"}}]}}`
	escapedInertia := strings.ReplaceAll(inertiaPayload, `"`, `&quot;`)
	gumDiscoverHTML := `<!doctype html><html><head><title inertia="title">Discover | Gumroad</title></head><body><div id="app" data-page="` + escapedInertia + `"></div></body></html>`
	resGum, okGum := ExtractHTMLOnManifest(cdsManifest, gumDiscoverHTML, "https://gumroad.com/discover", "", nil)
	if !okGum || resGum == nil || len(resGum.Records) != 2 || !strings.Contains(resGum.Markdown, "Pro Notion Finance OS") || !strings.Contains(resGum.Markdown, "29.00 USD") || !strings.Contains(resGum.Markdown, "TemplateCraft") {
		t.Fatalf("gumroad.com/discover Inertia data-page extraction failed: %+v", resGum)
	}
	// Empty <div id="app"></div> without data-page props must still be rejected as SPA shell
	if negGum, okNG := ExtractHTMLOnManifest(cdsManifest, `<!doctype html><html><head><title>Gumroad</title></head><body><div id="app"></div></body></html>`, "https://gumroad.com/discover", "", nil); okNG || negGum != nil {
		t.Fatalf("empty Gumroad <div id=app> shell must return nil, got %+v", negGum)
	}
}

func TestBicycleBlueBookSiblingTagsAndItemList(t *testing.T) {
	raw, err := os.ReadFile(resolveManifestPath("bicycle-blue-book"))
	if err != nil {
		t.Fatalf("read bicycle-blue-book manifest: %v", err)
	}
	m, err := ParseDeclarativeYAMLManifest(raw)
	if err != nil {
		t.Fatalf("parse bicycle-blue-book manifest: %v", err)
	}
	liveLikeHTML := `<!doctype html><html><head><title>2017 All-City Macho King LTD - Bicycle Blue Book</title><meta name="description" content="Find out how much a 2017 All-City Macho King LTD is worth."><script type="application/ld+json">{"@context":"https://schema.org","@type":"ItemList","itemListElement":[{"@type":"ListItem","position":1,"name":"2020 All-City Macho King LTD","url":"https://www.bicyclebluebook.com/value-guide/2020-macho-king-ltd"},{"@type":"ListItem","position":2,"name":"2017 All-City Macho King LTD","url":"https://www.bicyclebluebook.com/value-guide/2017-macho-king-ltd"}]}</script></head><body><main><h1>2017 All-City Macho King LTD</h1><div class="vg-msrp-strip"><p class="vg-msrp-strip__title">Original MSRP</p><p class="text-xl">$3,399</p></div><div><p>Previous used estimate</p><p>$1,084 - $1,115</p></div><div><p>12-month projected trend</p><p><svg><path d="M1,2"/></svg>8 %</p></div></main></body></html>`
	res, ok := ExtractHTMLOnManifest(m, liveLikeHTML, "https://www.bicyclebluebook.com/value-guide/cyclocross/all-city/macho-king-ltd/2017", "", nil)
	if !ok || res == nil {
		t.Fatalf("expected bicycle-blue-book match on sibling-tag valuation + ItemList page")
	}
	for _, want := range []string{
		"- **Original MSRP**: $3399",
		"- **Used Estimate Range**: $1084 - $1115",
		"- **12-Month Projected Trend**: 8%",
		"## Models",
		"2020 All-City Macho King LTD",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("bicycle-blue-book missing %q in Markdown:\n%s", want, res.Markdown)
		}
	}
}

func TestBentoboxMultiDishPerSectionPreserved(t *testing.T) {
	registerBuiltinHTMLModesWave3PropRestIr()
	raw, err := os.ReadFile(resolveManifestPath("bentobox"))
	if err != nil {
		t.Fatalf("read bentobox manifest: %v", err)
	}
	m, err := ParseDeclarativeYAMLManifest(raw)
	if err != nil {
		t.Fatalf("parse bentobox manifest: %v", err)
	}
	menuHTML := `<!doctype html><html><head><title>Menu | Gramercy Tavern</title><script src="https://assets.getbento.com/bento-analytics.js"></script></head><body><h1>Dining Room Menu</h1><section class="menu-section"><h2 class="menu-section__header">First Courses</h2><div class="menu-item"><p class="menu-item__heading--name">Marinated Fluke</p><p class="menu-item__details--description">Citrus, fennel, olive oil</p><p class="menu-item__details--price">$26</p></div><div class="menu-item"><p class="menu-item__heading--name">Beef Tartare</p><p class="menu-item__details--description">Smoked egg yolk, potato</p><p class="menu-item__details--price">$29</p></div></section></body></html>`
	res, ok := ExtractHTMLOnManifest(m, menuHTML, "https://www.gramercytavern.com/dining-room-menu/", "", nil)
	if !ok || res == nil {
		t.Fatalf("expected bentobox match on multi-dish menu-section")
	}
	if !strings.Contains(res.Markdown, "Marinated Fluke") || !strings.Contains(res.Markdown, "Beef Tartare") || len(res.Records) != 2 {
		t.Fatalf("bentobox dropped second dish in .menu-section (records=%d):\n%s", len(res.Records), res.Markdown)
	}
}
