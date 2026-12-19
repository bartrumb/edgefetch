package artifactpage

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestReadID(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	for id, want := range map[string]Kind{sha: Body, " " + strings.ToUpper(sha) + " ": Body, "md:" + sha: Markdown, "set:" + sha: Set} {
		if kind, got, ok := ReadID(id); kind != want || got != sha || !ok {
			t.Errorf("ReadID(%q) = %v %q %v", id, kind, got, ok)
		}
	}
	for _, id := range []string{"", "not-a-sha", "md:", "set:" + sha[1:], "raw:" + sha, "../" + sha} {
		if _, _, ok := ReadID(id); ok {
			t.Errorf("ReadID(%q) must be refused", id)
		}
	}
}

func TestLimit(t *testing.T) {
	for asked, want := range map[int]int{0: 65_536, -5: 1, 10: 10, 1 << 30: 1 << 20} {
		if got := Limit(asked); got != want {
			t.Errorf("Limit(%d) = %d, want %d", asked, got, want)
		}
	}
}

// Pages of any size join to the whole text, in bytes as in UTF-16 units.
func TestPagesJoin(t *testing.T) {
	const text = "a\u00e9\U0001F600b\u20ac\U0001F600\U0001F600z"
	units := utf16.Encode([]rune(text))
	for limit := 1; limit <= len(text)+1; limit++ {
		var bytes, u16 strings.Builder
		for p, next := (Page{}), new(0); next != nil; next = p.Next {
			p = Cut(len(text), *next, limit, func(i int) bool { return !utf8.RuneStart(text[i]) })
			if p.Start != *next || p.End <= p.Start || !utf8.ValidString(text[p.Start:p.End]) {
				t.Fatalf("limit %d: page %+v", limit, p)
			}
			bytes.WriteString(text[p.Start:p.End])
		}
		for p, next := (Page{}), new(0); next != nil; next = p.Next {
			p = Cut(len(units), *next, limit, func(i int) bool { return units[i] >= 0xdc00 && units[i] < 0xe000 })
			if p.Start != *next || p.End <= p.Start {
				t.Fatalf("limit %d: page %+v", limit, p)
			}
			u16.WriteString(string(utf16.Decode(units[p.Start:p.End])))
		}
		if bytes.String() != text || u16.String() != text {
			t.Fatalf("limit %d: %q, %q", limit, bytes.String(), u16.String())
		}
	}
}

func TestCutOutsideTheText(t *testing.T) {
	never := func(int) bool { return false }
	if p := Cut(10, 99, 5, never); p.Start != 10 || p.End != 10 || p.Next != nil {
		t.Errorf("%+v", p)
	}
	if p := Cut(10, -3, 5, never); p.Start != 0 || p.End != 5 || *p.Next != 5 {
		t.Errorf("%+v", p)
	}
	if p := Cut(0, 0, 5, never); p.Start != 0 || p.End != 0 || p.Next != nil {
		t.Errorf("%+v", p)
	}
	// An offset inside a character gives the whole character.
	if p := Cut(4, 2, 1, func(i int) bool { return i%4 != 0 }); p.Start != 0 || p.End != 4 {
		t.Errorf("%+v", p)
	}
}
