package dsl

import (
	"strings"
	"testing"
)

func TestKeepLinkColumn(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", 300)
	cell := func(v string, keep bool) string {
		md := formatGFMTableSep([]string{"H"}, [][]string{{v}}, nil, "", TableColumnSpec{KeepLink: keep})
		return strings.TrimSuffix(strings.TrimPrefix(md, "| H |\n| --- |\n| "), " |")
	}
	for in, whole := range map[string]bool{
		"[Label](" + long + ")":                                                        true,
		"[" + strings.Repeat("b", 181) + "](" + long + ")":                             false,
		"[L](" + long + ") and more":                                                   false,
		"[L](https://example.com/" + strings.Repeat("a", maxLinkCellTargetBytes) + ")": false,
		"[L](javascript:" + strings.Repeat("a", 300) + ")":                             false,
	} {
		if got := cell(in, true); (got == in) != whole {
			t.Errorf("keepLink cell %.60q = %.60q, whole = %v", in, got, whole)
		}
		if got := cell(in, false); len([]rune(got)) != 180 || !strings.HasSuffix(got, "…") {
			t.Errorf("without keepLink the cell must be cut at 180: %.60q (%d)", got, len([]rune(got)))
		}
	}
	if got := cell("", true); got != "-" {
		t.Errorf("empty cell = %q", got)
	}
}

func TestStepModesUseTheirHooks(t *testing.T) {
	hooks := &SanitizerHooks{
		SanitizeRichField:      func(s, base string, n int) string { return "rich:" + s + "@" + base },
		ResolveEncodedHTTPSURL: func(raw, base string) string { return strings.ReplaceAll(raw, " ", "%20") },
	}
	run := func(in string, st StepSpec, h *SanitizerHooks) string {
		return ScalarToString(runStepPipeline(in, []StepSpec{st}, nil, nil, "https://example.com/p", ExecuteOptions{Sanitizer: h}))
	}
	rich := StepSpec{Op: "plainField", Mode: "richMarkdown", MaxChars: 50}
	if got := run("a", rich, hooks); got != "rich:a@https://example.com/p" {
		t.Errorf("richMarkdown = %q", got)
	}
	if got := run("<b>a</b>  b", rich, nil); got != "a b" {
		t.Errorf("richMarkdown without a hook must fall back to plainField, got %q", got)
	}
	encode := StepSpec{Op: "resolveUrl", Mode: "encode"}
	if got := run("https://example.com/a b", encode, hooks); got != "https://example.com/a%20b" {
		t.Errorf("encode = %q", got)
	}
	// The hook's answer still passes the public-URL gate.
	for _, bad := range []string{"javascript:alert(1)", "https://127.0.0.1/x", "http://example.com/x"} {
		if got := run(bad, encode, hooks); got != "" {
			t.Errorf("encode let %q through as %q", bad, got)
		}
	}
}
