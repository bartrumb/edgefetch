package extract

import (
	"reflect"
	"strings"
	"testing"
)

func TestExtractAnchorTitlesFromHTML(t *testing.T) {
	html := `<html><body>
<!-- <a href="/commented">Commented out</a> -->
<script>var s = '<a href="/scripted">Scripted link</a>';</script>
<nav><a href="/">Home</a> <a href="/docs#intro">Docs <span>home</span> #</a> <a href="/docs">Second label</a></nav>
<a href="/q?a=1&amp;b=2">Query &amp; params</a>
<a href="/more">Read more</a> <a href="/n">42</a> <a href="/x">ab</a> <a href="/url">https://example.com/url</a>
<a href="#top">Top of page</a> <a href="mailto:a@example.com">Mail us</a> <a href="javascript:void(0)">Run it</a>
<a href="ftp://example.com/f">FTP link</a> <a href="https://Other.Example.com:443/p">Other host</a>
</body></html>`
	got := ExtractAnchorTitlesFromHTML(html, "https://example.com/start")
	want := map[string]string{
		"https://example.com/":          "Home",
		"https://example.com/docs":      "Docs home",
		"https://example.com/q?a=1&b=2": "Query & params",
		"https://other.example.com/p":   "Other host",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("titles = %#v\nwant     %#v", got, want)
	}
}

func TestAnchorTitlesOnBrokenMarkup(t *testing.T) {
	long := strings.Repeat("w", 700)
	for _, c := range []struct{ html, want string }{
		{`<a href="/1"><<b>Bold</b></a>`, "/1=< Bold"},                    // the first "<" is text
		{`<a href="/1"><x<b>Label text</a>`, "/1=Label text"},             // `<x<b>` is one tag
		{`<a href="/1">` + long + `<a href="/2">Docs</a>`, "/2=Docs"},     // too long, the next link still counts
		{`<svg><a href="/1">Home</a>`, "/1=Home"},                         // an unclosed svg hides nothing
		{`<a href="/1">Home</a><script><a href="/2">Docs</a>`, "/1=Home"}, // an unclosed script hides the rest
		{`<template><a href="/1">Home</a></template><a href="/2">Docs</a>`, "/2=Docs"},
		{`<a class="x>y" href="/1">Home</a>`, "/1=Home"},
		{`<a href="/1">Home`, ""},
	} {
		var got []string
		for _, a := range AnchorTitles(c.html) {
			got = append(got, a.Href+"="+a.Label)
		}
		if s := strings.Join(got, ","); s != c.want {
			t.Errorf("AnchorTitles(%.60q) = %q, want %q", c.html, s, c.want)
		}
	}
}
