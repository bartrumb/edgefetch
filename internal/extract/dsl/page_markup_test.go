package dsl

import "testing"

func TestRegexExtractMarkupSource(t *testing.T) {
	const pageURL = "https://www.example.com/notes"
	cases := []struct {
		name, body string
		want       bool
	}{
		{"visible text", `<p>We moved to vendorx last year.</p>`, false},
		{"title", `<title>vendorx review</title>`, false},
		{"code sample", `<pre>&lt;div class="vendorx"&gt;</pre>`, false},
		{"textarea", `<textarea><div class="vendorx"></textarea>`, false},
		{"JSON-LD", `<script type="application/ld+json">{"headline":"vendorx"}</script>`, false},
		{"picture text", `<img src="/a.jpg" alt="vendorx logo">`, false},
		{"description", `<meta name="description" content="How vendorx works">`, false},
		{"link to the vendor", `<a href="https://www.vendorx.com/">site</a>`, false},
		{"link without quotes", `<a href=https://vendorx.com/about>site</a>`, false},
		{"embedded picture", `<img src="//cdn.vendorx.com/a.jpg">`, false},
		{"mail link", `<a href="mailto:me@vendorx.com">mail</a>`, false},
		{"unclosed tag", `<p>vendorx <a href="vendorx`, false},
		{"class", `<div class="vendorx-page">`, true},
		{"link class", `<a class="vendorx:btn" href="https://other.example/">x</a>`, true},
		{"link on the own site", `<a href="https://example.com/vendorx/1">x</a>`, true},
		{"relative link", `<a href="/vendorx/1">x</a>`, true},
		{"script address", `<script src="https://cdn.vendorx.com/a.js"></script>`, true},
		{"style address", `<link rel="stylesheet" href="https://cdn.vendorx.com/a.css">`, true},
		{"script state", `<script>window.vendorx = {};</script>`, true},
		{"comment", `<!-- built with vendorx -->`, true},
		{"generator", `<meta content="VendorX 4.2 (build 7)" name="generator">`, true},
		{"one word meta", `<meta property="og:platform" content="VendorX">`, true},
	}
	for _, c := range cases {
		// The word stands in the text of every page, so the raw check alone always finds it.
		body := c.body + `<p>vendorx</p>`
		if _, ok := evalRegexExtractOnPage(&RegexExtractSpec{Source: "raw", Pattern: "(vendorx)"}, body, pageURL); !ok {
			t.Errorf("%s: raw did not match", c.name)
		}
		if _, ok := evalRegexExtractOnPage(&RegexExtractSpec{Source: "markup", Pattern: "(vendorx)"}, body, pageURL); ok != c.want {
			t.Errorf("%s: matched %v, want %v", c.name, ok, c.want)
		}
	}
}
