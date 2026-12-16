package extract

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"strings"
	"testing"
)

func gzipBytes(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func ratingsTSV(rows int) string {
	var sb strings.Builder
	sb.WriteString("tconst\taverageRating\tnumVotes\n")
	for i := 1; i <= rows; i++ {
		fmt.Fprintf(&sb, "tt%07d\t%d.%d\t%d\n", i, i%9+1, i%10, 1000+i*37)
	}
	return sb.String()
}

func TestDecodeBoundedGzipTextWhole(t *testing.T) {
	src := ratingsTSV(3)
	got, ok := DecodeBoundedGzipText(gzipBytes(t, src), 0)
	if !ok || got != src {
		t.Fatalf("whole stream: ok=%v got %q", ok, got)
	}
}

// A Range request returns the first bytes of a large .gz file, so the stream has no end. The decoded prefix must
// come back, ending on a whole row.
func TestDecodeBoundedGzipTextRangePrefix(t *testing.T) {
	full := gzipBytes(t, ratingsTSV(200_000))
	got, ok := DecodeBoundedGzipText(full[:len(full)/4], 0)
	if !ok {
		t.Fatal("cut stream decoded to nothing")
	}
	if !strings.HasPrefix(got, "tconst\taverageRating\tnumVotes\ntt0000001\t") {
		t.Fatalf("prefix rows missing: %q", got[:80])
	}
	if !strings.HasSuffix(got, "\n") {
		t.Fatalf("cut stream must end on a whole row, ends %q", got[len(got)-40:])
	}
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n")[1:] {
		if strings.Count(line, "\t") != 2 {
			t.Fatalf("partial row kept: %q", line)
		}
	}
}

func TestDecodeBoundedGzipTextCap(t *testing.T) {
	got, ok := DecodeBoundedGzipText(gzipBytes(t, ratingsTSV(200_000)), 4096)
	if !ok || len(got) > 4096 || !strings.HasSuffix(got, "\n") {
		t.Fatalf("cap: ok=%v len=%d", ok, len(got))
	}
}

func TestDecodeBoundedGzipTextRejects(t *testing.T) {
	for name, raw := range map[string][]byte{
		"empty":       nil,
		"plain text":  []byte("tconst\taverageRating\n"),
		"header only": gzipBytes(t, "x")[:6],
		"blank":       gzipBytes(t, "  \n\n"),
	} {
		if got, ok := DecodeBoundedGzipText(raw, 0); ok {
			t.Errorf("%s: want not ok, got %q", name, got)
		}
	}
}
