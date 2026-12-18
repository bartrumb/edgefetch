package extract

import (
	"strings"
	"testing"
)

func TestWave2bStatusPagePack(t *testing.T) {
	// 1. Instatus /summary.json & /v2/components.json + __next_error__ rejection
	mInstatus, ok := ResolveDeclarativeTwin("https://deno.instatus.com/v2/components.json")
	if !ok || mInstatus == nil || mInstatus.AdapterID != "status-page-pack" {
		t.Fatalf("expected status-page-pack twin for Instatus, got ok=%v m=%+v", ok, mInstatus)
	}
	docIn, okIn := mInstatus.Format(`{"components":[{"id":"c1","name":"Deploy API","status":"OPERATIONAL","description":"Edge runtime"}]}`)
	if !okIn || docIn == nil || len(docIn.Records) != 1 || !strings.Contains(docIn.Markdown, "Deploy API") {
		t.Fatalf("unexpected Instatus format: ok=%v doc=%+v", okIn, docIn)
	}
	if resErr, okErr := ApplyDeclarativeHTMLExtractor(`<!doctype html><html id="__next_error__"><body>Application error: a client-side exception</body></html>`, "https://deno.instatus.com/", "", nil); okErr || resErr != nil {
		t.Fatalf("expected Instatus __next_error__ to be rejected")
	}

	// 2. Better Stack /index.json
	mBS, okBS := ResolveDeclarativeTwin("https://status.betterstack.com/index.json")
	if !okBS || mBS == nil || mBS.AdapterID != "status-page-pack" {
		t.Fatalf("expected Better Stack twin")
	}
	docBS, okBSF := mBS.Format(`{"data":{"id":"133","type":"status_page","attributes":{"company_name":"Better Stack","aggregate_state":"operational","updated_at":"2026-11-27T10:00:00Z"}},"included":[{"id":"r1","type":"status_page_resource","attributes":{"public_name":"Telemetry API","status":"operational","availability":1.0}}]}`)
	if !okBSF || docBS == nil || docBS.Title != "Better Stack" || !strings.Contains(docBS.Markdown, "Telemetry API") {
		t.Fatalf("unexpected Better Stack format: ok=%v doc=%+v", okBSF, docBS)
	}

	// 3. Status.io + HTTP 200 {"error":"status page not found"} soft-404 rejection
	mSIO, okSIO := ResolveDeclarativeTwin("https://status.gitlab.com/1.0/status/5b36dc6502d06804c08349f7")
	if !okSIO || mSIO == nil || mSIO.AdapterID != "status-page-pack" {
		t.Fatalf("expected Status.io twin")
	}
	if _, okBad := mSIO.Format(`{"error":"status page not found"}`); okBad {
		t.Fatalf("Status.io HTTP 200 error JSON MUST be rejected")
	}
	docSIO, okSIOF := mSIO.Format(`{"result":{"status_overall":{"updated":"2026-11-27T12:00:00Z","status":"Operational","status_code":100},"status":[{"id":"s1","name":"GitLab.com","status":"Operational","status_code":100}],"incidents":[]}}`)
	if !okSIOF || docSIO == nil || !strings.Contains(docSIO.Markdown, "GitLab.com") {
		t.Fatalf("unexpected Status.io format: ok=%v doc=%+v", okSIOF, docSIO)
	}

	// 4. Cachet + Atlassian Statuspage non-collision
	if mAt, okAt := ResolveDeclarativeTwin("https://www.githubstatus.com/api/v2/summary.json"); !okAt || mAt == nil || mAt.AdapterID != "atlassian-statuspage" {
		t.Fatalf("expected /api/v2/summary.json to stay on atlassian-statuspage, got %+v", mAt)
	}
	mCa, okCa := ResolveDeclarativeTwin("https://demo.cachethq.io/api/v1/components")
	if !okCa || mCa == nil || mCa.AdapterID != "status-page-pack" {
		t.Fatalf("expected Cachet twin")
	}
	docCa, okCaF := mCa.Format(`{"data":[{"id":1,"name":"API","status":1,"status_name":"Operational","updated_at":"2026-11-27 10:00:00"}]}`)
	if !okCaF || docCa == nil || !strings.Contains(docCa.Markdown, "Operational") {
		t.Fatalf("unexpected Cachet format: ok=%v doc=%+v", okCaF, docCa)
	}
}

