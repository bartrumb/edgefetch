package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBatch37UnnestIncludeParentAndKeepLast(t *testing.T) {
	rawSpec := `{
		"source": { "kind": "json" },
		"collections": {
			"dfs": {
				"arrayPath": "children",
				"unnest": [
					{ "childPath": "children", "includeParent": true },
					{ "childPath": "children", "includeParent": true }
				]
			},
			"tail": {
				"arrayPath": "dfs",
				"limit": 3,
				"keepLast": true
			}
		},
		"emit": {
			"titleTemplate": "Tree",
			"sections": [
				{
					"heading": "DFS",
					"arrayPath": "dfs",
					"columns": [{ "header": "ID", "paths": ["id"] }]
				},
				{
					"heading": "Tail",
					"arrayPath": "tail",
					"columns": [{ "header": "ID", "paths": ["id"] }],
					"recordFields": { "id": "{id}" },
					"itemVars": { "id": { "paths": ["id"] } }
				}
			]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(rawSpec), &spec); err != nil {
		t.Fatalf("Unmarshal spec: %v", err)
	}
	body := `{"children":[{"id":"1","children":[{"id":"1.1","children":[{"id":"1.1.1"}]},{"id":"1.2"}]},{"id":"2"}]}`
	doc, ok := Execute(spec, Input{Body: body}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	wantOrder := "| 1 |\n| 1.1 |\n| 1.1.1 |\n| 1.2 |\n| 2 |"
	if !strings.Contains(doc.Markdown, wantOrder) {
		t.Fatalf("DFS order mismatch:\n%s", doc.Markdown)
	}
	if len(doc.Records) != 3 || doc.Records[0]["id"] != "1.1.1" || doc.Records[1]["id"] != "1.2" || doc.Records[2]["id"] != "2" {
		t.Fatalf("keepLast records mismatch: %+v", doc.Records)
	}
}

func TestBatch37RecordTypesMapAndTreeText(t *testing.T) {
	rawSpec := `{
		"source": { "kind": "json" },
		"vars": {
			"desc": {
				"paths": ["adf"],
				"steps": [
					{ "op": "treeText" },
					{ "op": "plainField", "maxChars": 200 }
				]
			}
		},
		"emit": {
			"titleTemplate": "{desc}",
			"recordTypes": {
				"objMap": {
					"type": "map",
					"path": "values",
					"maxItems": 4,
					"valuePaths": ["", "label", "name"],
					"excludeKeys": ["secret"],
					"steps": [{ "op": "plainField", "maxChars": 40 }]
				},
				"entryMap": {
					"type": "map",
					"paths": ["ext.data", "ext.simple"],
					"mergePaths": true,
					"keyField": "@name",
					"valuePaths": ["value", "#text"],
					"excludeKeys": ["gx_media_links"]
				}
			}
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(rawSpec), &spec); err != nil {
		t.Fatalf("Unmarshal spec: %v", err)
	}
	body := `{
		"adf": {"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Hello"},{"type":"text","text":"Jira ADF"}]}]},
		"values": {"tier":{"label":"Enterprise"},"region":"US-East","secret":"drop-me","evil":"javascript:alert(1)"},
		"ext": {
			"data": [{"@name":"Type","value":"80"},{"@name":"gx_media_links","value":"https://example.com/a.jpg"}],
			"simple": [{"@name":"Code","#text":"H-1"}]
		}
	}`
	doc, ok := Execute(spec, Input{Body: body}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	if doc.Title != "Hello Jira ADF" {
		t.Fatalf("treeText title = %q, want %q", doc.Title, "Hello Jira ADF")
	}
	if len(doc.Records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(doc.Records))
	}
	om, _ := doc.Records[0]["objMap"].(map[string]any)
	if om["tier"] != "Enterprise" || om["region"] != "US-East" || om["secret"] != nil || om["evil"] != nil {
		t.Fatalf("objMap mismatch: %+v", om)
	}
	em, _ := doc.Records[0]["entryMap"].(map[string]any)
	if em["Type"] != "80" || em["Code"] != "H-1" || em["gx_media_links"] != nil {
		t.Fatalf("entryMap mismatch: %+v", em)
	}
}

func TestBatch37XMLTreeAncestorFieldsAndDelimitedPreamble(t *testing.T) {
	xmlSpecRaw := `{
		"source": {
			"kind": "xml",
			"xml": {
				"mode": "tree",
				"tree": {
					"foldCase": true,
					"select": {
						"placemarks": {
							"tags": ["placemark"],
							"ancestorFields": {
								"folder": { "tag": "folder", "field": "name" }
							}
						}
					}
				}
			}
		},
		"emit": {
			"titleTemplate": "Map",
			"sections": [
				{
					"arrayPath": "placemarks",
					"itemVars": {
						"name": { "paths": ["name"] },
						"folder": { "paths": ["folder"] }
					},
					"columns": [
						{ "header": "Name", "template": "{name}" },
						{ "header": "Folder", "template": "{folder}" }
					],
					"recordFields": { "name": "{name}", "folder": "{folder}" }
				}
			]
		}
	}`
	var xmlSpec Spec
	if err := json.Unmarshal([]byte(xmlSpecRaw), &xmlSpec); err != nil {
		t.Fatalf("Unmarshal xmlSpec: %v", err)
	}
	kml := `<kml><Document><Placemark><name>Root Pin</name></Placemark><Folder><name>North</name><Placemark><name>North Pin</name></Placemark><Folder><name>Sub A</name><Placemark><name>Sub Pin</name></Placemark></Folder></Folder></Document></kml>`
	xDoc, okX := Execute(xmlSpec, Input{Body: kml}, ExecuteOptions{})
	if !okX || xDoc == nil || len(xDoc.Records) != 3 {
		t.Fatalf("XML ancestorFields failed: ok=%v doc=%+v", okX, xDoc)
	}
	if xDoc.Records[0]["folder"] != nil || xDoc.Records[1]["folder"] != "North" || xDoc.Records[2]["folder"] != "Sub A" {
		t.Fatalf("ancestorFields records mismatch: %+v", xDoc.Records)
	}

	csvSpecRaw := `{
		"source": {
			"kind": "delimited",
			"delimited": {
				"headerFirstCell": ["time period", "date"],
				"preambleField": "preamble",
				"headerFallbackKeys": ["unique identifier"]
			}
		},
		"vars": {
			"unit": { "paths": ["preamble.unit.0"] }
		},
		"emit": {
			"titleTemplate": "Rate ({unit})",
			"sections": [
				{
					"arrayPath": "rows",
					"autoColumns": {
						"from": "firstRowKeys",
						"order": "document",
						"records": { "keys": "columns" }
					}
				}
			]
		}
	}`
	var csvSpec Spec
	if err := json.Unmarshal([]byte(csvSpecRaw), &csvSpec); err != nil {
		t.Fatalf("Unmarshal csvSpec: %v", err)
	}
	csvBody := "Unit:,Percent\nUnique Identifier:,DGS10\nTime Period,\n2026-10-01,4.25\n"
	cDoc, okC := Execute(csvSpec, Input{Body: csvBody}, ExecuteOptions{})
	if !okC || cDoc == nil || cDoc.Title != "Rate (Percent)" || len(cDoc.Records) != 1 || cDoc.Records[0]["DGS10"] != "4.25" {
		t.Fatalf("delimited preamble failed: ok=%v doc=%+v", okC, cDoc)
	}
}

func FuzzBatch37Primitives(f *testing.F) {
	f.Add(`{"adf":{"content":[{"text":"hi"}]},"values":{"k":"v"},"children":[{"id":"a","children":[{"id":"b"}]}]}`)
	f.Add(`{"adf":["a",{"content":[{"content":[{"text":"deep"}]}]}],"values":{"bad":"javascript:evil()"}}`)
	var spec Spec
	_ = json.Unmarshal([]byte(`{
		"source": { "kind": "json" },
		"collections": {
			"nodes": {
				"arrayPath": "children",
				"unnest": [{ "childPath": "children", "includeParent": true }],
				"limit": 5,
				"keepLast": true
			}
		},
		"vars": {
			"t": { "paths": ["adf"], "steps": [{ "op": "treeText" }], "default": "Fallback" }
		},
		"emit": {
			"titleTemplate": "{t}",
			"recordTypes": {
				"m": { "type": "map", "path": "values", "maxItems": 8 }
			},
			"sections": [
				{
					"arrayPath": "nodes",
					"columns": [{ "header": "ID", "paths": ["id"] }]
				}
			]
		}
	}`), &spec)
	f.Fuzz(func(t *testing.T, body string) {
		doc, ok := Execute(spec, Input{Body: body}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if len(doc.Records) > 0 {
			if m, isM := doc.Records[0]["m"].(map[string]any); isM {
				for k, v := range m {
					s, _ := v.(string)
					if strings.Contains(strings.ToLower(k+s), "javascript:") || strings.Contains(k+s, "<") {
						t.Fatalf("unsanitized map entry %q: %q", k, s)
					}
				}
			}
		}
	})
}

func TestBatch37MapInlineAndStopWhere(t *testing.T) {
	var spec Spec
	if err := json.Unmarshal([]byte(`{
		"source": { "kind": "json" },
		"collections": {
			"rev": { "arrayPath": "versions", "reverse": true },
			"newerPre": {
				"arrayPath": "rev",
				"stopWhere": { "field": "v", "op": "prerelease", "not": true },
				"filter": { "all": [{ "field": "v", "op": "prerelease" }] }
			}
		},
		"vars": {
			"pre": { "paths": ["newerPre[0].v"] }
		},
		"emit": {
			"titleTemplate": "{pre}",
			"recordFields": { "date": "2026-10-01" },
			"recordTypes": {
				"_inline": {
					"type": "map",
					"inline": true,
					"path": "row",
					"excludeKeys": ["Time Period"],
					"steps": [{ "op": "plainField", "maxChars": 40 }]
				}
			}
		}
	}`), &spec); err != nil {
		t.Fatalf("Unmarshal spec: %v", err)
	}
	doc, ok := Execute(spec, Input{
		Body: `{"versions":[{"v":"1.0.0-beta.1"},{"v":"1.0.0"},{"v":"1.1.0-rc.1"},{"v":"1.1.0-rc.2"}],"row":{"Time Period":"2026-10-01","date":"ignored-override","A":"4.21","B":"4.58"}}`,
	}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("expected Execute ok")
	}
	if doc.Title != "1.1.0-rc.2" {
		t.Fatalf("stopWhere title = %q, want 1.1.0-rc.2", doc.Title)
	}
	if len(doc.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(doc.Records))
	}
	rec := doc.Records[0]
	if rec["date"] != "2026-10-01" || rec["A"] != "4.21" || rec["B"] != "4.58" {
		t.Fatalf("inline map record = %#v", rec)
	}
	if _, hasTP := rec["Time Period"]; hasTP {
		t.Fatalf("expected Time Period excluded, got %#v", rec)
	}
	if _, hasKey := rec["_inline"]; hasKey {
		t.Fatalf("expected _inline key omitted when inline=true, got %#v", rec)
	}
}
