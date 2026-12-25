package artifactsearch

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"
	"unicode/utf16"
)

const testCap = 40_000

func mustQuery(t testing.TB, args map[string]any) *Query {
	t.Helper()
	q, err := ParseQuery(args, "scope")
	if err != nil {
		t.Fatalf("ParseQuery(%v): %v", args, err)
	}
	return q
}

func run(t testing.TB, doc string, args map[string]any, u16 bool) *Result {
	t.Helper()
	res, err := Run(mustQuery(t, args), u16, doc, "id", "raw", testCap, nil)
	if err != nil {
		t.Fatalf("Run(%v): %v", args, err)
	}
	return res
}

// runChunks feeds the pieces through a JSON round trip of the state, as the Worker does.
func runChunks(t testing.TB, q *Query, u16 bool, total int, pieces ...string) *Result {
	t.Helper()
	s := NewScanner(q, u16)
	for i, p := range pieces {
		if err := s.Feed(p, i == len(pieces)-1); err != nil {
			t.Fatal(err)
		}
		b, mErr := json.Marshal(s)
		if mErr != nil {
			t.Fatal(mErr)
		}
		var lErr error
		if s, lErr = LoadScanner(b); lErr != nil {
			t.Fatal(lErr)
		}
	}
	res, err := s.Finish("id", "raw", total, testCap, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func sliceUnits(doc string, u16 bool, off, n int) string {
	if !u16 {
		return doc[off : off+n]
	}
	return string(utf16.Decode(utf16.Encode([]rune(doc))[off : off+n]))
}

// checkOffsets proves offset/textOffset work as read_artifact offsets and line is the 1-based line of the match.
func checkOffsets(t *testing.T, doc string, u16 bool, res *Result) {
	t.Helper()
	for _, m := range res.Matches {
		if !m.TextTruncated {
			textLen := len(m.Text)
			if u16 {
				textLen = len(utf16.Encode([]rune(m.Text)))
			}
			if got := sliceUnits(doc, u16, m.TextOffset, textLen); got != m.Text {
				t.Fatalf("text at textOffset %d = %q, want %q", m.TextOffset, got, m.Text)
			}
		}
		if m.TextOffset > m.Offset {
			t.Fatalf("textOffset %d after offset %d", m.TextOffset, m.Offset)
		}
		if want := 1 + strings.Count(sliceUnits(doc, u16, 0, m.Offset), "\n"); m.Line != want {
			t.Fatalf("line = %d, want %d (offset %d)", m.Line, want, m.Offset)
		}
	}
}

func TestEverySplitGivesTheSameResult(t *testing.T) {
	mixed := "alpha 😀 Beta\r\n価格: 1,200円 beta\n\n😀😀 BETA betabeta\nδοκιμή ΔΟΚΙΜΉ end beta"
	ndjson := `{"id":1,"name":"a 😀","items":[{"id":9}]}` + "\n" + `{"id":2,"name":"价格"}` + "\n\n" + `{"id":3,"name":"a}\"{"}`
	container := `{"meta":{"items":[{"id":7}]},"data":[],"items":[{"id":1,"t":"x😀"},{"id":2,"t":"]}"},{"id":1,"t":"y"}],"z":1}`
	cases := []struct {
		name, doc string
		args      map[string]any
		want      int
	}{
		{"text", mixed, map[string]any{"text": "beta"}, 6},
		{"text case", mixed, map[string]any{"text": "beta", "caseSensitive": true}, 4},
		{"text emoji", mixed, map[string]any{"text": "😀"}, 3},
		{"text cjk", mixed, map[string]any{"text": "価格"}, 1},
		{"text greek fold", mixed, map[string]any{"text": "δοκιμή"}, 2},
		{"text across lines", mixed, map[string]any{"text": "beta\n\n😀"}, 1},
		{"pattern", mixed, map[string]any{"pattern": `(?i)\bbeta\b`}, 4},
		{"pattern anchors", mixed, map[string]any{"pattern": `(?i)beta$`}, 4},
		{"pattern unicode", mixed, map[string]any{"pattern": `\p{Han}+: [\d,]+円`}, 1},
		{"pattern zero length", mixed, map[string]any{"pattern": `q*`}, 0},
		{"array", `[{"id":1},{"id":2,"n":[{"id":1}]},{"id":1}]`, map[string]any{"filter": "id=1"}, 2},
		{"ndjson", ndjson, map[string]any{"filter": "id!=2"}, 2},
		{"container", container, map[string]any{"filter": "id=1"}, 2},
		{"fenced", "```json\n[{\"id\":1}]\n```\n", map[string]any{"filter": "id=1"}, 1},
		{"single object", `{"id":1,"a":{"b":"C"}}`, map[string]any{"filter": "a.b=c"}, 1},
	}
	for _, tc := range cases {
		for _, u16 := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/utf16=%v", tc.name, u16), func(t *testing.T) {
				tc.args["context"] = 3
				want := run(t, tc.doc, tc.args, u16)
				if want.TotalMatches != tc.want || !want.TotalMatchesComplete || want.NextCursor != nil {
					t.Fatalf("got %+v, want %d complete matches", want, tc.want)
				}
				checkOffsets(t, tc.doc, u16, want)
				q := mustQuery(t, tc.args)
				for i := 0; i <= len(tc.doc); i++ {
					if got := runChunks(t, q, u16, want.TotalChars, tc.doc[:i], tc.doc[i:]); !reflect.DeepEqual(got, want) {
						t.Fatalf("split at %d: got %+v want %+v", i, got, want)
					}
				}
				if got := runChunks(t, q, u16, want.TotalChars, strings.Split(tc.doc, "")...); !reflect.DeepEqual(got, want) {
					t.Fatalf("rune by rune: got %+v want %+v", got, want)
				}
				bytewise := make([]string, len(tc.doc))
				for i := range bytewise {
					bytewise[i] = tc.doc[i : i+1]
				}
				if got := runChunks(t, q, u16, want.TotalChars, bytewise...); !reflect.DeepEqual(got, want) {
					t.Fatalf("byte by byte: got %+v want %+v", got, want)
				}
			})
		}
	}
}

