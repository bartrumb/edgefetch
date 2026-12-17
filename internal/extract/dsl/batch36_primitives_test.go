package dsl

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func mustUnmarshalBatch36Spec(t *testing.T, raw string) Spec {
	t.Helper()
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("json.Unmarshal(spec): %v", err)
	}
	return s
}

func TestBatch36ParseJSONFields(t *testing.T) {
	spec := mustUnmarshalBatch36Spec(t, `{
		"source": {
			"kind": "json",
			"json": {
				"parseJsonFields": [
					{ "path": "hits.hits[0]._source.content", "intoField": "_content" },
					{ "path": "missing.path", "intoField": "_missing" }
				]
			}
		},
		"vars": {
			"name": { "paths": ["_content.basicInformation.individualId"] },
			"firm": { "paths": ["_content.firmName"] }
		},
		"emit": {
			"titleTemplate": "{firm} ({name})"
		}
	}`)
	body := `{"hits":{"hits":[{"_source":{"content":"{\"basicInformation\":{\"individualId\":12345},\"firmName\":\"Acme Securities\"}"}}]}}`
	doc, ok := Execute(spec, Input{URL: "https://api.brokercheck.finra.org/search/individual/12345", Body: body}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed on parseJsonFields")
	}
	if doc.Title != "Acme Securities (12345)" {
		t.Fatalf("unexpected title %q", doc.Title)
	}

	// Non-JSON string in target field is ignored cleanly without rejecting valid outer payload.
	badInner := `{"hits":{"hits":[{"_source":{"content":"not-json"}}]}}`
	if doc2, ok2 := Execute(spec, Input{URL: "https://api.brokercheck.finra.org/search/individual/1", Body: badInner}, ExecuteOptions{}); !ok2 || doc2 == nil || doc2.Title != "()" {
		t.Fatalf("expected graceful ignore on invalid inner JSON, got ok=%v doc=%+v", ok2, doc2)
	}
}

func TestBatch36DelimitedRawTSVOptions(t *testing.T) {
	spec := mustUnmarshalBatch36Spec(t, `{
		"source": {
			"kind": "delimited",
			"delimited": {
				"sep": "\t",
				"header": true,
				"disableQuotes": true,
				"skipShortRows": true,
				"nullValues": ["\\N"]
			}
		},
		"emit": {
			"titleTemplate": "IMDb Dataset",
			"sections": [{
				"arrayPath": "rows",
				"columns": [
					{ "header": "ID", "paths": ["tconst"] },
					{ "header": "Title", "paths": ["primaryTitle"] },
					{ "header": "End", "paths": ["endYear"] }
				],
				"recordFields": {
					"tconst": "{_item_id}",
					"primaryTitle": "{_item_title}",
					"endYear": "{_item_end}"
				},
				"itemVars": {
					"_item_id": { "paths": ["tconst"] },
					"_item_title": { "paths": ["primaryTitle"] },
					"_item_end": { "paths": ["endYear"] }
				}
			}]
		}
	}`)
	// Row 1 contains an unclosed double quote (`12" Vinyl`) that RFC 4180 CSV would swallow into EOF;
	// Row 2 is a short row (2 cols < 3 headers) and must be skipped;
	// Row 3 has `\N` in all cells and must still count as a non-blank row whose cells blank out.
	tsv := "tconst\tprimaryTitle\tendYear\n" +
		"tt0001\tThe 12\" Vinyl Story\t\\N\n" +
		"tt_short\tonly_two_cols\n" +
		"tt0002\t\"Quoted\" Encore\t1999\n"
	doc, ok := Execute(spec, Input{URL: "https://datasets.imdbws.com/title.basics.tsv", Body: tsv}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed on raw TSV")
	}
	if len(doc.Records) != 2 {
		t.Fatalf("expected 2 records (short row skipped), got %d: %+v", len(doc.Records), doc.Records)
	}
	if doc.Records[0]["primaryTitle"] != `The 12" Vinyl Story` {
		t.Fatalf("expected literal unescaped quote preserved, got %#v", doc.Records[0]["primaryTitle"])
	}
	if _, hasEnd := doc.Records[0]["endYear"]; hasEnd {
		t.Fatalf("expected \\N sentinel blanked and omitted from record 0, got %#v", doc.Records[0])
	}
	if doc.Records[1]["endYear"] != "1999" {
		t.Fatalf("expected record 1 endYear=1999, got %#v", doc.Records[1])
	}
}

