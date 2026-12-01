package extract

import "testing"

func TestNpmTwinFullPackumentWithPerVersionFallback(t *testing.T) {
	cases := []struct{ page, fetch, fallback, companion string }{
		{"https://www.npmjs.com/package/react", "https://registry.npmjs.org/react", "https://registry.npmjs.org/react/latest", "https://cdn.jsdelivr.net/npm/react@latest/README.md"},
		{"https://www.npmjs.com/package/react/v/18.3.1", "https://registry.npmjs.org/react", "https://registry.npmjs.org/react/18.3.1", "https://cdn.jsdelivr.net/npm/react@18.3.1/README.md"},
		{"https://www.npmjs.com/package/@cfworker/json-schema", "https://registry.npmjs.org/@cfworker%2Fjson-schema", "https://registry.npmjs.org/@cfworker%2Fjson-schema/latest", "https://cdn.jsdelivr.net/npm/@cfworker/json-schema@latest/README.md"},
	}
	for _, c := range cases {
		m, ok := ResolveDeclarativeTwin(c.page)
		if !ok || m.AdapterID != "npm-registry" {
			t.Fatalf("%s: no npm twin (%+v)", c.page, m)
		}
		if m.FetchURL != c.fetch || m.FallbackFetchURL != c.fallback {
			t.Fatalf("%s: fetch=%q fallback=%q, want %q / %q", c.page, m.FetchURL, m.FallbackFetchURL, c.fetch, c.fallback)
		}
		if m.CompanionURL != c.companion || m.CompanionField != "readme" || m.CompanionMaxBytes != defaultTwinCompanionMaxBytes {
			t.Fatalf("%s: companion=%q field=%q max=%d, want %q / readme", c.page, m.CompanionURL, m.CompanionField, m.CompanionMaxBytes, c.companion)
		}
		if m.EffectiveMaxBytes() != 4<<20 {
			t.Fatalf("%s: maxBytes=%d, want 4 MiB", c.page, m.EffectiveMaxBytes())
		}
	}
}

func TestDeclarativeFallbackFetchURLRules(t *testing.T) {
	for _, bad := range []string{
		"http://api.example.com/items/{id}/summary",
		"{origin}/items/{id}",
		"https://{host}/items/{id}",
		`https://api.example.com/items\{id}`,
	} {
		if validTwinFallbackFetchURLGo(bad) {
			t.Errorf("fallbackFetchUrl %q should be rejected", bad)
		}
	}
	for _, good := range []string{"", "https://api.example.com/items/{id}/summary"} {
		if !validTwinFallbackFetchURLGo(good) {
			t.Errorf("fallbackFetchUrl %q should be accepted", good)
		}
	}
	if !sameURLHostGo("https://api.example.com/a", "https://API.example.com/b") {
		t.Error("same host should match case-insensitively")
	}
	if sameURLHostGo("https://api.example.com/a", "https://evil.example.net/a") {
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
