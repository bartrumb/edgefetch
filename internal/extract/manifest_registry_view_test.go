package extract

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestManifestRegistryViewProjection(t *testing.T) {
	in := `{"version":1,"manifests":[
		{"id":"a","name":"A <&>","category":"jobs","description":"d","domains":["a.example.com"],"exampleUrls":["https://a.example.com/x"],
		 "auth_mode":"key","hashRoutes":true,"dsl":2,"params":{"k":"v"},"justification":"j",
		 "match":{"hosts":["a.example.com"]},"twin":{"id":"a-twin","fetchUrl":"https://api/x","requires_page_key_opt_in":true,"auth_mode":"page-key"},
		 "extract":{"title":"$.t"},"dslV2":{"steps":[1,2,3]},"uses":"shared",
		 "routes":[{"match":{"pathPrefix":"/p"},"twin":{"id":"r1","fetchUrl":"https://api/r","auth_mode":"key"},"extract":{"x":1}},{"match":{}}],
		 "htmlRoutes":[{"id":"h1","match":{"hosts":["a.example.com"],"pathPrefix":"/j"},"mode":"list","fields":{"t":"h1"}}],
		 "catalog":{"platform":"shopify","pageSize":100},"min_interval_ms":5,"strict_robots":true},
		{"id":"b","name":"B","category":"docs","description":"","domains":[],"exampleUrls":[],"twin":null,"routes":null}
	]}`
	got, err := manifestRegistryViewFromBundle([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"manifests":[` +
		`{"id":"a","name":"A <&>","category":"jobs","description":"d","domains":["a.example.com"],"exampleUrls":["https://a.example.com/x"],` +
		`"auth_mode":"key","match":{},"twin":{"id":"a-twin","requires_page_key_opt_in":true,"auth_mode":"page-key"},` +
		`"extract":{},"dslV2":{},"uses":"shared",` +
		`"routes":[{"twin":{"id":"r1","auth_mode":"key"}},{}],` +
		`"htmlRoutes":[{"id":"h1","match":{"hosts":["a.example.com"],"pathPrefix":"/j"}}],` +
		`"catalog":{"platform":"shopify","pageSize":100},"min_interval_ms":5,"strict_robots":true},` +
		`{"id":"b","name":"B","category":"docs","description":"","domains":[],"exampleUrls":[],"routes":null}]}`
	if string(got) != want {
		t.Fatalf("view mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestManifestRegistryViewRejectsMalformedBundles(t *testing.T) {
	for _, in := range []string{
		``, `[]`, `{"manifests":[{"id":"a"}]`, `{"manifests":[{"id":"a"]}`, `{"manifests":[{"id":"a}]}`,
		`{"manifests":[{"id" "a"}]}`, `{"manifests":[{"id":"a",}]}`, `{"manifests":[{"twin":{"id":}}]}`,
		`{"manifests":[{"routes":[{"twin":"x"}]}]}`, `{"version":1} trailing`,
	} {
		if out, err := manifestRegistryViewFromBundle([]byte(in)); err == nil {
			t.Errorf("%q: want error, got %s", in, out)
		}
	}
	// Escaped keys and strings with structural characters are scanned correctly.
	got, err := manifestRegistryViewFromBundle([]byte(`{ "version" : 2 , "manifests" : [ { "id" : "a\"]}," , "extract" : { "s" : "}]" } } ] }`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"version":2,"manifests":[{"id":"a\"]},","extract":{}}]}`; string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestBuiltinManifestRegistryViewRetention(t *testing.T) {
	reset := func() {
		registryViewMu.Lock()
		registryViewCache = nil
		registryViewMu.Unlock()
		retainRegistryView.Store(false)
	}
	reset()
	t.Cleanup(reset)

	a, err := BuiltinManifestRegistryViewJSON()
	if err != nil {
		t.Fatal(err)
	}
	if registryViewCache != nil {
		t.Fatal("native binaries must not retain the view")
	}
	noteBaselineBundleForRegistryView([]byte(`{"version":1,"manifests":[]}`))
	if registryViewCache != nil {
		t.Fatal("registry load must not fill the view unless retention is on")
	}

	RetainBuiltinManifestRegistryView()
	raw, err := EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatal(err)
	}
	noteBaselineBundleForRegistryView(raw)
	b, err := BuiltinManifestRegistryViewJSON()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := BuiltinManifestRegistryViewJSON()
	if string(a) != string(b) || &b[0] != &c[0] {
		t.Fatal("retained view must equal the computed one and be returned without recomputing")
	}
}

// The embedded view must keep every field the hub reads with exactly the embedded bundle's values, and be much smaller.
func TestBuiltinManifestRegistryViewMatchesEmbeddedBundle(t *testing.T) {
	full, err := EmbeddedCompiledManifestJSON()
	if err != nil {
		t.Fatal(err)
	}
	view, err := BuiltinManifestRegistryViewJSON()
	if err != nil {
		t.Fatal(err)
	}
	if len(view)*4 > len(full) {
		t.Fatalf("registry view is %d B, want well under a quarter of the %d B bundle", len(view), len(full))
	}
	type obj = map[string]any
	var fb, vb struct {
		Version   any   `json:"version"`
		Manifests []obj `json:"manifests"`
	}
	if err := json.Unmarshal(full, &fb); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(view, &vb); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fb.Version, vb.Version) || len(fb.Manifests) != len(vb.Manifests) || len(fb.Manifests) == 0 {
		t.Fatalf("version/len mismatch: %v/%d vs %v/%d", fb.Version, len(fb.Manifests), vb.Version, len(vb.Manifests))
	}
	pick := func(m any, keys map[string]bool) obj {
		out := obj{}
		mm, _ := m.(obj)
		for k, v := range mm {
			if keys[k] {
				out[k] = v
			}
		}
		return out
	}
	for i, fm := range fb.Manifests {
		vm := vb.Manifests[i]
		id, _ := fm["id"].(string)
		for k := range registryViewVerbatimKeys {
			if !reflect.DeepEqual(fm[k], vm[k]) {
				t.Errorf("%s: %s differs", id, k)
			}
		}
		for k := range registryViewPresenceKeys {
			if (fm[k] != nil) != (vm[k] != nil) {
				t.Errorf("%s: presence of %s differs", id, k)
			}
		}
		if fm["twin"] != nil && !reflect.DeepEqual(pick(fm["twin"], registryViewTwinKeys), vm["twin"]) {
			t.Errorf("%s: twin projection differs", id)
		}
		fr, _ := fm["routes"].([]any)
		vr, _ := vm["routes"].([]any)
		if len(fr) != len(vr) {
			t.Errorf("%s: routes length %d vs %d", id, len(fr), len(vr))
		}
		for j := range min(len(fr), len(vr)) {
			ft := fr[j].(obj)["twin"]
			vt := vr[j].(obj)["twin"]
			if (ft == nil) != (vt == nil) || (ft != nil && !reflect.DeepEqual(pick(ft, registryViewTwinKeys), vt)) {
				t.Errorf("%s: routes[%d].twin projection differs", id, j)
			}
		}
		fh, _ := fm["htmlRoutes"].([]any)
		vh, _ := vm["htmlRoutes"].([]any)
		if len(fh) != len(vh) {
			t.Errorf("%s: htmlRoutes length %d vs %d", id, len(fh), len(vh))
		}
		for j := range min(len(fh), len(vh)) {
			if !reflect.DeepEqual(pick(fh[j], registryViewHTMLRouteKeys), vh[j]) {
				t.Errorf("%s: htmlRoutes[%d] projection differs", id, j)
			}
		}
	}
	if strings.Contains(string(view), `"fetchUrl"`) {
		t.Error("registry view leaks twin bodies (fetchUrl)")
	}
}
