package extract

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestWave2bHelpCenters_TwinResolutionAndNotionRequestBody(t *testing.T) {
	// #49 confluence-public: space page -> same-origin REST v1 twin
	confURL := "https://openmrs.atlassian.net/wiki/spaces/docs/pages/25462110/Reporting+Module"
	mConf, okConf := ResolveDeclarativeTwin(confURL)
	if !okConf || mConf == nil {
		t.Fatalf("expected confluence-public twin match for %s", confURL)
	}
	if mConf.AdapterID != "confluence-public" {
		t.Fatalf("expected adapterId confluence-public, got %q", mConf.AdapterID)
	}
	wantConfFetch := "https://openmrs.atlassian.net/wiki/rest/api/content/25462110?expand=body.view,space,version,ancestors"
	if mConf.FetchURL != wantConfFetch {
		t.Fatalf("expected FetchURL %q, got %q", wantConfFetch, mConf.FetchURL)
	}
	if mConf.MinIntervalMs != 1000 {
		t.Fatalf("expected minIntervalMs 1000 for confluence-public, got %d", mConf.MinIntervalMs)
	}

	// #49 direct v1 & v2 API routes inject expand / body-format defaults
	confV1DirectURL := "https://acme.atlassian.net/wiki/rest/api/content/25462110"
	mConfV1Direct, okV1Direct := ResolveDeclarativeTwin(confV1DirectURL)
	wantV1Direct := "https://acme.atlassian.net/wiki/rest/api/content/25462110?expand=body.view%2Cspace%2Cversion%2Cancestors"
	if !okV1Direct || mConfV1Direct == nil || mConfV1Direct.FetchURL != wantV1Direct {
		t.Fatalf("expected direct v1 twin with expand for %s -> %q, got ok=%v match=%+v", confV1DirectURL, wantV1Direct, okV1Direct, mConfV1Direct)
	}
	confV2URL := "https://openmrs.atlassian.net/wiki/api/v2/pages/25461128"
	mConfV2, okV2 := ResolveDeclarativeTwin(confV2URL)
	wantV2 := "https://openmrs.atlassian.net/wiki/api/v2/pages/25461128?body-format=view"
	if !okV2 || mConfV2 == nil || mConfV2.FetchURL != wantV2 {
		t.Fatalf("expected direct v2 twin %q, got ok=%v match=%+v", wantV2, okV2, mConfV2)
	}

	// Overview page without pageId should not match a JSON twin route (falls back to SSR HTML)
	if _, okOv := ResolveDeclarativeTwin("https://openmrs.atlassian.net/wiki/spaces/docs/overview"); okOv {
		t.Fatalf("expected confluence overview page to fall back to HTML, not JSON twin")
	}

	// #50 notion-public-site (*.notion.site & www.notion.so)
	notionSiteURL := "https://matt-mike.notion.site/Matt-Mike-Data-Analyst-Portfolio-201029b2366680969986e484d1aa4373"
	mNotion, okNotion := ResolveDeclarativeTwin(notionSiteURL)
	if !okNotion || mNotion == nil {
		t.Fatalf("expected notion-public-site twin match for %s", notionSiteURL)
	}
	if mNotion.AdapterID != "notion-public-site" {
		t.Fatalf("expected adapterId notion-public-site, got %q", mNotion.AdapterID)
	}
	if mNotion.Method != "POST" || mNotion.ContentType != "application/json" {
		t.Fatalf("expected POST application/json, got method=%q contentType=%q", mNotion.Method, mNotion.ContentType)
	}
	if mNotion.FetchURL != "https://matt-mike.notion.site/api/v3/loadCachedPageChunk" {
		t.Fatalf("unexpected notion FetchURL: %q", mNotion.FetchURL)
	}
	var bodyMap map[string]any
	if err := json.Unmarshal([]byte(mNotion.RequestBody), &bodyMap); err != nil {
		t.Fatalf("expected valid JSON RequestBody, got %q (%v)", mNotion.RequestBody, err)
	}
	pageObj, _ := bodyMap["page"].(map[string]any)
	if pageObj["id"] != "201029b2-3666-8096-9986-e484d1aa4373" {
		t.Fatalf("expected hyphenated UUID 201029b2-3666-8096-9986-e484d1aa4373, got %v", pageObj["id"])
	}

	// www.notion.so with workspace segment
	notionSoURL := "https://www.notion.so/acme/Public-Handbook-201029b2366680969986e484d1aa4373"
	mNotionSo, okSo := ResolveDeclarativeTwin(notionSoURL)
	if !okSo || mNotionSo == nil || mNotionSo.FetchURL != "https://www.notion.so/api/v3/loadCachedPageChunk" {
		t.Fatalf("expected www.notion.so twin match, got ok=%v match=%+v", okSo, mNotionSo)
	}

	// Marketing page without UUID must NOT match Notion twin
	if _, okMkt := ResolveDeclarativeTwin("https://www.notion.so/pricing"); okMkt {
		t.Fatalf("expected https://www.notion.so/pricing not to match Notion page chunk twin")
	}

	// PSL safety: wildcard *.notion.site in domains must be rejected by ValidateDeclarativeManifests
	badNotion := DeclarativeAdapterManifest{
		ID:          "bad-notion",
		Name:        "Bad Notion",
		Category:    "developer",
		Description: "Invalid PSL wildcard test",
		Domains:     []string{"*.notion.site"},
		ExampleURLs: []string{notionSiteURL},
		HTMLRoutes:  []DeclarativeHTMLRouteSpec{{Mode: "notion_public_site_html"}},
	}
	if err := ValidateDeclarativeManifests([]DeclarativeAdapterManifest{badNotion}); err == nil {
		t.Fatalf("expected ValidateDeclarativeManifests to reject *.notion.site")
	}
}

