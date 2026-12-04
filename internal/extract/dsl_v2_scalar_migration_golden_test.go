package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// dslV2ScalarMigrationGoldenAdapters lists adapters whose Go formatters were migrated to `dsl: 2` by the
// PRIMITIVES-RFC P2 scalar ops. Each golden was captured from the legacy Go formatter on the adapter's recorded
// fixtures BEFORE the switch, so this test proves the DSL output is byte-identical.
//
// Regenerate only on purpose: UPDATE_DSLV2_SCALAR_GOLDEN=1 go test ./internal/extract -run TestDSLV2ScalarMigrationGolden
var dslV2ScalarMigrationGoldenAdapters = []string{
	"commerce-social/nyt-api",
}

type dslV2ScalarGoldenCase struct {
	Fixture string                   `json:"fixture"`
	Case    string                   `json:"case"`
	OK      bool                     `json:"ok"`
	Doc     *DeclarativeFormattedDoc `json:"doc,omitempty"`
}

// runDSLV2ScalarGoldenCases formats every fixture (positive and negative cases) of a twin adapter.
func runDSLV2ScalarGoldenCases(t *testing.T, adapterDir string) []dslV2ScalarGoldenCase {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	if len(files) == 0 {
		t.Fatalf("%s: no fixtures", adapterDir)
	}
	type negCase struct {
		Name     string `json:"name"`
		InputURL string `json:"inputUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		InputURL      string    `json:"inputUrl"`
		MockPayload   string    `json:"mockPayload"`
		NegativeCases []negCase `json:"negativeCases"`
	}
	var out []dslV2ScalarGoldenCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx fixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		run := func(name, inURL, payload string) {
			c := dslV2ScalarGoldenCase{Fixture: filepath.ToSlash(filepath.Base(f)), Case: name}
			if tm, ok := ResolveDeclarativeTwinWithOptions(inURL, DeclarativeResolveOptions{}); ok {
				c.Doc, c.OK = tm.Format(payload)
			}
			if !c.OK {
				c.Doc = nil
			}
			out = append(out, c)
		}
		run("positive", fx.InputURL, fx.MockPayload)
		for _, nc := range fx.NegativeCases {
			u := nc.InputURL
			if u == "" {
				u = fx.InputURL
			}
			run("negative:"+nc.Name, u, nc.Payload)
		}
	}
	return out
}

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
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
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

func TestDSLV2ScalarMigrationGolden(t *testing.T) {
	for _, ad := range dslV2ScalarMigrationGoldenAdapters {
		got := runDSLV2ScalarGoldenCases(t, ad)
		gotJSON, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		gotJSON = append(gotJSON, '\n')
		golden := filepath.Join("testdata", "dslv2_migrations", filepath.Base(ad)+".golden.json")
		if os.Getenv("UPDATE_DSLV2_SCALAR_GOLDEN") != "" {
			if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(golden, gotJSON, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s: missing golden %s: %v", ad, golden, err)
		}
		if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), gotJSON) {
			if dir := os.Getenv("DSLV2_GOLDEN_GOT_DIR"); dir != "" {
				_ = os.WriteFile(filepath.Join(dir, filepath.Base(ad)+".got.json"), gotJSON, 0o644)
			}
			t.Errorf("%s: output differs from legacy Go golden %s (set DSLV2_GOLDEN_GOT_DIR to dump)", ad, golden)
		}
		if !got[0].OK {
			t.Errorf("%s: positive fixture must succeed", ad)
		}
	}
}
