package dsl_test

// These tests read the embedded adapters through package extract and need the cache counters of export_test.go, so they
// live in the external test package of dsl.

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestBaselineRegistryLoadDecodesNoDSLV2Specs pins the lazy contract: building the registry from the embedded bundle
// decodes zero `dslV2` specs; a route decodes its spec on first use.
func TestBaselineRegistryLoadDecodesNoDSLV2Specs(t *testing.T) {
	f, err := os.Open("../manifests/compiled.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	_, before := dsl.LazySpecCacheStats()
	var bundle struct {
		Manifests []extract.DeclarativeAdapterManifest `json:"manifests"`
	}
	if err := json.NewDecoder(gz).Decode(&bundle); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// The first call in this test binary builds the registry.
	if got := len(extract.ListDeclarativeAdapters()); got != len(bundle.Manifests) {
		t.Fatalf("registry holds %d adapters, bundle %d", got, len(bundle.Manifests))
	}
	if _, after := dsl.LazySpecCacheStats(); after != before {
		t.Fatalf("registry build decoded %d dslV2 specs; it must decode none", after-before)
	}

	for _, m := range bundle.Manifests {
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

// TestOrdinaryPageNeedsFewSpecs guards the decoded-spec LRU. Every route without a host is offered every page, so when
// an ordinary page needs more specs than the LRU holds, each page decodes all of them again (about 40 ms in the Worker).
func TestOrdinaryPageNeedsFewSpecs(t *testing.T) {
	para := "<p>" + strings.Repeat("We walked along the river and saw birds. ", 60) + "</p>"
	pages := map[string]string{
		"article": `<html><head><title>A walk by the river</title></head><body><main><h1>A walk by the river</h1>` + para + `</main></body></html>`,
		"product": `<html><head><title>Blue Lamp</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Blue Lamp","sku":"BL1","offers":{"@type":"Offer","price":"19.90","priceCurrency":"USD"}}</script></head><body><main><h1>Blue Lamp</h1>` + para + `</main></body></html>`,
	}
	read := func(body string) {
		extract.ExtractHTMLDocumentFull(body, extract.FullExtractOptions{BaseURL: "https://example.com/page", OnlyMainContent: true})
	}
	for name, body := range pages {
		read(body) // builds the screens
		old := dsl.SetLazySpecCacheCapacity(1)
		dsl.SetLazySpecCacheCapacity(4096)
		_, before := dsl.LazySpecCacheStats()
		read(body)
		_, after := dsl.LazySpecCacheStats()
		dsl.SetLazySpecCacheCapacity(old)
		needed := int(after - before)
		t.Logf("%s needs %d decoded specs of %d slots", name, needed, dsl.DefaultLazySpecCacheCapacity)
		if needed > dsl.DefaultLazySpecCacheCapacity/2 {
			t.Errorf("%s page needs %d decoded specs, more than half the %d LRU slots: give the new host-less routes a guard that rejects early (requireAnyProbe or a raw requireVars)", name, needed, dsl.DefaultLazySpecCacheCapacity)
		}
	}
}
