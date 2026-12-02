package dsl

import (
	"strings"
	"testing"
)

func intPtr(v int) *int           { return &v }
func boolPtr(v bool) *bool        { return &v }
func floatPtr(v float64) *float64 { return &v }

// 1. Primitive #1: Multi-shape dispatch (`variants`)
func TestPrimitive01MultiShapeDispatch(t *testing.T) {
	spec := Spec{
		DSL: Version2,
		Variants: []VariantSpec{
			{
				When: ShapePredicate{CheckRootArray: true},
				Spec: Spec{
					Source: SourceSpec{
						Kind: "json",
						JSON: &JSONSourceSpec{WrapRootArrayAs: "items"},
					},
					Vars: map[string]VarSpec{
						"n": {Paths: []string{"items"}, Format: "array_len"},
					},
					Emit: EmitSpec{
						TitleTemplate: "Search Results ({n})",
						Sections: []SectionSpec{
							{
								ArrayPath: "items",
								Columns: []TableColumnSpec{
									{Header: "ID", Paths: []string{"id"}, Code: true},
									{Header: "Name", Paths: []string{"name"}},
								},
							},
						},
					},
				},
			},
			{
				When: ShapePredicate{HasPath: "item.title"},
				Spec: Spec{
					Source: SourceSpec{
						Kind: "json",
						JSON: &JSONSourceSpec{RootPath: "item"},
					},
					Vars: map[string]VarSpec{
						"title": {Paths: []string{"title"}},
						"body":  {Paths: []string{"summary"}},
					},
					Emit: EmitSpec{
						TitleTemplate: "{title}",
						BodyVar:       "body",
					},
				},
			},
		},
	}

	// Branch 1: Root JSON array
	listDoc, ok := Execute(spec, Input{
		Body: `[{"id":"p-1","name":"Alpha"},{"id":"p-2","name":"Beta"}]`,
		URL:  "https://api.example.com/items",
	}, ExecuteOptions{})
	if !ok || listDoc.Title != "Search Results (2)" || !strings.Contains(listDoc.Markdown, "| `p-1` | Alpha |") {
		t.Fatalf("unexpected list variant output: ok=%v doc=%+v", ok, listDoc)
	}

	// Branch 2: Single detail object
	detailDoc, ok := Execute(spec, Input{
		Body: `{"item":{"title":"Single Widget","summary":"Detailed specification."}}`,
		URL:  "https://api.example.com/items/p-1",
	}, ExecuteOptions{})
	if !ok || detailDoc.Title != "Single Widget" || !strings.Contains(detailDoc.Markdown, "Detailed specification.") {
		t.Fatalf("unexpected detail variant output: ok=%v doc=%+v", ok, detailDoc)
	}
}

// 2. Primitive #2: Deterministic date formatting (`formatDate`)
func TestPrimitive02DateFormat(t *testing.T) {
	cases := []struct {
		name   string
		in     any
		spec   DateFormatSpec
		expect string
	}{
		{"iso8601_to_isoDate", "2026-03-29T17:15:21.150Z", DateFormatSpec{Output: "isoDate"}, "2026-03-29"},
		{"rfc1123_to_humanDate", "Sun, 29 Mar 2026 17:15:21 GMT", DateFormatSpec{Output: "humanDate"}, "Mar 29, 2026"},
		{"us_slash_to_isoDate", "3/5/2026", DateFormatSpec{Output: "isoDate"}, "2026-03-05"},
		{"compact_ymd", "20261124", DateFormatSpec{Output: "isoDate"}, "2026-11-24"},
		{"epoch_sec", 1706745600, DateFormatSpec{Output: "isoDateTime"}, "2024-02-01T00:00:00Z"},
		{"epoch_ms", int64(1706745600000), DateFormatSpec{Output: "isoDate"}, "2024-02-01"},
		{"date_parts_array", []any{2025, 7, 4}, DateFormatSpec{Output: "humanDate"}, "Jul 4, 2025"},
		{"custom_strftime_layout", "24/11/2026", DateFormatSpec{InputLayouts: []string{"%d/%m/%Y"}, Output: "YYYY-MM-DD"}, "2026-11-24"},
		{"invalid_keep", "TBD Quarter 4", DateFormatSpec{Output: "isoDate", OnInvalid: "keep"}, "TBD Quarter 4"},
		{"invalid_empty", "not-a-date", DateFormatSpec{Output: "isoDate", OnInvalid: "empty"}, ""},
	}
	for _, tc := range cases {
		got := FormatDateValue(tc.in, &tc.spec)
		if got != tc.expect {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.expect)
		}
	}
}

