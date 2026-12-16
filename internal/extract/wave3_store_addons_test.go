package extract

import (
	"strings"
	"testing"
	"time"
)

func TestWave3StoreAddonsRegistryAndCompanionNoOp(t *testing.T) {
	htmlModes := []string{
		"shopify_hydrogen_html",
		"recharge_bold_subscriptions_html",
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
		"klaviyo_attentive_forms_html",
	}
	for _, m := range htmlModes {
		if !IsWave3StoreAddonsHTMLMode(m) {
			t.Fatalf("IsWave3StoreAddonsHTMLMode(%q) = false", m)
		}
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", m)
		}
	}
	for _, jm := range []string{"shopify_filter_apps_json", "rebuy_searchanise_json"} {
		if !IsWave3StoreAddonsJSONMode(jm) {
			t.Fatalf("IsWave3StoreAddonsJSONMode(%q) = false", jm)
		}
	}

	// Companion-only page-key HTML modes MUST return nil so they never preempt shopify_html
	shopifyPDP := `<!doctype html><html><head><title>Layering Collection | Henry Rose</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"The Layering Collection"}</script></head><body><h1>The Layering Collection</h1></body></html>`
	for _, noopMode := range []string{"shopify_filter_apps_html", "rebuy_searchanise_html"} {
		if res := Wave3StoreAddonsRunHTML(noopMode, shopifyPDP, "https://www.henryrose.com/products/the-layering-collection", ""); res != nil {
			t.Fatalf("companion-only mode %q must return nil, got %+v", noopMode, res)
		}
	}
}

func TestWave3StoreAddonsPlatformTwinStorefrontGraphQL(t *testing.T) {
	html := `<!doctype html><html><head><title>The Layering Collection</title><script>window.Shopify = {shop:"henryrose.myshopify.com"}; const storefrontAccessToken = "c6f547549c3f539b991db94e4c0fb111";</script></head><body><h1>The Layering Collection</h1></body></html>`

	// Opt-out via AllowPageKeyTwins = false
	off := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{
		PageURL:           "https://www.henryrose.com/products/the-layering-collection",
		AllowPageKeyTwins: BoolPtr(false),
	})
	if off.Matched {
		t.Fatalf("expected Matched=false when AllowPageKeyTwins=false, got %+v", off)
	}

	// Default ON (nil) and explicit true
	for _, ptr := range []*bool{nil, BoolPtr(true)} {
		cand := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{
			PageURL:           "https://www.henryrose.com/products/the-layering-collection",
			AllowPageKeyTwins: ptr,
		})
		if !cand.Matched || cand.AdapterID != "shopify-storefront-graphql" {
			t.Fatalf("expected shopify-storefront-graphql twin, got %+v", cand)
		}
		if cand.FetchURL != "https://www.henryrose.com/api/2024-10/graphql.json" {
			t.Fatalf("unexpected same-origin FetchURL: %q", cand.FetchURL)
		}
		if cand.Method != "POST" || !cand.RequiresPageKeyOptIn || cand.FormatMode != "json:shopify_storefront_graphql_json" {
			t.Fatalf("unexpected candidate metadata: %+v", cand)
		}
		if cand.Headers["X-Shopify-Storefront-Access-Token"] != "c6f547549c3f539b991db94e4c0fb111" {
			t.Fatalf("missing storefront access token header: %+v", cand.Headers)
		}
		if !strings.Contains(cand.RequestBody, "the-layering-collection") {
			t.Fatalf("expected product handle in GraphQL body: %s", cand.RequestBody)
		}
	}

	// Rule 7: Cross-origin page-key-config MUST be rejected
	evilHTML := `<html><head><script id="page-key-config" type="application/json">{"provider":"shopify-storefront-graphql","endpoint":"https://evil.example.net/api/2024-10/graphql.json","apiKey":"abc123456789012345"}</script></head></html>`
	if evil := DiscoverPlatformCompanionTwin(evilHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://www.henryrose.com/",
		AllowPageKeyTwins: BoolPtr(true),
	}); evil.Matched {
		t.Fatalf("Rule 7 violation: cross-origin storefront GraphQL endpoint must be rejected, got %+v", evil)
	}
}