func TestBatch36TupleRowsModesAndProperty(t *testing.T) {
	// 1. Census-style headerFromFirstRow + keepEmptyValues on ragged matrix.
	censusSpec := mustUnmarshalBatch36Spec(t, `{
		"source": {
			"kind": "json",
			"json": { "wrapRootArrayAs": "items" }
		},
		"collections": {
			"rows": {
				"arrayPath": "items",
				"tupleRows": { "headerFromFirstRow": true, "maxCols": 12, "emptyHeaderFallback": "col_{i}" }
			}
		},
		"emit": {
			"titleTemplate": "Census",
			"sections": [{
				"arrayPath": "rows",
				"autoColumns": {
					"from": "firstRowKeys",
					"order": "document",
					"emptyValue": "",
					"records": { "keys": "row", "maxFields": 12, "keepEmptyValues": true }
				}
			}]
		}
	}`)
	censusBody := `[["NAME","P1_001N","","state"],["California","39538223","","06"],["RaggedOnlyTwo","100"]]`
	doc, ok := Execute(censusSpec, Input{URL: "https://api.census.gov/data/2020/dec/pl", Body: censusBody}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("census tupleRows failed")
	}
	if !strings.Contains(doc.Markdown, "| NAME | P1_001N | col_2 | state |") {
		t.Fatalf("expected header order with col_2 fallback, got:\n%s", doc.Markdown)
	}
	if len(doc.Records) != 2 {
		t.Fatalf("expected 2 records, got %d", len(doc.Records))
	}
	if v, exists := doc.Records[0]["col_2"]; !exists || v != "" {
		t.Fatalf("expected present empty cell kept as \"\", got exists=%v val=%#v", exists, v)
	}
	if _, exists := doc.Records[1]["state"]; exists {
		t.Fatalf("expected absent ragged trailing cell omitted from record[1], got %#v", doc.Records[1])
	}

	// 2. Laserfiche-style tupleField + columnsPath.
	lfSpec := mustUnmarshalBatch36Spec(t, `{
		"source": { "kind": "json" },
		"collections": {
			"entries": {
				"arrayPath": "data.results",
				"tupleRows": {
					"tupleField": "data",
					"columnsPath": "data.colTypes[*].name",
					"intoField": "_meta"
				}
			}
		},
		"emit": {
			"titleTemplate": "Folder",
			"sections": [{
				"arrayPath": "entries",
				"columns": [
					{ "header": "Name", "paths": ["name"] },
					{ "header": "DocDate", "paths": ["_meta.Document Date"] }
				]
			}]
		}
	}`)
	lfBody := `{"data":{"colTypes":[{"name":"Author"},{"name":"Document Date"}],"results":[{"name":"Minutes.pdf","data":["Clerk","2025-04-01"]}]}}`
	lfDoc, ok := Execute(lfSpec, Input{URL: "https://docs.example.gov/WebLink/FolderListingService.aspx", Body: lfBody}, ExecuteOptions{})
	if !ok || lfDoc == nil || !strings.Contains(lfDoc.Markdown, "| Minutes.pdf | 2025-04-01 |") {
		t.Fatalf("laserfiche tupleField failed: ok=%v md=%v", ok, lfDoc)
	}

	// 3. Property test: arbitrary non-duplicate column orders preserved 1-for-1 in headerFromFirstRow.
	rng := rand.New(rand.NewSource(3601))
	pool := []string{"zeta", "alpha", "omega", "beta", "delta", "sigma"}
	for trial := 0; trial < 80; trial++ {
		cols := append([]string(nil), pool...)
		rng.Shuffle(len(cols), func(i, j int) { cols[i], cols[j] = cols[j], cols[i] })
		k := 2 + rng.Intn(len(cols)-1)
		cols = cols[:k]
		vals := make([]string, k)
		for i := range vals {
			vals[i] = "v" + strconv.Itoa(i)
		}
		b, _ := json.Marshal([][]string{cols, vals})
		pDoc, pOK := Execute(censusSpec, Input{URL: "https://api.census.gov/data", Body: string(b)}, ExecuteOptions{})
		if !pOK || pDoc == nil {
			t.Fatalf("property trial %d failed", trial)
		}
		want := "| " + strings.Join(cols, " | ") + " |"
		if !strings.Contains(pDoc.Markdown, want) {
			t.Fatalf("trial %d: want %q, got:\n%s", trial, want, pDoc.Markdown)
		}
	}
}

