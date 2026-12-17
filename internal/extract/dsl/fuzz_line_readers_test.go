package dsl

import (
	"strings"
	"testing"
)

// fuzzLineReaderSpecs exercise every PRIMITIVES-RFC P11 reader option: CSV header projection with `where`,
// partial-line dropping and strict quotes; `text.mode: lines` with set/sticky/reject; `keyValue` with PGP skip
// blocks, allow-listed keys and blank-line blocks.
var fuzzLineReaderSpecs = []Spec{
	{
		DSL: Version2,
		Source: SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{
			HeaderCase: "lower", RequireAnyHeaders: []string{"id", "title"}, MinColumns: 2, StrictQuotes: true,
			FixedFields: true, DropPartialLastLine: true, Comment: "#", SkipRows: 1,
			Where: &ConditionSpec{Any: []ConditionSpec{{Field: "id", Op: "truthy"}, {Field: "title", Op: "matches", Value: "^[A-Za-z]"}}},
		}},
		Vars: map[string]VarSpec{
			"cut": {Paths: []string{"partialLastLine"}, Steps: []StepSpec{{Op: "regex", Pattern: "^true$"}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "CSV",
			Bullets:       []BulletSpec{{Label: "Matched", Template: "{matchedRows}"}},
			Sections: []SectionSpec{{
				ArrayPath: "rows", Limit: 30, RecordLimit: 10,
				Columns:      []TableColumnSpec{{Header: "ID", Template: "{id}", Code: true}, {Header: "Title", Paths: []string{"title"}}},
				RecordFields: map[string]string{"id": "{id}", "title": "{title}"},
			}},
			Pagination: &PaginationSpec{TotalVar: "matchedRows", TruncatedVar: "cut", CursorMode: "offset"},
		},
	},
	{
		DSL: Version2,
		Source: SourceSpec{Kind: "text", Text: &TextSourceSpec{Mode: "lines", Lines: &LineReaderSpec{
			Set:             []LinePrefixField{{Prefix: "$dokka.format:", Field: "fmt"}},
			Sticky:          []LinePrefixField{{Prefix: "module:", Field: "module"}},
			CommentPrefixes: []string{"$dokka.", "#"},
			RejectChars:     "<>{} \t",
			MaxLineBytes:    256,
			MaxLines:        400,
		}}},
		Guard: &GuardSpec{RejectAnyProbe: []string{"<html"}},
		Emit: EmitSpec{
			TitleTemplate: "Lines {fmt}",
			Sections: []SectionSpec{{
				ArrayPath: "lines", Limit: 25,
				Columns:      []TableColumnSpec{{Header: "Module", Paths: []string{"module"}}, {Header: "Line", Paths: []string{"text"}}},
				RecordFields: map[string]string{"text": "{text}"},
			}},
			Pagination: &PaginationSpec{TotalVar: "rowCount"},
		},
	},
	{
		DSL: Version2,
		Source: SourceSpec{Kind: "text", Text: &TextSourceSpec{Mode: "keyValue", Lines: &LineReaderSpec{
			SkipBlocks: []LineBlockSpec{
				{Start: "-----BEGIN PGP SIGNED MESSAGE-----"},
				{Start: "-----BEGIN PGP SIGNATURE-----", End: "-----END PGP SIGNATURE-----"},
			},
			StripPrefixes:    []string{"- "},
			CommentPrefixes:  []string{"#"},
			KeyCase:          "lower",
			AllowKeys:        []string{"contact", "expires", "location-name", "mrf-url"},
			Blocks:           "blank",
			NewBlockOnRepeat: []string{"location-name"},
		}}},
		Emit: EmitSpec{
			TitleTemplate: "KV",
			Sections: []SectionSpec{
				{ArrayPath: "entries", Sort: []SortKeySpec{{Field: "keyIndex", Type: "num"}}, ItemTemplate: "**{key}**: {value}"},
				{ArrayPath: "blocks", Columns: []TableColumnSpec{{Header: "Loc", Paths: []string{"location-name"}}}},
			},
			RecordTypes: map[string]RecordTypeSpec{"contacts": {Type: "array", Path: "fields.contact"}},
		},
	},
}

func FuzzDSLLineReaders(f *testing.F) {
	fuzzSeedCorpus(f,
		"ID,Title\nunits,text\n1,Alpha\n2,\"Beta, inc\"\n# skipped\n3,Gam",
		"id,title\n\"bad\"quote,x\n",
		"id,title\n1,a,extra\n2,b\n",
		"$dokka.format:html-v1\nmodule:core\norg.a\n<html>\norg.b c\n"+strings.Repeat("p.q\n", 600),
		"-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\nContact: mailto:a@b.c\n- Expires: 2027-01-01\n-----BEGIN PGP SIGNATURE-----\nContact: x\n",
		"location-name: A\nmrf-url: https://h.example/a.json\nlocation-name: B\n\n\nlocation-name: C\n",
		"\xef\xbb\xbfkey: value\r\n:no-key\r\nkey:\r\n",
		strings.Repeat("a: b\n", 3000),
	)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		for i, spec := range fuzzLineReaderSpecs {
			assertFuzzedDocInvariants(t, "lineReaders#"+string(rune('0'+i)), spec, Input{Body: body, URL: "https://data.example.com/f.txt"})
		}
	})
}
