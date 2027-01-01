package dsl

import (
	"strings"
	"testing"
)

func TestSelectAllParentHeadingAndCompactGroupBy(t *testing.T) {
	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				SelectAll: map[string]HTMLSelectAllSpec{
					"items": {
						CSS: ".menu-item",
						ParentHeading: &HTMLParentHeadingSpec{
							ParentCSS:  ".menu-section",
							HeadingCSS: ".menu-section__header, h2",
							IntoField:  "secName",
						},
						Fields: map[string]HTMLFieldReadSpec{
							"name":  {CSSText: []string{".name"}},
							"price": {CSSText: []string{".price"}},
						},
					},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Dining Menu",
			Sections: []SectionSpec{
				{
					Heading:   "Menu & Details",
					ArrayPath: "items",
					ListStyle: "bullet",
					GroupBy: &GroupBySpec{
						Field:           "secName",
						HeadingTemplate: "{group}",
						CompactHeading:  true,
					},
					ItemVars: map[string]VarSpec{
						"nm": {Paths: []string{"name"}},
						"pr": {Paths: []string{"price"}},
						"sc": {Paths: []string{"secName"}},
					},
					RequireItemVar: "nm",
					ItemTemplate:   "**{nm}** ({pr})",
					RecordFields: map[string]string{
						"name":    "{nm}",
						"section": "{sc}",
						"price":   "{pr}",
					},
				},
			},
		},
	}
	if reason := ValidateSelectAllExcludeCSS(spec.Source.HTML.SelectAll["items"]); reason != "" {
		t.Fatalf("unexpected validation failure: %s", reason)
	}
	html := `<!doctype html><html><body>
		<section class="menu-section"><h2 class="menu-section__header">First Courses</h2>
			<div class="menu-item"><span class="name">Maitake</span><span class="price">$28</span></div>
			<div class="menu-item"><span class="name">Tartare</span><span class="price">$26</span></div>
		</section>
		<div class="menu-item"><span class="name">Bread</span><span class="price">$10</span></div>
	</body></html>`
	doc, ok := Execute(spec, Input{Body: html, URL: "https://example.com/menu"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	wantSub := "### First Courses\n- **Maitake** ($28)\n- **Tartare** ($26)\n\n- **Bread** ($10)"
	if !strings.Contains(doc.Markdown, wantSub) {
		t.Fatalf("compactHeading/parentHeading mismatch:\ngot:\n%s\nwant substring:\n%s", doc.Markdown, wantSub)
	}
	if len(doc.Records) != 3 || doc.Records[0]["section"] != "First Courses" || doc.Records[2]["section"] != nil {
		t.Fatalf("unexpected records: %+v", doc.Records)
	}

	// Collision validation check
	bad := HTMLSelectAllSpec{
		CSS:    ".x",
		Fields: map[string]HTMLFieldReadSpec{"sec": {CSSText: []string{"span"}}},
		ParentHeading: &HTMLParentHeadingSpec{
			ParentCSS:  ".p",
			HeadingCSS: "h2",
			IntoField:  "sec",
		},
	}
	if r := ValidateSelectAllExcludeCSS(bad); !strings.Contains(r, "collides with fields.sec") {
		t.Fatalf("expected field collision error, got %q", r)
	}
}

func TestNuxtDataFlatArrayHydration(t *testing.T) {
	html := `<!doctype html><html><head><title>Courses | Pratt</title>
	<script id="__NUXT_DATA__" type="application/json">[{"data":1},["Reactive",2],{"course":3},{"code":4,"longName":5,"credits":6},"ARCH-101","Architectural Design I",3]</script>
	</head><body><h1>Courses</h1></body></html>`
	objs := readNuxtDataObjects(html, HTMLNuxtDataSpec{})
	if len(objs) < 3 {
		t.Fatalf("expected >= 3 hydrated Nuxt objects, got %d: %+v", len(objs), objs)
	}
	foundCourse := false
	for _, raw := range objs {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if m["code"] == "ARCH-101" && m["longName"] == "Architectural Design I" {
			// Verify resolved numeric primitive 3 was NOT re-dereferenced into arr[3]!
			if ScalarToString(m["credits"]) != "3" {
				t.Fatalf("expected credits=3, got %#v", m["credits"])
			}
			foundCourse = true
		}
	}
	if !foundCourse {
		t.Fatalf("did not find hydrated ARCH-101 object in %+v", objs)
	}
}

func TestNuxtDataPathHydration(t *testing.T) {
	// Include >2000 scalar padding entries before departments so flat-array cap above MaxCollectionItems is exercised.
	var sb strings.Builder
	sb.WriteString(`<!doctype html><html><body><script id="__NUXT_DATA__" type="application/json">[{"pinia":1},["Reactive",2],{"departments":3},{"all":4},[2005]`)
	for i := 5; i < 2005; i++ {
		sb.WriteString(`,""`)
	}
	sb.WriteString(`,{"id":2006,"displayName":2007},"ARCHG","Architecture - Graduate"]</script></body></html>`)
	objs := readNuxtDataObjects(sb.String(), HTMLNuxtDataSpec{Path: "pinia.departments.all", MaxBytes: 64000, MaxObjects: 10})
	if len(objs) != 1 {
		t.Fatalf("expected 1 hydrated department object, got %d: %+v", len(objs), objs)
	}
	m, ok := objs[0].(map[string]any)
	if !ok || m["id"] != "ARCHG" || m["displayName"] != "Architecture - Graduate" {
		t.Fatalf("unexpected department object: %#v", objs[0])
	}
	bad := HTMLSourceSpec{NuxtData: map[string]HTMLNuxtDataSpec{"depts": {Path: "pinia..all"}}}
	if msg := ValidateHTMLScriptState(&bad, "test"); msg == "" {
		t.Fatalf("expected empty path segment to fail validation")
	}
}

func TestAutoColumnsDefaultFirstHeaderAndWAFRealBody(t *testing.T) {
	sec := SectionSpec{
		ArrayPath: "rows",
		AutoColumns: &AutoColumnsSpec{
			From:               AutoColumnsFromHeaderRow,
			DefaultFirstHeader: "Metric",
			HeaderFallback:     "Col {n}",
		},
	}
	if msg := ValidateSectionAutoColumns(sec); msg != "" {
		t.Fatalf("unexpected validation error: %s", msg)
	}
	badSec := SectionSpec{
		ArrayPath: "rows",
		AutoColumns: &AutoColumnsSpec{
			From:               AutoColumnsFromFirstRowKeys,
			DefaultFirstHeader: "Metric",
		},
	}
	if msg := ValidateSectionAutoColumns(badSec); !strings.Contains(msg, "defaultFirstHeader only applies to from headerRow") {
		t.Fatalf("expected defaultFirstHeader error, got %q", msg)
	}

	// Rich-body < 16 KiB page with passive challenge-platform script
	richSmall := `<html><head><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><h1>Product</h1></body></html>`
	if CheckWAFProbeOpts(strings.ToLower(richSmall), true) {
		t.Fatalf("expected GateChallengePlatform with <h1> to allow passive challenge-platform script")
	}
	if !CheckWAFProbeOpts(strings.ToLower(richSmall), false) {
		t.Fatalf("expected strict CheckWAFProbe (gateChallengePlatform=false) to reject challenge-platform")
	}
	shellSmall := `<html><head><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><div id="cf"></div></body></html>`
	if !CheckWAFProbeOpts(strings.ToLower(shellSmall), true) {
		t.Fatalf("expected GateChallengePlatform without rich body < 16 KiB to reject challenge-platform")
	}
}

func FuzzNuxtDataAndParentHeading(f *testing.F) {
	f.Add(`<script id="__NUXT_DATA__">[{"a":1},"hello"]</script><div class="p"><h2>H</h2><div class="c"><span>X</span></div></div>`)
	f.Add(`<script id="__NUXT_DATA__">[0,1,2,["Reactive",0],{"self":4}]</script>`)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 128*1024 {
			return
		}
		_ = readNuxtDataObjects(body, HTMLNuxtDataSpec{MaxBytes: 65536, MaxObjects: 20})
		doc := parseHTMLDoc(body, 65536)
		_ = evalHTMLSelectAll(doc, HTMLSelectAllSpec{
			CSS:      "div",
			MaxItems: 10,
			ParentHeading: &HTMLParentHeadingSpec{
				ParentCSS:  "section, div",
				HeadingCSS: "h1, h2, h3",
				IntoField:  "sec",
			},
			Fields: map[string]HTMLFieldReadSpec{
				"txt": {CSSText: []string{"span", ":scope"}},
			},
		}, &htmlReadContext{rawHTML: body})
	})
}

