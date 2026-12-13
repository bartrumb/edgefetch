package catalog

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func TestWave2aCommerceFormatters(t *testing.T) {
	// 1. VTEX
	vtexDoc := FormatWave2aCommerceMode("vtex_product", `[{"productId":"1001","productName":"Alpine Carbon Gravel","brand":"AlpineWorks","items":[{"itemId":"VTEX-1","nameComplete":"Alpine Carbon M","sellers":[{"commertialOffer":{"Price":2899.0,"AvailableQuantity":5}}]}]}]`, "https://store.example.com/alpine/p")
	if vtexDoc == nil || vtexDoc.Title != "Alpine Carbon Gravel" || len(vtexDoc.Records) != 1 || !strings.Contains(vtexDoc.Markdown, "VTEX-1") {
		t.Fatalf("vtex_product failed: %+v", vtexDoc)
	}

	// 2. SAP Commerce OCC
	sapDoc := FormatWave2aCommerceMode("sap_occ_product", `{"code":"SAP-2002","name":"Torque Wrench Pro","manufacturer":"PrecisionMech","price":{"value":349.5,"currencyIso":"USD"},"stock":{"stockLevelStatus":"inStock"}}`, "https://store.example.com/occ/v2/electronics/products/SAP-2002")
	if sapDoc == nil || !strings.Contains(sapDoc.Markdown, "SAP-2002") || len(sapDoc.Records) != 1 {
		t.Fatalf("sap_occ_product failed: %+v", sapDoc)
	}

	// 3. Oracle Commerce
	oraDoc := FormatWave2aCommerceMode("oracle_commerce_product", `{"id":"OCC-3003","displayName":"Rack Cabinet 42U","brand":"RackVault","listPrice":1240.0}`, "https://store.example.com/ccstore/v1/products/OCC-3003")
	if oraDoc == nil || !strings.Contains(oraDoc.Markdown, "RackVault") || len(oraDoc.Records) != 1 {
		t.Fatalf("oracle_commerce_product failed: %+v", oraDoc)
	}

	// 4. HCL WebSphere Commerce
	hclDoc := FormatWave2aCommerceMode("hcl_wcs_product", `{"catalogEntryView":[{"partNumber":"WCS-4004","name":"Hydraulic Floor Jack","manufacturer":"ShopLift","price":[{"usage":"Offer","value":"219.99","currency":"USD"}]}]}`, "https://store.example.com/wcs/resources/store/10151/productview/byPartNumber/WCS-4004")
	if hclDoc == nil || !strings.Contains(hclDoc.Markdown, "WCS-4004") || len(hclDoc.Records) != 1 {
		t.Fatalf("hcl_wcs_product failed: %+v", hclDoc)
	}

	// 5. Lightspeed eCom
	lsDoc := FormatWave2aCommerceMode("lightspeed_ecom_json", `{"product":{"id":5005,"code":"LS-5005","title":"Merino Jersey","brand":{"title":"NorthTrail"},"price":{"price":165.0}}}`, "https://store.example.com/jersey.html?format=json")
	if lsDoc == nil || !strings.Contains(lsDoc.Markdown, "NorthTrail") || len(lsDoc.Records) != 1 {
		t.Fatalf("lightspeed_ecom_json failed: %+v", lsDoc)
	}
}

func TestSmartEtailingHTMLAndNegativeGuard(t *testing.T) {
	seHTML := `<!doctype html><html><head><title>Trek Domane SL 6</title>
		<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trek Domane SL 6","sku":"SE-419112","brand":{"@type":"Brand","name":"Trek"},"offers":{"@type":"Offer","price":"4699.99","priceCurrency":"USD"}}</script>
	</head><body><section class="seProductDetail"><div class="seDealerInfo">Metro Bike Works</div><table class="seSpecTable"><tr><th>Drivetrain</th><td>Shimano 105 Di2</td></tr></table></section></body></html>`

	res, ok := extract.ApplyDeclarativeHTMLExtractor(seHTML, "https://ibd.example.com/product/trek-domane-1.htm", "", nil)
	if !ok || res == nil || res.ExtractorID != "smartetailing" {
		t.Fatalf("expected smartetailing_html match, got ok=%v res=%+v", ok, res)
	}
	if !strings.Contains(res.Markdown, "Metro Bike Works") || !strings.Contains(res.Markdown, "Shimano 105 Di2") {
		t.Fatalf("smartetailing markdown missing dealer/specs: %s", res.Markdown)
	}

	// Non-SmartEtailing page must be refused by the smartetailing route.
	if neg := extract.ApplyAdapterDSLV2HTML("smartetailing", "<html><body><h1>Hello</h1><p>Not a bike shop.</p></body></html>", "https://generic-blog.example.com/post"); neg != nil {
		t.Fatalf("expected non-SmartEtailing HTML to return nil, got %+v", neg)
	}
}

