package blocks

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
)

type stored struct {
	b  artifactset.Block
	gz []byte
}

func cut(t *testing.T, data []byte) (*artifactset.Index, []stored) {
	t.Helper()
	var out []stored
	x, err := Cut(context.Background(), bytes.NewReader(data), "Application/X-NDJSON; charset=utf-8", artifactset.MaxBytes, func(b artifactset.Block, gz, _ []byte) error {
		out = append(out, stored{b, gz})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return x, out
}

func TestCutRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	var lines bytes.Buffer
	for lines.Len() < 3_500_000 {
		lines.WriteString(`{"s":"` + strings.Repeat("価😀é", r.Intn(200)) + "\"}\n")
	}
	cases := map[string]string{
		"lines":       lines.String(),
		"one line":    strings.Repeat("😀", 700_000) + "é",
		"odd offset":  "a" + strings.Repeat("価", 800_000),
		"exact block": strings.Repeat("x", artifactset.MaxBlockBytes),
		"small":       "hi",
		"invalid":     strings.Repeat("a\xff\xfe", 900_000) + "\xe4\xbe",
	}
	for name, in := range cases {
		x, got := cut(t, []byte(in))
		gz, ref, err := Encode(x)
		if err != nil || ref.Blob != shaHex(gz) {
			t.Fatalf("%s: %v", name, err)
		}
		if x, err = OpenIndex(gz); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var all []byte
		for i, s := range got {
			text, err := Open(x.Blocks[i], s.gz)
			if err != nil {
				t.Fatalf("%s block %d: %v", name, i, err)
			}
			if !utf8.Valid(text) || s.b.Chars != len(utf16.Encode([]rune(string(text)))) || s.b.Lines != bytes.Count(text, []byte("\n")) {
				t.Fatalf("%s block %d: bad measures %+v", name, i, s.b)
			}
			if name == "lines" && i < len(got)-1 && text[len(text)-1] != '\n' {
				t.Fatalf("block %d does not end at a newline", i)
			}
			all = append(all, text...)
		}
		if want := string([]rune(in)); string(all) != want {
			t.Fatalf("%s: text changed (%d bytes, want %d)", name, len(all), len(want))
		}
		if x.SHA256 != shaHex(all) || x.ContentType != "application/x-ndjson" {
			t.Fatalf("%s: bad index header %+v", name, x)
		}
	}
}

func TestCutRefusesBinaryLargeAndBrokenInput(t *testing.T) {
	nop := func(artifactset.Block, []byte, []byte) error { return nil }
	ctx := context.Background()
	if _, err := Cut(ctx, strings.NewReader("PK\x00\x01"), "", 100, nop); !errors.Is(err, ErrBinary) {
		t.Errorf("binary: %v", err)
	}
	if _, err := Cut(ctx, strings.NewReader(""), "", 100, nop); !errors.Is(err, ErrBinary) {
		t.Errorf("empty: %v", err)
	}
	if _, err := Cut(ctx, strings.NewReader(strings.Repeat("x", 101)), "", 100, nop); !errors.Is(err, ErrTooLarge) {
		t.Errorf("large: %v", err)
	}
	if _, err := Cut(ctx, iotest.TimeoutReader(strings.NewReader(strings.Repeat("x", 99_000))), "", 1<<20, nop); !errors.Is(err, iotest.ErrTimeout) {
		t.Errorf("read error: %v", err)
	}
	boom := errors.New("boom")
	if _, err := Cut(ctx, strings.NewReader("x"), "", 100, func(artifactset.Block, []byte, []byte) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("emit error: %v", err)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Cut(stop, strings.NewReader("x"), "", 100, nop); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestOpenRejectsAnythingTheIndexDoesNotDescribe(t *testing.T) {
	_, a := cut(t, []byte("hello\n"))
	_, b := cut(t, []byte("hullo\n"))
	if _, err := Open(a[0].b, b[0].gz); err == nil {
		t.Error("other text accepted")
	}
	for _, change := range []func(*artifactset.Block){
		func(x *artifactset.Block) { x.Bytes-- },
		func(x *artifactset.Block) { x.Bytes++ },
		func(x *artifactset.Block) { x.Bytes = 1 << 40 },
		func(x *artifactset.Block) { x.Chars-- },
		func(x *artifactset.Block) { x.Content = strings.Repeat("0", 64) },
	} {
		bad := a[0].b
		change(&bad)
		if _, err := Open(bad, a[0].gz); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if _, err := Open(a[0].b, []byte("not gzip")); err == nil {
		t.Error("garbage accepted")
	}
}
