package extract

import (
	"os"
	"strings"
	"testing"
)

// betterStackStatusHTML is a minimal Better Stack hosted status page (platform `status-page__` CSS namespace).
const betterStackStatusHTML = `<!doctype html><html><head><title>Acme Status</title></head><body>` +
	`<main class="status-page"><h1>Acme Status</h1><div class="status-banner">All systems operational</div>` +
	`<div class="status-page__resource"><span class="name">Public API</span><span class="status">Operational</span></div>` +
	`<div class="status-page__resource"><span class="name">Dashboard</span><span class="status">Degraded</span></div>` +
	`</main><footer>Powered by Better Stack</footer></body></html>`

func loadPackagistMonologFixture(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/packagist_monolog_package.html")
	if err != nil {
		t.Fatalf("read packagist fixture: %v", err)
	}
	return string(raw)
}

// Production traces: packagist.org package pages (API-twin-only `packagist` adapter, no htmlRoutes) fell back to
// HTML after a failed twin fetch and were claimed by the universal status-page-pack ("Status: monolog/monolog").
func TestUniversalEngineDoesNotHijackPackagistPackagePage(t *testing.T) {
	html := loadPackagistMonologFixture(t)
	res, ok := ApplyDeclarativeHTMLExtractor(html, "https://packagist.org/packages/monolog/monolog", "", nil)
	if ok && res != nil && res.ExtractorID == "status-page-pack" {
		t.Fatalf("packagist.org package page must not be claimed by status-page-pack, got md=%q", res.Markdown)
	}
	if ok && res != nil && strings.Contains(res.Markdown, "**Status**") {
		t.Fatalf("packagist.org package page must not render as a status page, got extractor=%s md=%q", res.ExtractorID, res.Markdown)
	}
}

// Same HTML on a host no adapter declares: the universal sweep runs, so status_page_pack_html itself must reject a
// page whose only status-platform hint is a README sponsor link to betterstack.com.
func TestStatusPagePackHTMLRejectsPackagistPageOnUnclaimedHost(t *testing.T) {
	html := loadPackagistMonologFixture(t)
	res, ok := ApplyDeclarativeHTMLExtractor(html, "https://php-mirror.example.net/packages/monolog/monolog", "", nil)
	if ok && res != nil && res.ExtractorID == "status-page-pack" {
		t.Fatalf("packagist-like page on unclaimed host must not become a status page, got md=%q", res.Markdown)
	}
	if res := ApplyAdapterDSLV2HTML("status-page-pack", html, "https://php-mirror.example.net/packages/monolog/monolog"); res != nil {
		t.Fatalf("status-page-pack must refuse the packagist fixture by itself, got md=%q", res.Markdown)
	}
}

// A host explicitly declared by a non-universal adapter is never handed to a different universal engine, even when
// the page carries a genuine status-platform fingerprint.
func TestUniversalEngineSkipsHostDeclaredByExplicitAdapter(t *testing.T) {
	res, ok := ApplyDeclarativeHTMLExtractor(betterStackStatusHTML, "https://packagist.org/packages/monolog/monolog", "", nil)
	if ok && res != nil && res.ExtractorID == "status-page-pack" {
		t.Fatalf("status-page-pack must not claim packagist.org (declared by packagist), got md=%q", res.Markdown)
	}
}

// Universal engines still handle hosts no adapter declares.
func TestStatusPagePackHTMLStillHandlesUnclaimedFingerprintedHosts(t *testing.T) {
	res, ok := ApplyDeclarativeHTMLExtractor(betterStackStatusHTML, "https://status.acme-widgets.example/", "", nil)
	if !ok || res == nil || res.ExtractorID != "status-page-pack" {
		t.Fatalf("expected status-page-pack on unclaimed Better Stack page, got ok=%v res=%+v", ok, res)
	}
	for _, want := range []string{"Public API", "Dashboard", "Degraded"} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("status-page-pack markdown missing %q: %q", want, res.Markdown)
		}
	}

	// Root element shape taken from the live deno.instatus.com capture (`<div class="skin skin-instatus">`).
	instatusHTML := `<!doctype html><html><head><title>Deno Status</title></head><body><div class="skin skin-instatus">` +
		`<h1>Deno Status</h1><div class="component"><span class="name">Deploy</span><span class="status">Operational</span></div></div></body></html>`
	resI, okI := ApplyDeclarativeHTMLExtractor(instatusHTML, "https://status.deno-like.example/", "", nil)
	if !okI || resI == nil || resI.ExtractorID != "status-page-pack" || !strings.Contains(resI.Markdown, "Deploy") {
		t.Fatalf("expected status-page-pack on unclaimed Instatus page, got ok=%v res=%+v", okI, resI)
	}

	// The engine's own declared hosts keep working.
	resD, okD := ApplyDeclarativeHTMLExtractor(instatusHTML, "https://deno.instatus.com/", "", nil)
	if !okD || resD == nil || resD.ExtractorID != "status-page-pack" {
		t.Fatalf("expected status-page-pack on its declared host deno.instatus.com, got ok=%v res=%+v", okD, resD)
	}
}