// 3. Primitive #3: Prefilter & Negative-Shell / JSON-Error Guards (`guard`)
func TestPrimitive03Guards(t *testing.T) {
	htmlSpec := Spec{
		DSL: Version2,
		Guard: &GuardSpec{
			RequireAnyProbe:     []string{"product-card"},
			RejectNegativeShell: true,
			GenericTitles:       []string{"Acme Store"},
			PathExemptions:      []string{"/help/error-codes"},
		},
		Source: SourceSpec{Kind: "html", HTML: &HTMLSourceSpec{}},
		Vars: map[string]VarSpec{
			"title": {CSSText: []string{"h1"}},
			"sku":   {CSSText: []string{".product-card .sku"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			Bullets:       []BulletSpec{{Label: "SKU", Template: "`{sku}`"}},
		},
	}

	// Positive HTML on exempted `/help/error-codes` path succeeds
	okHTML := `<!doctype html><html><head><title>E010 Sensor Fault</title></head><body><h1>E010 Sensor Fault</h1><div class="product-card"><span class="sku">BOSCH-E010</span></div></body></html>`
	if doc, ok := Execute(htmlSpec, Input{Body: okHTML, URL: "https://example.com/help/error-codes/e010"}, ExecuteOptions{}); !ok || doc.Title != "E010 Sensor Fault" {
		t.Fatalf("expected exempted path HTML to pass guard, got ok=%v doc=%+v", ok, doc)
	}

	// Missing 64 KiB probe rejected immediately
	if _, ok := Execute(htmlSpec, Input{Body: `<html><head><title>Valid</title></head><body><h1>Valid</h1></body></html>`, URL: "https://example.com/p/1"}, ExecuteOptions{}); ok {
		t.Fatal("expected missing requireAnyProbe token to fail guard")
	}

	// Adapter-local generic title rejected on this adapter...
	genericShell := `<html><head><title>Acme Store</title></head><body><h1>Acme Store</h1><div class="product-card"><span class="sku">X</span></div></body></html>`
	if _, ok := Execute(htmlSpec, Input{Body: genericShell, URL: "https://example.com/p/1"}, ExecuteOptions{}); ok {
		t.Fatal("expected adapter-local genericTitle 'Acme Store' to be rejected")
	}
	// ...but NOT rejected on an unrelated adapter without that genericTitle!
	if CheckNegativeHTMLShell(genericShell, "https://other.example.com/p/1", nil, nil, nil) {
		t.Fatal("adapter-local brand name must NEVER trigger global CheckNegativeHTMLShell")
	}

	// WAF / 404 / Maintenance / Empty CSR shell rejected
	for _, neg := range []string{
		`<html><head><title>404 Not Found</title></head><body><div class="product-card">x</div></body></html>`,
		`<html><head><title>Just a moment...</title></head><body><div class="product-card">x</div></body></html>`,
		`<html><head><title>Scheduled Maintenance</title></head><body><div class="product-card">x</div></body></html>`,
		`<html><head><title>Valid Product</title></head><body><div id="root" class="product-card"></div></body></html>`,
	} {
		if _, ok := Execute(htmlSpec, Input{Body: neg, URL: "https://example.com/p/1"}, ExecuteOptions{}); ok {
			t.Fatalf("expected negative shell to be rejected: %s", neg)
		}
	}

	// JSON error envelope guard
	if !CheckNegativeJSONError(map[string]any{"status": 404, "error": "Not found"}) {
		t.Fatal("expected 404 error envelope to be rejected")
	}
	if !CheckNegativeJSONError(map[string]any{"success": false, "message": "Invalid token"}) {
		t.Fatal("expected success:false envelope to be rejected")
	}
	if CheckNegativeJSONError(map[string]any{"errors": []any{"partial warning"}, "data": map[string]any{"id": "123"}}) {
		t.Fatal("partial GraphQL response with non-empty data object must not be rejected")
	}
}

// 4 & 6. Primitives #4 (`selectAll`) and #6 (`htmlTable` rows/kv & `htmlDlKv`) + #14 (`kvTable`)
func TestPrimitives04And06And14HTMLSelectAllTablesAndDL(t *testing.T) {
	rawHTML := `<!doctype html><html><body>
		<h1>Trail Spec Sheet</h1>
		<dl class="meta-dl">
			<dt>Frame Material:</dt><dd>Carbon CC</dd>
			<dt>Wheel Size:</dt><dd>29 in</dd>
		</dl>
		<table class="kv-specs">
			<tr><th>Motor</th><td>TQ HPR50</td><th>Battery</th><td>360 Wh</td></tr>
			<tr><th>Torque:</th><td>50 Nm</td><th>Weight:</th><td>18.4 kg</td></tr>
		</table>
		<table class="geo-table">
			<thead><tr><th>Size</th><th>Reach</th><th>Stack</th></tr></thead>
			<tbody>
				<tr><td>M</td><td>455 mm</td><td>618 mm</td></tr>
				<tr><td>L</td><td>475 mm</td><td>627 mm</td></tr>
			</tbody>
		</table>
		<ul class="dealers">
			<li class="dealer"><a class="name" href="https://shop1.example.com">Peak Cycles</a><span class="city">Boulder</span></li>
			<li class="dealer"><a class="name" href="https://shop2.example.com">Summit Bikes</a><span class="city">Denver</span></li>
		</ul>
	</body></html>`

	spec := Spec{
		DSL: Version2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				SelectAll: map[string]HTMLSelectAllSpec{
					"dealers": {
						CSS:      "ul.dealers > li.dealer",
						MaxItems: 50,
						Fields: map[string]HTMLFieldReadSpec{
							"name": {CSSText: []string{"a.name"}},
							"url":  {CSSAttr: &CSSAttrSpec{Selector: "a.name", Attr: "href"}},
							"city": {CSSText: []string{"span.city"}},
						},
					},
				},
				Tables: map[string]HTMLTableSpec{
					"specsKv": {CSS: "table.kv-specs", Mode: "kv"},
					"geoRows": {CSS: "table.geo-table", Mode: "rows"},
				},
				DLKv: map[string]HTMLDLKvSpec{
					"dlSpecs": {CSS: "dl.meta-dl", NormalizeKeys: boolPtr(false)},
				},
			},
		},
		Vars: map[string]VarSpec{
			"title": {CSSText: []string{"h1"}},
			"frame": {Paths: []string{"dlSpecs.Frame Material"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			Bullets:       []BulletSpec{{Label: "Frame", Template: "{frame}"}},
			KVTables: []KVTableSpec{
				{
					Heading:     "Drive System",
					Path:        "specsKv",
					AllowKeys:   []string{"Motor", "Torque", "Battery"},
					Labels:      map[string]string{"Torque": "Peak Torque"},
					IncludeRest: true,
				},
			},
			Sections: []SectionSpec{
				{
					Heading:   "Geometry",
					ArrayPath: "geoRows",
					Columns: []TableColumnSpec{
						{Header: "Size", Paths: []string{"Size"}},
						{Header: "Reach", Paths: []string{"Reach"}},
						{Header: "Stack", Paths: []string{"Stack"}},
					},
				},
				{
					Heading:         "Authorized Dealers",
					ArrayPath:       "dealers",
					CollectLinkVars: []string{"url"},
					Columns: []TableColumnSpec{
						{Header: "Dealer", Template: "[{name}]({url})"},
						{Header: "City", Paths: []string{"city"}},
					},
				},
			},
		},
	}

	doc, ok := Execute(spec, Input{Body: rawHTML, URL: "https://bikes.example.com/models/trail"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed on HTML selectAll + table + dl spec")
	}
	for _, want := range []string{
		"# Trail Spec Sheet",
		"- **Frame**: Carbon CC",
		"## Drive System",
		"| Motor | TQ HPR50 |",
		"| Peak Torque | 50 Nm |",
		"| Weight | 18.4 kg |",
		"## Geometry",
		"| M | 455 mm | 618 mm |",
		"| [Peak Cycles](https://shop1.example.com) | Boulder |",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("missing %q in markdown:\n%s", want, doc.Markdown)
		}
	}
	if len(doc.Links) != 2 || doc.Links[0] != "https://shop1.example.com" {
		t.Fatalf("unexpected links: %+v", doc.Links)
	}
}

// 5, 11, 16. Primitives #5 (`formatCurrency`), #11 (`formatNumber`), #16 (`formatBytes`, `formatDuration`, `formatUnit`)
func TestPrimitives05And11And16TypedFormatters(t *testing.T) {
	if got := FormatCurrencyValue(129950, &CurrencyFormatSpec{Currency: "USD", Scale: 0.01}, nil, nil); got != "$1,299.50" {
		t.Fatalf("currency symbol cents: got %q", got)
	}
	if got := FormatCurrencyValue("19800", &CurrencyFormatSpec{CurrencyPath: "cur"}, map[string]any{"cur": "JPY"}, nil); got != "¥19,800" {
		t.Fatalf("currency JPY 0-dec: got %q", got)
	}
	if got := FormatCurrencyValue(49.9, &CurrencyFormatSpec{Currency: "EUR", Style: "iso"}, nil, nil); got != "49.90 EUR" {
		t.Fatalf("currency ISO: got %q", got)
	}
	if got := FormatNumberValue(0.8426, &NumberFormatSpec{Scale: 100, Decimals: intPtr(1), Suffix: "%"}); got != "84.3%" {
		t.Fatalf("number percent: got %q", got)
	}
	if got := FormatNumberValue(1250000, &NumberFormatSpec{Compact: true}); got != "1.2M" && got != "1.3M" {
		t.Fatalf("number compact: got %q", got)
	}
	if got := FormatBytesValue(1572864, &BytesFormatSpec{Style: "iec"}); got != "1.5 MiB" {
		t.Fatalf("bytes IEC: got %q", got)
	}
	if got := FormatBytesValue(2500000, &BytesFormatSpec{Style: "si"}); got != "2.5 MB" {
		t.Fatalf("bytes SI: got %q", got)
	}
	if got := FormatDurationValue("PT1H2M3S", &DurationFormatSpec{Style: "human"}); got != "1h 2m 3s" {
		t.Fatalf("duration ISO human: got %q", got)
	}
	if got := FormatDurationValue(125, &DurationFormatSpec{Style: "clock"}); got != "02:05" {
		t.Fatalf("duration clock: got %q", got)
	}
	if got := FormatUnitValue(360, &UnitFormatSpec{Unit: "Wh"}, nil, nil); got != "360 Wh" {
		t.Fatalf("unit: got %q", got)
	}
}

// 8, 9, 10, 17. Primitives #8 (`split`/`join`), #9 (`slugToTitle`/`case`/`truncate`), #10 (`lookup`/`when`/`coalesce`), #17 (`parseJson`)
func TestPrimitives08And09And10And17PipelineSteps(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title": {
				Paths: []string{"slug"},
				Steps: []StepSpec{{Op: "slugToTitle"}},
			},
			"price": {
				Paths: []string{"vuePayload"},
				Steps: []StepSpec{
					{Op: "parseJson"},
					{Op: "path", Path: "pricing.amountCents"},
					{Op: "formatCurrency", Currency: &CurrencyFormatSpec{Currency: "EUR", Scale: 0.01}},
				},
			},
			"badJson": {
				Paths:   []string{"brokenJson"},
				Default: "Fallback OK",
				Steps:   []StepSpec{{Op: "parseJson"}, {Op: "path", Path: "x"}},
			},
			"statusLabel": {
				Paths: []string{"statusCode"},
				Steps: []StepSpec{
					{
						Op:      "lookup",
						Map:     map[string]string{"1": "In Stock", "2": "Pre-Order", "3": "Discontinued"},
						Default: "Unknown",
					},
				},
			},
			"tagsJoined": {
				Paths: []string{"rawTags"},
				Steps: []StepSpec{
					{Op: "split", Sep: "|"},
					{Op: "join", Sep: ", "},
					{Op: "case", CaseMode: "upper"},
				},
			},
			"tier": {
				Paths: []string{"score"},
				Steps: []StepSpec{
					{
						Op:   "when",
						When: &ConditionSpec{Op: "gte", Num: floatPtr(90)},
						Then: "Gold",
						Else: "Standard",
					},
				},
			},
			"shortDesc": {
				Paths: []string{"desc"},
				Steps: []StepSpec{
					{Op: "trimPrefix", Prefix: "NOTE:", IgnoreCase: true},
					{Op: "trim"},
					{Op: "truncate", MaxChars: 8, Ellipsis: "…"},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			Bullets: []BulletSpec{
				{Label: "Price", Template: "{price}"},
				{Label: "Broken", Template: "{badJson}"},
				{Label: "Status", Template: "{statusLabel}"},
				{Label: "Tags", Template: "{tagsJoined}"},
				{Label: "Tier", Template: "{tier}"},
				{Label: "Summary", Template: "{shortDesc}"},
			},
		},
	}

	payload := `{
		"slug": "endeavour-5-advance_plus",
		"vuePayload": "{\"pricing\":{\"amountCents\":349900}}",
		"brokenJson": "{not valid json",
		"statusCode": 2,
		"rawTags": "urban | trekking | bosch",
		"score": 94.5,
		"desc": "note: 日本語の電動アシスト自転車です"
	}`
	doc, ok := Execute(spec, Input{Body: payload, URL: "https://example.com/bike"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed")
	}
	for _, want := range []string{
		"# Endeavour 5 Advance Plus",
		"- **Price**: €3,499.00",
		"- **Broken**: Fallback OK",
		"- **Status**: Pre-Order",
		"- **Tags**: URBAN, TREKKING, BOSCH",
		"- **Tier**: Gold",
		"- **Summary**: 日本語の電動アシ…",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("missing %q in:\n%s", want, doc.Markdown)
		}
	}
}

// 7, 13, 19, 20. Collection Primitives: `filter`, `dedupeBy`, `sort`, `groupBy`, `count`, `sum`, `Pagination`
func TestPrimitives07And13And19And20CollectionOps(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"activeJobs": {
				ArrayPath: "jobs",
				Filter: &FilterSpec{
					All: []ConditionSpec{
						{Field: "archived", Op: "notEquals", Value: "true"},
					},
				},
				DedupeBy: &DedupeSpec{
					KeyPaths:          []string{"reqId"},
					MergeTextPaths:    []string{"city+country"},
					MergeTargetField:  "locations",
					OrBoolPaths:       []string{"remote"},
					OrBoolTargetField: "isRemote",
				},
				Sort: []SortKeySpec{
					{Field: "isRemote", Type: "bool", Dir: "desc"},
					{Field: "salary", Type: "num", Dir: "desc"},
				},
			},
		},
		Vars: map[string]VarSpec{
			"jobCount": {
				Paths: []string{"activeJobs"},
				Steps: []StepSpec{{Op: "count"}},
			},
			"totalPayroll": {
				Paths: []string{"activeJobs"},
				Steps: []StepSpec{
					{Op: "sum", Path: "salary"},
					{Op: "formatCurrency", Currency: &CurrencyFormatSpec{Currency: "USD", Decimals: intPtr(0)}},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Open Roles ({jobCount})",
			Bullets:       []BulletSpec{{Label: "Combined Base", Template: "{totalPayroll}"}},
			Sections: []SectionSpec{
				{
					Heading:   "By Department",
					ArrayPath: "activeJobs",
					GroupBy:   &GroupBySpec{Field: "dept", HeadingTemplate: "{group} ({count})"},
					RecordFields: map[string]string{
						"id":    "{reqId}",
						"title": "{title}",
					},
					Columns: []TableColumnSpec{
						{Header: "Role", Paths: []string{"title"}},
						{Header: "Locations", Paths: []string{"locations"}},
						{Header: "Salary", Paths: []string{"salary"}, Format: "usd_compact"},
					},
				},
			},
			Pagination: &PaginationSpec{
				TotalPath:  "totalAvailable",
				CursorMode: "id",
				IDField:    "reqId",
			},
		},
	}

	payload := `{
		"totalAvailable": 10,
		"jobs": [
			{"reqId":"R1","dept":"Engineering","title":"Systems Engineer","city":"Austin","country":"US","remote":false,"salary":180000,"archived":false},
			{"reqId":"R1","dept":"Engineering","title":"Systems Engineer","city":"Berlin","country":"DE","remote":true,"salary":180000,"archived":false},
			{"reqId":"R2","dept":"Engineering","title":"Compiler Engineer","city":"Zurich","country":"CH","remote":false,"salary":210000,"archived":false},
			{"reqId":"R3","dept":"Design","title":"Product Designer","city":"London","country":"UK","remote":true,"salary":150000,"archived":false},
			{"reqId":"R4","dept":"Design","title":"Old Role","city":"NYC","country":"US","remote":false,"salary":120000,"archived":true}
		]
	}`

	doc, ok := Execute(spec, Input{Body: payload, URL: "https://jobs.example.com"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed on collection pipeline")
	}
	for _, want := range []string{
		"# Open Roles (3)",
		"- **Combined Base**: $540,000",
		"## By Department",
		"### Engineering (2)",
		"| Systems Engineer | Austin, US; Berlin, DE | $180,000 |",
		"| Compiler Engineer | Zurich, CH | $210,000 |",
		"### Design (1)",
		"| Product Designer | London, UK | $150,000 |",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("missing %q in:\n%s", want, doc.Markdown)
		}
	}
	// Verify R1 sorted ahead of R2 inside Engineering because `isRemote` was OR-merged to true!
	idxR1 := strings.Index(doc.Markdown, "Systems Engineer")
	idxR2 := strings.Index(doc.Markdown, "Compiler Engineer")
	if idxR1 < 0 || idxR2 < 0 || idxR1 > idxR2 {
		t.Fatalf("expected OR-merged remote R1 before non-remote R2:\n%s", doc.Markdown)
	}
	if doc.Total == nil || *doc.Total != 10 || doc.Returned == nil || *doc.Returned != 3 || doc.Truncated == nil || !*doc.Truncated || doc.NextCursor != "R3" {
		t.Fatalf("unexpected pagination meta: total=%v returned=%v truncated=%v next=%q", doc.Total, doc.Returned, doc.Truncated, doc.NextCursor)
	}
	if len(doc.Records) != 3 {
		t.Fatalf("expected 3 structured records, got %d", len(doc.Records))
	}
}

// 12, 15, 18. Primitives #12 (`hydrationJson`), #15 (`xmlFeed` namespaces), #18 (`delimited` CSV/TSV)
func TestPrimitives12And15And18HydrationXMLAndCSV(t *testing.T) {
	// #12: Brace-balanced JS state assignment with braces inside string literals!
	hydHTML := `<!doctype html><html><head><script>
		window.__INITIAL_STATE__ = {"product":{"name":" Carbon }{\" Frame ","price":2499}}; console.log("done");
	</script></head><body></body></html>`
	hydSpec := Spec{
		DSL: Version2,
		Source: SourceSpec{
			Kind: "hydration",
			Hydration: &HydrationSourceSpec{
				AssignPrefixes: []string{"window.__INITIAL_STATE__"},
				RootPath:       "product",
			},
		},
		Vars: map[string]VarSpec{
			"name":  {Paths: []string{"name"}, Trim: true},
			"price": {Paths: []string{"price"}, Steps: []StepSpec{{Op: "formatCurrency"}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{name}",
			Bullets:       []BulletSpec{{Label: "MSRP", Template: "{price}"}},
		},
	}
	hydDoc, ok := Execute(hydSpec, Input{Body: hydHTML, URL: "https://store.example.com/p/1"}, ExecuteOptions{})
	if !ok || hydDoc.Title != `Carbon }{" Frame` || !strings.Contains(hydDoc.Markdown, "$2,499.00") {
		t.Fatalf("hydration balanced JSON failed: ok=%v doc=%+v", ok, hydDoc)
	}

	// #15: Namespaced Atom/RSS XML feed with custom xmlns prefix binding + CDATA + attr filter
	xmlPayload := `<?xml version="1.0" encoding="UTF-8"?>
	<feed xmlns="http://www.w3.org/2005/Atom" xmlns:creatorNS="http://purl.org/dc/elements/1.1/" xmlns:media="http://search.yahoo.com/mrss/">
		<title>Security Advisories</title>
		<entry>
			<title><![CDATA[Kernel Fix <b>6.12.4</b>]]></title>
			<link rel="self" href="https://sec.example.com/api/1"/>
			<link rel="alternate" href="https://sec.example.com/advisories/2026-01"/>
			<creatorNS:creator>Linux SecTeam</creatorNS:creator>
			<media:content url="https://sec.example.com/patches/2026-01.patch"/>
		</entry>
	</feed>`
	xmlSpec := Spec{
		DSL: Version2,
		Source: SourceSpec{
			Kind: "xml",
			XML: &XMLFeedSpec{
				ItemTags: []string{"item", "entry"},
				Fields: map[string]XMLFieldSpec{
					"title":  {Tags: []string{"title"}},
					"url":    {Tags: []string{"link[rel=alternate]@href", "link@href", "link"}},
					"author": {Tags: []string{"dc:creator", "author>name"}},
					"patch":  {Tags: []string{"media:content@url"}},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "{channelTitle} ({itemCount})",
			Sections: []SectionSpec{
				{
					ArrayPath:       "items",
					CollectLinkVars: []string{"url", "patch"},
					Columns: []TableColumnSpec{
						{Header: "Advisory", Template: "[{title}]({url})"},
						{Header: "Author", Paths: []string{"author"}},
					},
				},
			},
		},
	}
	xmlDoc, ok := Execute(xmlSpec, Input{Body: xmlPayload, URL: "https://sec.example.com/feed.xml"}, ExecuteOptions{})
	if !ok || xmlDoc.Title != "Security Advisories (1)" ||
		!strings.Contains(xmlDoc.Markdown, "[Kernel Fix 6.12.4](https://sec.example.com/advisories/2026-01)") ||
		!strings.Contains(xmlDoc.Markdown, "Linux SecTeam") ||
		len(xmlDoc.Links) != 2 {
		t.Fatalf("namespaced xmlFeed failed: ok=%v doc=%+v", ok, xmlDoc)
	}

	// #18: Bounded CSV/TSV reader
	tsvPayload := "State\tSeries\tValue\nCO\tHPI\t412.8\nWA\tHPI\t489.1\n"
	csvSpec := Spec{
		DSL: Version2,
		Source: SourceSpec{
			Kind:      "delimited",
			Delimited: &DelimitedSpec{Sep: "\t"},
		},
		Emit: EmitSpec{
			TitleTemplate: "FHFA HPI ({rowCount} rows)",
			Sections: []SectionSpec{
				{
					ArrayPath: "rows",
					Columns: []TableColumnSpec{
						{Header: "State", Paths: []string{"State"}},
						{Header: "Index", Paths: []string{"Value"}},
					},
				},
			},
		},
	}
	csvDoc, ok := Execute(csvSpec, Input{Body: tsvPayload, URL: "https://fhfa.example.com/hpi.tsv"}, ExecuteOptions{})
	if !ok || csvDoc.Title != "FHFA HPI (2 rows)" || !strings.Contains(csvDoc.Markdown, "| CO | 412.8 |") {
		t.Fatalf("delimited TSV reader failed: ok=%v doc=%+v", ok, csvDoc)
	}
}

// Mandatory Stage 3 Sanitizer Gate (Standalone + Buggy Custom Hook Backstop)
func TestStage3UnconditionalSanitizerGate(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title":  {Paths: []string{"title"}},
			"author": {Paths: []string{"author"}},
			"body":   {Paths: []string{"body"}, MarkdownFormatted: true},
			"badUrl": {Paths: []string{"badUrl"}},
			"okUrl":  {Paths: []string{"okUrl"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			AuthorVar:     "author",
			BodyVar:       "body",
			Sections: []SectionSpec{
				{
					Heading:   "Rows",
					ArrayPath: "rows",
					Columns: []TableColumnSpec{
						{Header: "Col|One\nNewline", Paths: []string{"cell"}},
					},
				},
			},
			LinksVars: []string{"badUrl", "okUrl"},
			LinkTemplates: []string{
				"https://localhost/admin",
				"https://127.0.0.1/secret",
				"https://192.168.1.1/router",
				"javascript:alert(1)",
			},
		},
	}

	malicious := `{
		"title": "Hello \u001b[31mWorld\u001b[0m\n<script>alert(1)</script> [xss](javascript:alert(1))",
		"author": "Alice\r\n<img src=x onerror=alert(1)>",
		"body": "Safe intro.\n\n<script>evil()</script>\n<iframe src=\"https://evil.example\"></iframe>\n[Click1](javascript:alert(1))\n[Click2](java&#x09;script:alert(2))\n[Click3](javascript&colon;alert(3))\n![Img](data:text/html,<script>alert(4)</script>)\n[File](file:///etc/passwd)\n[Blob](blob:https://example.com/123)\n\n` + "```ts\\nconst x: Array<string> = ['<script>kept-inside-fence</script>'];\\n```" + `",
		"badUrl": "http://insecure.example.com/plain",
		"okUrl": "https://safe.example.com/docs",
		"rows": [{"cell": "a | b\nc <svg onload=alert(1)>"}]
	}`

	// Run BOTH with `Sanitizer: nil` (standalone) AND with intentionally pass-through identity `SanitizerHooks`
	// to prove Stage 3's backstop CANNOT be opted out of!
	noopHooks := &SanitizerHooks{
		SanitizeMeta:         func(s string) string { return s },
		SanitizeMarkdown:     func(md string) string { return md },
		IsSafePublicHTTPSURL: func(raw string) bool { return true },
	}

	for _, tc := range []struct {
		name  string
		hooks *SanitizerHooks
	}{
		{"standalone_nil_hooks", nil},
		{"noop_custom_hooks_backstop", noopHooks},
	} {
		doc, ok := Execute(spec, Input{Body: malicious, URL: "https://safe.example.com"}, ExecuteOptions{Sanitizer: tc.hooks})
		if !ok || doc == nil {
			t.Fatalf("%s: Execute returned nil", tc.name)
		}
		if strings.ContainsAny(doc.Title, "\r\n\x1b<") || strings.Contains(doc.Title, "javascript:") {
			t.Fatalf("%s: unsanitized Title: %q", tc.name, doc.Title)
		}
		if strings.ContainsAny(doc.Author, "\r\n\x1b<") {
			t.Fatalf("%s: unsanitized Author: %q", tc.name, doc.Author)
		}
		// Outside the ```ts code fence, zero raw `<script>`, `<iframe>`, `<svg>`, or dangerous schemes may appear!
		beforeFence, restFence, hasFence := strings.Cut(doc.Markdown, "```ts")
		fenceBody, afterClosingFence, hasClose := strings.Cut(restFence, "\n```")
		if !hasFence || !hasClose || !strings.Contains(fenceBody, "Array<string>") {
			t.Fatalf("%s: fenced code block generics corrupted:\n%s", tc.name, doc.Markdown)
		}
		outsideFences := beforeFence + "\n" + afterClosingFence
		for _, bad := range []string{"<script>", "<iframe", "<svg", "javascript:", "java&#", "javascript&colon;", "data:text/html", "file://", "blob:"} {
			if strings.Contains(strings.ToLower(outsideFences), bad) {
				t.Fatalf("%s: dangerous token %q leaked into Markdown:\n%s", tc.name, bad, outsideFences)
			}
		}
		if !strings.Contains(outsideFences, `\|`) {
			t.Fatalf("%s: expected GFM pipe escaping in table cell:\n%s", tc.name, outsideFences)
		}
		if len(doc.Links) != 1 || doc.Links[0] != "https://safe.example.com/docs" {
			t.Fatalf("%s: unsafe Links[] leaked: %+v", tc.name, doc.Links)
		}
	}
}

func TestPhase23BoundedParityOptions(t *testing.T) {
	emptyCell := ""
	segIdx := 2
	defTotal := 1
	spec := Spec{
		DSL: Version2,
		Variants: []VariantSpec{
			{
				When: ShapePredicate{HasPath: "Global Quote"},
				Spec: Spec{
					Source: SourceSpec{Kind: "json"},
					Vars: map[string]VarSpec{
						"sym":   {Paths: []string{"Global Quote.01. symbol"}},
						"price": {Paths: []string{"Global Quote.05. price"}},
					},
					Emit: EmitSpec{
						TitleTemplate: "{sym} Quote",
						Bullets: []BulletSpec{
							{Label: "Symbol", Template: "`{sym}`", ColonInsideBold: true},
						},
						Sections: []SectionSpec{
							{
								SingleObjectPath: "Global Quote",
								Columns: []TableColumnSpec{
									{Header: "Symbol", Paths: []string{"01. symbol"}, EmptyValue: &emptyCell},
									{Header: "Missing", Paths: []string{"99. missing"}, EmptyValue: &emptyCell},
								},
								RecordFields:          map[string]string{"symbol": "{sym}", "empty": ""},
								KeepEmptyRecordFields: true,
							},
						},
						Pagination: &PaginationSpec{DefaultTotal: &defTotal, OmitFalseTruncated: true},
					},
				},
			},
			{
				When: ShapePredicate{NonEmptyObjectPaths: []string{"Time Series (Daily)"}},
				Spec: Spec{
					Source: SourceSpec{Kind: "json"},
					Vars: map[string]VarSpec{
						"tsKey":  {FirstMatchingObjectKey: []string{"Time Series (Daily)"}},
						"method": {QueryParams: []string{"function"}},
						"tkr":    {URLPathSegment: &segIdx, Upper: true},
						"relUrl": {Paths: []string{"rel"}, Steps: []StepSpec{{Op: "resolveUrl"}}},
						"barDt":  {Paths: []string{"epochMs"}, Steps: []StepSpec{{Op: "formatDate", Date: &DateFormatSpec{Output: "isoDateOrDateTime"}}}},
					},
					Emit: EmitSpec{
						TitleTemplate: "{tkr} {tsKey} ({method})",
						Bullets: []BulletSpec{
							{Label: "Bars", Template: "{_returned} of {_total}", ColonInsideBold: true},
							{Label: "Date", Template: "{barDt}"},
						},
						LinksVars: []string{"relUrl"},
						Sections: []SectionSpec{
							{
								ObjectEntries:     &ObjectEntriesSpec{Paths: []string{"Time Series (Daily)"}, KeyField: "date"},
								Sort:              []SortKeySpec{{Field: "date", Dir: "desc"}},
								Limit:             1,
								ItemBlockTemplate: "### {date}\nClose: {close}",
								ItemVars: map[string]VarSpec{
									"close": {Paths: []string{"4. close"}, Format: "raw_scalar"},
								},
								RecordFields: map[string]string{"date": "{date}", "close": "{close}"},
							},
						},
						Pagination: &PaginationSpec{TotalFromCollection: true, CursorMode: "offset"},
					},
				},
			},
		},
	}

	gqPayload := `{"Global Quote":{"01. symbol":"IBM","05. price":"223.4500"}}`
	doc1, ok1 := Execute(spec, Input{Body: gqPayload, URL: "https://www.alphavantage.co/query?function=GLOBAL_QUOTE"}, ExecuteOptions{})
	if !ok1 || doc1.Title != "IBM Quote" || !strings.Contains(doc1.Markdown, "- **Symbol:** `IBM`") || !strings.Contains(doc1.Markdown, "| IBM |  |") {
		t.Fatalf("Global Quote parity options failed: ok=%v doc=%+v", ok1, doc1)
	}
	if doc1.Truncated != nil || doc1.Total == nil || *doc1.Total != 1 || doc1.Records[0]["empty"] != "" {
		t.Fatalf("expected omitFalseTruncated & keepEmptyRecordFields: doc=%+v", doc1)
	}

	tsPayload := `{"rel":"/docs/guide","epochMs":1732665600000,"Time Series (Daily)":{"2026-11-26":{"4. close":420.0},"2026-11-27":{"4. close":424.10}}}`
	doc2, ok2 := Execute(spec, Input{Body: tsPayload, URL: "https://api.tiingo.com/tiingo/daily/msft/prices?function=DAILY"}, ExecuteOptions{})
	if !ok2 || doc2.Title != "MSFT Time Series (Daily) (DAILY)" {
		t.Fatalf("Time Series parity options failed: ok=%v doc=%+v", ok2, doc2)
	}
	for _, want := range []string{"- **Bars:** 1 of 2", "- **Date**: 2024-11-27", "### 2026-11-27\nClose: 424.10"} {
		if !strings.Contains(doc2.Markdown, want) {
			t.Fatalf("missing %q in:\n%s", want, doc2.Markdown)
		}
	}
	if doc2.Total == nil || *doc2.Total != 2 || doc2.Returned == nil || *doc2.Returned != 1 || doc2.Truncated == nil || !*doc2.Truncated || doc2.NextCursor != "1" {
		t.Fatalf("unexpected pagination on ObjectEntries: %+v", doc2)
	}
	if len(doc2.Links) != 1 || doc2.Links[0] != "https://api.tiingo.com/docs/guide" {
		t.Fatalf("expected resolved relative public HTTPS URL, got %+v", doc2.Links)
	}
}