func TestWave2bChangelogRoadmapPack(t *testing.T) {
	// 1. Canny with :undefined JS literal outside strings
	cannyHTML := `<!doctype html><html><head><title>Feedback Changelog</title><script>window.__data = {"subscriberCount":undefined,"note":"keep:undefined string","changelogEntries":{"v2-release":{"_id":"cl1","title":"Launch v2","details":"Added faster builds.","created":"2026-11-20T00:00:00Z"}}};</script></head><body><h1>Changelog</h1></body></html>`
	cRes, okC := ApplyDeclarativeHTMLExtractor(cannyHTML, "https://feedback.canny.io/changelog", "", nil)
	if !okC || cRes == nil || cRes.ExtractorID != "changelog-roadmap-pack" || !strings.Contains(cRes.Markdown, "Launch v2") {
		t.Fatalf("expected Canny extraction with :undefined tolerance, got ok=%v res=%+v", okC, cRes)
	}

	// 2. Productboard Portal
	pbHTML := `<!doctype html><html><head><title>Productboard Portal</title><script>window.pbData = {"portals":[{"name":"Core Roadmap"}],"portalTabs":[{"id":"t1","name":"Planned"}],"portalCards":[{"id":"c1","portalTabId":"t1","name":"SAML SSO","description":"<p>Enterprise login</p>"}]};</script></head><body></body></html>`
	pbRes, okPB := ApplyDeclarativeHTMLExtractor(pbHTML, "https://portal.productboard.com/pb/1-portal/tabs/1-planned", "", nil)
	if !okPB || pbRes == nil || pbRes.ExtractorID != "changelog-roadmap-pack" || !strings.Contains(pbRes.Markdown, "SAML SSO") {
		t.Fatalf("unexpected Productboard extraction: ok=%v res=%+v", okPB, pbRes)
	}

	// 3. Headway BlogPosting microdata
	hwHTML := `<!doctype html><html><head><title>Headway Changelog</title></head><body><div itemtype="http://schema.org/BlogPosting" class="changelogItem published"><h3 class="category">New</h3><h2 itemprop="headline" class="title"><a href="/1">Dark Mode</a></h2><time datetime="2026-11-18"></time><div itemprop="articleBody" class="content"><p>Theme support.</p></div></div></body></html>`
	hwRes, okHW := ApplyDeclarativeHTMLExtractor(hwHTML, "https://headwayapp.co/headway-changelog", "", nil)
	if !okHW || hwRes == nil || hwRes.ExtractorID != "changelog-roadmap-pack" || !strings.Contains(hwRes.Markdown, "Dark Mode") {
		t.Fatalf("unexpected Headway extraction: ok=%v res=%+v", okHW, hwRes)
	}

	// 4. Beamer empty .feature.mockup skeleton MUST return nil in HTML mode & upgrade via companion /loadMoreNews
	beamerSkeleton := `<!doctype html><html><head><title>Beamer Changelog</title></head><body data-powered-by="Powered by Beamer - www.getbeamer.com"><script>var _product_id = "mZXqptmd65"; var _language = "EN";</script><div class="feature mockup"><h3 class="featureTitle"><a class="redirected"></a></h3><div class="featureContent"></div></div></body></html>`
	if bHTMLRes, okBHTML := ApplyDeclarativeHTMLExtractor(beamerSkeleton, "https://app.getbeamer.com/beamer/changelog", "", nil); okBHTML || bHTMLRes != nil {
		t.Fatalf("Beamer empty .feature.mockup skeleton MUST NOT emit active content!")
	}
	cand := DiscoverPlatformCompanionTwin(beamerSkeleton, PlatformTwinDiscoveryInput{
		PageURL: "https://app.getbeamer.com/beamer/changelog",
	})
	if !cand.Matched || cand.AdapterID != "changelog-roadmap-pack" || cand.FetchURL != "https://app.getbeamer.com/loadMoreNews?app_id=mZXqptmd65&language=EN&page=0" || cand.Accept != "text/html" {
		t.Fatalf("expected Beamer companion /loadMoreNews upgrade, got %+v", cand)
	}
	beamerFrag := `<div class="feature" data-description-id="182023664" data-post-title="Search Filters"><div class="featureDate"><div class="category">Improvement</div><span>2026-11-22</span></div><h3 class="featureTitle"><a href="/p/1">Search Filters</a></h3><div class="featureContent"><p>Filter by tag.</p></div></div>`
	bDoc, okBDoc := FormatWave2aJSONPublic("changelog_beamer_html", []byte(beamerFrag), "https://app.getbeamer.com/beamer/changelog", nil)
	if !okBDoc || bDoc == nil || !strings.Contains(bDoc.Markdown, "Search Filters") || !strings.Contains(bDoc.Markdown, "Filter by tag.") {
		t.Fatalf("unexpected Beamer /loadMoreNews format: ok=%v doc=%+v", okBDoc, bDoc)
	}

	// 5. LaunchNotes
	lnHTML := `<!doctype html><html><head><title>Updates</title></head><body><!-- Built with LaunchNotes --><div class="release announcement"><div class="announcement-title-container"><h2>Audit Logs</h2></div><div class="announcement-date-container"><time datetime="2026-11-10T00:00:00Z"></time></div><div class="announcement-excerpt-container"><p>Export CSV logs.</p></div></div></body></html>`
	lnRes, okLN := ApplyDeclarativeHTMLExtractor(lnHTML, "https://updates.launchnotes.io/", "", nil)
	if !okLN || lnRes == nil || lnRes.ExtractorID != "changelog-roadmap-pack" || !strings.Contains(lnRes.Markdown, "Audit Logs") {
		t.Fatalf("unexpected LaunchNotes extraction: ok=%v res=%+v", okLN, lnRes)
	}
}