func TestWave3StoreAddonsJSONModesPositiveAndNegative(t *testing.T) {
	// 1. #262 shopify_storefront_graphql_json (single product via FormatRound2JSONDoc + catalog + error rejection)
	gqlProduct := `{"data":{"product":{"id":"gid://shopify/Product/15400794882138","handle":"the-layering-collection","title":"The Layering Collection","vendor":"Henry Rose","productType":"Fragrance Set","onlineStoreUrl":"https://www.henryrose.com/products/the-layering-collection","description":"Explore clean fine fragrances.","priceRange":{"minVariantPrice":{"amount":"45.0","currencyCode":"USD"},"maxVariantPrice":{"amount":"45.0","currencyCode":"USD"}},"variants":{"edges":[{"node":{"id":"gid://shopify/ProductVariant/1","title":"Discovery Set","sku":"HR-LAY-01","availableForSale":true,"price":{"amount":"45.0","currencyCode":"USD"}}}]}}}}`
	doc, ok := FormatRound2JSONDoc("shopify_storefront_graphql_json", []byte(gqlProduct), nil, "https://www.henryrose.com/api/2024-10/graphql.json")
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "The Layering Collection") || !strings.Contains(doc.Markdown, "45.00 USD") || !strings.Contains(doc.Markdown, "HR-LAY-01") {
		t.Fatalf("shopify_storefront_graphql_json single product failed: ok=%v doc=%+v", ok, doc)
	}
	if _, errOK := FormatRound2JSONDoc("shopify_storefront_graphql_json", []byte(`{"errors":[{"message":"Unauthorized"}],"data":{}}`), nil, "https://www.henryrose.com/api/2024-10/graphql.json"); errOK {
		t.Fatalf("shopify_storefront_graphql_json must reject GraphQL errors with empty data")
	}

	// 2. #265 shopify_filter_apps_json (Boost Commerce + Globo + 403 rejection)
	boostJSON := `{"total_product":2,"products":[{"id":101,"title":"MagSafe Leather Case","handle":"magsafe-leather-case","vendor":"Casely","product_type":"Phone Case","price_min":35,"available":true,"url":"/products/magsafe-leather-case"}],"filter":{"options":[{"label":"Device","values":[{"key":"iPhone 16 Pro"}]}]}}`
	fDoc, okF := FormatWave3StoreAddonsJSONDoc("shopify_filter_apps_json", []byte(boostJSON), nil, "https://services.mybcapps.com/bc-sf-filter/filter?shop=get-casely.myshopify.com")
	if !okF || fDoc == nil || !strings.Contains(fDoc.Markdown, "MagSafe Leather Case") || !strings.Contains(fDoc.Markdown, "iPhone 16 Pro") {
		t.Fatalf("shopify_filter_apps_json failed: ok=%v doc=%+v", okF, fDoc)
	}
	if _, errF := FormatWave3StoreAddonsJSONDoc("shopify_filter_apps_json", []byte(`{"message":"403 Forbidden: "}`), nil, "https://services.mybcapps.com/bc-sf-filter/filter"); errF {
		t.Fatalf("shopify_filter_apps_json must reject 403 Forbidden payload")
	}

	// 3. #266 rebuy_searchanise_json (Searchanise + Rebuy + error rejection)
	saJSON := `{"totalItems":318,"items":[{"product_id":"901","title":"Liquid Chlorophyll Drops","product_code":"MR-CHL-01","price":"24.95","vendor":"MaryRuth Organics","link":"https://www.maryruthorganics.com/products/chlorophyll"}]}`
	rDoc, okR := FormatWave3StoreAddonsJSONDoc("rebuy_searchanise_json", []byte(saJSON), nil, "https://www.searchserverapi.com/getresults?apiKey=1Q7P8A7s4h&q=&output=json")
	if !okR || rDoc == nil || !strings.Contains(rDoc.Markdown, "Liquid Chlorophyll Drops") || !strings.Contains(rDoc.Markdown, "MR-CHL-01") {
		t.Fatalf("rebuy_searchanise_json failed: ok=%v doc=%+v", okR, rDoc)
	}
	rebuyJSON := `{"data":[{"id":77,"title":"Electrolyte Powder","handle":"electrolyte-powder","vendor":"Hydrate","variants":[{"sku":"HYD-1","price":"29.00"}]}]}`
	rbDoc, okRB := FormatWave3StoreAddonsJSONDoc("rebuy_searchanise_json", []byte(rebuyJSON), nil, "https://rebuyengine.com/api/v1/products/recommended?key=pub123")
	if !okRB || rbDoc == nil || !strings.Contains(rbDoc.Markdown, "Electrolyte Powder") {
		t.Fatalf("rebuy_searchanise_json Rebuy failed: ok=%v doc=%+v", okRB, rbDoc)
	}
	if _, errR := FormatWave3StoreAddonsJSONDoc("rebuy_searchanise_json", []byte(`{"error":"Invalid API key"}`), nil, "https://www.searchserverapi.com/getresults"); errR {
		t.Fatalf("rebuy_searchanise_json must reject error JSON")
	}
}

