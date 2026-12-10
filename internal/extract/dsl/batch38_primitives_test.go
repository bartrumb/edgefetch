package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBatch38OriginAndRecordPrimitives(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title":   {Paths: []string{"title"}},
			"mainImg": {Paths: []string{"thumbnail"}, Steps: []StepSpec{{Op: "resolveUrl"}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			RecordTypes: map[string]RecordTypeSpec{
				"platform": {Type: "string", Template: "medusa", DefaultEmpty: true},
				"origin":   {Type: "string", Template: "{origin}", DefaultEmpty: true},
				"handle":   {Type: "string", Path: "handle", DefaultEmpty: true},
				"vendor":   {Type: "string", Path: "vendor", KeepEmpty: true},
				"tags":     {Type: "array", Path: "tags", DefaultEmpty: true},
				"options": {
					Type:         "objects",
					Path:         "options",
					DefaultEmpty: true,
					Fields: map[string]RecordTypeSpec{
						"name":   {Type: "string", Path: "name"},
						"values": {Type: "array", Path: "values", DefaultEmpty: true},
					},
				},
				"variants": {
					Type:         "objects",
					Path:         "variants",
					DefaultEmpty: true,
					WhenVar:      "hasId",
					ItemVars: map[string]VarSpec{
						"hasId": {Paths: []string{"id", "sku"}},
						"centsPrice": {
							Paths: []string{"amount"},
							Steps: []StepSpec{{Op: "math", Fn: "div", Args: []string{".", "100"}, Decimals: intPtrTest(2)}},
						},
					},
					Fields: map[string]RecordTypeSpec{
						"variantId": {Type: "string", Paths: []string{"id", "sku"}, DefaultEmpty: true},
						"title":     {Type: "string", Path: "title", Template: "{title}", KeepEmpty: true},
						"price":     {Type: "number", Template: "{centsPrice}", KeepEmpty: true},
						"options":   {Type: "array", Path: "options", DefaultEmpty: true},
						"image":     {Type: "string", Path: "image", Template: "{mainImg}", FirstOnly: true, KeepEmpty: true},
					},
				},
			},
		},
	}

	body := `{
		"title": "Trail Helmet",
		"thumbnail": "/img/helmet.jpg",
		"variants": [
			{"title": "Skip Missing Id", "amount": 999},
			{"id": "v1", "amount": 12900},
			{"sku": "SKU-2", "title": "Large", "amount": 13950}
		]
	}`
	doc, ok := Execute(spec, Input{
		Body: body,
		URL:  "https://Shop.Example.com/products/trail-helmet",
	}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if len(doc.Records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(doc.Records))
	}
	rec := doc.Records[0]
	if rec["origin"] != "https://shop.example.com" {
		t.Fatalf("origin = %#v, want https://shop.example.com", rec["origin"])
	}
	if rec["handle"] != "" {
		t.Fatalf("handle = %#v, want empty string", rec["handle"])
	}
	if v, exists := rec["vendor"]; !exists || v != nil {
		t.Fatalf("vendor = %#v (exists=%v), want nil", v, exists)
	}
	if tags, ok := rec["tags"].([]any); !ok || len(tags) != 0 {
		t.Fatalf("tags = %#v, want []", rec["tags"])
	}
	if opts, ok := rec["options"].([]any); !ok || len(opts) != 0 {
		t.Fatalf("options = %#v, want []", rec["options"])
	}
	vars, ok := rec["variants"].([]any)
	if !ok || len(vars) != 2 {
		t.Fatalf("variants = %#v, want 2 elements", rec["variants"])
	}
	v0 := vars[0].(map[string]any)
	v1 := vars[1].(map[string]any)
	if v0["variantId"] != "v1" || v0["title"] != "Trail Helmet" || v0["price"] != 129.0 {
		t.Fatalf("v0 = %#v", v0)
	}
	if v0["image"] != "https://shop.example.com/img/helmet.jpg" {
		t.Fatalf("v0.image = %#v, want resolved thumbnail", v0["image"])
	}
	if v1["variantId"] != "SKU-2" || v1["title"] != "Large" || v1["price"] != 139.5 {
		t.Fatalf("v1 = %#v", v1)
	}
	if img1, exists := v1["image"]; !exists || img1 != nil {
		t.Fatalf("v1.image = %#v (exists=%v), want nil due to firstOnly", img1, exists)
	}
}

