package dsl

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func readExactLD(t testing.TB, body string, spec HTMLJSONLdSpec) []map[string]any {
	t.Helper()
	spec.ExactTypes = true
	if msg := ValidateHTMLScriptState(&HTMLSourceSpec{JSONLd: map[string]HTMLJSONLdSpec{"p": spec}}, "t"); msg != "" {
		t.Fatal(msg)
	}
	res, ok := readHTMLSource(Input{Body: body, URL: "https://example.com/"}, &HTMLSourceSpec{JSONLd: map[string]HTMLJSONLdSpec{"p": spec}}, ExecuteOptions{}, nil)
	if !ok {
		t.Fatal("reader refused the page")
	}
	var out []map[string]any
	for _, el := range res.rootObj["p"].([]any) {
		out = append(out, el.(map[string]any))
	}
	return out
}

func ldScript(s string) string { return `<script type="application/ld+json">` + s + `</script>` }

func TestJSONLdExactTypes(t *testing.T) {
	body := ldScript(`[{"@type":"CarWash","name":"wash"},{"@type":"https://schema.org/Car","name":"a"},{"@type":["Thing","http://SCHEMA.org/vehicle"],"name":"b"},{"@type":7,"name":"c"},{"name":"d"}]`)
	got := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"Vehicle", "car"}})
	if len(got) != 2 || got[0]["_type"] != "Car" || got[1]["_type"] != "vehicle" || got[1]["name"] != "b" {
		t.Fatalf("exact types: %v", got)
	}
	multi := ldScript(`{"@type":["MedicalWebPage","Drug"],"name":"x"}`)
	if got := readExactLD(t, multi, HTMLJSONLdSpec{Types: []string{"Drug", "MedicalWebPage"}}); len(got) != 1 || got[0]["_type"] != "Drug" {
		t.Fatalf("types is a priority list: %v", got)
	}
	all := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"*"}})
	if len(all) != 5 || all[0]["_type"] != "CarWash" || all[4]["_type"] != "" {
		t.Fatalf("wildcard: %v", all)
	}
	if got := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"car"}, MaxNodes: 1}); len(got) != 0 {
		t.Fatalf("maxNodes must cap the nodes visited: %v", got)
	}
}

func TestJSONLdExactTypesReadPastNodeSixty(t *testing.T) {
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, `{"@type":"WebPage","name":"p%d"},`, i)
	}
	body := ldScript(`{"@graph":[` + b.String() + `{"@type":"Dataset","name":"late"}]}`)
	if got := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"Dataset"}}); len(got) != 1 || got[0]["name"] != "late" {
		t.Fatalf("a typed node late in a large graph must be found: %v", got)
	}
}

func TestJSONLdNested(t *testing.T) {
	body := ldScript(`{"@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@type":"Car","name":"one"}},{"@type":"ListItem","item":{"@type":"Car","name":"two"}}],"about":{"@type":"Car","name":"zero"}}`)
	if got := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"Car"}}); len(got) != 0 {
		t.Fatalf("nested cars need nested: true, got %v", got)
	}
	got := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"Car"}, Nested: true})
	if len(got) != 3 || got[0]["name"] != "zero" || got[1]["name"] != "one" || got[2]["name"] != "two" {
		t.Fatalf("nested cars in sorted key order: %v", got)
	}
	graph := ldScript(`{"@graph":[{"@type":"Car","name":"top"}]}`)
	if got := readExactLD(t, graph, HTMLJSONLdSpec{Types: []string{"Car"}, Nested: true}); len(got) != 1 {
		t.Fatalf("a graph entry must be listed once: %v", got)
	}
}

func TestJSONLdObjectGraph(t *testing.T) {
	body := ldScript(`[{"@graph":{"@type":"Store","name":"a","@graph":[{"@type":"Store","name":"b"}],"department":{"@type":"Store","name":"c"}}},{"@type":"Store","name":"d"}]`)
	for nested, want := range map[bool]string{false: "a b d", true: "a c b d"} {
		var names []string
		for _, n := range readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"Store"}, Nested: nested}) {
			names = append(names, ScalarToString(n["name"]))
		}
		if got := strings.Join(names, " "); got != want {
			t.Errorf("nested=%v: %q, want %q", nested, got, want)
		}
	}
	deep := strings.Repeat(`{"@graph":`, 12) + `{"@type":"Store","name":"deep"}` + strings.Repeat(`}`, 12)
	if got := readExactLD(t, ldScript(deep), HTMLJSONLdSpec{Types: []string{"Store"}}); len(got) != 0 {
		t.Fatalf("object graphs past the depth limit are ignored: %v", got)
	}
}