func TestWave2bHelpCenters_FreshdeskIntercomHelpScoutKBPack(t *testing.T) {
	// #43 Freshdesk article (no <h1>, .page-title, hidden .plans-table stripped, Modified on date)
	fdHTML := `<!doctype html><html><head><title>Gmail Guide</title><meta property="og:site_name" content="Freshdesk"></head><body>
<main id="fw-main-content" class="fw-main-wrapper">
  <div class="sol-breadcrumb"><a href="/support/solutions">Solutions</a><a href="/support/solutions/folders/1">Email</a></div>
  <div class="article-main">
    <p class="page-title">Setting up your support email in Gmail</p>
    <div class="author-info">Modified on: Wed, 5 Jun, 2024 at 3:22 PM</div>
    <div class="article-content-wrapper fw-content--single-article">
      <div class="plans-table hidden"><p>Secret Plan Noise</p></div>
      <div class="css-article-navigation hidden"><a href="/prev">Prev</a></div>
      <p>Forward incoming support mail to your Freshdesk address.</p>
    </div>
  </div>
</main></body></html>`
	resFD, okFD := ApplyDeclarativeHTMLExtractor(fdHTML, "https://support.freshdesk.com/support/solutions/articles/240170-gmail", "", nil)
	if !okFD || resFD == nil || resFD.ExtractorID != "freshdesk-portal" {
		t.Fatalf("expected freshdesk-portal extraction, got ok=%v res=%+v", okFD, resFD)
	}
	if resFD.Title != "Setting up your support email in Gmail" {
		t.Fatalf("unexpected freshdesk title: %q", resFD.Title)
	}
	if strings.Contains(resFD.Markdown, "Secret Plan Noise") {
		t.Fatalf("expected hidden .plans-table to be stripped from Freshdesk markdown")
	}
	if resFD.PublishedTime == "" {
		t.Fatalf("expected valid parsed Freshdesk modified date")
	}

	// #43 Freshdesk folder 25-record cap
	var folderLinks strings.Builder
	for i := 1; i <= 30; i++ {
		folderLinks.WriteString(fmt.Sprintf(`<li><a class="solution-hyper-link-color" href="/support/solutions/articles/%d-guide">Article %d</a></li>`, 1000+i, i))
	}
	fdFolderHTML := `<!doctype html><html><head><title>Email Folder</title></head><body><p class="page-title">Email Setup</p><ul class="folder-items">` + folderLinks.String() + `</ul></body></html>`
	resFDFolder, okFDFolder := ApplyDeclarativeHTMLExtractor(fdFolderHTML, "https://support.freshdesk.com/support/solutions/folders/275395", "", nil)
	if !okFDFolder || resFDFolder == nil || len(resFDFolder.Records) != 25 || resFDFolder.Total == nil || *resFDFolder.Total != 30 || resFDFolder.Truncated == nil || !*resFDFolder.Truncated {
		t.Fatalf("expected capped 25/30 Freshdesk folder records, got %+v", resFDFolder)
	}

	// #44 Intercom __NEXT_DATA__ article & 404 shell rejection
	icHTML := `<!doctype html><html><head><title>Claude Help</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"breadcrumbs":[{"name":"Getting Started"}],"articleContent":{"title":"What can Claude do?","description":"Overview of Claude capabilities","lastUpdatedDate":"2026-03-16T21:18:04Z","blocks":[{"type":"paragraph","text":"You can use Claude to:"},{"type":"unorderedNestedList","items":[{"content":[{"type":"paragraph","text":"<b>Write</b> clearly."}]}]}]}}}}</script></head><body><main id="docs-main"><h1>What can Claude do?</h1></main></body></html>`
	resIC, okIC := ApplyDeclarativeHTMLExtractor(icHTML, "https://support.claude.com/en/articles/7996845-claude", "", nil)
	if !okIC || resIC == nil || resIC.ExtractorID != "intercom-help" {
		t.Fatalf("expected intercom-help extraction, got ok=%v res=%+v", okIC, resIC)
	}
	if !strings.Contains(resIC.Markdown, "Write") || resIC.PublishedTime != "2026-03-16T21:18:04Z" {
		t.Fatalf("unexpected intercom extraction: %+v", resIC)
	}

	ic404HTML := `<!doctype html><html><head><title>Not Found</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"helpCenterSite":{"customDomain":"support.claude.com"}}}}</script></head><body><h1>Uh oh. That page doesn’t exist.</h1></body></html>`
	if r404, ok404 := ApplyDeclarativeHTMLExtractor(ic404HTML, "https://support.claude.com/en/articles/999999999-missing", "", nil); ok404 && r404 != nil && r404.ExtractorID == "intercom-help" {
		t.Fatalf("expected Intercom 404 page to be rejected, got %+v", r404)
	}

	// #45 Help Scout Docs article + #errorContainer negative
	hsHTML := `<!doctype html><html><head><title>DKIM Setup</title><script type="application/ld+json">{"@type":"BreadcrumbList","itemListElement":[{"name":"Docs"},{"name":"Email"}]}</script></head><body><article id="fullArticle"><h1 class="title">Use DKIM for Email</h1><div class="printArticle">Print</div><p>Add the CNAME record to DNS.</p><div class="articleRatings">Was this helpful?</div><time class="lu" datetime=2026-11-05 >Updated on November 5, 2026</time></article></body></html>`
	resHS, okHS := ApplyDeclarativeHTMLExtractor(hsHTML, "https://docs.helpscout.com/article/666-dkim", "", nil)
	if !okHS || resHS == nil || resHS.ExtractorID != "helpscout-docs" || resHS.PublishedTime != "2026-11-05" {
		t.Fatalf("expected helpscout-docs extraction with date 2026-11-05, got ok=%v res=%+v", okHS, resHS)
	}
	if strings.Contains(resHS.Markdown, "Was this helpful?") {
		t.Fatalf("expected .articleRatings stripped from Help Scout output")
	}
	hs404 := `<!doctype html><html><head><title>Docs - Not Found</title></head><body><section id="errorContainer"><h1>Page Not Found</h1></section></body></html>`
	if rHS404, okHS404 := ApplyDeclarativeHTMLExtractor(hs404, "https://docs.helpscout.com/article/99999999-missing", "", nil); okHS404 && rHS404 != nil && rHS404.ExtractorID == "helpscout-docs" {
		t.Fatalf("expected Help Scout #errorContainer to be rejected")
	}

	// #46 Helpjuice ignores hidden h1.intro.center and rejects /users/sign_in login wall
	hjHTML := `<!doctype html><html><head><title>KB Guide</title></head><body><h1 class="intro center">Sign Up Modal</h1><h1 class="article-title">What is a Knowledge Base?</h1><p class="article-description">Centralized documentation hub.</p><div class="author"><a class="last_updated">10/14/2026</a></div><div class="helpjuice-article-body-content helpjuice-editor-content"><p>A knowledge base stores self-serve guides.</p></div></body></html>`
	resHJ, okHJ := ApplyDeclarativeHTMLExtractor(hjHTML, "https://help.helpjuice.com/getting-started/what-is-a-knowledge-base", "", nil)
	if !okHJ || resHJ == nil || resHJ.ExtractorID != "kb-platform-pack" || resHJ.Title != "What is a Knowledge Base?" {
		t.Fatalf("expected Helpjuice title 'What is a Knowledge Base?', got ok=%v res=%+v", okHJ, resHJ)
	}
	hjLogin := `<!doctype html><html><head><title>Helpjuice Login</title><meta name="robots" content="noindex"></head><body><h1>Welcome Back!</h1><form action="/users/sign_in"></form></body></html>`
	if rHJL, okHJL := ApplyDeclarativeHTMLExtractor(hjLogin, "https://helpjuice.com/users/sign_in", "", nil); okHJL && rHJL != nil && rHJL.ExtractorID == "kb-platform-pack" {
		t.Fatalf("expected Helpjuice /users/sign_in login page to be rejected")
	}
}