func TestWave2bHeadlessCMSDeliverySingleDocOnly(t *testing.T) {
	singleDocURLs := []string{
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5Bslug.current%20%3D%3D%20%22content-lake%22%5D%5B0%5D%7B_id%2C_type%2Ctitle%2Cslug%7D",
		"https://nextjs-starter-prismic-blog.cdn.prismic.io/api/v2/documents/search?ref=ZuGtnBkAAEcAW15g&q=%5B%5B%3Ad+%3D+at%28document.id%2C+%22YlcmoRMAACMAI0gs%22%29+%5D%5D",
		"https://cdn.builder.io/api/v3/content/docs/9f6f5d07-9c2e-4b44-983a-3f065151247f?apiKey=YJIGb4i01jvw0SRdL5Bt",
		"https://cdn.contentful.com/spaces/sp1/environments/master/entries/ent123?access_token=tok",
		"https://api.storyblok.com/v2/cdn/stories/guides/getting-started?token=tok",
		"https://cms.example.com/api/articles/42",
	}
	for _, u := range singleDocURLs {
		// Explicit opt-out: MUST NOT resolve page-key twin
		if mOff, okOff := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(false)}); okOff || mOff != nil {
			t.Fatalf("page-key URL %s MUST NOT resolve with AllowPageKeyTwins=false", u)
		}
		// Default ON: MUST resolve when omitted
		mDef, okDef := ResolveDeclarativeTwin(u)
		if !okDef || mDef == nil || mDef.AdapterID != "headless-cms-delivery" || !mDef.RequiresPageKeyOptIn {
			t.Fatalf("expected single-doc headless-cms-delivery twin by default for %s, got ok=%v m=%+v", u, okDef, mDef)
		}
		// Explicit ON: MUST resolve
		mOn, okOn := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
		if !okOn || mOn == nil || mOn.AdapterID != "headless-cms-delivery" || !mOn.RequiresPageKeyOptIn {
			t.Fatalf("expected single-doc headless-cms-delivery twin with AllowPageKeyTwins=true for %s, got ok=%v m=%+v", u, okOn, mOn)
		}
	}

	// Bulk/list URLs MUST NEVER match even when AllowPageKeyTwins=true
	bulkURLs := []string{
		"https://cdn.contentful.com/spaces/sp1/environments/master/entries?access_token=tok",
		"https://api.storyblok.com/v2/cdn/stories?token=tok",
		"https://cdn.builder.io/api/v3/content/docs?apiKey=tok",
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%20%3D%3D%20%22post%22%5D",
		"https://nextjs-starter-prismic-blog.cdn.prismic.io/api/v2/documents/search?ref=abc&q=%5B%5Bat%28document.type%2C%22post%22%29%5D%5D",
		"https://cms.example.com/api/articles",
	}
	for _, bu := range bulkURLs {
		if mBulk, okBulk := ResolveDeclarativeTwinWithOptions(bu, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)}); okBulk && mBulk != nil && mBulk.AdapterID == "headless-cms-delivery" {
			t.Fatalf("bulk CMS URL %s MUST NOT match headless-cms-delivery", bu)
		}
	}

	// P0 Bypass regressions: Sanity nested filter/range/projection [0] and Prismic non-UID predicates without pageSize=1
	bypassRejectURLs := []string{
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%20%26%26%20tags%5B0%5D%3D%3D%22news%22%5D",
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D%5B0..50%5D%7Btitle%2Cbody%5B0%5D%7D",
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D%5B0%3A10%5D%7Btitle%7D",
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5B_type%3D%3D%22post%22%5D%7Btitle%2Cbody%5B0%5D%7D",
		"https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D",
		"https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D&pageSize=10",
		// P1 Strapi non-CMS API route hijacks
		"https://shop.example.com/api/2024-01/graphql.json",
		"https://api.example.com/api/v5/users",
		"https://api.example.com/api/articles/search",
		"https://api.example.com/api/articles/list",
		"https://api.example.com/api/articles/all",
		"https://api.example.com/api/articles/export",
		"https://api.example.com/api/articles/42.json",
	}
	for _, rj := range bypassRejectURLs {
		if mRj, okRj := ResolveDeclarativeTwinWithOptions(rj, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)}); okRj && mRj != nil && mRj.AdapterID == "headless-cms-delivery" {
			t.Fatalf("bypass/non-CMS URL %s MUST NOT match headless-cms-delivery, got %+v", rj, mRj)
		}
		if isSingleDocHeadlessCMSEndpoint("", rj) {
			t.Fatalf("isSingleDocHeadlessCMSEndpoint MUST reject %s", rj)
		}
	}

	// Valid single-doc Sanity (escaped "]" inside string literal), Prismic (document.uid / my.<type>.uid / pageSize=1), and Strapi URLs
	validSingleURLs := []string{
		"https://3do82whm.apicdn.sanity.io/v2021-10-21/data/query/next?query=*%5Bslug.current%3D%3D%22a%5Db%22%5D%5B0%5D%7Btitle%7D",
		"https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(document.uid%2C%22about%22)%5D%5D",
		"https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog_post.uid%2C%22hello%22)%5D%5D",
		"https://myrepo.cdn.prismic.io/api/v2/documents/search?ref=R1&q=%5B%5Bat(my.blog.category%2C%22tech%22)%5D%5D&pageSize=1",
		"https://strapi.io/api/articles/42",
	}
	for _, vu := range validSingleURLs {
		if mV, okV := ResolveDeclarativeTwinWithOptions(vu, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)}); !okV || mV == nil || mV.AdapterID != "headless-cms-delivery" {
			t.Fatalf("valid single-doc CMS URL %s MUST resolve, got ok=%v m=%+v", vu, okV, mV)
		}
		if !isSingleDocHeadlessCMSEndpoint("", vu) {
			t.Fatalf("isSingleDocHeadlessCMSEndpoint MUST accept %s", vu)
		}
	}

	// Strapi authentic v4/v5 vs GraphQL payload rejection
	mStrapi, okStrapi := ResolveDeclarativeTwinWithOptions("https://cms.example.com/api/articles/42", DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !okStrapi || mStrapi == nil {
		t.Fatalf("expected Strapi single-doc twin to resolve")
	}
	if _, okGQL := mStrapi.Format(`{"data":{"shop":{"name":"MyShop","description":"Storefront GraphQL"}}}`); okGQL {
		t.Fatalf("GraphQL payload MUST NOT be formatted as Strapi single doc")
	}
	if _, okArb := mStrapi.Format(`{"data":{"user":{"title":"Arbitrary"}}}`); okArb {
		t.Fatalf("arbitrary data object without Strapi v4/v5 markers MUST be rejected")
	}
	docV4, okV4 := mStrapi.Format(`{"data":{"id":42,"attributes":{"title":"Strapi v4 Doc","body":"Body v4","publishedAt":"2026-11-20T00:00:00Z"}}}`)
	if !okV4 || docV4 == nil || docV4.Title != "Strapi v4 Doc" {
		t.Fatalf("expected Strapi v4 payload to succeed, got ok=%v doc=%+v", okV4, docV4)
	}
	docV5, okV5 := mStrapi.Format(`{"data":{"id":42,"documentId":"doc_abc123","title":"Strapi v5 Doc","body":"Body v5"}}`)
	if !okV5 || docV5 == nil || docV5.Title != "Strapi v5 Doc" {
		t.Fatalf("expected Strapi v5 documentId payload to succeed, got ok=%v doc=%+v", okV5, docV5)
	}

	// Formatters reject bulk payloads & accept single doc
	mSan, _ := ResolveDeclarativeTwinWithOptions(singleDocURLs[0], DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if _, okBulkSan := mSan.Format(`{"result":[{"_id":"1","title":"A"},{"_id":"2","title":"B"}]}`); okBulkSan {
		t.Fatalf("expected multi-doc Sanity result array to be rejected")
	}
	docSan, okSingleSan := mSan.Format(`{"result":{"_id":"doc1","title":"Content Lake","_updatedAt":"2026-11-20T00:00:00Z"}}`)
	if !okSingleSan || docSan == nil || docSan.Title != "Content Lake" {
		t.Fatalf("expected single Sanity doc to succeed, got %+v", docSan)
	}
	if _, okBulkCf := mSan.Format(`{"sys":{"type":"Array"},"items":[{"sys":{"type":"Entry"}}]}`); okBulkCf {
		t.Fatalf("expected Contentful Array payload to be rejected")
	}
	if _, okBulkSb := mSan.Format(`{"stories":[{"id":1,"name":"A"}]}`); okBulkSb {
		t.Fatalf("expected Storyblok stories array to be rejected")
	}

	// Rule 7: cross-origin page-key companion blocked on third-party site; same-origin allowed when opted in or default
	crossHTML := `<!doctype html><html><head><title>CMS Page</title><script id="page-key-config" type="application/json">{"provider":"contentful","endpoint":"https://cdn.contentful.com/spaces/s1/environments/master/entries/e1?access_token=secret"}</script></head><body><main><p>HTML fallback.</p></main></body></html>`
	if cCross := DiscoverPlatformCompanionTwin(crossHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://third-party.example.com/blog/post",
		AllowPageKeyTwins: BoolPtr(true),
	}); cCross.Matched {
		t.Fatalf("Rule 7 violated: cross-domain Contentful companion must be blocked, got %+v", cCross)
	}
	if cSameOff := DiscoverPlatformCompanionTwin(crossHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://cdn.contentful.com/spaces/s1/environments/master/entries/e1",
		AllowPageKeyTwins: BoolPtr(false),
	}); cSameOff.Matched {
		t.Fatalf("page-key gate violated: must not match when AllowPageKeyTwins=false")
	}
	if cSameOn := DiscoverPlatformCompanionTwin(crossHTML, PlatformTwinDiscoveryInput{
		PageURL:           "https://cdn.contentful.com/spaces/s1/environments/master/entries/e1",
		AllowPageKeyTwins: BoolPtr(true),
	}); !cSameOn.Matched || cSameOn.AdapterID != "headless-cms-delivery" {
		t.Fatalf("expected same-origin Contentful single-doc match when AllowPageKeyTwins=true, got %+v", cSameOn)
	}

	// HTML fallback when page-key is OFF
	sanityHTML := `<!doctype html><html><head><title>Content Lake | Sanity</title><script type="application/ld+json">{"@type":"TechArticle","headline":"Content Lake","articleBody":"<p>Real-time datastore.</p>"}</script></head><body><main><h1>Content Lake</h1><p>Real-time datastore.</p></main></body></html>`
	hRes, okH := ApplyDeclarativeHTMLExtractor(sanityHTML, "https://www.sanity.io/docs/content-lake", "", nil)
	if !okH || hRes == nil || hRes.ExtractorID != "headless-cms-delivery" || !strings.Contains(hRes.Markdown, "Real-time datastore.") {
		t.Fatalf("expected headless_cms_html fallback, got ok=%v res=%+v", okH, hRes)
	}
}

