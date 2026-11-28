package extract

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWave2bCyclingHostPoliciesAndStrictRobots(t *testing.T) {
	cases := []struct {
		url           string
		minInterval   int
		maxConcurrent int
		strictRobots  bool
	}{
		{"https://www.rei.com/product/230456/co-op-cycles-adv-22-bike", 5000, 1, true},
		{"https://www.backcountry.com/santa-cruz-bicycles-hightower", 5000, 1, true},
		{"https://www.competitivecyclist.com/cervelo-caledonia-105", 5000, 1, true},
		{"https://www.specialized.com/us/en/s-works-tarmac-sl9/p/4293533", 2000, 0, true},
		{"https://www.mtbproject.com/trail/7002153/betasso-preserve", 60000, 1, true},
		{"https://www.trailforks.com/trails/betasso-preserve-canyon-loop/", 1000, 0, true},
	}
	for _, tc := range cases {
		pol := ResolveAdapterPolicyForURL(tc.url)
		if pol.MinIntervalMs < tc.minInterval {
			t.Fatalf("%s: expected MinIntervalMs >= %d, got %d", tc.url, tc.minInterval, pol.MinIntervalMs)
		}
		if pol.MaxConcurrent != tc.maxConcurrent {
			t.Fatalf("%s: expected MaxConcurrent=%d, got %d", tc.url, tc.maxConcurrent, pol.MaxConcurrent)
		}
		if pol.StrictRobots != tc.strictRobots {
			t.Fatalf("%s: expected StrictRobots=%v, got %v", tc.url, tc.strictRobots, pol.StrictRobots)
		}
	}
}

func TestWave2bCyclingBikeIndexJSONAndHTML(t *testing.T) {
	// 1. Single bike twin resolution
	match, ok := ResolveDeclarativeTwinWithOptions("https://bikeindex.org/bikes/3550041", DeclarativeResolveOptions{})
	if !ok || match == nil || match.ID != "bike-index" {
		t.Fatalf("expected bike-index twin match, got ok=%v match=%+v", ok, match)
	}
	if match.FetchURL != "https://bikeindex.org/api/v3/bikes/3550041" {
		t.Fatalf("unexpected bike-index FetchURL: %q", match.FetchURL)
	}

	// 2. Search array capped at <= 25 records with cursor
	var items []string
	for i := 1; i <= 30; i++ {
		items = append(items, fmt.Sprintf(`{"id":%d,"title":"Bike %d","serial":"SER%03d","manufacturer_name":"Trek","frame_model":"Domane","year":2024,"stolen":true,"date_stolen":1710460800,"stolen_location":"Madison, WI"}`, i, i, i))
	}
	searchJSON := `{"bikes":[` + strings.Join(items, ",") + `]}`
	doc, ok := FormatWave2aJSONPublic("bike_index_json", []byte(searchJSON), "https://bikeindex.org/api/v3/search?page=1&per_page=30&query=domane", nil)
	if !ok || doc == nil {
		t.Fatalf("bike_index_json search failed")
	}
	if len(doc.Records) != 25 || doc.Total == nil || *doc.Total != 30 || doc.Truncated == nil || !*doc.Truncated || doc.NextCursor == "" {
		t.Fatalf("expected capped 25/30 search records, got len=%d total=%v trunc=%v cursor=%q", len(doc.Records), doc.Total, doc.Truncated, doc.NextCursor)
	}
	if gotDate, _ := doc.Records[0]["dateStolen"].(string); !strings.HasPrefix(gotDate, "2024-03-15T") {
		t.Fatalf("expected ISO-8601 unix conversion, got %q", gotDate)
	}

	// 3. Reject JSON error payloads
	if _, errOK := FormatWave2aJSONPublic("bike_index_json", []byte(`{"error":"Not found"}`), "https://bikeindex.org/api/v3/bikes/999", nil); errOK {
		t.Fatalf("expected error payload to be rejected")
	}

	// 4. HTML fallback extraction
	bikeHTML := `<!doctype html><html><body><h1>2023 Specialized Tarmac SL7</h1><dl><dt>Serial</dt><dd>WSBC604123456T</dd><dt>Location</dt><dd>Boulder, CO</dd></dl></body></html>`
	htmlOut, hOK := ApplyDeclarativeHTMLExtractor(bikeHTML, "https://bikeindex.org/bikes/3550041", "", nil)
	if !hOK || htmlOut == nil || htmlOut.ExtractorID != "bike-index" || !strings.Contains(htmlOut.Markdown, "WSBC604123456T") {
		t.Fatalf("bike_index_html failed: ok=%v out=%+v", hOK, htmlOut)
	}
}

