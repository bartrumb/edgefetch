package artifactsearch

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// cutBlocks splits doc at random rune boundaries.
func cutBlocks(r *rand.Rand, doc string, size int) []string {
	var out []string
	for len(doc) > 0 {
		n := min(len(doc), 1+r.Intn(2*size))
		for n < len(doc) && !utf8.RuneStart(doc[n]) {
			n++
		}
		out, doc = append(out, doc[:n]), doc[n:]
	}
	return out
}

// searchBlocks pages through a block set the way both hubs do, starting each call at the block its cursor points into.
func searchBlocks(t *testing.T, blocks []string, args map[string]any, u16 bool, maxBytes int) (matches []Match, last *Result, fed []int) {
	t.Helper()
	cursor := ""
	for page := 0; ; page++ {
		if page > 5000 {
			t.Fatalf("no progress (%v)", args)
		}
		a := map[string]any{}
		for k, v := range args {
			a[k] = v
		}
		if cursor != "" {
			a["cursor"] = cursor
		}
		q := mustQuery(t, a)
		units := (&Scanner{UTF16: u16}).units
		first, off, line := 0, 0, 1
		for first < len(blocks)-1 && off+units([]byte(blocks[first])) <= q.StartOffset() {
			off += units([]byte(blocks[first]))
			line += strings.Count(blocks[first], "\n")
			first++
		}
		s := NewPartialScanner(q, u16, off, line, maxBytes)
		n := 0
		for i := first; i < len(blocks) && !s.Done(); i++ {
			if err := s.Feed(blocks[i], i == len(blocks)-1); err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(s)
			s, _ = LoadScanner(b)
			n++
		}
		fed = append(fed, n)
		res, err := s.Finish("id", "raw", 0, testCap, nil)
		if err != nil {
			t.Fatalf("%v: %v", a, err)
		}
		matches, last = append(matches, res.Matches...), res
		if res.NextCursor == nil {
			return matches, last, fed
		}
		cursor = *res.NextCursor
	}
}

func TestPartialSearchesAddUpToTheWholeDocument(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	var arr, nd, text strings.Builder
	for i := 0; i < 80; i++ {
		rec := fmt.Sprintf(`{"id":%d,"items":[{"id":1}],"s":"%s \\\" {[ 価😀"}`, i%7, strings.Repeat("x", r.Intn(60)))
		if i > 0 {
			arr.WriteString(",\n")
		}
		arr.WriteString(rec)
		nd.WriteString(rec + "\n")
		fmt.Fprintf(&text, "line %d 😀 needle-%d 価格 needle\r\n", i, i%5)
	}
	docs := map[string]string{
		"array":     "[" + arr.String() + "]",
		"ndjson":    nd.String(),
		"container": `{"meta":{"items":[1,2],"k":"` + strings.Repeat("y", 900) + `"},"note":"items","data":[],"items":[` + arr.String() + `],"z":[{"id":3}]}`,
		"broken":    nd.String()[:2000] + "\n" + nd.String(),
	}
	type tc struct {
		doc  string
		args map[string]any
	}
	var cases []tc
	for _, d := range docs {
		cases = append(cases, tc{d, map[string]any{"filter": "id=3", "limit": 4}}, tc{d, map[string]any{"filter": "id=99"}})
	}
	cases = append(cases,
		tc{text.String(), map[string]any{"text": "NEEDLE", "limit": 7, "context": 9}},
		tc{text.String(), map[string]any{"text": "needle\r\nline 2", "limit": 3, "context": 0}},
		tc{text.String(), map[string]any{"pattern": `\bneedle-[03]\b.*$`, "limit": 5}},
		tc{strings.ReplaceAll(text.String(), "\n", " "), map[string]any{"pattern": `needle-\d`, "limit": 50}},
		tc{text.String(), map[string]any{"text": "absent"}},
	)
	for i, c := range cases {
		for _, u16 := range []bool{false, true} {
			for _, size := range []int{5, 60, 1500} {
				all := map[string]any{"limit": 100}
				for k, v := range c.args {
					if k != "limit" {
						all[k] = v
					}
				}
				var want []Match
				cur := ""
				var whole *Result
				for {
					if cur != "" {
						all["cursor"] = cur
					}
					whole = run(t, c.doc, all, u16)
					want = append(want, whole.Matches...)
					if whole.NextCursor == nil {
						break
					}
					cur = *whole.NextCursor
				}
				got, last, _ := searchBlocks(t, cutBlocks(r, c.doc, size), c.args, u16, 1+r.Intn(4000))
				if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
					t.Fatalf("case %d u16=%v size=%d: %d matches, want %d", i, u16, size, len(got), len(want))
				}
				if last.TotalMatches != whole.TotalMatches || !last.TotalMatchesComplete || !reflect.DeepEqual(last.TotalRecords, whole.TotalRecords) || last.SkippedRecords != whole.SkippedRecords {
					t.Fatalf("case %d: totals %+v, want %+v", i, last, whole)
				}
			}
		}
	}
}

