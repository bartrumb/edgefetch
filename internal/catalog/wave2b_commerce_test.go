package catalog

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func TestWave2bCommerceFormattersAndRules(t *testing.T) {
	// 1. #6 ecwid_v3_json: single + list capped <= 25, strict GTIN, currency omitted when absent (Rule 4)
	ecwidSingle := FormatWave2bCommerceMode("ecwid_v3_json", `{"id":101,"sku":"ECW-101","name":"Ceramic Pour Over","price":34.50,"compareToPrice":42.00,"inStock":true,"gtin":"012345678905","description":"<p>Handcrafted brewer</p>"}`, "https://app.ecwid.com/api/v3/1003/products/101")
	if ecwidSingle == nil || ecwidSingle.Title != "Ceramic Pour Over" || len(ecwidSingle.Records) != 1 {
		t.Fatalf("ecwid_v3_json single failed: %+v", ecwidSingle)
	}
	v0 := ecwidSingle.Records[0].Variants[0]
	if v0.Currency != nil {
		t.Fatalf("Rule 4 violation: ecwid currency must be nil when absent, got %v", *v0.Currency)
	}
	if v0.Barcode == nil || *v0.Barcode != "012345678905" {
		t.Fatalf("ecwid GTIN mismatch: %+v", v0.Barcode)
	}

	// List pagination cap <= 25
	var ecItems strings.Builder
	ecItems.WriteString(`{"total":40,"count":30,"offset":0,"limit":30,"items":[`)
	for i := 0; i < 30; i++ {
		if i > 0 {
			ecItems.WriteByte(',')
		}
		ecItems.WriteString(`{"id":`)
		ecItems.WriteString(string(rune('1' + (i % 9))))
		ecItems.WriteString(`,"sku":"SKU-`)
		ecItems.WriteString(string(rune('A' + (i % 26))))
		ecItems.WriteString(`","name":"Item","price":10,"inStock":true}`)
	}
	ecItems.WriteString(`]}`)
	ecList := FormatWave2bCommerceMode("ecwid_v3_json", ecItems.String(), "https://app.ecwid.com/api/v3/1003/products")
	if ecList == nil || len(ecList.Records) != 25 || ecList.Truncated == nil || !*ecList.Truncated || ecList.NextCursor != "25" {
		t.Fatalf("ecwid list pagination failed: recs=%d truncated=%v next=%q", len(ecList.Records), ecList.Truncated, ecList.NextCursor)
	}

	// 2. #7 big_cartel_json: array + single, omits Currency when absent
	bcSingle := FormatWave2bCommerceMode("big_cartel_json", `{"id":12345,"name":"Artists Tote Bag","permalink":"buy-from-artists-tote-bag","url":"https://shop.bigcartel.com/product/buy-from-artists-tote-bag","status":"active","price":25.0,"default_price":25.0,"on_sale":false,"description":"Heavy cotton canvas tote.","options":[{"id":1,"name":"Natural","price":25.0,"sold_out":false}]}`, "https://shop.bigcartel.com/product/buy-from-artists-tote-bag.js")
	if bcSingle == nil || bcSingle.Title != "Artists Tote Bag" || len(bcSingle.Records) != 1 {
		t.Fatalf("big_cartel_json single failed: %+v", bcSingle)
	}
	if bcSingle.Records[0].Variants[0].Currency != nil {
		t.Fatalf("Rule 4 violation: big-cartel currency must be nil when absent, got %v", *bcSingle.Records[0].Variants[0].Currency)
	}
	bcArr := FormatWave2bCommerceMode("big_cartel_json", `[{"id":1,"name":"Tee","permalink":"tee","status":"sold-out","price":20.0,"default_price":20.0}]`, "https://shop.bigcartel.com/products.json")
	if bcArr == nil || len(bcArr.Records) != 1 || bcArr.Records[0].Variants[0].Available == nil || *bcArr.Records[0].Variants[0].Available {
		t.Fatalf("big_cartel_json array sold-out failed: %+v", bcArr)
	}
	if nonBC := FormatWave2bCommerceMode("big_cartel_json", `{"name":"api-gateway","status":"ok","uptime":12345}`, "https://customshop.example.com/product/status.js"); nonBC != nil {
		t.Fatalf("expected non-commerce JSON with name+status to return nil, got %+v", nonBC)
	}

	// 3. #10 spree_solidus_json: JSON:API data + included variants/images
	spreePayload := `{"data":{"id":"1","type":"product","attributes":{"name":"Espresso Barista Kit","description":"<p>Complete espresso kit</p>","slug":"espresso-barista-kit","price":"89.99","currency":"USD","in_stock":true},"relationships":{"variants":{"data":[{"id":"10","type":"variant"}]},"images":{"data":[{"id":"20","type":"image"}]}}},"included":[{"id":"10","type":"variant","attributes":{"sku":"ESP-10","price":"89.99","in_stock":true,"options_text":"Color: Black"}},{"id":"20","type":"image","attributes":{"original_url":"https://demo.spreecommerce.org/img/kit.jpg"}}],"meta":{"total_count":1}}`
	spreeDoc := FormatWave2bCommerceMode("spree_solidus_json", spreePayload, "https://store.example.com/api/v2/storefront/products/espresso-barista-kit")
	if spreeDoc == nil || spreeDoc.Title != "Espresso Barista Kit" || !strings.Contains(spreeDoc.Markdown, "ESP-10") {
		t.Fatalf("spree_solidus_json failed: %+v", spreeDoc)
	}

	// 4. #11 medusa_product: v1 cents vs v2 calculated_amount + NormalizeStrictGTIN
	medV1 := FormatWave2bCommerceMode("medusa_product", `{"products":[{"id":"prod_01","title":"Mattress Topper","handle":"mattress-topper","variants":[{"id":"var_01","title":"Queen","sku":"14002","barcode":"7867694356973","inventory_quantity":12,"prices":[{"currency_code":"eur","amount":6230}]}]}],"count":1,"offset":0,"limit":25}`, "https://www.mattsleeps.com/store/products")
	if medV1 == nil || len(medV1.Records) != 1 || medV1.Records[0].Variants[0].Price == nil || *medV1.Records[0].Variants[0].Price != 62.30 {
		t.Fatalf("medusa v1 cents failed: %+v", medV1)
	}
	if medV1.Records[0].Variants[0].Barcode == nil || *medV1.Records[0].Variants[0].Barcode != "7867694356973" {
		t.Fatalf("medusa barcode failed: %+v", medV1.Records[0].Variants[0].Barcode)
	}
	medV2 := FormatWave2bCommerceMode("medusa_product", `{"product":{"id":"prod_02","title":"Medusa Hoodie","handle":"hoodie","variants":[{"id":"var_02","title":"L","sku":"HD-L","barcode":"not-a-gtin","calculated_price":{"calculated_amount":49.99,"original_amount":59.99,"currency_code":"usd"}}]}}`, "https://next.medusajs.com/store/products/prod_02")
	if medV2 == nil || len(medV2.Records) != 1 || medV2.Records[0].Variants[0].Price == nil || *medV2.Records[0].Variants[0].Price != 49.99 {
		t.Fatalf("medusa v2 major units failed: %+v", medV2)
	}
	if medV2.Records[0].Variants[0].Barcode != nil {
		t.Fatalf("Rule 4 violation: non-GTIN barcode survived: %v", *medV2.Records[0].Variants[0].Barcode)
	}

	// 5. #12 saleor_graphql: EditorJS description + errors rejection
	saleorPayload := `{"data":{"products":{"pageInfo":{"hasNextPage":true,"endCursor":"cur_2"},"edges":[{"node":{"id":"UHJvZHVjdDox","slug":"mighty-mug","name":"Mighty Mug","description":"{\"blocks\":[{\"type\":\"paragraph\",\"data\":{\"text\":\"Spillproof <b>travel</b> mug.\"}}]}","category":{"name":"Homewares"},"thumbnail":{"url":"https://storefront1.saleor.cloud/media/mug.png"},"pricing":{"priceRange":{"start":{"gross":{"amount":11.99,"currency":"USD"}}}},"variants":[{"id":"V1","name":"Blue","sku":"MM-BLUE","quantityAvailable":15,"pricing":{"price":{"gross":{"amount":11.99,"currency":"USD"}}}}]}}]}}}`
	saleorDoc := FormatWave2bCommerceMode("saleor_graphql", saleorPayload, "https://storefront1.saleor.cloud/graphql/")
	if saleorDoc == nil || saleorDoc.NextCursor != "cur_2" || len(saleorDoc.Records) != 1 || saleorDoc.Records[0].DescriptionText == nil || !strings.Contains(*saleorDoc.Records[0].DescriptionText, "Spillproof travel mug.") {
		t.Fatalf("saleor_graphql list failed: %+v", saleorDoc)
	}
	saleorSingle := FormatWave2bCommerceMode("saleor_graphql", `{"data":{"product":{"id":"UHJvZHVjdDox","slug":"mighty-mug","name":"Mighty Mug","description":"{\"blocks\":[{\"type\":\"paragraph\",\"data\":{\"text\":\"Spillproof <b>travel</b> mug.\"}}]}","pricing":{"priceRange":{"start":{"gross":{"amount":11.99,"currency":"USD"}}}}}}}`, "https://storefront1.saleor.cloud/graphql/")
	if saleorSingle == nil || !strings.Contains(saleorSingle.Markdown, "Spillproof travel mug.") {
		t.Fatalf("saleor_graphql single failed: %+v", saleorSingle)
	}
	if badSaleor := FormatWave2bCommerceMode("saleor_graphql", `{"errors":[{"message":"Channel required"}]}`, "https://storefront1.saleor.cloud/graphql/"); badSaleor != nil {
		t.Fatalf("expected errors-only Saleor GraphQL response to return nil, got %+v", badSaleor)
	}

	// 6. #13 prestashop_quickview
	psDoc := FormatWave2bCommerceMode("prestashop_quickview", `{"product":{"id":3364,"name":"Master-Touch GBS","reference":"WEB-01059","price_amount":339.15,"regular_price_amount":399.0,"quantity":8,"availability":"available","features":[{"name":"Surface","value":"57 cm"}]}}`, "https://www.esprit-barbecue.fr/barbecues/3364-master-touch.html?action=quickview")
	if psDoc == nil || !strings.Contains(psDoc.Markdown, "WEB-01059") || !strings.Contains(psDoc.Markdown, "57 cm") {
		t.Fatalf("prestashop_quickview failed: %+v", psDoc)
	}
}