func TestWave2bHelpCenters_ServiceNowSalesforceConfluenceNotion(t *testing.T) {
	// #47 ServiceNow TechArticle JSON-LD + KB999999999 soft-404 rejection
	snHTML := `<!doctype html><html ng-app="sn.$sp"><head><title>KB0963589 - Now Support Portal</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"TechArticle","headline":"Troubleshooting Mid Server Connectivity","dateModified":"2026-10-12T08:30:00Z","keywords":"mid-server,connectivity","author":{"@type":"Person","name":"Now Support"},"articleBody":"<p>Verify outbound port 443 TLS connectivity.</p>"}</script></head><body><div>Loading...</div></body></html>`
	resSN, okSN := ApplyDeclarativeHTMLExtractor(snHTML, "https://support.servicenow.com/kb?id=kb_article_view&sysparm_article=KB0963589", "", nil)
	if !okSN || resSN == nil || resSN.ExtractorID != "servicenow-kb" {
		t.Fatalf("expected servicenow-kb extraction, got ok=%v res=%+v", okSN, resSN)
	}
	if !strings.Contains(resSN.Markdown, "Verify outbound port 443 TLS connectivity") {
		t.Fatalf("expected TechArticle articleBody in markdown, got %q", resSN.Markdown)
	}
	snSoft404 := `<!doctype html><html ng-app="sn.$sp"><head><title>Knowledge Article View - Now Support Portal</title></head><body><div>Loading...</div></body></html>`
	if rSN404, okSN404 := ApplyDeclarativeHTMLExtractor(snSoft404, "https://support.servicenow.com/kb?id=kb_article_view&sysparm_article=KB999999999", "", nil); okSN404 && rSN404 != nil && rSN404.ExtractorID == "servicenow-kb" {
		t.Fatalf("expected ServiceNow KB999999999 soft-404 shell to be rejected")
	}

	// #48 Salesforce Knowledge hydrated DOM vs unhydrated Aura error shell & /s/login
	sfAuraErr := `<!doctype html><html><head><title>Salesforce Help</title><script type="application/ld+json">{"@type":"WebSite","name":"Salesforce Help"}</script></head><body><script>/* markup://siteforce:communityApp */</script><div>Salesforce Help Loading × Sorry to interrupt CSS Error Refresh</div></body></html>`
	if rSFerr, okSFerr := ApplyDeclarativeHTMLExtractor(sfAuraErr, "https://help.salesforce.com/s/articleView?id=000391748&type=1", "", nil); okSFerr && rSFerr != nil && rSFerr.ExtractorID == "salesforce-knowledge" {
		t.Fatalf("expected unhydrated Salesforce Aura error shell to be rejected, got %+v", rSFerr)
	}
	sfLogin := `<!doctype html><html><head><title>Login</title></head><body><script>window.location="https://help.salesforce.com/s/login?ec=302&startURL=%2Fsitemap.xml";</script></body></html>`
	if rSFL, okSFL := ApplyDeclarativeHTMLExtractor(sfLogin, "https://help.salesforce.com/s/login?ec=302", "", nil); okSFL && rSFL != nil && rSFL.ExtractorID == "salesforce-knowledge" {
		t.Fatalf("expected Salesforce /s/login auth-wall to be rejected")
	}
	sfHydrated := `<!doctype html><html><head><title>Warranty Checklist | Salesforce</title></head><body><div class="selfServiceArticleLayout"><h1>Warranty Checklist</h1><div class="forceCommunityRichText"><p>Attach proof of purchase and serial photo.</p></div></div></body></html>`
	resSF, okSF := ApplyDeclarativeHTMLExtractor(sfHydrated, "https://help.salesforce.com/s/articleView?id=000391748&type=1", "", nil)
	if !okSF || resSF == nil || resSF.ExtractorID != "salesforce-knowledge" || !strings.Contains(resSF.Markdown, "Attach proof of purchase") {
		t.Fatalf("expected hydrated salesforce-knowledge extraction, got ok=%v res=%+v", okSF, resSF)
	}

	// #49 Confluence v1 JSON + 403/404 rejection
	confURL := "https://openmrs.atlassian.net/wiki/spaces/docs/pages/25462110/Reporting+Module"
	mConf, _ := ResolveDeclarativeTwin(confURL)
	confPayload := `{"id":"25462110","type":"page","status":"current","title":"Reporting Module","space":{"key":"docs","name":"Documentation"},"version":{"number":14,"when":"2017-12-17T01:19:15.000Z","by":{"publicName":"Contributor"}},"ancestors":[{"title":"OpenMRS Documentation"}],"body":{"view":{"value":"<div class=\"contentLayout2\"><p>Generates cohort reports.</p></div>"}}}`
	docConf, okDC := mConf.Format(confPayload)
	if !okDC || docConf == nil || docConf.Title != "Reporting Module" || !strings.Contains(docConf.Markdown, "Generates cohort reports") {
		t.Fatalf("expected confluence-public JSON formatting, got ok=%v doc=%+v", okDC, docConf)
	}
	if bad403, ok403 := mConf.Format(`{"statusCode":403,"message":"403 FORBIDDEN \"Request rejected because caller cannot access Confluence\""}`); ok403 || bad403 != nil {
		t.Fatalf("expected Confluence 403 JSON to be rejected")
	}
	if bad404, ok404 := mConf.Format(`{"statusCode":404,"message":"com.atlassian.confluence.api.service.exceptions.NotFoundException"}`); ok404 || bad404 != nil {
		t.Fatalf("expected Confluence 404 NotFoundException to be rejected")
	}

	// #50 Notion loadCachedPageChunk JSON + empty recordMap & empty <title>Notion</title> SPA rejection
	notionURL := "https://matt-mike.notion.site/Matt-Mike-Data-Analyst-Portfolio-201029b2366680969986e484d1aa4373"
	mNotion, _ := ResolveDeclarativeTwin(notionURL)
	notionPayload := `{"cursor":{"stack":[]},"recordMap":{"__version__":3,"block":{"201029b2-3666-8096-9986-e484d1aa4373":{"value":{"value":{"id":"201029b2-3666-8096-9986-e484d1aa4373","type":"page","properties":{"title":[["Portfolio Overview"]]},"content":["col-list-1"]}}},"col-list-1":{"value":{"value":{"id":"col-list-1","type":"column_list","content":["col-1"]}}},"col-1":{"value":{"value":{"id":"col-1","type":"column","content":["hdr-1","txt-1","bm-1"]}}},"hdr-1":{"value":{"value":{"id":"hdr-1","type":"header","properties":{"title":[["Projects"]]}}}},"txt-1":{"value":{"value":{"id":"txt-1","type":"text","properties":{"title":[["Built SQL analytics dashboards."]]}}}},"bm-1":{"value":{"value":{"id":"bm-1","type":"bookmark","properties":{"title":[["GitHub"]],"link":[["https://github.com/example"]]}}}}}}}`
	docNotion, okDN := mNotion.Format(notionPayload)
	if !okDN || docNotion == nil || docNotion.Title != "Portfolio Overview" {
		t.Fatalf("expected notion-public-site JSON formatting, got ok=%v doc=%+v", okDN, docNotion)
	}
	if !strings.Contains(docNotion.Markdown, "## Projects") || !strings.Contains(docNotion.Markdown, "Built SQL analytics dashboards.") {
		t.Fatalf("expected nested column_list/column blocks in Notion markdown, got %q", docNotion.Markdown)
	}
	if emptyDoc, okEmpty := mNotion.Format(`{"cursor":{"stack":[]},"recordMap":{"__version__":3}}`); okEmpty || emptyDoc != nil {
		t.Fatalf("expected empty Notion recordMap soft-404 to be rejected")
	}
	notionSPA := `<!doctype html><html><head><title>Notion</title><meta property="og:url" content="https://app.notion.com"></head><body><div id="notion-app"></div><script>__notion_html_async.push("requiredRedirectMetadata",{"pageId":"201029b2-3666-8096-9986-e484d1aa4373"});</script></body></html>`
	if rNSPA, okNSPA := ApplyDeclarativeHTMLExtractor(notionSPA, notionURL, "", nil); okNSPA && rNSPA != nil && rNSPA.ExtractorID == "notion-public-site" {
		t.Fatalf("expected empty <title>Notion</title> SPA shell to fail closed")
	}
}

