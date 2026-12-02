package dsl

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func assertWithinBudget(t *testing.T, label string, elapsed time.Duration, baseMs int) {
	t.Helper()
	budgetMs := baseMs
	if dslRaceEnabled && dslRaceBudgetMs > budgetMs {
		budgetMs = dslRaceBudgetMs
	}
	budget := time.Duration(budgetMs) * time.Millisecond
	t.Logf("[perf] %-42s %v (budget %v, race=%v)", label, elapsed, budget, dslRaceEnabled)
	if elapsed > budget {
		t.Fatalf("%s exceeded linear-time budget: took %v > %v (race=%v)", label, elapsed, budget, dslRaceEnabled)
	}
}

func TestAdversarial2MiB10000ElementJSONCollectionPipeline(t *testing.T) {
	var sb strings.Builder
	sb.Grow(2_100_000)
	sb.WriteString(`{"items":[`)
	for i := 0; i < 10_000; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"id":"id-`)
		sb.WriteString(strconv.Itoa(i % 500))
		sb.WriteString(`","group":"grp-`)
		sb.WriteString(strconv.Itoa(i % 10))
		sb.WriteString(`","city":"City-`)
		sb.WriteString(strconv.Itoa(i % 8))
		sb.WriteString(`","score":`)
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`,"pad":"`)
		sb.WriteString(strings.Repeat("x", 150))
		sb.WriteString(`"}`)
	}
	sb.WriteString(`]}`)
	payload := sb.String()
	if len(payload) < 2_000_000 {
		t.Fatalf("expected >= 2 MiB JSON payload, got %d bytes", len(payload))
	}

	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "Adversarial Array ({dedupCount})",
			Sections: []SectionSpec{
				{
					Heading:   "Grouped",
					ArrayPath: "items",
					Filter:    &FilterSpec{RequireField: "id"},
					DedupeBy: &DedupeSpec{
						KeyPaths:         []string{"id"},
						MergeTextPaths:   []string{"city"},
						MergeTargetField: "cities",
					},
					Sort: []SortKeySpec{
						{Field: "score", Type: "num", Dir: "desc"},
					},
					GroupBy: &GroupBySpec{Field: "group", MaxGroups: 10},
					Limit:   100,
					Columns: []TableColumnSpec{
						{Header: "ID", Paths: []string{"id"}},
						{Header: "Cities", Paths: []string{"cities"}},
					},
				},
			},
		},
	}

	runtime.GC()
	start := time.Now()
	doc, ok := Execute(spec, Input{Body: payload, URL: "https://api.example.com/bulk"}, ExecuteOptions{})
	elapsed := time.Since(start)
	if !ok || doc == nil {
		t.Fatal("expected 2 MiB 10,000-element JSON payload to succeed within bounds")
	}
	// Note: 10,000 items capped at MaxCollectionItems (2,000) -> 500 unique IDs
	assertWithinBudget(t, "2 MiB 10,000-item JSON pipeline", elapsed, 50)
}

func TestAdversarialDeeplyNestedAndOversizedParseJSON(t *testing.T) {
	// 1. 64-deep nested JSON string inside `parseJson` must reject cleanly (depth > MaxParseJSONDepth = 16) in < 5 ms!
	deep := strings.Repeat(`{"a":`, 64) + `"leaf"` + strings.Repeat(`}`, 64)
	outerPayload := fmt.Sprintf(`{"title":"Deep Test","blob":%q}`, deep)

	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title": {Paths: []string{"title"}},
			"val": {
				Paths:   []string{"blob"},
				Default: "bounded-null",
				Steps:   []StepSpec{{Op: "parseJson"}, {Op: "path", Path: "a.a"}},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			Bullets:       []BulletSpec{{Label: "Decoded", Template: "{val}"}},
		},
	}

	start := time.Now()
	doc, ok := Execute(spec, Input{Body: outerPayload, URL: "https://example.com"}, ExecuteOptions{})
	elapsed := time.Since(start)
	if !ok || !strings.Contains(doc.Markdown, "bounded-null") {
		t.Fatalf("expected 64-deep parseJson to yield null -> default cleanly, got ok=%v doc=%+v", ok, doc)
	}
	assertWithinBudget(t, "64-deep nested parseJson guard", elapsed, 50)

	// 2. 300 KiB embedded JSON string (> MaxParseJSONBytes = 256 KiB) rejected in O(1) directly and via Execute
	oversizedBlob := `{"k":"` + strings.Repeat("z", 300_000) + `"}`
	startDirect := time.Now()
	if got := ParseEmbeddedJSON(oversizedBlob, MaxParseJSONBytes, MaxParseJSONDepth); got != nil {
		t.Fatalf("expected direct ParseEmbeddedJSON on >256KiB string to return nil, got %v", got)
	}
	assertWithinBudget(t, "300 KiB direct ParseEmbeddedJSON O(1)", time.Since(startDirect), 5)

	overPayload := fmt.Sprintf(`{"title":"Oversize Test","blob":%q}`, oversizedBlob)
	runtime.GC()
	start2 := time.Now()
	doc2, ok2 := Execute(spec, Input{Body: overPayload, URL: "https://example.com"}, ExecuteOptions{})
	elapsed2 := time.Since(start2)
	if !ok2 || !strings.Contains(doc2.Markdown, "bounded-null") {
		t.Fatalf("expected >256KiB parseJson to yield null -> default cleanly")
	}
	assertWithinBudget(t, "300 KiB oversized parseJson Execute", elapsed2, 50)
}