func TestBatch36AutoColumnsLabelFieldAndRecordTypesExtensions(t *testing.T) {
	// Wildcard labelsPath `schema.*.fields` + `labelField: description` when `schema` also has a non-map sibling key.
	dkanSpec := mustUnmarshalBatch36Spec(t, `{
		"source": { "kind": "json" },
		"emit": {
			"titleTemplate": "DKAN",
			"sections": [{
				"arrayPath": "results",
				"autoColumns": {
					"from": "firstRowKeys",
					"labelsPath": "schema.*.fields",
					"labelField": "description"
				}
			}],
			"recordTypes": {
				"distributions": {
					"type": "objects",
					"path": "distribution",
					"unwrapField": "data",
					"fields": {
						"title": {
							"paths": ["title", "name"],
							"steps": [{ "op": "plainField", "maxChars": 20 }]
						},
						"downloadURL": { "paths": ["downloadURL", "downloadUrl"] },
						"accessURL": { "paths": ["accessURL", "accessUrl"], "unlessField": "downloadURL" }
					}
				}
			}
		}
	}`)
	body := `{
		"schema": {
			"version": 1,
			"abc-123": {
				"fields": {
					"city": { "type": "text", "description": "City Name" },
					"pop": { "type": "int", "description": "" }
				}
			}
		},
		"results": [{ "city": "Austin", "pop": 979882 }],
		"distribution": [
			{ "identifier": "1", "data": { "name": "<b>CSV Export</b>", "downloadUrl": "https://example.gov/a.csv", "accessURL": "https://example.gov/page" } },
			{ "accessUrl": "https://example.gov/only-access" }
		]
	}`
	doc, ok := Execute(dkanSpec, Input{URL: "https://data.example.gov/api/1/datastore/query/1", Body: body}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("dkan spec failed")
	}
	if !strings.Contains(doc.Markdown, "| City Name | pop |") {
		t.Fatalf("expected City Name label + pop key fallback, got:\n%s", doc.Markdown)
	}
	// Since the section has no recordFields/autoColumns.records, doc-level emit.recordTypes emits 1 record!
	if len(doc.Records) != 1 {
		t.Fatalf("expected 1 doc-level record, got %d", len(doc.Records))
	}
	distsAny, ok := doc.Records[0]["distributions"].([]any)
	if !ok || len(distsAny) != 2 {
		t.Fatalf("expected 2 distribution objects, got %#v", doc.Records[0]["distributions"])
	}
	dist0, _ := distsAny[0].(map[string]any)
	dist1, _ := distsAny[1].(map[string]any)
	if dist0["title"] != "CSV Export" || dist0["downloadURL"] != "https://example.gov/a.csv" {
		t.Fatalf("unexpected unwrapped dist[0]: %#v", dist0)
	}
	if _, hasAccess := dist0["accessURL"]; hasAccess {
		t.Fatalf("expected accessURL suppressed by unlessField=downloadURL on dist[0], got %#v", dist0)
	}
	if dist1["accessURL"] != "https://example.gov/only-access" {
		t.Fatalf("expected accessURL retained when downloadURL absent on dist[1], got %#v", dist1)
	}
}

func FuzzBatch36TupleRowsAndParseJSON(f *testing.F) {
	f.Add(`{"inner":"{\"rows\":[[\"A\",\"B\"],[\"1\",\"2\"]]}","items":[["H1","H2"],["x","y"]]}`)
	f.Add(`{"inner":"[1,2,3]","items":[["",""],["a"]]}`)
	f.Add(`{"inner":"invalid","items":[]}`)

	var spec Spec
	if err := json.Unmarshal([]byte(`{
		"source": {
			"kind": "json",
			"json": {
				"parseJsonFields": [{ "path": "inner", "intoField": "_inner" }]
			}
		},
		"collections": {
			"rows": {
				"arrayPaths": ["_inner.rows", "items"],
				"tupleRows": { "headerFromFirstRow": true, "maxCols": 8, "emptyHeaderFallback": "col_{i}" }
			}
		},
		"emit": {
			"titleTemplate": "Fuzz",
			"sections": [{
				"arrayPath": "rows",
				"autoColumns": {
					"from": "firstRowKeys",
					"order": "document",
					"records": { "keys": "row", "maxFields": 8, "keepEmptyValues": true }
				}
			}]
		}
	}`), &spec); err != nil {
		f.Fatalf("unmarshal spec: %v", err)
	}

	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		doc, ok := Execute(spec, Input{URL: "https://example.com/data.json", Body: body}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if !utf8.ValidString(doc.Markdown) {
			t.Fatalf("invalid UTF-8 markdown")
		}
		for _, rec := range doc.Records {
			for k, v := range rec {
				if !utf8.ValidString(k) {
					t.Fatalf("invalid UTF-8 record key")
				}
				if s, isStr := v.(string); isStr && !utf8.ValidString(s) {
					t.Fatalf("invalid UTF-8 record value")
				}
			}
		}
	})
}

func FuzzBatch36DelimitedRawTSV(f *testing.F) {
	f.Add("a\tb\tc\n1\t\"2\t\\N\n")
	f.Add("h1\th2\nshort\nx\ty\tz\n")
	f.Add("\xef\xbb\xbfcol1\tcol2\n\\N\tval\n")

	var spec Spec
	if err := json.Unmarshal([]byte(`{
		"source": {
			"kind": "delimited",
			"delimited": {
				"sep": "\t",
				"header": true,
				"disableQuotes": true,
				"skipShortRows": true,
				"nullValues": ["\\N", "NULL"]
			}
		},
		"emit": {
			"titleTemplate": "TSV",
			"sections": [{
				"arrayPath": "rows",
				"autoColumns": { "from": "firstRowKeys", "order": "document", "maxCols": 8 }
			}]
		}
	}`), &spec); err != nil {
		f.Fatalf("unmarshal spec: %v", err)
	}

	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		doc, ok := Execute(spec, Input{URL: "https://example.com/data.tsv", Body: body}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if !utf8.ValidString(doc.Markdown) {
			t.Fatalf("invalid UTF-8 markdown")
		}
	})
}