func TestWave2bCyclingSpecializedZeroJsonLdAndNegatives(t *testing.T) {
	specHTML := `<!doctype html><html><head><title>S-Works Tarmac SL9</title></head><body><main>
		<h1>S-Works Tarmac SL9 - SRAM RED AXS</h1>
		<div data-testid="pdp-pricing">$$13,999.99</div>
		<span data-testid="in-stock-attribute">In Stock</span>
		<section id="technical-specifications"><h4>Cockpit</h4><p>Handlebar: Roval Rapide Cockpit</p></section>
		<section id="geometry"><table><thead><tr><th>Measurement</th><th>54</th><th>56</th></tr></thead><tbody><tr><td>Stack</td><td>534</td><td>555</td></tr></tbody></table></section>
		<section id="manual-downloads"><a href="https://media.specialized.com/support/manual.pdf">User Manual</a></section>
	</main></body></html>`
	out, ok := ApplyDeclarativeHTMLExtractor(specHTML, "https://www.specialized.com/us/en/s-works-tarmac-sl9/p/4293533", "", nil)
	if !ok || out == nil || out.ExtractorID != "specialized" {
		t.Fatalf("specialized_html failed: ok=%v out=%+v", ok, out)
	}
	if !strings.Contains(out.Markdown, "13999.99 USD") || !strings.Contains(out.Markdown, "Roval Rapide Cockpit") || !strings.Contains(out.Markdown, "## Geometry") {
		t.Fatalf("unexpected specialized markdown: %s", out.Markdown)
	}
	if out.Records[0]["price"] != "13999.99" || out.Records[0]["availability"] != "InStock" {
		t.Fatalf("unexpected specialized product record: %+v", out.Records[0])
	}

	// Negative empty SPA shell
	spa := `<!doctype html><html><head><title>Specialized</title></head><body><div id="__next"></div><script src="/app.js"></script></body></html>`
	if badOut, badOK := ApplyDeclarativeHTMLExtractor(spa, "https://www.specialized.com/us/en/missing/p/1", "", nil); badOK || badOut != nil {
		t.Fatalf("expected specialized empty SPA shell to return nil, got %+v", badOut)
	}

	// Real Specialized DOM: sibling <p> pairs inside componentContainer divs + size-button [data-testid="in-stock-attribute"] ("44")
	var extraSpecs strings.Builder
	for i := 1; i <= 26; i++ {
		fmt.Fprintf(&extraSpecs, `<div class="lNMWPG_componentContainer"><p>Component %d</p><p>Spec Value %d</p></div>`, i, i)
	}
	liveLikeSpecHTML := `<!doctype html><html><head><title>S-Works Tarmac SL9 - SRAM RED AXS</title><meta property="og:description" content="Race-ready carbon road bike."></head><body><main>
		<h1>S-Works Tarmac SL9</h1>
		<div data-testid="pdp-pricing">$$13,999.99</div>
		<button aria-disabled="true" data-component="attribute-button" data-testid="in-stock-attribute" disabled="" type="button"><span>44</span></button>
		<button data-component="attribute-button" data-testid="in-stock-attribute" type="button"><span>54</span></button>
		<section id="technical-specifications"><div data-testid="tech-specs-accordion-children">
			<div><h4>Frameset</h4><div class="lNMWPG_componentContainer"><p>Frame</p><p>S-Works Tarmac SL9 FACT 12r Carbon</p></div></div>
			<div><h4>Drivetrain</h4>` + extraSpecs.String() + `</div>
		</div></section>
	</main></body></html>`
	liveOut, liveOK := ApplyDeclarativeHTMLExtractor(liveLikeSpecHTML, "https://www.specialized.com/us/en/s-works-tarmac-sl9-sram-red-axs/p/4293533", "", nil)
	if !liveOK || liveOut == nil || liveOut.ExtractorID != "specialized" {
		t.Fatalf("live-like specialized_html failed: ok=%v out=%+v", liveOK, liveOut)
	}
	if strings.Contains(liveOut.Markdown, "Availability") {
		t.Fatalf("size button text (44/54) must NOT emit Availability in markdown: %s", liveOut.Markdown)
	}
	if _, hasAvail := liveOut.Records[0]["availability"]; hasAvail {
		t.Fatalf("size button text must NOT populate product availability: %+v", liveOut.Records[0])
	}
	if !strings.Contains(liveOut.Markdown, "## Technical Specifications") || !strings.Contains(liveOut.Markdown, "FACT 12r Carbon") {
		t.Fatalf("expected sibling-<p> technical specs in markdown, got: %s", liveOut.Markdown)
	}
	if len(liveOut.Records) != 25 || liveOut.Truncated == nil || !*liveOut.Truncated {
		t.Fatalf("expected <= 25 capped records with Truncated=true, got len=%d trunc=%v", len(liveOut.Records), liveOut.Truncated)
	}
	if liveOut.Records[1]["name"] != "Frame" || liveOut.Records[1]["category"] != "Frameset" {
		t.Fatalf("expected category-preserved spec record, got %+v", liveOut.Records[1])
	}

	// Legitimate slug containing "terror" must NOT trigger /error URL rejection
	terrorSlugHTML := `<!doctype html><html><head><title>S-Works Helmet</title><meta name="description" content="Trail helmet."></head><body><h1>Terror Trail Helmet</h1><div data-testid="pdp-pricing">$250.00</div></body></html>`
	if tOut, tOK := ApplyDeclarativeHTMLExtractor(terrorSlugHTML, "https://www.specialized.com/us/en/terror-trail-helmet/p/12345", "", nil); !tOK || tOut == nil {
		t.Fatalf("expected /terror-trail-helmet slug to extract cleanly, got ok=%v out=%+v", tOK, tOut)
	}
}

