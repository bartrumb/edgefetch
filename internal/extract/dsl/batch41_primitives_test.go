package dsl

import (
	"strings"
	"testing"
)

func TestBatch41HTMLTableAllTablesAndSlidingPairs(t *testing.T) {
	htmlBody := `<!doctype html><html><body>
		<table class="banner"><tr><td>Navigation</td></tr></table>
		<table class="summary">
			<tr><td>&nbsp;</td><th>Legal Name:</th><td>ACME LOGISTICS LLC</td><td></td><th>USDOT Number:</th><td>1234567</td></tr>
		</table>
		<table class="details">
			<tr><th>Operating Authority Status:</th><td>AUTHORIZED FOR Property</td><th>Power Units:</th><td>42</td></tr>
		</table>
	</body></html>`

	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				Tables: map[string]HTMLTableSpec{
					"firstOnly": {CSS: "table", Mode: "kv", NormalizeKeys: true},
					"multiKV":   {CSS: "table", Mode: "kv", AllTables: true, SlidingPairs: true, NormalizeKeys: true},
				},
			},
		},
		Vars: map[string]VarSpec{
			"firstLegal": {Paths: []string{"firstOnly.legal name"}},
			"legal":      {Paths: []string{"multiKV.legal name"}},
			"dot":        {Paths: []string{"multiKV.usdot number"}},
			"auth":       {Paths: []string{"multiKV.operating authority status"}},
			"units":      {Paths: []string{"multiKV.power units"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{legal} ({dot})",
			Bullets: []BulletSpec{
				{Label: "Authority", Template: "{auth}", WhenVar: "auth"},
				{Label: "Units", Template: "{units}", WhenVar: "units"},
				{Label: "FirstOnly", Template: "{firstLegal}", WhenVar: "firstLegal"},
			},
		},
	}

	doc, ok := Execute(spec, Input{Body: htmlBody, URL: "https://safer.fmcsa.dot.gov/query.asp"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if doc.Title != "ACME LOGISTICS LLC (1234567)" {
		t.Fatalf("unexpected title %q", doc.Title)
	}
	if !strings.Contains(doc.Markdown, "- **Authority**: AUTHORIZED FOR Property") ||
		!strings.Contains(doc.Markdown, "- **Units**: 42") ||
		strings.Contains(doc.Markdown, "FirstOnly") {
		t.Fatalf("unexpected markdown:\n%s", doc.Markdown)
	}
}

func FuzzBatch41HTMLTableAllTablesAndSlidingPairs(f *testing.F) {
	f.Add(`<table><tr><td></td><th>Key A:</th><td>Val 1</td></tr></table><table><tr><th>Key B:</th><td>Val 2</td></tr></table>`)
	f.Add(`<table><tr><td><table><tr><th>Nested:</th><td>Inner</td></tr></table></td></tr></table>`)
	f.Add(`<table><tr><td>A</td><td>B</td><td>C</td><td>D</td><td>E</td></tr></table>`)

	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				Tables: map[string]HTMLTableSpec{
					"kv":   {CSS: "table", Mode: "kv", AllTables: true, SlidingPairs: true, NormalizeKeys: true, MaxRows: 30, MaxCols: 8},
					"rows": {CSS: "table", Mode: "rows", AllTables: true, MaxRows: 30, MaxCols: 8},
				},
			},
		},
		Vars: map[string]VarSpec{
			"t": {Literal: "OK"},
			"a": {Paths: []string{"kv.key a"}},
			"n": {LenOf: "rows"},
		},
		Emit: EmitSpec{
			TitleTemplate: "{t} {a} {n}",
		},
	}

	f.Fuzz(func(t *testing.T, rawHTML string) {
		if len(rawHTML) > 65536 {
			return
		}
		d1, ok1 := Execute(spec, Input{Body: rawHTML, URL: "https://example.com/p"}, ExecuteOptions{})
		d2, ok2 := Execute(spec, Input{Body: rawHTML, URL: "https://example.com/p"}, ExecuteOptions{})
		if ok1 != ok2 {
			t.Fatalf("non-deterministic ok: %v vs %v", ok1, ok2)
		}
		if ok1 && (d1.Title != d2.Title || d1.Markdown != d2.Markdown) {
			t.Fatalf("non-deterministic output: %q vs %q", d1.Markdown, d2.Markdown)
		}
	})
}
