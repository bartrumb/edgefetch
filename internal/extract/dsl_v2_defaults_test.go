package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func jsonTagNames(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		if name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]; name != "" && name != "-" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func jsSetEntries(t *testing.T, src []byte, re string) []string {
	t.Helper()
	m := regexp.MustCompile(re).FindSubmatch(src)
	if m == nil {
		t.Fatalf("pattern %q not found in adapter-schema-and-docs.mjs", re)
	}
	var out []string
	for _, q := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
		out = append(out, string(q[1]))
	}
	sort.Strings(out)
	return out
}

// TestDSLV2DefaultsSchemaAndCompilerAgree keeps the JS schema generator's `defaults` key sets in lockstep
// with dsl.DefaultsSpec and dsl.Spec, and checks that the Go decoder accepts exactly those keys.
func TestDSLV2DefaultsSchemaAndCompilerAgree(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	jsDefaults := jsSetEntries(t, src, `\n  defaults: new Set\(\[([^\]]*)\]\)`)
	goDefaults := jsonTagNames(reflect.TypeOf(dsl.DefaultsSpec{}))
	if strings.Join(jsDefaults, ",") != strings.Join(goDefaults, ",") {
		t.Fatalf("JS defaults keys %v != Go dsl.DefaultsSpec keys %v", jsDefaults, goDefaults)
	}
	jsSpec := jsSetEntries(t, src, `\n  spec: new Set\(\[([^\]]*)\]\)`)
	goSpec := jsonTagNames(reflect.TypeOf(dsl.Spec{}))
	if strings.Join(jsSpec, ",") != strings.Join(goSpec, ",") {
		t.Fatalf("JS spec keys %v != Go dsl.Spec keys %v", jsSpec, goSpec)
	}
	for _, k := range jsDefaults {
		raw := `{"defaults":{"` + k + `":{}},"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}`
		var s dsl.Spec
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Errorf("Go decoder rejects JS-schema defaults key %q: %v", k, err)
		}
	}
	var s dsl.Spec
	if err := json.Unmarshal([]byte(`{"defaults":{"fallback":{}},"source":{"kind":"json"}}`), &s); err == nil {
		t.Error("Go decoder accepts a defaults key the schema does not")
	}
}

// TestValidateDSLV2DefaultsValidatesMergedBranches: bounds are checked on the merged branches, so a value
// that only arrives through `defaults` is still rejected.
func TestValidateDSLV2DefaultsValidatesMergedBranches(t *testing.T) {
	decode := func(raw string) dsl.Spec {
		var s dsl.Spec
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return s
	}
	good := decode(`{"defaults":{"source":{"kind":"json"},"emit":{"titleTemplate":"{t}"},"section":{"limit":25}},
		"variants":[{"when":{"isArray":"a"},"extract":{"emit":{"sections":[{"arrayPath":"a"}]}}},{"when":{"checkRootArray":true},"extract":{}}]}`)
	if err := validateDSLV2SpecGo("t", good, 0); err != nil {
		t.Fatalf("valid defaults spec rejected: %v", err)
	}
	if good.Variants[0].Spec.Emit.Sections[0].Limit != 25 || good.Variants[1].Spec.Source.Kind != "json" {
		t.Fatalf("defaults not merged: %#v", good.Variants)
	}
	bad := []string{
		`{"defaults":{"section":{"limit":5000}},"variants":[{"when":{"isArray":"a"},"extract":{"source":{"kind":"json"},"emit":{"sections":[{"arrayPath":"a"}]}}}]}`,
		`{"defaults":{"source":{"kind":"yaml"}},"variants":[{"when":{"isArray":"a"},"extract":{"emit":{"titleTemplate":"T"}}}]}`,
		`{"defaults":{"emit":{"recordTypes":{"a":"object"}}},"variants":[{"when":{"isArray":"a"},"extract":{"source":{"kind":"json"}}}]}`,
		`{"defaults":{"vars":{"v":{"regexExtract":{"pattern":"("}}}},"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}`,
	}
	for i, raw := range bad {
		if err := validateDSLV2SpecGo("t", decode(raw), 0); err == nil {
			t.Errorf("bad merged spec %d accepted", i)
		}
	}
	if err := validateDSLV2SpecGo("t", dsl.Spec{Defaults: &dsl.DefaultsSpec{}, Source: dsl.SourceSpec{Kind: "json"}}, 0); err == nil {
		t.Error("an unresolved defaults block must be rejected")
	}
}

// TestLocatorCompanionModesUseAdapterDSL: the platform-companion modes run the same `dslV2` spec as the
// adapter twin routes (the legacy Go locator formatters were deleted in the P10 migration).
func TestLocatorCompanionModesUseAdapterDSL(t *testing.T) {
	for _, tc := range []struct{ mode, adapter, fixture string }{
		{"stockist_locations", "stockist", "envelope.json"},
		{"stockist_locations", "stockist", "stores-envelope.json"},
		{"storemapper_locations", "storemapper", "multi.json"},
		{"storerocket_locations", "storerocket", "multi.json"},
		{"storerocket_locations", "storerocket", "root-array.json"},
	} {
		raw, err := os.ReadFile(filepath.Join("adapters", "commerce-social", tc.adapter, "fixtures", tc.fixture))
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
			t.Fatalf("%s/%s: twin not resolved", tc.adapter, tc.fixture)
		}
		want, okWant := tm.Format(fx.MockPayload)
		got, okGot := FormatWave2aJSONPublic(tc.mode, []byte(fx.MockPayload), fx.InputURL, nil)
		if !okWant || !okGot || !reflect.DeepEqual(want, got) {
			t.Errorf("%s on %s/%s: companion output differs from the twin route (okWant=%v okGot=%v)", tc.mode, tc.adapter, tc.fixture, okWant, okGot)
		}
	}
	for _, mode := range []string{"stockist_locations", "storemapper_locations", "storerocket_locations"} {
		if _, ok := FormatWave2aJSONPublic(mode, []byte(`{"error":"not found"}`), "https://loc.example.com", nil); ok {
			t.Errorf("%s accepted an error envelope", mode)
		}
	}
}

// TestPackStrictValidatorAcceptsDefaults: signed packs go through the strict reflect validator before decoding.
func TestPackStrictValidatorAcceptsDefaults(t *testing.T) {
	ty := reflect.TypeOf(dsl.Spec{})
	ok := map[string]any{
		"defaults": map[string]any{
			"guard":   map[string]any{"rejectJsonError": true},
			"source":  map[string]any{"kind": "json"},
			"vars":    map[string]any{"t": map[string]any{"paths": []any{"name"}}},
			"emit":    map[string]any{"titleTemplate": "{t}", "recordTypes": map[string]any{"n": "int"}},
			"section": map[string]any{"limit": 3.0},
		},
		"variants": []any{map[string]any{"when": map[string]any{"isArray": "a"}, "extract": map[string]any{}}},
	}
	if err := validateValueAgainstReflectTypeGo(ok, ty, "dslV2"); err != nil {
		t.Fatalf("defaults rejected: %v", err)
	}
	bad := map[string]any{"defaults": map[string]any{"variants": []any{}}}
	if err := validateValueAgainstReflectTypeGo(bad, ty, "dslV2"); err == nil {
		t.Error("unknown defaults key accepted")
	}
}