func TestBatch38PaginationCursorAndPageInfo(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"nextCur": {
				Paths: []string{"pageInfo.endCursor"},
				Steps: []StepSpec{{Op: "when", When: &ConditionSpec{Field: "pageInfo.hasNextPage", Op: "truthy"}, Then: "{_cur}", Else: ""}},
			},
			"_cur":    {Paths: []string{"pageInfo.endCursor"}},
			"pageNum": {Paths: []string{"page"}, Default: "2"},
			"nextURL": {Paths: []string{"nextUrl"}},
		},
		Emit: EmitSpec{
			TitleTemplate:        "Catalog",
			FooterItalicTemplate: "Next cursor: `{_nextCursor}`",
			FooterItalicWhenVar:  "_nextCursor",
			Sections: []SectionSpec{{
				ArrayPath: "items",
				Limit:     2,
				Columns:   []TableColumnSpec{{Header: "Name", Paths: []string{"name"}}},
			}},
			Pagination: &PaginationSpec{
				TotalPath:     "total",
				NextCursorVar: "nextCur",
				PageInfo: &PagePaginationSpec{
					PageVar:           "pageNum",
					Limit:             2,
					NextURLVar:        "nextURL",
					OnlyWhenTruncated: true,
				},
			},
		},
	}

	body := `{
		"total": 5,
		"page": 2,
		"nextUrl": "https://shop.example.com/sitemap.xml?page=3",
		"pageInfo": {"hasNextPage": true, "endCursor": "cursor-abc"},
		"items": [{"name": "A"}, {"name": "B"}, {"name": "C"}]
	}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://shop.example.com/sitemap.xml?page=2"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if doc.NextCursor != "cursor-abc" {
		t.Fatalf("NextCursor = %q, want cursor-abc", doc.NextCursor)
	}
	if !strings.Contains(doc.Markdown, "*Next cursor: `cursor-abc`*") {
		t.Fatalf("Markdown missing footer cursor:\n%s", doc.Markdown)
	}
	if doc.Pagination == nil {
		t.Fatalf("expected non-nil doc.Pagination")
	}
	if doc.Pagination.Page != 2 || doc.Pagination.Returned != 2 || doc.Pagination.Limit != 2 || !doc.Pagination.HasMore || doc.Pagination.NextURL != "https://shop.example.com/sitemap.xml?page=3" {
		t.Fatalf("unexpected Pagination: %+v", *doc.Pagination)
	}

	// Unsafe nextUrl must be stripped by Stage 3 sanitizer.
	unsafeBody := strings.ReplaceAll(body, "https://shop.example.com/sitemap.xml?page=3", "javascript:alert(1)")
	docUnsafe, ok := Execute(spec, Input{Body: unsafeBody, URL: "https://shop.example.com/sitemap.xml"}, ExecuteOptions{})
	if !ok || docUnsafe == nil || docUnsafe.Pagination == nil {
		t.Fatalf("Execute failed on unsafe nextUrl")
	}
	if docUnsafe.Pagination.NextURL != "" {
		t.Fatalf("expected unsafe nextUrl to be stripped, got %q", docUnsafe.Pagination.NextURL)
	}
}

func TestBatch38TreeTextEditorJS(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"desc": {
				Paths: []string{"description"},
				Steps: []StepSpec{{Op: "treeText", Mode: "editorjs"}},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Saleor Item",
			Sections: []SectionSpec{{
				Heading: "Description",
				TextVar: "desc",
				WhenVar: "desc",
			}},
		},
	}

	rawBlocks := `{"description":"{\"blocks\":[{\"type\":\"paragraph\",\"data\":{\"text\":\" Lightweight <b>carbon</b> frame<br/>ready \"}},{\"type\":\"list\",\"data\":{\"items\":[\" Tubeless \",{\"content\":\"Internal routing\"}]}}]}"}`
	doc, ok := Execute(spec, Input{Body: rawBlocks, URL: "https://shop.example.com/p/frame"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	want := "# Saleor Item\n\n## Description\n\nLightweight carbon frame ready\n- Tubeless\n- Internal routing"
	if doc.Markdown != want {
		t.Fatalf("Markdown mismatch:\ngot:  %q\nwant: %q", doc.Markdown, want)
	}
}

func TestBatch38PlainFieldEscapeMarkdown(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title": {
				Paths: []string{"title"},
				Steps: []StepSpec{{Op: "plainField", Mode: "escapeMarkdown", MaxChars: 400}},
			},
			"sku": {
				Paths: []string{"sku"},
				Steps: []StepSpec{{Op: "plainField", Mode: "escapeMarkdown", MaxChars: 160}},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			RecordTypes: map[string]RecordTypeSpec{
				"title": {Type: "string", Template: "{title}", DefaultEmpty: true},
				"sku":   {Type: "string", Template: "{sku}", KeepEmpty: true},
			},
		},
	}

	body := `{"title":"R&D [Pro] *Carbon* _3044_ #1 <Tag> [x](javascript:evil)","sku":"prod_01K4_A"}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://shop.example.com/p/1"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	wantMD := `# R&D \[Pro\] \*Carbon\* \_3044\_ \#1 &lt;Tag&gt; \[x\] \(\#)`
	if doc.Markdown != wantMD {
		t.Fatalf("Markdown mismatch:\ngot:  %q\nwant: %q", doc.Markdown, wantMD)
	}
	wantRecTitle := `R&amp;D \[Pro\] \*Carbon\* \_3044\_ \#1 &lt;Tag&gt; \[x\] \(\#)`
	if len(doc.Records) != 1 || doc.Records[0]["sku"] != `prod\_01K4\_A` || doc.Records[0]["title"] != wantRecTitle {
		t.Fatalf("unexpected record: %#v", doc.Records)
	}
}