// allMatches follows nextCursor to the end and returns every match offset.
func allMatches(t testing.TB, doc string, args map[string]any, u16 bool) (offsets []int, pages int) {
	t.Helper()
	a := map[string]any{}
	for k, v := range args {
		a[k] = v
	}
	for {
		res := run(t, doc, a, u16)
		if n := jsonChars(res); n > testCap {
			t.Fatalf("reply is %d chars", n)
		}
		for _, m := range res.Matches {
			offsets = append(offsets, m.Offset)
		}
		if res.TotalMatchesComplete && res.TotalMatches < len(offsets) {
			t.Fatalf("totalMatches %d < %d seen", res.TotalMatches, len(offsets))
		}
		if pages++; res.NextCursor == nil {
			if res.TotalMatches != len(offsets) {
				t.Fatalf("totalMatches %d, paged through %d", res.TotalMatches, len(offsets))
			}
			return offsets, pages
		}
		if pages > 5000 {
			t.Fatal("cursor does not advance")
		}
		a["cursor"] = *res.NextCursor
	}
}

func TestMatchesStandardRegexpOnRandomText(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	alphabet := []rune("aabbc  \n😀格")
	patterns := []string{`a+b`, `ab|b+c`, `\bab`, `b\b`, `^a`, `c$`, `^`, `a*`, `.`, `[^a]+`, `😀.`, `(a|ab)(c|bc)?`, `\B.\B`, `(?i)A{2,}`,
		`a(.*c)?`, `a.*b|a`, `(ab|c)+?(.*a)?`, `\ba(.*c)?|b$`, `(?i)B+A|a(.*B)?`, `(a.*)?😀`, `aa.*?c|\Ba`, `(?i)aB.*c`}
	for round := 0; round < 2000; round++ {
		rs := make([]rune, rng.Intn(60))
		for i := range rs {
			rs[i] = alphabet[rng.Intn(len(alphabet))]
		}
		doc := string(rs)
		pat := patterns[round%len(patterns)]
		re := regexp.MustCompile(pat)
		var want []int
		base := 0
		for _, line := range strings.SplitAfter(doc, "\n") {
			for _, loc := range re.FindAllStringIndex(strings.TrimSuffix(line, "\n"), -1) {
				if loc[1] > loc[0] {
					want = append(want, base+loc[0])
				}
			}
			base += len(line)
		}
		// limit 1 forces a restart inside the line after every match.
		for _, limit := range []int{1, 3, 100} {
			got, _ := allMatches(t, doc, map[string]any{"pattern": pat, "limit": limit}, false)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("pattern %q limit %d on %q: got %v want %v", pat, limit, doc, got, want)
			}
		}
	}
}

