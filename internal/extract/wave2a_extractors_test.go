package extract

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWave2aJSONFormattersAndSecurity(t *testing.T) {
	// 1. Algolia search
	doc, ok := FormatWave2aJSONPublic("algolia_search", []byte(`{"query":"gravel tires","nbHits":1,"hits":[{"objectID":"ALG-1","title":"Pathfinder <script>alert(1)</script>","sku":"ALG-1","brand":"Spec","price":55}]}`), "https://shop.example.com/search?q=gravel", nil)
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "ALG-1") || strings.Contains(doc.Markdown, "<script>") {
		t.Fatalf("algolia_search format/sanitize failed: ok=%v doc=%+v", ok, doc)
	}

	// 2. Searchspring
	doc, ok = FormatWave2aJSONPublic("searchspring_search", []byte(`{"pagination":{"totalResults":2},"results":[{"uid":"SS-1","sku":"SS-1","name":"Hydration Pack","price":"120.00"}]}`), "https://shop.example.com", nil)
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Hydration Pack") {
		t.Fatalf("searchspring_search failed: ok=%v", ok)
	}

	// 3. Bazaarvoice, PowerReviews, Yotpo
	doc, ok = FormatWave2aJSONPublic("bazaarvoice_reviews", []byte(`{"TotalResults":1,"Includes":{"Products":{"P1":{"Name":"Cooler 45QT","ReviewStatistics":{"AverageOverallRating":4.9}}}},"Results":[{"Id":"r1","Title":"Great","ReviewText":"Kept ice 5 days","Rating":5,"UserNickname":"Maya"}]}`), "https://shop.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Maya") || !strings.Contains(doc.Markdown, "Cooler 45QT") {
		t.Fatalf("bazaarvoice_reviews failed: ok=%v", ok)
	}
	doc, ok = FormatWave2aJSONPublic("powerreviews_reviews", []byte(`{"productName":"Trekking Poles","results":[{"rollup":{"average_rating":4.8,"review_count":5},"reviews":[{"ugc_id":"u1","details":{"headline":"Light","comments":"Zero rattle","nickname":"Devon"},"metrics":{"rating":5}}]}]}`), "https://shop.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Devon") {
		t.Fatalf("powerreviews_reviews failed: ok=%v", ok)
	}
	doc, ok = FormatWave2aJSONPublic("yotpo_reviews", []byte(`{"response":{"bottomline":{"average_score":4.7,"total_review":3},"products":[{"name":"GPS Computer"}],"reviews":[{"id":1,"title":"Crisp","content":"30h battery","score":5,"user":{"display_name":"Elena"}}]}}`), "https://shop.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Elena") {
		t.Fatalf("yotpo_reviews failed: ok=%v", ok)
	}

	// 4. Stockist, Storemapper, StoreRocket, Yext Locator
	for _, tc := range []struct {
		mode string
		body string
		want string
	}{
		{"stockist_locations", `[{"id":1,"name":"Metro Bike Works","city":"Boulder","state":"CO","postal_code":"80302"}]`, "Metro Bike Works"},
		{"storemapper_locations", `{"stores":[{"id":2,"name":"Cascadia Bikes","city":"Bellingham","state":"WA","zip":"98225"}]}`, "Cascadia Bikes"},
		{"storerocket_locations", `{"results":{"locations":[{"id":3,"name":"Moab Outfitter","city":"Moab","state":"UT","postcode":"84532"}]}}`, "Moab Outfitter"},
		{"yext_locator", `{"response":{"entities":[{"meta":{"id":"y1"},"name":"Mile High Center","address":{"line1":"1600 Blake","city":"Denver","region":"CO","postalCode":"80202"}}]}}`, "Mile High Center"},
	} {
		d, okLoc := FormatWave2aJSONPublic(tc.mode, []byte(tc.body), "https://loc.example.com", nil)
		if !okLoc || d == nil || !strings.Contains(d.Markdown, tc.want) || len(d.Records) != 1 {
			t.Fatalf("%s failed: ok=%v doc=%+v", tc.mode, okLoc, d)
		}
	}

	// 5. Khoros, Statuspage, Arc XP, TownNews BLOX
	doc, ok = FormatWave2aJSONPublic("khoros_message", []byte(`{"data":{"id":"51","subject":"PKCE Best Practices","author":{"login":"Mod1"},"body":"<p>Use S256.</p>"}}`), "https://comm.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Use S256.") {
		t.Fatalf("khoros_message failed")
	}
	doc, ok = FormatWave2aJSONPublic("statuspage_v2", []byte(`{"page":{"name":"Core API"},"status":{"indicator":"none","description":"All Systems Operational"},"components":[{"id":"c1","name":"Gateway","status":"operational"}]}`), "https://status.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Gateway") {
		t.Fatalf("statuspage_v2 failed")
	}
	doc, ok = FormatWave2aJSONPublic("arc_xp_ans", []byte(`{"_id":"a1","headlines":{"basic":"Grid Record"},"content_elements":[{"type":"text","content":"Battery dispatch hit record."}]}`), "https://news.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Battery dispatch hit record.") {
		t.Fatalf("arc_xp_ans failed")
	}
	doc, ok = FormatWave2aJSONPublic("townnews_blox_json", []byte(`{"asset":{"uuid":"b1","title":"Bikeway Approved","body":"<p>Spring construction.</p>"}}`), "https://news.example.com", nil)
	if !ok || !strings.Contains(doc.Markdown, "Spring construction.") {
		t.Fatalf("townnews_blox_json failed")
	}
}

