package dsl

import (
	"strings"
	"testing"
	"time"
)

func TestMetaContentAfterLargeHead(t *testing.T) {
	css := "<style>" + strings.Repeat(".a{color:red}", 20_000) + "</style>"
	meta := `<META Name="description" content="Tom &amp; Jerry">`
	if got := (&htmlReadContext{rawHTML: "<head>" + css + `<meta name="DC.Title" content="x">`}).metaContent("DC.Title"); got != "x" {
		t.Errorf("capital key: got %q", got)
	}
	for name, tc := range map[string]struct{ page, want string }{
		"after large head":     {"<head>" + css + meta + "</head>", "Tom & Jerry"},
		"meta before and late": {"<head><meta charset=utf-8>" + css + meta + "</head>", "Tom & Jerry"},
		"early value wins":     {`<head><meta name="description" content="first">` + css + meta + "</head>", "first"},
		"script text ignored":  {"<head>" + css + `<script>var description = "x";</script></head>`, ""},
		"other key ignored":    {"<head>" + css + `<meta name="og:description" content="x"></head>`, ""},
		"across the limit":     {strings.Repeat(" ", maxMetaHeadScanBytes-20) + meta, "Tom & Jerry"},
	} {
		if got := (&htmlReadContext{rawHTML: tc.page}).metaContent("description"); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestMetaContentLateScanIsBounded(t *testing.T) {
	page := strings.Repeat(" ", maxMetaHeadScanBytes) + "<meta >" + strings.Repeat("<description ", 150_000)
	start := time.Now()
	if got := (&htmlReadContext{rawHTML: page}).metaContent("description"); got != "" {
		t.Fatalf("got %q", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}
}
