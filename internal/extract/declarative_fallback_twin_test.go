package extract

import "testing"

func TestNpmTwinFullPackumentWithPerVersionFallback(t *testing.T) {
	cases := []struct{ page, fetch, fallback string }{
		{"https://www.npmjs.com/package/react", "https://registry.npmjs.org/react", "https://registry.npmjs.org/react/latest"},
		{"https://www.npmjs.com/package/react/v/18.3.1", "https://registry.npmjs.org/react", "https://registry.npmjs.org/react/18.3.1"},
		{"https://www.npmjs.com/package/@cfworker/json-schema", "https://registry.npmjs.org/@cfworker%2Fjson-schema", "https://registry.npmjs.org/@cfworker%2Fjson-schema/latest"},
	}
	for _, c := range cases {
		m, ok := ResolveDeclarativeTwin(c.page)
		if !ok || m.AdapterID != "npm-registry" {
			t.Fatalf("%s: no npm twin (%+v)", c.page, m)
		}
		if m.FetchURL != c.fetch || m.FallbackFetchURL != c.fallback {
			t.Fatalf("%s: fetch=%q fallback=%q, want %q / %q", c.page, m.FetchURL, m.FallbackFetchURL, c.fetch, c.fallback)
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