func TestWave2aAEMRecursiveTreeAndGovInfoNonCollision(t *testing.T) {
	// Non-AEM JSON must be rejected so AEM falls back cleanly to HTML.
	if _, ok := FormatWave2aJSONPublic("aem_model", []byte(`{"hello":"world"}`), "https://example.com/page.model.json", nil); ok {
		t.Fatal("expected non-AEM JSON to return false")
	}

	// Deeply nested Sling/JCR tree (> 24 levels, within Stage 1 MaxJSONDepth=32) must terminate safely at maxDepth=24.
	deep := map[string]any{":type": "core/text", "text": "Leaf text"}
	for i := 0; i < 28; i++ {
		deep = map[string]any{":type": "core/container", "child": deep}
	}
	deep["title"] = "Deep AEM Root"
	deepBytes, _ := json.Marshal(deep)
	parsedDoc, ok := FormatWave2aJSONPublic("aem_model", deepBytes, "https://example.com/content/site/en/home.model.json", nil)
	if !ok || parsedDoc == nil || parsedDoc.Title != "Deep AEM Root" {
		t.Fatalf("expected bounded deep AEM walk to succeed cleanly, got ok=%v doc=%+v", ok, parsedDoc)
	}
	// Payloads exceeding Stage 1 MaxJSONDepth (32 JSON nesting levels) fail closed cleanly without stack overflow.
	tooDeep := map[string]any{":type": "core/text", "text": "Leaf text"}
	for i := 0; i < 35; i++ {
		tooDeep = map[string]any{":type": "core/container", ":items": map[string]any{"child": tooDeep}}
	}
	tooDeep["title"] = "Too Deep AEM Root"
	tooDeepBytes, _ := json.Marshal(tooDeep)
	if _, okDeep := FormatWave2aJSONPublic("aem_model", tooDeepBytes, "https://example.com/content/site/en/home.model.json", nil); okDeep {
		t.Fatal("expected >32 JSON nesting depth to fail closed cleanly")
	}

	// GovInfo /content/pkg/ must resolve to us-cfr-govinfo, NEVER aem!
	govTwin, okGov := ResolveDeclarativeTwin("https://www.govinfo.gov/app/details/CFR-2023-title16-vol2/CFR-2023-title16-vol2-part1500")
	if !okGov || govTwin == nil || govTwin.ID != "us-cfr-govinfo" {
		t.Fatalf("expected govinfo details to resolve us-cfr-govinfo, got %+v", govTwin)
	}
	if mPkg, okPkg := ResolveDeclarativeTwin("https://www.govinfo.gov/content/pkg/CFR-2023-title16-vol2/html/part1500.html"); okPkg && mPkg.AdapterID == "aem" {
		t.Fatalf("govinfo /content/pkg/ must NEVER be claimed by aem, got %+v", mPkg)
	}
	if mAnyPkg, okAny := ResolveDeclarativeTwin("https://mirror.example.org/content/pkg/doc.html"); okAny && mAnyPkg.AdapterID == "aem" {
		t.Fatalf("/content/pkg/ must never be claimed by aem, got %+v", mAnyPkg)
	}
}

