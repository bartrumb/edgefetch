package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBatch39TwinFetchURLAndURLQuery(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"qUrl": {
				Template:         "{twinFetchUrl}",
				FallbackTemplate: "{requestUrl}",
			},
			"page": {
				Template: "{qUrl}",
				Steps:    []StepSpec{{Op: "urlQuery", Mode: "get", Key: "page", Default: "1"}},
			},
			"limit": {
				Template: "{qUrl}",
				Steps:    []StepSpec{{Op: "urlQuery", Mode: "get", Key: "limit", Default: "30"}},
			},
			"nextPage": {
				Template: "{page}",
				Steps:    []StepSpec{{Op: "math", Fn: "add", Args: []string{".", "1"}, Decimals: intPtrTest(0)}},
			},
			"nextUrl": {
				Template: "{qUrl}",
				Steps: []StepSpec{
					{Op: "urlQuery", Mode: "set", IfAbsent: true, Map: map[string]string{"limit": "{limit}"}},
					{Op: "urlQuery", Mode: "set", Map: map[string]string{"page": "{nextPage}"}},
					{Op: "urlQuery", Mode: "delete", Values: []string{"in_iframe"}},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Page {page} (limit {limit})",
			Bullets:       []BulletSpec{{Label: "Next", Template: "{nextUrl}"}},
		},
	}

	doc, ok := Execute(spec, Input{
		Body:     `{"ok":true}`,
		URL:      "https://shop.example.com/collections/ebikes",
		FetchURL: "https://shop.example.com/collections/ebikes/products.json?limit=50&in_iframe=1",
	}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if doc.Title != "Page 1 (limit 50)" {
		t.Fatalf("Title = %q", doc.Title)
	}
	if !strings.Contains(doc.Markdown, "https://shop.example.com/collections/ebikes/products.json?limit=50&page=2") {
		t.Fatalf("Markdown = %q", doc.Markdown)
	}
}

func TestBatch39ResolveRefsAndPublicHTTPSImages(t *testing.T) {
	spec := Spec{
		DSL:   Version2,
		Guard: &GuardSpec{RejectStrictJSONError: true},
		Source: SourceSpec{
			Kind: "json",
			JSON: &JSONSourceSpec{
				ResolveRefs: []ResolveRefSpec{
					{
						ScopePaths:    []string{"data"},
						PoolPath:      "included",
						PoolKeyFields: []string{"type", "id"},
						TargetFields:  []string{"relationships.variants.data", "relationships.default_variant.data"},
						RefKeyFields:  []string{"type", "id"},
						IntoField:     "_variants",
						IgnoreCase:    true,
					},
					{
						ScopePaths:        []string{"data"},
						PoolField:         "images",
						PoolArrayKeyField: "variant_ids",
						TargetFields:      []string{"_variants"},
						RefKeyFields:      []string{"id"},
						TargetIntoField:   "_img",
					},
				},
			},
		},
		Vars: map[string]VarSpec{
			"title": {Paths: []string{"data.attributes.name"}},
			"body": {
				Paths: []string{"data.attributes.description"},
				Steps: []StepSpec{{Op: "htmlToMd", PublicHTTPSImagesOnly: true}},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			BodyVar:       "body",
			RecordTypes: map[string]RecordTypeSpec{
				"variants": {
					Type: "objects",
					Path: "data._variants",
					Fields: map[string]RecordTypeSpec{
						"variantId": {Type: "string", Path: "id", DefaultEmpty: true},
						"sku":       {Type: "string", Path: "attributes.sku", KeepEmpty: true},
						"image":     {Type: "string", Path: "_img.src", KeepEmpty: true},
					},
				},
			},
		},
	}

	// Strict JSON error guard must reject even when data.attributes.name is present.
	if doc, ok := Execute(spec, Input{
		Body: `{"errors":["unauthorized"],"data":{"attributes":{"name":"Leaked"}}}`,
		URL:  "https://shop.example.com/api/v2/storefront/products/1",
	}, ExecuteOptions{}); ok || doc != nil {
		t.Fatalf("expected strict JSON error envelope rejection, got %#v", doc)
	}

	htmlToMD := func(frag, _ string) (string, []string) {
		return frag, nil
	}
	payload := `{
		"data": {
			"id": "1",
			"type": "product",
			"attributes": {
				"name": "Gravel Bike",
				"description": "Hero ![ok](https://cdn.example.com/a.jpg) ![bad1](http://cdn.example.com/b.jpg) ![bad2](https://127.0.0.1/c.jpg) Done"
			},
			"images": [
				{"src": "https://cdn.example.com/v10.jpg", "variant_ids": [10]}
			],
			"relationships": {
				"variants": {"data": [{"id": "10", "type": "variant"}, {"id": "99", "type": "variant"}]}
			}
		},
		"included": [
			{"id": "10", "type": "VARIANT", "attributes": {"sku": "GRV-M"}}
		]
	}`
	doc, ok := Execute(spec, Input{
		Body: payload,
		URL:  "https://shop.example.com/api/v2/storefront/products/1",
	}, ExecuteOptions{HTMLToMarkdown: htmlToMD})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if !strings.Contains(doc.Markdown, "![ok](https://cdn.example.com/a.jpg)") || strings.Contains(doc.Markdown, "bad1") || strings.Contains(doc.Markdown, "127.0.0.1") {
		t.Fatalf("unexpected image filtering: %q", doc.Markdown)
	}
	if len(doc.Records) != 1 {
		t.Fatalf("records = %#v", doc.Records)
	}
	vars := doc.Records[0]["variants"].([]any)
	if len(vars) != 1 {
		t.Fatalf("variants = %#v", vars)
	}
	v0 := vars[0].(map[string]any)
	if v0["variantId"] != "10" || v0["sku"] != "GRV-M" || v0["image"] != "https://cdn.example.com/v10.jpg" {
		t.Fatalf("v0 = %#v", v0)
	}
}

func TestBatch39TreeWalkSelectAllDLKvAndCollectionJoin(t *testing.T) {
	treeSpec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"nodes": {
				TreeWalk: &TreeWalkSpec{
					RootPaths:        []string{"jcr:content", "."},
					MaxDepth:         6,
					MaxNodes:         50,
					IncludeRoot:      true,
					ChildrenKey:      ":items",
					OrderKey:         ":itemsOrder",
					WalkObjectFields: true,
					SkipKeyPrefixes:  []string{":"},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Tree",
			Sections: []SectionSpec{{
				ArrayPath: "nodes",
				Columns: []TableColumnSpec{
					{Header: "Path", Paths: []string{"_path"}},
					{Header: "Depth", Paths: []string{"_depth"}},
					{Header: "Text", Paths: []string{"text"}},
				},
			}},
		},
	}
	treeJSON := `{"jcr:content":{"text":"root",":itemsOrder":["second","first"],":items":{"first":{"text":"A"},"second":{"text":"B"}},"extra":{"text":"C"}}}`
	treeDoc, ok := Execute(treeSpec, Input{Body: treeJSON, URL: "https://aem.example.com/page.model.json"}, ExecuteOptions{})
	if !ok || treeDoc == nil {
		t.Fatalf("treeWalk Execute failed")
	}
	idxB := strings.Index(treeDoc.Markdown, "| second | 1 | B |")
	idxA := strings.Index(treeDoc.Markdown, "| first | 1 | A |")
	idxC := strings.Index(treeDoc.Markdown, "| extra | 1 | C |")
	if idxB < 0 || idxA < 0 || idxC < 0 || !(idxB < idxA && idxA < idxC) {
		t.Fatalf("unexpected treeWalk order:\n%s", treeDoc.Markdown)
	}

	htmlSpec := Spec{
		DSL: Version2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				SelectAll: map[string]HTMLSelectAllSpec{
					"cards": {
						CSS: "div.card",
						Fields: map[string]HTMLFieldReadSpec{
							"hrefs": {CSSAllAttr: &CSSAllAttrSpec{Selector: "a[href]", Attr: "href", Limit: 4}},
							"dl":    {DLKv: &HTMLDLKvSpec{}},
						},
					},
					"anchors": {
						CSS: "a.job",
						Fields: map[string]HTMLFieldReadSpec{
							"href":  {CSSAttr: &CSSAttrSpec{Attr: "href"}},
							"title": {CSSText: []string{""}},
						},
					},
				},
			},
		},
		Collections: map[string]CollectionPipelineSpec{
			"cardsCol": {ArrayPath: "cards"},
			"jobs": {
				ArrayPath: "anchors",
				Join: &CollectionJoinSpec{
					FromCollection: "cardsCol",
					KeyField:       "href",
					ForeignField:   "hrefs",
					KeyPattern:     `/jobs/(\d+)`,
					IntoField:      "_card",
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Portal",
			Sections: []SectionSpec{{
				ArrayPath: "jobs",
				Columns: []TableColumnSpec{
					{Header: "Role", Paths: []string{"title"}},
					{Header: "Location", Paths: []string{"_card.dl.location"}},
				},
			}},
		},
	}
	rawHTML := `<html><body>
		<div class="card"><a href="/jobs/42/eng">Eng</a><dl><dt>Location:</dt><dd>Austin, TX</dd></dl></div>
		<a class="job" href="/jobs/42/eng?in_iframe=1">Senior Engineer</a>
	</body></html>`
	hDoc, ok := Execute(htmlSpec, Input{Body: rawHTML, URL: "https://acme.icims.com/jobs/search"}, ExecuteOptions{})
	if !ok || hDoc == nil || !strings.Contains(hDoc.Markdown, "| Senior Engineer | Austin, TX |") {
		t.Fatalf("html join Execute failed: %#v", hDoc)
	}
}

func FuzzBatch39Primitives(f *testing.F) {
	f.Add(`{"data":{"id":"1","type":"product","attributes":{"name":"Bike"},"relationships":{"variants":{"data":[{"id":"2","type":"variant"}]}}},"included":[{"id":"2","type":"variant","attributes":{"sku":"B1"}}]}`, "https://shop.example.com/p?in_iframe=1", "https://shop.example.com/api/p?limit=20")
	f.Add(`{"errors":["bad"],"status":500}`, "https://shop.example.com/", "")
	f.Add(`{"a":{"b":{"__compat":{"mdn_url":"https://developer.mozilla.org/x"}}}}`, "https://example.org/bcd.json", "")

	spec := Spec{
		DSL:   Version2,
		Guard: &GuardSpec{RejectStrictJSONError: true},
		Source: SourceSpec{
			Kind: "json",
			JSON: &JSONSourceSpec{
				ResolveRefs: []ResolveRefSpec{{
					ScopePaths:    []string{"data", "."},
					PoolPath:      "included",
					PoolKeyFields: []string{"type", "id"},
					TargetFields:  []string{"relationships.variants.data"},
					RefKeyFields:  []string{"type", "id"},
					IntoField:     "_variants",
					IgnoreCase:    true,
				}},
			},
		},
		Collections: map[string]CollectionPipelineSpec{
			"walked": {
				TreeWalk: &TreeWalkSpec{
					MaxDepth:         6,
					MaxNodes:         64,
					IncludeRoot:      true,
					ChildrenKey:      ":items",
					OrderKey:         ":itemsOrder",
					WalkObjectFields: true,
					SkipKeyPrefixes:  []string{":"},
				},
			},
		},
		Vars: map[string]VarSpec{
			"u": {
				Template:         "{twinFetchUrl}",
				FallbackTemplate: "{requestUrl}",
				Steps: []StepSpec{
					{Op: "urlQuery", Mode: "set", IfAbsent: true, Map: map[string]string{"limit": "25"}},
					{Op: "urlQuery", Mode: "delete", Values: []string{"in_iframe"}},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Fuzz",
			Bullets:       []BulletSpec{{Label: "URL", Template: "{u}", WhenVar: "u"}},
			Sections: []SectionSpec{{
				ArrayPath: "walked",
				Limit:     10,
				Columns:   []TableColumnSpec{{Header: "Path", Paths: []string{"_path"}}},
			}},
		},
	}

	f.Fuzz(func(t *testing.T, body, rawURL, fetchURL string) {
		doc, ok := Execute(spec, Input{Body: body, URL: rawURL, FetchURL: fetchURL}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if _, err := json.Marshal(doc); err != nil {
			t.Fatalf("json.Marshal(doc) failed: %v", err)
		}
	})
}