func TestWave2bCyclingOutdoorRetailSpecsAndWAFRejection(t *testing.T) {
	reiHTML := `<!doctype html><html><head><title>Co-op ADV 2.2</title><script type="application/ld+json">{"@type":"Product","name":"Co-op ADV 2.2","sku":"230456","gtin":"123456789","gtin12":"601479130405","offers":{"price":"1399.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}}</script></head><body><h1>Co-op ADV 2.2</h1><table class="tech-specs"><tr><th>Weight</th><td>23 lbs 6 oz</td></tr></table></body></html>`
	out, ok := ApplyDeclarativeHTMLExtractor(reiHTML, "https://www.rei.com/product/230456/co-op-adv-22", "", nil)
	if !ok || out == nil || out.ExtractorID != "outdoor-retail-specs" {
		t.Fatalf("outdoor_retail_specs_html failed: ok=%v out=%+v", ok, out)
	}
	if out.Records[0]["gtin"] != "601479130405" {
		t.Fatalf("expected strict 12-digit GTIN fallback (ignoring 9-digit), got %+v", out.Records[0])
	}

	// Akamai Access Denied 403 WAF HTML must be rejected
	wafHTML := `<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>You don't have permission to access on this server. errors.edgesuite.net</p></body></html>`
	if wafOut, wafOK := ApplyDeclarativeHTMLExtractor(wafHTML, "https://www.backcountry.com/product-1", "", nil); wafOK || wafOut != nil {
		t.Fatalf("expected WAF HTML to be rejected, got %+v", wafOut)
	}
}