func TestWave2aDiscoverPlatformCompanionTwinAndPageKeyGate(t *testing.T) {
	// 1. Page-key defaults ON (omitted/nil or true) for same-origin; AllowPageKeyTwins=false opts out.
	//    Rule 7: Cross-domain companion discovery from third-party storefronts MUST ALWAYS return Matched=false
	//    even when AllowPageKeyTwins is ON (strict same-origin ch == ph).
	pageKeyHTML := `<!doctype html><html><head>
		<script id="page-key-config" type="application/json">{"provider":"algolia","appId":"ALGDEMO16","apiKey":"secret_key_16","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script>
	</head><body><script>const client = algoliasearch("ALGDEMO16", "secret_key_16");</script></body></html>`
	offCand := DiscoverPlatformCompanionTwin(pageKeyHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://shop.example.com/search?q=bikes",
		AllowPageKeyTwins: BoolPtr(false),
	})
	if offCand.Matched {
		t.Fatalf("expected page-key discovery to return Matched=false when AllowPageKeyTwins=false, got %+v", offCand)
	}

	crossDomainCand := DiscoverPlatformCompanionTwin(pageKeyHTML, PlatformTwinDiscoveryInput{
		PageURL: "https://shop.example.com/search?q=bikes",
	})
	if crossDomainCand.Matched {
		t.Fatalf("Rule 7: expected zero cross-domain algolia companion discovery from storefront, got %+v", crossDomainCand)
	}

	// Same-origin page-key gate (PageURL host == endpoint host): false -> false, omitted/true -> true.
	sameOriginOff := DiscoverPlatformCompanionTwin(pageKeyHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search?q=bikes",
		AllowPageKeyTwins: BoolPtr(false),
	})
	if sameOriginOff.Matched {
		t.Fatalf("expected same-origin page-key discovery to stay gated when AllowPageKeyTwins=false, got %+v", sameOriginOff)
	}
	sameOriginDefault := DiscoverPlatformCompanionTwin(pageKeyHTML, PlatformTwinDiscoveryInput{
		PageURL: "https://algdemo16-dsn.algolia.net/search?q=bikes",
	})
	if !sameOriginDefault.Matched || sameOriginDefault.AdapterID != "algolia" || sameOriginDefault.Method != "POST" || !sameOriginDefault.RequiresPageKeyOptIn {
		t.Fatalf("expected same-origin algolia companion discovery with default AllowPageKeyTwins, got %+v", sameOriginDefault)
	}
	sameOriginOn := DiscoverPlatformCompanionTwin(pageKeyHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search?q=bikes",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if !sameOriginOn.Matched || sameOriginOn.AdapterID != "algolia" || sameOriginOn.Method != "POST" || !sameOriginOn.RequiresPageKeyOptIn {
		t.Fatalf("expected same-origin algolia companion discovery when AllowPageKeyTwins=true, got %+v", sameOriginOn)
	}

	// 2. Host allowlist enforcement: attacker endpoint in #page-key-config must be rejected.
	evilHTML := `<script id="page-key-config" type="application/json">{"provider":"algolia","appId":"ALGDEMO16","apiKey":"k","endpoint":"https://evil-attacker.example.com/steal"}</script>`
	evilCand := DiscoverPlatformCompanionTwin(evilHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search?q=bikes",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if evilCand.Matched {
		t.Fatalf("expected cross-domain evil endpoint in page-key-config to be rejected, got %+v", evilCand)
	}

	// 3. Keyless custom-domain multipliers
	vtexCand := DiscoverPlatformCompanionTwin(`<html><body><script>__RUNTIME__ = {"productId":"1001","account":"merchant","workspace":"master"}</script></body></html>`, PlatformTwinDiscoveryInput{
		PageURL: "https://merchant.example.com/gravel-bike/p",
	})
	if !vtexCand.Matched || vtexCand.AdapterID != "vtex" || !strings.Contains(vtexCand.FetchURL, "fq=productId:1001") {
		t.Fatalf("vtex companion discovery failed: %+v", vtexCand)
	}
	vtexNeg := DiscoverPlatformCompanionTwin(`<html><body><script>window.__RUNTIME__={"productId":"42","route":"docs"};</script></body></html>`, PlatformTwinDiscoveryInput{
		PageURL: "https://spa.example.com/docs/intro",
	})
	if vtexNeg.Matched {
		t.Fatalf("expected non-VTEX __RUNTIME__ SPA to return Matched=false, got %+v", vtexNeg)
	}

	aemCand := DiscoverPlatformCompanionTwin(`<html><head><link rel="stylesheet" href="/etc.clientlibs/site.css"/></head><body><div class="aem-Grid"></div></body></html>`, PlatformTwinDiscoveryInput{
		PageURL: "https://brand.example.com/us/en/solutions.html",
	})
	if !aemCand.Matched || aemCand.AdapterID != "aem" || !strings.HasSuffix(aemCand.FetchURL, ".model.json") || !strings.HasSuffix(aemCand.FallbackFetchURL, ".infinity.json") {
		t.Fatalf("aem companion discovery failed: %+v", aemCand)
	}

	// 4. Inline Arc XP Fusion.globalContent extraction (0 extra hops)
	arcHTML := `<!doctype html><html><body><script>window.Fusion = {}; Fusion.globalContent = {"_id":"arc-1","headlines":{"basic":"Inline Arc Story"},"content_elements":[{"type":"text","content":"Extracted inline."}]};</script></body></html>`
	arcRes, okArc := ApplyDeclarativeHTMLExtractor(arcHTML, "https://news.example.com/story/1", "", nil)
	if !okArc || arcRes == nil || arcRes.ExtractorID != "arc-xp" || !strings.Contains(arcRes.Markdown, "Extracted inline.") {
		t.Fatalf("expected arc_xp_html inline Fusion.globalContent extraction, got ok=%v res=%+v", okArc, arcRes)
	}
}