func TestWave2aCommerceHTMLFalsePositiveGuards(t *testing.T) {
	// 1. hcl_wcs_html: Win32 WC_NO_BEST_FIT_CHARS & WooCommerce WC_Cart must NOT match or wipe prose
	win32HTML := `<!doctype html><html><body><main><h1>Win32 WideCharToMultiByte Flags</h1><p>Use <code>WC_NO_BEST_FIT_CHARS</code> when converting legacy code pages.</p></main></body></html>`
	win32Doc := extract.ExtractHTMLDocumentFull(win32HTML, extract.FullExtractOptions{BaseURL: "https://devdocs.example.com/win32/wc", OnlyMainContent: true})
	if win32Doc.ExtractorID == "hcl-websphere-commerce" || !strings.Contains(win32Doc.Markdown, "WC_NO_BEST_FIT_CHARS") {
		t.Fatalf("hcl_wcs_html falsely matched Win32 WC_NO_BEST_FIT_CHARS: %+v", win32Doc)
	}
	if direct := extract.ApplyAdapterDSLV2HTML("hcl-websphere-commerce", win32HTML, "https://devdocs.example.com/win32/wc"); direct != nil {
		t.Fatalf("expected the hcl-websphere-commerce route to give nil for WC_NO_BEST_FIT_CHARS, got %+v", direct)
	}

	wooTextHTML := `<!doctype html><html><body><main><h1>WooCommerce Hooks</h1><p>Customize <code>WC_Cart</code> and <code>wc_add_to_cart_params</code> filters cleanly.</p></main></body></html>`
	if direct := extract.ApplyAdapterDSLV2HTML("hcl-websphere-commerce", wooTextHTML, "https://wpblog.example.com/wc-hooks"); direct != nil {
		t.Fatalf("expected the hcl-websphere-commerce route to give nil for WC_Cart/wc_add_to_cart_params, got %+v", direct)
	}

	// Even if /wcsstore/ appears in a non-commerce technical article without Product JSON-LD/DOM, do NOT wipe prose or fabricate CatalogRecord
	wcsBlogHTML := `<!doctype html><html><body><main><h1>Migrating Legacy Assets</h1><p>Old paths like /wcsstore/Aurora/css/style.css were replaced with CDN bundles.</p></main></body></html>`
	wcsBlogDoc := extract.ExtractHTMLDocumentFull(wcsBlogHTML, extract.FullExtractOptions{BaseURL: "https://engblog.example.com/wcs-migration", OnlyMainContent: true})
	if wcsBlogDoc.ExtractorID == "hcl-websphere-commerce" || !strings.Contains(wcsBlogDoc.Markdown, "replaced with CDN bundles") {
		t.Fatalf("hcl_wcs_html wiped non-commerce blog prose: %+v", wcsBlogDoc)
	}

	// Positive HCL WCS HTML with /wcsstore/ + Product JSON-LD should still extract cleanly
	hclProdHTML := `<!doctype html><html><head><link rel="stylesheet" href="/wcsstore/Aurora/css/store.css"><script type="application/ld+json">{"@type":"Product","name":"WCS Hydraulic Jack","sku":"WCS-4004","offers":{"@type":"Offer","price":"219.99","priceCurrency":"USD"}}</script></head><body><h1>WCS Hydraulic Jack</h1></body></html>`
	hclPos := extract.ApplyAdapterDSLV2HTML("hcl-websphere-commerce", hclProdHTML, "https://shop.example.com/wcs-jack")
	if hclPos == nil || hclPos.ExtractorID != "hcl-websphere-commerce" || len(hclPos.Records) != 1 {
		t.Fatalf("expected positive hcl_wcs_html extraction, got %+v", hclPos)
	}

	// 2. smartetailing_html: blog linking https://www.smartetailing.com must NOT match or wipe prose
	seBlogHTML := `<!doctype html><html><body><main><h1>Bike Shop Platforms</h1><p>Comparison of Shopify and <a href="https://www.smartetailing.com">SmartEtailing</a> for IBDs.</p><div class="post-body"><p>Detailed 200-word analysis of POS sync and catalog feeds.</p></div></main></body></html>`
	seBlogDoc := extract.ExtractHTMLDocumentFull(seBlogHTML, extract.FullExtractOptions{BaseURL: "https://bikeblog.example.com/platforms", OnlyMainContent: true})
	if seBlogDoc.ExtractorID == "smartetailing" || !strings.Contains(seBlogDoc.Markdown, "Detailed 200-word analysis") {
		t.Fatalf("smartetailing_html falsely matched blog linking smartetailing.com: %+v", seBlogDoc)
	}

	// 3. sap_occ_html: article mentioning Spartacus must NOT match or wipe prose
	spartacusHTML := `<!doctype html><html><body><main><h1>Ancient Roman History</h1><p>The revolt led by Spartacus in 73 BC challenged the Roman Republic across southern Italy.</p></main></body></html>`
	spartacusDoc := extract.ExtractHTMLDocumentFull(spartacusHTML, extract.FullExtractOptions{BaseURL: "https://history.example.com/spartacus", OnlyMainContent: true})
	if spartacusDoc.ExtractorID == "sap-commerce-occ" || !strings.Contains(spartacusDoc.Markdown, "Roman Republic") {
		t.Fatalf("sap_occ_html falsely matched history article mentioning Spartacus: %+v", spartacusDoc)
	}

	// 4. vtex_html: generic __RUNTIME__ without VTEX markers or Product JSON-LD must NOT match
	runtimeHTML := `<!doctype html><html><body><script>window.__RUNTIME__ = {"env":"prod"};</script><main><h1>SPA Architecture</h1><p>Full explanation of client-side runtime hydration.</p></main></body></html>`
	runtimeDoc := extract.ExtractHTMLDocumentFull(runtimeHTML, extract.FullExtractOptions{BaseURL: "https://devblog.example.com/spa", OnlyMainContent: true})
	if runtimeDoc.ExtractorID == "vtex" || !strings.Contains(runtimeDoc.Markdown, "client-side runtime hydration") {
		t.Fatalf("vtex_html falsely matched generic __RUNTIME__ page: %+v", runtimeDoc)
	}

	// 5. smartetailing_html: /about page with header .seDealerInfo and <article> prose must NOT wipe prose
	seAboutHTML := `<!doctype html><html><body><header><div class="seDealerInfo">Metro Bike Works — 456 Oak Ave</div></header><main><article><h1>About Our Bike Shop</h1><p>We have been serving Front Range cyclists since 1998 with full suspension service.</p></article></main></body></html>`
	if direct := extract.ApplyAdapterDSLV2HTML("smartetailing", seAboutHTML, "https://ibd-shop.example.com/about"); direct != nil {
		t.Fatalf("expected the smartetailing route to give nil on /about page with header .seDealerInfo, got %+v", direct)
	}
	seAboutDoc := extract.ExtractHTMLDocumentFull(seAboutHTML, extract.FullExtractOptions{BaseURL: "https://ibd-shop.example.com/about", OnlyMainContent: true})
	if seAboutDoc.ExtractorID == "smartetailing" || !strings.Contains(seAboutDoc.Markdown, "Front Range cyclists since 1998") {
		t.Fatalf("smartetailing_html wiped /about prose when .seDealerInfo was in header: %+v", seAboutDoc)
	}

	// 6. Cross-adapter preemption: widget/fallback modes (bazaarvoice, aem) must NOT preempt shopify/woocommerce/vtex
	shopifyBVHTML := `<!doctype html><html><head><title>Gravel Tire</title><script>window.Shopify = {shop: "gear.myshopify.com"};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script></head><body><main><h1>Gravel Tire 42mm</h1><p>$55.00</p></main></body></html>`
	shopifyBVDoc := extract.ExtractHTMLDocumentFull(shopifyBVHTML, extract.FullExtractOptions{BaseURL: "https://gear.example.com/products/gravel-tire", OnlyMainContent: true})
	if shopifyBVDoc.ExtractorID != "shopify" || len(shopifyBVDoc.Records) < 1 {
		t.Fatalf("expected shopify + bazaarvoice to extract shopify with >=1 record, got extractorId=%q records=%d", shopifyBVDoc.ExtractorID, len(shopifyBVDoc.Records))
	}

	shopifyAEMHTML := `<!doctype html><html><head><title>Gravel Tire</title><link rel="stylesheet" href="/etc.clientlibs/site.css"/><script>window.Shopify = {shop: "gear.myshopify.com"};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script></head><body><main><h1>Gravel Tire 42mm</h1><p>$55.00</p></main></body></html>`
	shopifyAEMDoc := extract.ExtractHTMLDocumentFull(shopifyAEMHTML, extract.FullExtractOptions{BaseURL: "https://gear.example.com/products/gravel-tire", OnlyMainContent: true})
	if shopifyAEMDoc.ExtractorID != "shopify" || len(shopifyAEMDoc.Records) < 1 {
		t.Fatalf("expected shopify + aem to extract shopify with >=1 record, got extractorId=%q records=%d", shopifyAEMDoc.ExtractorID, len(shopifyAEMDoc.Records))
	}

	wooBVHTML := `<!doctype html><html><head><title>Trail Helmet</title><link rel="stylesheet" href="/wp-content/plugins/woocommerce/assets/css/woocommerce.css"/><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail Helmet","sku":"TH-1","offers":{"@type":"Offer","price":"129.00","priceCurrency":"USD"}}</script><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script></head><body class="single-product woocommerce-page"><main><h1 class="product_title">Trail Helmet</h1></main></body></html>`
	wooBVDoc := extract.ExtractHTMLDocumentFull(wooBVHTML, extract.FullExtractOptions{BaseURL: "https://wooshop.example.com/product/trail-helmet/", OnlyMainContent: true})
	if wooBVDoc.ExtractorID != "woocommerce" || len(wooBVDoc.Records) < 1 {
		t.Fatalf("expected woocommerce + bazaarvoice to extract woocommerce with >=1 record, got extractorId=%q records=%d", wooBVDoc.ExtractorID, len(wooBVDoc.Records))
	}

	vtexBVHTML := `<!doctype html><html><head><title>Alpine Bike</title><script>window.__RUNTIME__ = {"vtex":true};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Alpine Bike","sku":"VT-9","offers":{"@type":"Offer","price":"1999.00","priceCurrency":"USD"}}</script><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script></head><body><main><h1>Alpine Bike</h1></main></body></html>`
	vtexBVDoc := extract.ExtractHTMLDocumentFull(vtexBVHTML, extract.FullExtractOptions{BaseURL: "https://vtexshop.example.com/bike/p", OnlyMainContent: true})
	if vtexBVDoc.ExtractorID != "vtex" || len(vtexBVDoc.Records) < 1 {
		t.Fatalf("expected vtex + bazaarvoice to extract vtex with >=1 record, got extractorId=%q records=%d", vtexBVDoc.ExtractorID, len(vtexBVDoc.Records))
	}

	// 7. Empty-body SPA shells (<div id="root"></div> + <title>) + Shopify/VTEX + Product JSON-LD + bvapi.js must not be preempted by bazaarvoice_html
	emptyShopifyBVHTML := `<!doctype html><html><head><title>Gravel Tire 42mm</title><script>window.Shopify = {shop: "gear.myshopify.com"};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script></head><body><div id="root"></div></body></html>`
	emptyShopifyBVDoc := extract.ExtractHTMLDocumentFull(emptyShopifyBVHTML, extract.FullExtractOptions{BaseURL: "https://gear.example.com/products/gravel-tire", OnlyMainContent: true})
	if emptyShopifyBVDoc.ExtractorID != "shopify" || len(emptyShopifyBVDoc.Records) < 1 {
		t.Fatalf("expected empty-body shopify + bazaarvoice to extract shopify with >=1 record, got extractorId=%q records=%d", emptyShopifyBVDoc.ExtractorID, len(emptyShopifyBVDoc.Records))
	}

	emptyVtexBVHTML := `<!doctype html><html><head><title>Alpine Bike</title><script>window.__RUNTIME__ = {"vtex":true};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Alpine Bike","sku":"VT-9","offers":{"@type":"Offer","price":"1999.00","priceCurrency":"USD"}}</script><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script></head><body><div id="root"></div></body></html>`
	emptyVtexBVDoc := extract.ExtractHTMLDocumentFull(emptyVtexBVHTML, extract.FullExtractOptions{BaseURL: "https://vtexshop.example.com/bike/p", OnlyMainContent: true})
	if emptyVtexBVDoc.ExtractorID != "vtex" || len(emptyVtexBVDoc.Records) < 1 {
		t.Fatalf("expected empty-body vtex + bazaarvoice to extract vtex with >=1 record, got extractorId=%q records=%d", emptyVtexBVDoc.ExtractorID, len(emptyVtexBVDoc.Records))
	}
}

