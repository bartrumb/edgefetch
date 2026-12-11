package dsl

import (
	"reflect"
	"strings"
	"testing"
)

func TestBatch42RecordTypeSingleObject(t *testing.T) {
	body := `{"sku":"BRK-100","fitments":[{"year":"2020","make":"Toyota","model":"Camry","engine":"2.5L"},{"year":"2021","make":"Honda","model":"Accord"}]}`
	spec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"sku": {Paths: []string{"sku"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{sku}",
			RecordFields: map[string]string{
				"sku": "{sku}",
			},
			RecordTypes: map[string]RecordTypeSpec{
				"fitment": {
					Type: "object",
					Path: "fitments",
					Fields: map[string]RecordTypeSpec{
						"year":   {Path: "year"},
						"make":   {Path: "make"},
						"model":  {Path: "model"},
						"engine": {Path: "engine"},
						"trim":   {Path: "trim"},
					},
				},
				"emptyWithDefault": {
					Type:         "object",
					Path:         "missingObj",
					DefaultEmpty: true,
					Fields:       map[string]RecordTypeSpec{"a": {Path: "a"}},
				},
				"omittedEmpty": {
					Type:   "object",
					Path:   "missingObj",
					Fields: map[string]RecordTypeSpec{"a": {Path: "a"}},
				},
			},
		},
	}

	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/p"}, ExecuteOptions{})
	if !ok || doc == nil || len(doc.Records) != 1 {
		t.Fatalf("Execute failed: ok=%v doc=%+v", ok, doc)
	}
	fit, okF := doc.Records[0]["fitment"].(map[string]any)
	if !okF {
		t.Fatalf("expected fitment map[string]any, got %T (%#v)", doc.Records[0]["fitment"], doc.Records[0]["fitment"])
	}
	want := map[string]any{"year": "2020", "make": "Toyota", "model": "Camry", "engine": "2.5L"}
	if !reflect.DeepEqual(fit, want) {
		t.Fatalf("fitment = %#v, want %#v", fit, want)
	}
	defMap, okD := doc.Records[0]["emptyWithDefault"].(map[string]any)
	if !okD || len(defMap) != 0 {
		t.Fatalf("expected emptyWithDefault {}, got %T (%#v)", doc.Records[0]["emptyWithDefault"], doc.Records[0]["emptyWithDefault"])
	}
	if _, hasOmitted := doc.Records[0]["omittedEmpty"]; hasOmitted {
		t.Fatalf("expected omittedEmpty to be omitted, got %#v", doc.Records[0]["omittedEmpty"])
	}
}

