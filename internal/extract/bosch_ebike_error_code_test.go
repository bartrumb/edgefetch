package extract

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// Regression tests for the bosch-ebike-help adapter on help.bosch-ebike.com (production v2.8.30).
//
// The Help Center is a hash-routed SPA: /en/help-center/errorcodes and /en/help-center/error/<code> both 302 to
// /#/help-center/..., the static HTML is the dodo-service-include shell, and error codes are rendered from the
// keyless public JSON endpoint /v2/error_code (robots.txt disallows only /api/*, /login and /logout).

// boschErrorCode6A0004Body is a captured response of
// https://help.bosch-ebike.com/v2/error_code?externalID=6A0004&languageId=en (HTTP 200, application/json),
// trimmed of the metaData hash.
const boschErrorCode6A0004Body = `{"statusCode":200,"message":"Success","data":[` +
	`{"generation":"BES2","version":"8.1.6.1","code":"6A0004","severity":"ERROR",` +
	`"title":"Temperature error. Undertemperature detected.","description":"Temperature error. Undertemperature detected.",` +
	`"measures":"Allow the battery to slowly warm up to room temperature. Save diagnostic report, delete error code, restart the system. If the problem persists, please contact the Bosch eBike Service hotline and send a report from the DiagnosticTool in advance.",` +
	`"hidden":false,"target_release":"BES2"},` +
	`{"generation":"BES3","version":"21.4.0","code":"6A0004","severity":"CRITICAL_ERROR",` +
	`"title":"Your eBike is not PowerMore-ready.","description":"Your eBike is not designed for operation with a PowerMore battery.",` +
	`"measures":"Remove the PowerMore battery and restart your eBike. If the problem persists, please contact your specialist dealer.",` +
	`"hidden":false,"component_name":"Battery","target_release":"MY24.0"}],` +
	`"metaData":{"timeStamp":"2026-11-29T02:00:05.682527647Z","data":null}}`

// Captured error envelopes of the same endpoint.
const (
	boschErrorCodeNotFoundBody   = `{"internalcode":4040,"message":"Error Code not found","statusCode":404}`
	boschErrorCodeBadRequestBody = `{"internalcode":504,"message":"externalID must be a 3-6 character hexadecimal [a-fA-F0-9]","statusCode":400}`
)

func TestBoschEbikeHelpErrorCodeURLsResolveToJSONTwin(t *testing.T) {
	cases := []struct {
		url, fetch string
	}{
		{"https://help.bosch-ebike.com/en/help-center/error/6A0004", "https://help.bosch-ebike.com/v2/error_code?externalID=6A0004&languageId=en"},
		{"https://help.bosch-ebike.com/help-center/error/6a0004", "https://help.bosch-ebike.com/v2/error_code?externalID=6A0004&languageId=en"},
		{"https://help.bosch-ebike.com/de/help-center/error/6A0004", "https://help.bosch-ebike.com/v2/error_code?externalID=6A0004&languageId=de"},
		{"https://help.bosch-ebike.com/us/help-center/error/6A0004", "https://help.bosch-ebike.com/v2/error_code?externalID=6A0004&languageId=en"},
		{"https://help.bosch-ebike.com/er/1C7549", "https://help.bosch-ebike.com/v2/error_code?externalID=1C7549&languageId=en"},
		// Hash routes as shared from the Help Center SPA (hashRoutes: true).
		{"https://help.bosch-ebike.com/#/help-center/error/503", "https://help.bosch-ebike.com/v2/error_code?externalID=503&languageId=en"},
		{"https://help.bosch-ebike.com/#/help-center/error/523001", "https://help.bosch-ebike.com/v2/error_code?externalID=523001&languageId=en"},
		{"https://help.bosch-ebike.com/#/de/help-center/error/6a0004", "https://help.bosch-ebike.com/v2/error_code?externalID=6A0004&languageId=de"},
	}
	for _, tc := range cases {
		tw, ok := ResolveDeclarativeTwin(tc.url)
		if !ok || tw.AdapterID != "bosch-ebike-help" {
			t.Fatalf("%s: expected bosch-ebike-help twin, got ok=%v match=%+v", tc.url, ok, tw)
		}
		if tw.FetchURL != tc.fetch || tw.Kind != classify.KindJSON {
			t.Fatalf("%s: unexpected twin fetch %q kind %v (want %q)", tc.url, tw.FetchURL, tw.Kind, tc.fetch)
		}
		if strings.Contains(tw.FetchURL, "/api/") || tw.AuthMode == "key" || tw.RequiresPageKeyOptIn {
			t.Fatalf("%s: twin must be keyless and stay off robots-disallowed /api/*: %+v", tc.url, tw)
		}
	}

	// Non-hex ids, extra segments, topic pages and other hosts never take the error-code twin.
	for _, u := range []string{
		"https://help.bosch-ebike.com/en/help-center/error/ZZZZZZ",
		"https://help.bosch-ebike.com/en/help-center/error/6A00041",
		"https://help.bosch-ebike.com/en/help-center/error/6A0004/extra",
		"https://help.bosch-ebike.com/en/help-center/errorcodes",
		"https://www.bosch-ebike.com/en/help-center/error/6A0004",
		// Fragments only count on the root path, and only on hashRoutes hosts.
		"https://help.bosch-ebike.com/#/help-center/errorcodes",
		"https://help.bosch-ebike.com/other/#/help-center/error/503",
		"https://help.bosch-ebike.com/#help-center/error/503",
		"https://www.bosch-ebike.com/#/help-center/error/503",
	} {
		if tw, ok := ResolveDeclarativeTwin(u); ok && tw.AdapterID == "bosch-ebike-help" {
			t.Fatalf("%s: must not resolve the error-code twin, got %+v", u, tw)
		}
	}
}

