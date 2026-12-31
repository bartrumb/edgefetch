package dsl

import (
	"encoding/csv"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestBoundedCSVMatchesEncodingCSV(t *testing.T) {
	cases := []struct {
		name  string
		input string
		comma rune
		comm  rune
		fixed bool
		lazy  bool
	}{
		{"basic", "a,b,c\n1,2,3\n4,5,6\n", ',', 0, false, false},
		{"crlf and trailing comma", "a,b,\r\n1,2,3\r\n\r\n4,\"x\",", ',', 0, false, false},
		{"quoted multiline and escapes", "h1,h2\n\"a,b\",\"line1\r\nline2\"\n\"q\"\"x\",\"end\"\n", ',', 0, true, false},
		{"comments and blank lines", "# note\n\na;b\n# skip\n1;2\n", ';', '#', false, false},
		{"lazy quotes", "a,b\n1,x\"y\n\"z\"w,2\n", ',', 0, false, true},
		{"strict bare quote error", "a,b\n1,x\"y\n", ',', 0, false, false},
		{"strict bad close quote error", "a,b\n\"x\"y,2\n", ',', 0, false, false},
		{"unclosed quote lazy", "a,b\n\"unclosed,2", ',', 0, false, true},
		{"unclosed quote strict", "a,b\n\"unclosed,2", ',', 0, false, false},
		{"fixed field mismatch", "a,b\n1,2\n3,4,5\n", ',', 0, true, false},
		{"no trailing newline", "a,b\n1,2", ',', 0, false, false},
		{"utf8 fields", "café,naïve\nα,β", ',', 0, false, false},
	}

	readAllStd := func(input string, comma, comm rune, fixed, lazy bool) ([][]string, error) {
		r := csv.NewReader(strings.NewReader(input))
		r.Comma = comma
		r.Comment = comm
		r.LazyQuotes = lazy
		if fixed {
			r.FieldsPerRecord = 0
		} else {
			r.FieldsPerRecord = -1
		}
		var out [][]string
		for {
			rec, err := r.Read()
			if err == io.EOF {
				return out, nil
			}
			if err != nil {
				return out, err
			}
			out = append(out, rec)
		}
	}

	readAllBounded := func(input string, comma, comm rune, fixed, lazy bool) ([][]string, error) {
		mode := CSVQuotesStrict
		if lazy {
			mode = CSVQuotesLazy
		}
		r := NewBoundedCSVReader(input, BoundedCSVOptions{
			Comma:       comma,
			Comment:     comm,
			QuoteMode:   mode,
			FixedFields: fixed,
		})
		var out [][]string
		for {
			rec, err := r.Read()
			if err == io.EOF {
				return out, nil
			}
			if err != nil {
				return out, err
			}
			out = append(out, rec)
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantRows, wantErr := readAllStd(tc.input, tc.comma, tc.comm, tc.fixed, tc.lazy)
			gotRows, gotErr := readAllBounded(tc.input, tc.comma, tc.comm, tc.fixed, tc.lazy)
			if (wantErr == nil) != (gotErr == nil) {
				t.Fatalf("error mismatch: got=%v want=%v (gotRows=%v wantRows=%v)", gotErr, wantErr, gotRows, wantRows)
			}
			if !reflect.DeepEqual(gotRows, wantRows) {
				t.Fatalf("rows mismatch:\n got=%#v\nwant=%#v", gotRows, wantRows)
			}
		})
	}
}

func TestBoundedCSVWideDelimiterRowMemory(t *testing.T) {
	raw := "a" + strings.Repeat(",", 256<<10)
	for _, tc := range []struct {
		name string
		fn   func()
	}{
		{"quoted", func() {
			r := NewBoundedCSVReader(raw, BoundedCSVOptions{Comma: ',', QuoteMode: CSVQuotesLazy, MaxKeepCols: MaxDelimitedCols + 1})
			cells, total, hasContent, err := r.NextRow(true)
			if err != nil || !hasContent || len(cells) != MaxDelimitedCols+1 || total != (256<<10)+1 {
				t.Fatalf("unexpected quoted result: len=%d total=%d has=%v err=%v", len(cells), total, hasContent, err)
			}
		}},
		{"unquoted", func() {
			r := NewBoundedCSVReader(raw, BoundedCSVOptions{Comma: ',', QuoteMode: CSVQuotesNone, MaxKeepCols: MaxDelimitedCols + 1})
			cells, total, hasContent, err := r.NextRow(true)
			if err != nil || !hasContent || len(cells) != MaxDelimitedCols+1 || total != (256<<10)+1 {
				t.Fatalf("unexpected unquoted result: len=%d total=%d has=%v err=%v", len(cells), total, hasContent, err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GC()
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			tc.fn()
			runtime.ReadMemStats(&m1)
			alloc := m1.TotalAlloc - m0.TotalAlloc
			if alloc > 256<<10 {
				t.Fatalf("expected <= 256 KiB allocated for wide delimiter row, got %d bytes", alloc)
			}
		})
	}
}

func TestDelimitedReaderBoundsAndFixedFields(t *testing.T) {
	wide := "h1,h2\n" + strings.Repeat(",", 256<<10) + "\n"
	for _, disableQuotes := range []bool{false, true} {
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		_, _ = readDelimitedSource(Input{Body: wide, URL: "https://example.com/w.csv"}, &DelimitedSpec{
			Sep:           ",",
			DisableQuotes: disableQuotes,
			FixedFields:   true,
		})
		runtime.ReadMemStats(&m1)
		if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 512<<10 {
			t.Fatalf("disableQuotes=%v allocated %d bytes (>512 KiB)", disableQuotes, alloc)
		}
	}

	// FixedFields still rejects a mismatch past MaxDelimitedCols.
	row70 := strings.Repeat("x,", 69) + "x"
	row71 := strings.Repeat("x,", 70) + "x"
	res, ok := readDelimitedSource(Input{Body: row70 + "\n" + row70 + "\n" + row71 + "\n", URL: "https://example.com/f.csv"}, &DelimitedSpec{
		Sep:         ",",
		FixedFields: true,
	})
	if !ok || res.rootObj["matchedRows"] != 1 {
		t.Fatalf("expected FixedFields to stop after 1 matching data row, got ok=%v root=%v", ok, res.rootObj)
	}
}