func TestWave2bCommerceHTMLAndGuards(t *testing.T) {
	// #8 wix-stores: wix-warmup-data discountedPrice + price
	wixHTML := `<!doctype html><html><head><title>Linen Napkin</title>
		<script id="wix-warmup-data" type="application/json">{"appsWarmupData":{"1380b703-ce81-ff05-f115-39571d94dfcd":{"productPage_USD_napkin":{"catalog":{"product":{"id":"w1","name":"Bon Appetit Linen Napkin","sku":"NAP-01","price":24,"discountedPrice":12,"currency":"USD","isInStock":false,"description":"<p>French linen</p>","media":[{"fullUrl":"https://static.wixstatic.com/media/napkin.jpg"}]}}}}}}</script>
	</head><body><div id="SITE_CONTAINER"></div></body></html>`
	wixRes, okWix := extract.ApplyDeclarativeHTMLExtractor(wixHTML, "https://www.vivietmargot.com/product-page/bon-appetit-linen-napkin-lin-bleu", "", nil)
	if !okWix || wixRes == nil || wixRes.ExtractorID != "wix-stores" || !strings.Contains(wixRes.Markdown, "12.00") || !strings.Contains(wixRes.Markdown, "24.00") {
		t.Fatalf("wix-stores HTML failed: ok=%v res=%+v", okWix, wixRes)
	}

	// #9 square-online: __BOOTSTRAP_STATE__ + empty SPA shell rejection
	sqHTML := `<!doctype html><html><head><title>Ice Cream Gelato</title><meta property="og:title" content="Ice Cream Gelato"><meta property="og:site_name" content="Pesso's Ices"></head><body><!--square-online-featureflags--><div id="app"></div><script>window.__BOOTSTRAP_STATE__ = {"storeInfo":{"merchant_id":"M123","currency":"USD","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Gelato","site_link":"https://www.pessosices.com/shop/gelato/2"}}}};</script></body></html>`
	sqRes, okSq := extract.ApplyDeclarativeHTMLExtractor(sqHTML, "https://www.pessosices.com/product/ice-cream-gelato/92", "", nil)
	if !okSq || sqRes == nil || sqRes.ExtractorID != "square-online" || !strings.Contains(sqRes.Markdown, "Pesso's Ices") {
		t.Fatalf("square-online HTML failed: ok=%v res=%+v", okSq, sqRes)
	}

	// Empty SPA shell MUST NOT match any Wave 2B extractor
	emptyShell := `<!doctype html><html><head><title>Loading</title></head><body><div id="root"></div><noscript>Please enable JavaScript to continue.</noscript><script src="/app.js"></script></body></html>`
	for _, id := range []string{"ecwid", "big-cartel", "wix-stores", "square-online", "spree-solidus", "medusa", "saleor", "prestashop", "legacy-cart", "headless-commerce"} {
		if r := ExtractWave2bCommerceHTML("https://example.com/product", emptyShell, "", id); r != nil {
			t.Fatalf("adapter %q matched empty SPA shell: %+v", id, r)
		}
		if r := extract.ApplyAdapterDSLV2HTML(id, emptyShell, "https://example.com/product"); r != nil {
			t.Fatalf("adapter %q dslV2 route matched empty SPA shell: %+v", id, r)
		}
	}

	// #14 legacy-cart: nopCommerce microdata + Kendo template noise filter
	nopHTML := `<!doctype html><html><head><title>Oakley Polo</title></head><body class="nopCommerce"><div itemscope itemtype="http://schema.org/Product"><meta itemprop="name" content="Oakley Standard Polo Shirt"><meta itemprop="brand" content="Oakley"><div itemprop="offers" itemscope itemtype="http://schema.org/Offer"><meta itemprop="priceCurrency" content="GBP"><span itemprop="price" content="27.99">27.99</span></div><div class="sku"># var sku = ""; if (data.CustomProperties.Sku != null) { sku = data.CustomProperties.Sku; } #</div></div></body></html>`
	nopRes, okNop := extract.ApplyDeclarativeHTMLExtractor(nopHTML, "https://www.eurekagolf.co.uk/oakley-standard-polo-shirt-pacific-blue", "", nil)
	if !okNop || nopRes == nil || nopRes.ExtractorID != "legacy-cart" || strings.Contains(nopRes.Markdown, "# var sku") {
		t.Fatalf("legacy-cart nopCommerce failed or leaked Kendo template: ok=%v res=%+v", okNop, nopRes)
	}

	// #15 headless-commerce: JSON-LD with additionalProperty specs
	headlessHTML := `<!doctype html><html><head><title>Keystone Detergent</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Keystone Liquid Laundry Detergent","sku":"0078423","brand":{"@type":"Brand","name":"Keystone"},"additionalProperty":[{"@type":"PropertyValue","name":"Container Size","value":"5 Gallon"}],"offers":{"@type":"Offer","price":"89.50","priceCurrency":"USD"}}</script></head><body data-test-selector="page_ProductDetailsPage"><h1>Keystone Liquid Laundry Detergent</h1></body></html>`
	hlRes, okHL := extract.ApplyDeclarativeHTMLExtractor(headlessHTML, "https://www.guestsupply.com/product/0078423-Keystone-Liquid-Laundry-Built-Detergent-5-Gallon-1602538", "", nil)
	if !okHL || hlRes == nil || hlRes.ExtractorID != "headless-commerce" || !strings.Contains(hlRes.Markdown, "5 Gallon") {
		t.Fatalf("headless-commerce HTML failed: ok=%v res=%+v", okHL, hlRes)
	}

	// Non-commerce Big Cartel marketing URL (www.bigcartel.com) must return nil
	bcMarketing := `<!doctype html><html><head><meta name="generator" content="Big Cartel"><script type="application/ld+json">{"@type":"Product","name":"Pricing Plan"}</script></head><body><h1>Pricing</h1></body></html>`
	if r := extract.ApplyAdapterDSLV2HTML("big-cartel", bcMarketing, "https://www.bigcartel.com/product/pricing"); r != nil {
		t.Fatalf("expected www.bigcartel.com to be excluded, got %+v", r)
	}

	// #11 medusa RSC mixed amount (minor) + calculated_amount (major) must emit USD 62.30, NOT 6230.00
	medMixedRSC := `<!doctype html><html><head><title>Medusa Mug</title></head><body><h1 data-testid="product-title">Medusa Mug</h1><script>self.__next_f.push([1,"{\"id\":\"prod_01ABC\",\"variant_id\":\"variant_01ABC\",\"handle\":\"mug\",\"amount\":6230,\"calculated_amount\":62.3,\"currency_code\":\"usd\"}"])</script></body></html>`
	medMixedRes, okMedMixed := extract.ApplyDeclarativeHTMLExtractor(medMixedRSC, "https://shop-med.example.com/us/products/mug", "", nil)
	if !okMedMixed || medMixedRes == nil || medMixedRes.ExtractorID != "medusa" || !strings.Contains(medMixedRes.Markdown, "USD 62.30") || strings.Contains(medMixedRes.Markdown, "6230.00") {
		t.Fatalf("medusa mixed RSC amount/calculated_amount failed: ok=%v res=%+v", okMedMixed, medMixedRes)
	}

	// #8 wix-stores: >165 KB inline <style> before #wix-warmup-data AND discountedPrice=0 must preserve price 49.99
	bigStyle := "<style>" + strings.Repeat("a{color:#000}", 13_000) + "</style>"
	wixLargeHTML := `<!doctype html><html><head><title>Canvas Pack</title>` + bigStyle +
		`<script id="wix-warmup-data" type="application/json">{"appsWarmupData":{"1380b703-ce81-ff05-f115-39571d94dfcd":{"productPage_USD_pack":{"catalog":{"product":{"id":"w2","name":"Waxed Canvas Pack","sku":"PACK-02","price":49.99,"discountedPrice":0,"currency":"USD","isInStock":true,"description":"<p>Durable pack</p>"}}}}}}</script>` +
		`</head><body><div id="SITE_CONTAINER"></div></body></html>`
	if len(wixLargeHTML) <= 165_000 {
		t.Fatalf("expected wixLargeHTML > 165KB, got %d", len(wixLargeHTML))
	}
	wixLargeRes, okWixLarge := extract.ApplyDeclarativeHTMLExtractor(wixLargeHTML, "https://www.examplewix.com/product-page/waxed-canvas-pack", "", nil)
	if !okWixLarge || wixLargeRes == nil || wixLargeRes.ExtractorID != "wix-stores" || !strings.Contains(wixLargeRes.Markdown, "USD 49.99") || strings.Contains(wixLargeRes.Markdown, "0.00") {
		t.Fatalf("wix-stores >165KB style or discountedPrice=0 regression failed: ok=%v res=%+v", okWixLarge, wixLargeRes)
	}
}

