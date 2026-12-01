package extract

import (
	"reflect"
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
