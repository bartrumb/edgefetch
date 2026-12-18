package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestWave3PropRestIRModesRegistered(t *testing.T) {
	modes := []string{
		"multifamily_portals_html",
		"idx_broker_showcase_html",
		"square_toast_menu_html",
		"schema_menu_html",
		"q4_ir_html",
		"ir_portal_pack_html",
		"company_newsrooms_html",
	}
	externalHTMLModesMu.RLock()
	defer externalHTMLModesMu.RUnlock()
	for _, m := range modes {
		if _, ok := externalHTMLModesLazy[m]; !ok {
			t.Fatalf("RegisterExternalHTMLModeLazy missing mode %q", m)
		}
	}
}

func TestWave3PropRestIRHTMLPositiveAndGuards(t *testing.T) {
	loadPRIR := func(slug string) *DeclarativeAdapterManifest {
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

	// #251 appfolio-listings (list + detail + /page-not-found-sub rejection, migrated to dsl_v2)
	afManifest := loadPRIR("appfolio-listings")
	afHTML := `<!doctype html><html><head><title>Rental Listings</title><meta property="og:site_name" content="LAPMG"></head><body><h1>Available Listings</h1><div class="js-listing-item listing-item"><h2 class="listing-item__title"><a class="js-link-to-detail" href="/listings/detail/1111-2222">1234 Sunset Blvd #204</a></h2><div class="listing-item__info">$2,450/mo | 2 bd | 1 ba | 920 sq ft</div></div></body></html>`
	afRes, okAF := ExtractHTMLOnManifest(afManifest, afHTML, "https://lapmg.appfolio.com/listings", "", nil)
	if !okAF || afRes == nil || afRes.ExtractorID != "appfolio-listings" || !strings.Contains(afRes.Markdown, "1234 Sunset Blvd #204") || !strings.Contains(afRes.Markdown, "$2,450") {
		t.Fatalf("appfolio-listings positive failed: %+v", afRes)
	}
	afSoft404 := `<!doctype html><html><head><title>Page not found | AppFolio</title></head><body><h1>Page not found</h1></body></html>`
	if bad, okBad := ExtractHTMLOnManifest(afManifest, afSoft404, "https://www.appfolio.com/page-not-found-sub", "", nil); okBad || bad != nil {
		t.Fatalf("appfolio-listings must reject /page-not-found-sub, got %+v", bad)
	}

	// #252 pm-listing-widgets (Buildium + Propertyware, migrated to dsl_v2)
	pmManifest := loadPRIR("pm-listing-widgets")
	pmHTML := `<!doctype html><html><head><title>Rentals | Portland PM</title></head><body><div class="rentals-filter"></div><div class="featured-listing"><a href="/Resident/public/rentals/4412"><h2 class="featured-listing__title">742 NW Flanders St, Unit 3B</h2></a><p>$1,895 / month | 2 Bed | 1 Bath | 860 sq ft</p></div></body></html>`
	pmRes, okPM := ExtractHTMLOnManifest(pmManifest, pmHTML, "https://portland.managebuilding.com/Resident/public/rentals", "", nil)
	if !okPM || pmRes == nil || pmRes.ExtractorID != "pm-listing-widgets" || !strings.Contains(pmRes.Markdown, "Buildium") || !strings.Contains(pmRes.Markdown, "742 NW Flanders St") {
		t.Fatalf("pm-listing-widgets Buildium failed: %+v", pmRes)
	}
	pwHTML := `<!doctype html><html><head><title>Rentals</title></head><body><div class="pw-listing"><h2>910 Oak Ave</h2><p>$1,650/mo | 2 bd | 2 ba</p><a href="/units/910">Details</a></div></body></html>`
	pwRes, okPW := ExtractHTMLOnManifest(pmManifest, pwHTML, "https://acme.propertyware.com/rentals", "", nil)
	if !okPW || pwRes == nil || !strings.Contains(pwRes.Markdown, "Propertyware") {
		t.Fatalf("pm-listing-widgets Propertyware failed: %+v", pwRes)
	}

	// #253 multifamily-portals (Jonah/RentCafe + .ashx guard)
	mfHTML := `<!doctype html><html><head><title>Floor Plans | Canvas at Midlothian</title><meta name="generator" content="Jonah Systems"></head><body><div class="floorplan-details__toggle"><h2 class="floorplan-name">The Oakwood</h2><div class="lease-term-wrap__item">$1,725/mo | 2 Bed | 2 Bath | 1,080 sq ft</div></div></body></html>`
	mfRes := Wave3PropRestIRRunHTML("multifamily_portals_html", mfHTML, "https://www.canvasatmidlothian.com/", "")
	if mfRes == nil || mfRes.ExtractorID != "multifamily-portals" || !strings.Contains(mfRes.Markdown, "The Oakwood") {
		t.Fatalf("multifamily-portals failed: %+v", mfRes)
	}
	if ashx := Wave3PropRestIRRunHTML("multifamily_portals_html", mfHTML, "https://www.rentcafe.com/availableunits.ashx", ""); ashx != nil {
		t.Fatalf("multifamily-portals must reject .ashx URLs disallowed by robots.txt")
	}

	// #254 idx-broker-showcase (Showcase IDX + IDX Broker)
	sidxHTML := `<!doctype html><html><head><title>Featured Homes | Entity Realty</title><script src="https://search.showcaseidx.com/js/app-1234.js"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":"RealEstateAgent","name":"Entity Realty","telephone":"(512) 555-0199","url":"https://entityrealty.com/"}</script></head><body><div class="sidx-listing" data-mls="ATX99812"><h2 class="sidx-address">410 Barton Springs Rd</h2><p>$685,000 | 3 Bed | 2.5 Bath | 2,140 sq ft</p></div></body></html>`
	idxRes := Wave3PropRestIRRunHTML("idx_broker_showcase_html", sidxHTML, "https://entityrealty.com/", "")
	if idxRes == nil || idxRes.ExtractorID != "idx-broker-showcase" || !strings.Contains(idxRes.Markdown, "ATX99812") || !strings.Contains(idxRes.Markdown, "Entity Realty") {
		t.Fatalf("idx-broker-showcase Showcase failed: %+v", idxRes)
	}
	idxBrokerHTML := `<!doctype html><html><head><title>Home Search</title></head><body><div id="IDX-main"><div class="IDX-resultsCell"><span class="IDX-resultsAddress">88 Pine St</span><span class="IDX-resultsMLS">MLS100</span><p>$540,000 | 3 Bed | 2 Bath</p><a href="/idx/details/listing/a001/100">View</a></div></div></body></html>`
	idxBRes := Wave3PropRestIRRunHTML("idx_broker_showcase_html", idxBrokerHTML, "https://demo.idxbroker.com/idx/results/listings", "")
	if idxBRes == nil || !strings.Contains(idxBRes.Markdown, "88 Pine St") {
		t.Fatalf("idx-broker-showcase IDX Broker failed: %+v", idxBRes)
	}

	// #255 popmenu (migrated to dsl_v2)
	popHTML := `<!doctype html><html><head><title>Menu | Sample Bistro</title><meta property="og:site_name" content="Sample Bistro"></head><body><div class="pop-menu"><div class="pm-menu-item"><h3 class="item-title">Wood-Fired Margherita</h3><span class="item-price">$18.50</span><p class="item-description">San Marzano tomatoes and basil.</p></div></div></body></html>`
	popRes, okPop := ExtractHTMLOnManifest(loadPRIR("popmenu"), popHTML, "https://samplebistro.popmenu.com/menu", "", nil)
	if !okPop || popRes == nil || popRes.ExtractorID != "popmenu" || !strings.Contains(popRes.Markdown, "Wood-Fired Margherita") {
		t.Fatalf("popmenu failed: %+v", popRes)
	}

	// #256 bentobox (migrated to dsl_v2)
	bentoHTML := `<!doctype html><html><head><title>Menu | Gramercy Tavern</title><script src="https://assets.getbento.com/bento-analytics.js"></script></head><body><section class="menu-section"><h2 class="menu-section__header">First Courses</h2><div class="menu-item"><p class="menu-item__heading--name">Roasted Maitake Mushrooms</p><p class="menu-item__details--description">Brioche, egg yolk</p><p class="menu-item__details--price">$28</p></div></section></body></html>`
	bentoRes, okBento := ExtractHTMLOnManifest(loadPRIR("bentobox"), bentoHTML, "https://www.gramercytavern.com/dining-room-menu/", "", nil)
	if !okBento || bentoRes == nil || bentoRes.ExtractorID != "bentobox" || !strings.Contains(bentoRes.Markdown, "Roasted Maitake Mushrooms") {
		t.Fatalf("bentobox failed: %+v", bentoRes)
	}

	// #257 square-toast-menu (Square restaurant + Toast order.toasttab.com)
	sqRestHTML := `<!doctype html><html><head><title>Online Menu</title><meta property="og:site_name" content="Rincon MX Restaurant"></head><body><!--square-online-featureflags--><div id="app"></div><script>window.__BOOTSTRAP_STATE__ = {"selectedVertical":"restaurant","verticalV4":"quick-serve-restaurant","squareMerchantId":"MLR998877","storeInfo":{"name":"Rincon MX Restaurant","currency":"USD","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Online Menu","site_link":"/shop/online-menu/LL5C6YEQHRVCYJVZRVRVY4WR"},"2":{"name":"Tacos & Bowls","site_link":"/shop/tacos-bowls/2"}}}};</script></body></html>`
	sqRes := Wave3PropRestIRRunHTML("square_toast_menu_html", sqRestHTML, "https://rinconmx-restaurant.square.site/shop/online-menu/LL5C6YEQHRVCYJVZRVRVY4WR", "")
	if sqRes == nil || sqRes.ExtractorID != "square-toast-menu" || !strings.Contains(sqRes.Markdown, "Rincon MX Restaurant") || !strings.Contains(sqRes.Markdown, "Tacos & Bowls") {
		t.Fatalf("square-toast-menu Square failed: %+v", sqRes)
	}
	toastHTML := `<!doctype html><html><head><title>Order Online | Over the Counter</title><meta property="og:site_name" content="Over the Counter"></head><body><div data-testid="menu-group"><div data-testid="menu-item"><h3 data-testid="item-name">Classic Smash Burger</h3><span data-testid="price">$14.50</span><p class="description">Double patty, cheddar, house sauce</p></div></div></body></html>`
	toastRes := Wave3PropRestIRRunHTML("square_toast_menu_html", toastHTML, "https://order.toasttab.com/online/over-the-counter-3", "")
	if toastRes == nil || toastRes.ExtractorID != "square-toast-menu" || !strings.Contains(toastRes.Markdown, "Classic Smash Burger") {
		t.Fatalf("square-toast-menu Toast failed: %+v", toastRes)
	}

	// #258 schema-menu (Menu JSON-LD positive + plain Restaurant non-hijack guard)
	menuLD := `<!doctype html><html><head><title>Menu | Chili's</title><script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"Menu","name":"Chili's Menu","hasMenuSection":[{"@type":"MenuSection","name":"Appetizers","hasMenuItem":[{"@type":"MenuItem","name":"Skillet Queso","description":"Warm beef queso","offers":{"@type":"Offer","price":"11.29","priceCurrency":"USD"}}]}]}]}</script></head><body><h1>Chili's Menu</h1></body></html>`
	smRes := Wave3PropRestIRRunHTML("schema_menu_html", menuLD, "https://www.chilis.com/menu", "")
	if smRes == nil || smRes.ExtractorID != "schema-menu" || !strings.Contains(smRes.Markdown, "Skillet Queso") || !strings.Contains(smRes.Markdown, "USD 11.29") {
		t.Fatalf("schema-menu positive failed: %+v", smRes)
	}
	plainRestaurantLD := `<!doctype html><html><head><title>Tartine Bakery</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Restaurant","name":"Tartine Bakery","servesCuisine":"Bakery"}</script></head><body><h1>Tartine</h1></body></html>`
	if hijacked := Wave3PropRestIRRunHTML("schema_menu_html", plainRestaurantLD, "https://tartinebakery.com/", ""); hijacked != nil {
		t.Fatalf("schema-menu MUST NOT hijack plain Restaurant without Menu/MenuSection/MenuItem/hasMenu, got %+v", hijacked)
	}

	// #259 q4-ir HTML
	q4HTML := `<!doctype html><html><head><title>News | Braze IR</title><script src="https://s202.q4cdn.com/app.js"></script></head><body><div class="module_item"><a class="module_headline" href="/news/q3-results">Braze Reports Q3 Fiscal Results</a><span class="module_date-text">12/04/2026</span></div></body></html>`
	q4Res := Wave3PropRestIRRunHTML("q4_ir_html", q4HTML, "https://investors.braze.com/news", "")
	if q4Res == nil || q4Res.ExtractorID != "q4-ir" || !strings.Contains(q4Res.Markdown, "Braze Reports Q3 Fiscal Results") {
		t.Fatalf("q4-ir HTML failed: %+v", q4Res)
	}

	// #260 ir-portal-pack HTML (Notified/Intrado + Equisolve)
	irNotified := `<!doctype html><html><head><title>Press Releases | Iridium</title></head><body><div class="wd_newsfeed_releases"><div class="wd_item"><div class="wd_title"><a href="/2026-11-10-Iridium-Update">Iridium Expands Direct-to-Device Network</a></div><div class="wd_date">Nov 10, 2026</div><div class="wd_subtitle">New satellite constellation milestones achieved.</div></div></div></body></html>`
	irRes := Wave3PropRestIRRunHTML("ir_portal_pack_html", irNotified, "https://investor.iridium.com/press-releases", "")
	if irRes == nil || irRes.ExtractorID != "ir-portal-pack" || !strings.Contains(irRes.Markdown, "Iridium Expands Direct-to-Device Network") {
		t.Fatalf("ir-portal-pack HTML failed: %+v", irRes)
	}

	// #261 company-newsrooms HTML (Prowly)
	prowlyHTML := `<!doctype html><html><head><title>Residence Newsroom</title><link rel="alternate" type="application/rss+xml" href="https://residence.prowly.com/rss"></head><body><div class="pr-story"><h2 class="pr-story-title"><a href="/12345-anthology">Residence Launches New Anthology</a></h2><time>2026-11-10</time><p class="pr-story-lead">Annual Nordic design book.</p></div></body></html>`
	cnRes := Wave3PropRestIRRunHTML("company_newsrooms_html", prowlyHTML, "https://residence.prowly.com/", "")
	if cnRes == nil || cnRes.ExtractorID != "company-newsrooms" || !strings.Contains(cnRes.Markdown, "Residence Launches New Anthology") {
		t.Fatalf("company-newsrooms HTML failed: %+v", cnRes)
	}

	// RunWave3PropRestIRHTMLMode smoke test
	if encoded, okEnc := RunWave3PropRestIRHTMLMode("schema_menu_html", menuLD, "https://www.chilis.com/menu"); !okEnc || !json.Valid([]byte(encoded)) {
		t.Fatalf("RunWave3PropRestIRHTMLMode failed: ok=%v", okEnc)
	}
}

func TestWave3PropRestIRJSONAndRSSModes(t *testing.T) {
	// #259 q4-ir dsl:2 PressRelease + Event + empty rejection
	q4Raw, errQ4 := os.ReadFile(resolveManifestPath("q4-ir"))
	if errQ4 != nil {
		t.Fatalf("read q4-ir.yaml: %v", errQ4)
	}
	q4Manifest, errQ4P := ParseDeclarativeYAMLManifest(q4Raw)
	if errQ4P != nil {
		t.Fatalf("parse q4-ir.yaml: %v", errQ4P)
	}
	q4PR := `{"GetPressReleaseListResult":[{"Headline":"Q4 Systems Reports Record Q3","PressReleaseDate":"11/12/2026 08:00:00","LinkToDetailPage":"https://mtr.q4web.com/news/q3","ShortBody":"Revenue up 24% YoY."}]}`
	prURL := "https://mtr.q4web.com/feed/PressRelease.svc/GetPressReleaseList"
	prDoc, ok := FormatTwinOnManifest(q4Manifest, prURL, q4PR, prURL)
	if !ok || prDoc == nil || !strings.Contains(prDoc.Markdown, "Q4 Systems Reports Record Q3") {
		t.Fatalf("q4-ir dsl:2 press release failed: ok=%v doc=%+v", ok, prDoc)
	}
	q4Ev := `{"GetEventListResult":[{"Title":"Q3 Earnings Call","StartDate":"12/04/2026 17:00:00","LinkToDetailPage":"https://investors.braze.com/events/q3","WebcastLink":"https://events.q4inc.com/attendee/123"}]}`
	evURL := "https://investors.braze.com/feed/Event.svc/GetEventList"
	evDoc, okEv := FormatTwinOnManifest(q4Manifest, evURL, q4Ev, evURL)
	if !okEv || evDoc == nil || !strings.Contains(evDoc.Markdown, "Q3 Earnings Call") {
		t.Fatalf("q4-ir dsl:2 event failed: ok=%v doc=%+v", okEv, evDoc)
	}
	if _, okEmpty := FormatTwinOnManifest(q4Manifest, prURL, `{"GetPressReleaseListResult":[]}`, prURL); okEmpty {
		t.Fatalf("q4-ir dsl:2 empty result must return false")
	}

	// #260 ir-portal-pack dsl:2 XML + #261 company-newsrooms dsl:2 XML
	irRaw, errIR := os.ReadFile(resolveManifestPath("ir-portal-pack"))
	if errIR != nil {
		t.Fatalf("read ir-portal-pack.yaml: %v", errIR)
	}
	irManifest, errIRP := ParseDeclarativeYAMLManifest(irRaw)
	if errIRP != nil {
		t.Fatalf("parse ir-portal-pack.yaml: %v", errIRP)
	}
	rssXML := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Bowhead Press Releases</title><item><title>Bowhead Reports Q3</title><link>https://ir.bowheadspecialty.com/news/q3</link><pubDate>Wed, 04 Nov 2026 21:00:00 GMT</pubDate><description>Strong underwriting growth.</description></item></channel></rss>`
	irURL := "https://ir.bowheadspecialty.com/news-events/press-releases/rss"
	irRSSDoc, okIR := FormatTwinOnManifest(irManifest, irURL, rssXML, irURL)
	if !okIR || irRSSDoc == nil || !strings.Contains(irRSSDoc.Markdown, "Bowhead Reports Q3") {
		t.Fatalf("ir-portal-pack dsl:2 XML failed: ok=%v doc=%+v", okIR, irRSSDoc)
	}
	cnRaw, errCN := os.ReadFile(resolveManifestPath("company-newsrooms"))
	if errCN != nil {
		t.Fatalf("read company-newsrooms.yaml: %v", errCN)
	}
	cnManifest, errCNP := ParseDeclarativeYAMLManifest(cnRaw)
	if errCNP != nil {
		t.Fatalf("parse company-newsrooms.yaml: %v", errCNP)
	}
	cnURL := "https://residence.prowly.com/rss"
	cnRSSDoc, okCN := FormatTwinOnManifest(cnManifest, cnURL, rssXML, cnURL)
	if !okCN || cnRSSDoc == nil || !strings.Contains(cnRSSDoc.Markdown, "Bowhead Reports Q3") {
		t.Fatalf("company-newsrooms dsl:2 XML failed: ok=%v doc=%+v", okCN, cnRSSDoc)
	}
	if _, okEmptyRSS := FormatTwinOnManifest(cnManifest, cnURL, `<?xml version="1.0"?><rss version="2.0"><channel><title>Empty</title></channel></rss>`, cnURL); okEmptyRSS {
		t.Fatalf("empty RSS feed must fail")
	}
	if encoded, errEnc := json.Marshal(cnRSSDoc); errEnc != nil || !json.Valid(encoded) {
		t.Fatalf("company-newsrooms dsl:2 XML JSON marshal failed: %v", errEnc)
	}
}

func TestWave3PropRestIRNegativeShellsAcrossAllModes(t *testing.T) {
	modes := []string{
		"multifamily_portals_html",
		"idx_broker_showcase_html",
		"square_toast_menu_html",
		"schema_menu_html",
		"q4_ir_html",
		"ir_portal_pack_html",
		"company_newsrooms_html",
	}
	negShells := []struct {
		name string
		url  string
		html string
	}{
		{
			name: "404-not-found",
			url:  "https://example.com/404",
			html: `<!doctype html><html><head><title>404 Page Not Found</title></head><body><h1>Not Found</h1></body></html>`,
		},
		{
			name: "redirect-to-error",
			url:  "https://example.com/error",
			html: `<!doctype html><html><head><title>Error</title></head><body><h1>Error</h1></body></html>`,
		},
		{
			name: "appfolio-page-not-found-sub",
			url:  "https://www.appfolio.com/page-not-found-sub",
			html: `<!doctype html><html><head><title>Page not found | AppFolio</title></head><body><div class="js-listing-item">Fake</div></body></html>`,
		},
		{
			name: "cloudflare-challenge",
			url:  "https://order.toasttab.com/online/demo",
			html: `<!doctype html><html><head><title>Just a moment...</title><script>window._cf_chl_opt={cvId:'3'};</script></head><body><div class="challenge-platform">Checking your browser</div></body></html>`,
		},
		{
			name: "waf-403-forbidden",
			url:  "https://demo.idxbroker.com/idx/results",
			html: `<!doctype html><html><head><title>403 Forbidden</title></head><body><h1>403 Forbidden</h1><p>You don't have permission to access this resource.</p></body></html>`,
		},
		{
			name: "maintenance-503",
			url:  "https://example.com/listings",
			html: `<!doctype html><html><head><title>503 Service Unavailable</title></head><body><h1>Scheduled Maintenance</h1><p>This site is down for maintenance.</p></body></html>`,
		},
		{
			name: "empty-spa-shell",
			url:  "https://example.com/menu",
			html: `<!doctype html><html><head><title>Loading...</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`,
		},
	}

	for _, m := range modes {
		for _, tc := range negShells {
			if got := Wave3PropRestIRRunHTML(m, tc.html, tc.url, ""); got != nil {
				t.Fatalf("mode %q leaked on negative shell %q: %+v", m, tc.name, got)
			}
		}
	}

	// Verify content_state classifies AppFolio soft-404 & Cloudflare challenge as non-active
	csAF := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status:   200,
		URL:      "https://rpmexpress.appfolio.com/listings",
		FinalURL: "https://www.appfolio.com/page-not-found-sub",
		RawHTML:  `<!doctype html><html><head><title>Page not found | AppFolio</title></head><body><h1>Page not found</h1><p>The page you requested could not be found.</p></body></html>`,
		Markdown: "Page not found",
	})
	if csAF.State == "active" {
		t.Fatalf("AppFolio /page-not-found-sub must never classify as active, got %q", csAF.State)
	}
}

