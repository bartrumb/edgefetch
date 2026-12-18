package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestNYTAPIModeUsesAdapterDSL: the legacy `nyt_api_json` mode name stays (packs and manifests may still name
// it) and must produce exactly what the adapter's dslV2 route produces.
func TestNYTAPIModeUsesAdapterDSL(t *testing.T) {
	if !IsCompiledInFormatterID("legacy/nyt_api_json") {
		t.Fatal("legacy/nyt_api_json must stay a compiled-in formatter")
	}
	files, _ := filepath.Glob(filepath.Join("adapters", "commerce-social", "nyt-api", "fixtures", "*.json"))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
		}
		if fx.Mode == "html" {
			continue
		}
		tm, ok := ResolveDeclarativeTwinWithOptions(fx.InputURL, DeclarativeResolveOptions{})
		if !ok {
			t.Fatalf("%s: twin not resolved", f)
		}
		want, okWant := tm.Format(fx.MockPayload)
		got, okGot := FormatWave2dMediaVideoJSONDoc("nyt_api_json", []byte(fx.MockPayload), nil, fx.InputURL)
		if !okWant || !okGot || !reflect.DeepEqual(want, got) {
			t.Errorf("%s: nyt_api_json output differs from the adapter route (okWant=%v okGot=%v)", f, okWant, okGot)
		}
	}
	for name, payload := range map[string]string{
		"fault envelope": `{"fault":{"faultstring":"Invalid ApiKey"}}`,
		"status ERROR":   `{"status":"ERROR","results":[{"title":"Shadowed"}]}`,
		// Rows exist but none has a title (legacy skipped them and then failed); the hub classifier would call
		// this payload active, so it lives here rather than in the fixtures' negativeCases.
		"title-less rows":      `{"status":"OK","results":[{"url":"https://www.nytimes.com/x.html"},{"title":"   "}]}`,
		"title-less docs":      `{"status":"OK","response":{"docs":[{"headline":{"print_headline":"x"}}]}}`,
		"empty results + docs": `{"status":"OK","results":[],"response":{"docs":[]}}`,
	} {
		if _, ok := FormatWave2dMediaVideoJSONDoc("nyt_api_json", []byte(payload), nil, "https://api.nytimes.com/svc/topstories/v2/home.json"); ok {
			t.Errorf("nyt_api_json accepted %s", name)
		}
	}
}