func TestBatch42JSObjectAllowArray(t *testing.T) {
	htmlBody := `<!doctype html><html><body>
		<script>
			JotForm.paymentExtrasOnTheFly([null, {"name":"fullName","qid":"3","text":"Full Name (])","type":"control_fullname","required":"Yes"}, {"name":"email","qid":"4","text":"Work Email","type":"control_email","required":"No"}]);
		</script>
	</body></html>`

	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				JSObjects: map[string]HTMLJSObjectSpec{
					"jf": {
						AllowArray: true,
						Locate:     []JSObjectLocator{{Anchor: "JotForm.paymentExtrasOnTheFly("}},
					},
				},
			},
		},
		Collections: map[string]CollectionPipelineSpec{
			"fields": {
				ArrayPath: "jf",
				Filter:    &FilterSpec{RequireField: "text"},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Form",
			Sections: []SectionSpec{
				{
					Heading:   "Fields",
					ArrayPath: "fields",
					Columns: []TableColumnSpec{
						{Header: "Label", Paths: []string{"text"}},
						{Header: "Type", Paths: []string{"type"}},
					},
					RecordFields: map[string]string{
						"label": "{col0}",
					},
					ItemVars: map[string]VarSpec{
						"col0": {Paths: []string{"text"}},
					},
				},
			},
		},
	}

	doc, ok := Execute(spec, Input{Body: htmlBody, URL: "https://form.jotform.com/12345"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if len(doc.Records) != 2 || doc.Records[0]["label"] != "Full Name (])" || !strings.Contains(doc.Markdown, `Full Name (\])`) || !strings.Contains(doc.Markdown, "Work Email") {
		t.Fatalf("unexpected output: records=%#v\n%s", doc.Records, doc.Markdown)
	}
}

func TestBatch42TreeWalkWalkArrays(t *testing.T) {
	body := `{"props":{"pageProps":{"trpcState":{"json":{"queries":[{"state":{"data":{"id":42,"name":"SDXL Lightning","type":"Checkpoint","modelVersions":[{"name":"v1.0"}]}}}]}}}}}`
	spec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"models": {
				TreeWalk: &TreeWalkSpec{
					RootPaths:        []string{"props.pageProps"},
					WalkObjectFields: true,
					WalkArrays:       true,
					MaxDepth:         12,
				},
				Filter: &FilterSpec{
					All: []ConditionSpec{
						{Field: "name", Op: "neq", Value: ""},
						{Field: "modelVersions", FieldTypes: []string{"array"}, Op: "exists"},
					},
				},
				Limit: 1,
			},
		},
		Vars: map[string]VarSpec{
			"name": {Paths: []string{"models.0.name"}},
			"type": {Paths: []string{"models.0.type"}},
			"ver":  {Paths: []string{"models.0.modelVersions.0.name"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{name} ({type} {ver})",
		},
	}

	doc, ok := Execute(spec, Input{Body: body, URL: "https://civitai.com/models/42"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if doc.Title != "SDXL Lightning (Checkpoint v1.0)" {
		t.Fatalf("title = %q, want %q", doc.Title, "SDXL Lightning (Checkpoint v1.0)")
	}
}

func TestBatch42ScalarRowsSplitSep(t *testing.T) {
	spec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"slides": {
				ArrayPath:  "transcript",
				ScalarRows: true,
				SplitSep:   "\n",
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Deck",
			Sections: []SectionSpec{
				{
					Heading:      "Transcript",
					ArrayPath:    "slides",
					ItemTemplate: "**Slide {index1}**: {txt}",
					ListStyle:    "bullet",
					ItemVars: map[string]VarSpec{
						"txt": {
							Paths: []string{"text", "content", "_value"},
							Steps: []StepSpec{{Op: "trim"}},
						},
					},
					RecordFields: map[string]string{
						"slide": "{index1}",
						"text":  "{txt}",
					},
					RecordTypes: map[string]RecordTypeSpec{
						"slide": {Type: "int"},
					},
				},
			},
		},
	}

	// String transcript splits on \n, skipping blank lines.
	docStr, ok := Execute(spec, Input{Body: `{"transcript":"Slide 1\n\n  Slide 2  \n"}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || docStr == nil || len(docStr.Records) != 2 {
		t.Fatalf("string transcript Execute failed: ok=%v doc=%+v", ok, docStr)
	}
	if docStr.Records[0]["slide"] != int64(1) || docStr.Records[0]["text"] != "Slide 1" || docStr.Records[1]["text"] != "Slide 2" {
		t.Fatalf("unexpected string records: %#v", docStr.Records)
	}

	// Array transcript still passes straight through scalarRows.
	docArr, ok := Execute(spec, Input{Body: `{"transcript":[{"text":"Obj 1"},"Scalar 2"]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || docArr == nil || len(docArr.Records) != 2 {
		t.Fatalf("array transcript Execute failed: ok=%v doc=%+v", ok, docArr)
	}
	if docArr.Records[0]["text"] != "Obj 1" || docArr.Records[1]["text"] != "Scalar 2" {
		t.Fatalf("unexpected array records: %#v", docArr.Records)
	}
}

func FuzzBatch42Primitives(f *testing.F) {
	f.Add(`<script>fn([{"a":"1","b":{"c":"x"}}, null, {"a":"javascript:alert(1)"}]);</script>`, `{"q":[{"d":[{"k":"v"}]}]}`)
	f.Add(`<script>window.CFG = {"items":[1,2,{"a":"ok"}]};</script>`, `{"a":{"b":[[[{"k":"deep"}]]]}}`)
	f.Add(`<script>fn([[[[[[[`, `{"arr":[null,true,123,{"x":"<script>"}]}`)

	jsSpec := HTMLJSObjectSpec{
		AllowArray: true,
		MaxDepth:   16,
		Locate: []JSObjectLocator{
			{Anchor: "fn(", MaxBytes: 16384},
			{Anchor: "window.CFG", Assign: true, MaxBytes: 16384},
		},
	}
	walkSpec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"nodes": {
				TreeWalk: &TreeWalkSpec{
					WalkObjectFields: true,
					WalkArrays:       true,
					MaxDepth:         10,
					MaxNodes:         64,
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Walk",
			RecordTypes: map[string]RecordTypeSpec{
				"firstNode": {
					Type: "object",
					Path: "nodes",
					Fields: map[string]RecordTypeSpec{
						"k":    {Paths: []string{"k", "x"}},
						"path": {Path: "_path"},
					},
				},
			},
		},
	}

	f.Fuzz(func(t *testing.T, htmlSnippet, jsonPayload string) {
		if len(htmlSnippet) > 32768 || len(jsonPayload) > 32768 {
			return
		}
		v1 := readJSValue(htmlSnippet, jsSpec)
		v2 := readJSValue(htmlSnippet, jsSpec)
		if !reflect.DeepEqual(v1, v2) {
			t.Fatalf("non-deterministic readJSValue")
		}
		d1, ok1 := Execute(walkSpec, Input{Body: jsonPayload, URL: "https://example.com/"}, ExecuteOptions{})
		d2, ok2 := Execute(walkSpec, Input{Body: jsonPayload, URL: "https://example.com/"}, ExecuteOptions{})
		if ok1 != ok2 || !reflect.DeepEqual(d1, d2) {
			t.Fatalf("non-deterministic treeWalk/type:object Execute")
		}
		if ok1 && d1 != nil && len(d1.Records) > 0 {
			if obj, has := d1.Records[0]["firstNode"]; has {
				if _, isMap := obj.(map[string]any); !isMap {
					t.Fatalf("type:object produced non-map %T", obj)
				}
			}
		}
	})
}

func TestBatch42ConditionFieldsMultiFieldOR(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Guard: &GuardSpec{
			RejectWhen: []ConditionSpec{{
				Fields:          []string{"error", "fault", "detail"},
				Op:              "matches",
				Value:           "(?i)not found",
				FieldTypes:      []string{"string"},
				CaseInsensitive: true,
			}},
		},
		Emit: EmitSpec{TitleTemplate: "OK"},
	}
	if _, ok := Execute(spec, Input{Body: `{"Detail":"Record Not Found"}`, URL: "https://example.com/"}, ExecuteOptions{}); ok {
		t.Fatal("expected multi-field rejectWhen to reject matching Detail")
	}
	if doc, ok := Execute(spec, Input{Body: `{"title":"Valid"}`, URL: "https://example.com/"}, ExecuteOptions{}); !ok || doc == nil || doc.Title != "OK" {
		t.Fatalf("expected non-matching object to succeed, got ok=%v doc=%+v", ok, doc)
	}
	// Negated fields condition (`not: true`): holds only when NONE of `fields` match.
	negCond := ConditionSpec{
		Fields: []string{"a", "b"},
		Op:     "truthy",
		Not:    true,
	}
	if evalConditionAny(negCond, nil, map[string]any{"b": "yes"}, nil, 0) {
		t.Fatal("expected not:true on fields to be false when b is truthy")
	}
	if !evalConditionAny(negCond, nil, map[string]any{"c": "yes"}, nil, 0) {
		t.Fatal("expected not:true on fields to be true when neither a nor b is truthy")
	}
}