func TestWave3PropRestIRNonHijackAndCisionRegressions(t *testing.T) {
	// Finding 1: company-newsrooms MUST NOT hijack articles containing "decision", "precision", etc.
	for _, word := range []string{"decision", "precision", "incision"} {
		articleHTML := `<!doctype html><html><head><title>Editorial on ` + word + `</title><script type="application/ld+json">{"@type":"Article","headline":"Making a ` + word + `"}</script></head><body><article><h1>Making a ` + word + `</h1><p>Thoughtful analysis on ` + word + ` making in engineering.</p></article></body></html>`
		if got := Wave3PropRestIRRunHTML("company_newsrooms_html", articleHTML, "https://blog.example.org/post", ""); got != nil {
			t.Fatalf("company-newsrooms hijacked unrelated article containing %q: %+v", word, got)
		}
	}
	// Positive Cision newsroom MUST still match via Cision-specific markers or host
	cisionHTML := `<!doctype html><html><head><title>Newsroom | Tietoevry</title><meta name="generator" content="Powered by Cision"></head><body><div class="cision-article"><h2><a href="/release/1">Tietoevry Reports Q3</a></h2><p>Strong cloud revenue growth.</p></div></body></html>`
	if got := Wave3PropRestIRRunHTML("company_newsrooms_html", cisionHTML, "https://news.cision.com/tietoevry", ""); got == nil || got.ExtractorID != "company-newsrooms" {
		t.Fatalf("company-newsrooms Cision positive failed: %+v", got)
	}

	// Finding 2: ir-portal-pack MUST NOT hijack corporate pages mentioning "corporation" and "press-releases"
	corpHTML := `<!doctype html><html><head><title>About Acme Corporation</title><script type="application/ld+json">{"@type":"Organization","name":"Acme Corporation"}</script></head><body><nav><a href="/press-releases">Press Releases</a></nav><article><h1>About Acme Corporation</h1><p>Founded in 1980.</p></article></body></html>`
	if got := Wave3PropRestIRRunHTML("ir_portal_pack_html", corpHTML, "https://www.acme.example.com/about", ""); got != nil {
		t.Fatalf("ir-portal-pack hijacked generic corporation + press-releases page: %+v", got)
	}

	// Finding 3: idx-broker-showcase MUST NOT hijack standalone RealEstateAgent or Product JSON-LD without IDX/MLS markers
	standaloneAgentHTML := `<!doctype html><html><head><title>Jane Doe Realty</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"RealEstateAgent","name":"Jane Doe Realty","telephone":"(555) 123-4567","address":{"@type":"PostalAddress","streetAddress":"100 Main St","addressLocality":"Austin","addressRegion":"TX"}}</script></head><body><h1>Jane Doe Realty</h1></body></html>`
	if got := Wave3PropRestIRRunHTML("idx_broker_showcase_html", standaloneAgentHTML, "https://janedoerealty.example.com/", ""); got != nil {
		t.Fatalf("idx-broker-showcase hijacked standalone RealEstateAgent without IDX markers: %+v", got)
	}
	// Standalone RealEstateAgent MUST resolve cleanly to schema-localbusiness
	if lb := runSchemaHTMLMode(t, "schema_localbusiness_html", standaloneAgentHTML, "https://janedoerealty.example.com/", ""); lb == nil || lb.ExtractorID != "schema-localbusiness" {
		t.Fatalf("standalone RealEstateAgent should resolve to schema-localbusiness, got %+v", lb)
	}
}

