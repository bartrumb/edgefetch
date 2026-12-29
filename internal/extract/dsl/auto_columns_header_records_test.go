package dsl

import (
	"strings"
	"testing"
)

func TestAutoColumnsHeaderRecordsAndRowHref(t *testing.T) {
	fFalse := false

	t.Run("headers_with_col0Key", func(t *testing.T) {
		htmlBody := `<!doctype html><html><body>
			<table id="h15table">
				<tr><th>Instruments</th><th>2026-11-20</th><th></th></tr>
				<tr><td>Federal funds (effective)</td><td>4.58</td><td>4.57</td></tr>
				<tr><td></td><td></td><td></td></tr>
			</table>
		</body></html>`

		spec := Spec{
			DSL: 2,
			Source: SourceSpec{
				Kind: "html",
				HTML: &HTMLSourceSpec{
					Tables: map[string]HTMLTableSpec{
						"rates": {CSS: "#h15table", HasHeader: &fFalse, MinCols: 2, MaxRows: 30, MaxCols: 8},
					},
				},
			},
			Emit: EmitSpec{
				TitleTemplate: "H.15",
				Sections: []SectionSpec{
					{
						Heading:   "Rates",
						ArrayPath: "rates",
						Limit:     25,
						AutoColumns: &AutoColumnsSpec{
							From:           AutoColumnsFromHeaderRow,
							MaxCols:        8,
							HeaderMaxChars: 60,
							CellMaxChars:   120,
							HeaderFallback: "Col {n}",
							SkipEmptyRows:  true,
							Records: &AutoColumnsRecordsSpec{
								Keys:    "headers",
								Col0Key: "instrument",
							},
						},
					},
				},
			},
		}

		doc, ok := Execute(spec, Input{Body: htmlBody, URL: "https://www.federalreserve.gov/releases/h15/"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("Execute failed")
		}
		if len(doc.Records) != 1 {
			t.Fatalf("records count = %d, want 1: %#v", len(doc.Records), doc.Records)
		}
		rec := doc.Records[0]
		if rec["instrument"] != "Federal funds (effective)" || rec["2026-11-20"] != "4.58" || rec["Col 3"] != "4.57" {
			t.Fatalf("unexpected record: %#v", rec)
		}
	})

	t.Run("headersSnake_with_rowHrefField_and_minCols", func(t *testing.T) {
		htmlBody := `<!doctype html><html><body>
			<table class="single-col"><tr><th>OnlyOne</th></tr><tr><td>1</td></tr></table>
			<table class="docket">
				<thead><tr><th>Case Number</th><th>Establishment</th><th></th></tr></thead>
				<tbody>
					<tr>
						<td><a href="#skip"></a><a href="/case/13-CA-394913">13-CA-394913</a></td>
						<td>Midwest Metalworks Inc.</td>
						<td>Open</td>
					</tr>
				</tbody>
			</table>
		</body></html>`

		spec := Spec{
			DSL: 2,
			Source: SourceSpec{
				Kind: "html",
				HTML: &HTMLSourceSpec{
					Tables: map[string]HTMLTableSpec{
						"single": {CSS: "table.single-col", HasHeader: &fFalse, MinCols: 2},
						"docket": {CSS: "table.docket", HasHeader: &fFalse, MinCols: 2, RowHrefField: "_href"},
					},
				},
			},
			Vars: map[string]VarSpec{
				"singleCount": {LenOf: "single"},
			},
			Emit: EmitSpec{
				TitleTemplate: "Cases ({singleCount})",
				Sections: []SectionSpec{
					{
						Heading:   "Docket",
						ArrayPath: "docket",
						ItemVars: map[string]VarSpec{
							"_rowUrl": {
								Paths: []string{"_href"},
								Steps: []StepSpec{{Op: "resolveUrl"}},
							},
						},
						CollectLinkVars: []string{"_rowUrl"},
						RecordFields: map[string]string{
							"source": "nlrb-cases",
							"url":    "{_rowUrl}",
						},
						AutoColumns: &AutoColumnsSpec{
							From:           AutoColumnsFromHeaderRow,
							MaxCols:        12,
							HeaderFallback: "Column",
							SkipEmptyRows:  true,
							Records: &AutoColumnsRecordsSpec{
								Keys: "headersSnake",
							},
						},
					},
				},
			},
		}

		doc, ok := Execute(spec, Input{Body: htmlBody, URL: "https://www.nlrb.gov/cases-decisions"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("Execute failed")
		}
		if doc.Title != "Cases (0)" {
			t.Fatalf("expected 1-column table rejected by minCols=2, got title=%q", doc.Title)
		}
		if len(doc.Records) != 1 {
			t.Fatalf("records count = %d, want 1: %#v", len(doc.Records), doc.Records)
		}
		rec := doc.Records[0]
		if rec["source"] != "nlrb-cases" ||
			rec["case_number"] != "13-CA-394913" ||
			rec["establishment"] != "Midwest Metalworks Inc." ||
			rec["column"] != "Open" ||
			rec["url"] != "https://www.nlrb.gov/case/13-CA-394913" {
			t.Fatalf("unexpected record: %#v", rec)
		}
		if len(doc.Links) != 1 || doc.Links[0] != "https://www.nlrb.gov/case/13-CA-394913" {
			t.Fatalf("unexpected links: %#v", doc.Links)
		}
	})

	t.Run("validate_html_table_ext", func(t *testing.T) {
		if msg := ValidateHTMLTableExt(HTMLTableSpec{MinCols: -1}); msg != HTMLTableErrMinColsRange {
			t.Fatalf("MinCols -1 msg = %q", msg)
		}
		if msg := ValidateHTMLTableExt(HTMLTableSpec{MinCols: 33}); msg != HTMLTableErrMinColsRange {
			t.Fatalf("MinCols 33 msg = %q", msg)
		}
		if msg := ValidateHTMLTableExt(HTMLTableSpec{Mode: "kv", MinCols: 2}); msg != HTMLTableErrMinColsKV {
			t.Fatalf("MinCols kv msg = %q", msg)
		}
		if msg := ValidateHTMLTableExt(HTMLTableSpec{Mode: "kv", RowHrefField: "_href"}); msg != HTMLTableErrRowHrefKV {
			t.Fatalf("RowHrefField kv msg = %q", msg)
		}
		if msg := ValidateHTMLTableExt(HTMLTableSpec{RowHrefField: "bad-ident"}); msg != HTMLTableErrRowHrefIdent {
			t.Fatalf("RowHrefField bad-ident msg = %q", msg)
		}
		if msg := ValidateHTMLTableExt(HTMLTableSpec{RowHrefField: "__proto__"}); msg != HTMLTableErrRowHrefIdent {
			t.Fatalf("RowHrefField __proto__ msg = %q", msg)
		}
		if msg := ValidateHTMLTableExt(HTMLTableSpec{MinCols: 2, RowHrefField: "_href"}); msg != "" {
			t.Fatalf("valid HTMLTableSpec rejected: %q", msg)
		}
	})
}

func FuzzAutoColumnsHeaderRecordsAndRowHref(f *testing.F) {
	f.Add(`<table><tr><th>Instrument</th><th>Rate</th></tr><tr><td><a href="/h15/item">SOFR</a></td><td>4.55</td></tr></table>`)
	f.Add(`<table><tr><th>__proto__</th><th>constructor</th><th>#</th></tr><tr><td><a href="javascript:alert(1)">x</a></td><td><a href="https://example.com/a">ok</a></td><td>3</td></tr></table>`)
	f.Add(`<table><tr><td>only-one</td></tr></table>`)

	fFalse := false
	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				Tables: map[string]HTMLTableSpec{
					"t": {CSS: "table", HasHeader: &fFalse, MinCols: 2, MaxRows: 30, MaxCols: 8, RowHrefField: "_href"},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Fuzz",
			Sections: []SectionSpec{
				{
					Heading:   "H",
					ArrayPath: "t",
					ItemVars: map[string]VarSpec{
						"_u": {Paths: []string{"_href"}, Steps: []StepSpec{{Op: "resolveUrl"}}},
					},
					CollectLinkVars: []string{"_u"},
					RecordFields:    map[string]string{"url": "{_u}"},
					AutoColumns: &AutoColumnsSpec{
						From:           AutoColumnsFromHeaderRow,
						MaxCols:        8,
						HeaderFallback: "Col {n}",
						SkipEmptyRows:  true,
						Records: &AutoColumnsRecordsSpec{
							Keys:    "headersSnake",
							Col0Key: "first_col",
						},
					},
				},
			},
		},
	}

	f.Fuzz(func(t *testing.T, rawHTML string) {
		if len(rawHTML) > 65536 {
			return
		}
		doc, ok := Execute(spec, Input{Body: rawHTML, URL: "https://example.com/base/page"}, ExecuteOptions{})
		if ok && doc != nil {
			for _, rec := range doc.Records {
				for _, forbidden := range []string{"__proto__", "constructor", "prototype"} {
					if _, bad := rec[forbidden]; bad {
						t.Fatalf("forbidden prototype key %q emitted in record", forbidden)
					}
				}
			}
		}
	})
}

func TestAutoColumnsRowRecordsTruncateWithEllipsis(t *testing.T) {
	spec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "Row Records",
			Sections: []SectionSpec{
				{
					Heading:   "Items",
					ArrayPath: "rows",
					AutoColumns: &AutoColumnsSpec{
						From: AutoColumnsFromFirstRowKeys,
						Records: &AutoColumnsRecordsSpec{
							Keys:     "row",
							MaxChars: 24,
						},
					},
				},
			},
		},
	}
	payload := `{"rows":[{"name":"Alpha","summary":"Giant sequoias grow very tall in the Sierra Nevada mountains"}]}`
	doc, ok := Execute(spec, Input{Body: payload, URL: "https://example.com/rows"}, ExecuteOptions{})
	if !ok || doc == nil || len(doc.Records) != 1 {
		t.Fatalf("Execute failed: ok=%v doc=%+v", ok, doc)
	}
	got, _ := doc.Records[0]["summary"].(string)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected truncated row record field to end with ellipsis, got %q", got)
	}
}
