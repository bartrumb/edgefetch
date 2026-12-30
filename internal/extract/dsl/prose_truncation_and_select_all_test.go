package dsl

import (
	"strings"
	"testing"
)

func TestTruncateProseUTF16WordEllipsis(t *testing.T) {
	if got := TruncateProseUTF16WordEllipsis("short text", 24); got != "short text" {
		t.Fatalf("fit string changed: %q", got)
	}
	if got := TruncateProseUTF16WordEllipsis("Giant sequoias grow very tall in California", 24); got != "Giant sequoias grow…" {
		t.Fatalf("maxUnits=24 did not snap cleanly: %q", got)
	}
	if got := TruncateProseUTF16WordEllipsis("first line words now\nxyz12345", 24); got != "first line words now…" {
		t.Fatalf("newline word boundary failed: %q", got)
	}
	if got := TruncateProseUTF16WordEllipsis("abc def apple banana orange pear", 24); got != "abc def apple banana…" {
		t.Fatalf("trailing-space boundary dropped a word: %q", got)
	}
	// Cut landing right after a space before a non-space must keep the completed word before the space.
	if got := TruncateProseUTF16WordEllipsis("12345678901234567 word nextword", 24); got != "12345678901234567 word…" {
		t.Fatalf("exact post-space boundary dropped a word: %q", got)
	}
	if got := TruncateProseUTF16WordEllipsis("😀rest", 2); got != "😀" {
		t.Fatalf("surrogate pair maxUnits=2 fallback failed: %q", got)
	}
}

func TestTruncateRunesUTF8NewlineAndWordBoundaries(t *testing.T) {
	// Word ending right before a newline must not be trimmed away.
	if got := TruncateRunesUTF8("alpha beta gamma delta omega\nnextline", 28, "…"); got != "alpha beta gamma delta omega…" {
		t.Fatalf("word before newline was needlessly trimmed: %q", got)
	}
	// Cut landing immediately after a trailing space must keep the completed word before it.
	if got := TruncateRunesUTF8("alpha beta gamma delta omega nextline", 29, "…"); got != "alpha beta gamma delta omega…" {
		t.Fatalf("completed word before trailing space was dropped: %q", got)
	}
	// Cut landing mid-word within the backtrack window snaps back to word boundary.
	if got := TruncateRunesUTF8("alpha beta gamma delta superlongword", 27, "…"); got != "alpha beta gamma delta…" {
		t.Fatalf("mid-word cut did not snap to word boundary: %q", got)
	}
}

func TestAutoColumnsHeaderMaxAndDuplicateKeys(t *testing.T) {
	acHdr := &AutoColumnsSpec{
		From:           AutoColumnsFromHeaderRow,
		HeaderMaxChars: 24,
		Records: &AutoColumnsRecordsSpec{
			Keys: "headersSnake",
		},
	}
	tblHdr := resolveAutoColumnsHeaderRow(acHdr, map[string]any{"col0": "Score", "col1": "Score", "col2": "score"})
	rec := map[string]any{}
	tblHdr.addRecordFields(acHdr, map[string]any{"col0": "10", "col1": "20", "col2": "30"}, rec)
	if rec["score"] != "10" || rec["score_2"] != "20" || rec["score_3"] != "30" {
		t.Fatalf("duplicate headers overwrote values: %#v", rec)
	}

	// Unlabeled key fallback must honor HeaderMaxChars.
	ac := &AutoColumnsSpec{From: AutoColumnsFromFirstRowKeys, HeaderMaxChars: 24}
	longKey := "very_long_unlabeled_column_header_identifier_value"
	tbl := resolveAutoColumnsWithTuple(ac, []map[string]any{{longKey: "v"}}, nil, nil, nil)
	if len(tbl.rawHeaders) != 1 || !strings.HasSuffix(tbl.rawHeaders[0], "…") || len([]rune(tbl.rawHeaders[0])) > 24 {
		t.Fatalf("unlabeled header bypassed HeaderMaxChars: %#v", tbl.rawHeaders)
	}
}

func TestSelectAllSkipDescendants(t *testing.T) {
	body := `<main><article><h2>Outer</h2><p>Inner paragraph</p></article><p>Sibling paragraph</p></main>`
	sa := map[string]HTMLSelectAllSpec{
		"overlap": {
			CSS:             "article, p",
			MaxItems:        10,
			SkipDescendants: true,
			Fields: map[string]HTMLFieldReadSpec{
				"text": {CSSText: []string{":scope"}},
			},
		},
	}
	root := readSelectAllForTest(t, body, sa, nil)
	items, _ := root["overlap"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 non-overlapping items, got %d: %#v", len(items), items)
	}
}