func TestWave2bHelpCenters_RemediationRegressions(t *testing.T) {
	// 1. Zero non-KB preemption across universal-engine extractors
	intercomWidgetBlog := `<!doctype html><html><head><title>Gravel Tire Pressure</title><script src="https://widget.intercom.io/widget/abc123"></script><script src="https://js.intercomcdn.com/shim.latest.js"></script></head><body><article><h1>Gravel Tire Pressure</h1><p>Run 35 psi for 40mm tubeless tires on mixed gravel roads.</p></article></body></html>`
	if res, ok := ApplyDeclarativeHTMLExtractor(intercomWidgetBlog, "https://cyclingblog.example.com/guides/tire-pressure", "", nil); ok && res != nil && res.ExtractorID == "intercom-help" {
		t.Fatalf("expected generic blog with Intercom widget NOT to match intercom-help, got %+v", res)
	}

	freshdeskMentionBlog := `<!doctype html><html><head><title>Top 5 Helpdesks</title></head><body><article><h1>Top 5 Helpdesks in 2026</h1><p>We tested <a href="https://www.freshdesk.com">freshdesk.com</a> alongside Zendesk and Help Scout.</p></article></body></html>`
	if res, ok := ApplyDeclarativeHTMLExtractor(freshdeskMentionBlog, "https://techblog.example.com/reviews/top-helpdesks", "", nil); ok && res != nil && res.ExtractorID == "freshdesk-portal" {
		t.Fatalf("expected generic blog mentioning freshdesk.com NOT to match freshdesk-portal, got %+v", res)
	}

	serviceNowMarketingBlog := `<!doctype html><html><head><title>Enterprise AI Workflows</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Article","headline":"Enterprise AI Workflows","articleBody":"<p>Corporate marketing post on AI workflows.</p>"}</script></head><body><article><h1>Enterprise AI Workflows</h1><p>Corporate marketing post on AI workflows.</p></article></body></html>`
	if res, ok := ApplyDeclarativeHTMLExtractor(serviceNowMarketingBlog, "https://www.servicenow.com/blogs/2026/enterprise-ai.html", "", nil); ok && res != nil && res.ExtractorID == "servicenow-kb" {
		t.Fatalf("expected www.servicenow.com marketing blog NOT to match servicenow-kb, got %+v", res)
	}

	nonNotionBlockNote := `<!doctype html><html><head><title>Editor Notes</title></head><body><main><article><div data-block-id="blk-123"><p>BlockNote editor content.</p></div></article></main></body></html>`
	if res, ok := ApplyDeclarativeHTMLExtractor(nonNotionBlockNote, "https://notes.example.com/doc/123", "", nil); ok && res != nil && res.ExtractorID == "notion-public-site" {
		t.Fatalf("expected non-Notion page with data-block-id NOT to match notion-public-site, got %+v", res)
	}

	// 2. Large (>220 KB) custom-domain Intercom page with __NEXT_DATA__ near bottom
	padding := strings.Repeat("<!-- pad -->", 22000) // ~264 KB
	largeIntercomHTML := `<!doctype html><html><head><title>Large Help Article</title></head><body><div id="app">` + padding + `</div><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"articleContent":{"title":"Large Custom Domain Guide","blocks":[{"type":"paragraph","text":"Found after 220KB."}]}}}}</script></body></html>`
	resLargeIC, okLargeIC := ApplyDeclarativeHTMLExtractor(largeIntercomHTML, "https://help.customdomain.example.com/en/articles/42-large", "", nil)
	if !okLargeIC || resLargeIC == nil || resLargeIC.ExtractorID != "intercom-help" || !strings.Contains(resLargeIC.Markdown, "Found after 220KB.") {
		t.Fatalf("expected >220KB custom-domain Intercom page to extract __NEXT_DATA__, got ok=%v res=%+v", okLargeIC, resLargeIC)
	}

	// 3. False-negative title & auth/permission fixes
	hs404Topic := `<!doctype html><html><head><title>How to customize your 404 page | Help Scout</title></head><body><article id="fullArticle"><h1 class="title">How to customize your 404 page</h1><p>Navigate to Docs Settings to configure your custom 404 message.</p></article></body></html>`
	resHS404Topic, okHS404Topic := ApplyDeclarativeHTMLExtractor(hs404Topic, "https://docs.acme.helpscoutdocs.com/article/99-customize-404-page", "", nil)
	if !okHS404Topic || resHS404Topic == nil || resHS404Topic.ExtractorID != "helpscout-docs" {
		t.Fatalf("expected Help Scout article about 404 page to extract cleanly, got ok=%v res=%+v", okHS404Topic, resHS404Topic)
	}

	fd404Fix := `<!doctype html><html><head><title>How to fix 404 Not Found errors</title></head><body><div class="article-main"><p class="page-title">How to fix 404 Not Found errors</p><div class="article-content-wrapper fw-content--single-article"><p>Check your DNS CNAME mapping.</p></div></div></body></html>`
	resFD404Fix, okFD404Fix := ApplyDeclarativeHTMLExtractor(fd404Fix, "https://support.acme.freshdesk.com/support/solutions/articles/123-fix-404", "", nil)
	if !okFD404Fix || resFD404Fix == nil || resFD404Fix.ExtractorID != "freshdesk-portal" {
		t.Fatalf("expected Freshdesk troubleshooting 404 Not Found article to extract cleanly, got ok=%v res=%+v", okFD404Fix, resFD404Fix)
	}

	koAccessDenied := `<!doctype html><html><head><title>Troubleshooting Access Denied in S3</title></head><body class="hg-site"><h1 class="hg-article-title">Troubleshooting Access Denied in S3</h1><div class="hg-article-body"><p>Verify IAM bucket policy permissions.</p></div></body></html>`
	resKOAccess, okKOAccess := ApplyDeclarativeHTMLExtractor(koAccessDenied, "https://support.knowledgeowl.com/help/s3-access-denied", "", nil)
	if !okKOAccess || resKOAccess == nil || resKOAccess.ExtractorID != "kb-platform-pack" {
		t.Fatalf("expected KnowledgeOwl Troubleshooting Access Denied article to extract cleanly, got ok=%v res=%+v", okKOAccess, resKOAccess)
	}

	// Genuine 404/error titles must still be rejected
	for _, tc := range []struct {
		url, html string
	}{
		{"https://support.freshdesk.com/support/solutions/articles/999", `<html><head><title>The page you were looking for doesn't exist (404)</title></head><body><h1>Missing</h1></body></html>`},
		{"https://help.helpjuice.com/missing", `<html><head><title>Helpjuice – 404</title></head><body><h1>4o’4!</h1></body></html>`},
		{"https://support.knowledgeowl.com/help/missing", `<html><head><title>Article Not Found | KnowledgeOwl Support</title></head><body><h1>Article Not Found</h1></body></html>`},
		{"https://docs.document360.com/docs/missing", `<html data-d360-site-theme="light"><head><title>Oops! Page not found</title></head><body></body></html>`},
	} {
		if r, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil); ok && r != nil {
			t.Fatalf("expected genuine 404 shell %s to be rejected, got %+v", tc.url, r)
		}
	}

	// Salesforce hydrated KB article with header /s/login link
	sfHeaderLogin := `<!doctype html><html><head><title>SSO Setup | Acme Help</title></head><body><header><a href="/s/login">Log In</a></header><div class="selfServiceArticleLayout"><h1>SSO Setup</h1><div class="forceCommunityRichText"><p>Configure SAML assertions in Setup.</p></div></div></body></html>`
	resSFHeader, okSFHeader := ApplyDeclarativeHTMLExtractor(sfHeaderLogin, "https://acme.my.site.com/s/article/sso-setup", "", nil)
	if !okSFHeader || resSFHeader == nil || resSFHeader.ExtractorID != "salesforce-knowledge" || !strings.Contains(resSFHeader.Markdown, "Configure SAML assertions") {
		t.Fatalf("expected hydrated Salesforce page with header /s/login link to extract cleanly, got ok=%v res=%+v", okSFHeader, resSFHeader)
	}

	// Confluence HTML discussing permission error messages inside .wiki-content / .ak-renderer-document
	confPermDoc := `<!doctype html><html><head><title>Troubleshooting Access | IT Docs</title></head><body><div class="wiki-content"><h1>Troubleshooting Access</h1><p>If users see the error "You don't have permission to view this page" or "not permitted", ask an admin to grant Space Read access.</p></div></body></html>`
	resConfPerm, okConfPerm := ApplyDeclarativeHTMLExtractor(confPermDoc, "https://acme.atlassian.net/wiki/spaces/IT/overview", "", nil)
	if !okConfPerm || resConfPerm == nil || resConfPerm.ExtractorID != "confluence-public" || !strings.Contains(resConfPerm.Markdown, "grant Space Read access") {
		t.Fatalf("expected Confluence doc quoting permission errors inside .wiki-content to extract cleanly, got ok=%v res=%+v", okConfPerm, resConfPerm)
	}
	confReal403 := `<!doctype html><html><head><title>Restricted</title></head><body><div id="main-content"><p>You don't have permission to view this page.</p></div></body></html>`
	if r403, ok403 := ApplyDeclarativeHTMLExtractor(confReal403, "https://acme.atlassian.net/wiki/spaces/SEC/overview", "", nil); ok403 && r403 != nil && r403.ExtractorID == "confluence-public" {
		t.Fatalf("expected Confluence 403 without .wiki-content/.ak-renderer-document to be rejected, got %+v", r403)
	}

	// 4. Intercom & Notion fenced code blocks preserve newlines, brackets, and <...>
	icCodeHTML := `<!doctype html><html><head><title>Code Sample</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"articleContent":{"title":"Code Sample","blocks":[{"type":"code","text":"const x: Array<string> = [\"a\", \"b\"];\r\nconsole.log(x[0]);\n` + "```" + `breakout"}]}}}}</script></head><body></body></html>`
	resICCode, okICCode := ApplyDeclarativeHTMLExtractor(icCodeHTML, "https://support.claude.com/en/articles/123-code", "", nil)
	if !okICCode || resICCode == nil {
		t.Fatalf("expected Intercom code sample extraction")
	}
	if !strings.Contains(resICCode.Markdown, "Array<string> = [\"a\", \"b\"];\nconsole.log(x[0]);\n'''breakout") {
		t.Fatalf("expected Intercom code block to preserve newlines, brackets, and <...>, got:\n%s", resICCode.Markdown)
	}

	// 5. Notion multi-UUID path selects leaf page UUID & code block preserves brackets/newlines/<T>
	multiUUIDURL := "https://www.notion.so/11111111111111111111111111111111/Target-Subpage-201029b2366680969986e484d1aa4373"
	mMulti, okMulti := ResolveDeclarativeTwin(multiUUIDURL)
	if !okMulti || mMulti == nil {
		t.Fatalf("expected multi-UUID Notion URL to match")
	}
	var multiBody map[string]any
	if err := json.Unmarshal([]byte(mMulti.RequestBody), &multiBody); err != nil {
		t.Fatalf("invalid Notion RequestBody: %v", err)
	}
	multiPage, _ := multiBody["page"].(map[string]any)
	if multiPage["id"] != "201029b2-3666-8096-9986-e484d1aa4373" {
		t.Fatalf("expected leaf UUID 201029b2-3666-8096-9986-e484d1aa4373, got %v", multiPage["id"])
	}
	notionCodePayload := `{"recordMap":{"__version__":3,"block":{"201029b2-3666-8096-9986-e484d1aa4373":{"value":{"value":{"id":"201029b2-3666-8096-9986-e484d1aa4373","type":"page","properties":{"title":[["Code Page"]]},"content":["code-1"]}}},"code-1":{"value":{"value":{"id":"code-1","type":"code","properties":{"language":[["typescript"]],"title":[["const xs: List<number> = [1, 2];\r\nconsole.log(xs[0]);\n` + "```" + `breakout"]]}}}}}}}`
	docNCode, okNCode := mMulti.Format(notionCodePayload)
	if !okNCode || docNCode == nil {
		t.Fatalf("expected Notion code payload formatting")
	}
	if !strings.Contains(docNCode.Markdown, "```typescript\nconst xs: List<number> = [1, 2];\nconsole.log(xs[0]);\n'''breakout\n```") {
		t.Fatalf("expected Notion code block to preserve newlines, brackets, and <...>, got:\n%s", docNCode.Markdown)
	}

	// 6. Confluence REST JSON with empty body must return nil/false instead of metadata-only stub
	mConfDirect, _ := ResolveDeclarativeTwin("https://acme.atlassian.net/wiki/rest/api/content/25462110")
	if stubDoc, okStub := mConfDirect.Format(`{"id":"25462110","type":"page","status":"current","title":"Empty Body Page","space":{"key":"DOCS","name":"Docs"},"version":{"number":1}}`); okStub || stubDoc != nil {
		t.Fatalf("expected Confluence JSON without body to be rejected, got ok=%v doc=%+v", okStub, stubDoc)
	}
}

