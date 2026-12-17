package dsl

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// autoColumnsSpec builds a one-section spec over `rows` with the given autoColumns JSON.
func autoColumnsSpec(t *testing.T, autoColumns string, extra string) Spec {
	t.Helper()
	raw := `{
		"source": {"kind": "json"},
		"emit": {
			"titleTemplate": "T",
			"sections": [{"heading": "Rows ({shownCount} of {count})", "arrayPath": "rows", "autoColumns": ` + autoColumns + extra + `}]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	if msg := ValidateSectionAutoColumns(spec.Emit.Sections[0]); msg != "" {
		t.Fatalf("spec rejected: %s", msg)
	}
	return spec
}

func runAutoColumns(t *testing.T, spec Spec, body string) *Document {
	t.Helper()
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute rejected %s", body)
	}
	return doc
}

func TestAutoColumnsKeySources(t *testing.T) {
	body := `{
		"meta": {"labels": {"b": "Bee", "a": "Ay", "z": "Zed"}},
		"rows": [
			{"c": 3, "b": "two", "a": "one", ":@computed": "x"},
			{"d": "four", "a": "uno"},
			{"e": "five"}
		]
	}`
	cases := []struct {
		name, ac string
		want     string
	}{
		{
			name: "firstRowKeys sorted",
			ac:   `{"from": "firstRowKeys"}`,
			want: "## Rows (3 of 3)\n\n| :@computed | a | b | c |\n| --- | --- | --- | --- |\n| x | one | two | 3 |\n| - | uno | - | - |\n| - | - | - | - |",
		},
		{
			name: "union of the first two rows, exclude prefix",
			ac:   `{"from": "unionKeysFirstN", "firstN": 2, "exclude": {"prefixes": [":@"]}}`,
			want: "## Rows (3 of 3)\n\n| a | b | c | d |\n| --- | --- | --- | --- |\n| one | two | 3 | - |\n| uno | - | - | four |\n| - | - | - | - |",
		},
		{
			name: "labels map keys present in the first row, labelled headers",
			ac:   `{"from": "labels", "labelsPath": "meta.labels"}`,
			want: "## Rows (3 of 3)\n\n| Ay | Bee |\n| --- | --- |\n| one | two |\n| uno | - |\n| - | - |",
		},
		{
			name: "pinFirst, exclude keys and maxCols",
			ac:   `{"from": "firstRowKeys", "pinFirst": ["c", "missing"], "exclude": {"keys": ["b"]}, "maxCols": 2, "emptyValue": ""}`,
			want: "## Rows (3 of 3)\n\n| c | :@computed |\n| --- | --- |\n| 3 | x |\n|  |  |\n|  |  |",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := runAutoColumns(t, autoColumnsSpec(t, tc.ac, ""), body)
			if !strings.Contains(doc.Markdown, tc.want) {
				t.Fatalf("markdown:\n%s\nwant:\n%s", doc.Markdown, tc.want)
			}
		})
	}
}

func TestAutoColumnsFallbackAndHeaders(t *testing.T) {
	// The labels map labels no key of the first row, so the firstRowKeys fallback picks the columns; the
	// labels map still names the headers it covers. Labels are plain text, cut to headerMaxChars, bracket-escaped.
	body := `{"labels": {"x": "<b>[X]</b> &amp; more"}, "rows": [{"y": "unlabelled", "x": "<i>[link](https://evil.example/)</i>"}]}`
	ac := `{"from": "labels", "labelsPath": "labels", "fallback": {"from": "firstRowKeys"}, "headerMaxChars": 7, "cellMaxChars": 40}`
	doc := runAutoColumns(t, autoColumnsSpec(t, ac, ""), `{"labels": {"q": "Q"}, "rows": [{"x": 1}]}`)
	if !strings.Contains(doc.Markdown, "| x |\n| --- |\n| 1 |") {
		t.Fatalf("fallback not used:\n%s", doc.Markdown)
	}
	doc = runAutoColumns(t, autoColumnsSpec(t, ac, ""), body)
	if !strings.Contains(doc.Markdown, `| \[X\] & m |`) || strings.Contains(doc.Markdown, "unlabelled") {
		t.Fatalf("label header not plain/truncated/escaped:\n%s", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "](https://evil.example/)") {
		t.Fatalf("cell kept a Markdown link:\n%s", doc.Markdown)
	}
}

func TestAutoColumnsRecords(t *testing.T) {
	body := `{"rows": [{"b": "two", "a": "one", ":@x": "hidden", "c": "", "d": "four", "e": "five"}]}`
	cases := []struct {
		name, ac string
		want     map[string]any
	}{
		{
			name: "columns",
			ac:   `{"from": "firstRowKeys", "maxCols": 2, "records": {"keys": "columns"}}`,
			want: map[string]any{":@x": "hidden", "a": "one"},
		},
		{
			name: "row keys after exclude, maxFields non-empty",
			ac:   `{"from": "firstRowKeys", "exclude": {"prefixes": [":@"]}, "maxCols": 1, "records": {"keys": "row", "maxFields": 3, "maxChars": 2}}`,
			want: map[string]any{"a": "on", "b": "tw", "d": "fo"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := runAutoColumns(t, autoColumnsSpec(t, tc.ac, ""), body)
			if len(doc.Records) != 1 || !reflect.DeepEqual(doc.Records[0], tc.want) {
				t.Fatalf("records %#v, want %#v", doc.Records, tc.want)
			}
		})
	}
	// Auto fields win over recordFields of the same name.
	spec := autoColumnsSpec(t, `{"from": "firstRowKeys", "maxCols": 1, "records": {}}`, `, "recordFields": {"source": "s", ":@x": "fixed"}`)
	doc := runAutoColumns(t, spec, body)
	if want := (map[string]any{"source": "s", ":@x": "hidden"}); len(doc.Records) != 1 || !reflect.DeepEqual(doc.Records[0], want) {
		t.Fatalf("records %#v, want %#v", doc.Records, want)
	}
}

func TestAutoColumnsRejectsAndSkips(t *testing.T) {
	cases := []struct {
		name, body string
		fail       bool
	}{
		{"no rows", `{"rows": []}`, true},
		{"rows with no keys", `{"rows": [{}, {}]}`, true},
		{"non-object rows only", `{"rows": [1, "x", null]}`, true},
		{"missing array", `{"other": 1}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := autoColumnsSpec(t, `{"from": "unionKeysFirstN"}`, `, "failIfEmptyRows": true`)
			if _, ok := Execute(spec, Input{Body: tc.body, URL: "https://example.com/"}, ExecuteOptions{}); ok == tc.fail {
				t.Fatalf("ok=%v, want %v", ok, !tc.fail)
			}
			// Without failIfEmptyRows the section is skipped, the document still renders.
			spec = autoColumnsSpec(t, `{"from": "unionKeysFirstN"}`, "")
			doc, ok := Execute(spec, Input{Body: tc.body, URL: "https://example.com/"}, ExecuteOptions{})
			if !ok || strings.Contains(doc.Markdown, "## Rows") {
				t.Fatalf("section not skipped: ok=%v", ok)
			}
		})
	}
}

