package extract

import (
	"fmt"
	"strings"
	"testing"
)

func TestWave2bSearchFormattersAndEdgeCases(t *testing.T) {
	// 1. Constructor.io (#18)
	doc, ok := FormatWave2aJSONPublic("constructor_io", []byte(`{
		"request":{"term":"shirt"},
		"response":{
			"total_num_results":2,
			"results":[
				{"value":"Oxford Button Shirt <script>alert(1)</script>","data":{"id":"CIO-101","brand":"Classic","price":68.5,"currency":"USD","url":"https://shop.example.com/p/oxford-shirt","description":"Crisp cotton."}},
				{"value":"","data":{"id":"CIO-102","price":-5,"currency":"INVALID","url":"https://shop.example.com/p/linen-polo"}}
			]
		}
	}`), "https://ac.cnstrc.com/search/shirt?key=key_kUTI6qLxMCLBIaN9", nil)
	if !ok || doc == nil || len(doc.Records) != 2 {
		t.Fatalf("constructor_io failed: ok=%v doc=%+v", ok, doc)
	}
	if strings.Contains(doc.Markdown, "<script>") || !strings.Contains(doc.Markdown, "Oxford Button Shirt") || !strings.Contains(doc.Markdown, "USD 68.50") {
		t.Fatalf("constructor_io markdown mismatch: %s", doc.Markdown)
	}
	if doc.Records[1]["title"] != "linen polo" || doc.Records[1]["price"] != nil || doc.Records[1]["currency"] != nil {
		t.Fatalf("constructor_io fallback/validation mismatch: %+v", doc.Records[1])
	}

	// 2. Bloomreach Discovery (#19)
	doc, ok = FormatWave2aJSONPublic("bloomreach_discovery", []byte(`{
		"response":{"numFound":1,"start":0,"docs":[{"pid":"BR-1","title":"Trail Runner","brand":"Peak","price":"135.00","currency":"EUR","url":"https://www.example.com/trail-runner"}]}
	}`), "https://core.dxpapi.com/api/v1/core/?q=shoes&fl=pid,title,price,url", nil)
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Trail Runner") || !strings.Contains(doc.Markdown, "EUR 135.00") {
		t.Fatalf("bloomreach_discovery failed: ok=%v doc=%+v", ok, doc)
	}
	if _, bad := FormatWave2aJSONPublic("bloomreach_discovery", []byte(`{"message":"['fl must request pid']","status_code":400}`), "https://core.dxpapi.com/api/v1/core/", nil); bad {
		t.Fatal("expected bloomreach 400 error JSON to return false")
	}

	// 3. Klevu (#20) — handles missing name via URL slug, numeric salePrice, strict currency
	doc, ok = FormatWave2aJSONPublic("klevu", []byte(`{
		"meta":{"qTime":12,"responseCode":200},
		"queryResults":[{"id":"productList","meta":{"totalResultsFound":1,"searchedTerm":"bag"},"records":[{"id":"KV-1","sku":"BAG-9","brand":"Carry","salePrice":"49.95","price":"65.00","currency":"GBP","url":"https://shopify-demo.klevu.com/products/canvas-tote-bag"}]}]
	}`), "https://eucs15v2.ksearchnet.com/cs/v2/search", nil)
	if !ok || doc == nil || len(doc.Records) != 1 || doc.Records[0]["title"] != "canvas tote bag" || !strings.Contains(doc.Markdown, "GBP 49.95") {
		t.Fatalf("klevu failed: ok=%v doc=%+v", ok, doc)
	}

	// 4. Coveo (#21)
	doc, ok = FormatWave2aJSONPublic("coveo", []byte(`{
		"totalCount":1,
		"results":[{"uniqueId":"cov-1","title":"Coveo Search Guide","clickUri":"https://docs.coveo.com/en/search","excerpt":"Query pipeline overview.","raw":{"source":"docs"}}]
	}`), "https://platform.cloud.coveo.com/rest/search/v2?q=coveo", nil)
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "Coveo Search Guide") || len(doc.Links) != 1 {
		t.Fatalf("coveo failed: ok=%v doc=%+v", ok, doc)
	}

	// 5. Small-Search (#22): Searchanise, Doofinder, Findify, Nosto
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"searchanise", `{"totalItems":1,"items":[{"product_id":"SA-1","title":"Aeropress Go","product_code":"AP-GO","price":"39.95","link":"https://searchanise-demo.mybigcommerce.com/aeropress-go"}]}`, "Aeropress Go"},
		{"doofinder", `{"total":1,"query":"helmet","results":[{"id":"DF-1","title":"Commuter Helmet","brand":"Giro","price":89.0,"link":"https://shopify.doofinder.com/products/commuter-helmet"}]}`, "Commuter Helmet"},
		{"findify", `{"meta":{"rid":"r1","q":"mug","total":1},"items":[{"id":"FN-1","title":"Ceramic Camp Mug","price":[24.5],"product_url":"https://shop.example.com/products/camp-mug"}]}`, "Ceramic Camp Mug"},
		{"nosto", `{"data":{"search":{"query":"jacket","products":{"total":1,"hits":[{"productId":"NS-1","name":"Alpine Shell","brand":"Ridge","price":249,"priceCurrencyCode":"CAD","url":"https://shop.example.com/products/alpine-shell"}]}}}}`, "CAD 249.00"},
	} {
		d, okS := FormatWave2aJSONPublic("small_search", []byte(tc.body), "https://searchserverapi1.com/getresults?q=test", nil)
		if !okS || d == nil || !strings.Contains(d.Markdown, tc.want) {
			t.Fatalf("small_search %s failed: ok=%v doc=%+v", tc.name, okS, d)
		}
	}
}

