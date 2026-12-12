package extract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestWave3SchemaAllEightAdaptersPositive(t *testing.T) {
	// 1. #234 schema-recipe (including HowToSection + HowToStep, nutrition, aggregateRating)
	recipeHTML := `<!doctype html><html><head><title>Chewy Cookies</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@graph":[
			{"@type":["WebPage","FAQPage"],"mainEntity":[{"@id":"https://example.com/#q1"}]},
			{"@type":"Question","@id":"https://example.com/#q1","name":"Why chill?","acceptedAnswer":{"@type":"Answer","text":"Less spread."}},
			{
				"@type":"Recipe",
				"name":"Chewy Chocolate Chip Cookies",
				"description":"Soft and chewy homemade cookies.",
				"author":{"@type":"Person","name":"Sally McKenney"},
				"prepTime":"PT15M",
				"cookTime":"PT13M",
				"totalTime":"PT2H45M",
				"recipeYield":["16","16 cookies"],
				"recipeIngredient":["2 1/4 cups flour","1 tsp baking soda","2 cups chocolate chips"],
				"recipeInstructions":[
					{"@type":"HowToSection","name":"Dough","itemListElement":[
						{"@type":"HowToStep","text":"Whisk dry ingredients together."},
						{"@type":"HowToStep","text":"Fold in chocolate chips."}
					]}
				],
				"nutrition":{"@type":"NutritionInformation","calories":"210 kcal","proteinContent":"3 g"},
				"aggregateRating":{"@type":"AggregateRating","ratingValue":"4.7","reviewCount":"2147"},
				"url":"https://sallysbakingaddiction.com/chewy-chocolate-chip-cookies/"
			}
		]
	}</script></head><body><h1>Chewy Chocolate Chip Cookies</h1></body></html>`

	recRes := Round2RunHTML("schema_recipe_html", recipeHTML, "https://sallysbakingaddiction.com/chewy-chocolate-chip-cookies/", "")
	if recRes == nil || recRes.ExtractorID != "schema-recipe" {
		t.Fatalf("schema-recipe positive failed: %+v", recRes)
	}
	for _, want := range []string{"Sally McKenney", "15 min", "13 min", "2 hr 45 min", "2 1/4 cups flour", "Dough", "Whisk dry ingredients together.", "210 kcal", "4.7"} {
		if !strings.Contains(recRes.Markdown, want) {
			t.Fatalf("schema-recipe markdown missing %q:\n%s", want, recRes.Markdown)
		}
	}

	// 2. #235 schema-event (single event + multi-event cap at 50)
	singleEventHTML := `<!doctype html><html><head><title>Jazz Night</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"MusicEvent",
		"name":"Blue Note Jazz Night",
		"startDate":"2026-12-10T20:00:00-05:00",
		"endDate":"2026-12-10T23:00:00-05:00",
		"eventStatus":"https://schema.org/EventScheduled",
		"location":{"@type":"Place","name":"Main Hall","address":{"@type":"PostalAddress","streetAddress":"100 Main St","addressLocality":"Boston","addressRegion":"MA"}},
		"organizer":{"@type":"Organization","name":"Campus Arts"},
		"offers":{"@type":"Offer","price":"25","priceCurrency":"USD","url":"https://events.example.edu/tickets/1"},
		"url":"https://events.example.edu/jazz-night"
	}</script></head><body><h1>Blue Note Jazz Night</h1></body></html>`
	evRes := runSchemaHTMLMode(t, "schema_event_html", singleEventHTML, "https://events.example.edu/jazz-night", "")
	if evRes == nil || evRes.ExtractorID != "schema-event" {
		t.Fatalf("schema-event single failed: %+v", evRes)
	}
	for _, want := range []string{"Blue Note Jazz Night", "2026-12-10T20:00:00-05:00", "Main Hall", "Campus Arts", "25 USD", "EventScheduled"} {
		if !strings.Contains(evRes.Markdown, want) {
			t.Fatalf("schema-event markdown missing %q:\n%s", want, evRes.Markdown)
		}
	}

	// Multi-event cap at round2MaxRecords (55 input events -> Returned=50, Total=55, Truncated=true)
	var evObjs []string
	for i := 1; i <= 55; i++ {
		evObjs = append(evObjs, fmt.Sprintf(`{"@type":"Event","name":"Campus Talk %d","startDate":"2026-12-%02dT12:00:00Z","location":{"@type":"VirtualLocation","name":"Zoom","url":"https://events.example.edu/talk/%d"}}`, i, (i%28)+1, i))
	}
	multiEventHTML := `<!doctype html><html><head><title>Stanford Calendar</title><script type="application/ld+json">[` + strings.Join(evObjs, ",") + `]</script></head><body><h1>Calendar</h1></body></html>`
	mEvRes := runSchemaHTMLMode(t, "schema_event_html", multiEventHTML, "https://events.stanford.edu/", "")
	if mEvRes == nil || len(mEvRes.Records) != 50 || mEvRes.Total == nil || *mEvRes.Total != 55 || mEvRes.Truncated == nil || !*mEvRes.Truncated {
		t.Fatalf("schema-event multi-event cap failed: records=%d total=%v trunc=%v", len(mEvRes.Records), mEvRes.Total, mEvRes.Truncated)
	}

	// 3. #236 schema-localbusiness
	lbHTML := `<!doctype html><html><head><title>Apple Fifth Avenue</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"LocalBusiness",
		"name":"Apple Fifth Avenue",
		"telephone":"(212) 336-1440",
		"address":{"@type":"PostalAddress","streetAddress":"767 Fifth Avenue","addressLocality":"New York","addressRegion":"NY","postalCode":"10153"},
		"geo":{"@type":"GeoCoordinates","latitude":40.76383,"longitude":-73.97296},
		"openingHoursSpecification":[{"@type":"OpeningHoursSpecification","dayOfWeek":["Monday","Tuesday"],"opens":"09:00","closes":"21:00"}],
		"priceRange":"$$$",
		"url":"https://www.apple.com/retail/fifthavenue/"
	}</script></head><body><h1>Apple Fifth Avenue</h1></body></html>`
	lbRes := runSchemaHTMLMode(t, "schema_localbusiness_html", lbHTML, "https://www.apple.com/retail/fifthavenue/", "")
	if lbRes == nil || lbRes.ExtractorID != "schema-localbusiness" {
		t.Fatalf("schema-localbusiness positive failed: %+v", lbRes)
	}
	for _, want := range []string{"767 Fifth Avenue", "(212) 336-1440", "40.76383, -73.97296", "09:00"} {
		if !strings.Contains(lbRes.Markdown, want) {
			t.Fatalf("schema-localbusiness missing %q:\n%s", want, lbRes.Markdown)
		}
	}

	// 4. #237 schema-vehicle (["Product","Car"], @id seller ref, and strict VIN validation)
	vehHTML := `<!doctype html><html><head><title>2022 Dodge Charger</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@graph":[
			{"@type":"AutoDealer","@id":"https://dealer.example.com/#seller","name":"Metro Auto"},
			{
				"@type":["Product","Car"],
				"name":"2022 Dodge Charger SXT",
				"vehicleIdentificationNumber":"2C3CDXBG0NH250138",
				"brand":{"@type":"Brand","name":"Dodge"},
				"model":"Charger",
				"vehicleModelDate":"2022",
				"mileageFromOdometer":{"@type":"QuantitativeValue","value":31500,"unitCode":"SMI"},
				"offers":{"@type":"Offer","price":"18220","priceCurrency":"USD","seller":{"@id":"https://dealer.example.com/#seller"}}
			}
		]
	}</script></head><body><h1>2022 Dodge Charger</h1></body></html>`
	vehRes := runSchemaHTMLMode(t, "schema_vehicle_html", vehHTML, "https://dealer.example.com/listings/charger-2022", "")
	if vehRes == nil || vehRes.ExtractorID != "schema-vehicle" {
		t.Fatalf("schema-vehicle positive failed: %+v", vehRes)
	}
	for _, want := range []string{"2C3CDXBG0NH250138", "Dodge", "Charger", "2022", "31500 mi", "18220 USD", "Metro Auto"} {
		if !strings.Contains(vehRes.Markdown, want) {
			t.Fatalf("schema-vehicle missing %q:\n%s", want, vehRes.Markdown)
		}
	}

	// 5. #238 schema-faq-howto (FAQPage @id graph resolution + HowTo HowToSection)
	faqHTML := `<!doctype html><html><head><title>Yoast FAQ</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@graph":[
			{"@type":["WebPage","FAQPage"],"name":"Yoast FAQ","mainEntity":[{"@id":"https://yoast.com/#q1"}]},
			{"@type":"Question","@id":"https://yoast.com/#q1","name":"Is JSON-LD supported?","acceptedAnswer":{"@type":"Answer","text":"Yes, natively."}}
		]
	}</script></head><body><h1>Yoast FAQ</h1></body></html>`
	faqRes := Wave3SchemaRunHTML("schema_faq_howto_html", faqHTML, "https://yoast.com/features/structured-data/faq-block/", "")
	if faqRes == nil || faqRes.ExtractorID != "schema-faq-howto" || !strings.Contains(faqRes.Markdown, "Is JSON-LD supported?") || !strings.Contains(faqRes.Markdown, "Yes, natively.") {
		t.Fatalf("schema-faq-howto FAQPage failed: %+v", faqRes)
	}

	howToHTML := `<!doctype html><html><head><title>How to Tie a Tie</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"HowTo",
		"name":"How to Tie a Tie",
		"totalTime":"PT5M",
		"supply":[{"@type":"HowToSupply","name":"Necktie"}],
		"tool":[{"@type":"HowToTool","name":"Mirror"}],
		"step":[
			{"@type":"HowToSection","name":"Four-in-Hand","itemListElement":[
				{"@type":"HowToStep","text":"Drape the tie around your neck."},
				{"@type":"HowToStep","text":"Cross the wide end over the narrow end."}
			]}
		]
	}</script></head><body><h1>How to Tie a Tie</h1></body></html>`
	htRes := Wave3SchemaRunHTML("schema_faq_howto_html", howToHTML, "https://www.wikihow.com/Tie-a-Tie", "")
	if htRes == nil || htRes.ExtractorID != "schema-faq-howto" {
		t.Fatalf("schema-faq-howto HowTo failed: %+v", htRes)
	}
	for _, want := range []string{"PT5M", "Necktie", "Mirror", "Four-in-Hand", "Drape the tie around your neck."} {
		if !strings.Contains(htRes.Markdown, want) {
			t.Fatalf("schema-faq-howto HowTo missing %q:\n%s", want, htRes.Markdown)
		}
	}
	if len(htRes.Records) != 2 || htRes.Records[0]["section"] != "Four-in-Hand" {
		t.Fatalf("schema-faq-howto HowTo records unexpected: %+v", htRes.Records)
	}

	// 6. #239 schema-dataset
	dsHTML := `<!doctype html><html><head><title>NOAA GOES</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"Dataset",
		"name":"NOAA GOES 16-19",
		"description":"Geostationary weather satellite imagery.",
		"identifier":"noaa-goes",
		"license":"https://creativecommons.org/publicdomain/zero/1.0/",
		"creator":{"@type":"Organization","name":"NOAA"},
		"temporalCoverage":"2017-05-24/..",
		"spatialCoverage":"North America",
		"distribution":[{"@type":"DataDownload","name":"GOES-19 Bucket","contentUrl":"https://noaa-goes19.s3.amazonaws.com/index.html","encodingFormat":"application/x-netcdf","contentSize":"1.2 TB"}]
	}</script></head><body><h1>NOAA GOES</h1></body></html>`
	dsRes := runSchemaHTMLMode(t, "schema_dataset_html", dsHTML, "https://registry.opendata.aws/noaa-goes/", "")
	if dsRes == nil || dsRes.ExtractorID != "schema-dataset" {
		t.Fatalf("schema-dataset positive failed: %+v", dsRes)
	}
	for _, want := range []string{"NOAA", "noaa-goes", "2017-05-24/..", "North America", "application/x-netcdf", "1.2 TB"} {
		if !strings.Contains(dsRes.Markdown, want) {
			t.Fatalf("schema-dataset missing %q:\n%s", want, dsRes.Markdown)
		}
	}

	// 7. #240 schema-software-app
	swHTML := `<!doctype html><html><head><title>VS Code</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"SoftwareApplication",
		"name":"Visual Studio Code",
		"softwareVersion":"1.148",
		"operatingSystem":"Mac, Linux, Windows",
		"applicationCategory":"DeveloperApplication",
		"offers":{"@type":"Offer","price":"0","priceCurrency":"USD"},
		"aggregateRating":{"@type":"AggregateRating","ratingValue":"4.8","ratingCount":"4200"},
		"author":{"@type":"Organization","name":"Microsoft"},
		"downloadUrl":"https://code.visualstudio.com/download"
	}</script></head><body><h1>Visual Studio Code</h1></body></html>`
	swRes := Wave3SchemaRunHTML("schema_software_app_html", swHTML, "https://code.visualstudio.com/", "")
	if swRes == nil || swRes.ExtractorID != "schema-software-app" {
		t.Fatalf("schema-software-app positive failed: %+v", swRes)
	}
	for _, want := range []string{"1.148", "Mac, Linux, Windows", "DeveloperApplication", "0 USD", "4.8 / 5 (4200 reviews)", "Microsoft", "https://code.visualstudio.com/download"} {
		if !strings.Contains(swRes.Markdown, want) {
			t.Fatalf("schema-software-app missing %q:\n%s", want, swRes.Markdown)
		}
	}

	// 8. #241 schema-medical (MedicalWebPage + Drug)
	medHTML := `<!doctype html><html><head><title>Asthma</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"MedicalWebPage",
		"name":"Asthma",
		"description":"Chronic inflammatory disease of the airways.",
		"medicalSpecialty":"Pulmonology",
		"signOrSymptom":[{"@type":"MedicalSymptom","name":"Wheezing"}],
		"possibleTreatment":"Inhaled corticosteroids",
		"dateModified":"2026-03-30"
	}</script></head><body><h1>Asthma</h1></body></html>`
	medRes := runSchemaHTMLMode(t, "schema_medical_html", medHTML, "https://my.clevelandclinic.org/health/diseases/6424-asthma", "")
	if medRes == nil || medRes.ExtractorID != "schema-medical" {
		t.Fatalf("schema-medical positive failed: %+v", medRes)
	}
	for _, want := range []string{"Pulmonology", "Wheezing", "Inhaled corticosteroids", "2026-03-30"} {
		if !strings.Contains(medRes.Markdown, want) {
			t.Fatalf("schema-medical missing %q:\n%s", want, medRes.Markdown)
		}
	}

	drugHTML := `<!doctype html><html><head><title>Albuterol</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"Drug",
		"name":"Albuterol Sulfate",
		"nonProprietaryName":"albuterol",
		"activeIngredient":"Albuterol sulfate",
		"dosageForm":"Aerosol, metered"
	}</script></head><body><h1>Albuterol</h1></body></html>`
	drugRes := runSchemaHTMLMode(t, "schema_medical_html", drugHTML, "https://med.example.org/drugs/albuterol", "")
	if drugRes == nil || !strings.Contains(drugRes.Markdown, "Albuterol sulfate") || !strings.Contains(drugRes.Markdown, "Aerosol, metered") {
		t.Fatalf("schema-medical Drug failed: %+v", drugRes)
	}
}

