package dsl

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func selectAllRows(body string, spec HTMLSelectAllSpec) string {
	if spec.MaxItems == 0 {
		spec.MaxItems = 20
	}
	var out []string
	for _, row := range evalHTMLSelectAll(parseHTMLDoc(body, MaxHTMLBytes), spec, &htmlReadContext{rawHTML: body}) {
		m := row.(map[string]any)
		out = append(out, fmt.Sprintf("%v/%v=%v", m["group"], m["label"], m["text"]))
	}
	return strings.Join(out, "; ")
}

func TestSelectAllLabelField(t *testing.T) {
	spec := HTMLSelectAllSpec{CSS: "p", LabelField: "label", Fields: map[string]HTMLFieldReadSpec{"text": {CSSText: []string{":scope"}}}}
	for _, c := range []struct{ name, body, want string }{
		{"pairs under their own parent", `<div><p>Fork</p><p>Carbon</p><p>Brakes</p><p>Disc</p></div><div><p>Weight</p><p>9 kg</p></div>`, "<nil>/Fork=Carbon; <nil>/Brakes=Disc; <nil>/Weight=9 kg"},
		{"one without a partner is dropped", `<div><p>Intro</p></div><div><p>Fork</p><p>Carbon</p><p>Tail</p></div>`, "<nil>/Fork=Carbon"},
		{"other elements between do not matter", `<div><p>Fork</p><hr><p>Carbon</p></div>`, "<nil>/Fork=Carbon"},
	} {
		if got := selectAllRows(c.body, spec); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSelectAllPrecedingHeading(t *testing.T) {
	spec := HTMLSelectAllSpec{CSS: "li", ParentHeading: &HTMLParentHeadingSpec{HeadingCSS: "h2, h3", IntoField: "group"}, Fields: map[string]HTMLFieldReadSpec{"text": {CSSText: []string{":scope"}}}}
	body := `<ul><li>a</li></ul><h2>One</h2><ul><li>b</li><li>c</li></ul><div><h3>Two</h3></div><section><ul><li>d</li></ul></section>`
	if got, want := selectAllRows(body, spec), "<nil>/<nil>=a; One/<nil>=b; One/<nil>=c; Two/<nil>=d"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestInnerHTMLKeepsTheTable(t *testing.T) {
	doc := parseHTMLDoc(`<table class="g"><tr><td>XS</td><td>S</td></tr></table>`, MaxHTMLBytes)
	for _, got := range []string{doc.innerHTML("table.g"), doc.innerHTMLExcluding("table.g", []string{"nav"})} {
		if !strings.HasPrefix(got, "<table>") || !strings.HasSuffix(got, "</table>") {
			t.Errorf("a table without its tag loses its cells in Markdown: %q", got)
		}
	}
}

// Page text that was written with entities must not become a link when an HTML fragment is serialized again.
func TestSerializedTextCannotFormALink(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"entities", `&#91;x&#93;(https://e.com)`, `[x&#93;(https://e.com)`},
		{"across elements", `<a>[x&#93;</a>(https://e.com)`, `<a>[x&#93;</a>(https://e.com)`},
		{"space before a web address", `[x&rsqb; <b> (https://e.com)</b>`, `[x&#93; <b> (https://e.com)</b>`},
		{"prose", `[1&#93; (see below) and a[0&#93; end&#93;`, `[1] (see below) and a[0] end]`},
		{"text between", `[x&#93;. <b>(https://e.com)</b>`, `[x]. <b>(https://e.com)</b>`},
		{"two", `[a&#93;(b)[c&#93;(d)`, `[a&#93;(b)[c&#93;(d)`},
		{"a link the page wrote in Markdown", `[a](https://e.com)`, `[a](https://e.com)`},
		{"script text stays", `<script>a[0](1)</script>`, `<script>a[0](1)</script>`},
	} {
		if got := parseHTMLDoc("<div>"+c.body+"</div>", MaxHTMLBytes).innerHTML("div"); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSelectAllReadersAreLinear(t *testing.T) {
	start := time.Now()
	body := "<h2>h</h2><div>" + strings.Repeat("<p>&#93;</p><p>(</p>", MaxHTMLBytes/20) + "</div>"
	spec := HTMLSelectAllSpec{CSS: "p", LabelField: "label", MaxItems: MaxSelectAllItems, ParentHeading: &HTMLParentHeadingSpec{HeadingCSS: "h2, p", IntoField: "group"}, Fields: map[string]HTMLFieldReadSpec{"text": {CSSText: []string{":scope"}}}}
	selectAllRows(body, spec)
	parseHTMLDoc(strings.Repeat("&#93;(", MaxHTMLBytes/6), MaxHTMLBytes).innerHTML("body")
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestAttributeEntitiesKeepQueryNames(t *testing.T) {
	for in, want := range map[string]string{
		"?v=1&amp;currentTime=45&section=2&region=us": "?v=1&currentTime=45&section=2&region=us",
		"a&lt=b&ltc&lt": "a&lt=b&ltc<", "Tom &amp Co &copy 2": "Tom & Co © 2", "&#39;x&#x27; & &": "'x' & &",
		"&eacute;t&eacute;": "été", "plain": "plain", "&amp;amp;": "&amp;",
	} {
		if got := decodeHTMLAttrDOM(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