func TestRejectShellProbe(t *testing.T) {
	needles := []string{"Salesforce/Aura"}
	shell := asciiLowerString(`<html><head><script src="/s/sfsites/auraFW/javascript/salesforce/aura/app.js"></script></head><body><div id="auraErrorMessage"></div></body></html>`)
	if !CheckRejectShellProbe(shell, needles) {
		t.Fatal("empty Aura app shell must be rejected")
	}
	for _, rich := range []string{"<h1>QORE</h1>", "<article>x</article>", "<table><tr><td>1</td></tr></table>", `<script type="application/ld+json">{}</script>`, "__NEXT_DATA__", "__nuxt"} {
		if CheckRejectShellProbe(asciiLowerString(`<script src="/salesforce/aura/app.js"></script>`+rich), needles) {
			t.Fatalf("Aura page with rich body %q must pass", rich)
		}
	}
	if CheckRejectShellProbe(shell, nil) || CheckRejectShellProbe(shell, []string{""}) {
		t.Fatal("no needles must not reject")
	}
	if CheckRejectShellProbe(asciiLowerString("<p>plain</p>"), needles) {
		t.Fatal("absent marker must not reject")
	}
	g := &GuardSpec{RejectShellProbe: needles}
	if evalPreParseGuard(Input{Body: shell}, g, "html", nil) {
		t.Fatal("guard.rejectShellProbe must reject the empty shell")
	}
	if !evalPreParseGuard(Input{Body: "<html><h1>Fox 36</h1><script src=\"/salesforce/aura/a.js\"></script></html>"}, g, "html", nil) {
		t.Fatal("guard.rejectShellProbe must accept a rich page")
	}
}