func TestWave3StoreAddonsHTMLModesPositiveAndPreemption(t *testing.T) {
	// 1. #263 shopify-hydrogen
	hydroHTML := `<!doctype html><html><head><title>Hydrogen Demo Store</title><script>window.__remixContext = {"basename":"/","isSpaMode":false,"state":{"loaderData":{"root":{"layout":{"shop":{"id":"gid://shopify/Shop/55145660472","name":"Hydrogen Demo Store","description":"Official Shopify Hydrogen storefront."}}},"routes/_index":{"featuredCollections":{"nodes":[{"id":"gid://shopify/Collection/1","title":"Snowboards","handle":"snowboards"}]},"recommendedProducts":{"nodes":[{"id":"gid://shopify/Product/1","title":"The Hydrogen Snowboard","handle":"hydrogen-snowboard","vendor":"Snowdevil","priceRange":{"minVariantPrice":{"amount":"699.95","currencyCode":"USD"}}}]}}}}};</script></head><body><h1>Hydrogen Demo Store</h1></body></html>`
	hRes := Wave3StoreAddonsRunHTML("shopify_hydrogen_html", hydroHTML, "https://hydrogen.shop/", "")
	if hRes == nil || hRes.ExtractorID != "shopify-hydrogen" || !strings.Contains(hRes.Markdown, "The Hydrogen Snowboard") || !strings.Contains(hRes.Markdown, "Snowboards") {
		t.Fatalf("shopify_hydrogen_html positive failed: %+v", hRes)
	}
	nonShopifyRemix := `<!doctype html><html><head><title>My Remix Blog</title><script>window.__remixContext = {"basename":"/","state":{"loaderData":{"root":{"title":"Plain Remix App"}}}};</script></head><body><h1>My Remix Blog</h1></body></html>`
	if got := Wave3StoreAddonsRunHTML("shopify_hydrogen_html", nonShopifyRemix, "https://blog.example.com/", ""); got != nil {
		t.Fatalf("shopify_hydrogen_html must reject non-Shopify Remix apps, got %+v", got)
	}

	// 2. #264 recharge-bold-subscriptions (positive + non-preemption on normal Shopify PDP)
	rcHTML := `<!doctype html><html><head><title>100% Recycled Toilet Paper | Who Gives A Crap</title><script src="https://static.rechargecdn.com/assets/js/widget.min.js?shop=getgoodgoods-usa.myshopify.com"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"100% Recycled Toilet Paper Jumbo Rolls","brand":{"@type":"Brand","name":"Who Gives A Crap"},"sku":"WGAC-TP-48","offers":{"@type":"Offer","price":"52.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}}</script></head><body><h1>100% Recycled Toilet Paper Jumbo Rolls</h1><div data-one-time-only="false" selling_plans_size="14"><variant-purchase-selector><option value="sub-4w">Deliver every 4 weeks - Save 10%</option><option value="sub-8w">Deliver every 8 weeks - Save 10%</option></variant-purchase-selector></div><script>var prod={"selling_plan_groups":[{"name":"Subscribe & Save","selling_plans":[{"name":"Every 4 Weeks","description":"Save 10% on recurring deliveries"}]}]};</script></body></html>`
	rcRes := Wave3StoreAddonsRunHTML("recharge_bold_subscriptions_html", rcHTML, "https://us.whogivesacrap.org/products/100-recycled-toilet-paper-jumbo-rolls", "")
	if rcRes == nil || rcRes.ExtractorID != "recharge-bold-subscriptions" || !strings.Contains(rcRes.Markdown, "Recharge") || !strings.Contains(rcRes.Markdown, "Every 4 Weeks") || !strings.Contains(rcRes.Markdown, "USD 52.00") {
		t.Fatalf("recharge_bold_subscriptions_html positive failed: %+v", rcRes)
	}
	plainShopifyPDP := `<!doctype html><html><head><title>The Layering Collection | Henry Rose</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"The Layering Collection"}</script></head><body><h1>The Layering Collection</h1><p>Fine fragrance discovery set.</p></body></html>`
	if got := Wave3StoreAddonsRunHTML("recharge_bold_subscriptions_html", plainShopifyPDP, "https://www.henryrose.com/products/the-layering-collection", ""); got != nil {
		t.Fatalf("recharge_bold_subscriptions_html must yield on plain Shopify PDP, got %+v", got)
	}

	// 3. #267 aftership-tracking-page (positive + CF rejection)
	asHTML := `<!doctype html><html><head><title>Track Your Order | Neal's Yard Remedies</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"organization":{"name":"Neal's Yard Remedies"},"tracking":{"tracking_number":"1Z999AA10123456784","courier_name":"UPS","tag":"Delivered","subtag_message":"Delivered to Front Porch","expected_delivery":"2026-11-28","checkpoints":[{"checkpoint_time":"2026-11-28T14:20:00Z","location":"Boston, MA","tag":"Delivered","message":"Delivered at front door"}]}}}}</script></head><body><h1>Track Your Order</h1><div id="__next"></div></body></html>`
	asRes := ApplyAdapterDSLV2HTML("aftership-tracking-page", asHTML, "https://track.example.com/1Z999AA10123456784")
	if asRes == nil || asRes.ExtractorID != "aftership-tracking-page" || !strings.Contains(asRes.Markdown, "1Z999AA10123456784") || !strings.Contains(asRes.Markdown, "Boston, MA") {
		t.Fatalf("aftership_tracking_html positive failed: %+v", asRes)
	}
	cfHTML := `<!doctype html><html><head><title>Just a moment...</title></head><body><div class="cf-turnstile">Enable JavaScript and cookies to continue</div></body></html>`
	if got := ApplyAdapterDSLV2HTML("aftership-tracking-page", cfHTML, "https://www.aftership.com/track"); got != nil {
		t.Fatalf("aftership_tracking_html must reject CF challenge, got %+v", got)
	}

	// 4. #268 branded-tracking-pack (positive Narvar + Route 1KB empty shell rejection)
	narvarHTML := `<!doctype html><html><head><title>ASICS Order Tracking | Narvar</title><script src="https://sutro-cdn.domain-track.prod20.narvar.com/_next/static/app.js"></script><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"retailerName":"ASICS","trackingNumber":"9400111899223344556677","carrier":"USPS","status":"In Transit","tracking":{"checkpoints":[{"time":"2026-11-27","location":"Newark, NJ","message":"Departed USPS Regional Facility"}]}}}}</script></head><body><h1>ASICS Order Tracking</h1></body></html>`
	nvRes := ApplyAdapterDSLV2HTML("branded-tracking-pack", narvarHTML, "https://tracking.narvar.com/asics/tracking")
	if nvRes == nil || nvRes.ExtractorID != "branded-tracking-pack" || !strings.Contains(nvRes.Markdown, "Narvar") || !strings.Contains(nvRes.Markdown, "9400111899223344556677") {
		t.Fatalf("branded_tracking_pack_html Narvar positive failed: %+v", nvRes)
	}
	routeEmptyShell := `<!doctype html><html><head><title>Route Tracking</title><script defer src="https://tracking.route.com/static/js/main.js"></script></head><body><noscript>You need to enable JavaScript to run this app.</noscript><div id="root"></div></body></html>`
	if got := ApplyAdapterDSLV2HTML("branded-tracking-pack", routeEmptyShell, "https://tracking.route.com/"); got != nil {
		t.Fatalf("branded_tracking_pack_html must reject 1KB Route empty CSR shell, got %+v", got)
	}

	// 5. #269 gorgias-reamaze (Gorgias __NEXT_DATA__ + Re:amaze DOM)
	gorgiasHTML := `<!doctype html><html><head><title>Contact Us | BURGA Help Center</title><script src="https://assets.gorgias.help/_next/static/app.js"></script><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"article":{"title":"How to Contact Support","excerpt":"Reach BURGA customer care 24/7.","updatedAt":"2026-11-15T10:00:00Z","body":"<p>Email us anytime at support@example.com or use live chat.</p>"}}}}</script></head><body><h1>How to Contact Support</h1></body></html>`
	gRes := ApplyAdapterDSLV2HTML("gorgias-reamaze", gorgiasHTML, "https://support.burga.com/en-US/articles/contact-us-24868")
	if gRes == nil || gRes.ExtractorID != "gorgias-reamaze" || !strings.Contains(gRes.Markdown, "How to Contact Support") || !strings.Contains(gRes.Markdown, "Gorgias") {
		t.Fatalf("gorgias_reamaze_html Gorgias failed: %+v", gRes)
	}
	reamazeHTML := `<!doctype html><html><head><title>Firmware Update | Storypod</title><link rel="stylesheet" href="https://cdn.reamaze.com/assets/kb.css"></head><body><h1 itemprop="name">Firmware Update Instructions</h1><div itemprop="text"><p>Connect your Storypod to Wi-Fi and press the top button to install updates.</p></div><ul class="topic-index"><li><a href="/kb/all-about-storypod/setup">Initial Setup</a></li></ul></body></html>`
	rmRes := ApplyAdapterDSLV2HTML("gorgias-reamaze", reamazeHTML, "https://storypod.reamaze.com/kb/all-about-storypod/firmware-update")
	if rmRes == nil || rmRes.ExtractorID != "gorgias-reamaze" || !strings.Contains(rmRes.Markdown, "Re:amaze") || !strings.Contains(rmRes.Markdown, "Initial Setup") {
		t.Fatalf("gorgias_reamaze_html Re:amaze failed: %+v", rmRes)
	}

	// 6. #270 klaviyo-attentive-forms (Read-only positive + non-preemption yield on Shopify PDP)
	klaviyoHomeHTML := `<!doctype html><html><head><title>Casely | Bold Phone Cases</title><meta property="og:site_name" content="Casely"><script async src="https://static.klaviyo.com/onsite/js/L74p8W/klaviyo.js?company_id=L74p8W"></script><script src="https://cdn.attn.tv/casely/dtag.js"></script></head><body><h1>Shop Bold Phone Cases</h1><div class="klaviyo-form-XyZ123" data-klaviyo-form-id="XyZ123"><p>Sign up for 15% off your first case order.</p></div></body></html>`
	kRes := Wave3StoreAddonsRunHTML("klaviyo_attentive_forms_html", klaviyoHomeHTML, "https://www.getcasely.com/", "")
	if kRes == nil || kRes.ExtractorID != "klaviyo-attentive-forms" || !strings.Contains(kRes.Markdown, "L74p8W") || !strings.Contains(kRes.Markdown, "casely") || !strings.Contains(kRes.Markdown, "XyZ123") || !strings.Contains(kRes.Markdown, "Read-only") {
		t.Fatalf("klaviyo_attentive_forms_html positive failed: %+v", kRes)
	}
	shopifyWithKlaviyoPDP := `<!doctype html><html><head><title>The Layering Collection | Henry Rose</title><script async src="https://static.klaviyo.com/onsite/js/QwhQKT/klaviyo.js?company_id=QwhQKT"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"The Layering Collection"}</script></head><body><h1>The Layering Collection</h1></body></html>`
	if got := Wave3StoreAddonsRunHTML("klaviyo_attentive_forms_html", shopifyWithKlaviyoPDP, "https://www.henryrose.com/products/the-layering-collection", ""); got != nil {
		t.Fatalf("klaviyo_attentive_forms_html MUST yield on /products/ + Product JSON-LD so shopify_html is never preempted, got %+v", got)
	}
}