func TestWave3PropRestIRM7ProwlyAndCisionCards(t *testing.T) {
	// 1. Prowly newsroom with <h5 class="header-font pr-story__header"> inside .pr-story (residence.prowly.com)
	prowlyHTML := `<!doctype html><html><head><title>Residence Newsroom</title></head><body><div class="pr-story"><a href="/301-spring-collection"><h5 class="header-font pr-story__header">Residence Launches Spring Collection</h5></a><p class="pr-story-lead">Architectural lighting debuts in Stockholm.</p></div></body></html>`
	pRes := Wave3PropRestIRRunHTML("company_newsrooms_html", prowlyHTML, "https://residence.prowly.com/", "company-newsrooms")
	if pRes == nil || pRes.ExtractorID != "company-newsrooms" || len(pRes.Records) != 1 || !strings.Contains(pRes.Markdown, "Residence Launches Spring Collection") || !strings.Contains(pRes.Markdown, "https://residence.prowly.com/301-spring-collection") {
		t.Fatalf("company-newsrooms Prowly .pr-story__header/h5 failed: %+v", pRes)
	}

	// 2. Cision newsroom with .container-card / .card-information (news.cision.com/tietoevry)
	cisionCardHTML := `<!doctype html><html><head><title>Tietoevry Newsroom</title></head><body><div class="container-card"><div class="card-information"><h3><a href="/tietoevry/r/tietoevry-q4-report,c4100001">Tietoevry Publishes Q4 Interim Report</a></h3><time>2025-02-14</time><p>Cloud engineering revenue grew 12 percent.</p></div></div></body></html>`
	cRes := Wave3PropRestIRRunHTML("company_newsrooms_html", cisionCardHTML, "https://news.cision.com/tietoevry", "company-newsrooms")
	if cRes == nil || cRes.ExtractorID != "company-newsrooms" || len(cRes.Records) != 1 || !strings.Contains(cRes.Markdown, "Tietoevry Publishes Q4 Interim Report") || !strings.Contains(cRes.Markdown, "2025-02-14") {
		t.Fatalf("company-newsrooms Cision .container-card/.card-information failed: %+v", cRes)
	}

	// 3. Cision standalone .card-information fallback
	cisionInfoOnlyHTML := `<!doctype html><html><head><title>Tietoevry Newsroom</title></head><body><div class="card-information"><h4><a href="/tietoevry/r/ai-platform,c4100002">Tietoevry Launches AI Platform</a></h4><p>Enterprise AI governance update.</p></div></body></html>`
	ciRes := Wave3PropRestIRRunHTML("company_newsrooms_html", cisionInfoOnlyHTML, "https://news.cision.com/tietoevry", "company-newsrooms")
	if ciRes == nil || len(ciRes.Records) != 1 || !strings.Contains(ciRes.Markdown, "Tietoevry Launches AI Platform") {
		t.Fatalf("company-newsrooms standalone .card-information failed: %+v", ciRes)
	}

	// 4. Cision SSR newsroom with passive Cloudflare challenge-platform JS detection script + real cards MUST succeed;
	// small <16KB challenge-platform shell without body markers MUST still be rejected.
	cisionWithCF := `<!doctype html><html><head><title>Tietoevry Newsroom</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><h1>Tietoevry Newsroom</h1><div class="container-card"><div class="card-information"><h3><a href="/tietoevry/r/q1,c4100003">Tietoevry Announces Q1 Results</a></h3><time>2026-04-22</time><p>Strong digital engineering performance.</p></div></div></body></html>`
	if cfRes := Wave3PropRestIRRunHTML("company_newsrooms_html", cisionWithCF, "https://news.cision.com/tietoevry", "company-newsrooms"); cfRes == nil || len(cfRes.Records) != 1 {
		t.Fatalf("company-newsrooms must allow valid Cision SSR page with passive challenge-platform script, got: %+v", cfRes)
	}
	cfNeg := `<!doctype html><html><head><title>Security Check</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><div id="cf"></div></body></html>`
	if cfNegRes := Wave3PropRestIRRunHTML("company_newsrooms_html", cfNeg, "https://news.cision.com/tietoevry", "company-newsrooms"); cfNegRes != nil {
		t.Fatalf("company-newsrooms must reject small challenge-platform shell without body markers, got: %+v", cfNegRes)
	}
}
