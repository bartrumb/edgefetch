package artifactset

import (
	"encoding/json"
	"strings"
	"testing"
)

func hash(c string) string { return strings.Repeat(c, 64) }

func sample() *Index {
	x := &Index{Type: Type, V: Version, ContentType: "text/csv", SHA256: hash("f")}
	for i, b := range []Block{
		{Bytes: MaxBlockBytes, Chars: 400_000, Lines: 10},
		{Bytes: MinBlockBytes, Chars: MinBlockBytes, Lines: 0},
		{Bytes: 30, Chars: 10, Lines: 2},
	} {
		b.Blob, b.Content = hash(string(rune('a'+i))), hash(string(rune('1'+i)))
		x.Blocks = append(x.Blocks, b)
		x.Bytes, x.Chars, x.Lines = x.Bytes+b.Bytes, x.Chars+b.Chars, x.Lines+b.Lines
	}
	return x
}

func TestParseRejectsBadIndexes(t *testing.T) {
	good, _ := json.Marshal(sample())
	if _, err := Parse(good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Index){
		"version":      func(x *Index) { x.V = 2 },
		"type":         func(x *Index) { x.Type = "" },
		"content type": func(x *Index) { x.ContentType = "text/html\r\nx: y" },
		"content hash": func(x *Index) { x.SHA256 = strings.ToUpper(x.SHA256) },
		"no blocks":    func(x *Index) { x.Blocks, x.Bytes, x.Chars, x.Lines = nil, 0, 0, 0 },
		"blob path":    func(x *Index) { x.Blocks[0].Blob = "../../private/" + x.Blocks[0].Blob[14:] },
		"block hash":   func(x *Index) { x.Blocks[1].Content = "" },
		"tiny block":   func(x *Index) { x.Blocks[1].Bytes--; x.Bytes--; x.Blocks[1].Chars--; x.Chars-- },
		"huge block":   func(x *Index) { x.Blocks[0].Bytes++; x.Bytes++ },
		"empty block": func(x *Index) {
			x.Blocks[2] = Block{Blob: hash("a"), Content: hash("b")}
			x.Bytes -= 30
			x.Chars -= 10
			x.Lines -= 2
		},
		"chars too few":   func(x *Index) { x.Blocks[2].Chars--; x.Chars-- },
		"chars too many":  func(x *Index) { x.Blocks[2].Chars = 31; x.Chars += 21 },
		"negative lines":  func(x *Index) { x.Blocks[2].Lines = -1; x.Lines -= 3 },
		"total bytes":     func(x *Index) { x.Bytes++ },
		"total chars":     func(x *Index) { x.Chars-- },
		"total lines":     func(x *Index) { x.Lines++ },
		"too many blocks": func(x *Index) { x.Blocks = append(make([]Block, 0), make([]Block, MaxBlocks+1)...) },
		"too many bytes": func(x *Index) {
			b := x.Blocks[0]
			x.Blocks, x.Bytes, x.Chars, x.Lines = nil, 0, 0, 0
			for range 257 {
				x.Blocks = append(x.Blocks, b)
				x.Bytes, x.Chars, x.Lines = x.Bytes+b.Bytes, x.Chars+b.Chars, x.Lines+b.Lines
			}
		},
	} {
		x := sample()
		change(x)
		raw, _ := json.Marshal(x)
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, raw := range map[string]string{
		"not json": "hello", "array": "[]", "null": "null", "trailing": string(good) + "{}",
		"unknown field": `{"x":1,` + string(good[1:]), "big": string(good) + strings.Repeat(" ", MaxIndexBytes),
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLargestIndexFits(t *testing.T) {
	x := sample()
	b := Block{Blob: hash("a"), Content: hash("b"), Bytes: MaxBlockBytes, Chars: MaxBlockBytes, Lines: MaxBlockBytes}
	x.Blocks = nil
	for range MaxBlocks {
		x.Blocks = append(x.Blocks, b)
	}
	if raw, _ := json.Marshal(x); len(raw) > MaxIndexBytes {
		t.Fatalf("index of %d blocks is %d bytes", MaxBlocks, len(raw))
	}
}

func TestCovering(t *testing.T) {
	x := sample()
	c0, c1 := x.Blocks[0].Chars, x.Blocks[1].Chars
	for _, c := range []struct {
		off, n int
		want   Span
	}{
		{0, 1, Span{0, 1, 0, 1}},
		{c0 - 1, 1, Span{0, 1, 0, 1}},
		{c0 - 1, 2, Span{0, 2, 0, 1}},
		{c0, 1, Span{1, 1, c0, 11}},
		{0, 1 << 30, Span{0, 3, 0, 1}},
		{c0 + c1 + 9, 5, Span{2, 1, c0 + c1, 11}},
		{c0 + c1 + 10, 5, Span{2, 0, c0 + c1, 11}},
		{1 << 30, 5, Span{2, 0, c0 + c1, 11}},
	} {
		if got := x.Covering(c.off, c.n, true); got != c.want {
			t.Errorf("Covering(%d,%d) = %+v, want %+v", c.off, c.n, got, c.want)
		}
	}
	if got := x.Covering(MaxBlockBytes, 1, false); got != (Span{1, 1, MaxBlockBytes, 11}) {
		t.Errorf("bytes: %+v", got)
	}
	// Overflow-safe bounds: huge n or negative off must not wrap int32 addition.
	if got := x.Covering(0, 2147483647, true); got != (Span{0, 3, 0, 1}) {
		t.Errorf("Covering(0, MaxInt32) = %+v", got)
	}
	if got := x.Covering(2147483640, 100, true); got != (Span{2, 0, c0 + c1, 11}) {
		t.Errorf("Covering(MaxInt32-7, 100) = %+v", got)
	}
	if got := x.Covering(-50, 10, true); got != (Span{0, 1, 0, 1}) {
		t.Errorf("Covering(-50, 10) = %+v", got)
	}
}

func TestSHAFromID(t *testing.T) {
	for id, want := range map[string]struct {
		sha string
		ok  bool
	}{
		"set:" + hash("a"):           {hash("a"), true},
		" SET:" + hash("A") + " ":    {hash("a"), true},
		"set:zz":                     {"", true},
		"set:md:" + hash("a"):        {"", true},
		hash("a"):                    {"", false},
		"md:" + hash("a"):            {"", false},
		"set:" + hash("a") + "/../b": {"", true},
	} {
		if sha, ok := SHAFromID(id); sha != want.sha || ok != want.ok {
			t.Errorf("SHAFromID(%q) = %q, %v", id, sha, ok)
		}
	}
}

func TestBlockTupleAndBlockTuples(t *testing.T) {
	if got := BlockTuple(hash("a"), 42); got != hash("a")+":42" {
		t.Fatalf("BlockTuple=%q", got)
	}
	idx := &Index{Blocks: []Block{{Blob: hash("1"), Content: hash("a"), Bytes: 123}}}
	tuples := idx.BlockTuples()
	if len(tuples) != 1 || tuples[0][0] != hash("1") || tuples[0][1] != hash("a")+":123" {
		t.Fatalf("tuples=%+v", tuples)
	}
}