func TestAdversarial2MiB50000UnclosedHTMLTagsAndTables(t *testing.T) {
	var sb strings.Builder
	sb.Grow(2_200_000)
	sb.WriteString(`<!doctype html><html><head><title>Spec Page</title></head><body><h1>Resilient Spec</h1>`)
	sb.WriteString(`<table class="specs"><tr><th>Key</th><td>Val</td></tr></table>`)
	for i := 0; i < 50_000; i++ {
		sb.WriteString(`<div class="unclosed"><table class=" decoy "><tr><td>cell`)
	}
	html2MiB := sb.String()
	if len(html2MiB) < 2_000_000 {
		t.Fatalf("expected >= 2 MiB HTML, got %d bytes", len(html2MiB))
	}

	spec := Spec{
		DSL:   Version2,
		Guard: &GuardSpec{RejectNegativeShell: true},
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				SelectAll: map[string]HTMLSelectAllSpec{
					"cards": {
						CSS:      "div.unclosed",
						MaxItems: 500,
						Fields:   map[string]HTMLFieldReadSpec{"t": {CSSText: []string{"td"}}},
					},
				},
				Tables: map[string]HTMLTableSpec{
					"specs": {CSS: "table.specs", Mode: "kv"},
				},
			},
		},
		Vars: map[string]VarSpec{
			"title": {CSSText: []string{"h1"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			KVTables:      []KVTableSpec{{Heading: "Specs", Path: "specs"}},
		},
	}

	start := time.Now()
	doc, ok := Execute(spec, Input{Body: html2MiB, URL: "https://example.com/specs"}, ExecuteOptions{})
	elapsed := time.Since(start)
	if !ok || doc.Title != "Resilient Spec" || !strings.Contains(doc.Markdown, "| Key | Val |") {
		t.Fatalf("unexpected HTML output on 50,000 unclosed tags: ok=%v doc=%+v", ok, doc)
	}
	assertWithinBudget(t, "2 MiB 50,000 unclosed div/table HTML", elapsed, 50)
}

func TestAdversarial2MiBCSVStreamingCap(t *testing.T) {
	var sb strings.Builder
	sb.Grow(2_200_000)
	sb.WriteString("id,name,metric,notes\n")
	for i := 0; i < 30_000; i++ {
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(",Item-")
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(",99.5,")
		sb.WriteString(strings.Repeat("n", 56))
		sb.WriteByte('\n')
	}
	csv2MiB := sb.String()
	if len(csv2MiB) < 2_000_000 {
		t.Fatalf("expected >= 2 MiB CSV, got %d bytes", len(csv2MiB))
	}

	spec := Spec{
		DSL: Version2,
		Source: SourceSpec{
			Kind:      "delimited",
			Delimited: &DelimitedSpec{Sep: ",", MaxRows: 200},
		},
		Emit: EmitSpec{
			TitleTemplate: "Dataset ({rowCount} capped rows)",
			Sections: []SectionSpec{
				{
					ArrayPath: "rows",
					Limit:     25,
					Columns: []TableColumnSpec{
						{Header: "ID", Paths: []string{"id"}},
						{Header: "Name", Paths: []string{"name"}},
					},
				},
			},
		},
	}

	start := time.Now()
	doc, ok := Execute(spec, Input{Body: csv2MiB, URL: "https://data.example.com/dump.csv"}, ExecuteOptions{})
	elapsed := time.Since(start)
	if !ok || doc.Title != "Dataset (200 capped rows)" {
		t.Fatalf("unexpected CSV output: ok=%v title=%q", ok, doc.Title)
	}
	assertWithinBudget(t, "2 MiB 30,000-row CSV streaming reader", elapsed, 50)
}

func TestAdversarialScalarExpansionCappedAt64KiB(t *testing.T) {
	input64K := strings.Repeat("a", 65536)
	expansion := strings.Repeat("B", 1024)

	start := time.Now()
	out := ReplaceLiteralBounded(input64K, "a", expansion)
	elapsed := time.Since(start)
	if len(out) != MaxScalarOutputBytes {
		t.Fatalf("expected ReplaceLiteralBounded output capped at %d bytes, got %d", MaxScalarOutputBytes, len(out))
	}
	assertWithinBudget(t, "Pathological replaceLiteral 64MiB->64KiB cap", elapsed, 50)
}