func TestLongLineWindows(t *testing.T) {
	// The needle sits across every window edge of a 1.2 MB single line.
	var sb strings.Builder
	var want []int
	for sb.Len() < 1_200_000 {
		sb.WriteString(strings.Repeat("格x", 1999))
		want = append(want, sb.Len())
		sb.WriteString("NEEDLE-12345")
	}
	doc := sb.String()
	for _, args := range []map[string]any{
		{"pattern": `\w?NEEDLE-\d+`, "limit": 100, "context": 50},
		{"pattern": `NEEDLE-\d{5}`, "limit": 7},
		{"text": "needle-12345", "limit": 100, "context": 2000},
	} {
		got, _ := allMatches(t, doc, args, false)
		if len(got) != len(want) {
			t.Fatalf("%v: %d matches, want %d", args, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] && got[i] != want[i]-1 {
				t.Fatalf("%v: match %d at %d, want %d", args, i, got[i], want[i])
			}
		}
	}
	// A window, never the line; and a huge match is cut.
	res := run(t, doc, map[string]any{"pattern": `.+`, "limit": 1}, true)
	m := res.Matches[0]
	if !m.TextTruncated || len([]rune(m.Text)) > maxExcerptRunes+MaxContextChars*2 {
		t.Fatalf("long match not cut: %d runes truncated=%v", len([]rune(m.Text)), m.TextTruncated)
	}
	// Split a few bytes around the window edges.
	q := mustQuery(t, map[string]any{"pattern": `NEEDLE-\d{5}`, "limit": 100, "context": 5})
	whole := runChunks(t, q, true, 0, doc)
	for _, at := range []int{lineWindow - 1, lineWindow, lineWindow + 1, lineWindow - lineOverlap, lineWindow - lineOverlap + 1, 2 * lineWindow} {
		if got := runChunks(t, q, true, 0, doc[:at], doc[at:]); !reflect.DeepEqual(got, whole) {
			t.Fatalf("split at %d differs", at)
		}
	}
}

func TestDenseMatchesInLongLineStayBounded(t *testing.T) {
	doc := strings.Repeat("ab", 400_000)
	for _, args := range []map[string]any{
		{"pattern": `.`, "limit": 1}, {"pattern": `x*`}, {"pattern": `(ab|ba)`, "limit": 1}, {"text": "a"},
	} {
		res := run(t, doc, args, true)
		if args["pattern"] == `x*` {
			if res.TotalMatches != 0 || res.Matches == nil {
				t.Fatalf("zero-length matches must be dropped: %+v", res)
			}
			continue
		}
		if res.TotalMatches < 400_000 || res.NextCursor == nil {
			t.Fatalf("%v: total %d next %v", args, res.TotalMatches, res.NextCursor)
		}
	}
}

func TestReplyStaysUnderTheInlineCap(t *testing.T) {
	doc := strings.Repeat("<&\u0001\"hit\\> ", 60_000)
	got, pages := allMatches(t, doc[:120_000], map[string]any{"text": "hit", "limit": 100, "context": 2000}, true)
	if len(got) == 0 || pages < 2 {
		t.Fatalf("matches %d pages %d", len(got), pages)
	}
	// A sanitizer that inflates the text cannot push the first match over the cap.
	res, err := Run(mustQuery(t, map[string]any{"text": "hit", "context": 2000}), false, doc, "id", "markdown", testCap,
		func(Window) string { return strings.Repeat("<", 90_000) })
	if err != nil || len(res.Matches) != 1 || !res.Matches[0].TextTruncated || jsonChars(res) > testCap || res.NextCursor == nil {
		t.Fatalf("err %v chars %d", err, jsonChars(res))
	}
}