func TestWave2bCyclingTrailforksAndMtbProject(t *testing.T) {
	// 1. E2E {"return": {...}} payload shape
	retDoc, retOK := FormatWave2aJSONPublic("trailforks_api_json", []byte(`{"return":{"trailid":"40401","title":"Betasso Preserve","difficulty":"Blue Square","distance_km":5.15,"status":"Open / Dry"}}`), "https://www.trailforks.com/api/1/trail?id=40401", nil)
	if !retOK || retDoc == nil || !strings.Contains(retDoc.Markdown, "Betasso Preserve") {
		t.Fatalf("expected trailforks return payload to parse, got ok=%v doc=%+v", retOK, retDoc)
	}

	// 2. Trailforks error shape rejected
	if _, errOK := FormatWave2aJSONPublic("trailforks_api_json", []byte(`{"error":1,"message":"Invalid API key","data":null}`), "https://www.trailforks.com/api/1/trail?id=40401", nil); errOK {
		t.Fatalf("expected trailforks error JSON to be rejected")
	}

	// 3. MTB Project HTML + robots/no-/data* invariant
	if m, okM := ResolveDeclarativeTwinWithOptions("https://www.mtbproject.com/data/trails/1", DeclarativeResolveOptions{}); okM || m != nil {
		t.Fatalf("mtbproject /data* must never resolve as a declarative twin, got %+v", m)
	}
	mtbHTML := `<!doctype html><html><head><script type="application/ld+json">[{"@type":"BreadcrumbList","itemListElement":[{"name":"Colorado"},{"name":"Boulder"}]},{"@type":"LocalBusiness","geo":{"latitude":40.0156,"longitude":-105.3352}}]</script></head><body><h1 id="trail-title">Betasso Preserve</h1><div id="trail-stats-bar">Intermediate 3.2 mi</div><div id="trail-text">Fast flowing pine singletrack.</div></body></html>`
	out, ok := ApplyDeclarativeHTMLExtractor(mtbHTML, "https://www.mtbproject.com/trail/7002153/betasso-preserve", "", nil)
	if !ok || out == nil || out.ExtractorID != "trailforks-mtb-project" {
		t.Fatalf("trailforks_mtb_html failed on mtbproject: ok=%v out=%+v", ok, out)
	}
	if out.Records[0]["latitude"] != 40.0156 || !strings.Contains(out.Markdown, "Colorado > Boulder") {
		t.Fatalf("unexpected mtbproject output: markdown=%s rec=%+v", out.Markdown, out.Records[0])
	}
}

func TestWave2bCyclingEbikeStateLawsAndBikeLeagueEmptyCheck(t *testing.T) {
	// Critical BikeLeague negative check: 200 OK with empty #lab-state-content MUST return nil
	emptyLab := `<!doctype html><html><head><title>State Bike Laws | League of American Bicyclists</title></head><body><main><div id="lab-state-content"></div></main></body></html>`
	if badOut, badOK := ApplyDeclarativeHTMLExtractor(emptyLab, "https://bikeleague.org/bike-laws/state-bike-laws/?state=Atlantis", "", nil); badOK || badOut != nil {
		t.Fatalf("expected empty BikeLeague #lab-state-content to return nil, got %+v", badOut)
	}

	validLab := `<!doctype html><html><body><div id="lab-state-content"><h3>Colorado</h3><p><strong>E-Bikes:</strong> Class 1, 2, and 3 e-bikes permitted. Source: C.R.S. 42-4-1412.</p></div></body></html>`
	out, ok := ApplyDeclarativeHTMLExtractor(validLab, "https://bikeleague.org/bike-laws/state-bike-laws/?state=Colorado", "", nil)
	if !ok || out == nil || out.ExtractorID != "ebike-state-laws" || !strings.Contains(out.Markdown, "C.R.S. 42-4-1412") {
		t.Fatalf("expected valid BikeLeague extraction, got ok=%v out=%+v", ok, out)
	}
}