func TestWave3StoreAddonsNegativeShellsAndLatencyBudget(t *testing.T) {
	negCases := []struct {
		name    string
		baseURL string
		html    string
	}{
		{"404", "https://example.com/missing", `<!doctype html><html><head><title>404 Not Found</title></head><body><h1>Page Not Found</h1></body></html>`},
		{"error-redirect", "https://example.com/error", `<!doctype html><html><head><title>Error</title></head><body><h1>Application Error</h1></body></html>`},
		{"maintenance", "https://example.com/", `<!doctype html><html><head><title>503 Service Unavailable</title></head><body><h1>Down for Maintenance</h1></body></html>`},
		{"empty-spa", "https://example.com/", `<!doctype html><html><head><title>Loading...</title></head><body><div id="root"></div></body></html>`},
		{"cf-challenge", "https://example.com/", `<!doctype html><html><head><title>Just a moment...</title></head><body><div class="cf-turnstile">Checking your browser before accessing</div></body></html>`},
	}

	activeModes := []string{
		"shopify_hydrogen_html",
		"recharge_bold_subscriptions_html",
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
		"klaviyo_attentive_forms_html",
	}
	start := time.Now()
	for _, m := range activeModes {
		for _, nc := range negCases {
			if res := Wave3StoreAddonsRunHTML(m, nc.html, nc.baseURL, ""); res != nil {
				t.Fatalf("mode %q negative case %q must return nil, got %+v", m, nc.name, res)
			}
		}
	}
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("negative shell sweep exceeded latency budget: %v", elapsed)
	}
}