func TestFilterRecords(t *testing.T) {
	big := `{"id":5,"blob":"` + strings.Repeat("z", 50_000) + `"}`
	huge := `{"id":6,"blob":"` + strings.Repeat("z", maxRecordBytes) + `"}`
	doc := `[{"id":5, "n":12345678901234567890},` + big + `,` + huge + `,{"id":7},{"id":5}]`
	res := run(t, doc, map[string]any{"filter": "id=5"}, false)
	if res.TotalMatches != 3 || *res.TotalRecords != 5 || res.SkippedRecords != 1 || res.TotalMatchesComplete {
		t.Fatalf("got total %d records %v skipped %d complete %v", res.TotalMatches, *res.TotalRecords, res.SkippedRecords, res.TotalMatchesComplete)
	}
	if res.Matches[0].Text != `{"id":5, "n":12345678901234567890}` {
		t.Fatalf("record bytes changed: %q", res.Matches[0].Text)
	}
	if m := res.Matches[1]; !m.TextTruncated || m.Length != len(big) || doc[m.Offset:m.Offset+m.Length] != big {
		t.Fatalf("large record window wrong: %d/%d", m.Offset, m.Length)
	}
	checkOffsets(t, doc, false, res)
	if got, _ := allMatches(t, doc, map[string]any{"filter": "id=5", "limit": 1}, true); len(got) != 3 {
		t.Fatalf("paged %v", got)
	}

	// A container too large to hold is streamed.
	var sb strings.Builder
	sb.WriteString(`{"count":9,"note":"items","results":[`)
	for i := 0; i < 40_000; i++ {
		fmt.Fprintf(&sb, `{"id":%d,"name":"item %d","tag":"t%d"},`, i, i, i%10)
	}
	sb.WriteString(`{"id":-1}],"next":null}`)
	res = run(t, sb.String(), map[string]any{"filter": "tag=t3, name~item 1"}, true)
	if res.TotalMatches != 1111 || *res.TotalRecords != 40_001 {
		t.Fatalf("container: %d of %d", res.TotalMatches, *res.TotalRecords)
	}
	// Same priority as the scrape jsonFilter when several keys hold records.
	res = run(t, `{"items":[{"id":1}],"jobs":[{"id":1},{"id":1}]}`, map[string]any{"filter": "id=1"}, true)
	if res.TotalMatches != 2 {
		t.Fatalf("container priority: %d", res.TotalMatches)
	}
	// A truncated body still yields the records that arrived.
	res = run(t, `{"items":[{"id":1},{"id":1},{"id`, map[string]any{"filter": "id=1"}, true)
	if res.TotalMatches != 2 {
		t.Fatalf("truncated body: %d", res.TotalMatches)
	}
	// A broken NDJSON line does not hide the rest.
	res = run(t, "{\"id\":1}\n{\"id\":\"1\n{\"id\":1}\n", map[string]any{"filter": "id=1"}, true)
	if res.TotalMatches != 2 {
		t.Fatalf("broken line: %d", res.TotalMatches)
	}
	for _, doc := range []string{"", "# Title\nprose"} {
		if _, err := Run(mustQuery(t, map[string]any{"filter": "id=5"}), true, doc, "id", "raw", testCap, nil); err == nil || err.Status != 422 || err.Code != "artifact_not_json" {
			t.Fatalf("%q: %v", doc, err)
		}
	}
}

func TestWorkBudgetStopsWithACursor(t *testing.T) {
	q := mustQuery(t, map[string]any{"pattern": `z+`, "limit": 5})
	s := NewScanner(q, false)
	s.Work = maxWork - 1
	doc := strings.Repeat("a", 1000) + "\nzz\n"
	if err := s.Feed(doc, true); err != nil {
		t.Fatal(err)
	}
	res, _ := s.Finish("id", "raw", len(doc), testCap, nil)
	if !s.Done() || res.TotalMatchesComplete || res.NextCursor == nil || len(res.Matches) != 0 {
		t.Fatalf("%+v", res)
	}
	next := run(t, doc, map[string]any{"pattern": `z+`, "limit": 5, "cursor": *res.NextCursor}, false)
	if next.TotalMatches != 1 || next.Matches[0].Offset != 1001 || next.Matches[0].Line != 2 {
		t.Fatalf("%+v", next)
	}
}

// These patterns read to the end of the line again after every match; the budget must notice.
func TestQuadraticPatternsStopWithACursor(t *testing.T) {
	doc := strings.Repeat("a", 400_000) + "\n" + strings.Repeat("ab ", 1000)
	for _, p := range []string{`a.*z|a`, `a(.*z)?`, `(a.{0,300}z)?a`} {
		q := mustQuery(t, map[string]any{"pattern": p})
		s := NewScanner(q, true)
		if err := s.Feed(doc, true); err != nil {
			t.Fatal(err)
		}
		if s.pattern.linear {
			t.Errorf("%s must be metered", p)
		}
		if !s.Stopped || s.Work > 2*maxWork {
			t.Errorf("%s: stopped %v, work %d", p, s.Stopped, s.Work)
		}
		res, _ := s.Finish("id", "raw", len(doc), testCap, nil)
		if res.TotalMatches == 0 || res.NextCursor == nil || res.TotalMatchesComplete {
			t.Errorf("%s: %+v", p, res)
		}
	}
	for _, p := range []string{`\w+`, `"price":\d+`, `(?i)\w+ dog.{0,20}:(898|899)\}`, `foo(bar|baz)?`, `[^x]+x`, `^#+ .*$`} {
		if c, err := analyzePattern(p); err != nil || !c.linear {
			t.Errorf("%s should not need metering (%v)", p, err)
		}
	}
}

