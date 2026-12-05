package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// PRIMITIVES-RFC P11 line readers: CSV/TSV `delimited` header projection and `text.mode: lines | keyValue`.

func lineReaderRoot(t *testing.T, src SourceSpec, body string) map[string]any {
	t.Helper()
	res, ok := readStage1(Input{Body: body, URL: "https://example.com/f"}, src)
	if !ok || res == nil {
		return nil
	}
	return res.rootObj
}

func readStage1(in Input, src SourceSpec) (*stage1Result, bool) {
	switch src.Kind {
	case "delimited":
		return readDelimitedSource(in, src.Delimited)
	default:
		mode := ""
		var lines *LineReaderSpec
		if src.Text != nil {
			mode, lines = src.Text.Mode, src.Text.Lines
		}
		return readLineSource(strings.TrimPrefix(in.Body, utf8BOM), mode, lines)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDelimitedHeaderProjectionAndWhere(t *testing.T) {
	src := SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{
		HeaderCase: "lower", RequireHeaders: []string{"id", "name"}, MinColumns: 2, StrictQuotes: true, FixedFields: true,
		MaxRows: 2,
		Where:   &ConditionSpec{Field: "id", Op: "matches", Value: "^[0-9]+$"},
	}}
	body := "\xef\xbb\xbfID,Name\n1,alpha\nx,skipped\n2,\"beta, inc\"\n3,gamma\n"
	root := lineReaderRoot(t, src, body)
	if root == nil {
		t.Fatal("reader rejected a valid CSV")
	}
	if got := asJSON(t, root["rows"]); got != `[{"id":"1","name":"alpha"},{"id":"2","name":"beta, inc"}]` {
		t.Fatalf("rows = %s", got)
	}
	if root["matchedRows"] != 3 || root["rowCount"] != 2 || root["partialLastLine"] != false {
		t.Fatalf("counts = matched %v rows %v partial %v", root["matchedRows"], root["rowCount"], root["partialLastLine"])
	}
	if lineReaderRoot(t, src, "id,title\n1,a\n") != nil {
		t.Fatal("requireHeaders must reject a header without name")
	}
	if lineReaderRoot(t, src, "<!doctype html><html><body>id,name</body></html>") != nil {
		t.Fatal("an HTML soft 404 must be rejected")
	}
}

func TestDelimitedStrictQuotesAndFixedFieldsStopAtBadRecord(t *testing.T) {
	src := SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{StrictQuotes: true, FixedFields: true}}
	root := lineReaderRoot(t, src, "a,b\n1,2\n3,4,5\n6,7\n")
	if root == nil || root["matchedRows"] != 1 {
		t.Fatalf("a field-count mismatch must end the read after the kept rows: %v", root)
	}
	if lineReaderRoot(t, src, "a,b\n1,\"x\"y\n") != nil {
		t.Fatal("a malformed first record keeps nothing and must fail closed")
	}
	lazy := SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{}}
	if root := lineReaderRoot(t, lazy, "a,b\n1,x\"y\n"); root == nil || asJSON(t, root["rows"]) != `[{"a":"1","b":"x\"y"}]` {
		t.Fatalf("lazy quotes are the default: %v", root)
	}
}

func TestDelimitedDropPartialLastLine(t *testing.T) {
	src := SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{DropPartialLastLine: true}}
	root := lineReaderRoot(t, src, "a,b\n1,2\n3,4")
	if root == nil || root["rowCount"] != 1 || root["partialLastLine"] != true || root["bodyBytes"] != 11 {
		t.Fatalf("partial last line must be dropped and reported: %v", root)
	}
	keep := SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{}}
	if root := lineReaderRoot(t, keep, "a,b\n1,2\n3,4"); root == nil || root["rowCount"] != 2 {
		t.Fatalf("without dropPartialLastLine the unterminated row is kept: %v", root)
	}
}

func TestDelimitedCommentSkipRowsAndAnyHeaders(t *testing.T) {
	src := SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{
		Sep: ";", Comment: "#", SkipRows: 1, HeaderCase: "lower", RequireAnyHeaders: []string{"number", "title"},
	}}
	root := lineReaderRoot(t, src, "# note\nTitle;Year\nunits;yyyy\nDune;1965\n")
	if root == nil || asJSON(t, root["rows"]) != `[{"title":"Dune","year":"1965"}]` {
		t.Fatalf("comment + skipRows: %v", root)
	}
}

func TestTextLinesSetStickyCommentReject(t *testing.T) {
	src := SourceSpec{Kind: "text", Text: &TextSourceSpec{Mode: "lines", Lines: &LineReaderSpec{
		Set:             []LinePrefixField{{Prefix: "$dokka.format:", Field: "fmt"}},
		Sticky:          []LinePrefixField{{Prefix: "module:", Field: "module"}},
		CommentPrefixes: []string{"$dokka."},
		RejectChars:     "<> ",
		MaxLineBytes:    16,
	}}}
	body := "$dokka.format:html-v1\n$dokka.linkExtension:html\n\norg.a\nmodule:core\norg.b\nnot a package\norg.very.long.package.name\n<x>\n"
	root := lineReaderRoot(t, src, body)
	if root == nil {
		t.Fatal("lines reader rejected the body")
	}
	if got := asJSON(t, root["lines"]); got != `[{"line":4,"text":"org.a"},{"line":6,"module":"core","text":"org.b"}]` {
		t.Fatalf("lines = %s", got)
	}
	if root["fmt"] != "html-v1" || root["rowCount"] != 2 {
		t.Fatalf("set/rowCount = %v %v", root["fmt"], root["rowCount"])
	}
	if lineReaderRoot(t, src, "$dokka.format:x\nmodule:only\n") != nil {
		t.Fatal("a body without content lines must fail")
	}
}

