package extract

import (
	"strings"
	"testing"
)

// The xml2rfc table of contents is a <nav> under its own heading inside <div id="toc">. The nav is
// skipped, so the heading used to print as an empty "## Table of Contents" section.
func TestXML2RFCSkipsTableOfContentsBlock(t *testing.T) {
	html := `<!doctype html><html><head><title>RFC 9110: HTTP Semantics</title></head><body>` +
		`<div class="xml2rfc">` +
		`<h1 id="rfcnum">RFC 9110</h1><h1 id="title">HTTP Semantics</h1>` +
		`<section id="section-abstract"><h2 id="abstract"><a href="#abstract" class="selfRef">Abstract</a></h2>` +
		`<p id="section-abstract-1">The Hypertext Transfer Protocol (HTTP) is a stateless application-level protocol.</p></section>` +
		`<div id="toc">` + "\n" +
		`<section id="section-toc.1">` + "\n" +
		`        <a href="#" onclick="scroll(0,0)" class="toplink">▲</a><h2 id="name-table-of-contents">` + "\n" +
		`<a href="#name-table-of-contents" class="section-name selfRef">Table of Contents</a>` + "\n" +
		`        </h2>` + "\n" +
		`<nav class="toc"><ul class="compact toc ulBare ulEmpty">` + "\n" +
		`<li class="compact toc ulBare ulEmpty" id="section-toc.1-1.1">` + "\n" +
		`            <p id="section-toc.1-1.1.1"><a href="#section-1" class="xref">1</a>.  <a href="#name-introduction" class="xref">Introduction</a></p>` + "\n" +
		`<ul class="compact toc ulBare ulEmpty"><li class="compact toc ulBare ulEmpty" id="section-toc.1-1.1.2.1">` +
		`<p id="section-toc.1-1.1.2.1.1" class="keepWithNext"><a href="#section-1.1" class="xref">1.1</a>.  <a href="#name-purpose" class="xref">Purpose</a></p>` +
		`</li></ul></li></ul></nav>` + "\n" +
		`</section>` + "\n" +
		`</div>` + "\n" +
		`<div id="introduction"><section id="section-1"><h2 id="name-introduction"><a href="#section-1" class="section-number selfRef">1. </a><a href="#name-introduction" class="section-name selfRef">Introduction</a></h2>` +
		`<p id="section-1-1">HTTP is a family of stateless, application-level, request/response protocols.</p></section></div>` +
		`<section id="section-2"><h2><a href="#section-2" class="selfRef">2. </a><a href="#name-conformance" class="selfRef">Conformance</a></h2>` +
		`<p id="section-2-1">Conformance criteria follow.</p></section>` +
		`</div></body></html>`

	title, md, _, ok := extractXML2RFCMarkdownGo(html, "https://www.rfc-editor.org/rfc/rfc9110.html", "")
	if !ok {
		t.Fatal("xml2rfc path did not match")
	}
	if title == "" {
		t.Errorf("empty title")
	}
	if strings.Contains(md, "Table of Contents") {
		t.Errorf("table of contents heading still printed:\n%s", md)
	}
	if strings.Contains(md, "Purpose") {
		t.Errorf("table of contents entries leaked:\n%s", md)
	}
	for _, want := range []string{
		"## Abstract",
		"The Hypertext Transfer Protocol (HTTP) is a stateless application-level protocol.",
		"## 1. Introduction",
		"HTTP is a family of stateless, application-level, request/response protocols.",
		"## 2. Conformance",
		"Conformance criteria follow.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q after the skipped table of contents:\n%s", want, md)
		}
	}
}
