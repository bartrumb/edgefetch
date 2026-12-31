package extract

import (
	"strings"
	"testing"
)

func TestNpmTwinFullPackumentWithPerVersionFallback(t *testing.T) {
	cases := []struct{ page, fetch, fallback, companion, field string }{
		{"https://www.npmjs.com/package/react", "https://registry.npmjs.org/react", "https://registry.npmjs.org/react/latest", "https://cdn.jsdelivr.net/npm/react@latest/README.md", "readme"},
		{"https://www.npmjs.com/package/react/v/18.3.1", "https://registry.npmjs.org/react", "https://registry.npmjs.org/react/18.3.1", "https://cdn.jsdelivr.net/npm/react@18.3.1/README.md", "versionReadme"},
		{"https://www.npmjs.com/package/@cfworker/json-schema", "https://registry.npmjs.org/@cfworker%2Fjson-schema", "https://registry.npmjs.org/@cfworker%2Fjson-schema/latest", "https://cdn.jsdelivr.net/npm/@cfworker/json-schema@latest/README.md", "readme"},
	}
	for _, c := range cases {
		m, ok := ResolveDeclarativeTwin(c.page)
		if !ok || m.AdapterID != "npm-registry" {
			t.Fatalf("%s: no npm twin (%+v)", c.page, m)
		}
		if m.FetchURL != c.fetch || m.FallbackFetchURL != c.fallback {
			t.Fatalf("%s: fetch=%q fallback=%q, want %q / %q", c.page, m.FetchURL, m.FallbackFetchURL, c.fetch, c.fallback)
		}
		if m.CompanionURL != c.companion || m.CompanionField != c.field || m.CompanionMaxBytes != defaultTwinCompanionMaxBytes {
			t.Fatalf("%s: companion=%q field=%q max=%d, want %q / %s", c.page, m.CompanionURL, m.CompanionField, m.CompanionMaxBytes, c.companion, c.field)
		}
		if m.EffectiveMaxBytes() != 4<<20 {
			t.Fatalf("%s: maxBytes=%d, want 4 MiB", c.page, m.EffectiveMaxBytes())
		}
	}
}

func TestNpmPinnedVersionLabelsInstallAndVersionReadme(t *testing.T) {
	// 1. Packument with dist-tags.latest=4.18.1 + pinned /v/4.17.15 + per-version companion README containing a
	// paragraph-preceded HTML code fence.
	m, ok := ResolveDeclarativeTwin("https://www.npmjs.com/package/lodash/v/4.17.15")
	if !ok {
		t.Fatal("expected npm-registry match for lodash/v/4.17.15")
	}
	packument := `{
		"name": "lodash",
		"dist-tags": {"latest": "4.18.1"},
		"readme": "# lodash 4.18.1\n\nNewest README that must not win on pinned route.",
		"versions": {
			"4.17.15": {"name": "lodash", "version": "4.17.15", "description": "Lodash modular utilities.", "license": "MIT"}
		}
	}`
	if !TwinNeedsCompanion(packument, m.CompanionField) {
		t.Fatalf("expected TwinNeedsCompanion(%q) = true even when packument carries newest readme", m.CompanionField)
	}
	verReadme := "# lodash v4.17.15\n\nIn a browser:\n```html\n<script src=\"lodash.js\"></script>\n```"
	merged, mOK := MergeTwinCompanion(packument, m.CompanionField, verReadme)
	if !mOK {
		t.Fatal("MergeTwinCompanion failed")
	}
	doc, fOK := m.Format(merged)
	if !fOK || doc == nil {
		t.Fatal("Format failed on pinned lodash")
	}
	clean := SanitizeScrapedMarkdown(doc.Markdown)
	for _, want := range []string{
		"- **Install**: `npm install lodash@4.17.15`",
		"- **Version**: `4.17.15`",
		"- **Latest Version**: `4.18.1`",
		"```html\n<script src=\"lodash.js\"></script>\n```",
	} {
		if !strings.Contains(clean, want) {
			t.Errorf("pinned lodash output missing %q:\n%s", want, clean)
		}
	}
	if strings.Contains(clean, "Newest README") {
		t.Errorf("pinned lodash leaked newest packument README:\n%s", clean)
	}

	// 2. Per-version fallback JSON (no dist-tags) must NOT label requested version as Latest Version.
	mReact, ok := ResolveDeclarativeTwin("https://www.npmjs.com/package/react/v/18.2.0")
	if !ok {
		t.Fatal("expected npm-registry match for react/v/18.2.0")
	}
	perVer := `{"name":"react","version":"18.2.0","description":"React library.","license":"MIT"}`
	mergedReact, _ := MergeTwinCompanion(perVer, mReact.CompanionField, "# React 18.2.0\n\nExample:\n```jsx\n<App />\n```")
	docReact, rOK := mReact.Format(mergedReact)
	if !rOK || docReact == nil {
		t.Fatal("Format failed on react/v/18.2.0 fallback")
	}
	cleanReact := SanitizeScrapedMarkdown(docReact.Markdown)
	if !strings.Contains(cleanReact, "- **Version**: `18.2.0`") ||
		!strings.Contains(cleanReact, "- **Install**: `npm install react@18.2.0`") ||
		!strings.Contains(cleanReact, "<App />") {
		t.Errorf("react/v/18.2.0 missing expected fields or JSX code:\n%s", cleanReact)
	}
	if strings.Contains(cleanReact, "Latest Version") {
		t.Errorf("per-version fallback without dist-tags must not emit Latest Version:\n%s", cleanReact)
	}
}

