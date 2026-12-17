package dsl

import (
	"strings"
	"testing"
)

func TestInnerHTMLExcluding(t *testing.T) {
	const page = `<html><body><nav>Site menu</nav><main id="m">` +
		`<div class="jumptocontainer"><nav><ul><li>Elder Abuse</li><li>Flood Insurance</li></ul></nav></div>` +
		`<section class="social-share"><a href="#">Share</a></section>` +
		`<h2>What GAO Found</h2><p>Agencies need <b>stronger</b> monitoring.</p></main></body></html>`

	cases := []struct {
		name     string
		selector string
		exclude  []string
		want     []string
		notWant  []string
	}{
		{"no exclude keeps everything", "main", nil, []string{"Elder Abuse", "Share", "What GAO Found"}, nil},
		{"drops each matched subtree", "main", []string{".jumptocontainer", ".social-share"},
			[]string{"What GAO Found", "<b>stronger</b>"}, []string{"Elder Abuse", "Flood Insurance", "Share"}},
		{"descendant selector", "main", []string{"div nav"}, []string{"What GAO Found", "Share"}, []string{"Elder Abuse"}},
		{"selector matching the container itself is ignored", "main", []string{"main", ".social-share"},
			[]string{"Elder Abuse", "What GAO Found"}, []string{"Share"}},
		{"exclude outside the container changes nothing", "main", []string{"body > nav"}, []string{"Elder Abuse"}, []string{"Site menu"}},
		{"missing container is empty", "article", []string{"nav"}, nil, []string{"GAO"}},
		{"unparsable exclude selector matches nothing", "main", []string{"[["}, []string{"Elder Abuse"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseHTMLDoc(page, 0).innerHTMLExcluding(c.selector, c.exclude)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in %q", w, got)
				}
			}
			for _, nw := range c.notWant {
				if strings.Contains(got, nw) {
					t.Errorf("unexpected %q in %q", nw, got)
				}
			}
			if len(c.want) == 0 && got != "" {
				t.Errorf("want empty, got %q", got)
			}
		})
	}
}

func TestValidateCSSHTMLToMdExclude(t *testing.T) {
	long := strings.Repeat("a", MaxCSSHTMLToMdExcludeSelectorBytes+1)
	many := make([]string, MaxCSSHTMLToMdExclude+1)
	for i := range many {
		many[i] = "nav"
	}
	cases := []struct {
		name string
		v    VarSpec
		want string
	}{
		{"absent", VarSpec{CSSHTMLToMd: []string{"main"}}, ""},
		{"valid", VarSpec{CSSHTMLToMd: []string{"main"}, CSSHTMLToMdExclude: []string{".jumptocontainer", "div nav"}}, ""},
		{"needs cssHtmlToMd", VarSpec{CSSHTMLToMdExclude: []string{"nav"}}, "cssHtmlToMdExclude requires cssHtmlToMd"},
		{"empty list", VarSpec{CSSHTMLToMd: []string{"main"}, CSSHTMLToMdExclude: []string{}}, "must list 1..16 selectors"},
		{"too many", VarSpec{CSSHTMLToMd: []string{"main"}, CSSHTMLToMdExclude: many}, "must list 1..16 selectors"},
		{"empty selector", VarSpec{CSSHTMLToMd: []string{"main"}, CSSHTMLToMdExclude: []string{""}}, "[0] must be 1..256 bytes"},
		{"long selector", VarSpec{CSSHTMLToMd: []string{"main"}, CSSHTMLToMdExclude: []string{"nav", long}}, "[1] must be 1..256 bytes"},
		{"bad selector", VarSpec{CSSHTMLToMd: []string{"main"}, CSSHTMLToMdExclude: []string{"[["}}, "[0] is not a supported CSS selector"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ValidateCSSHTMLToMdExclude(c.v)
			if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}
