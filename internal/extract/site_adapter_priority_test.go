package extract

import (
	"strings"
	"testing"
)

func TestHasSiteHTMLAdapterRouteAndExtractorClassification(t *testing.T) {
	wantSite := []string{
		"https://www.bbb.org/us/md/linthicum-heights/profile/property-management/american-community-management-inc-0011-10073",
		"https://fccid.io/BCG-E8432A",
		"https://wordpress.org/plugins/akismet/",
		"https://portland.managebuilding.com/Resident/public/rentals",
		"https://orcid.org/0000-0002-1825-0097",
	}
	for _, u := range wantSite {
		if !HasSiteHTMLAdapterRoute(u) {
			t.Errorf("HasSiteHTMLAdapterRoute(%q) = false, want true", u)
		}
	}

	wantNoSite := []string{
		"https://example.com/",
		"https://example.com/blog/post-with-schema-article",
		"https://brett.bartrum.family/shepherd/",
		"",
		"ftp://www.bbb.org/foo",
	}
	for _, u := range wantNoSite {
		if HasSiteHTMLAdapterRoute(u) {
			t.Errorf("HasSiteHTMLAdapterRoute(%q) = true, want false", u)
		}
	}

	if !IsSiteSpecificExtractorID("bbb") {
		t.Error("expected bbb to be site-specific")
	}
	if !IsSiteSpecificExtractorID("wordpress-org-plugins") {
		t.Error("expected wordpress-org-plugins to be site-specific")
	}
	if IsSiteSpecificExtractorID("schema-article") {
		t.Error("schema-article must NOT be treated as site-specific")
	}
	if IsSiteSpecificExtractorID("") {
		t.Error("empty extractor ID must NOT be treated as site-specific")
	}
}

func TestORCIDAllowsHydratedProfileWithRobotsParametersMarker(t *testing.T) {
	// Real ORCID profiles include "[robots_parameters]" in their rendered shell meta/script config.
	// The adapter must still extract hydrated profiles while still rejecting empty Angular shells.
	profileHTML := `<!doctype html><html><head>
<title>Josiah Carberry (0000-0002-1825-0097) - ORCID</title>
<meta name="robots" content="[robots_parameters]">
</head><body><main>
<h1>Josiah Carberry</h1>
<section><h2>Biography</h2><p>Josiah Carberry is a professor of psychoceramics at Brown University researching cracked pots.</p></section>
<section><h2>Employment</h2><p>Brown University — Professor of Psychoceramics (1929 to present)</p></section>
</main></body></html>`
	ext := ExtractHTMLDocumentFull(profileHTML, FullExtractOptions{
		BaseURL:         "https://orcid.org/0000-0002-1825-0097",
		OnlyMainContent: true,
	})
	if ext.ExtractorID != "orcid" {
		t.Fatalf("expected extractorId=orcid on hydrated profile with [robots_parameters], got %q", ext.ExtractorID)
	}
	if !strings.Contains(ext.Markdown, "Josiah Carberry") {
		t.Fatalf("expected Josiah Carberry in ORCID markdown, got: %s", ext.Markdown)
	}

	emptyShell := `<!doctype html><html><head><title>ORCID</title><meta name="robots" content="[robots_parameters]"></head><body><app-root></app-root></body></html>`
	emptyExt := ExtractHTMLDocumentFull(emptyShell, FullExtractOptions{
		BaseURL:         "https://orcid.org/0000-0002-1825-0097",
		OnlyMainContent: true,
	})
	if emptyExt.ExtractorID == "orcid" {
		t.Fatalf("expected empty Angular shell to remain rejected by orcid adapter, got extractorId=%q", emptyExt.ExtractorID)
	}
}

func TestPMListingWidgetsExtractsBeyond64KiBHeadOnManageBuilding(t *testing.T) {
	// Pad <head> with >84 KiB of inline CSS (reproducing real Buildium/ManageBuilding portals where
	// the first widget marker appears past byte 83,000, beyond the 64 KiB requireAnyProbe window).
	cssPad := strings.Repeat("/* buildium-theme-pad */ .x{color:#111;}\n", 2100) // ~86 KiB
	html := `<!doctype html><html><head><title>Rentals | Portland Homes</title><style>` + cssPad + `</style></head><body>
<h1>Available Rentals</h1>
<div class="featured-listing">
  <h2 class="featured-listing__title">1234 NW Glisan St #204</h2>
  <a href="/Resident/public/rentals/98765">View Details</a>
  <p>$2,150 / mo | 2 Bed | 1 Bath | 890 Sq Ft</p>
</div>
</body></html>`
	if len(html) < 84_000 {
		t.Fatalf("expected >84 KiB test page, got %d bytes", len(html))
	}
	ext := ExtractHTMLDocumentFull(html, FullExtractOptions{
		BaseURL:         "https://portland.managebuilding.com/Resident/public/rentals",
		OnlyMainContent: true,
	})
	if ext.ExtractorID != "pm-listing-widgets" {
		t.Fatalf("expected pm-listing-widgets extractor on >84 KiB managebuilding page, got %q", ext.ExtractorID)
	}
	if !strings.Contains(ext.Markdown, "1234 NW Glisan St #204") || !strings.Contains(ext.Markdown, "$2,150") {
		t.Fatalf("expected extracted rental card in markdown, got:\n%s", ext.Markdown)
	}
}
