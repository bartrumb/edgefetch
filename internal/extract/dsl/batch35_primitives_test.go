package dsl

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func mustUnmarshalBatch35Spec(t *testing.T, raw string) Spec {
	t.Helper()
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("json.Unmarshal(spec): %v", err)
	}
	return s
}

func TestBatch35DelimitedDocumentColumnOrder(t *testing.T) {
	spec := mustUnmarshalBatch35Spec(t, `{
		"source": {
			"kind": "delimited",
			"delimited": { "sep": ",", "header": true, "maxRows": 50 }
		},
		"emit": {
			"titleTemplate": "Sheet",
			"sections": [{
				"arrayPath": "rows",
				"filter": { "field": "Status", "op": "equals", "value": "Active" },
				"autoColumns": { "from": "firstRowKeys", "order": "document", "maxCols": 10 }
			}]
		}
	}`)

	csvBody := "Zebra,Middle,Alpha,Status\nz1,m1,a1,Skip\nz2,m2,a2,Active\n"
	doc, ok := Execute(spec, Input{URL: "https://docs.google.com/spreadsheets/d/1/gviz/tq?tqx=out:csv", Body: csvBody}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed on delimited autoColumns document order")
	}
	wantHeader := "| Zebra | Middle | Alpha | Status |"
	if !strings.Contains(doc.Markdown, wantHeader) {
		t.Fatalf("expected CSV header order %q, got:\n%s", wantHeader, doc.Markdown)
	}
}

func TestBatch35DelimitedOrderProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(3501))
	spec := mustUnmarshalBatch35Spec(t, `{
		"source": {
			"kind": "delimited",
			"delimited": { "sep": "\t", "header": true, "maxRows": 20 }
		},
		"emit": {
			"titleTemplate": "RDB",
			"sections": [{
				"arrayPath": "rows",
				"autoColumns": { "from": "firstRowKeys", "order": "document", "maxCols": 16 }
			}]
		}
	}`)

	pool := []string{"zeta", "beta", "omega", "alpha", "gamma", "delta", "kappa", "sigma"}
	for trial := 0; trial < 100; trial++ {
		cols := append([]string(nil), pool...)
		rng.Shuffle(len(cols), func(i, j int) { cols[i], cols[j] = cols[j], cols[i] })
		k := 2 + rng.Intn(len(cols)-1)
		cols = cols[:k]
		vals := make([]string, k)
		for i := range vals {
			vals[i] = "v" + strconv.Itoa(i)
		}
		tsv := strings.Join(cols, "\t") + "\n" + strings.Join(vals, "\t") + "\n"
		doc, ok := Execute(spec, Input{URL: "https://waterservices.usgs.gov/nwis/iv/?format=rdb", Body: tsv}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("trial %d failed", trial)
		}
		want := "| " + strings.Join(cols, " | ") + " |"
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("trial %d: want %q, got:\n%s", trial, want, doc.Markdown)
		}
	}
}

func TestBatch35SectionListStyleModes(t *testing.T) {
	body := `{
		"tools":[{"text":"Chain Tool"},{"text":"Master Link Pliers"}],
		"steps":[{"title":"","note":"Skip"},{"title":"Open Link"},{"title":"Install Chain"}],
		"groups":[{"cat":"A","name":"First"},{"cat":"A","name":"Second"},{"cat":"B","name":"Only"}]
	}`
	spec := mustUnmarshalBatch35Spec(t, `{
		"source": { "kind": "json" },
		"emit": {
			"titleTemplate": "Repair Guide",
			"sections": [
				{
					"heading": "Tools",
					"arrayPath": "tools",
					"listStyle": "bullet",
					"requireItemVar": "t",
					"itemVars": { "t": { "paths": ["text"] } },
					"itemTemplate": "{t}"
				},
				{
					"heading": "Ordered Steps",
					"arrayPath": "steps",
					"listStyle": "ordered",
					"requireItemVar": "t",
					"itemVars": { "t": { "paths": ["title"] } },
					"itemTemplate": "**{t}**"
				},
				{
					"heading": "Custom Marker Steps",
					"arrayPath": "steps",
					"listStyle": "none",
					"requireItemVar": "t",
					"itemVars": { "t": { "paths": ["title"] } },
					"itemTemplate": "{index1}. **{t}**"
				},
				{
					"heading": "Grouped",
					"arrayPath": "groups",
					"groupBy": { "field": "cat" },
					"listStyle": "ordered",
					"requireItemVar": "n",
					"itemVars": { "n": { "paths": ["name"] } },
					"itemTemplate": "{n}"
				}
			]
		}
	}`)

	doc, ok := Execute(spec, Input{URL: "https://www.ifixit.com/api/2.0/guides/1", Body: body}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	for _, want := range []string{
		"## Tools\n\n- Chain Tool\n- Master Link Pliers",
		"## Ordered Steps\n\n1. **Open Link**\n2. **Install Chain**",
		"## Custom Marker Steps\n\n2. **Open Link**\n3. **Install Chain**",
		"### A (2)\n\n1. First\n2. Second\n\n### B (1)\n\n1. Only",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("missing %q in:\n%s", want, doc.Markdown)
		}
	}
}