func TestRequiredLiteral(t *testing.T) {
	for p, want := range map[string]string{
		`\w+ dog.{0,20}:(898|899)`: " dog", `(foo)+bar?`: "foo", `foo|bar`: "", `(foo)?x`: "x", `(?i)Kiwi\d`: "kiwi",
	} {
		re, err := syntax.Parse(p, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := requiredLiteral(re.Simplify())
		if !strings.EqualFold(string(got), want) {
			t.Errorf("%s: %q, want %q", p, string(got), want)
		}
	}
}

func TestParseQueryErrors(t *testing.T) {
	good := run(t, "a a", map[string]any{"text": "a", "limit": "1"}, false)
	for _, tc := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{}, "invalid_query"},
		{map[string]any{"text": "a", "pattern": "b"}, "invalid_query"},
		{map[string]any{"text": 5.0}, "invalid_query"},
		{map[string]any{"text": strings.Repeat("é", MaxQueryChars+1)}, "query_too_long"},
		{map[string]any{"pattern": "(a"}, "invalid_pattern"},
		{map[string]any{"pattern": "a)(b"}, "invalid_pattern"},
		{map[string]any{"pattern": `(?=a)`}, "invalid_pattern"},
		{map[string]any{"pattern": `(abcdefghij){900}`}, "pattern_too_complex"},
		{map[string]any{"filter": "nonsense"}, "invalid_filter"},
		{map[string]any{"filter": "a=1, junk"}, "invalid_filter"},
		{map[string]any{"filter": "a~(b"}, "invalid_filter"},
		{map[string]any{"text": "b", "cursor": *good.NextCursor}, "invalid_cursor"},
		{map[string]any{"text": "a", "cursor": "s1.x.-1.0"}, "invalid_cursor"},
	} {
		if _, err := ParseQuery(tc.args, "scope"); err == nil || err.Status != 400 || err.Code != tc.code {
			t.Errorf("%v: got %v, want 400 %s", tc.args, err, tc.code)
		}
	}
	if q := mustQuery(t, map[string]any{"text": "a", "limit": 1e9, "context": -5.0}); q.Limit != MaxLimit || q.Context != 0 {
		t.Fatalf("bounds: %+v", q)
	}
	past := run(t, "a", map[string]any{"text": "a", "cursor": fmt.Sprintf("s1.%s.99.1", mustQuery(t, map[string]any{"text": "a"}).Key)}, true)
	if len(past.Matches) != 0 || past.NextCursor != nil {
		t.Fatalf("cursor past the end: %+v", past)
	}
}

func benchDoc() string {
	var sb strings.Builder
	for i := 0; sb.Len() < 16<<20; i++ {
		fmt.Fprintf(&sb, "line %d: the quick brown fox jumps over the lazy dog, price $%d.99 in stock\n", i, i%900)
	}
	return sb.String()
}

func BenchmarkSearch(b *testing.B) {
	doc := benchDoc()
	for _, args := range []map[string]any{{"text": "price $899"}, {"pattern": `price \$89\d\.99`}, {"pattern": `(?i)\w+ dog.*\$(7|8)99`}} {
		b.Run(fmt.Sprint(args), func(b *testing.B) {
			b.SetBytes(int64(len(doc)))
			for b.Loop() {
				run(b, doc, args, true)
			}
		})
	}
}