func TestJSONLdResolveRefs(t *testing.T) {
	body := ldScript(`{"@graph":[
{"@type":"Dataset","name":"d","creator":[{"@id":"#a"},"Plain Name",{"@id":"#none"}],"offers":{"@id":"#o2"},"publisher":{"@id":"#a"},"license":{"@id":"#o","name":"own"}},
{"@id":"#a","@type":"Person","name":"Ada"},{"@id":"#o2","@type":"Offer","seller":{"@id":"#a"}}]}`)
	got := readExactLD(t, body, HTMLJSONLdSpec{Types: []string{"Dataset"}, ResolveRefs: []string{"creator", "offers.seller", "license", "missing.x"}})[0]
	for path, want := range map[string]string{"creator.0.name": "Ada", "creator.1": "Plain Name", "creator.2.@id": "#none", "offers.seller.name": "Ada", "license.name": "own", "publisher.name": "", "publisher.@id": "#a"} {
		if v := ScalarToString(GetByDotPath(got, path)); v != want {
			t.Errorf("%s = %q, want %q", path, v, want)
		}
	}
}

func TestJSONLdResolveRefsCycleAndSharedNodes(t *testing.T) {
	cycle := ldScript(`[{"@type":"Event","@id":"#e","name":"e","location":{"@id":"#e"}}]`)
	got := readExactLD(t, cycle, HTMLJSONLdSpec{Types: []string{"Event"}, ResolveRefs: []string{"location.location.location.location"}})
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("a self reference must not build a cyclic value: %v", err)
	}
	if v := ScalarToString(GetByDotPath(got[0], "location.name")); v != "e" {
		t.Fatalf("self reference resolves once per path step, got %q", v)
	}

	// 200 nodes share one node with 50,000 sellers: the copy budget keeps this fast.
	var b strings.Builder
	for range 200 {
		b.WriteString(`{"@type":"Event","name":"x","offers":{"@id":"#o"}},`)
	}
	big := ldScript(`{"@graph":[` + b.String() + `{"@id":"#o","@type":"Offer","seller":[` + strings.TrimSuffix(strings.Repeat(`{"@id":"#o"},`, 50_000), ",") + `]}]}`)
	start := time.Now()
	if got := readExactLD(t, big, HTMLJSONLdSpec{Types: []string{"Event"}, ResolveRefs: []string{"offers.seller"}}); len(got) != 200 {
		t.Fatalf("got %d events", len(got))
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("shared references took %v", d)
	}
}

func FuzzDSLJSONLdGraph(f *testing.F) {
	f.Add(`{"@graph":[{"@type":"Car","seller":{"@id":"#a"}},{"@id":"#a","name":"x"}]}`, "Car", "seller")
	f.Add(`[{"@id":"#a","a":{"@id":"#b"}},{"@id":"#b","a":{"@id":"#a"},"name":"q"}]`, "*", "a.a.a")
	f.Add(strings.Repeat(`{"a":[`, 40), "*", "a")
	f.Fuzz(func(t *testing.T, ld, typ, ref string) {
		if len(ld) > 1<<16 {
			return
		}
		spec := HTMLJSONLdSpec{Types: []string{typ}, ExactTypes: true, Nested: true, ResolveRefs: []string{ref}}
		if ValidateHTMLScriptState(&HTMLSourceSpec{JSONLd: map[string]HTMLJSONLdSpec{"p": spec}}, "t") != "" {
			return
		}
		a := newJSONLDPageCache(ldScript(ld)).readExact(spec)
		b := newJSONLDPageCache(ldScript(ld)).readExact(spec)
		if a == nil || len(a) > MaxJSONLdGraphNodes {
			t.Fatalf("got %d nodes", len(a))
		}
		ja, errA := json.Marshal(a)
		jb, errB := json.Marshal(b)
		if errA != nil || errB != nil || string(ja) != string(jb) {
			t.Fatalf("unstable or cyclic result: %v %v", errA, errB)
		}
	})
}

func TestRejectSmallPage(t *testing.T) {
	g := &GuardSpec{RejectSmallPage: []SmallPageRule{
		{MaxBytes: 1000, AnyOf: []string{"Down For Maintenance"}},
		{MaxBytes: 500, AnyOf: []string{`<div id="root"></div>`}, UnlessAny: []string{"<h1", "<table"}},
	}}
	if msg := ValidateRejectSmallPage(g); msg != "" {
		t.Fatal(msg)
	}
	pad := strings.Repeat(" ", 1000)
	for body, pass := range map[string]bool{
		"<p>We are down for MAINTENANCE.</p>":       false,
		"<p>We are down for maintenance.</p>" + pad: true,
		`<div id="root"></div>`:                     false,
		`<div id="root"></div><h1>Real</h1>`:        true,
		`<div id="root"></div>` + pad[:600]:         true,
		"<p>Fine</p>":                               true,
	} {
		if got := evalPreParseGuard(Input{Body: body}, g, "html", nil); got != pass {
			t.Errorf("%.40q (%d bytes): pass=%v, want %v", body, len(body), got, pass)
		}
	}
}
