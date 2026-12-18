package extract

import (
	"reflect"
	"testing"
)

func TestUTF16OffsetToByteOffset(t *testing.T) {
	const s = "aé😀b"                                    // 1, 2, 4 and 1 bytes; 1, 1, 2 and 1 UTF-16 units
	for off, want := range []int{0, 1, 3, 3, 7, 8, 8} { // offset 3 is inside the emoji, so it goes back to its start
		if got := UTF16OffsetToByteOffset(s, off); got != want {
			t.Errorf("offset %d: got %d, want %d", off, got, want)
		}
	}
}

func TestEscapeDangerousAngleBrackets(t *testing.T) {
	for in, want := range map[string]string{
		"no tags":               "no tags",
		"3 < 5 and 5 <3":        "3 < 5 and 5 <3",
		"<script>":              "&lt;script>",
		"a </div> b":            "a &lt;/div> b",
		"< \tIMG src=x> <!-- <": "&lt; \tIMG src=x> &lt;!-- <",
		"</ 1>":                 "</ 1>",
	} {
		if got := escapeDangerousAngleBracketsSchemaGo(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeSchemaTypes(t *testing.T) {
	got := normalizeSchemaTypesSchemaGo([]any{"https://schema.org/Product", " HTTP://schema.org/Offer", "Book", "not a type", 3.0})
	if want := []string{"Product", "Offer", "Book"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := normalizeSchemaTypesSchemaGo("Recipe"); !reflect.DeepEqual(got, []string{"Recipe"}) {
		t.Errorf("got %q", got)
	}
}