func TestDeclarativeFallbackFetchURLRules(t *testing.T) {
	for _, bad := range []string{
		"http://api.example.com/items/{id}/summary",
		"{origin}/items/{id}",
		"https://{host}/items/{id}",
		`https://api.example.com/items\{id}`,
	} {
		if validTwinFallbackFetchURL(bad) {
			t.Errorf("fallbackFetchUrl %q should be rejected", bad)
		}
	}
	for _, good := range []string{"", "https://api.example.com/items/{id}/summary"} {
		if !validTwinFallbackFetchURL(good) {
			t.Errorf("fallbackFetchUrl %q should be accepted", good)
		}
	}
	if !sameURLHost("https://api.example.com/a", "https://API.example.com/b") {
		t.Error("same host should match case-insensitively")
	}
	if sameURLHost("https://api.example.com/a", "https://evil.example.net/a") {
		t.Error("different hosts must not match")
	}
}

func TestTwinNeedsCompanion(t *testing.T) {
	for body, want := range map[string]bool{
		`{"name":"x"}`:             true,
		`{"readme":""}`:            true,
		`{"readme":"   "}`:         true,
		`{"readme":null}`:          true,
		`{"readme":"# x\n\nbody"}`: false,
		`[1,2]`:                    false,
		`not json`:                 false,
	} {
		if got := TwinNeedsCompanion(body, "readme"); got != want {
			t.Errorf("TwinNeedsCompanion(%q) = %v, want %v", body, got, want)
		}
	}
	if TwinNeedsCompanion(`{}`, "a.b") {
		t.Error("an invalid field name never needs a companion")
	}
}

func TestMergeTwinCompanion(t *testing.T) {
	merged, ok := MergeTwinCompanion(`{"name":"x","version":"1.0.0"}`, "readme", "# x\n\nBody")
	if !ok || merged != `{"name":"x","readme":"# x\n\nBody","version":"1.0.0"}` {
		t.Fatalf("merge into a missing field: ok=%v %s", ok, merged)
	}
	if _, ok := MergeTwinCompanion(`{"readme":"already here"}`, "readme", "other"); ok {
		t.Fatal("a non-empty field must be kept")
	}
	if _, ok := MergeTwinCompanion(`{"readme":""}`, "readme", "filled"); !ok {
		t.Fatal("an empty string field should be filled")
	}
	for _, c := range []struct{ body, field, text string }{
		{`[1,2]`, "readme", "x"},
		{`not json`, "readme", "x"},
		{`{"a":1}`, "a.b", "x"},
		{`{"a":1}`, "", "x"},
		{`{"a":1}`, "readme", "  "},
	} {
		if out, ok := MergeTwinCompanion(c.body, c.field, c.text); ok || out != c.body {
			t.Errorf("MergeTwinCompanion(%q,%q,%q) should refuse and return the input", c.body, c.field, c.text)
		}
	}
}

func TestResolveTwinCompanionURLAndTypedMerge(t *testing.T) {
	params := map[string][]string{"ver": {"crate.max_stable_version", "versions.0.num"}}
	tpl := "https://crates.io/api/v1/crates/serde/{ver}/readme"

	got, ok := ResolveTwinCompanionURL(tpl, params, `{"crate":{"max_stable_version":"1.0.230"}}`)
	if !ok || got != "https://crates.io/api/v1/crates/serde/1.0.230/readme" {
		t.Fatalf("primary json path resolve = (%q, %v)", got, ok)
	}
	gotFb, okFb := ResolveTwinCompanionURL(tpl, params, `{"crate":{},"versions":[{"num":"1.0.229"}]}`)
	if !okFb || gotFb != "https://crates.io/api/v1/crates/serde/1.0.229/readme" {
		t.Fatalf("fallback array index resolve = (%q, %v)", gotFb, okFb)
	}
	for _, bad := range []string{
		`{"crate":{"max_stable_version":"../secret"}}`,
		`{"crate":{"max_stable_version":"1.0/../../x"}}`,
		`{"crate":{"max_stable_version":""}}`,
		`not-json`,
	} {
		if u, ok := ResolveTwinCompanionURL(tpl, params, bad); ok {
			t.Errorf("expected rejection for %q, got %q", bad, u)
		}
	}

	mergedObj, okObj := MergeTwinCompanionTyped(`{"version":"1.7.10"}`, "_pkg", `{"meta":{"description":"Web framework"},"latest_stable_version":"1.8.5"}`, "application/json")
	if !okObj || !strings.Contains(mergedObj, `"_pkg":{"meta":{"description":"Web framework"},"latest_stable_version":"1.8.5"}`) {
		t.Fatalf("MergeTwinCompanionTyped json splice failed: ok=%v body=%s", okObj, mergedObj)
	}
	if TwinNeedsCompanion(mergedObj, "_pkg") {
		t.Fatal("TwinNeedsCompanion should return false once object companion is spliced")
	}
	if _, badOK := MergeTwinCompanionTyped(`{"version":"1.7.10"}`, "_pkg", `[1,2,3]`, "application/json"); badOK {
		t.Fatal("MergeTwinCompanionTyped must reject non-object JSON for application/json")
	}
}