func TestWave2bHelpCenters_Group5C_404BypassAndStyleScriptGating(t *testing.T) {
	// All 7 Group 5C 404-bypass payloads + separator-anchored error titles must be rejected
	for _, tc := range []struct {
		name string
		url  string
		html string
	}{
		{
			name: "intercom-script-DocsArticle-bypass",
			url:  "https://support.claude.com/en/articles/999999999-missing",
			html: `<!doctype html><html><head><title>Page Not Found | Claude Help</title><script>window.__THEME__ = { articleClass: "DocsArticle_container" };</script></head><body><article><h1>Page Not Found</h1><p>We could not find the article you requested.</p></article></body></html>`,
		},
		{
			name: "confluence-script-wiki-content-bypass",
			url:  "https://acme.atlassian.net/wiki/spaces/DOCS/pages/999999999/Missing",
			html: `<!doctype html><html><head><title>Page Not Found - Confluence</title><script>window.AJS_CLASSES = ["wiki-content", "ak-renderer-document"];</script></head><body><main><p>The page you are looking for could not be found.</p></main></body></html>`,
		},
		{
			name: "knowledgeowl-style-hg-article-body-bypass",
			url:  "https://support.knowledgeowl.com/help/missing-article",
			html: `<!doctype html><html><head><title>404 - Page Not Found | Acme Support</title><style>.hg-article-body { display: block; }</style></head><body class="hg-site"><div class="hg-article-body"><p>The article you requested could not be found.</p></div></body></html>`,
		},
		{
			name: "salesforce-script-forceCommunityRichText-bypass",
			url:  "https://help.salesforce.com/s/articleView?id=999999999",
			html: `<!doctype html><html><head><title>Page Not Found | Salesforce Help</title><script>window.__SF__ = "forceCommunityRichText";</script></head><body><div class="article-content"><p>This article is no longer available.</p></div></body></html>`,
		},
		{
			name: "freshdesk-style-article-content-wrapper-bypass",
			url:  "https://support.freshdesk.com/support/solutions/articles/999",
			html: `<!doctype html><html><head><title>404 - Page Not Found | Acme Support</title><style>.article-content-wrapper { padding: 20px; }</style></head><body><article><h1>Page Not Found</h1><p>Sorry, we could not find that article.</p></article></body></html>`,
		},
		{
			name: "helpscout-site-dash-page-not-found",
			url:  "https://docs.acme.helpscoutdocs.com/article/999999-missing",
			html: `<!doctype html><html><head><title>Acme Docs - Page Not Found</title></head><body><article id="fullArticle"><p>Sorry, we could not find this help article.</p></article></body></html>`,
		},
		{
			name: "intercom-custom-domain-help-dash-page-not-found",
			url:  "https://support.acme.com/en/articles/999-missing",
			html: `<!doctype html><html><head><title>Acme Help - Page Not Found</title><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"helpCenterSite":{"customDomain":"support.acme.com"}}}}</script></head><body><article><h1>Page Not Found</h1><p>No article at this URL.</p></article></body></html>`,
		},
		{
			name: "separator-pipe-article-not-found",
			url:  "https://docs.acme.helpscoutdocs.com/article/999-missing",
			html: `<!doctype html><html><head><title>Acme | Article Not Found</title></head><body><article id="fullArticle"><p>Missing help article.</p></article></body></html>`,
		},
		{
			name: "separator-colon-access-denied",
			url:  "https://support.freshdesk.com/support/solutions/articles/999",
			html: `<!doctype html><html><head><title>Acme : Access Denied</title></head><body><div class="article-content-wrapper"><p>Private portal.</p></div></body></html>`,
		},
		{
			name: "generic-title-exact-h1-error-heading-page-not-found",
			url:  "https://support.freshdesk.com/support/solutions/articles/999",
			html: `<!doctype html><html><head><title>Acme Support</title></head><body><article><h1>Page Not Found</h1><p>Missing article.</p></article></body></html>`,
		},
		{
			name: "generic-title-exact-h1-error-heading-access-denied",
			url:  "https://acme.atlassian.net/wiki/spaces/DOCS/pages/999/Missing",
			html: `<!doctype html><html><head><title>Acme Docs</title></head><body><main><h1>Access Denied</h1><p>Restricted page.</p></main></body></html>`,
		},
		{
			name: "permission-403-spoofed-by-style-marker",
			url:  "https://support.knowledgeowl.com/help/restricted",
			html: `<!doctype html><html><head><title>Acme Support</title><style>.hg-article-body{display:block;}</style></head><body><main><p>You don't have permission to access this page.</p></main></body></html>`,
		},
		{
			name: "non-kb-host-style-script-bundle-mentions-no-spoof",
			url:  "https://example.com/blog/css-classes",
			html: `<!doctype html><html><head><title>CSS Reference</title><style>.DocsArticle_wrap, .wiki-content, .article-content-wrapper, .hg-article-body, .forceCommunityRichText { margin: 0; }</style><script>const tokens = ["DocsArticle_", "wiki-content", "article-content-wrapper", "hg-article-body", "forceCommunityRichText"];</script></head><body><article><h1>CSS Reference</h1><p>General web post.</p></article></body></html>`,
		},
	} {
		if res, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil); ok && res != nil {
			t.Fatalf("[%s] expected rejection (nil), got extractorId=%q title=%q", tc.name, res.ExtractorID, res.Title)
		}
	}

	// Valid troubleshooting articles with 404 / Not Found / Access Denied / permission prose must still extract cleanly
	permDoc := `<!doctype html><html><head><title>Troubleshooting S3 Permissions | IT Docs</title></head><body><div class="wiki-content"><h1>Troubleshooting S3 Permissions</h1><p>If users see "You don't have permission to access this bucket", verify the IAM bucket policy.</p></div></body></html>`
	resPerm, okPerm := ApplyDeclarativeHTMLExtractor(permDoc, "https://acme.atlassian.net/wiki/spaces/IT/overview", "", nil)
	if !okPerm || resPerm == nil || resPerm.ExtractorID != "confluence-public" || !strings.Contains(resPerm.Markdown, "IAM bucket policy") {
		t.Fatalf("expected valid Confluence doc quoting permission prose to extract cleanly, got ok=%v res=%+v", okPerm, resPerm)
	}

	fix404 := `<!doctype html><html><head><title>How to fix 404 Not Found errors</title></head><body><div class="article-main"><p class="page-title">How to fix 404 Not Found errors</p><div class="article-content-wrapper fw-content--single-article"><p>Update your DNS CNAME target.</p></div></div></body></html>`
	res404, ok404 := ApplyDeclarativeHTMLExtractor(fix404, "https://support.acme.freshdesk.com/support/solutions/articles/123-fix-404", "", nil)
	if !ok404 || res404 == nil || res404.ExtractorID != "freshdesk-portal" {
		t.Fatalf("expected valid 404 troubleshooting article to extract cleanly, got ok=%v res=%+v", ok404, res404)
	}
}