func TestWave3SchemaAlphabeticalPrecedenceAndYields(t *testing.T) {
	// 1. schema-faq-howto (`f` < `r`) MUST yield when @graph contains Recipe, Product, JobPosting, Course, SoftwareApplication, MedicalWebPage, MedicalCondition
	sallyShape := `<!doctype html><html><head><title>Cookies</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@graph":[
			{"@type":["WebPage","FAQPage"],"mainEntity":[{"@type":"Question","name":"Q1?","acceptedAnswer":{"@type":"Answer","text":"A1."}}]},
			{"@type":"Recipe","name":"Chocolate Chip Cookies","recipeIngredient":["Flour"]}
		]
	}</script></head><body><h1>Cookies</h1></body></html>`
	if got := Wave3SchemaRunHTML("schema_faq_howto_html", sallyShape, "https://sallysbakingaddiction.com/cookies/", ""); got != nil {
		t.Fatalf("schema-faq-howto MUST yield on Recipe @graph, got %+v", got)
	}
	if got := Round2RunHTML("schema_recipe_html", sallyShape, "https://sallysbakingaddiction.com/cookies/", ""); got == nil || got.ExtractorID != "schema-recipe" {
		t.Fatalf("schema-recipe must claim Recipe after schema-faq-howto yields, got %+v", got)
	}

	for _, blockingType := range []string{"Product", "JobPosting", "Course", "SoftwareApplication", "MedicalWebPage", "MedicalCondition"} {
		html := fmt.Sprintf(`<!doctype html><html><head><title>Page</title><script type="application/ld+json">{"@graph":[{"@type":"FAQPage","mainEntity":[{"@type":"Question","name":"Q?","acceptedAnswer":{"@type":"Answer","text":"A."}}]},{"@type":%q,"name":"Entity"}]}</script></head><body><h1>Page</h1></body></html>`, blockingType)
		if got := Wave3SchemaRunHTML("schema_faq_howto_html", html, "https://example.com/page", ""); got != nil {
			t.Fatalf("schema-faq-howto MUST yield when %s is in @graph, got %+v", blockingType, got)
		}
	}

	// 2. schema-localbusiness MUST yield on Product, ProductGroup, Recipe, Event, Car, Vehicle, and commerce markers
	for _, blockingType := range []string{"Product", "ProductGroup", "Recipe", "Event", "Car", "Vehicle", "MedicalClinic"} {
		html := fmt.Sprintf(`<!doctype html><html><head><title>Store</title><script type="application/ld+json">{"@graph":[{"@type":"LocalBusiness","name":"Shop","telephone":"555-0100"},{"@type":%q,"name":"Item"}]}</script></head><body><h1>Shop</h1></body></html>`, blockingType)
		if got := runSchemaHTMLMode(t, "schema_localbusiness_html", html, "https://shop.example.com/item", ""); got != nil {
			t.Fatalf("schema-localbusiness MUST yield when %s is present, got %+v", blockingType, got)
		}
	}
	for _, marker := range []string{"Shopify.shop = 'demo.myshopify.com';", `<link rel="stylesheet" href="/wp-content/plugins/woocommerce-blocks/style.css">`, `<!-- Squarespace -->`, `https://static.wixstatic.com/media/1.png`} {
		html := fmt.Sprintf(`<!doctype html><html><head><title>Store</title><script>%s</script><script type="application/ld+json">{"@type":"LocalBusiness","name":"Shop","telephone":"555-0100"}</script></head><body><h1>Shop</h1></body></html>`, marker)
		if got := runSchemaHTMLMode(t, "schema_localbusiness_html", html, "https://shop.example.com/", ""); got != nil {
			t.Fatalf("schema-localbusiness MUST yield on commerce marker %q, got %+v", marker, got)
		}
	}
	// Missing all of address/telephone/openingHours/geo -> yield
	minimalLB := `<!doctype html><html><head><title>Name Only</title><script type="application/ld+json">{"@type":"LocalBusiness","name":"Name Only Inc"}</script></head><body><h1>Name Only</h1></body></html>`
	if got := runSchemaHTMLMode(t, "schema_localbusiness_html", minimalLB, "https://example.com/", ""); got != nil {
		t.Fatalf("schema-localbusiness MUST yield without address/telephone/hours/geo, got %+v", got)
	}

	// 3. schema-recipe yields on Product without Recipe
	productOnly := `<!doctype html><html><head><title>Mug</title><script type="application/ld+json">{"@type":"Product","name":"Coffee Mug","offers":{"@type":"Offer","price":"14.99","priceCurrency":"USD"}}</script></head><body><h1>Mug</h1></body></html>`
	if got := Round2RunHTML("schema_recipe_html", productOnly, "https://shop.example.com/products/mug", ""); got != nil {
		t.Fatalf("schema-recipe MUST yield on Product without Recipe, got %+v", got)
	}

	// 4. schema-medical yields when Product is present
	medProduct := `<!doctype html><html><head><title>Supplement</title><script type="application/ld+json">{"@graph":[{"@type":"MedicalWebPage","name":"Vitamin D"},{"@type":"Product","name":"Vitamin D3 Gummies"}]}</script></head><body><h1>Vitamin D3</h1></body></html>`
	if got := runSchemaHTMLMode(t, "schema_medical_html", medProduct, "https://shop.example.com/products/vitd", ""); got != nil {
		t.Fatalf("schema-medical MUST yield when Product is present, got %+v", got)
	}

	// 5. schema-event excludes eventbrite/meetup/lu.ma/luma/ticketmaster/runsignup
	evHTML := `<!doctype html><html><head><title>Concert</title><script type="application/ld+json">{"@type":"Event","name":"Concert","startDate":"2026-12-20T20:00:00Z"}</script></head><body><h1>Concert</h1></body></html>`
	for _, host := range []string{"eventbrite.com", "www.meetup.com", "lu.ma", "luma.com", "www.ticketmaster.com", "runsignup.com"} {
		if got := runSchemaHTMLMode(t, "schema_event_html", evHTML, "https://"+host+"/e/123", ""); got != nil {
			t.Fatalf("schema-event MUST exclude host %s, got %+v", host, got)
		}
	}

	// 6. schema-vehicle strict 17-char VIN validation excluding I, O, Q
	for _, badVIN := range []string{
		"1HGCM82633A00435",   // 16 chars
		"1HGCM82633A0043521", // 18 chars
		"1HGCM826I3A004352",  // contains I
		"1HGCM826O3A004352",  // contains O
		"1HGCM826Q3A004352",  // contains Q
	} {
		html := fmt.Sprintf(`<!doctype html><html><head><title>2023 Honda Civic</title><script type="application/ld+json">{"@type":"Car","name":"2023 Honda Civic","vehicleIdentificationNumber":%q,"brand":"Honda","model":"Civic","vehicleModelDate":"2023"}</script></head><body><h1>2023 Honda Civic</h1></body></html>`, badVIN)
		res := runSchemaHTMLMode(t, "schema_vehicle_html", html, "https://cars.example.com/civic", "")
		if res == nil {
			t.Fatalf("expected vehicle extraction without invalid VIN %q, got nil", badVIN)
		}
		if strings.Contains(res.Markdown, badVIN) {
			t.Fatalf("invalid VIN %q MUST NEVER be emitted in Markdown:\n%s", badVIN, res.Markdown)
		}
		if _, hasVIN := res.Records[0]["vin"]; hasVIN {
			t.Fatalf("invalid VIN %q MUST NEVER be emitted in Records: %+v", badVIN, res.Records[0])
		}
	}
}