func TestWave2bCyclingULBatteryAndNoDomainCollision(t *testing.T) {
	// 1. Live-verified UL 2849 route extracts cleanly
	ulHTML := `<!doctype html><html><head><title>E-Bikes Certification: Evaluating and Testing to UL 2849 | UL Solutions</title></head><body><main><article><h1>E-Bikes Certification: Evaluating and Testing to UL 2849</h1><p>ANSI/CAN/UL 2849 tests electrical drive train safety alongside UL 2271 battery packs for e-bikes and micromobility.</p></article></main></body></html>`
	out, ok := ApplyDeclarativeHTMLExtractor(ulHTML, "https://www.ul.com/services/e-bikes-certificationevaluating-and-testing-ul-2849", "", nil)
	if !ok || out == nil || out.ExtractorID != "cpsc-ebike-battery" || !strings.Contains(out.Markdown, "UL 2849") {
		t.Fatalf("cpsc_ebike_battery_html failed: ok=%v out=%+v", ok, out)
	}

	// 2. Third-party domain MUST NEVER be hijacked (universalEngine removed)
	if thirdOut, thirdOK := ApplyDeclarativeHTMLExtractor(ulHTML, "https://example.com/blog/ebike-safety-2026", "", nil); thirdOK || thirdOut != nil {
		t.Fatalf("expected third-party domain not to match cpsc-ebike-battery, got ok=%v out=%+v", thirdOK, thirdOut)
	}

	// 3. Unrelated ul.com corporate page MUST return nil
	leadershipHTML := `<!doctype html><html><head><title>Our Leadership | UL Solutions</title><meta name="description" content="Meet the executive leadership team at UL Solutions."></head><body><main><h1>Our Leadership</h1><p>Our executive team guides global safety science initiatives across industries worldwide.</p></main></body></html>`
	if leadOut, leadOK := ApplyDeclarativeHTMLExtractor(leadershipHTML, "https://www.ul.com/about/leadership", "", nil); leadOK || leadOut != nil {
		t.Fatalf("expected unrelated ul.com/about/leadership to return nil, got ok=%v out=%+v", leadOK, leadOut)
	}
}

func TestWave2bCyclingErrorShellAndExtendedWAFProbe(t *testing.T) {
	// 1. /error URLs with substantive <meta description>, <p>, and <table> MUST still be rejected
	errCases := []struct {
		url  string
		html string
	}{
		{
			url:  "https://www.specialized.com/error",
			html: `<html><head><title>Error</title><meta name="description" content="An unexpected error occurred"></head><body><h1>Something went wrong</h1><p>We could not process your request at this time, please try again later.</p></body></html>`,
		},
		{
			url:  "https://www.rei.com/error",
			html: `<html><head><title>Error</title><meta name="description" content="Error page"></head><body><h1>Error</h1><table><tr><th>Code</th><td>500</td></tr></table></body></html>`,
		},
		{
			url:  "https://www.peopleforbikes.org/error",
			html: `<html><head><title>Error</title></head><body><main><h1>Server Error</h1><p>Sorry, an unexpected server error occurred while processing your request.</p></main></body></html>`,
		},
		{
			url:  "https://www.ul.com/error",
			html: `<html><head><title>Server Error</title></head><body><main><h1>Server Error</h1><p>UL 2849 e-bike battery service temporarily encountered an unexpected server error.</p></main></body></html>`,
		},
		{
			url:  "https://www.specialized.com/us/en/p/unavailable-item",
			html: `<html><head><title>500 Internal Server Error | Specialized</title><meta name="description" content="Temporary fault"></head><body><h1>500 Error</h1><p>An unexpected application error occurred while rendering this page.</p></body></html>`,
		},
	}
	for _, tc := range errCases {
		if out, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil); ok || out != nil {
			t.Fatalf("%s: expected error shell to be rejected, got ok=%v out=%+v", tc.url, ok, out)
		}
	}

	// Legitimate title containing "Error" inside phrase must NOT false-positive
	legitTrail := `<!doctype html><html><head><title>Trial and Error Trail | MTB Project</title></head><body><h1 id="trail-title">Trial and Error Trail</h1><div id="trail-stats-bar">Intermediate 4.1 mi</div><div id="trail-text">Technical desert singletrack loop.</div></body></html>`
	if okOut, ok := ApplyDeclarativeHTMLExtractor(legitTrail, "https://www.mtbproject.com/trail/99999/trial-and-error-trail", "", nil); !ok || okOut == nil {
		t.Fatalf("expected legitimate 'Trial and Error Trail' not to false-positive, got ok=%v out=%+v", ok, okOut)
	}

	// 2. WAF marker past 8192 bytes (at ~12 KB) MUST be detected within 64 KiB probe window
	pad := strings.Repeat("<!-- head padding -->", 600) // ~12,600 bytes
	deepWAF := `<html><head>` + pad + `<title>Access Denied</title></head><body><h1>Access Denied</h1><p>You don't have permission to access on this server. Reference errors.edgesuite.net</p><table><tr><th>Ref</th><td>18.abc</td></tr></table></body></html>`
	if wafOut, wafOK := ApplyDeclarativeHTMLExtractor(deepWAF, "https://www.rei.com/product/230456/co-op", "", nil); wafOK || wafOut != nil {
		t.Fatalf("expected WAF marker at ~12 KB to be rejected, got ok=%v out=%+v", wafOK, wafOut)
	}
}