func TestWave3StoreAddonsPreemptionAnd2MBPerfBudget(t *testing.T) {
	// Finding 9a: klaviyo-attentive-forms yields on @type: ["Thing", "Product"], ProductGroup, schema.org/Product, and commerce markers
	wooArrayProd := `<!doctype html><html><head><title>Trail Boots</title><script async src="https://static.klaviyo.com/onsite/js/AbCdEf/klaviyo.js?company_id=AbCdEf"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":["Thing","Product"],"name":"Trail Boots"}</script></head><body class="woocommerce-page single-product"><h1>Trail Boots</h1></body></html>`
	if got := Wave3StoreAddonsRunHTML("klaviyo_attentive_forms_html", wooArrayProd, "https://woo.example.com/shop/trail-boots/", ""); got != nil {
		t.Fatalf("klaviyo must yield on WooCommerce + @type:[Thing,Product], got %+v", got)
	}
	shopifyOGProd := `<!doctype html><html><head><title>Trail Boots</title><meta property="og:type" content="product"><script>Shopify.shop="shop.myshopify.com";</script><script src="https://cdn.shopify.com/s/files/1/app.js"></script><script async src="https://static.klaviyo.com/onsite/js/AbCdEf/klaviyo.js?company_id=AbCdEf"></script></head><body><h1>Trail Boots</h1></body></html>`
	if got := Wave3StoreAddonsRunHTML("klaviyo_attentive_forms_html", shopifyOGProd, "https://shop.example.com/gear/trail-boots", ""); got != nil {
		t.Fatalf("klaviyo must yield on Shopify.shop / cdn.shopify.com / og:type=product, got %+v", got)
	}

	// Finding 9b: recharge-bold-subscriptions MUST NOT match generic prose when selling_plans_size = 0 and no widget DOM exists
	zeroPlansProse := `<!doctype html><html><head><title>Single Origin Coffee</title><script src="https://static.rechargecdn.com/assets/js/widget.min.js?shop=coffee.myshopify.com"></script><script>var selling_plans_size = 0;</script><script type="application/ld+json">{"@type":"Product","name":"Single Origin Coffee"}</script></head><body><h1>Single Origin Coffee</h1><p>Subscribe and save 10% on our newsletter! Free delivery every Friday.</p></body></html>`
	if got := Wave3StoreAddonsRunHTML("recharge_bold_subscriptions_html", zeroPlansProse, "https://coffee.example.com/products/single-origin", ""); got != nil {
		t.Fatalf("recharge must yield when selling_plans_size=0 and no widget DOM exists, got %+v", got)
	}

	// Finding 8: 2.37 MB HTML latency budget (< 75ms per extractor)
	pad := strings.Repeat("<div><p>Product catalog item description and styling details for storefront layout.</p></div>\n", 26000)
	bigKlaviyo := `<!doctype html><html><head><title>Casely</title><script async src="https://static.klaviyo.com/onsite/js/L74p8W/klaviyo.js?company_id=L74p8W"></script><script src="https://cdn.attn.tv/casely/dtag.js"></script></head><body><div class="klaviyo-form-XyZ123" data-klaviyo-form-id="XyZ123">Sign up for 15% off</div>` + pad + `</body></html>`
	bigRecharge := `<!doctype html><html><head><title>Coffee</title><script src="https://static.rechargecdn.com/assets/js/widget.min.js?shop=coffee.myshopify.com"></script></head><body><h1>Coffee</h1>` + pad + `</body></html>`
	bigBranded := `<!doctype html><html><head><title>Track</title><script src="https://sutro-cdn.domain-track.prod20.narvar.com/_next/static/app.js"></script></head><body><p>` + strings.Repeat("Order status details. ", 15) + `</p>` + pad + `</body></html>`

	for _, tc := range []struct {
		mode string
		html string
	}{
		{"klaviyo_attentive_forms_html", bigKlaviyo},
		{"recharge_bold_subscriptions_html", bigRecharge},
		{"branded_tracking_pack_html", bigBranded},
	} {
		tStart := time.Now()
		_ = Wave3StoreAddonsRunHTML(tc.mode, tc.html, "https://example.com/", "")
		budget := 50 * time.Millisecond * time.Duration(extractRaceSlowdown)
		if d := time.Since(tStart); d > budget {
			t.Fatalf("2.3MB HTML run for %s exceeded %v native Go budget (must be << 75ms in WASM): %v", tc.mode, budget, d)
		}
	}
}