func TestWave3SchemaManifestRouteExecution(t *testing.T) {
	// Verify explicit manifest dispatch through ExtractHTMLOnManifest (including excludeHosts on schema-event)
	eventManifest := &DeclarativeAdapterManifest{
		ID:              "schema-event",
		Name:            "Schema.org Event & Festival",
		Category:        "commerce-social",
		Description:     "Universal Schema.org Event extractor.",
		Domains:         []string{"events.stanford.edu"},
		UniversalEngine: true,
		AuthMode:        "html",
		ExampleURLs:     []string{"https://events.stanford.edu/"},
		HTMLRoutes: []DeclarativeHTMLRouteSpec{
			{
				ID:   "schema-event",
				Mode: "schema_event_html",
				Match: DeclarativeMatchSpec{
					ExcludeHosts: []string{"eventbrite.com", "www.eventbrite.com", "meetup.com", "lu.ma", "luma.com", "ticketmaster.com", "runsignup.com"},
				},
			},
		},
	}
	evHTML := `<!doctype html><html><head><title>Stanford Talk</title><script type="application/ld+json">{"@type":"Event","name":"AI Symposium","startDate":"2026-12-15T10:00:00Z"}</script></head><body><h1>AI Symposium</h1></body></html>`
	out, ok := ExtractHTMLOnManifest(eventManifest, evHTML, "https://events.stanford.edu/", "", nil)
	if !ok || out == nil || out.ExtractorID != "schema-event" {
		t.Fatalf("ExtractHTMLOnManifest failed for schema-event: ok=%v out=%+v", ok, out)
	}
	if _, excludedOK := ExtractHTMLOnManifest(eventManifest, evHTML, "https://www.eventbrite.com/e/123", "", nil); excludedOK {
		t.Fatalf("ExtractHTMLOnManifest must exclude eventbrite.com")
	}
}