func TestBummDeProduktdetailRouteAndMainScopedSelection(t *testing.T) {
	manifestRaw, err := os.ReadFile(filepath.Join("manifests", "bumm-de.yaml"))
	if err != nil {
		t.Fatalf("reading bumm-de.yaml: %v", err)
	}
	manifest, err := ParseDeclarativeYAMLManifest(manifestRaw)
	if err != nil {
		t.Fatalf("parsing bumm-de.yaml: %v", err)
	}
	for _, uStr := range []string{
		"https://bumm.de/en/product-detail/iq-xl-highbeam/",
		"https://bumm.de/de/produktdetail/briq-s/",
	} {
		u, err := url.Parse(uStr)
		if err != nil {
			t.Fatal(err)
		}
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		matched := false
		for _, hr := range manifest.HTMLRoutes {
			if _, ok := matchDeclarativeRoute(hr.Match, u, "bumm.de", rawParts); ok {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("expected bumm-de.yaml HTML route to match %s", uStr)
		}
	}
	uBad, _ := url.Parse("https://bumm.de/typo3/index.php")
	badParts := splitNonEmptyEscapedSegments(uBad.EscapedPath())
	for _, hr := range manifest.HTMLRoutes {
		if _, ok := matchDeclarativeRoute(hr.Match, uBad, "bumm.de", badParts); ok {
			t.Fatalf("expected /typo3/ path not to match bumm-de HTML route")
		}
	}

	// Main-scoped <p> selection for CPSC e-bike battery
	cpscHTML := `<!doctype html><html><head><title>UL 2849 E-Bike Battery Standard</title></head><body><header><p>Site navigation announcement banner text that exceeds length.</p></header><main><h1>UL 2849 Evaluation</h1><p>Electric bicycle electrical systems are evaluated under UL 2849 and EN 15194 for battery safety.</p></main></body></html>`
	cpscRes, okCpsc := ApplyDeclarativeHTMLExtractor(cpscHTML, "https://www.ul.com/services/e-bikes-certificationevaluating-and-testing-ul-2849", "", nil)
	if !okCpsc || cpscRes == nil || cpscRes.ExtractorID != "cpsc-ebike-battery" || !strings.Contains(cpscRes.Markdown, "UL 2849") || strings.Contains(cpscRes.Markdown, "Site navigation announcement") {
		t.Fatalf("cpsc-ebike-battery main-scoped extraction failed: ok=%v res=%+v", okCpsc, cpscRes)
	}
}