// The Worker passes the state back in with each chunk and one WASM call takes 4 MiB, so large matches must not pile up.
func TestStateStaysSmallWithLargeMatches(t *testing.T) {
	record := `{"k":1,"v":"` + strings.Repeat("語", 11_000) + `"}`
	doc := strings.Repeat(record+"\n", 400)
	s := NewScanner(mustQuery(t, map[string]any{"filter": "k=1", "limit": 100}), true)
	for off, step := 0, 1536<<10; off < len(doc); off += step {
		chunk := doc[off:min(len(doc), off+step)]
		if err := s.Feed(chunk, off+step >= len(doc)); err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(s); len(b)+step > 4<<20 {
			t.Fatalf("state is %d bytes after offset %d", len(b), off)
		}
	}
	res, err := s.Finish("id", "raw", 0, testCap, nil)
	if err != nil || res.TotalMatches != 400 || len(res.Matches) == 0 || res.NextCursor == nil {
		t.Fatalf("got %+v, %v", res, err)
	}
	next := run(t, doc, map[string]any{"filter": "k=1", "limit": 100, "cursor": *res.NextCursor}, true)
	if len(next.Matches) == 0 || next.Matches[0].Line != res.Matches[len(res.Matches)-1].Line+1 || next.TotalMatches != 400 {
		t.Fatalf("page 2 does not continue page 1: %+v", next)
	}
}

func TestScopeAndNotTextError(t *testing.T) {
	id, isSet, sc := Scope(" SET:aaaa ", "markdown")
	if id != "set:aaaa" || !isSet || sc != "set:aaaa" {
		t.Fatalf("set scope=%q %v %q", id, isSet, sc)
	}
	id2, isSet2, sc2 := Scope(" md:aaaa ", "markdown")
	if id2 != "md:aaaa" || isSet2 || sc2 != "md:aaaa|markdown" {
		t.Fatalf("md scope=%q %v %q", id2, isSet2, sc2)
	}
	if NotTextError.Status != 422 || NotTextError.Code != "artifact_not_text" {
		t.Fatalf("NotTextError=%+v", NotTextError)
	}
}

func TestQueryAliasAndOffsetPaginationMatchesCursor(t *testing.T) {
	doc := strings.Join([]string{
		"line1 ETag alpha",
		"line2 ETag beta",
		"line3 ETag gamma",
		"line4 ETag delta",
		"line5 ETag epsilon",
		"line6 ETag zeta",
		"line7 ETag eta",
	}, "\n")
	for _, u16 := range []bool{false, true} {
		t.Run(fmt.Sprintf("utf16=%v", u16), func(t *testing.T) {
			p1 := run(t, doc, map[string]any{"query": "ETag", "limit": 3, "context": 5}, u16)
			if p1.TotalMatches != 7 || len(p1.Matches) != 3 || p1.NextCursor == nil {
				t.Fatalf("page 1 via query alias failed: %+v", p1)
			}
			p2Cursor := run(t, doc, map[string]any{"query": "ETag", "limit": 3, "context": 5, "cursor": *p1.NextCursor}, u16)
			p2Offset := run(t, doc, map[string]any{"query": "ETag", "limit": 3, "context": 5, "offset": 3}, u16)
			if p2Offset.TotalMatches != 7 || len(p2Offset.Matches) != 3 {
				t.Fatalf("page 2 via offset failed: %+v", p2Offset)
			}
			if !reflect.DeepEqual(p2Offset.Matches, p2Cursor.Matches) {
				t.Fatalf("offset page 2 != cursor page 2:\noffset=%+v\ncursor=%+v", p2Offset.Matches, p2Cursor.Matches)
			}
			if p2Offset.NextCursor == nil || p2Cursor.NextCursor == nil || *p2Offset.NextCursor != *p2Cursor.NextCursor {
				t.Fatalf("offset nextCursor=%v != cursor nextCursor=%v", p2Offset.NextCursor, p2Cursor.NextCursor)
			}
			// Page 3 via offset:6 gets the final 1 match and nil NextCursor.
			p3 := run(t, doc, map[string]any{"query": "ETag", "limit": 3, "context": 5, "offset": 6}, u16)
			if p3.TotalMatches != 7 || len(p3.Matches) != 1 || p3.NextCursor != nil {
				t.Fatalf("page 3 via offset=6 failed: %+v", p3)
			}
		})
	}
	if _, err := ParseQuery(map[string]any{"pattern": "ETag", "query": "ETag"}, "scope"); err == nil || err.Code != "invalid_query" {
		t.Fatalf("expected invalid_query when combining pattern and query, got %v", err)
	}
	if _, err := ParseQuery(map[string]any{"text": "ETag", "query": "Other"}, "scope"); err == nil || err.Code != "invalid_query" {
		t.Fatalf("expected invalid_query when text and query differ, got %v", err)
	}
}