func TestBoschEbikeHelpErrorCodeTwinFormatsCodeDescriptionRemedyPerGeneration(t *testing.T) {
	tw, ok := ResolveDeclarativeTwin("https://help.bosch-ebike.com/en/help-center/error/6A0004")
	if !ok {
		t.Fatal("expected error-code twin")
	}
	if out, prob := classify.Classify(tw.Kind, 200, map[string][]string{"Content-Type": {"application/json"}}, []byte(boschErrorCode6A0004Body)); out != classify.OutcomeOK {
		t.Fatalf("captured /v2/error_code body must pass the fetch-time JSON classify gate: %v %s", out, prob)
	}
	doc, fOK := tw.Format(boschErrorCode6A0004Body)
	if !fOK || doc == nil {
		t.Fatal("captured /v2/error_code body was not formatted")
	}
	if doc.Title != "Bosch eBike error code 6A0004" {
		t.Fatalf("unexpected title %q", doc.Title)
	}
	for _, needle := range []string{
		"| Generation | Code | Severity | Component | Description | Remedy |",
		"BES3 (smart system)",
		"BES2 (eBike Connect",
		"CRITICAL_ERROR",
		"Battery",
		"Your eBike is not PowerMore-ready.",
		"Remove the PowerMore battery and restart your eBike. If the problem persists, please contact your specialist dealer.",
		"Allow the battery to slowly warm up to room temperature.",
		"send a report from the DiagnosticTool in advance.",
	} {
		if !strings.Contains(doc.Markdown, needle) {
			t.Fatalf("markdown missing %q:\n%s", needle, doc.Markdown)
		}
	}
	for _, bad := range []string{"Any questions?", "Rate your experience", "LED Remote"} {
		if strings.Contains(doc.Markdown, bad) {
			t.Fatalf("markdown leaked SPA landing text %q:\n%s", bad, doc.Markdown)
		}
	}
	if len(doc.Records) != 2 {
		t.Fatalf("expected one record per generation, got %d: %+v", len(doc.Records), doc.Records)
	}
	r := doc.Records[1]
	if r["code"] != "6A0004" || r["generation"] != "BES3" || r["severity"] != "CRITICAL_ERROR" || r["component"] != "Battery" ||
		!strings.HasPrefix(r["remedy"].(string), "Remove the PowerMore battery") {
		t.Fatalf("unexpected BES3 record %+v", r)
	}

	for name, body := range map[string]string{
		"not-found":   boschErrorCodeNotFoundBody,
		"bad-request": boschErrorCodeBadRequestBody,
		"empty-data":  `{"statusCode":200,"message":"Success","data":[]}`,
		"status-mkb":  `{"statusCode":200,"message":"Success","data":{"components":[{"code":"smart-system","name":"LED Remote","status":"green"}]}}`,
		"other-code":  strings.ReplaceAll(boschErrorCode6A0004Body, `"code":"6A0004"`, `"code":"1C7549"`),
	} {
		if d, bad := tw.Format(body); bad && d != nil && strings.TrimSpace(d.Markdown) != "" {
			t.Fatalf("%s: must not produce an error-code document, got:\n%s", name, d.Markdown)
		}
	}
}