// runSchemaHTMLMode runs a schema.org HTML mode through the mode registry, so a mode keeps the same checks whether Go
// or its adapter's DSL v2 spec formats it.
func runSchemaHTMLMode(t *testing.T, mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	t.Helper()
	run := getExternalHTMLModeLazy(mode)
	if run == nil {
		t.Fatalf("HTML mode %q is not registered", mode)
	}
	return run(rawHTML, baseURL, nil, extractorID)
}

func TestWave3SchemaNegativeShellsAndSafety(t *testing.T) {
	modes := []string{
		"schema_vehicle_html",
		"schema_faq_howto_html",
		"schema_dataset_html",
		"schema_software_app_html",
		"schema_medical_html",
	}
	negShells := []struct {
		name           string
		status         int
		url            string
		html           string
		checkStateFull bool
	}{
		{"http-404", 404, "https://example.com/item", `<!doctype html><html><head><title>404 Page Not Found</title><script type="application/ld+json">{"@type":"Recipe","name":"Cookie"}</script></head><body><h1>Not Found</h1></body></html>`, true},
		{"error-redirect", 200, "https://example.com/error", `<!doctype html><html><head><title>Site</title><script type="application/ld+json">{"@type":"Event","name":"Talk","startDate":"2026-12-01"}</script></head><body><h1>Error</h1></body></html>`, true},
		{"maintenance", 503, "https://example.com/item", `<!doctype html><html><head><title>503 Service Unavailable</title></head><body><h1>Scheduled Maintenance</h1><p>Site is down for maintenance. Please check back soon.</p></body></html>`, true},
		{"empty-spa", 200, "https://example.com/item", `<!doctype html><html><head><title>Loading...</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`, true},
		{"cf-challenge", 403, "https://example.com/item", `<!doctype html><html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`, true},
		{"anubis-pow", 200, "https://example.com/item", `<!doctype html><html><head><title>Making sure you're not a bot!</title><script type="application/ld+json">{"@type":"Dataset","name":"X"}</script></head><body><p>Making sure you're not a bot!</p></body></html>`, false},
	}

	for _, m := range modes {
		for _, ns := range negShells {
			if res := runSchemaHTMLMode(t, m, ns.html, ns.url, ""); res != nil {
				t.Fatalf("mode %s negative %s returned non-nil: %+v", m, ns.name, res)
			}
			if ns.checkStateFull {
				cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
					Status:   ns.status,
					URL:      "https://example.com/item",
					FinalURL: ns.url,
					RawHTML:  ns.html,
					Markdown: "",
				})
				if cs.State == "active" {
					t.Fatalf("negative shell %s must never classify as active", ns.name)
				}
			}
		}
	}

	// XSS / unsafe URL sanitization check (JSON-escaped <script> tag inside HTML <script type="application/ld+json">)
	xssHTML := `<!doctype html><html><head><title>Dataset</title><script type="application/ld+json">{
		"@type":"Dataset",
		"name":"Test \u003cscript\u003ealert(1)\u003c/script\u003e Dataset",
		"description":"Safe \u003cimg src=x onerror=alert(1)\u003e summary.",
		"distribution":[
			{"@type":"DataDownload","name":"Evil","contentUrl":"http://127.0.0.1/secret.csv"},
			{"@type":"DataDownload","name":"Good","contentUrl":"https://data.example.org/ok.csv"}
		]
	}</script></head><body><h1>Dataset</h1></body></html>`
	xssRes := runSchemaHTMLMode(t, "schema_dataset_html", xssHTML, "https://data.example.org/ds", "")
	if xssRes == nil {
		t.Fatalf("expected sanitized dataset result")
	}
	if strings.Contains(xssRes.Markdown, "<script>") || strings.Contains(xssRes.Markdown, "127.0.0.1") || strings.Contains(xssRes.Markdown, "onerror=") {
		t.Fatalf("unsafe markup/SSRF URL leaked into Markdown:\n%s", xssRes.Markdown)
	}
	if len(xssRes.Links) != 1 || xssRes.Links[0] != "https://data.example.org/ok.csv" {
		t.Fatalf("expected only safe https link, got %+v", xssRes.Links)
	}
}