// A cursor deep in the document must not read the blocks before it.
func TestPartialSearchStartsAtTheCursorBlock(t *testing.T) {
	line := strings.Repeat("a", 999) + "\n"
	rec := `{"id":2,"s":"` + strings.Repeat("a", 984) + `"}` + "\n"
	for _, c := range []struct {
		unit string
		args map[string]any
	}{{line, map[string]any{"text": "zzz"}}, {line, map[string]any{"pattern": "z+"}}, {rec, map[string]any{"filter": "id=1"}}} {
		var blocks []string
		for i := 0; i < 40; i++ {
			blocks = append(blocks, strings.Repeat(c.unit, 10))
		}
		_, last, fed := searchBlocks(t, blocks, c.args, true, 5*len(blocks[0]))
		total := 0
		for _, n := range fed {
			if total += n; n > 7 {
				t.Fatalf("%v: one call read %d blocks", c.args, n)
			}
		}
		if total > 60 || len(fed) < 7 || last.TotalMatches != 0 {
			t.Fatalf("%v: calls %v", c.args, fed)
		}
	}
}

func TestForgedFilterCursorIsRejectedOrHarmless(t *testing.T) {
	q := mustQuery(t, map[string]any{"filter": "id=1"})
	for _, tok := range []string{"a", "a~0~1~0~0~0~", "x~0~1~0~0~0~~", "a~99~1~0~0~0~~", "a~0~-1~0~0~0~~", "o~0~1~0~0~99~~", "a~0~1~0~0~0~!~"} {
		if _, err := ParseQuery(map[string]any{"filter": "id=1", "cursor": q.cursorAt(5, 0, 0, tok)}, "scope"); err == nil {
			t.Errorf("token %q accepted", tok)
		}
	}
	if _, err := ParseQuery(map[string]any{"text": "a", "cursor": mustQuery(t, map[string]any{"text": "a"}).cursorAt(5, 0, 0, "a~0~1~0~0~0~~")}, "scope"); err == nil {
		t.Error("token accepted on a text cursor")
	}
	fq, err := ParseQuery(map[string]any{"filter": "id=1", "cursor": q.cursorAt(3, 0, 0, "l~0~2000000000~0~0~0~~")}, "scope")
	if err != nil {
		t.Fatal(err)
	}
	s := NewPartialScanner(fq, true, 0, 1, 100)
	if err := s.Feed(strings.Repeat(`{"id":1}}]`, 50), true); err != nil {
		t.Fatal(err)
	}
}