// Property: a rejection always means the needle is present and no rich-body marker is.
func TestRejectShellProbeProperty(t *testing.T) {
	parts := []string{"salesforce/aura", "<h1", "<div>", "<table", "text", "__nuxt", "<article", "aura", "application/ld+json", ""}
	needles := []string{"salesforce/aura"}
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		for j, n := 0, i; j < 4; j, n = j+1, n/len(parts) {
			b.WriteString(parts[(n+j*7)%len(parts)])
		}
		low := b.String()
		got := CheckRejectShellProbe(low, needles)
		want := strings.Contains(low, "salesforce/aura") && !ProbeHasRichBody(low)
		if got != want {
			t.Fatalf("probe %q: got %v want %v", low, got, want)
		}
	}
}

func TestTitleStepValuesVar(t *testing.T) {
	lookup := func(name string) string {
		if name == "_generic" {
			return "search\n  Log In  \n\n" + strings.Repeat("x", MaxTitleStepValueBytes+1)
		}
		return ""
	}
	st := ResolveTitleStepValues(StepSpec{Op: "rejectNegativeTitle", Values: []string{"home page"}, ValuesVar: "_generic"}, lookup)
	if got := strings.Join(st.Values, "|"); got != "home page|search|Log In" {
		t.Fatalf("resolved values = %q", got)
	}
	for _, in := range []string{"Search", "log in!", "Home Page"} {
		if got := EvalRejectNegativeTitle(in, st); got != "" {
			t.Fatalf("rejectNegativeTitle(%q) = %q, want blank", in, got)
		}
	}
	if got := EvalRejectNegativeTitle("Trek Fuel EX 8", st); got != "Trek Fuel EX 8" {
		t.Fatalf("rejectNegativeTitle kept title = %q", got)
	}
	cc := ResolveTitleStepValues(StepSpec{Op: "cleanCompositeTitle", ValuesVar: "_generic"}, lookup)
	if got := EvalCleanCompositeTitle("Trek Fuel EX 8 | Search", cc, nil); got != "Trek Fuel EX 8" {
		t.Fatalf("cleanCompositeTitle = %q", got)
	}
	if same := ResolveTitleStepValues(StepSpec{Op: "rejectNegativeTitle", Values: []string{"a"}}, lookup); len(same.Values) != 1 {
		t.Fatalf("step without valuesVar changed: %+v", same.Values)
	}
	many := strings.Repeat("v\n", 2*MaxTitleStepValues)
	capped := ResolveTitleStepValues(StepSpec{Op: "rejectNegativeTitle", ValuesVar: "m"}, func(string) string { return many })
	if len(capped.Values) != MaxTitleStepValues {
		t.Fatalf("valuesVar not capped: %d", len(capped.Values))
	}
	if r := ValidateTitleStep(StepSpec{Op: "trim", ValuesVar: "x"}); r != TitleStepErrVarOp {
		t.Fatalf("non-title valuesVar reason = %q", r)
	}
	if r := ValidateTitleStep(StepSpec{Op: "cleanCompositeTitle", ValuesVar: "a.b"}); r != "cleanCompositeTitle."+TitleStepErrVarName {
		t.Fatalf("bad valuesVar reason = %q", r)
	}
	if r := ValidateTitleStep(StepSpec{Op: "cleanCompositeTitle", ValuesVar: "_generic"}); r != "" {
		t.Fatalf("valid valuesVar rejected: %q", r)
	}
}