func TestBatch35ValidateListStyle(t *testing.T) {
	if msg := ValidateListStyle(SectionSpec{ItemTemplate: "{a}", ListStyle: ListStyleOrdered}); msg != "" {
		t.Fatalf("unexpected error: %s", msg)
	}
	if msg := ValidateListStyle(SectionSpec{ItemTemplate: "{a}", ListStyle: "bad"}); !strings.Contains(msg, ListStyleErrValue) {
		t.Fatalf("expected value error, got %q", msg)
	}
	if msg := ValidateListStyle(SectionSpec{ListStyle: ListStyleNone}); !strings.Contains(msg, ListStyleErrItemTemplate) {
		t.Fatalf("expected itemTemplate error, got %q", msg)
	}
}

func TestBatch35EachEntriesSortedObjectMap(t *testing.T) {
	spec := mustUnmarshalBatch35Spec(t, `{
		"source": { "kind": "json" },
		"vars": {
			"summary": {
				"paths": ["tags"],
				"pathTypes": ["object"],
				"eachEntries": true,
				"limit": 3,
				"join": "; ",
				"eachVars": {
					"v": { "paths": ["_value"], "pathTypes": ["string", "number", "bool"], "steps": [{ "op": "plainField", "maxChars": 32 }] }
				},
				"each": { "template": "{_key}={v}", "whenVars": ["v"] }
			}
		},
		"emit": {
			"titleTemplate": "Tags",
			"bodyVar": "summary"
		}
	}`)
	body := `{"tags":{"zeta":"last","alpha":"first","empty":"","obj":{"nested":1},"beta":42,"gamma":"third"}}`
	doc, ok := Execute(spec, Input{URL: "https://overpass-api.de/api/interpreter", Body: body}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if !strings.Contains(doc.Markdown, "alpha=first; beta=42; gamma=third") || strings.Contains(doc.Markdown, "zeta") {
		t.Fatalf("unexpected eachEntries output:\n%s", doc.Markdown)
	}
	if msg := ValidateEachSpec(VarSpec{EachEntries: true}, 0); msg != "eachEntries requires each" {
		t.Fatalf("ValidateEachSpec(eachEntries without each) = %q", msg)
	}
}

func TestBatch35RecordPreserveNewlinesAndSecurity(t *testing.T) {
	spec := mustUnmarshalBatch35Spec(t, `{
		"source": { "kind": "json" },
		"vars": {
			"title": { "paths": ["title"] },
			"body": { "paths": ["body"] }
		},
		"emit": {
			"titleTemplate": "{title}",
			"bodyVar": "body",
			"recordFields": {
				"single": "{body}",
				"multi": "{body}"
			},
			"recordTypes": {
				"multi": { "type": "string", "preserveNewlines": true },
				"evil": { "path": "evil", "preserveNewlines": true }
			}
		}
	}`)

	body := `{
		"title": "Post",
		"body": "Line one\r\nLine two with [Phish](https://evil.example/soc) and [XSS](javascript:alert(1)) <script>\n\nParagraph 3\u200b",
		"evil": "javascript:alert(1)"
	}`
	doc, ok := Execute(spec, Input{URL: "https://lemmy.world/api/v3/post?id=1", Body: body}, ExecuteOptions{})
	if !ok || doc == nil || len(doc.Records) != 1 {
		t.Fatalf("Execute failed: ok=%v doc=%+v", ok, doc)
	}
	rec := doc.Records[0]
	if _, hasEvil := rec["evil"]; hasEvil {
		t.Fatalf("expected executable URI record field to be dropped: %+v", rec)
	}
	multi, isStr := rec["multi"].(string)
	if !isStr {
		t.Fatalf("expected plain Go string on doc.Records, got %T", rec["multi"])
	}
	if !strings.Contains(multi, "Line one\nLine two") || !strings.Contains(multi, "\n\nParagraph 3") {
		t.Fatalf("expected preserved \\n and \\n\\n, got %q", multi)
	}
	if !strings.Contains(multi, "[Phish](https://evil.example/soc)") {
		t.Fatalf("expected safe https markdown link preserved in record, got %q", multi)
	}
	if strings.Contains(multi, "javascript:") || strings.Contains(multi, "<") || strings.Contains(multi, "\r") || strings.Contains(multi, "\u200b") {
		t.Fatalf("Stage 3 invariant violated in multiline record: %q", multi)
	}
	single, _ := rec["single"].(string)
	if strings.Contains(single, "\n") {
		t.Fatalf("default single-line record field must still collapse newlines, got %q", single)
	}
}

func FuzzBatch35MultilineRecordStringInvariants(f *testing.F) {
	f.Add("Line 1\n\nLine 2")
	f.Add("hello\r\n<script>alert(1)</script>\tworld")
	f.Add("javascript:alert(1)")
	f.Add("[click](javascript:void(0))\n[ok](https://example.com)")
	f.Add("\x1b[31mred\x1b[0m\n\u202ebidi\xff")

	f.Fuzz(func(t *testing.T, raw string) {
		out := enforceMultilineRecordStringInvariants(raw)
		if !utf8.ValidString(out) {
			t.Fatalf("invalid UTF-8 output")
		}
		if len(out) > MaxScalarOutputBytes {
			t.Fatalf("output exceeds MaxScalarOutputBytes: %d", len(out))
		}
		if strings.IndexByte(out, '<') >= 0 || strings.IndexByte(out, '\r') >= 0 || strings.IndexByte(out, '\t') >= 0 || strings.IndexByte(out, 0x1b) >= 0 || strings.IndexByte(out, 0) >= 0 {
			t.Fatalf("raw '<', CR, TAB, ESC or NUL leaked: %q", out)
		}
		if hasExecutableURISchemePrefix(out) {
			t.Fatalf("executable URI scheme prefix leaked: %q", out)
		}
	})
}
