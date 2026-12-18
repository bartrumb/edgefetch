package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func loadEmbeddedManifestsForTest(t *testing.T) []DeclarativeAdapterManifest {
	t.Helper()
	raw, err := gunzipEmbeddedCompiledManifests()
	if err != nil {
		t.Fatalf("gunzip embedded bundle: %v", err)
	}
	var bundle compiledManifestBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatalf("decode embedded bundle: %v", err)
	}
	return bundle.Manifests
}

// TestPageScreenAgreesWithExecute runs every dslV2 html route on its own adapter's recorded pages and on a sample of
// other adapters' pages: a page the screen rejects must come back empty from Execute, and a page it passes must give
// the same document whether or not Execute repeats the checks.
func TestPageScreenAgreesWithExecute(t *testing.T) {
	type page struct{ body, url string }
	own := map[string][]page{}
	var sample []page
	for i, f := range listRecordedAdapterFixtureFiles(t) {
		b, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		var fx recordedAdapterFixture
		if json.Unmarshal(b, &fx) != nil || !strings.Contains(fx.MockPayload, "<") {
			continue
		}
		p := page{fx.MockPayload, fx.InputURL}
		own[fx.AdapterID] = append(own[fx.AdapterID], p)
		for _, n := range fx.NegativeCases {
			own[fx.AdapterID] = append(own[fx.AdapterID], page{n.Payload, n.InputURL})
		}
		if i%60 == 0 && len(p.body) < 64<<10 {
			sample = append(sample, p)
		}
	}
	rejected, passed, unknown := 0, 0, 0
	for _, m := range loadEmbeddedManifestsForTest(t) {
		for i, hr := range htmlRoutesLikeInventory(&m) {
			if hr.DSLV2 == nil {
				continue
			}
			spec := hr.DSLV2.Spec()
			for _, p := range append(append([]page(nil), own[m.ID]...), sample...) {
				in := dsl.Input{Body: p.body, URL: p.url}
				rej, ok := hr.DSLV2.RejectsPage(in)
				doc, emitted := dsl.Execute(*spec, in, dsl.ExecuteOptions{})
				switch {
				case rej:
					rejected++
					if emitted {
						t.Errorf("%s htmlRoutes[%d] %s: screen rejected a page that Execute reads", m.ID, i, p.url)
					}
				case ok:
					passed++
					doc2, emitted2 := dsl.Execute(*spec, in, dsl.ExecuteOptions{PageScreened: true})
					a, _ := json.Marshal(doc)
					b, _ := json.Marshal(doc2)
					if emitted != emitted2 || string(a) != string(b) {
						t.Errorf("%s htmlRoutes[%d] %s: output differs when Execute skips the screened checks", m.ID, i, p.url)
					}
				default:
					unknown++
				}
			}
		}
	}
	t.Logf("rejected %d, passed %d, not screened %d", rejected, passed, unknown)
	if rejected == 0 || passed == 0 {
		t.Fatalf("test covers nothing: rejected %d, passed %d", rejected, passed)
	}
}