func TestWave2bHelpCenters_Group6_CommentSkip403AndTitleEdgeFixes(t *testing.T) {
	// 1. stripHTMLDropTagsDeclHTML skips HTML comments containing <script> / <style> without truncating body
	for _, tc := range []struct {
		name      string
		url       string
		html      string
		wantID    string
		wantTitle string
		wantText  string
	}{
		{
			name:      "freshdesk-custom-domain-comment-with-script",
			url:       "https://kb.custom.example.com/support/solutions/articles/1-valid",
			html:      `<!doctype html><html><head><title>Valid Guide</title><!-- <script> --></head><body><div class="article-content-wrapper"><h1>Valid Guide</h1><p>Real Freshdesk KB content.</p></div></body></html>`,
			wantID:    "freshdesk-portal",
			wantTitle: "Valid Guide",
			wantText:  "Real Freshdesk KB content.",
		},
		{
			name:      "confluence-custom-domain-comment-with-style",
			url:       "https://wiki.custom.example.com/display/ENG/Runbook",
			html:      `<!doctype html><html><head><title>Runbook</title><!-- legacy <style> --></head><body><div class="wiki-content"><h1>Runbook</h1><p>Real Confluence KB content.</p></div></body></html>`,
			wantID:    "confluence-public",
			wantTitle: "Runbook",
			wantText:  "Real Confluence KB content.",
		},
		{
			name:      "colon-subtitled-404-error-guide",
			url:       "https://support.acme.freshdesk.com/support/solutions/articles/102-debug-404",
			html:      `<!doctype html><html><head><title>404 Error: How to Debug Missing Routes</title></head><body><div class="article-content-wrapper"><h1>404 Error: How to Debug Missing Routes</h1><p>Check your ingress rewrite rules.</p></div></body></html>`,
			wantID:    "freshdesk-portal",
			wantTitle: "404 Error: How to Debug Missing Routes",
			wantText:  "Check your ingress rewrite rules.",
		},
		{
			name:      "colon-subtitled-access-denied-guide",
			url:       "https://support.knowledgeowl.com/help/iam-access-denied",
			html:      `<!doctype html><html><head><title>Access Denied: Troubleshooting IAM Roles</title></head><body class="hg-site"><h1 class="hg-article-title">Access Denied: Troubleshooting IAM Roles</h1><div class="hg-article-body"><p>Attach the sts:AssumeRole policy.</p></div></body></html>`,
			wantID:    "kb-platform-pack",
			wantTitle: "Access Denied: Troubleshooting IAM Roles",
			wantText:  "Attach the sts:AssumeRole policy.",
		},
		{
			name:      "valid-403-forbidden-troubleshooting-guide",
			url:       "https://support.acme.freshdesk.com/support/solutions/articles/103-nginx-403",
			html:      `<!doctype html><html><head><title>How to fix 403 Forbidden errors in nginx</title></head><body><div class="article-content-wrapper"><h1>How to fix 403 Forbidden errors in nginx</h1><p>Check directory permissions and index directive.</p></div></body></html>`,
			wantID:    "freshdesk-portal",
			wantTitle: "How to fix 403 Forbidden errors in nginx",
			wantText:  "Check directory permissions",
		},
		{
			name:      "long-confluence-doc-mentioning-permission-error",
			url:       "https://acme.atlassian.net/wiki/spaces/SEC/pages/42/Permissions",
			html:      `<!doctype html><html><head><title>Space Permissions Guide</title></head><body><div class="wiki-content"><h1>Space Permissions Guide</h1><p>Confluence space administrators manage read and write permissions for external teams. When onboarding contractors, verify group memberships before sharing deep links so users do not encounter you don't have permission to access this page errors during launch week. Always audit space permissions quarterly and remove stale contractor groups to maintain least privilege.</p></div></body></html>`,
			wantID:    "confluence-public",
			wantTitle: "Space Permissions Guide",
			wantText:  "least privilege",
		},
	} {
		res, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil)
		if !ok || res == nil || res.ExtractorID != tc.wantID || res.Title != tc.wantTitle || !strings.Contains(res.Markdown, tc.wantText) {
			t.Fatalf("[%s] expected extractor=%q title=%q text=%q, got ok=%v res=%+v", tc.name, tc.wantID, tc.wantTitle, tc.wantText, ok, res)
		}
	}

	// Direct stripHTMLDropTagsDeclHTML sanity check (commented <script>/<style> & unclosed comment)
	strippedCommentScript := stripScriptsStylesNoscriptDeclHTML(`<head><!-- <script> --></head><body><div class="wiki-content">OK</div></body>`)
	if !strings.Contains(strippedCommentScript, "wiki-content") {
		t.Fatalf("expected stripScriptsStylesNoscriptDeclHTML to preserve body after <!-- <script> -->, got %q", strippedCommentScript)
	}
	strippedUnclosed := stripScriptsStylesNoscriptDeclHTML(`<div>keep</div><!-- unclosed <script>`)
	if !strings.Contains(strippedUnclosed, "<div>keep</div>") {
		t.Fatalf("expected stripScriptsStylesNoscriptDeclHTML to preserve content before unclosed comment, got %q", strippedUnclosed)
	}

	// 2. Rejected Group 6 403/permission/SVG-title/punctuation/h2/main soft-404 cases
	for _, tc := range []struct {
		name string
		url  string
		html string
	}{
		{
			name: "freshdesk-403-forbidden-title",
			url:  "https://support.freshdesk.com/support/solutions/articles/999-forbidden",
			html: `<!doctype html><html><head><title>403 Forbidden</title></head><body><div class="article-content-wrapper"><p>You are not authorized to view this article.</p></div></body></html>`,
		},
		{
			name: "intercom-403-forbidden-title-and-h1",
			url:  "https://support.claude.com/en/articles/999-forbidden",
			html: `<!doctype html><html><head><title>403 Forbidden</title></head><body><article class="DocsArticle_body"><h1>403 Forbidden</h1><p>You do not have access.</p></article></body></html>`,
		},
		{
			name: "confluence-generic-title-h1-403-forbidden",
			url:  "https://acme.atlassian.net/wiki/spaces/SEC/pages/999/Restricted",
			html: `<!doctype html><html><head><title>Acme Docs</title></head><body><div class="wiki-content"><h1>403 Forbidden</h1><p>Access to this space is restricted.</p></div></body></html>`,
		},
		{
			name: "freshdesk-sorry-you-dont-have-permission",
			url:  "https://support.freshdesk.com/support/solutions/articles/999-restricted",
			html: `<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><p>Sorry, you don't have permission to access this page.</p></div></body></html>`,
		},
		{
			name: "svg-title-before-page-not-found-title",
			url:  "https://support.freshdesk.com/support/solutions/articles/999-svg",
			html: `<!doctype html><html><head><svg><title>Logo</title></svg><title>Page Not Found | Acme</title></head><body><div class="article-content-wrapper"><p>Missing article.</p></div></body></html>`,
		},
		{
			name: "helpscout-site-dash-page-not-found-bang",
			url:  "https://docs.acme.helpscoutdocs.com/article/999-bang",
			html: `<!doctype html><html><head><title>Acme Docs - Page Not Found!</title></head><body><article id="fullArticle"><p>Missing article.</p></article></body></html>`,
		},
		{
			name: "h2-page-not-found-generic-title",
			url:  "https://support.freshdesk.com/support/solutions/articles/999-h2",
			html: `<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><h2>Page Not Found</h2><p>The article you requested could not be found.</p></div></body></html>`,
		},
		{
			name: "confluence-generic-title-main-soft-404-no-h1",
			url:  "https://acme.atlassian.net/wiki/spaces/DOCS/pages/999/Missing",
			html: `<!doctype html><html><head><title>Confluence</title></head><body><main><p>The page you are looking for could not be found.</p></main></body></html>`,
		},
	} {
		if res, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil); ok && res != nil {
			t.Fatalf("[%s] expected rejection (nil), got extractorId=%q title=%q", tc.name, res.ExtractorID, res.Title)
		}
	}
}