func TestWave2bReviewsAndTrustpilot(t *testing.T) {
	// 1. Okendo (#26): reviews & review_aggregate + strict 1..5 rating
	doc, ok := FormatWave2aJSONPublic("okendo_reviews", []byte(`{
		"reviews":[
			{"reviewId":"r1","productName":"Productivity Planner","rating":5,"title":"Focused","body":"Great layout.","dateCreated":"2026-11-20T10:00:00Z","reviewer":{"displayName":"Nadja S."}},
			{"reviewId":"r2","productName":"Productivity Planner","rating":7,"title":"OutOfRange","body":"Invalid rating omitted."}
		]
	}`), "https://api.okendo.io/v1/stores/abc/products/p1/reviews", nil)
	if !ok || doc == nil || len(doc.Records) != 2 || doc.Records[0]["rating"] != "5" || doc.Records[1]["rating"] != nil {
		t.Fatalf("okendo_reviews failed: ok=%v doc=%+v", ok, doc)
	}
	aggDoc, okAgg := FormatWave2aJSONPublic("okendo_reviews", []byte(`{"reviewAggregate":{"productId":"shopify-1","productName":"Productivity Planner","reviewCount":776,"ratingAndReviewCount":776,"ratingAndReviewValuesTotal":3787}}`), "https://api.okendo.io/v1/stores/abc/products/p1/review_aggregate", nil)
	if !okAgg || aggDoc == nil || !strings.Contains(aggDoc.Markdown, "4.88") || !strings.Contains(aggDoc.Markdown, "776") {
		t.Fatalf("okendo aggregate failed: ok=%v doc=%+v", okAgg, aggDoc)
	}

	// 2. Judge.me (#27): HTML-in-JSON AND pure JSON
	jmHtmlPayload := `{"html":"<div class='jdgm-rev-widg' data-average-rating='4.9' data-number-of-reviews='282'><div class='jdgm-rev' data-review-id='jm-1' data-product-title='Focus Device'><span class='jdgm-rev__rating' data-score='5'></span><time class='jdgm-rev__timestamp' datetime='2026-11-18T17:48:16Z'></time><span class='jdgm-rev__author'>Alex M.</span><strong class='jdgm-rev__title'>Works well</strong><div class='jdgm-rev__body'><p>Steady output.</p></div></div></div>","total_count":282}`
	jmDoc, okJM := FormatWave2aJSONPublic("judgeme_reviews", []byte(jmHtmlPayload), "https://api.judge.me/reviews/reviews_for_widget", nil)
	if !okJM || jmDoc == nil || len(jmDoc.Records) != 1 || jmDoc.Records[0]["author"] != "Alex M." || jmDoc.Records[0]["rating"] != "5" || *jmDoc.Total != 282 {
		t.Fatalf("judgeme HTML-in-JSON failed: ok=%v doc=%+v", okJM, jmDoc)
	}
	jmJsonPayload := `{"product":{"title":"Focus Device","average_rating":4.8,"review_count":10},"reviews":[{"id":9,"rating":4,"title":"Solid","body":"Good build.","reviewer_name":"Sam","created_at":"2026-11-01T00:00:00Z"}]}`
	jmDoc2, okJM2 := FormatWave2aJSONPublic("judgeme_reviews", []byte(jmJsonPayload), "https://api.judge.me/api/v1/widgets/product_review", nil)
	if !okJM2 || jmDoc2 == nil || !strings.Contains(jmDoc2.Markdown, "Sam") {
		t.Fatalf("judgeme pure JSON failed: ok=%v doc=%+v", okJM2, jmDoc2)
	}

	// 3. Stamped / Loox / Junip (#28)
	stampedDoc, okSt := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(`{"total":4,"rating":5,"data":[{"id":155,"author":"Henrique M.","reviewTitle":"Great!","reviewMessage":"Great product.","reviewRating":5,"reviewDate":"2025/11/28","productName":"Soap Brush"}]}`), "https://stamped.io/api/widget/reviews", nil)
	if !okSt || stampedDoc == nil || stampedDoc.Records[0]["date"] != "2025-11-28" || !strings.Contains(stampedDoc.Markdown, "Soap Brush") {
		t.Fatalf("stamped failed: ok=%v doc=%+v", okSt, stampedDoc)
	}
	junipDoc, okJn := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(`{"product_reviews":[{"id":163,"title":"Perfect","body":"Grippy surface.","rating":5,"target_title":"Yoga Towel","created_at":"2026-11-26T00:40:46.174Z","author":"Pat"}]}`), "https://apid.juniphq.com/v1/product_reviews", nil)
	if !okJn || junipDoc == nil || !strings.Contains(junipDoc.Markdown, "Yoga Towel") {
		t.Fatalf("junip failed: ok=%v doc=%+v", okJn, junipDoc)
	}
	junipDisplayLive := `{"display_settings":[{"id":3614,"store_id":3614,"review_feed_layout":"list","review_sort_order":"mostRecent","review_page_size":5,"onsite_enabled":true,"review_media_enabled":true,"search_enabled":true,"updated_at":"2026-11-27T04:09:22.615Z","store":{"id":3614,"key":"JwMWuW8ruvr7WG8CANjadQj6","name":"Manduka","primary_locale":"en","rating_average":4.5497,"rating_count":171,"recommended_percentage":88.888,"recommended_count":152,"slug":"manduka","url":"www.manduka.com"}}],"meta":{"page":{"after":null,"before":null}}}`
	junipDSDoc, okJDS := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(junipDisplayLive), "https://api.juniphq.com/v1/display_settings?include=store", nil)
	if !okJDS || junipDSDoc == nil || junipDSDoc.Title != "Manduka" || len(junipDSDoc.Records) != 1 || *junipDSDoc.Total != 1 || *junipDSDoc.Returned != 1 || junipDSDoc.Truncated != nil || !strings.Contains(junipDSDoc.Markdown, "4.55") || !strings.Contains(junipDSDoc.Markdown, "https://www.manduka.com") || strings.Contains(junipDSDoc.Markdown, "JwMWuW8ruvr7WG8CANjadQj6") {
		t.Fatalf("junip display_settings failed: ok=%v doc=%+v", okJDS, junipDSDoc)
	}
	junipTopStore := `{"display_settings":[{"id":9,"review_feed_layout":"grid"}],"store":{"name":"Trail Gear","rating_average":4.8,"rating_count":42,"url":"https://trailgear.example.com"}}`
	junipTopDoc, okJTop := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(junipTopStore), "https://api.juniphq.com/v1/display_settings?include=store", nil)
	if !okJTop || junipTopDoc == nil || junipTopDoc.Title != "Trail Gear" || len(junipTopDoc.Records) != 1 || !strings.Contains(junipTopDoc.Markdown, "Trail Gear") {
		t.Fatalf("junip top-level store display_settings failed: ok=%v doc=%+v", okJTop, junipTopDoc)
	}
	if badDS, okBadDS := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(`{"display_settings":[]}`), "https://api.juniphq.com/v1/display_settings?include=store", nil); okBadDS || badDS != nil {
		t.Fatalf("expected empty junip display_settings to return false, got %+v", badDS)
	}
	if badDSErr, okBadDSErr := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(`{"display_settings":[{"id":1,"store":{"name":"Ghost"}}],"error":"unauthorized"}`), "https://api.juniphq.com/v1/display_settings?include=store", nil); okBadDSErr || badDSErr != nil {
		t.Fatalf("expected junip display_settings error payload to return false, got %+v", badDSErr)
	}
	looxDoc, okLx := FormatWave2aJSONPublic("stamped_loox_junip_reviews", []byte(`{"productName":"Spice Rub","averageRating":4.9,"pagination":{"total":12},"reviews":[{"id":"lx1","rating":5,"body":"Rich flavor","reviewer":{"name":"Jordan"},"date":"2026-10-15T12:00:00Z"}]}`), "https://storefront-api.loox.io/storefront/v1/store/abc/product-reviews", nil)
	if !okLx || looxDoc == nil || !strings.Contains(looxDoc.Markdown, "Jordan") {
		t.Fatalf("loox failed: ok=%v doc=%+v", okLx, looxDoc)
	}

	// 4. Trustpilot (#29): __NEXT_DATA__, JSON-LD fallback, and negative empty SPA shell
	tpNextHTML := `<!doctype html><html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"businessUnit":{"displayName":"Acme Cloud","trustScore":4.6,"numberOfReviews":{"total":420},"websiteUrl":"https://acme.example.com"},"reviews":[{"id":"tp1","rating":5,"title":"Fast support","text":"Solved in 5 minutes.","dates":{"publishedDate":"2026-11-25T11:00:00Z"},"consumer":{"displayName":"Taylor K."}}]}}}</script></body></html>`
	tpRes, okTP := ApplyDeclarativeHTMLExtractor(tpNextHTML, "https://www.trustpilot.com/review/acme.example.com", "", nil)
	if !okTP || tpRes == nil || tpRes.ExtractorID != "trustpilot" || !strings.Contains(tpRes.Markdown, "Acme Cloud") || !strings.Contains(tpRes.Markdown, "Taylor K.") {
		t.Fatalf("trustpilot __NEXT_DATA__ failed: ok=%v res=%+v", okTP, tpRes)
	}
	tpLDHTML := `<!doctype html><html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"Organization","name":"Nordic Gear","aggregateRating":{"@type":"AggregateRating","ratingValue":"4.4","reviewCount":"85"}}</script></head><body></body></html>`
	tpLDRes, okLD := ApplyDeclarativeHTMLExtractor(tpLDHTML, "https://www.trustpilot.com/review/nordic.example.com", "", nil)
	if !okLD || tpLDRes == nil || !strings.Contains(tpLDRes.Markdown, "Nordic Gear") {
		t.Fatalf("trustpilot JSON-LD fallback failed: ok=%v res=%+v", okLD, tpLDRes)
	}
	if negRes, okNeg := ApplyDeclarativeHTMLExtractor(`<!doctype html><html><head><title>Loading</title></head><body><div id="root"></div></body></html>`, "https://www.trustpilot.com/review/empty.example.com", "", nil); okNeg || negRes != nil {
		t.Fatalf("expected empty Trustpilot SPA shell to return nil, got %+v", negRes)
	}
	tpNotFoundHTML := `<!doctype html><html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"Organization","name":"Ghost","aggregateRating":{"@type":"AggregateRating","ratingValue":"4.0","reviewCount":"1"}}</script></head><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"notFound":true,"businessUnit":{"displayName":"Ghost","trustScore":4.0}}}}</script></body></html>`
	if nfRes, okNF := ApplyDeclarativeHTMLExtractor(tpNotFoundHTML, "https://www.trustpilot.com/review/ghost.example.com", "", nil); okNF || nfRes != nil {
		t.Fatalf("expected Trustpilot notFound:true pageProps to return nil, got %+v", nfRes)
	}
	tpIsErrorHTML := `<!doctype html><html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"isError":true,"businessUnit":{"displayName":"Broken","trustScore":4.2}}}}</script></body></html>`
	if errRes, okErr := ApplyDeclarativeHTMLExtractor(tpIsErrorHTML, "https://www.trustpilot.com/review/broken.example.com", "", nil); okErr || errRes != nil {
		t.Fatalf("expected Trustpilot isError:true pageProps to return nil, got %+v", errRes)
	}
}