// A universal engine that itself declares the host (here sap-rmk-jibe via `jobs.*.com`) keeps running on a host
// that a non-universal adapter (gem-ats, API-twin only) also declares.
func TestUniversalEngineDeclaringHostStillRunsAlongsideExplicitOwner(t *testing.T) {
	feed := `<rss xmlns:g="http://base.google.com/ns/1.0"><channel><item><title>Platform Engineer</title>` +
		`<link>https://jobs.gem.com/acme/1</link><g:id>R-1</g:id><g:location>Remote</g:location><g:employer>Acme</g:employer></item></channel></rss>`
	res, ok := ApplyDeclarativeHTMLExtractor(feed, "https://jobs.gem.com/sitemap.xml", "", nil)
	if !ok || res == nil || res.ExtractorID != "sap-rmk-jibe" {
		t.Fatalf("expected sap-rmk-jibe on jobs.gem.com/sitemap.xml, got ok=%v res=%+v", ok, res)
	}
	if !strings.Contains(res.Markdown, "Platform Engineer") {
		t.Fatalf("sap-rmk-jibe markdown missing role: %q", res.Markdown)
	}
}

// Trimmed live captures (2026-11-29) of every host status-page-pack declares, with the title and the number of records
// each must give. Since DSL v2 batch 51 the title is the name of the page (the Go used the state, "All services are
// online", and on Cachet the heading "Past Incidents"), Cachet gives every component and not only the group names, and
// the Better Stack v2 and Status.io pages, which the Go refused, are read. Instatus pages list their components.
func TestStatusPagePackHTMLLiveCaptureFingerprints(t *testing.T) {
	cases := []struct {
		fixture   string
		url       string
		wantFirst string
		wantRecs  int
	}{
		{"status_page_pack_deno_instatus.html", "https://deno.instatus.com/", "# deno - Status Page", 2},
		{"status_page_pack_status_instatus.html", "https://status.instatus.com/", "# Instatus - Status Page", 9},
		{"status_page_pack_status_raycast.html", "https://status.raycast.com/", "# Raycast status", 5},
		{"status_page_pack_demo_cachethq.html", "https://demo.cachethq.io/", "# Cachet Demo", 6},
		{"status_page_pack_status_betterstack.html", "https://status.betterstack.com/", "# Better Stack status", 1},
		{"status_page_pack_status_gitlab.html", "https://status.gitlab.com/", "# GitLab System Status", 23},
	}
	for _, tc := range cases {
		raw, err := os.ReadFile("testdata/" + tc.fixture)
		if err != nil {
			t.Fatalf("read %s: %v", tc.fixture, err)
		}
		html := string(raw)
		// The same page on a host nobody declares reaches the universal sweep and must give the same outcome.
		for _, u := range []string{tc.url, "https://status.unclaimed-host.example/"} {
			res, ok := ApplyDeclarativeHTMLExtractor(html, u, "", nil)
			if !ok || res == nil || res.ExtractorID != "status-page-pack" {
				t.Errorf("%s @ %s: got ok=%v res=%+v", tc.fixture, u, ok, res)
				continue
			}
			if first := strings.SplitN(res.Markdown, "\n", 2)[0]; first != tc.wantFirst {
				t.Errorf("%s @ %s: first line = %q, want %q", tc.fixture, u, first, tc.wantFirst)
			}
			if len(res.Records) != tc.wantRecs {
				t.Errorf("%s @ %s: records = %d, want %d", tc.fixture, u, len(res.Records), tc.wantRecs)
			}
		}
	}
}