func TestAutoColumnsBoundedOnWideRows(t *testing.T) {
	// 2000 keys per row and 60 rows: unionKeysFirstN reads at most firstN rows and MaxAutoColumnsRowKeys keys a
	// row; maxCols caps the table at MaxAutoColumns.
	var sb strings.Builder
	sb.WriteString(`{"rows": [`)
	for r := 0; r < 60; r++ {
		if r > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('{')
		for k := 0; k < 2000; k++ {
			if k > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `"k%d_%04d": %d`, r, k, k)
		}
		sb.WriteByte('}')
	}
	sb.WriteString(`]}`)
	spec := autoColumnsSpec(t, `{"from": "unionKeysFirstN", "firstN": 50, "maxCols": 32, "records": {"keys": "row"}}`, `, "limit": 3`)
	doc := runAutoColumns(t, spec, sb.String())
	header := strings.SplitN(strings.SplitN(doc.Markdown, "## Rows", 2)[1], "\n", 4)[2]
	if got := strings.Count(header, "|") - 1; got != MaxAutoColumns {
		t.Fatalf("got %d columns, want %d", got, MaxAutoColumns)
	}
	for _, rec := range doc.Records {
		if len(rec) > MaxAutoColumnsRecordFields {
			t.Fatalf("record has %d fields, cap %d", len(rec), MaxAutoColumnsRecordFields)
		}
	}
	rows := []map[string]any{{}}
	for k := 0; k < 2000; k++ {
		rows[0][fmt.Sprintf("k%04d", k)] = 1
	}
	if got := len(resolveAutoColumnKeys(AutoColumnsKeySource{From: AutoColumnsFromFirstRowKeys}, rows, nil, nil)); got != MaxAutoColumnsRowKeys {
		t.Fatalf("firstRowKeys kept %d keys, want %d", got, MaxAutoColumnsRowKeys)
	}
}

func TestPaginationReturnedVar(t *testing.T) {
	raw := `{
		"source": {"kind": "json"},
		"vars": {"one": {"literal": "1"}, "bad": {"literal": "x"}},
		"emit": {"titleTemplate": "T", "bullets": [{"label": "R", "template": "{_returned} of {_total}"}],
			"pagination": {"defaultTotal": 1, "returnedVar": "%s"}}
	}`
	for _, tc := range []struct{ v, want string }{{"one", "1 of 1"}, {"bad", "0 of 1"}} {
		var spec Spec
		if err := json.Unmarshal([]byte(fmt.Sprintf(raw, tc.v)), &spec); err != nil {
			t.Fatal(err)
		}
		doc := runAutoColumns(t, spec, `{"x": 1}`)
		if !strings.Contains(doc.Markdown, "**R**: "+tc.want) {
			t.Fatalf("returnedVar %s: markdown\n%s\nwant %q", tc.v, doc.Markdown, tc.want)
		}
	}
}