// boschHelpRenderedShellHTML is a trimmed capture of the browser render of
// https://help.bosch-ebike.com/en/help-center/errorcodes (final URL /#/help-center/errorcodes) as production saw it:
// the help-center micro-frontend is still loading its topic tiles, so only SPA chrome is present.
const boschHelpRenderedShellHTML = `<!DOCTYPE html><html class="ebds" lang="en-US"><head><title>Help Center - Bosch eBike Systems | Help Center</title></head>` +
	`<body class="ebds"><div id="root"><div class="ebds-page"><div class="ebds-page__container"><main class="ebds-main">` +
	`<div class="ebds-page__content-wrapper ebds-page-container ebds-page-container--single-column"><div class="ebds-page__content">` +
	`<dodo-service-include class="dodo-service-include dodo-service-include--loading dodo-service-include--with-spinner"><div data-testid="service-include-idle">` +
	`<div class="dodo-service-include__loading"><div class="ebds-a-activity-indicator ebds-a-activity-indicator--medium" role="alert"></div></div>` +
	`<div class="dodo-service-include__root"><css-help-center-frontend style="display: flex;"><div data-shadow-root="open"><div class="ebds css-shared-root">` +
	`<div class="help-center-frontend"><div class="app-header"><div class="app_search_header app_search_header--collapsed"><div class="app_search_header__breadcrumb">` +
	`<div class="breadcrumb-wrapper"><div class="ebds-breadcrumbs"><a href="/#/help-center" class="breadcrumb-last">Help Center</a></div></div>` +
	`<button class="app_search_header__icon_button" type="button" aria-label="Open search"><div class="ebds-bosch-icon ebds-bosch-icon--none"><div class="ebds-sr-only">open search</div></div></button></div></div></div>` +
	`<div class="ebds-container ebds-container--container-query-base "><div class="ebds-content "><div class="app-tile-loading"><div class="ebds-gap"></div>` +
	`<div class="ebds-a-activity-indicator ebds-a-activity-indicator--medium" role="alert" aria-busy="true"></div></div>` +
	`<div class="css-card-wrapper app-other-contents"><section class="ebds-card app-other-contents__card"><div class="ebds-card__content"><h3 class="app-other-contents__title">Other contents</h3>` +
	`<ebds-column-layout class="ebds-column-layout"><a href="/#/help-center/manuals" class="ebds-quick-access"><div class="ebds-quick-access__heading"><strong>User manuals</strong></div></a>` +
	`<a href="/#/help-center/videos" class="ebds-quick-access"><div class="ebds-quick-access__heading"><strong>Videos</strong></div></a></ebds-column-layout></div></section></div></div></div>` +
	`<div class="ebds-container ebds-container--container-query-base ebds-stage-generic__container"><div class="ebds-content ebds-content--full-width ebds-stage-generic__content">` +
	`<div class="ebds-stage-generic__content__wrapper"><div class="ebds-stage-generic__content__wrapper__body"><h1>Any questions?</h1><div>We're happy to help.</div>` +
	`<div class="ebds-stage-generic__content__wrapper__body__buttons"><button type="button" class="ebds-btn ebds-btn--secondary" aria-label="Contact"><span>Contact</span></button></div></div>` +
	`<div class="ebds-stage-generic__content__wrapper__media"><img alt="" src="https://help.bosch-ebike.com/fileadmin/EBC/0_Relaunch/Illustration/cover-image.svg"></div></div></div></div>` +
	`</div></div></div></css-help-center-frontend></div></div></dodo-service-include>` +
	`<ebweb-feedback-cta><div data-shadow-root="open"><div class="ebds ebds-container ebweb-feedback-cta"><section class="ebds-content ebweb-feedback-cta__main">` +
	`<div class="ebweb-feedback-cta__main__content-text"><h2>Rate your experience</h2><p>Your feedback is essential so we can offer valuable content and features for you.</p></div>` +
	`<button class="ebds-btn ebds-btn--tertiary">Rate experience</button></section></div></div></ebweb-feedback-cta></div></div></main></div></div></div></body></html>`