func TestWave2aHTMLFalsePositivesAndPlatformTwinEdgeCases(t *testing.T) {
	// 1. statuspage_html: blog post mentioning statuspage.io must NOT wipe prose or claim extractorId
	spBlogHTML := `<!doctype html><html><body><main><h1>Incident Postmortem</h1><p>We migrated our public dashboard away from statuspage.io last quarter. Here is the full 300-word postmortem covering database failover.</p></main></body></html>`
	spDoc := ExtractHTMLDocumentFull(spBlogHTML, FullExtractOptions{BaseURL: "https://engblog.example.com/postmortem", OnlyMainContent: true})
	if spDoc.ExtractorID == "atlassian-statuspage" || !strings.Contains(spDoc.Markdown, "database failover") {
		t.Fatalf("statuspage_html falsely matched blog mentioning statuspage.io: %+v", spDoc)
	}

	// Positive statuspage_html with sp-container + .page-status .status + component-inner-container
	spRealHTML := `<!doctype html><html><body class="sp-container"><h1 class="page-name">Acme Status</h1><div class="page-status"><span class="status">All Systems Operational</span></div><div class="component-inner-container" data-component-id="c1" data-component-status="operational"><span class="name">API</span><span class="component-status">Operational</span></div></body></html>`
	spRealDoc := ExtractHTMLDocumentFull(spRealHTML, FullExtractOptions{BaseURL: "https://status.example.com/", OnlyMainContent: true})
	if spRealDoc.ExtractorID != "atlassian-statuspage" || !strings.Contains(spRealDoc.Markdown, "All Systems Operational") || !strings.Contains(spRealDoc.Markdown, "API") || len(spRealDoc.Records) != 1 {
		t.Fatalf("expected real statuspage_html extraction with records, got %+v", spRealDoc)
	}

	// 2. khoros_html: blog post linking https://khoros.com with <h1> + .entry-content must NOT wipe prose
	khorosBlogHTML := `<!doctype html><html><body><h1>Community Platforms Review</h1><p>We evaluated Discourse, Khoros, and Vanilla at https://khoros.com for enterprise support.</p><div class="entry-content"><p>Important 100-word analysis of moderation workflows.</p></div></body></html>`
	khorosDoc := ExtractHTMLDocumentFull(khorosBlogHTML, FullExtractOptions{BaseURL: "https://techblog.example.com/review", OnlyMainContent: true})
	if khorosDoc.ExtractorID == "khoros-lithium" || !strings.Contains(khorosDoc.Markdown, "Important 100-word analysis") {
		t.Fatalf("khoros_html falsely matched blog mentioning khoros.com: %+v", khorosDoc)
	}

	// Even if LITHIUM. appears, if BOTH .lia-message-subject and .lia-message-body-content are absent, preserve full prose!
	khorosPartialHTML := `<!doctype html><html><body><script>window.LITHIUM = {v:1};</script><main><h1>Forum Index</h1><p>Preserved directory content without message body.</p></main></body></html>`
	khorosPartialDoc := ExtractHTMLDocumentFull(khorosPartialHTML, FullExtractOptions{BaseURL: "https://comm.example.com/index", OnlyMainContent: true})
	if khorosPartialDoc.ExtractorID == "khoros-lithium" || !strings.Contains(khorosPartialDoc.Markdown, "Preserved directory content") {
		t.Fatalf("khoros_html wiped prose without .lia-message-subject/.lia-message-body-content: %+v", khorosPartialDoc)
	}

	// Positive khoros_html with .lia-message-subject and .lia-message-body-content
	khorosRealHTML := `<!doctype html><html><body class="lia-page"><div class="lia-message"><h1 class="lia-message-subject">OAuth Question</h1><a class="lia-user-name-link">DevUser</a><div class="lia-message-body-content"><p>Use PKCE S256.</p></div></div></body></html>`
	khorosRealDoc := ExtractHTMLDocumentFull(khorosRealHTML, FullExtractOptions{BaseURL: "https://comm.example.com/t5/topic/1", OnlyMainContent: true})
	if khorosRealDoc.ExtractorID != "khoros-lithium" || !strings.Contains(khorosRealDoc.Markdown, "Use PKCE S256.") {
		t.Fatalf("expected positive khoros_html extraction, got %+v", khorosRealDoc)
	}

	// 3. sap-commerce-occ companion discovery: prose mentioning "spartacus" must NOT trigger OCC fetch
	sapNeg := DiscoverPlatformCompanionTwin(`<p>History of Spartacus.</p>`, PlatformTwinDiscoveryInput{
		PageURL: "https://history.example.com/p/spartacus",
	})
	if sapNeg.Matched {
		t.Fatalf("expected spartacus prose not to trigger sap-commerce-occ twin, got %+v", sapNeg)
	}
	// Cross-host occ-backend-base-url must not emit a bogus same-host /occ/v2/... probe, while same-host should match.
	sapCrossHost := DiscoverPlatformCompanionTwin(`<head><meta name="occ-backend-base-url" content="https://ecomapi.jewels.com"></head><body><cx-storefront></cx-storefront></body>`, PlatformTwinDiscoveryInput{
		PageURL: "https://www.kay.com/kay-bracelet/p/V-238867701",
	})
	if sapCrossHost.Matched {
		t.Fatalf("expected cross-host occ-backend-base-url not to emit same-host /occ/v2 probe, got %+v", sapCrossHost)
	}
	sapSameHost := DiscoverPlatformCompanionTwin(`<cx-storefront data-occ-backend-base-url="https://sap-occ.example.com"></cx-storefront>`, PlatformTwinDiscoveryInput{
		PageURL: "https://sap-occ.example.com/us/en/p/SAP-2002",
	})
	if !sapSameHost.Matched || sapSameHost.AdapterID != "sap-commerce-occ" || !strings.Contains(sapSameHost.FetchURL, "https://sap-occ.example.com/occ/v2/") {
		t.Fatalf("expected same-host occ-backend-base-url to match sap-commerce-occ, got %+v", sapSameHost)
	}

	// 4. Single-quoted id='page-key-config' (same-origin allowed; cross-origin storefront blocked under Rule 7)
	singleQuoteHTML := `<!doctype html><html><head><script id='page-key-config' type='application/json'>{"provider":"algolia","appId":"ALGDEMO16","apiKey":"sq_key_123456","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script></head></html>`
	sqCross := DiscoverPlatformCompanionTwin(singleQuoteHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://shop.example.com/search?q=bikes",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if sqCross.Matched {
		t.Fatalf("expected cross-domain single-quoted id='page-key-config' to be blocked under Rule 7, got %+v", sqCross)
	}
	sqCand := DiscoverPlatformCompanionTwin(singleQuoteHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search?q=bikes",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if !sqCand.Matched || sqCand.AdapterID != "algolia" || !strings.Contains(sqCand.FetchURL, "sq_key_123456") {
		t.Fatalf("expected same-origin single-quoted id='page-key-config' to match, got %+v", sqCand)
	}

	// 5. Lowercase Algolia app ID in algoliasearch(...) (same-origin allowed; cross-origin blocked under Rule 7)
	lowerAlgHTML := `<script>const c = algoliasearch('latency', '6be0576ff61c053d5f9a3225e2a90f76');</script>`
	if lowerCross := DiscoverPlatformCompanionTwin(lowerAlgHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://shop.example.com/search?q=tires",
		AllowPageKeyTwins: BoolPtr(true),
	}); lowerCross.Matched {
		t.Fatalf("expected cross-domain algoliasearch companion to be blocked under Rule 7, got %+v", lowerCross)
	}
	lowerCand := DiscoverPlatformCompanionTwin(lowerAlgHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://latency-dsn.algolia.net/search?q=tires",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if !lowerCand.Matched || lowerCand.AdapterID != "algolia" || !strings.Contains(lowerCand.FetchURL, "https://latency-dsn.algolia.net/") {
		t.Fatalf("expected same-origin lowercase Algolia appId 'latency' to match, got %+v", lowerCand)
	}

	// 6. Case-insensitive x-algolia-api-key check, cfg.Endpoint without appId, and fragment handling (same-origin)
	ciAlgHTML := `<script id="page-key-config" type="application/json">{"provider":"algolia","appId":"ALGDEMO16","apiKey":"dup_key","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query?X-Algolia-Api-Key=already"}</script>`
	ciCand := DiscoverPlatformCompanionTwin(ciAlgHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if !ciCand.Matched || strings.Contains(ciCand.FetchURL, "dup_key") || !strings.Contains(ciCand.FetchURL, "X-Algolia-Api-Key=already") || !strings.Contains(ciCand.FetchURL, "x-algolia-application-id=ALGDEMO16") {
		t.Fatalf("expected case-insensitive x-algolia-api-key check, got %+v", ciCand)
	}

	noAppIDHTML := `<script id="page-key-config" type="application/json">{"provider":"algolia","apiKey":"only_key_99","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query#"}</script>`
	noAppCand := DiscoverPlatformCompanionTwin(noAppIDHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search",
		AllowPageKeyTwins: BoolPtr(true),
	})
	if !noAppCand.Matched || !strings.Contains(noAppCand.FetchURL, "?x-algolia-api-key=only_key_99") || strings.Contains(noAppCand.FetchURL, "#?") {
		t.Fatalf("expected cfg.Endpoint without appId to append x-algolia-api-key cleanly via RawQuery, got %+v", noAppCand)
	}

	fragRejectHTML := `<script id="page-key-config" type="application/json">{"provider":"algolia","apiKey":"only_key_99","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query#frag"}</script>`
	if fragCand := DiscoverPlatformCompanionTwin(fragRejectHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://algdemo16-dsn.algolia.net/search",
		AllowPageKeyTwins: BoolPtr(true),
	}); fragCand.Matched {
		t.Fatalf("expected non-empty #fragment endpoint to be rejected by isSafePublicTwinURL, got %+v", fragCand)
	}

	// 7. AEM uppercase .HTML suffix stripping with query and fragment
	aemUpperCand := DiscoverPlatformCompanionTwin(`<html><head><link rel="stylesheet" href="/etc.clientlibs/site.css"/></head></html>`, PlatformTwinDiscoveryInput{
		PageURL: "https://brand.example.com/content/site/en/Page.HTML?utm_source=test#top",
	})
	if !aemUpperCand.Matched || aemUpperCand.FetchURL != "https://brand.example.com/content/site/en/Page.model.json" || aemUpperCand.FallbackFetchURL != "https://brand.example.com/content/site/en/Page.infinity.json" {
		t.Fatalf("expected uppercase .HTML AEM stripping, got %+v", aemUpperCand)
	}

	// 8. 10 widget/companion-only *_html modes must return nil unconditionally (both non-empty and empty currentMD)
	widgetCases := []struct {
		id   string
		html string
	}{
		{"aem", `<html><head><title>AEM Shell</title><link rel="stylesheet" href="/etc.clientlibs/site.css"/></head><body><div id="root"></div></body></html>`},
		{"algolia", `<html><head><title>Algolia Shell</title></head><body><div id="root"></div><script>algoliasearch('APP123', '6be0576ff61c053d5f9a3225e2a90f76');</script></body></html>`},
		{"searchspring", `<html><head><title>Searchspring Shell</title></head><body><div id="root"></div><script src="https://cdn.searchspring.net/search/v3/js/searchspring.catalog.js"></script></body></html>`},
		{"bazaarvoice", `<html><head><title>BV Shell</title></head><body><div id="root"></div><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script><script type="application/ld+json">{"@type":"Product","name":"Tire"}</script></body></html>`},
		{"powerreviews", `<html><head><title>PR Shell</title></head><body><div class="pr-review-display"></div><script src="https://ui.powerreviews.com/stable/4.1/ui.js"></script></body></html>`},
		{"yotpo", `<html><head><title>Yotpo Shell</title></head><body><div class="yotpo-main-widget"></div><script src="https://staticw2.yotpo.com/abc/widget.js"></script></body></html>`},
		{"stockist", `<html><head><title>Stockist Shell</title></head><body><div class="stockist-widget"></div><script src="https://stockist.co/embed/v1/widget.js"></script></body></html>`},
		{"storemapper", `<html><head><title>Storemapper Shell</title></head><body><div id="storemapper" data-storemapper="1"></div><script src="https://storemapper.co/js/widget.js"></script></body></html>`},
		{"storerocket", `<html><head><title>StoreRocket Shell</title></head><body><div class="storerocket-widget" data-storerocket-id="sr1"></div></body></html>`},
		{"yext-locator", `<html><head><title>Yext Shell</title></head><body><div class="yext-results"></div><script>ANSWERS.init({});</script></body></html>`},
	}
	for _, wc := range widgetCases {
		if res, ok := ApplyDeclarativeHTMLExtractor(wc.html, "https://shop.example.com/products/tire", "Loading...", nil); ok && res != nil && res.ExtractorID == wc.id {
			t.Fatalf("widget mode %s must return nil when currentMD is non-empty, got %+v", wc.id, res)
		}
		if res, ok := ApplyDeclarativeHTMLExtractor(wc.html, "https://shop.example.com/products/tire", "", nil); ok && res != nil && res.ExtractorID == wc.id {
			t.Fatalf("widget mode %s must return nil when currentMD is empty, got %+v", wc.id, res)
		}
	}

	// Empty-body SPA shell (<div id="root"></div> + <title>) + FAQPage JSON-LD + algoliasearch(...) must NOT set extractorId="algolia"
	emptyFaqSPAHTML := `<!doctype html><html><head><title>FAQ</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"FAQPage","mainEntity":[{"@type":"Question","name":"How do I install?","acceptedAnswer":{"@type":"Answer","text":"Run npm install edgefetch."}}]}</script></head><body><div id="root"></div><script>algoliasearch('ALGDEMO16','6be0576ff61c053d5f9a3225e2a90f76');</script></body></html>`
	emptyFaqDoc := ExtractHTMLDocumentFull(emptyFaqSPAHTML, FullExtractOptions{BaseURL: "https://docs.example.com/faq", OnlyMainContent: true})
	if emptyFaqDoc.ExtractorID == "algolia" {
		t.Fatalf("expected algolia_html not to block FAQPage hydration on empty-body SPA shell, got %+v", emptyFaqDoc)
	}

	// Thin SPA FAQPage JSON-LD + <div id="root">Loading...</div> + algoliasearch(...) must NOT set extractorId="algolia"
	faqSPAHTML := `<!doctype html><html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"FAQPage","mainEntity":[{"@type":"Question","name":"How do I install?","acceptedAnswer":{"@type":"Answer","text":"Run npm install edgefetch."}}]}</script></head><body><div id="root">Loading...</div><script>algoliasearch('ALGDEMO16','6be0576ff61c053d5f9a3225e2a90f76');</script></body></html>`
	faqDoc := ExtractHTMLDocumentFull(faqSPAHTML, FullExtractOptions{BaseURL: "https://docs.example.com/faq", OnlyMainContent: true})
	if faqDoc.ExtractorID == "algolia" {
		t.Fatalf("expected algolia_html not to block FAQPage hydration on thin SPA, got %+v", faqDoc)
	}

	// Empty-body SPA shell (<div id="root"></div> + <title>) + Shopify + Product JSON-LD + bvapi.js must extract product records cleanly
	emptyShopifyBV := `<!doctype html><html><head><title>Gravel Tire 42mm</title><script>window.Shopify = {shop: "gear.myshopify.com"};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire 42mm","sku":"GT-42","offers":{"@type":"Offer","price":"55.00","priceCurrency":"USD"}}</script><script src="https://display.ugc.bazaarvoice.com/static/gear/main_site/en_US/bvapi.js"></script></head><body><div id="root"></div></body></html>`
	emptyShopifyDoc := ExtractHTMLDocumentFull(emptyShopifyBV, FullExtractOptions{BaseURL: "https://gear.example.com/products/gravel-tire", OnlyMainContent: true})
	if emptyShopifyDoc.ExtractorID != "shopify" || len(emptyShopifyDoc.Records) < 1 {
		t.Fatalf("expected empty-body Shopify + BV SPA shell to yield extractorId=shopify with records, got %+v", emptyShopifyDoc)
	}
}