func TestWave2bHelpCenters_Group7_H2SubsectionsAndPortalWrapperSoft404(t *testing.T) {
	// 1. Multi-section KB articles with valid <h1> and <h2> error-status subheadings must extract cleanly
	for _, tc := range []struct {
		name      string
		url       string
		html      string
		wantID    string
		wantTitle string
		wantText  string
	}{
		{
			name:      "freshdesk-multi-section-h2-403-404",
			url:       "https://support.acme.freshdesk.com/support/solutions/articles/105-http-error-codes",
			html:      `<!doctype html><html><head><title>Common HTTP API Error Codes | Acme Docs</title></head><body><div class="article-content-wrapper"><h1>Common HTTP API Error Codes</h1><p>Use this reference to diagnose API responses.</p><h2>403 Forbidden</h2><p>Your API token lacks the required scope.</p><h2>404 Not Found</h2><p>The requested resource ID does not exist.</p></div></body></html>`,
			wantID:    "freshdesk-portal",
			wantTitle: "Common HTTP API Error Codes",
			wantText:  "required scope",
		},
		{
			name:      "confluence-multi-section-h2-access-denied-not-found",
			url:       "https://acme.atlassian.net/wiki/spaces/ENG/pages/55/Cloud-Errors",
			html:      `<!doctype html><html><head><title>Troubleshooting Cloud Errors | Eng Wiki</title></head><body><div class="wiki-content"><h1>Troubleshooting Cloud Errors</h1><p>Common error headings you may encounter in logs:</p><h2>Access Denied</h2><p>Check IAM role trust policy.</p><h2>Not Found</h2><p>Verify region endpoint.</p></div></body></html>`,
			wantID:    "confluence-public",
			wantTitle: "Troubleshooting Cloud Errors",
			wantText:  "trust policy",
		},
		{
			name:      "valid-kb-quoting-this-page-could-not-be-found-inside-paragraph",
			url:       "https://acme.atlassian.net/wiki/spaces/DOCS/pages/56/Missing-Page-Debug",
			html:      `<!doctype html><html><head><title>Debugging Missing Pages | Eng Wiki</title></head><body><div class="wiki-content"><h1>Debugging Missing Pages</h1><p>If a user reports "Sorry, this page could not be found." or "We could not find the resource", verify space permissions and page restrictions before escalating.</p></div></body></html>`,
			wantID:    "confluence-public",
			wantTitle: "Debugging Missing Pages",
			wantText:  "page restrictions",
		},
	} {
		res, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil)
		if !ok || res == nil || res.ExtractorID != tc.wantID || res.Title != tc.wantTitle || !strings.Contains(res.Markdown, tc.wantText) {
			t.Fatalf("[%s] expected extractor=%q title=%q text=%q, got ok=%v res=%+v", tc.name, tc.wantID, tc.wantTitle, tc.wantText, ok, res)
		}
	}

	// 2. Soft-404 messages inside portal wrappers & empty-h1 + h2 error headings must be rejected
	for _, tc := range []struct {
		name string
		url  string
		html string
	}{
		{
			name: "freshdesk-wrapper-sorry-this-page-could-not-be-found",
			url:  "https://support.freshdesk.com/support/solutions/articles/995-missing",
			html: `<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><p>Sorry, this page could not be found.</p></div></body></html>`,
		},
		{
			name: "confluence-wrapper-sorry-this-page-could-not-be-found",
			url:  "https://acme.atlassian.net/wiki/spaces/DOCS/pages/995/Missing",
			html: `<!doctype html><html><head><title>Confluence</title></head><body><div class="wiki-content"><p>Sorry, this page could not be found.</p></div></body></html>`,
		},
		{
			name: "freshdesk-wrapper-we-couldnt-find-curly-apostrophe",
			url:  "https://support.freshdesk.com/support/solutions/articles/996-missing",
			html: `<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><p>We’re sorry, we couldn’t find that article.</p></div></body></html>`,
		},
		{
			name: "confluence-wrapper-this-article-cant-be-found",
			url:  "https://acme.atlassian.net/wiki/spaces/DOCS/pages/996/Missing",
			html: `<!doctype html><html><head><title>Confluence</title></head><body><div class="wiki-content"><p>Oops! This article can't be found.</p></div></body></html>`,
		},
		{
			name: "empty-h1-with-h2-page-not-found-still-rejected",
			url:  "https://support.freshdesk.com/support/solutions/articles/997-empty-h1",
			html: `<!doctype html><html><head><title>Acme Support</title></head><body><div class="article-content-wrapper"><h1>   </h1><h2>Page Not Found</h2><p>Missing article.</p></div></body></html>`,
		},
	} {
		if res, ok := ApplyDeclarativeHTMLExtractor(tc.html, tc.url, "", nil); ok && res != nil {
			t.Fatalf("[%s] expected rejection (nil), got extractorId=%q title=%q", tc.name, res.ExtractorID, res.Title)
		}
	}
}