func TestWave3SchemaRemediationPreemptionGuards(t *testing.T) {
	// Finding 6: schema-localbusiness MUST yield when Menu/MenuSection/MenuItem or hasMenu object is present
	restHasMenu := `<!doctype html><html><head><title>Bistro Foo</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@type":"Restaurant",
		"name":"Bistro Foo",
		"telephone":"555-0101",
		"address":{"@type":"PostalAddress","streetAddress":"10 Oak St"},
		"hasMenu":{"@type":"Menu","name":"Dinner","hasMenuSection":[{"@type":"MenuSection","name":"Mains","hasMenuItem":[{"@type":"MenuItem","name":"Steak Frites"}]}]}
	}</script></head><body><h1>Bistro Foo</h1></body></html>`
	if got := runSchemaHTMLMode(t, "schema_localbusiness_html", restHasMenu, "https://bistrofoo.example.com/menu", ""); got != nil {
		t.Fatalf("schema-localbusiness MUST yield on Restaurant+hasMenu, got %+v", got)
	}
	if menuOut := Wave3PropRestIRRunHTML("schema_menu_html", restHasMenu, "https://bistrofoo.example.com/menu", ""); menuOut == nil || menuOut.ExtractorID != "schema-menu" {
		t.Fatalf("schema-menu must extract Restaurant+hasMenu, got %+v", menuOut)
	}

	restGraphMenu := `<!doctype html><html><head><title>Bistro Bar</title><script type="application/ld+json">{
		"@context":"https://schema.org",
		"@graph":[
			{"@type":"Restaurant","name":"Bistro Bar","telephone":"555-0202","address":{"@type":"PostalAddress","streetAddress":"20 Pine St"}},
			{"@type":"Menu","name":"Lunch Menu","hasMenuSection":[{"@type":"MenuSection","name":"Salads","hasMenuItem":[{"@type":"MenuItem","name":"Caesar Salad"}]}]}
		]
	}</script></head><body><h1>Bistro Bar</h1></body></html>`
	if got := runSchemaHTMLMode(t, "schema_localbusiness_html", restGraphMenu, "https://bistrobar.example.com/menu", ""); got != nil {
		t.Fatalf("schema-localbusiness MUST yield on @graph Restaurant+Menu, got %+v", got)
	}

	// Plain Restaurant with string hasMenu URL (no Menu items) should still resolve to schema-localbusiness
	restLinkMenu := `<!doctype html><html><head><title>Cafe</title><script type="application/ld+json">{"@type":"Restaurant","name":"Corner Cafe","telephone":"555-0303","hasMenu":"https://cafe.example.com/menu"}</script></head><body><h1>Corner Cafe</h1></body></html>`
	if got := runSchemaHTMLMode(t, "schema_localbusiness_html", restLinkMenu, "https://cafe.example.com/", ""); got == nil || got.ExtractorID != "schema-localbusiness" {
		t.Fatalf("Restaurant with string hasMenu URL should still resolve to schema-localbusiness, got %+v", got)
	}

	// Finding 7: schema-dataset, schema-software-app, schema-vehicle MUST yield on Product/ProductGroup or commerce platform markers
	shopifyGraph := func(extraNode string) string {
		return fmt.Sprintf(`<!doctype html><html><head><title>Store</title><script>Shopify.shop = "demo.myshopify.com";</script><script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"Product","name":"Item","offers":{"@type":"Offer","price":"19.00","priceCurrency":"USD"}},%s]}</script></head><body><h1>Item</h1></body></html>`, extraNode)
	}
	if got := runSchemaHTMLMode(t, "schema_dataset_html", shopifyGraph(`{"@type":"Dataset","name":"Size Chart Dataset"}`), "https://demo.example.com/products/shirt", ""); got != nil {
		t.Fatalf("schema-dataset MUST yield on Product + Shopify.shop, got %+v", got)
	}
	if got := Wave3SchemaRunHTML("schema_software_app_html", shopifyGraph(`{"@type":"SoftwareApplication","name":"Store App"}`), "https://demo.example.com/products/app", ""); got != nil {
		t.Fatalf("schema-software-app MUST yield on Product + Shopify.shop, got %+v", got)
	}
	if got := runSchemaHTMLMode(t, "schema_vehicle_html", shopifyGraph(`{"@type":"Vehicle","name":"Roof Rack Fitment","vehicleIdentificationNumber":"1HGCM82633A004352"}`), "https://demo.example.com/products/rack", ""); got != nil {
		t.Fatalf("schema-vehicle MUST yield on Product + Shopify.shop, got %+v", got)
	}
	// Separate Product + Vehicle without Shopify markers MUST also yield
	separateProdVeh := `<!doctype html><html><head><title>Roof Rack</title><script type="application/ld+json">{"@graph":[{"@type":"Product","name":"Roof Rack"},{"@type":"Car","name":"2024 Honda CR-V"}]}</script></head><body><h1>Roof Rack</h1></body></html>`
	if got := runSchemaHTMLMode(t, "schema_vehicle_html", separateProdVeh, "https://accessories.example.com/rack", ""); got != nil {
		t.Fatalf("schema-vehicle MUST yield when separate Product node lacks Car/Vehicle type, got %+v", got)
	}
	// Dealership VDP with @type: ["Product","Car"] and NO Shopify/Woo markers MUST STILL WORK
	dealerVDP := `<!doctype html><html><head><title>2024 Honda Accord</title><script type="application/ld+json">{"@type":["Product","Car"],"name":"2024 Honda Accord EX","vehicleIdentificationNumber":"1HGCV1F30RA000123","brand":"Honda","model":"Accord","vehicleModelDate":"2024"}</script></head><body><h1>2024 Honda Accord</h1></body></html>`
	if got := Wave3SchemaRunHTML("schema_software_app_html", dealerVDP, "https://www.hondaofseattle.com/inventory/new-2024-honda-accord", ""); got != nil {
		t.Fatalf("dealership VDP must not match schema-software-app, got %+v", got)
	}
	if got := runSchemaHTMLMode(t, "schema_vehicle_html", dealerVDP, "https://www.hondaofseattle.com/inventory/new-2024-honda-accord", ""); got == nil || got.ExtractorID != "schema-vehicle" {
		t.Fatalf("dealership VDP with @type: ['Product','Car'] must resolve to schema-vehicle, got %+v", got)
	}
}

func readSoftwareAppFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "software_app", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(raw)
}

func TestWave3SchemaSoftwareAppSiteWideJSONLDYieldsToArticle(t *testing.T) {
	// (a) Docs subpage with site-root SoftwareApplication JSON-LD and substantial <main>/<article> prose -> yield to article extraction.
	docsHTML := readSoftwareAppFixture(t, "docs_subpage_site_root_jsonld.html")
	docsURL := "https://northstar-mesh.example/docs/routing-policies"
	if got := Wave3SchemaRunHTML("schema_software_app_html", docsHTML, docsURL, ""); got != nil {
		t.Fatalf("(a) expected schema_software_app_html to yield nil on docs subpage, got %+v", got)
	}
	articleDoc := ExtractHTMLDocumentFull(docsHTML, FullExtractOptions{BaseURL: docsURL, OnlyMainContent: true, IncludeImages: true})
	for _, want := range []string{
		"# Adaptive Routing Policies",
		"## Weighted Failover",
		"## Circuit Breakers",
		"## Observability and Canary Metrics",
	} {
		if !strings.Contains(articleDoc.Markdown, want) {
			t.Fatalf("(a) article markdown missing %q:\n%s", want, articleDoc.Markdown)
		}
	}
	if strings.Contains(articleDoc.Markdown, "Schema Type") {
		t.Fatalf("(a) article markdown must not render an app card:\n%s", articleDoc.Markdown)
	}
	if words := countWordsSchemaGo(articleDoc.Markdown); words < 240 {
		t.Fatalf("(a) expected >= 240 article words, got %d", words)
	}

	// Verify @id-only site-root and other-URL variants on the same content page also yield.
	atIDRootHTML := strings.Replace(docsHTML, `"url": "https://northstar-mesh.example/",`, `"@id": "https://northstar-mesh.example/#software",`, 1)
	if got := Wave3SchemaRunHTML("schema_software_app_html", atIDRootHTML, docsURL, ""); got != nil {
		t.Fatalf("(a/@id) expected yield when @id resolves to site root, got %+v", got)
	}
	otherURLHTML := strings.Replace(docsHTML, `"url": "https://northstar-mesh.example/",`, `"url": "https://github.com/northstar/mesh",`, 1)
	if got := Wave3SchemaRunHTML("schema_software_app_html", otherURLHTML, docsURL, ""); got != nil {
		t.Fatalf("(a/other-url) expected yield when url resolves to another URL, got %+v", got)
	}

	// (b) Site's home page with the same SoftwareApplication block and little prose -> keep app card.
	homeHTML := readSoftwareAppFixture(t, "homepage_site_root_jsonld.html")
	homeRes := Wave3SchemaRunHTML("schema_software_app_html", homeHTML, "https://northstar-mesh.example/", "")
	if homeRes == nil || homeRes.ExtractorID != "schema-software-app" {
		t.Fatalf("(b) expected schema-software-app card on homepage, got %+v", homeRes)
	}
	for _, want := range []string{"# Northstar Mesh", "- **Schema Type**: SoftwareApplication", "- **Version**: `4.2.0`"} {
		if !strings.Contains(homeRes.Markdown, want) {
			t.Fatalf("(b) homepage app card missing %q:\n%s", want, homeRes.Markdown)
		}
	}

	// (c) Dedicated app page whose JSON-LD url equals the page URL (even with >200 words of prose) -> keep app card.
	appPageHTML := readSoftwareAppFixture(t, "app_page_matching_url_jsonld.html")
	appPageURL := "https://catalog.northstar-mesh.example/apps/packet-inspector"
	appRes := Wave3SchemaRunHTML("schema_software_app_html", appPageHTML, appPageURL, "")
	if appRes == nil || appRes.ExtractorID != "schema-software-app" {
		t.Fatalf("(c) expected schema-software-app card when JSON-LD url matches page URL, got %+v", appRes)
	}
	for _, want := range []string{"# Packet Inspector", "- **Version**: `1.9.3`", "- **Publisher**: Northstar Labs", "4.9 / 5 (310 reviews)"} {
		if !strings.Contains(appRes.Markdown, want) {
			t.Fatalf("(c) app page card missing %q:\n%s", want, appRes.Markdown)
		}
	}

	// (d) Short deep download/splash page (< 200 words in <main>) with site-root JSON-LD -> keep app card so thin
	// download splash pages (e.g. /download/linux or /en-US/firefox/new/) retain structured app metadata.
	shortDeepHTML := readSoftwareAppFixture(t, "short_deep_download_page.html")
	shortRes := Wave3SchemaRunHTML("schema_software_app_html", shortDeepHTML, "https://northstar-mesh.example/download/linux", "")
	if shortRes == nil || shortRes.ExtractorID != "schema-software-app" {
		t.Fatalf("(d) expected short deep download page (< threshold) to retain schema-software-app card, got %+v", shortRes)
	}
	if !strings.Contains(shortRes.Markdown, "northstar-4.2.0-linux-amd64.tar.gz") {
		t.Fatalf("(d) short deep page card missing download URL:\n%s", shortRes.Markdown)
	}

	// Real-world saved copy of https://edgefetch.dev/concepts/search/ (captured before site head fix):
	// Before fix: Wave3SchemaRunHTML matched schema-software-app and returned a ~46-55 word card.
	// After fix: Wave3SchemaRunHTML yields nil and ExtractHTMLDocumentFull returns the full ~1,400+ word article.
	efSearchHTML := readSoftwareAppFixture(t, "edgefetch_concepts_search.html")
	efSearchURL := "https://edgefetch.dev/concepts/search/"
	if got := Wave3SchemaRunHTML("schema_software_app_html", efSearchHTML, efSearchURL, ""); got != nil {
		t.Fatalf("saved edgefetch.dev/concepts/search/ HTML must yield nil from schema_software_app_html, got %+v", got)
	}
	efArticle := ExtractHTMLDocumentFull(efSearchHTML, FullExtractOptions{BaseURL: efSearchURL, OnlyMainContent: true, IncludeImages: true})
	efWords := countWordsSchemaGo(efArticle.Markdown)
	t.Logf("edgefetch.dev/concepts/search/ saved HTML: after fix words=%d chars=%d (before fix: ~55 words)", efWords, len(efArticle.Markdown))
	if efWords < 650 {
		t.Fatalf("expected full search docs article (>= 650 words), got %d words", efWords)
	}
	for _, want := range []string{
		"# How search works",
		"## Providers are YAML manifests",
		"## How a search runs",
		"## Measured accuracy",
		"## Compared with open-source search gateways",
	} {
		if !strings.Contains(efArticle.Markdown, want) {
			t.Fatalf("saved edgefetch.dev/concepts/search/ article missing %q", want)
		}
	}
}