func TestWave2aRules1_4_5_6_7_9(t *testing.T) {
	// 1. NormalizeStrictGTIN accepts 8/12/13/14-digit numerics only; rejects store IDs, hex, SKUs, 9/10/11-digit, ISBN-10
	validGTINs := []string{"12345678", "601479130405", "7892597452545", "00012345678905"}
	for _, g := range validGTINs {
		if got := NormalizeStrictGTIN(g); got != g {
			t.Fatalf("expected valid GTIN %q -> %q, got %q", g, g, got)
		}
	}
	invalidGTINs := []string{"", "1234567", "123456789", "1234567890", "0134685997", "12345678901", "a897fe39b1053632", "SKU-12345678", "STORE-0042"}
	for _, g := range invalidGTINs {
		if got := NormalizeStrictGTIN(g); got != "" {
			t.Fatalf("expected invalid GTIN %q -> \"\", got %q", g, got)
		}
	}

	// 2. Rule 7: Zero cross-domain companion discovery across all 9 deferred widget adapters even with AllowPageKeyTwins=true
	crossDomainHTMLs := []struct {
		name string
		html string
	}{
		{"algolia", `<script id="page-key-config" type="application/json">{"provider":"algolia","appId":"ALGDEMO16","apiKey":"k16","endpoint":"https://algdemo16-dsn.algolia.net/1/indexes/products/query"}</script>`},
		{"searchspring", `<script src="https://cdn.searchspring.net/search/v3/js/searchspring.catalog.js?rn129l"></script>`},
		{"bazaarvoice", `<script src="https://display.ugc.bazaarvoice.com/static/acme/main_site/en_US/bvapi.js"></script>`},
		{"powerreviews", `<script src="https://ui.powerreviews.com/stable/4.1/ui.js"></script><script>POWERREVIEWS.display.render({api_key:"k",merchant_id:"8162",page_id:"177197"})</script>`},
		{"yotpo", `<script src="https://cdn-widgetsrepository.yotpo.com/v1/loader/MdtpPOdzecvdDWwA3pFvhLyB6ab4osWf5p8TQHpj"></script>`},
		{"stockist", `<script>window.stockistConfig={map:"map_93wm75n3"};</script><script src="https://stockist.co/embed/v1/widget.min.js"></script>`},
		{"storemapper", `<script src="https://www.storemapper.co/js/widget.js" data-storemapper-id="12873"></script>`},
		{"storerocket", `<div id="storerocket-widget" data-storerocket-id="vk8Po9mJbm"></div><script src="https://cdn.storerocket.io/js/widget-mb.js"></script>`},
		{"yext-locator", `<script id="page-key-config" type="application/json">{"provider":"yext-locator","apiKey":"yext123","endpoint":"https://liveapi.yext.com/v2/accounts/me/entities"}</script>`},
	}
	for _, tc := range crossDomainHTMLs {
		cand := DiscoverPlatformCompanionTwin(tc.html, PlatformTwinDiscoveryInput{
			PageURL:           "https://thirdparty-shop.example.com/products/bike",
			AllowPageKeyTwins: BoolPtr(true),
		})
		if cand.Matched {
			t.Fatalf("Rule 7 violation on %s: cross-domain companion emitted %+v", tc.name, cand)
		}
	}

	// 3. Rule 1 regex fixes on same-origin URLs: searchspring catalog.js, yotpo v1/loader, stockist /locations/all
	if ss := DiscoverPlatformCompanionTwin(`<script src="https://api.searchspring.net/search/v3/js/searchspring.catalog.js?rn129l"></script>`, PlatformTwinDiscoveryInput{
		PageURL: "https://api.searchspring.net/store",
	}); !ss.Matched || !strings.Contains(ss.FetchURL, "siteId=rn129l") {
		t.Fatalf("expected same-origin searchspring catalog.js match, got %+v", ss)
	}
	if yt := DiscoverPlatformCompanionTwin(`<script src="https://api-cdn.yotpo.com/v1/loader/MdtpPOdzecvdDWwA3pFvhLyB6ab4osWf5p8TQHpj"></script><div class="yotpo yotpo-main-widget" data-product-id="8158162911322"></div>`, PlatformTwinDiscoveryInput{
		PageURL: "https://api-cdn.yotpo.com/products/8158162911322",
	}); !yt.Matched || !strings.Contains(yt.FetchURL, "MdtpPOdzecvdDWwA3pFvhLyB6ab4osWf5p8TQHpj") {
		t.Fatalf("expected same-origin yotpo v1/loader match, got %+v", yt)
	}
	if st := DiscoverPlatformCompanionTwin(`<script src="https://stockist.co/embed/v1/widget.min.js" data-stockist-widget-tag="map_93wm75n3"></script>`, PlatformTwinDiscoveryInput{
		PageURL: "https://stockist.co/locator",
	}); !st.Matched || st.FetchURL != "https://stockist.co/api/v1/map_93wm75n3/locations/all" {
		t.Fatalf("expected same-origin stockist /locations/all match, got %+v", st)
	}

	// 4. ExistingExtractorID suppression (arc-xp, smartetailing) & ScrubTwinURLSecrets
	if arc := DiscoverPlatformCompanionTwin(`<script>Fusion.globalContent={};</script>`, PlatformTwinDiscoveryInput{
		PageURL:             "https://www.clickondetroit.com/news/story/",
		ExistingExtractorID: "arc-xp",
	}); arc.Matched {
		t.Fatalf("expected ExistingExtractorID=arc-xp to suppress companion discovery, got %+v", arc)
	}
	scrubbed := ScrubTwinURLSecrets("https://api.example.com/v1/reviews?apikey=SECRET123&x-algolia-api-key=ALGSECRET&page=2")
	if strings.Contains(scrubbed, "SECRET123") || strings.Contains(scrubbed, "ALGSECRET") || !strings.Contains(scrubbed, "page=2") {
		t.Fatalf("ScrubTwinURLSecrets failed to redact secret params cleanly: %q", scrubbed)
	}

	// 5. Rule 4/5/6 on wave2a_extractors: Statuspage prioritizes unresolved incidents over resolved, no generic titles, <=25 records
	//    Also verify Statuspage `/` NEVER rewrites to robots.txt-disallowed `/api/v2/summary.json`, while explicit `/api/v2/summary.json` resolves.
	if spRootTwin, okRoot := ResolveDeclarativeTwin("https://discord.statuspage.io/"); okRoot || spRootTwin != nil {
		t.Fatalf("expected discord.statuspage.io/ NOT to rewrite to robots-disallowed /api/v2/summary.json, got %+v", spRootTwin)
	}
	if spComp := DiscoverPlatformCompanionTwin(`<html><body class="sp-container">Powered by Statuspage</body></html>`, PlatformTwinDiscoveryInput{
		PageURL: "https://discord.statuspage.io/",
	}); spComp.Matched {
		t.Fatalf("expected Statuspage HTML NOT to auto-promote to /api/v2/summary.json, got %+v", spComp)
	}
	spPayload := `{"page":{"name":"Cloud Platform"},"status":{"indicator":"major","description":"Partial Outage"},"components":[{"name":"API","status":"degraded_performance"}],"incidents":[{"name":"Old Resolved Incident","status":"resolved","updated_at":"2026-11-26T10:00:00Z"},{"name":"Active Database Degradation","status":"investigating","updated_at":"2026-11-27T18:00:00Z"}]}`
	spTwin, spResolved := ResolveDeclarativeTwin("https://status.example.com/api/v2/summary.json")
	if !spResolved || spTwin == nil {
		t.Fatal("expected explicit /api/v2/summary.json twin to resolve")
	}
	spDoc, spOK := spTwin.Format(spPayload)
	if !spOK || spDoc.Title != "Cloud Platform" {
		t.Fatalf("Statuspage format failed: ok=%v doc=%+v", spOK, spDoc)
	}
	idxActive := strings.Index(spDoc.Markdown, "Active Database Degradation")
	idxResolved := strings.Index(spDoc.Markdown, "Old Resolved Incident")
	if idxActive < 0 || (idxResolved >= 0 && idxActive > idxResolved) {
		t.Fatalf("expected active unresolved incident to appear before resolved incident:\n%s", spDoc.Markdown)
	}

	// Impossible calendar dates must be rejected by normalizeISODateWave2a while valid leap dates pass
	for _, badDate := range []string{"2026-02-31", "2026-02-29", "2026-04-31T10:00:00Z", "2026-02-15T29:99:00Z"} {
		if got := normalizeISODateWave2a(badDate); got != "" {
			t.Fatalf("expected invalid calendar date %q to return \"\", got %q", badDate, got)
		}
	}
	if got := normalizeISODateWave2a("2024-02-29"); got != "2024-02-29" {
		t.Fatalf("expected valid leap date 2024-02-29, got %q", got)
	}
	if got := normalizeISODateWave2a("2026-10-14T16:22:00.000+00:00"); got == "" {
		t.Fatal("expected valid RFC3339Nano date to pass normalizeISODateWave2a")
	}

	// Empty Algolia results must NOT emit fabricated "Algolia Search Results"
	algTwin, algResolved := ResolveDeclarativeTwinWithOptions("https://latency-dsn.algolia.net/1/indexes/instant_search?query=missing", DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !algResolved || algTwin == nil {
		t.Fatal("expected latency-dsn.algolia.net twin to resolve with AllowPageKeyTwins=true")
	}
	if algDoc, algOK := algTwin.Format(`{"hits":[]}`); algOK || (algDoc != nil && algDoc.Title == "Algolia Search Results") {
		t.Fatalf("expected empty algolia hits to return false without fabricated title, got ok=%v doc=%+v", algOK, algDoc)
	}
}