func TestWave2bHubSpotCMS(t *testing.T) {
	// 1. Same-origin HubDB v3 & v2 twins + error JSON rejection
	mV3, okV3 := ResolveDeclarativeTwin("https://www.hubspot.com/_hcms/api/hubdb/v3/tables/12345/rows")
	if !okV3 || mV3 == nil || mV3.AdapterID != "hubspot-cms" {
		t.Fatalf("expected hubspot-cms twin for HubDB v3")
	}
	if _, okErr := mV3.Format(`{"error":"No function configured for this endpoint."}`); okErr {
		t.Fatalf("expected HubDB 404 JSON error to be rejected")
	}
	docV3, okDocV3 := mV3.Format(`{"total":1,"results":[{"id":"99","name":"Boston Office","path":"boston","updatedAt":"2026-11-27T10:00:00Z","values":{"city":"Boston"}}]}`)
	if !okDocV3 || docV3 == nil || !strings.Contains(docV3.Markdown, "Boston Office") {
		t.Fatalf("unexpected HubDB v3 doc: ok=%v doc=%+v", okDocV3, docV3)
	}

	// 2. HubSpot CMS HTML + page_id:0 empty-title 404 rejection
	hsHTML := `<!doctype html><html><head><title>HubSpot CMS</title><meta name="generator" content="HubSpot"><script>var hsVars = { render_id: "abc", page_id: 4242, portal_id: 53 };</script></head><body><main><h1>Content Hub</h1><p>Manage pages with HubDB.</p></main></body></html>`
	resHS, okHS := ApplyDeclarativeHTMLExtractor(hsHTML, "https://www.hubspot.com/products/cms", "", nil)
	if !okHS || resHS == nil || resHS.ExtractorID != "hubspot-cms" || !strings.Contains(resHS.Markdown, "Manage pages with HubDB.") {
		t.Fatalf("unexpected HubSpot HTML extraction: ok=%v res=%+v", okHS, resHS)
	}
	hs404 := `<!doctype html><html><head><title></title><meta name="generator" content="HubSpot"><script>var hsVars = { page_id: 0, portal_id: 53 };</script></head><body><main><p>No view mapper</p></main></body></html>`
	if res404, ok404 := ApplyDeclarativeHTMLExtractor(hs404, "https://www.hubspot.com/nonexistent-page-999", "", nil); ok404 || res404 != nil {
		t.Fatalf("expected HubSpot page_id:0 empty-title 404 to be rejected, got %+v", res404)
	}
}