func TestPackagistLargeHTMLCompanionREADME(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://packagist.org/packages/monolog/monolog")
	if !ok || m.AdapterID != "packagist" {
		t.Fatalf("expected packagist twin match, got (%+v, %v)", m, ok)
	}
	pkgJSON := `{"package":{"name":"monolog/monolog","description":"Sends your logs to files","repository":"https://github.com/Seldaek/monolog","downloads":{"total":1000},"github_stars":20000,"versions":{"3.14.0":{"license":["MIT"],"require":{"php":">=8.1","psr/log":"^3.0"}}}}}`
	// Pad HTML prefix past 70 KiB (> dsl.MaxRegexInputBytes = 65536) to ensure DOM htmlFragments handles full live pages.
	largeHTML := "<!DOCTYPE html><html><body>" + strings.Repeat("<!-- pad -->", 6000) +
		`<div class="readme markdown-body"><h1>README</h1><h1>Monolog - Logging for PHP</h1><a class="anchor" href="#x"></a><p>Implements <a href="https://example.com/psr3">PSR-3</a> logging.</p></div></body></html>`
	merged, mOK := MergeTwinCompanionTyped(pkgJSON, m.CompanionField, largeHTML, m.CompanionAccept)
	if !mOK {
		t.Fatal("MergeTwinCompanionTyped failed for packagist HTML")
	}
	doc, fOK := m.Format(merged)
	if !fOK || doc == nil {
		t.Fatal("Format failed on packagist with large HTML companion")
	}
	clean := SanitizeScrapedMarkdown(doc.Markdown)
	for _, want := range []string{
		"## README",
		"### Monolog - Logging for PHP",
		"[PSR-3](https://example.com/psr3)",
	} {
		if !strings.Contains(clean, want) {
			t.Errorf("packagist >64KiB HTML companion output missing %q:\n%s", want, clean)
		}
	}
	if strings.Contains(clean, "\n# Monolog") {
		t.Errorf("packagist README heading should be demoted below ## README:\n%s", clean)
	}
}

func TestRubyGemsPinnedVersionCompanionLatest(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://rubygems.org/gems/rails/versions/7.1.3")
	if !ok || m.AdapterID != "rubygems" {
		t.Fatalf("expected rubygems twin match, got (%+v, %v)", m, ok)
	}
	if m.CompanionURL != "https://rubygems.org/api/v1/gems/rails.json" || m.CompanionField != "_gem" {
		t.Fatalf("unexpected companion: url=%q field=%q", m.CompanionURL, m.CompanionField)
	}
	verJSON := `{"name":"rails","number":"7.1.3","info":"Full-stack web framework.","licenses":["MIT"],"authors":"DHH","documentation_uri":"https://api.rubyonrails.org/v7.1.3/","source_code_uri":"https://github.com/rails/rails/tree/v7.1.3"}`
	latestJSON := `{"name":"rails","version":"8.1.4.1"}`
	merged, mOK := MergeTwinCompanionTyped(verJSON, m.CompanionField, latestJSON, m.CompanionAccept)
	if !mOK {
		t.Fatal("MergeTwinCompanionTyped failed for rubygems latest companion")
	}
	doc, fOK := m.Format(merged)
	if !fOK || doc == nil {
		t.Fatal("Format failed on rubygems pinned version with latest companion")
	}
	clean := SanitizeScrapedMarkdown(doc.Markdown)
	for _, want := range []string{
		"- **Version**: `7.1.3`",
		"- **Latest Version**: `8.1.4.1`",
	} {
		if !strings.Contains(clean, want) {
			t.Errorf("rubygems pinned output missing %q:\n%s", want, clean)
		}
	}
	if strings.Contains(clean, "**Latest Version**: `7.1.3`") {
		t.Errorf("rubygems pinned output must not label pinned version as Latest Version:\n%s", clean)
	}
}
