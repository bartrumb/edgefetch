package dsl

import (
	"strings"
	"testing"
	"time"
)

func TestCutTableCell(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", 300)
	words := strings.Repeat("word ", 60)
	for name, tc := range map[string]struct{ in, want string }{
		"short":                   {"plain", "plain"},
		"plain text":              {words, words[:179] + "…"},
		"plain mid-word":          {strings.Repeat("word ", 35) + "encyclopedia", strings.Repeat("word ", 34) + "word…"},
		"mid-word after link":     {"[L](" + long + ") " + strings.Repeat("word ", 34) + "encyclopedia", "[L](" + long + ") " + strings.Repeat("word ", 33) + "word…"},
		"trailing space at cut":   {strings.Repeat("word ", 35) + "ab cdefgh", strings.Repeat("word ", 35) + "ab…"},
		"short label, long URL":   {"[Label](" + long + ")", "[Label](" + long + ")"},
		"long label":              {"[" + strings.Repeat("b", 181) + "](" + long + ")", "[" + strings.Repeat("b", 179) + "…](" + long + ")"},
		"text after a link":       {"[L](" + long + ") and more", "[L](" + long + ") and more"},
		"link after long text":    {words + "[L](" + long + ")", words[:179] + "…"},
		"two links":               {"[A](" + long + "), [B](" + long + ")", "[A](" + long + "), [B](" + long + ")"},
		"image":                   {"![Alt](" + long + ")", "![Alt](" + long + ")"},
		"bare URL":                {long, long},
		"bare URL, then text":     {long + " " + words, long + " …"},
		"code span":               {"`" + strings.Repeat("c", 300) + "`", "`" + strings.Repeat("c", 177) + "`…"},
		"escape at the cut":       {strings.Repeat("d", 178) + `\|` + "eee", strings.Repeat("d", 178) + "…"},
		"unclosed link":           {"[" + strings.Repeat("e", 300), "[" + strings.Repeat("e", 178) + "…"},
		"parentheses in the URL":  {"[L](" + long + "(x)) y", "[L](" + long + "(x)) y"},
		"URL longer than any URL": {"[Label](https://example.com/" + strings.Repeat("a", maxLinkCellTargetBytes) + ")", "Label"},
	} {
		if got := CutTableCell(tc.in, 180); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}

	// Page text is untrusted: the scan must stay linear in the cell length.
	start := time.Now()
	for _, unit := range []string{"[", "![", "`", "``a", "[](", "[](x)", `\`, "http://"} {
		CutTableCell(strings.Repeat(unit, 400_000/len(unit)), 180)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("hostile cells took %v", d)
	}
}

func TestDecodeJSONLDListStrings(t *testing.T) {
	node := map[string]any{
		"one": `["FULL_TIME"]`, "two": `["FULL_TIME", "PART_TIME"]`, "text": "[Draft] notes [1]", "numbers": "[1,2]", "broken": `["a"`, "plain": "FULL_TIME",
	}
	DecodeJSONLDListStrings(node)
	if node["one"] != "FULL_TIME" {
		t.Errorf("one = %v", node["one"])
	}
	if l, ok := node["two"].([]any); !ok || len(l) != 2 || l[1] != "PART_TIME" {
		t.Errorf("two = %#v", node["two"])
	}
	for k, want := range map[string]string{"text": "[Draft] notes [1]", "numbers": "[1,2]", "broken": `["a"`, "plain": "FULL_TIME"} {
		if node[k] != want {
			t.Errorf("%s = %v", k, node[k])
		}
	}
}
