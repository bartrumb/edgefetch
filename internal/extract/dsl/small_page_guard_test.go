package dsl

import (
	"fmt"
	"strings"
	"testing"
)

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

func TestAllowMountShell(t *testing.T) {
	head := `<html><head><title>%s</title><meta property="og:title" content="Ada"></head><body>%s</body></html>`
	for _, c := range []struct {
		title, body, url string
		allow, pass      bool
	}{
		{"Ada", `<div id="root"></div>`, "https://example.com/ada", false, false},
		{"Ada", `<div id="root"></div>`, "https://example.com/ada", true, true},
		{"Ada", `<app-root></app-root>`, "https://example.com/ada", true, true},
		// Every other shell rule still holds.
		{"404 Not Found", `<div id="root"></div>`, "https://example.com/ada", true, false},
		{"Ada", `<div id="root"></div>`, "https://example.com/login", true, false},
		{"Ada", "<h1>Page not found</h1>", "https://example.com/ada", true, false},
	} {
		g := &GuardSpec{RejectNegativeShell: true, AllowMountShell: c.allow, RequireVars: []string{"t"}}
		if got := evalPreParseGuard(Input{Body: fmt.Sprintf(head, c.title, c.body), URL: c.url}, g, "html", nil); got != c.pass {
			t.Errorf("%+v: pass=%v", c, got)
		}
	}
}
