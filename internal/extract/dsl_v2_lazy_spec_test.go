package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestEmbeddedCompiledBundleStrictDecode pins the strictness loadBaselineRegistry used to enforce at runtime on the
// exact embedded bytes: the bundle decodes with DisallowUnknownFields, every `dslV2` spec decodes, and the in-place
// json.Unmarshal path the loader now uses yields the same manifests as the strict streaming decoder.
func TestEmbeddedCompiledBundleStrictDecode(t *testing.T) {
	raw, err := gunzipEmbeddedCompiledManifests()
	if err != nil {
		t.Fatalf("gunzip embedded bundle: %v", err)
	}
	var strict compiledManifestBundle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&strict); err != nil {
		t.Fatalf("strict decode of embedded compiled.json: %v", err)
	}
	specs := 0
	for i := range strict.Manifests {
		m := &strict.Manifests[i]
		if err := MaterializeDSLV2Specs(m); err != nil {
			t.Fatalf("manifest %q: dslV2 spec does not decode: %v", m.ID, err)
		}
		if m.DSLV2 != nil {
			specs++
		}
		for _, r := range m.Routes {
			if r.DSLV2 != nil {
				specs++
			}
		}
		for _, hr := range m.HTMLRoutes {
			if hr.DSLV2 != nil {
				specs++
			}
		}
	}
	if specs == 0 {
		t.Fatal("embedded bundle carries no dslV2 specs; the lazy path is untested")
	}

	var loose compiledManifestBundle
	if err := json.Unmarshal(raw, &loose); err != nil {
		t.Fatalf("json.Unmarshal of embedded compiled.json: %v", err)
	}
	strictJSON, err := json.Marshal(strict)
	if err != nil {
		t.Fatalf("marshal strict bundle: %v", err)
	}
	looseJSON, err := json.Marshal(loose)
	if err != nil {
		t.Fatalf("marshal loader bundle: %v", err)
	}
	if !bytes.Equal(strictJSON, looseJSON) {
		t.Fatal("json.Unmarshal (loader path) and strict json.Decoder disagree on the embedded bundle")
	}
}

// TestBaselineRegistryLoadDecodesNoDSLV2Specs pins the lazy contract: building the registry from the embedded bundle
// (the loader's exact decode + register path) decodes zero `dslV2` specs; a route decodes its spec on first use.
func TestBaselineRegistryLoadDecodesNoDSLV2Specs(t *testing.T) {
	raw, err := gunzipEmbeddedCompiledManifests()
	if err != nil {
		t.Fatalf("gunzip embedded bundle: %v", err)
	}
	_, before := dsl.LazySpecCacheStats()
	var bundle compiledManifestBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatalf("decode: %v", err)
	}
	reg := &declarativeRegistry{byHost: make(map[string][]*DeclarativeAdapterManifest)}
	seenIDs, twinOwners := map[string]bool{}, map[string]string{}
	for i := range bundle.Manifests {
		if err := registerManifestInRegistry(reg, &bundle.Manifests[i], seenIDs, twinOwners); err != nil {
			t.Fatalf("register %q: %v", bundle.Manifests[i].ID, err)
		}
	}
	if _, after := dsl.LazySpecCacheStats(); after != before {
		t.Fatalf("registry build decoded %d dslV2 specs; it must decode none", after-before)
	}

	for _, m := range reg.manifests {
		for _, r := range m.Routes {
			if r.DSLV2 == nil {
				continue
			}
			_, before = dsl.LazySpecCacheStats()
			if r.DSLV2.Spec() == nil {
				t.Fatalf("manifest %q: dslV2 route spec does not decode", m.ID)
			}
			if _, after := dsl.LazySpecCacheStats(); after != before+1 {
				t.Fatalf("first use of a lazy spec should decode exactly once (decodes %d -> %d)", before, after)
			}
			return
		}
	}
	t.Fatal("no dslV2 twin route in the embedded bundle")
}

// TestParseDeclarativeManifestDSLV2ErrorsStayEager pins that a malformed `dslV2` spec still fails
// ParseDeclarativeManifest with the error the eager *dsl.Spec field produced.
func TestParseDeclarativeManifestDSLV2ErrorsStayEager(t *testing.T) {
	const base = `{"id":"x-test","name":"X","category":"developer","description":"d","domains":["example.com"],"dsl":2,` +
		`"routes":[{"match":{"pathPrefix":"/a"},"twin":{"id":"a","fetchUrl":"https://example.com/a","kind":"json"},"dslV2":%s}]}`
	for _, tc := range []struct {
		spec string
		want []string
	}{
		{`"str"`, []string{`manifest.routes[0].dslV2: expected JSON object`}},
		{`{"source":{"kind":5}}`, []string{
			`json: cannot unmarshal number into Go struct field plain.source.kind of type string`,
			`json: cannot unmarshal number into Go struct field SourceSpec.source.kind of type string`,
		}},
		{`{"defaults":{"bogus":{}}}`, []string{`manifest.routes[0].dslV2.defaults: unknown or case-mismatched JSON key "bogus"`}},
		{`{"defaults":5}`, []string{`manifest.routes[0].dslV2.defaults: expected JSON object`}},
		{`{"emit":{"sections":"x"}}`, []string{`manifest.routes[0].dslV2.emit.sections: expected JSON array`}},
	} {
		_, err := ParseDeclarativeManifest([]byte(fmt.Sprintf(base, tc.spec)))
		matched := false
		if err != nil {
			for _, w := range tc.want {
				if err.Error() == w {
					matched = true
					break
				}
			}
		}
		if !matched {
			t.Errorf("dslV2 %s: err = %v, want one of %q", tc.spec, err, tc.want)
		}
	}
}