// A large object whose record array comes late is suspended inside nested values and long strings before any record.
func TestPartialSearchResumesBeforeTheRecordArray(t *testing.T) {
	junk := strings.Repeat(`{"k\\\"":"[{ items","items":[{"id":1}]},`, 15_000)
	doc := `{"meta":[` + junk + `0],"note":"` + strings.Repeat(`a\\\"`, 125_000) + `","items":[{"id":1,"a":[1]},{"id":2},{"id":1}],"tail":1}`
	want := run(t, doc, map[string]any{"filter": "id=1"}, true)
	if len(want.Matches) != 2 {
		t.Fatalf("whole document: %d matches", len(want.Matches))
	}
	got, last, fed := searchBlocks(t, cutBlocks(rand.New(rand.NewSource(3)), doc, 15_000), map[string]any{"filter": "id=1"}, true, 20_000)
	if !reflect.DeepEqual(got, want.Matches) || len(fed) < 5 || *last.TotalRecords != *want.TotalRecords {
		t.Fatalf("got %d matches in %d calls, records %d", len(got), len(fed), *last.TotalRecords)
	}
}

func TestPartialSearchWithOffsetRespectsByteCapAndMatchesWholeDoc(t *testing.T) {
	// 1. High offset with zero matches must still suspend at maxBytes per call instead of reading all 40 blocks.
	var emptyBlocks []string
	for i := 0; i < 40; i++ {
		emptyBlocks = append(emptyBlocks, strings.Repeat("filler line without hit\n", 10))
	}
	gotEmpty, lastEmpty, fedEmpty := searchBlocks(t, emptyBlocks, map[string]any{"text": "absent", "offset": 50, "limit": 5}, true, 3*len(emptyBlocks[0]))
	if len(gotEmpty) != 0 || lastEmpty.TotalMatches != 0 || !lastEmpty.TotalMatchesComplete {
		t.Fatalf("empty offset search: got=%d total=%d complete=%v", len(gotEmpty), lastEmpty.TotalMatches, lastEmpty.TotalMatchesComplete)
	}
	if len(fedEmpty) < 8 || fedEmpty[0] > 5 {
		t.Fatalf("offset must not bypass per-call byte cap: fed=%v", fedEmpty)
	}

	// 2. Multi-block text & JSON filter docs with offset > matches per batch must carry remaining skip across cursors.
	var textDoc, ndDoc strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&textDoc, "row %02d padding text alpha beta gamma needle-%d tail\n", i, i%4)
		fmt.Fprintf(&ndDoc, `{"id":%d,"pad":"%s"}`+"\n", i%3, strings.Repeat("x", 40))
	}
	r := rand.New(rand.NewSource(19))
	for _, tc := range []struct {
		name string
		doc  string
		args map[string]any
		skip int
	}{
		{"text", textDoc.String(), map[string]any{"query": "needle", "limit": 3, "offset": 7, "context": 6}, 7},
		{"filter", ndDoc.String(), map[string]any{"filter": "id=1", "limit": 2, "offset": 4}, 4},
	} {
		for _, u16 := range []bool{false, true} {
			allArgs := map[string]any{"limit": 100}
			for k, v := range tc.args {
				if k != "limit" && k != "offset" {
					allArgs[k] = v
				}
			}
			whole := run(t, tc.doc, allArgs, u16)
			if len(whole.Matches) <= tc.skip {
				t.Fatalf("%s: expected >%d matches, got %d", tc.name, tc.skip, len(whole.Matches))
			}
			blocks := cutBlocks(r, tc.doc, 65)
			got, last, fed := searchBlocks(t, blocks, tc.args, u16, 120)
			want := whole.Matches[tc.skip:]
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s u16=%v: got %d matches, want %d\ngot=%+v\nwant=%+v", tc.name, u16, len(got), len(want), got, want)
			}
			if last.TotalMatches != whole.TotalMatches || !last.TotalMatchesComplete {
				t.Fatalf("%s u16=%v: totalMatches=%d complete=%v, want %d true", tc.name, u16, last.TotalMatches, last.TotalMatchesComplete, whole.TotalMatches)
			}
			if len(fed) < 3 {
				t.Fatalf("%s u16=%v: expected multiple bounded calls, got fed=%v", tc.name, u16, fed)
			}
		}
	}
}