func TestWave2bChangelogAndHubSpotRegressions(t *testing.T) {
	// 1. changelog-roadmap-pack: extracts Beamer data-description-id entries and skips unrelated pages without triggering Beamer regexes
	beamerHTML := `<!doctype html><html><head><title>Acme Product Changelog</title></head><body><main><div class="feature" data-description-id="98123"><div class="featureDate">Nov 18, 2026</div><h2 class="featureTitle">SSO Support</h2><div class="featureContent"><p>SAML 2.0 single sign-on is now live.</p></div></div></main></body></html>`
	resB, okB := ApplyDeclarativeHTMLExtractor(beamerHTML, "https://app.getbeamer.com/acme/en", "", nil)
	if !okB || resB == nil || resB.ExtractorID != "changelog-roadmap-pack" || !strings.Contains(resB.Markdown, "SAML 2.0 single sign-on") {
		t.Fatalf("expected changelog-roadmap-pack Beamer extraction, got ok=%v res=%+v", okB, resB)
	}
	nonChangelogHTML := `<!doctype html><html><head><title>Storefront</title></head><body><main><h1>Widget</h1><p>Everyday home widget with zero changelog markers.</p></main></body></html>`
	if resNeg, okNeg := ApplyDeclarativeHTMLExtractor(nonChangelogHTML, "https://shop.example.com/widget", "", nil); okNeg || (resNeg != nil && resNeg.ExtractorID == "changelog-roadmap-pack") {
		t.Fatalf("expected non-changelog page not to match changelog-roadmap-pack, got ok=%v res=%+v", okNeg, resNeg)
	}

	// 2. hubspot-cms: 512KB probe matches when hsVars/hs_cos_wrapper appears beyond 128KB head markup
	padding := "<!-- " + strings.Repeat("header-nav-css-token ", 10000) + " -->"
	lateHS := `<!doctype html><html><head><title>Late HubSpot Post</title></head><body>` + padding + `<main><div id="hs_cos_wrapper_post_body" class="hs_cos_wrapper"><h1>Late HubSpot Post</h1><p>Content after 200KB header markup.</p></div></main><script>var hsVars = { page_id: 778899, portal_id: 53 };</script></body></html>`
	resLate, okLate := ApplyDeclarativeHTMLExtractor(lateHS, "https://www.smartbugmedia.com/blog/late-post", "", nil)
	if !okLate || resLate == nil || resLate.ExtractorID != "hubspot-cms" || !strings.Contains(resLate.Markdown, "Content after 200KB header markup.") {
		t.Fatalf("expected hubspot-cms to match past 128KB probe boundary, got ok=%v res=%+v", okLate, resLate)
	}
}