func TestTextLinesMaxLines(t *testing.T) {
	src := SourceSpec{Kind: "text", Text: &TextSourceSpec{Mode: "lines", Lines: &LineReaderSpec{MaxLines: 2}}}
	root := lineReaderRoot(t, src, "a\nb\nc\n")
	if root == nil || root["rowCount"] != 2 || root["linesTruncated"] != true {
		t.Fatalf("maxLines: %v", root)
	}
}

func TestTextKeyValueSkipBlocksAndAllowKeys(t *testing.T) {
	src := SourceSpec{Kind: "text", Text: &TextSourceSpec{Mode: "keyValue", Lines: &LineReaderSpec{
		SkipBlocks: []LineBlockSpec{
			{Start: "-----BEGIN PGP SIGNED MESSAGE-----"},
			{Start: "-----BEGIN PGP SIGNATURE-----", End: "-----END PGP SIGNATURE-----"},
		},
		StripPrefixes:   []string{"- "},
		CommentPrefixes: []string{"#"},
		KeyCase:         "lower",
		AllowKeys:       []string{"contact", "expires"},
	}}}
	body := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n# comment\nContact: mailto:a@example.com\n- Contact: https://example.com/r\nPolicy: https://example.com/p\nExpires:\nExpires: 2027-01-01\n-----BEGIN PGP SIGNATURE-----\nContact: mailto:evil@example.com\n-----END PGP SIGNATURE-----\n"
	root := lineReaderRoot(t, src, body)
	if root == nil {
		t.Fatal("keyValue reader rejected the body")
	}
	if got := asJSON(t, root["fields"]); got != `{"contact":["mailto:a@example.com","https://example.com/r"],"expires":["2027-01-01"]}` {
		t.Fatalf("fields = %s", got)
	}
	if got := asJSON(t, root["keys"]); got != `["contact","expires"]` || root["entryCount"] != 3 {
		t.Fatalf("keys = %s entryCount = %v", got, root["entryCount"])
	}
	if got := asJSON(t, root["entries"]); !strings.Contains(got, `{"key":"expires","keyIndex":1,"line":9,"value":"2027-01-01"}`) {
		t.Fatalf("entries = %s", got)
	}
}

func TestTextKeyValueBlocks(t *testing.T) {
	src := SourceSpec{Kind: "text", Text: &TextSourceSpec{Mode: "keyValue", Lines: &LineReaderSpec{
		Sep: "=", Blocks: "blank", NewBlockOnRepeat: []string{"name"},
	}}}
	root := lineReaderRoot(t, src, "name=A\nurl=a\nname=B\n\n\nname=C\nurl=\n")
	if root == nil {
		t.Fatal("keyValue blocks rejected the body")
	}
	if got := asJSON(t, root["blocks"]); got != `[{"name":"A","url":"a"},{"name":"B"},{"name":"C"}]` || root["blockCount"] != 3 {
		t.Fatalf("blocks = %s (%v)", got, root["blockCount"])
	}
}

func TestPaginationTruncatedVarAndRecordLimit(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{DropPartialLastLine: true}},
		Guard:  &GuardSpec{RejectAnyProbe: []string{"cf-turnstile"}},
		Vars: map[string]VarSpec{
			"cut": {Paths: []string{"partialLastLine"}, Steps: []StepSpec{{Op: "regex", Pattern: "^true$"}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "T",
			Sections: []SectionSpec{{
				ArrayPath: "rows", Limit: 3, RecordLimit: 2,
				Columns:      []TableColumnSpec{{Header: "A", Template: "{a}"}},
				RecordFields: map[string]string{"a": "{a}"},
			}},
			Pagination: &PaginationSpec{TotalVar: "matchedRows", TruncatedVar: "cut"},
		},
	}
	doc, ok := Execute(spec, Input{Body: "a\n1\n2\n3\n4", URL: "https://example.com/f.csv"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed")
	}
	if len(doc.Records) != 2 || strings.Count(doc.Markdown, "\n| ") != 5 {
		t.Fatalf("recordLimit: %d records, markdown %q", len(doc.Records), doc.Markdown)
	}
	if doc.Total == nil || *doc.Total != 3 || doc.Truncated == nil || !*doc.Truncated {
		t.Fatalf("truncatedVar: total %v truncated %v", doc.Total, doc.Truncated)
	}
	doc, ok = Execute(spec, Input{Body: "a\n1\n2\n", URL: "https://example.com/f.csv"}, ExecuteOptions{})
	if !ok || doc.Truncated == nil || *doc.Truncated {
		t.Fatalf("a terminated body within the limit is not truncated: %+v", doc)
	}
	if _, ok := Execute(spec, Input{Body: "a\ncf-turnstile\n", URL: "https://example.com/f.csv"}, ExecuteOptions{}); ok {
		t.Fatal("rejectAnyProbe must reject a body containing a needle")
	}
}
