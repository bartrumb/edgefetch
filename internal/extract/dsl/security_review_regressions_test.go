package dsl

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSecurityReviewDSLV2Regressions(t *testing.T) {
	t.Run("Finding_1_1_XMLTrailingSlashTagSelectorNoPanic", func(t *testing.T) {
		spec := Spec{
			Source: SourceSpec{
				Kind: "xml",
				XML: &XMLFeedSpec{
					ItemTags: []string{"item/"},
					Fields:   map[string]XMLFieldSpec{"t": {Tags: []string{"title/"}}},
				},
			},
			Emit: EmitSpec{TitleTemplate: "Feed"},
		}
		// Must never panic with slice bounds out of range [6:5]
		_, _ = Execute(spec, Input{Body: "<item/>"}, ExecuteOptions{})
		_, _ = Execute(spec, Input{Body: "</>"}, ExecuteOptions{})
	})

	t.Run("Finding_1_2_And_1_3_FloatOverflowAndPostScaleInf", func(t *testing.T) {
		spec := Spec{
			Source: SourceSpec{Kind: "json"},
			Vars: map[string]VarSpec{
				"dur": {Paths: []string{"dur"}, Steps: []StepSpec{{Op: "formatDuration"}}},
				"cnt": {Paths: []string{"views"}, Format: "int_comma"},
				"cur": {Paths: []string{"price"}, Steps: []StepSpec{{Op: "formatCurrency", Currency: &CurrencyFormatSpec{Scale: 10}}}},
				"num": {Paths: []string{"price"}, Steps: []StepSpec{{Op: "formatNumber", Number: &NumberFormatSpec{Scale: 10, Compact: true}}}},
				"sum": {Paths: []string{"nums"}, Steps: []StepSpec{{Op: "sum"}}},
			},
			Emit: EmitSpec{
				TitleTemplate: "Safe: {dur} | {cnt} | {cur} | {num} | {sum}",
				Pagination:    &PaginationSpec{TotalPath: "total"},
			},
		}
		body := `{"dur": 1e20, "views": 1e20, "total": 1e20, "price": 1e308, "nums": [1e308, 1e308]}`
		doc, ok := Execute(spec, Input{Body: body}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("expected Execute to succeed gracefully")
		}
		if strings.Contains(doc.Markdown, "Inf") || strings.Contains(doc.Markdown, "-9223372036854775808") || strings.Contains(doc.Markdown, "-8s") {
			t.Fatalf("unexpected overflow/Inf in emitted markdown: %q", doc.Markdown)
		}
		if doc.Total != nil && *doc.Total < 0 {
			t.Fatalf("expected non-negative clamped pagination Total, got %d", *doc.Total)
		}
	})

	t.Run("Finding_1_4_UTF8BoundaryPreservation", func(t *testing.T) {
		in := strings.Repeat("a", MaxScalarOutputBytes-1) + "€x"
		out := ReplaceLiteralBounded(in, "x", "y")
		if !utf8.ValidString(out) {
			t.Fatalf("ReplaceLiteralBounded produced invalid UTF-8 at MaxScalarOutputBytes boundary")
		}
		trimmed := TrimPrefixOp("K€", "k\uFFFD", true)
		if !utf8.ValidString(trimmed) {
			t.Fatalf("TrimPrefixOp(ignoreCase=true) produced invalid UTF-8: %x", []byte(trimmed))
		}
	})

	t.Run("Finding_2_1_SortedMapKeysNLogN", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`{"map":{`)
		for i := 0; i < 60000; i++ {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `"k%06d":1`, 60000-i)
		}
		sb.WriteString(`}}`)
		spec := Spec{
			Source: SourceSpec{Kind: "json"},
			Emit: EmitSpec{
				TitleTemplate: "Entries",
				Sections: []SectionSpec{{
					ObjectEntries: &ObjectEntriesSpec{Paths: []string{"map"}},
					Limit:         5,
					ItemTemplate:  "- {key}",
				}},
			},
		}
		start := time.Now()
		doc, ok := Execute(spec, Input{Body: sb.String()}, ExecuteOptions{})
		elapsed := time.Since(start)
		if !ok || doc == nil {
			t.Fatalf("expected objectEntries to succeed")
		}
		// An O(N^2) sort on 60k keys takes tens of seconds even natively, so a 1.5 s
		// ceiling still catches it. The race detector (shared 2-vCPU CI) slows the JSON
		// decode by ~40-60x, so it gets a wider ceiling that still rules out quadratic.
		ceiling := 1500 * time.Millisecond
		if dslRaceEnabled {
			ceiling = 8 * time.Second
		}
		if elapsed > ceiling {
			t.Fatalf("sortedMapKeys took %v on 60k keys (expected O(N log N) < %v)", elapsed, ceiling)
		}
	})

	t.Run("Finding_3_1_3_2_3_3_Stage3SanitizerCommonMarkBypasses", func(t *testing.T) {
		spec := Spec{
			Source: SourceSpec{Kind: "json"},
			Vars: map[string]VarSpec{
				"t": {Paths: []string{"title"}},
				"b": {Paths: []string{"body"}},
			},
			Emit: EmitSpec{
				TitleTemplate: "{t}",
				BodyVar:       "b",
			},
		}
		payloads := []struct {
			name string
			body string
		}{
			{
				name: "list_item_indented_fence_desync",
				body: "- item\n  ```\n[evil](javascript:alert(1))\n<script>evil()</script>",
			},
			{
				name: "backslash_escaped_backtick",
				body: "\\` <script>evil()</script> `",
			},
			{
				name: "multiline_code_span_desync",
				body: "`open\nclose` <script>evil()</script> `tail",
			},
			{
				name: "newline_after_inline_link_paren",
				body: "[click](\njavascript:alert(1))",
			},
			{
				name: "newline_after_ref_link_colon",
				body: "[click][ref]\n\n[ref]:\njavascript:alert(1)",
			},
		}
		for _, tc := range payloads {
			rawJSON := fmt.Sprintf(`{"title":"Doc","body":%q}`, tc.body)
			doc, ok := Execute(spec, Input{Body: rawJSON}, ExecuteOptions{})
			if !ok || doc == nil {
				t.Fatalf("[%s] Execute failed", tc.name)
			}
			lower := strings.ToLower(doc.Markdown)
			if strings.Contains(lower, "<script>") {
				t.Fatalf("[%s] unescaped <script> survived Stage 3 sanitizer:\n%s", tc.name, doc.Markdown)
			}
			if strings.Contains(lower, "javascript:alert") {
				t.Fatalf("[%s] live javascript: link survived Stage 3 sanitizer:\n%s", tc.name, doc.Markdown)
			}
		}
	})

	t.Run("Finding_3_4_And_3_5_FenceLangNextCursorAndRecordSchemes", func(t *testing.T) {
		codeSpec := Spec{
			Source: SourceSpec{
				Kind: "text",
				Text: &TextSourceSpec{Mode: "code_or_markdown_by_path", PathParam: "path"},
			},
			Emit: EmitSpec{TitleTemplate: "Source"},
		}
		codeDoc, ok := Execute(codeSpec, Input{
			Body:   "const x = 1;",
			Params: map[string]string{"path": "app.js`\n<script>evil()</script>"},
		}, ExecuteOptions{})
		if !ok || codeDoc == nil || strings.Contains(strings.ToLower(codeDoc.Markdown), "<script>") {
			t.Fatalf("detectFenceLang allowed code fence breakout: %+v", codeDoc)
		}

		recSpec := Spec{
			Source: SourceSpec{Kind: "json"},
			Vars: map[string]VarSpec{
				"u1":   {Paths: []string{"u1"}},
				"u2":   {Paths: []string{"u2"}},
				"hang": {Paths: []string{"hang"}},
			},
			Emit: EmitSpec{
				TitleTemplate: "Item {hang}",
				Pagination:    &PaginationSpec{NextCursorPath: "next"},
				RecordFields:  map[string]string{"u1": "{u1}", "u2": "{u2}"},
			},
		}
		recDoc, ok := Execute(recSpec, Input{
			Body: `{"next":"javascript:alert(1)","u1":"java&#x200b;script:alert(1)","u2":"data:image/svg+xml,<svg/>","hang":"clean\u3164\u180etext"}`,
		}, ExecuteOptions{})
		if !ok || recDoc == nil {
			t.Fatalf("expected recSpec Execute to succeed")
		}
		if strings.Contains(strings.ToLower(recDoc.NextCursor), "javascript") {
			t.Fatalf("NextCursor retained executable URI: %q", recDoc.NextCursor)
		}
		if len(recDoc.Records) > 0 {
			if v := fmt.Sprint(recDoc.Records[0]["u1"]); strings.Contains(strings.ToLower(v), "script:") {
				t.Fatalf("Records[0].u1 retained entity-smuggled javascript URI: %q", v)
			}
			if v := fmt.Sprint(recDoc.Records[0]["u2"]); strings.Contains(strings.ToLower(v), "data:image/svg+xml") {
				t.Fatalf("Records[0].u2 retained data:image/svg+xml URI: %q", v)
			}
		}
		if strings.ContainsRune(recDoc.Title, '\u3164') || strings.ContainsRune(recDoc.Title, '\u180e') {
			t.Fatalf("Title retained Hangul/MVS invisible smuggling rune: %q", recDoc.Title)
		}
	})

	t.Run("Finding_4_1_4_2_4_3_DeterminismParallelArraysAndGroupByRecords", func(t *testing.T) {
		// 4.1 Deterministic XML dual default+prefixed Atom namespace across 30 runs
		xmlSpec := Spec{
			Source: SourceSpec{
				Kind: "xml",
				XML: &XMLFeedSpec{
					ItemTags: []string{"entry"},
					Fields: map[string]XMLFieldSpec{
						"title": {Tags: []string{"title"}},
						"url":   {Tags: []string{"atom:link[rel=alternate]@href"}},
					},
				},
			},
			Emit: EmitSpec{
				TitleTemplate: "Atom",
				Sections: []SectionSpec{{
					ArrayPath:    "items",
					ItemTemplate: "- [{title}]({url})",
				}},
			},
		}
		xmlBody := `<feed xmlns="http://www.w3.org/2005/Atom" xmlns:atom="http://www.w3.org/2005/Atom"><entry><title>Post</title><link rel="alternate" href="https://example.com/1"/></entry></feed>`
		var firstMD string
		for i := 0; i < 30; i++ {
			d, ok := Execute(xmlSpec, Input{Body: xmlBody}, ExecuteOptions{})
			if !ok || d == nil || !strings.Contains(d.Markdown, "https://example.com/1") {
				t.Fatalf("run %d failed to resolve Atom link: %+v", i, d)
			}
			if i == 0 {
				firstMD = d.Markdown
			} else if d.Markdown != firstMD {
				t.Fatalf("nondeterministic XML output on run %d", i)
			}
		}

		// 4.2 ParallelArrays applies Limit AFTER Filter
		paSpec := Spec{
			Source: SourceSpec{Kind: "json"},
			Emit: EmitSpec{
				TitleTemplate: "Parallel",
				Sections: []SectionSpec{{
					ParallelArrays: &ParallelArraysSpec{
						Fields: map[string]string{"name": "names", "active": "active"},
					},
					Filter:       &FilterSpec{RequireField: "active"},
					Limit:        2,
					ItemTemplate: "- {name}",
				}},
			},
		}
		paDoc, ok := Execute(paSpec, Input{Body: `{"names":["Old1","Old2","New"],"active":[false,false,true]}`}, ExecuteOptions{})
		if !ok || paDoc == nil || !strings.Contains(paDoc.Markdown, "- New") {
			t.Fatalf("ParallelArrays sliced to Limit before Filter, dropping valid row: %+v", paDoc)
		}

		// 4.3 GroupBy + ItemTemplate populates Records and Links
		gbSpec := Spec{
			Source: SourceSpec{Kind: "json"},
			Emit: EmitSpec{
				TitleTemplate: "Grouped",
				Sections: []SectionSpec{{
					ArrayPath:       "items",
					GroupBy:         &GroupBySpec{Field: "cat"},
					ItemVars:        map[string]VarSpec{"name": {Paths: []string{"name"}}, "url": {Paths: []string{"url"}}},
					ItemTemplate:    "- {name}",
					CollectLinkVars: []string{"url"},
					RecordFields:    map[string]string{"name": "{name}", "url": "{url}"},
				}},
			},
		}
		gbDoc, ok := Execute(gbSpec, Input{Body: `{"items":[{"cat":"A","name":"Item 1","url":"https://example.com/1"}]}`}, ExecuteOptions{})
		if !ok || gbDoc == nil || len(gbDoc.Records) != 1 || len(gbDoc.Links) != 1 {
			t.Fatalf("GroupBy + ItemTemplate dropped Records/Links: records=%v links=%v", gbDoc.Records, gbDoc.Links)
		}
	})
}