func TestWave2bLocatorsKMLAndGuardrails(t *testing.T) {
	// 1. Dealer Locator Pack (#34): Bullseye, Storepoint, MetaLocator, Where2GetIt + invalid (0,0) rejection
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"bullseye", `{"ResultList":[{"Id":1,"Name":"Front Range Bikes","Address1":"123 Pearl St","City":"Boulder","State":"CO","PostCode":"80302","Latitude":40.0176,"Longitude":-105.2797,"PhoneNumber":"303-555-0100","URL":"https://frontrange.example.com"}],"TotalResults":1}`, "Front Range Bikes"},
		{"storepoint", `{"success":true,"data":{"locations":[{"id":"sp1","name":"Pacific Auto","address":"400 Oak St","city":"Portland","state":"OR","postal_code":"97204","lat":45.5152,"lng":-122.6784}]}}`, "Pacific Auto"},
		{"metalocator", `[{"id":"ml1","Title":"Midwest Depot","Address":"55 Main St","City":"Madison","State":"WI","PostalCode":"53703","Latitude":43.0731,"Longitude":-89.4012,"Phone":"608-555-0140","WebSite":"https://midwest.example.com"}]`, "Midwest Depot"},
		{"where2getit", `{"response":{"collection":[{"name":"Atlantic Showroom","address1":"900 Market St","city":"Philadelphia","state":"PA","postalcode":"19107","latitude":39.9526,"longitude":-75.1652,"phone":"215-555-0199"}]}}`, "Atlantic Showroom"},
	} {
		d, ok := FormatWave2aJSONPublic("dealer_locator_pack", []byte(tc.body), "https://ws.bullseyelocations.com/RestSearch.svc/DoSearch2", nil)
		if !ok || d == nil || !strings.Contains(d.Markdown, tc.want) || d.Records[0]["lat"] == nil || d.Records[0]["lng"] == nil {
			t.Fatalf("dealer_locator_pack %s failed: ok=%v doc=%+v", tc.name, ok, d)
		}
	}
	zeroCoordDoc, okZero := FormatWave2aJSONPublic("dealer_locator_pack", []byte(`[{"id":"z1","Title":"Zero Island","Latitude":0,"Longitude":0}]`), "https://api.metalocator.com/api/search", nil)
	if !okZero || zeroCoordDoc == nil || zeroCoordDoc.Records[0]["lat"] != nil || zeroCoordDoc.Records[0]["lng"] != nil {
		t.Fatalf("expected (0,0) coordinates to be rejected, got %+v", zeroCoordDoc)
	}

	// 2. Google My Maps KML (#35): lng,lat swap, Folder, ExtendedData, CDATA strip, <= 25 cap, HTML rejection
	var pmBuilder strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&pmBuilder, `<Placemark><name>Hydrant %d</name><description><![CDATA[<b>Status:</b> Active<script>alert(1)</script>]]></description><ExtendedData><Data name="type"><value>80</value></Data></ExtendedData><Point><coordinates>15.434675,53.152478,0</coordinates></Point></Placemark>`, i)
	}
	kml := `<?xml version="1.0" encoding="UTF-8"?><kml xmlns="http://www.opengis.net/kml/2.2"><Document><name>City Hydrants</name><Folder><name>District North</name>` + pmBuilder.String() + `</Folder></Document></kml>`
	mKML, okM := ResolveDeclarativeTwin("https://www.google.com/maps/d/viewer?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E")
	if !okM || mKML == nil || mKML.FetchURL != "https://www.google.com/maps/d/kml?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E&forcekml=1" {
		t.Fatalf("google-my-maps-kml resolve failed: ok=%v m=%+v", okM, mKML)
	}
	kmlDoc, okK := mKML.Format(kml)
	if !okK || kmlDoc == nil {
		t.Fatal("expected KML formatting to succeed")
	}
	if kmlDoc.Title != "City Hydrants" || len(kmlDoc.Records) != 25 || *kmlDoc.Total != 30 || kmlDoc.Truncated == nil || !*kmlDoc.Truncated {
		t.Fatalf("KML pagination/title mismatch: title=%q len=%d total=%v trunc=%v", kmlDoc.Title, len(kmlDoc.Records), kmlDoc.Total, kmlDoc.Truncated)
	}
	if kmlDoc.Records[0]["lat"] != 53.152478 || kmlDoc.Records[0]["lng"] != 15.434675 || kmlDoc.Records[0]["folder"] != "District North" {
		t.Fatalf("KML lng,lat swap or folder mismatch: %+v", kmlDoc.Records[0])
	}
	if strings.Contains(kmlDoc.Markdown, "<script>") {
		t.Fatal("KML description leaked <script>")
	}
	if badDoc, okBad := mKML.Format(`<!doctype html><html><body><h1>Sign in</h1></body></html>`); okBad || badDoc != nil {
		t.Fatalf("expected HTML login/soft-404 on KML endpoint to return false, got %+v", badDoc)
	}

	// Regression: KML with <html>...</html> inside <description><![CDATA[...]]></description> MUST parse
	kmlHTMLCDATA := `<?xml version="1.0" encoding="UTF-8"?><kml><Document><name>Map With HTML Description</name><Placemark><name>Marker One</name><description><![CDATA[<html><body><p>Store info here</p><script>alert(1)</script></body></html>]]></description><Point><coordinates>-105.27,40.015,0</coordinates></Point></Placemark></Document></kml>`
	cdataDoc, okCDATA := mKML.Format(kmlHTMLCDATA)
	if !okCDATA || cdataDoc == nil || len(cdataDoc.Records) != 1 || cdataDoc.Records[0]["name"] != "Marker One" || cdataDoc.Records[0]["lat"] != 40.015 || cdataDoc.Records[0]["lng"] != -105.27 || strings.Contains(cdataDoc.Markdown, "<script>") {
		t.Fatalf("expected KML with <html> in CDATA description to parse cleanly, got ok=%v doc=%+v", okCDATA, cdataDoc)
	}

	// Regression: 25 valid + 5 empty <Placemark></Placemark> tags MUST report Total=25, Returned=25, Truncated=nil
	var mixedBuilder strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&mixedBuilder, `<Placemark><name>Spot %d</name><Point><coordinates>-105.27,40.015,0</coordinates></Point></Placemark>`, i)
	}
	for i := 1; i <= 5; i++ {
		mixedBuilder.WriteString(`<Placemark></Placemark>`)
	}
	mixedKML := `<?xml version="1.0" encoding="UTF-8"?><kml><Document><name>Mixed Map</name>` + mixedBuilder.String() + `</Document></kml>`
	mixedDoc, okMixed := mKML.Format(mixedKML)
	if !okMixed || mixedDoc == nil || len(mixedDoc.Records) != 25 || *mixedDoc.Total != 25 || *mixedDoc.Returned != 25 || mixedDoc.Truncated != nil || mixedDoc.NextCursor != "" {
		t.Fatalf("expected 25 valid + 5 empty placemarks to report total=25 returned=25 truncated=nil, got ok=%v total=%v returned=%v trunc=%v cursor=%q", okMixed, mixedDoc.Total, mixedDoc.Returned, mixedDoc.Truncated, mixedDoc.NextCursor)
	}

	// Regression: /maps/d/u/{userIdx}/edit matches google-my-maps-kml
	mKMLEdit, okEdit := ResolveDeclarativeTwin("https://www.google.com/maps/d/u/0/edit?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E")
	if !okEdit || mKMLEdit == nil || mKMLEdit.AdapterID != "google-my-maps-kml" || mKMLEdit.FetchURL != "https://www.google.com/maps/d/kml?mid=1Mdlz2iXu_iZCPhUhzKvT2B2j-6E&forcekml=1" {
		t.Fatalf("expected /maps/d/u/0/edit to match google-my-maps-kml, got ok=%v m=%+v", okEdit, mKMLEdit)
	}

	// Regression: ScrubTwinURLSecrets strips api_token (case-insensitive)
	scrubbedToken := ScrubTwinURLSecrets("https://api.judge.me/api/v1/widgets/product_review?shop_domain=x.myshopify.com&api_token=JDM_SECRET_999&API_TOKEN=JDM_SECRET_2&external_id=123")
	if strings.Contains(scrubbedToken, "JDM_SECRET") || strings.Contains(strings.ToLower(scrubbedToken), "api_token") || !strings.Contains(scrubbedToken, "shop_domain=x.myshopify.com") || !strings.Contains(scrubbedToken, "external_id=123") {
		t.Fatalf("expected api_token to be scrubbed, got %q", scrubbedToken)
	}

	// 3. Page-key gating + Rule 7 same-origin + secret scrubbing + HTML non-preemption
	for _, tc := range []struct {
		provider string
		host     string
		endpoint string
	}{
		{"constructor-io", "ac.cnstrc.com", "https://ac.cnstrc.com/search/shirt?key=sec_cio"},
		{"bloomreach-discovery", "core.dxpapi.com", "https://core.dxpapi.com/api/v1/core/?auth_key=sec_br"},
		{"klevu", "eucs15v2.ksearchnet.com", "https://eucs15v2.ksearchnet.com/cs/v2/search"},
		{"coveo", "platform.cloud.coveo.com", "https://platform.cloud.coveo.com/rest/search/v2?access_token=sec_cov"},
		{"small-search", "searchserverapi1.com", "https://searchserverapi1.com/getresults?apiKey=sec_sa"},
		{"dealer-locator-pack", "ws.bullseyelocations.com", "https://ws.bullseyelocations.com/RestSearch.svc/DoSearch2?ApiKey=sec_be"},
	} {
		html := fmt.Sprintf(`<!doctype html><html><head><script id="page-key-config" type="application/json">{"provider":%q,"apiKey":"k1","endpoint":%q}</script></head><body></body></html>`, tc.provider, tc.endpoint)
		if off := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{PageURL: "https://" + tc.host + "/page", AllowPageKeyTwins: BoolPtr(false)}); off.Matched {
			t.Fatalf("%s must stay OFF when AllowPageKeyTwins=false", tc.provider)
		}
		if cross := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{PageURL: "https://merchant.example.com/page"}); cross.Matched {
			t.Fatalf("Rule 7 violation: %s emitted cross-origin twin on merchant.example.com", tc.provider)
		}
		if sameDef := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{PageURL: "https://" + tc.host + "/page"}); !sameDef.Matched || sameDef.AdapterID != tc.provider {
			t.Fatalf("expected same-origin %s companion twin to match by default, got %+v", tc.provider, sameDef)
		}
		if same := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{PageURL: "https://" + tc.host + "/page", AllowPageKeyTwins: BoolPtr(true)}); !same.Matched || same.AdapterID != tc.provider {
			t.Fatalf("expected same-origin %s companion twin to match, got %+v", tc.provider, same)
		}
	}

	scrubbed := ScrubTwinURLSecrets("https://hosted.where2getit.com/brand/responsive/ajax?appkey=secret-guid&x-key=secret-x&q=bike")
	if strings.Contains(scrubbed, "secret-guid") || strings.Contains(scrubbed, "secret-x") || !strings.Contains(scrubbed, "q=bike") {
		t.Fatalf("ScrubTwinURLSecrets mismatch: %q", scrubbed)
	}

	// Merchant Shopify HTML must NOT be preempted by universal search/reviews/locator modes
	shopifyHtml := `<!doctype html><html><head><title>Gravel Tire</title><script>window.Shopify={shop:"demo.myshopify.com"};</script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Gravel Tire","sku":"GT-1","offers":{"@type":"Offer","price":"49.99","priceCurrency":"USD"}}</script></head><body><h1>Gravel Tire</h1></body></html>`
	extRes, okExt := ApplyDeclarativeHTMLExtractor(shopifyHtml, "https://demo.example.com/products/gravel-tire", "", nil)
	if !okExt || extRes == nil || extRes.ExtractorID != "shopify" {
		t.Fatalf("expected Shopify HTML to win without universal preemption, got ok=%v res=%+v", okExt, extRes)
	}
}