func TestWave3StoreAddonsM7GorgiasSelectedCategory(t *testing.T) {
	burgaHTML := `<!doctype html><html><head><title>Contact Us | BURGA Help Center</title><script src="https://assets.gorgias.help/static/app.js"></script><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"selectedCategory":{"name":"Contact Us","description":"Ways to reach BURGA customer support."},"childrenArticles":[{"title":"How can I contact customer support?","slug":"how-can-i-contact-customer-support-24869","excerpt":"Reach our team 24/7 via chat or email."},{"title":"Order modification window","url":"https://support.burga.com/en-US/articles/order-modification-24870","excerpt":"Changes allowed within 30 minutes."}],"sidebarCategories":[{"name":"Shipping & Delivery","slug":"shipping-delivery-1001"},{"name":"Returns & Warranty","url":"/en-US/articles/returns-warranty-1002"}]}}}</script></head><body><h1>Contact Us</h1></body></html>`
	res := ApplyAdapterDSLV2HTML("gorgias-reamaze", burgaHTML, "https://support.burga.com/en-US/articles/contact-us-24868")
	if res == nil || res.ExtractorID != "gorgias-reamaze" {
		t.Fatalf("gorgias_reamaze_html selectedCategory returned nil: %+v", res)
	}
	for _, want := range []string{
		"Contact Us",
		"Ways to reach BURGA customer support.",
		"How can I contact customer support?",
		"https://support.burga.com/en-US/articles/order-modification-24870",
		"https://support.burga.com/en-US/articles/returns-warranty-1002",
		"Order modification window",
		"Shipping & Delivery",
		"Returns & Warranty",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("gorgias_reamaze_html selectedCategory missing %q in Markdown:\n%s", want, res.Markdown)
		}
	}
	// Gorgias serves an article at "/en-US/<name>-<id>" and a category at "/en-US/articles/<name>-<id>". A slug without
	// the link of the page does not say which, so no link is made from it.
	if strings.Contains(res.Markdown, "how-can-i-contact-customer-support-24869") {
		t.Fatalf("gorgias_reamaze_html made a link from a slug:\n%s", res.Markdown)
	}
	if len(res.Records) != 4 {
		t.Fatalf("expected 4 records (2 childrenArticles + 2 sidebarCategories), got %d: %+v", len(res.Records), res.Records)
	}
}