func TestWave2bPrestaShopPrefilterAndLateHeadlessMarkers(t *testing.T) {
	// 1. PrestaShop ASCII-fold prefilter: non-PrestaShop returns nil; case-insensitive DATA-PRODUCT + id_product matches.
	nonPS := `<!doctype html><html><head><title>Generic Store</title></head><body><div data-custom="id_product">Widget</div></body></html>`
	if got := extract.ApplyAdapterDSLV2HTML("prestashop", nonPS, "https://shop.example.com/item"); got != nil {
		t.Fatalf("expected non-PrestaShop HTML without data-product to return nil, got %+v", got)
	}
	upperPS := `<!doctype html><html><head><title>Grill</title></head><body><div id="product-details" DATA-PRODUCT='{"id_product":42,"name":"Weber Master-Touch","reference":"W5770","price_amount":299.9,"currency":{"iso_code":"EUR"}}'></div></body></html>`
	psRes := extract.ApplyAdapterDSLV2HTML("prestashop", upperPS, "https://shop.example.com/barbecues/42-weber.html")
	if psRes == nil || psRes.ExtractorID != "prestashop" || !strings.Contains(psRes.Title, "Weber Master-Touch") {
		t.Fatalf("expected uppercase DATA-PRODUCT PrestaShop HTML to extract, got %+v", psRes)
	}

	// 2. Headless commerce late marker (>150KB, <512KB) + negative cases
	pad := "<style>" + strings.Repeat(".cls{margin:0}", 14_000) + "</style>" // ~210KB
	lateHC := `<!doctype html><html><head><title>Beoplay H100</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Beoplay H100","sku":"H100-BLK","offers":{"@type":"Offer","price":"1549.00","priceCurrency":"USD"}}</script>` + pad + `</head><body><script>window.__STATE__="productDetailPageSaga";</script><h1>Beoplay H100</h1></body></html>`
	hcRes := ExtractWave2bCommerceHTML("https://www.bang-olufsen.com/en/us/headphones/beoplay-h100", lateHC, "", "headless-commerce")
	if hcRes == nil || hcRes.ExtractorID != "headless-commerce" || !strings.Contains(hcRes.Markdown, "1549.00") {
		t.Fatalf("expected headless-commerce >150KB marker to extract, got %+v", hcRes)
	}
	for _, neg := range []struct{ url, html string }{
		{"https://www.bang-olufsen.com/en/us/headphones/missing", `<html><head><title>404 Not Found</title></head><body><script>window.__STATE__="productDetailPageSaga";</script><h1>404 Not Found</h1></body></html>`},
		{"https://www.bang-olufsen.com/error", `<html><head><title>Error</title></head><body><script>window.__STATE__="productDetailPageSaga";</script><h1>Error</h1></body></html>`},
		{"https://www.bang-olufsen.com/maintenance", `<html><head><title>Scheduled Maintenance</title></head><body><script>window.__STATE__="productDetailPageSaga";</script><h1>We will be back shortly</h1></body></html>`},
		{"https://www.bang-olufsen.com/en/us/headphones/empty", `<!doctype html><html><head><title>Loading</title></head><body><div id="__next"></div><script>window.__STATE__="productDetailPageSaga";</script></body></html>`},
	} {
		if got := ExtractWave2bCommerceHTML(neg.url, neg.html, "", "headless-commerce"); got != nil {
			t.Fatalf("expected negative shell %s to return nil, got %+v", neg.url, got)
		}
	}
}