func TestWave2aCommerceRules1_4_5_6(t *testing.T) {
	// 1. Oracle Commerce: 1-element []any attributes + records[0].attributes + listPrices fallback + childSKUs
	oracleNested := `{
		"records": [{
			"attributes": {
				"product.repositoryId": ["94693"],
				"product.displayName": ["Holiday Plaid Cotton Oxford Shirt Dress"],
				"product.brand": ["Vermont Country Store"],
				"listPrices": {"defaultPriceGroup": 89.95}
			}
		}]
	}`
	oracleDoc := FormatOracleCommerceProductJSON(oracleNested, "https://www.vermontcountrystore.com/ccstore/v1/products/94693")
	if oracleDoc == nil || oracleDoc.Title != "Holiday Plaid Cotton Oxford Shirt Dress" || !strings.Contains(oracleDoc.Markdown, "89.95") {
		t.Fatalf("Oracle nested 1-element []any attributes failed: doc=%+v", oracleDoc)
	}

	// Oracle empty/malformed payload must NOT emit fabricated "Oracle Commerce Search Results"
	if emptyDoc := FormatOracleCommerceProductJSON(`{"results":[]}`, "https://www.vermontcountrystore.com/ccstore/v1/products/94693"); emptyDoc != nil && emptyDoc.Title == "Oracle Commerce Search Results" {
		t.Fatalf("Oracle empty results should not fabricate title, got doc=%+v", emptyDoc)
	}

	// 2. SmartEtailing modern Workstand/sefiles CDN + capitalized "Brand" JSON-LD
	seHTML := `<!doctype html><html><head>
		<link rel="stylesheet" href="https://sefiles.net/merchant/822/css/site.css">
		<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Precaliber 16","Brand":{"@type":"Brand","name":"Trek"},"sku":"556127-1","gtin12":"601479130405","offers":{"@type":"Offer","price":"319.99","priceCurrency":"USD","availability":"https://schema.org/InStock"}}</script>
	</head><body><h1>Precaliber 16</h1></body></html>`
	seDoc := extract.ApplyAdapterDSLV2HTML("smartetailing", seHTML, "https://www.trekchicago.com/product/trek-precaliber-16-556127-1.htm")
	if seDoc == nil || seDoc.Title != "Precaliber 16" || !strings.Contains(seDoc.Markdown, "Trek") || !strings.Contains(seDoc.Markdown, "601479130405") {
		t.Fatalf("SmartEtailing modern CDN extraction failed: doc=%+v", seDoc)
	}

	// 3. VTEX: no hardcoded "USD" currency, seller selection prefers AvailableQuantity > 0 & Price > 0, no fabricated "VTEX Product ..." title
	vtexPayload := `[{
		"productId": "488",
		"productName": "Smartphone Edge 70 Pro",
		"brand": "Motorola",
		"items": [{
			"itemId": "1985",
			"ean": "7892597452545",
			"sellers": [
				{"commertialOffer": {"Price": 0, "AvailableQuantity": 0}},
				{"commertialOffer": {"Price": 3599, "AvailableQuantity": 12}}
			]
		}]
	}]`
	vtexDoc := FormatVTEXProductJSON(vtexPayload, "https://www.motorola.com.br/api/catalog_system/pub/products/search?fq=productId:488")
	if vtexDoc == nil || strings.Contains(vtexDoc.Markdown, "USD") || !strings.Contains(vtexDoc.Markdown, "3599") || !strings.Contains(vtexDoc.Markdown, "7892597452545") {
		t.Fatalf("VTEX currency/seller selection check failed: doc=%+v", vtexDoc)
	}
	if badVTEX := FormatVTEXProductJSON(`[{"productId":"999","items":[{"ean":"not-a-gtin"}]}]`, "https://shop.example.com/api/catalog_system/pub/products/search?fq=productId:999"); badVTEX != nil && strings.HasPrefix(badVTEX.Title, "VTEX Product") {
		t.Fatalf("VTEX should not fabricate 'VTEX Product ...' title when productName is empty, got title=%q", badVTEX.Title)
	}

	// 4. HCL WCS: prefer "offer" with valid > 0 price over display/0 price, reject bad GTIN/currency
	hclPayload := `{"catalogEntryView":[{"uniqueID":"1","partNumber":"SKU-99","name":"Pro Laser Printer","manufacturer":"HP","price":[{"usage":"Display","value":"249.00","currency":"USDX"},{"usage":"Offer","value":"199.00","currency":"EUR"}]}]}`
	hclDoc := FormatHCLWCSProductJSON(hclPayload, "https://www.hp.com/wcs/resources/store/10151/productview/byPartNumber/SKU-99")
	if hclDoc == nil || !strings.Contains(hclDoc.Markdown, "199") || !strings.Contains(hclDoc.Markdown, "EUR") || strings.Contains(hclDoc.Markdown, "USDX") {
		t.Fatalf("HCL WCS offer price/currency selection failed: doc=%+v", hclDoc)
	}

	// 5. Lightspeed: no hardcoded "USD", omit empty record keys, cap records[] at 25
	var lsItems strings.Builder
	lsItems.WriteString(`{"products":[`)
	for i := 0; i < 30; i++ {
		if i > 0 {
			lsItems.WriteByte(',')
		}
		lsItems.WriteString(`{"id":`)
		lsItems.WriteByte(byte('1' + (i % 9)))
		lsItems.WriteString(`,"title":"Item `)
		lsItems.WriteByte(byte('A' + (i % 26)))
		lsItems.WriteString(`","price":{"price":12.5}}`)
	}
	lsItems.WriteString(`]}`)
	lsDoc := FormatLightspeedEcomJSON(lsItems.String(), "https://www.kayasieraden.nl/nl/catalog.json")
	if lsDoc == nil || strings.Contains(lsDoc.Markdown, "USD") || len(lsDoc.Records) > 25 || lsDoc.Truncated == nil || !*lsDoc.Truncated || lsDoc.Total == nil || *lsDoc.Total != 30 || lsDoc.Returned == nil || *lsDoc.Returned != 25 {
		t.Fatalf("Lightspeed pagination/currency check failed: doc=%+v", lsDoc)
	}
	for _, rec := range lsDoc.Records {
		if rec.Vendor != nil && *rec.Vendor == "" {
			t.Fatalf("Lightspeed record has empty string Vendor: %+v", rec)
		}
		for _, v := range rec.Variants {
			if v.Currency != nil {
				t.Fatalf("Lightspeed record should not hardcode Currency when absent: %+v", v)
			}
		}
	}
}