func intPtrTest(v int) *int { return &v }

func FuzzBatch38Primitives(f *testing.F) {
	f.Add(`{"title":"Item","description":"{\"blocks\":[{\"type\":\"paragraph\",\"data\":{\"text\":\"Hello <b>world</b>\"}}]}","variants":[{"id":"1","amount":500}]}`, "https://shop.example.com/p/1")
	f.Add(`{"title":"Empty","description":"<p>HTML fallback</p>","variants":[]}`, "https://example.org/items")
	f.Add(`{"title":"X","description":"Plain text","total":10,"nextUrl":"http://127.0.0.1/admin"}`, "not-a-url")

	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title": {Paths: []string{"title"}},
			"desc":  {Paths: []string{"description"}, Steps: []StepSpec{{Op: "treeText", Mode: "editorjs"}}},
			"cur":   {Paths: []string{"cursor"}},
			"nextU": {Paths: []string{"nextUrl"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			BodyVar:       "desc",
			RecordTypes: map[string]RecordTypeSpec{
				"origin": {Type: "string", Template: "{origin}", DefaultEmpty: true},
				"tags":   {Type: "array", Path: "tags", DefaultEmpty: true},
				"variants": {
					Type:         "objects",
					Path:         "variants",
					DefaultEmpty: true,
					WhenVar:      "id",
					ItemVars: map[string]VarSpec{
						"id": {Paths: []string{"id"}},
					},
					Fields: map[string]RecordTypeSpec{
						"variantId": {Type: "string", Template: "{id}", DefaultEmpty: true},
						"firstFlag": {Type: "string", Template: "primary", FirstOnly: true, KeepEmpty: true},
					},
				},
			},
			Pagination: &PaginationSpec{
				TotalPath:     "total",
				NextCursorVar: "cur",
				PageInfo: &PagePaginationSpec{
					Limit:      25,
					NextURLVar: "nextU",
				},
			},
		},
	}

	f.Fuzz(func(t *testing.T, body, rawURL string) {
		doc, ok := Execute(spec, Input{Body: body, URL: rawURL}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if _, err := json.Marshal(doc); err != nil {
			t.Fatalf("json.Marshal(doc) failed: %v", err)
		}
		if doc.Pagination != nil && doc.Pagination.NextURL != "" && !strings.HasPrefix(doc.Pagination.NextURL, "https://") {
			t.Fatalf("unsafe NextURL survived sanitization: %q", doc.Pagination.NextURL)
		}
	})
}
