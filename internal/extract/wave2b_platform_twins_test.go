package extract

import (
	"strings"
	"testing"
)

func TestWave2bCommerceRoutingCollisionsAndPlatformTwins(t *testing.T) {
	// 1. CRITICAL COLLISION GUARD: big-cartel sorts before shopify, MUST NOT steal custom-domain Shopify `/products.json`!
	for _, shopifyURL := range []string{
		"https://allbirds.myshopify.com/products.json?limit=30&page=1",
		"https://customshop.example.com/products.json",
		"https://customshop.example.com/collections/shoes/products.json",
	} {
		m, ok := ResolveDeclarativeTwin(shopifyURL)
		if !ok || m == nil || m.AdapterID != "shopify" {
			t.Fatalf("expected %q to resolve to shopify (not big-cartel), got ok=%v m=%+v", shopifyURL, ok, m)
		}
	}

	// Big Cartel /products.json on *.bigcartel.com and shop.bigcartel.com MUST resolve to big-cartel, while www/api must NOT.
	for _, bcURL := range []string{
		"https://shop.bigcartel.com/products.json",
		"https://heatherbenjamin.bigcartel.com/products.json",
		"https://shop.bigcartel.com/product/buy-from-artists-tote-bag.js",
		"https://customart.example.com/product/screen-print-poster.js",
	} {
		m, ok := ResolveDeclarativeTwin(bcURL)
		if !ok || m == nil || m.AdapterID != "big-cartel" {
			t.Fatalf("expected %q to resolve to big-cartel, got ok=%v m=%+v", bcURL, ok, m)
		}
	}
	for _, excludedBC := range []string{
		"https://www.bigcartel.com/products.json",
		"https://my.bigcartel.com/products.json",
		"https://api.bigcartel.com/products.json",
		"https://assets.bigcartel.com/products.json",
		"https://help.bigcartel.com/products.json",
		"https://developers.bigcartel.com/products.json",
		"https://blog.bigcartel.com/products.json",
		"https://bigcartel.com/products.json",
		"https://www.bigcartel.com/product/pricing.js",
		"https://assets.bigcartel.com/product/pricing.js",
		"https://help.bigcartel.com/product/pricing.js",
		"https://bigcartel.com/product/pricing.js",
	} {
		if m, ok := ResolveDeclarativeTwin(excludedBC); ok || m != nil {
			t.Fatalf("excluded Big Cartel host %q unexpectedly resolved: %+v", excludedBC, m)
		}
	}

	// 2. Saleor POST GraphQL twin transport fields
	saleorTwin, okSaleor := ResolveDeclarativeTwin("https://storefront1.saleor.cloud/graphql/")
	if !okSaleor || saleorTwin == nil || saleorTwin.AdapterID != "saleor" || saleorTwin.Method != "POST" || saleorTwin.ContentType != "application/json" || saleorTwin.RequestBody == "" {
		t.Fatalf("saleor POST GraphQL twin mismatch: ok=%v twin=%+v", okSaleor, saleorTwin)
	}

	// 3. Companion twin discovery: Medusa page-key gate + x-publishable-api-key + Rule 7 same-origin
	medusaHTML := `<!doctype html><html><head><title>Medusa Hoodie</title></head><body><script>window.__MEDUSA_ENV = {"_medusa_":true,"key":"pk_01JABCDEF1234567890ABCDEF"};</script></body></html>`
	if off := DiscoverPlatformCompanionTwin(medusaHTML, PlatformTwinDiscoveryInput{PageURL: "https://shop.example.com/dk/products/hoodie", AllowPageKeyTwins: BoolPtr(false)}); off.Matched {
		t.Fatalf("medusa companion twin must stay OFF when AllowPageKeyTwins=false: %+v", off)
	}
	onDefault := DiscoverPlatformCompanionTwin(medusaHTML, PlatformTwinDiscoveryInput{PageURL: "https://shop.example.com/dk/products/hoodie"})
	if !onDefault.Matched || onDefault.AdapterID != "medusa" || onDefault.Headers["x-publishable-api-key"] != "pk_01JABCDEF1234567890ABCDEF" {
		t.Fatalf("medusa companion twin failed with default AllowPageKeyTwins: %+v", onDefault)
	}
	onMed := DiscoverPlatformCompanionTwin(medusaHTML, PlatformTwinDiscoveryInput{PageURL: "https://shop.example.com/dk/products/hoodie", AllowPageKeyTwins: BoolPtr(true)})
	if !onMed.Matched || onMed.AdapterID != "medusa" || onMed.Headers["x-publishable-api-key"] != "pk_01JABCDEF1234567890ABCDEF" {
		t.Fatalf("medusa companion twin failed: %+v", onMed)
	}

	// 4. Rule 7: Ecwid third-party storefront must NEVER emit cross-origin app.ecwid.com companion twin
	ecwidThirdPartyHTML := `<!doctype html><html><head><script id="page-key-config" type="application/json">{"provider":"ecwid","appId":"1003","apiKey":"public_secret_token_123","endpoint":"https://app.ecwid.com/api/v3/1003/products?token=public_secret_token_123"}</script></head><body></body></html>`
	if cross := DiscoverPlatformCompanionTwin(ecwidThirdPartyHTML, PlatformTwinDiscoveryInput{PageURL: "https://merchant.example.com/store", AllowPageKeyTwins: BoolPtr(true)}); cross.Matched {
		t.Fatalf("Rule 7 violation: third-party storefront emitted cross-origin ecwid twin: %+v", cross)
	}
	sameEcwid := DiscoverPlatformCompanionTwin(ecwidThirdPartyHTML, PlatformTwinDiscoveryInput{PageURL: "https://app.ecwid.com/store/1003", AllowPageKeyTwins: BoolPtr(true)})
	if !sameEcwid.Matched || sameEcwid.AdapterID != "ecwid" {
		t.Fatalf("expected same-origin app.ecwid.com companion twin to match, got %+v", sameEcwid)
	}

	// 5. Rule 7: Saleor demo.saleor.io referencing storefront1.saleor.cloud must NOT emit cross-origin twin
	saleorCrossHTML := `<!doctype html><html><body><script>window.__ENV__ = {"NEXT_PUBLIC_SALEOR_API_URL":"https://storefront1.saleor.cloud/graphql/"};</script><div class="saleor-storefront"></div></body></html>`
	if crossSaleor := DiscoverPlatformCompanionTwin(saleorCrossHTML, PlatformTwinDiscoveryInput{PageURL: "https://demo.saleor.io/en/default/products/mighty-mug"}); crossSaleor.Matched {
		t.Fatalf("Rule 7 violation: demo.saleor.io emitted cross-origin twin: %+v", crossSaleor)
	}

	// 6. ScrubTwinURLSecrets strips x-publishable-api-key and publishable_api_key query parameters
	scrubbed := ScrubTwinURLSecrets("https://shop.example.com/store/products?limit=25&x-publishable-api-key=pk_secret_1&publishable_api_key=pk_secret_2&TOKEN=tok_3")
	if strings.Contains(scrubbed, "pk_secret_1") || strings.Contains(scrubbed, "pk_secret_2") || strings.Contains(scrubbed, "tok_3") {
		t.Fatalf("ScrubTwinURLSecrets leaked publishable key or token: %q", scrubbed)
	}
	if !strings.Contains(scrubbed, "limit=25") {
		t.Fatalf("ScrubTwinURLSecrets dropped non-secret query param: %q", scrubbed)
	}

	// 7. M7 preemption guard: domain-specific ExistingExtractorIDs must suppress companion discovery (aem, shopify-storefront-graphql),
	//    while generic platform fallbacks (shopify, aem, schema-*) continue allowing companion discovery.
	aemAndStorefrontHTML := `<!doctype html><html><head><link rel="stylesheet" href="/etc.clientlibs/site.css"/><script>const storefrontAccessToken = "c6f547549c3f539b991db94e4c0fb111";</script></head><body><div class="aem-Grid"></div></body></html>`
	for _, domainSpecificID := range []string{
		"gs1-us-datahub",
		"recharge-bold-subscriptions",
		"suspension-cockpit-compat",
		"bicycle-brake-docs",
		"cargo-ebike-oems",
		"arc-xp",
		"smartetailing",
	} {
		if suppressed := DiscoverPlatformCompanionTwin(aemAndStorefrontHTML, PlatformTwinDiscoveryInput{
			PageURL:             "https://www.example.com/products/widget",
			ExistingExtractorID: domainSpecificID,
		}); suppressed.Matched {
			t.Fatalf("expected domain-specific ExistingExtractorID=%q to suppress companion twin, got %+v", domainSpecificID, suppressed)
		}
	}
	if genericShopify := DiscoverPlatformCompanionTwin(aemAndStorefrontHTML, PlatformTwinDiscoveryInput{
		PageURL:             "https://www.example.com/products/widget",
		ExistingExtractorID: "shopify",
	}); !genericShopify.Matched || genericShopify.AdapterID != "shopify-storefront-graphql" {
		t.Fatalf("expected generic ExistingExtractorID=shopify to keep shopify-storefront-graphql companion discovery working, got %+v", genericShopify)
	}
}