func TestWave2bIntercomIntlAndConfluenceLargeStyles(t *testing.T) {
	// 1. Intercom Next.js intl bundle contains "Uh oh." / "That page doesn't exist." translation strings on valid articles
	intercomIntlHTML := `<!doctype html><html><head><title>Using Claude | Claude Help Center</title></head><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"intl":{"messages":{"errors.not_found":"Uh oh. That page doesn't exist."}},"articleContent":{"title":"Using Claude","description":"Starter guide.","blocks":[{"type":"paragraph","text":"Ask Claude a question."}]}}}}</script><article><div class="intercom-interblocks"><h1>Using Claude</h1><p>Ask Claude a question.</p></div></article></body></html>`
	resI, okI := ApplyDeclarativeHTMLExtractor(intercomIntlHTML, "https://support.claude.com/en/articles/7996845-using-claude", "", nil)
	if !okI || resI == nil || resI.ExtractorID != "intercom-help" || resI.Title != "Using Claude" || !strings.Contains(resI.Markdown, "Ask Claude a question.") {
		t.Fatalf("expected valid Intercom article with __NEXT_DATA__ intl dictionary not to false-negative, got ok=%v res=%+v", okI, resI)
	}
	intercomVisible404 := `<!doctype html><html><head><title>Claude Help Center</title></head><body><main><h1>Uh oh.</h1><p>That page doesn't exist.</p></main></body></html>`
	if resI404, okI404 := ApplyDeclarativeHTMLExtractor(intercomVisible404, "https://support.claude.com/en/articles/000-missing", "", nil); okI404 || resI404 != nil {
		t.Fatalf("expected visible Intercom 404 body to still be rejected, got %+v", resI404)
	}

	// 2. Confluence Cloud with >550KB of inline <style> before .ak-renderer-document must still match & extract
	bigStyle := "<style>" + strings.Repeat(".css-x{color:#000;}", 30000) + "</style>"
	confLargeHTML := `<!doctype html><html><head><title>Docs Overview - OpenMRS</title>` + bigStyle + `</head><body><main><div class="ak-renderer-document"><h1>Docs Overview</h1><p>OpenMRS architecture and setup guide.</p></div></main></body></html>`
	resC, okC := ApplyDeclarativeHTMLExtractor(confLargeHTML, "https://openmrs.atlassian.net/wiki/spaces/docs/overview", "", nil)
	if !okC || resC == nil || resC.ExtractorID != "confluence-public" || !strings.Contains(resC.Markdown, "OpenMRS architecture and setup guide.") {
		t.Fatalf("expected Confluence extraction past >512KB inline <style>, got ok=%v res=%+v", okC, resC)
	}
}
