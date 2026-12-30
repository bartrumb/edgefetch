package pagechange

import (
	"reflect"
	"strings"
	"testing"
)

func TestAsked(t *testing.T) {
	options := map[string]any{"type": "changeTracking", "tag": "nightly"}
	for _, tc := range []struct {
		name    string
		formats []any
		want    *Tracking
		rest    []any
	}{
		{"not asked", []any{"markdown"}, nil, []any{"markdown"}},
		{"none", nil, nil, nil},
		{"alone", []any{"changes"}, &Tracking{}, []any{"text"}},
		{"with text", []any{"changes", "text"}, &Tracking{KeepsText: true}, []any{"text"}},
		{"as a format", []any{"markdown", "changeTracking"}, &Tracking{AsFormat: true}, []any{"markdown"}},
		{"with options", []any{"markdown", options}, &Tracking{AsFormat: true, Tag: "nightly"}, []any{"markdown"}},
		{"other options", []any{map[string]any{"type": "json"}, "changes"}, &Tracking{}, []any{map[string]any{"type": "json"}}},
	} {
		got, rest := Asked(tc.formats)
		if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(rest, tc.rest) {
			t.Errorf("%s: %+v %v", tc.name, got, rest)
		}
	}
}

func TestCompare(t *testing.T) {
	old := func(s string) *string { return &s }
	for _, tc := range []struct {
		name string
		prev *string
		next string
		want Changes
	}{
		{"first time", nil, "a\nb", Changes{Status: "new", AddedCount: 2}},
		{"first time empty", nil, "", Changes{Status: "new", AddedCount: 0}},
		{"first time whitespace", nil, "  \r\n\t ", Changes{Status: "new", AddedCount: 0}},
		{"first time trailing newline", nil, "a\nb\n", Changes{Status: "new", AddedCount: 2}},
		{"same", old("Line 1\r\nLine 2"), "Line 1\nLine 2\n", Changes{Status: "same"}},
		{"added", old("line1\nline2"), "line1\nline2\nline3\nline3", Changes{Status: "changed", AddedCount: 1, DiffPreview: "+ line3"}},
		{"replaced", old("a\nb\nc"), "a\nx\nc", Changes{Status: "changed", AddedCount: 1, RemovedCount: 1, DiffPreview: "- b\n+ x"}},
		{"another order", old("a\nb"), "b\na", Changes{Status: "changed"}},
	} {
		if got := Compare(tc.prev, tc.next); got != tc.want {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
	many := Compare(old(""), strings.Repeat("x", 5_000)+"\n"+strings.Repeat("y\nz\n", 20))
	if len(many.DiffPreview) != maxPreviewChars || many.AddedCount != 3 {
		t.Errorf("preview of %d characters, %d lines added", len(many.DiffPreview), many.AddedCount)
	}
}

func TestAddTo(t *testing.T) {
	answer := map[string]any{"ok": true, "text": "t"}
	Tracking{AsFormat: true, Tag: "n"}.AddTo(answer, Changes{Status: "changed", DiffPreview: "+ x"})
	want := map[string]any{
		"ok": true, "changes": Changes{Status: "changed", DiffPreview: "+ x"},
		"changeTracking": map[string]any{"changeStatus": "changed", "tag": "n", "diff": map[string]any{"text": "+ x"}},
	}
	if !reflect.DeepEqual(answer, want) {
		t.Errorf("%v", answer)
	}
}
