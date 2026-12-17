package extract

import (
	"reflect"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func collectDiagnostics(t *testing.T) func() []AdapterDiagnostic {
	t.Helper()
	var got []AdapterDiagnostic
	SetAdapterDiagnosticsObserver(func(d AdapterDiagnostic) { got = append(got, d) })
	t.Cleanup(func() { SetAdapterDiagnosticsObserver(nil) })
	return func() []AdapterDiagnostic { out := got; got = nil; return out }
}

func outcomesOf(ds []AdapterDiagnostic) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.AdapterID+":"+d.Stage+":"+d.Outcome+":"+d.Host)
	}
	return out
}

func TestAdapterDiagnosticsHTML(t *testing.T) {
	take := collectDiagnostics(t)
	const page = "https://pubmed.ncbi.nlm.nih.gov/123/?token=SECRET"

	if _, ok := ApplyDeclarativeHTMLExtractor(`<h1>T</h1><div id="eng-abstract"><p>Abs</p></div>`, page, "", nil); !ok {
		t.Fatal("fixture must be accepted")
	}
	if got := take(); len(got) != 0 {
		t.Fatalf("an accepted page is not reported, got %+v", got)
	}

	if _, ok := ApplyDeclarativeHTMLExtractor(`<h1>T</h1><p>redesigned page</p>`, page, "", nil); ok {
		t.Fatal("fixture must be refused")
	}
	got := take()
	if len(got) != 1 || got[0].Outcome != AdapterOutcomeGenericFallback || got[0].Stage != "html" || got[0].Host != "pubmed.ncbi.nlm.nih.gov" || got[0].AdapterID == "" {
		t.Fatalf("want one generic_fallback for pubmed, got %+v", got)
	}

	if _, ok := ApplyDeclarativeHTMLExtractor(`<h1>T</h1><p>x</p>`, "https://unknown.example.com/", "", nil); ok {
		t.Fatal("no adapter owns this host")
	}
	if got := take(); len(got) != 0 {
		t.Fatalf("a host without an adapter is not reported, got %+v", got)
	}
}

func TestAdapterDiagnosticsTwin(t *testing.T) {
	take := collectDiagnostics(t)
	m, ok := ResolveDeclarativeTwin("https://crates.io/crates/serde")
	if !ok {
		t.Fatal("crates.io twin must resolve")
	}
	if _, ok := m.Format(`{"errors":[{"detail":"Not Found"}]}`); ok {
		t.Fatal("an error body must be refused")
	}
	want := []string{m.AdapterID + ":twin:" + AdapterOutcomeTwinRejected + ":crates.io"}
	if got := outcomesOf(take()); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	zero, one := 0, 1
	rows := []map[string]any{{"a": 1}}
	for _, tc := range []struct {
		name string
		doc  *DeclarativeFormattedDoc
		want []string
	}{
		{"zero returned", &DeclarativeFormattedDoc{Markdown: "x", Returned: &zero}, []string{"a:twin:" + AdapterOutcomeEmptyRecords + ":a.example.com"}},
		{"records", &DeclarativeFormattedDoc{Markdown: "x", Returned: &one, Records: rows}, []string{}},
		{"no records declared", &DeclarativeFormattedDoc{Markdown: "x"}, []string{}},
	} {
		observeTwinOutcome(&DeclarativeTwinMatch{ID: "a", FetchURL: "https://a.example.com/x?key=1"}, tc.doc, true)
		if got := outcomesOf(take()); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSpecDeclaresRecords(t *testing.T) {
	list := dsl.Spec{Emit: dsl.EmitSpec{Sections: []dsl.SectionSpec{{RecordFields: map[string]string{"a": "{a}"}}}}}
	article := dsl.Spec{}
	if !specDeclaresRecords(&list) || specDeclaresRecords(&article) || specDeclaresRecords(nil) {
		t.Fatal("a spec with record fields declares records, others do not")
	}
	if specDeclaresRecords(&dsl.Spec{Variants: []dsl.VariantSpec{{Spec: list}, {Spec: article}}}) {
		t.Fatal("a spec with one branch without records must not count")
	}
	if !specDeclaresRecords(&dsl.Spec{Variants: []dsl.VariantSpec{{Spec: list}, {Spec: list}}}) {
		t.Fatal("a spec whose branches all have records must count")
	}
}

func TestAdapterDiagnosticsOffChangesNothing(t *testing.T) {
	const page = "https://pubmed.ncbi.nlm.nih.gov/123/"
	const body = `<h1>T</h1><div id="eng-abstract"><p>Abs</p></div>`
	off, okOff := ApplyDeclarativeHTMLExtractor(body, page, "", nil)
	take := collectDiagnostics(t)
	on, okOn := ApplyDeclarativeHTMLExtractor(body, page, "", nil)
	_ = take()
	if okOff != okOn || !reflect.DeepEqual(off, on) {
		t.Fatalf("diagnostics changed the result:\noff %+v\non  %+v", off, on)
	}
}