// boschHelpStaticShellHTML is a trimmed capture of the static (non-rendered) HTML every help.bosch-ebike.com path
// redirects to: the dodo-service-include idle/error/maintenance placeholders plus React 18 Suspense header/footer slots.
const boschHelpStaticShellHTML = `<!DOCTYPE html><html class="ebds" lang="en-US"><head><title>Help Center - Bosch eBike Systems | Help Center</title></head>` +
	`<body class="ebds"><div id="root"><div class="ebds-page"><!--$--><!--$?--><template id="B:0"></template><!--/$--><!--/$--><div class="ebds-page__container"><main class="ebds-main">` +
	`<div class="ebds-page__content-wrapper ebds-page-container ebds-page-container--single-column"><div class="ebds-page__content">` +
	`<dodo-service-include class="dodo-service-include dodo-service-include--loading"><div data-testid="service-include-idle">` +
	`<div class="dodo-service-include__loading"><div class="ebds-a-activity-indicator ebds-a-activity-indicator--medium" role="alert"></div></div>` +
	`<div class="dodo-service-include__error" aria-hidden="true"><div class="ebds-container ebds-stage-generic__container"><div class="ebds-stage-generic__content__wrapper__body">` +
	`<h1>Service currently unavailable</h1><div>Please try again later.</div><a type="button" class="ebds-btn ebds-btn--primary" href="/"><span>Try again</span></a></div></div></div>` +
	`<div class="dodo-service-include__root"></div></div>` +
	`<div data-testid="service-include-maintenance" class="dodo-service-include__maintenance"><div class="ebds-container"><div data-testid="maintenance-page" class="dodo-maintenance-page">` +
	`<div class="dodo-maintenance-page__section__left"><h1>Scheduled maintenance is currently in progress.</h1><p>Dear users, we are currently performing essential maintenance and upgrades on our services. ` +
	`During this time, they will be temporarily unavailable. We appreciate your patience and understanding.</p>` +
	`<div class="dodo-maintenance-page__actions"><button type="button" class="ebds-btn ebds-btn--primary"><span>Back to home</span></button></div></div></div></div></div>` +
	`</dodo-service-include></div></div></main></div><!--$?--><template id="B:1"></template><!--/$--></div></div>` +
	`<div hidden id="S:0"><header class="ebds-header"><nav class="ebds-container ebds-navigation"><a href="/products">Products</a><a href="/ebikes">eBikes</a><a href="/service">Service &amp; advice</a></nav></header></div>` +
	`<script>$RC("B:0","S:0")</script>` +
	`<div hidden id="S:1"><footer class="ebds-container ebds-footer"><div class="ebds-footer__content__main-row__claim">Invented for life</div><a href="https://www.bosch-ebike.com/contact">Contact</a></footer></div>` +
	`<script>$RC("B:1","S:1")</script></body></html>`

func TestBoschEbikeHelpSPAShellIsNotPresentedAsContent(t *testing.T) {
	for name, page := range map[string]string{
		"rendered-loading-shell": boschHelpRenderedShellHTML,
		"static-shell":           boschHelpStaticShellHTML,
	} {
		res, ok := ApplyDeclarativeHTMLExtractor(page, "https://help.bosch-ebike.com/en/help-center/errorcodes", "", nil)
		if ok && res != nil && res.ExtractorID == "bosch-ebike-help" {
			t.Fatalf("%s: SPA chrome must not be emitted as a bosch-ebike-help document, got title %q:\n%s", name, res.Title, res.Markdown)
		}
	}

	// A real server-rendered help article keeps working through the HTML route.
	article := `<!doctype html><html class="ebds"><head><title>Speed sensor - Bosch eBike Systems</title></head><body>
		<div class="dodo-service-include__loading"><div role="alert"></div></div>
		<main><h1>Speed sensor error 503</h1><p>Check the speed sensor magnet alignment on the rear wheel spoke.</p></main>
		<ebweb-feedback-cta><div class="ebweb-feedback-cta"><h2>Rate your experience</h2></div></ebweb-feedback-cta></body></html>`
	res, ok := ApplyDeclarativeHTMLExtractor(article, "https://help.bosch-ebike.com/us/help-center/ebw-error-codes", "", nil)
	if !ok || res == nil || res.ExtractorID != "bosch-ebike-help" {
		t.Fatalf("expected bosch-ebike-help HTML result for an SSR article, got ok=%v res=%+v", ok, res)
	}
	if !strings.Contains(res.Markdown, "speed sensor magnet alignment") || strings.Contains(res.Markdown, "Rate your experience") {
		t.Fatalf("unexpected article markdown:\n%s", res.Markdown)
	}
}