// TestWave3SchemaSoftwareAppHomepageKeepsMainBody pins v2.8.44 live-bench finding #6: the edgefetch.dev homepage
// (site-root SoftwareApplication JSON-LD, ~500 words of landing-page prose) collapsed to a 55-word app card. The
// card must keep the page's main body alongside the structured fields and render each structured bullet once.
func TestWave3SchemaSoftwareAppHomepageKeepsMainBody(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("adapters", "developer", "schema-software-app", "fixtures", "edgefetch-dev.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx struct {
		InputURL    string `json:"inputUrl"`
		MockPayload string `json:"mockPayload"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	res := Wave3SchemaRunHTML("schema_software_app_html", fx.MockPayload, fx.InputURL, "")
	if res == nil || res.ExtractorID != "schema-software-app" {
		t.Fatalf("expected schema-software-app card on edgefetch.dev homepage, got %+v", res)
	}
	for _, want := range []string{
		"# EdgeFetch",
		"- **Schema Type**: SoftwareApplication",
		"- **Category**: DeveloperApplication",
		"- **Operating System**: Linux, macOS, Windows",
		"491",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("homepage markdown missing %q:\n%s", want, res.Markdown)
		}
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(res.Markdown, "\n") {
		if !strings.HasPrefix(line, "- **") {
			continue
		}
		label := line[:strings.Index(line[4:], "**")+6]
		if seen[label] {
			t.Fatalf("duplicate bullet %q in:\n%s", label, res.Markdown)
		}
		seen[label] = true
	}
	if strings.Count(res.Markdown, "# EdgeFetch\n") != 1 {
		t.Fatalf("expected a single H1 title:\n%s", res.Markdown)
	}
	if words := countWordsSchemaGo(res.Markdown); words < 250 {
		t.Fatalf("expected homepage main body kept (>= 250 words), got %d:\n%s", words, res.Markdown)
	}

	doc := ExtractHTMLDocumentFull(fx.MockPayload, FullExtractOptions{BaseURL: fx.InputURL, OnlyMainContent: true})
	if doc.ExtractorID != "schema-software-app" || doc.WordCount < 250 || !strings.Contains(doc.Markdown, "491") {
		t.Fatalf("full extraction: extractor=%q words=%d has491=%v", doc.ExtractorID, doc.WordCount, strings.Contains(doc.Markdown, "491"))
	}
}

func TestWave3SchemaDedupeBullets(t *testing.T) {
	got := wave3SchemaDedupeBullets([]string{
		"- **Category**: DeveloperApplication",
		"- **Operating System**: Linux",
		"- **Category**: DeveloperApplication",
		"- **Operating System**: Linux, macOS",
		"- **Version**: `1.0`",
	})
	want := []string{"- **Category**: DeveloperApplication", "- **Operating System**: Linux", "- **Version**: `1.0`"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("dedupe = %q, want %q", got, want)
	}
}
