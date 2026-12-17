package dsl

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// Fuzz targets for the Stage 1 readers (html, hydration, xml, delimited) and the Stage 3 emitter. Each target runs
// `Execute` on fuzzed input through a spec that exercises most of the reader's options and checks properties that
// must hold for any input:
//
//   - no panic;
//   - the same input gives the same Document (deterministic);
//   - the Stage 3 sanitizer held: valid UTF-8, single-line metadata, no invisible smuggling runes, no `javascript:`
//     link targets, no raw `<script`, and only `https://` Links;
//   - output stays within the package's byte and link caps.
//
// Run one target for a while with, e.g.:
//
//	go test -run '^$' -fuzz '^FuzzDSLReaderHTML$' -fuzztime 2m ./internal/extract/dsl

func assertFuzzedDocInvariants(t *testing.T, label string, spec Spec, in Input) {
	t.Helper()
	doc, ok := Execute(spec, in, ExecuteOptions{})
	doc2, ok2 := Execute(spec, in, ExecuteOptions{})
	if ok != ok2 || !reflect.DeepEqual(doc, doc2) {
		t.Fatalf("%s: Execute is not deterministic (ok=%v/%v)", label, ok, ok2)
	}
	if !ok {
		if doc != nil {
			t.Fatalf("%s: Execute returned ok=false with a non-nil Document", label)
		}
		return
	}
	if doc == nil {
		t.Fatalf("%s: Execute returned ok=true with a nil Document", label)
	}
	for name, v := range map[string]string{
		"Title": doc.Title, "Description": doc.Description, "Author": doc.Author, "PublishedTime": doc.PublishedTime,
	} {
		if !utf8.ValidString(v) {
			t.Fatalf("%s: %s is not valid UTF-8: %q", label, name, v)
		}
		if strings.ContainsAny(v, "\n\r") {
			t.Fatalf("%s: %s must be single-line, got %q", label, name, v)
		}
		assertNoSmugglingRunes(t, label+"."+name, v)
	}
	if !utf8.ValidString(doc.Markdown) {
		t.Fatalf("%s: Markdown is not valid UTF-8", label)
	}
	assertNoSmugglingRunes(t, label+".Markdown", doc.Markdown)
	lower := strings.ToLower(doc.Markdown)
	if strings.Contains(lower, "<script") {
		t.Fatalf("%s: raw <script survived the sanitizer:\n%s", label, doc.Markdown)
	}
	if strings.Contains(lower, "](javascript:") || strings.Contains(lower, "](vbscript:") || strings.Contains(lower, "](data:text/html") {
		t.Fatalf("%s: unsafe link target survived the sanitizer:\n%s", label, doc.Markdown)
	}
	if len(doc.Links) > MaxEmittedLinks {
		t.Fatalf("%s: %d links exceeds MaxEmittedLinks (%d)", label, len(doc.Links), MaxEmittedLinks)
	}
	for _, l := range doc.Links {
		if !strings.HasPrefix(l, "https://") {
			t.Fatalf("%s: non-HTTPS link emitted: %q", label, l)
		}
	}
	if max := 4*len(in.Body) + 256<<10; len(doc.Markdown) > max {
		t.Fatalf("%s: Markdown is %d bytes for a %d-byte input (cap %d)", label, len(doc.Markdown), len(in.Body), max)
	}
}

func assertNoSmugglingRunes(t *testing.T, label, s string) {
	t.Helper()
	for i, r := range s {
		if r == utf8.RuneError {
			continue
		}
		if isSmugglingOrInvisibleRune(r) {
			t.Fatalf("%s: invisible/smuggling rune U+%04X survived at byte %d in %q", label, r, i, s)
		}
	}
}

func fuzzSeedCorpus(f *testing.F, seeds ...string) {
	for _, s := range seeds {
		f.Add(s)
	}
	for _, fx := range loadSampleFixturePayloadsForFuzz() {
		f.Add(fx)
	}
}

var fuzzHTMLReaderSpec = Spec{
	DSL: Version2,
	Guard: &GuardSpec{
		RejectNegativeShell: true,
		GenericTitles:       []string{"Home"},
	},
	Source: SourceSpec{
		Kind: "html",
		HTML: &HTMLSourceSpec{
			JSONLdTypes:         []string{"Product", "Article"},
			EmbeddedBalancedKey: `"product"`,
			SelectAll: map[string]HTMLSelectAllSpec{
				"items": {CSS: "ul.items > li", MaxItems: 50, Fields: map[string]HTMLFieldReadSpec{
					"name": {CSSText: []string{":scope"}},
					"href": {CSSAttr: &CSSAttrSpec{Selector: "a", Attr: "href"}},
				}},
			},
			Tables: map[string]HTMLTableSpec{
				"specs": {CSS: "table.specs", Mode: "kv", NormalizeKeys: true},
				"rows":  {CSS: "table.rows", Mode: "rows", MaxRows: 50},
			},
			DLKv: map[string]HTMLDLKvSpec{"facts": {CSS: "dl"}},
		},
	},
	Vars: map[string]VarSpec{
		"title":    {JSONLdPaths: []string{"name", "headline"}, MetaKeys: []string{"og:title"}, CSSText: []string{"h1", "title"}, Trim: true},
		"desc":     {MetaKeys: []string{"description", "og:description"}, SliceMax: 300},
		"author":   {JSONLdPaths: []string{"author.name"}, CSSAttr: &CSSAttrSpec{Selector: "meta[name=author]", Attr: "content"}},
		"price":    {EmbeddedPaths: []string{"price"}, JSONLdPaths: []string{"offers.price"}, Steps: []StepSpec{{Op: "formatCurrency", Currency: &CurrencyFormatSpec{Currency: "USD"}}}},
		"tags":     {CSSAllText: &CSSAllTextSpec{Selector: ".tag", Limit: 10, Join: ", "}},
		"body":     {CSSHTMLToMd: []string{"article", "main"}},
		"code":     {RegexExtract: &RegexExtractSpec{Pattern: `SKU[:\s]+([A-Z0-9-]{3,20})`, Group: 1, Transform: "upper"}},
		"canonUrl": {CSSAttr: &CSSAttrSpec{Selector: "link[rel=canonical]", Attr: "href"}, RequireHTTPS: true},
	},
	Emit: EmitSpec{
		TitleTemplate:  "{title}",
		DescriptionVar: "desc",
		AuthorVar:      "author",
		Bullets: []BulletSpec{
			{Label: "Price", Template: "{price}", WhenVar: "price"},
			{Label: "Tags", Template: "{tags}", WhenVar: "tags"},
			{Label: "SKU", Template: "`{code}`", WhenVar: "code"},
		},
		KVTables: []KVTableSpec{{Heading: "Specifications", Path: "specs"}, {Heading: "Facts", Path: "facts"}},
		BodyVar:  "body",
		Sections: []SectionSpec{{
			Heading:         "Items",
			ArrayPath:       "items",
			ItemVars:        map[string]VarSpec{"n": {Paths: []string{"name"}}, "u": {Paths: []string{"href"}}},
			Columns:         []TableColumnSpec{{Header: "Name", Template: "{n}"}, {Header: "Link", Template: "{u}"}},
			CollectLinkVars: []string{"u"},
			RecordFields:    map[string]string{"name": "{n}", "url": "{u}"},
		}},
		LinksVars: []string{"canonUrl"},
	},
}

// FuzzDSLReaderHTML fuzzes the HTML reader (DOM parse, JSON-LD, meta, selectAll, tables, dl, regexExtract) end to end.
func FuzzDSLReaderHTML(f *testing.F) {
	fuzzSeedCorpus(f,
		`<!doctype html><html><head><title>Widget</title><meta property="og:title" content="Widget Pro"><link rel="canonical" href="https://shop.example.com/w"><script type="application/ld+json">{"@type":"Product","name":"Widget Pro","offers":{"price":"19.99"}}</script></head><body><h1>Widget Pro</h1><ul class="items"><li><a href="/a">A</a></li><li><a href="/b">B</a></li></ul><table class="specs"><tr><th>Weight</th><td>250 g</td></tr><tr><th>Voltage</th><td>36 V</td></tr></table><dl><dt>Color</dt><dd>Red</dd><dt>Size</dt><dd>M</dd></dl><article><p>SKU: ab-123 <a href="javascript:alert(1)">x</a><script>bad()</script></p></article><span class="tag">t1</span><span class="tag">t2</span></body></html>`,
		`<html><head><title>404 Not Found</title></head><body><h1>Page not found</h1></body></html>`,
		`<html><body><h1>`+strings.Repeat("<div>", 300)+"deep"+`</h1><table class="rows">`+strings.Repeat("<tr><td>a</td><td>b</td></tr>", 60)+`</table></body></html>`,
		"<h1>\u202egpj.exe\u200b \U000E0041</h1><article>text\u2066x\u2069</article>",
		`<script>var x = {"product":{"price":"12.50","name":"Emb"}};</script><h1>Emb</h1>`,
		"<",
		"",
	)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		assertFuzzedDocInvariants(t, "html", fuzzHTMLReaderSpec, Input{Body: body, URL: "https://shop.example.com/p/widget"})
	})
}

var fuzzHydrationReaderSpecs = []Spec{
	{
		DSL:    Version2,
		Source: SourceSpec{Kind: "hydration", Hydration: &HydrationSourceSpec{ScriptID: "__NEXT_DATA__", RootPath: "props.pageProps"}},
		Vars: map[string]VarSpec{
			"name":  {Paths: []string{"product.name", "title"}},
			"price": {Paths: []string{"product.price"}, Steps: []StepSpec{{Op: "formatNumber", Number: &NumberFormatSpec{ThousandsSep: ","}}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{name}",
			Bullets:       []BulletSpec{{Label: "Price", Template: "{price}", WhenVar: "price"}},
			Sections: []SectionSpec{{
				Heading: "Variants", ArrayPath: "product.variants",
				ItemVars: map[string]VarSpec{"sku": {Paths: []string{"sku"}}},
				Columns:  []TableColumnSpec{{Header: "SKU", Template: "{sku}"}},
			}},
		},
	},
	{
		DSL: Version2,
		Source: SourceSpec{Kind: "hydration", Hydration: &HydrationSourceSpec{
			AssignPrefixes: []string{"window.__INITIAL_STATE__", "__PRELOADED_STATE__"},
			BalancedKey:    `"protocolSection"`,
			MaxDepth:       12,
		}},
		Vars: map[string]VarSpec{"title": {Paths: []string{"title", "identificationModule.briefTitle", "name"}}},
		Emit: EmitSpec{TitleTemplate: "{title}", RecordFields: map[string]string{"title": "{title}"}},
	},
}

// FuzzDSLReaderHydration fuzzes the SSR hydration reader (script id, assignment prefixes, balanced-key slicing).
func FuzzDSLReaderHydration(f *testing.F) {
	fuzzSeedCorpus(f,
		`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"product":{"name":"Gravel Pro","price":129900,"variants":[{"sku":"G-1"},{"sku":"G-2"}]}}}}</script>`,
		`<script>window.__INITIAL_STATE__ = {"title":"State Title","x":[1,2,{"y":"}"}]};</script>`,
		`<script>var d={"protocolSection":{"identificationModule":{"briefTitle":"Trial A"}}}</script>`,
		`<script>window.__INITIAL_STATE__ = `+strings.Repeat("[", 64)+`</script>`,
		`<script id="__NEXT_DATA__">{"props":{"pageProps":"\u202e"}}`,
		`__PRELOADED_STATE__={"title":"<img src=x onerror=alert(1)>"}`,
	)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		for i, spec := range fuzzHydrationReaderSpecs {
			assertFuzzedDocInvariants(t, "hydration#"+string(rune('0'+i)), spec, Input{Body: body, URL: "https://app.example.com/item/1"})
		}
	})
}

var fuzzXMLReaderSpecs = []Spec{
	{
		DSL: Version2,
		Source: SourceSpec{Kind: "xml", XML: &XMLFeedSpec{
			ItemTags:       []string{"item", "entry"},
			RequireAnyTags: []string{"rss", "feed", "channel"},
			MaxItems:       50,
			Namespaces:     map[string]string{"dc": "http://purl.org/dc/elements/1.1/"},
			FirstItemVars:  map[string][]string{"firstTitle": {"title"}},
			Fields: map[string]XMLFieldSpec{
				"title":   {Tags: []string{"title"}},
				"link":    {Tags: []string{"atom:link[rel=alternate]@href", "link@href", "link"}},
				"author":  {Tags: []string{"dc:creator", "author>name"}},
				"date":    {Tags: []string{"pubDate", "updated", "published"}},
				"summary": {Tags: []string{"description", "summary"}, SliceMax: 200},
				"cats":    {Tags: []string{"category"}, All: true, Join: ", "},
			},
		}},
		Vars: map[string]VarSpec{"first": {Paths: []string{"firstTitle"}}},
		Emit: EmitSpec{
			TitleTemplate: "Feed: {first}",
			Sections: []SectionSpec{{
				Heading: "Items", ArrayPath: "items",
				ItemVars: map[string]VarSpec{
					"t": {Paths: []string{"title"}}, "l": {Paths: []string{"link"}}, "a": {Paths: []string{"author"}},
					"d": {Paths: []string{"date"}, Steps: []StepSpec{{Op: "formatDate", Date: &DateFormatSpec{Output: "isoDate", OnInvalid: "keep"}}}},
				},
				Columns:         []TableColumnSpec{{Header: "Title", Template: "{t}"}, {Header: "Author", Template: "{a}"}, {Header: "Date", Template: "{d}"}},
				CollectLinkVars: []string{"l"},
			}},
		},
	},
	{
		DSL:    Version2,
		Source: SourceSpec{Kind: "xml", XML: &XMLFeedSpec{Mode: "jats_article"}},
		Emit:   EmitSpec{TitleTemplate: "JATS"},
	},
}

// FuzzDSLReaderXML fuzzes the namespace-aware XML feed reader (RSS / Atom items, attributes, nested tags) and JATS.
func FuzzDSLReaderXML(f *testing.F) {
	fuzzSeedCorpus(f,
		`<?xml version="1.0"?><rss xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><title>Feed</title><item><title>One</title><link>https://example.com/1</link><dc:creator>Writer A</dc:creator><pubDate>Mon, 02 Jan 2006 15:04:05 GMT</pubDate><category>a</category><category>b</category></item><item><title><![CDATA[Two <b>bold</b>]]></title><link>javascript:alert(1)</link></item></channel></rss>`,
		`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>E1</title><link rel="alternate" href="https://example.com/e1"/><author><name>N</name></author><updated>2024-01-02T03:04:05Z</updated></entry></feed>`,
		`<article><front><article-meta><title-group><article-title>JATS Title</article-title></title-group></article-meta></front><body><sec><title>Intro</title><p>Text</p></sec></body></article>`,
		`<rss><channel>`+strings.Repeat("<item><title>x</title></item>", 1200)+`</channel></rss>`,
		`<rss><channel><item><title>`+strings.Repeat("<a>", 200)+`</title></item>`,
		`<!DOCTYPE x [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;">]><rss><channel><item><title>&b;</title></item></channel></rss>`,
	)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		for i, spec := range fuzzXMLReaderSpecs {
			assertFuzzedDocInvariants(t, "xml#"+string(rune('0'+i)), spec, Input{Body: body, URL: "https://feeds.example.com/rss"})
		}
	})
}

var fuzzDelimitedSpecs = []Spec{
	{
		DSL:    Version2,
		Source: SourceSpec{Kind: "delimited", Delimited: &DelimitedSpec{Sep: ",", MaxRows: 200}},
		Emit: EmitSpec{
			TitleTemplate: "CSV",
			Sections: []SectionSpec{{
				Heading: "Rows", ArrayPath: "rows",
				ItemVars:     map[string]VarSpec{"a": {Paths: []string{"name"}}, "b": {Paths: []string{"value"}, Steps: []StepSpec{{Op: "formatNumber", Number: &NumberFormatSpec{ThousandsSep: ","}}}}},
				Columns:      []TableColumnSpec{{Header: "Name", Template: "{a}"}, {Header: "Value", Template: "{b}"}},
				RecordFields: map[string]string{"name": "{a}", "value": "{b}"},
			}},
		},
	},
	{
		DSL:    Version2,
		Source: SourceSpec{Kind: "tsv", Delimited: &DelimitedSpec{Sep: "\t", Header: boolPtrForFuzz(false), Columns: []string{"c1", "c2", "c3"}}},
		Emit: EmitSpec{
			TitleTemplate: "TSV",
			Sections: []SectionSpec{{
				Heading: "Rows", ArrayPath: "rows",
				ItemVars: map[string]VarSpec{"x": {Paths: []string{"c1"}}, "y": {Paths: []string{"c3"}}},
				Columns:  []TableColumnSpec{{Header: "C1", Template: "{x}"}, {Header: "C3", Template: "{y}"}},
			}},
		},
	},
}

func boolPtrForFuzz(b bool) *bool { return &b }

// FuzzDSLReaderDelimited fuzzes the CSV / TSV reader (quoting, header projection, row and column caps).
func FuzzDSLReaderDelimited(f *testing.F) {
	fuzzSeedCorpus(f,
		"name,value\nalpha,1200\nbeta,34.5\n\"gamma, inc\",\"7\"\n",
		"a\tb\tc\n1\t2\t3\n4\t5\n",
		"name,value\n\"unterminated,1\n",
		"name,value\n"+strings.Repeat("x,1\n", 1500),
		strings.Repeat(",", 200)+"\n"+strings.Repeat("a,", 200),
		"name,value\n=HYPERLINK(\"javascript:alert(1)\"),<script>x</script>\n",
		"\ufeffname,value\r\nwin,1\r\n",
	)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		for i, spec := range fuzzDelimitedSpecs {
			assertFuzzedDocInvariants(t, "delimited#"+string(rune('0'+i)), spec, Input{Body: body, URL: "https://data.example.com/export.csv"})
		}
	})
}

var fuzzEmitterSpec = Spec{
	DSL:    Version2,
	Source: SourceSpec{Kind: "json"},
	Variants: []VariantSpec{
		{When: ShapePredicate{IsArray: "", CheckRootArray: true}, Spec: Spec{
			DSL:    Version2,
			Source: SourceSpec{Kind: "json", JSON: &JSONSourceSpec{WrapRootArrayAs: "items"}},
			Emit: EmitSpec{
				TitleTemplate: "List",
				Sections: []SectionSpec{{
					Heading: "Items", ArrayPath: "items",
					ItemVars: map[string]VarSpec{"n": {Paths: []string{"name"}}},
					Columns:  []TableColumnSpec{{Header: "Name", Template: "{n}"}},
				}},
			},
		}},
	},
	Vars: map[string]VarSpec{
		"title":    {Paths: []string{"title", "name"}, Trim: true, SliceMax: 200},
		"author":   {Paths: []string{"author.name", "author"}},
		"date":     {Paths: []string{"published"}, Steps: []StepSpec{{Op: "formatDate", Date: &DateFormatSpec{Output: "humanDate"}}}},
		"price":    {Paths: []string{"price"}, Steps: []StepSpec{{Op: "formatCurrency", Currency: &CurrencyFormatSpec{CurrencyPath: "currency", Scale: 0.01}}}},
		"size":     {Paths: []string{"bytes"}, Steps: []StepSpec{{Op: "formatBytes", Bytes: &BytesFormatSpec{}}}},
		"status":   {Paths: []string{"status"}, Steps: []StepSpec{{Op: "lookup", Map: map[string]string{"1": "Open", "2": "Closed"}, Default: "Unknown"}}},
		"tags":     {Paths: []string{"tags"}, Join: ", ", Limit: 10},
		"body":     {Paths: []string{"html"}, Steps: []StepSpec{{Op: "htmlToMd"}}, MarkdownFormatted: true},
		"homepage": {Paths: []string{"homepage"}, RequireHTTPS: true},
		"embedded": {Paths: []string{"blob"}, Steps: []StepSpec{{Op: "parseJson"}, {Op: "path", Path: "k"}}},
	},
	Emit: EmitSpec{
		TitleTemplate:    "{title}",
		AuthorVar:        "author",
		PublishedTimeVar: "date",
		MetaLine:         []BulletSpec{{Label: "By", Template: "{author}", WhenVar: "author"}},
		Bullets: []BulletSpec{
			{Label: "Price", Template: "{price}", WhenVar: "price"},
			{Label: "Size", Template: "{size}", WhenVar: "size"},
			{Label: "Status", Template: "{status}"},
			{Label: "Tags", Template: "{tags}", WhenVar: "tags"},
			{Label: "Embedded", Template: "{embedded}", WhenVar: "embedded"},
		},
		KVTables: []KVTableSpec{{Heading: "Attributes", Path: "attrs", IncludeRest: true}},
		BodyVar:  "body",
		Sections: []SectionSpec{
			{
				Heading: "Releases", ArrayPath: "releases",
				Filter:          &FilterSpec{RequireField: "version"},
				DedupeBy:        &DedupeSpec{KeyPaths: []string{"version"}},
				Sort:            []SortKeySpec{{Field: "date", Type: "date", Dir: "desc"}},
				Limit:           25,
				ItemVars:        map[string]VarSpec{"v": {Paths: []string{"version"}}, "u": {Paths: []string{"url"}}, "d": {Paths: []string{"date"}}},
				Columns:         []TableColumnSpec{{Header: "Version", Template: "`{v}`"}, {Header: "Date", Template: "{d}"}},
				CollectLinkVars: []string{"u"},
				RecordFields:    map[string]string{"version": "{v}", "url": "{u}"},
			},
			{
				Heading: "By group", ArrayPath: "rows",
				GroupBy:  &GroupBySpec{Field: "group", MaxGroups: 10},
				ItemVars: map[string]VarSpec{"n": {Paths: []string{"name"}}},
				Columns:  []TableColumnSpec{{Header: "Name", Template: "{n}"}},
			},
		},
		LinksVars:     []string{"homepage"},
		LinkTemplates: []string{"https://example.com/item/{id}", "javascript:alert({id})"},
		Pagination:    &PaginationSpec{TotalPath: "total"},
	},
}

// FuzzDSLEmitter fuzzes the Stage 2 ops and Stage 3 emitter (templates, bullets, kv tables, sections with
// filter / dedupe / sort / groupBy, records, links, pagination) through JSON input.
func FuzzDSLEmitter(f *testing.F) {
	fuzzSeedCorpus(f,
		`{"title":"Pkg <b>x</b>","author":{"name":"A"},"published":"2024-01-02","price":129900,"currency":"EUR","bytes":524288,"status":"1","tags":["a","b"],"html":"<p>Hi <a href=\"javascript:alert(1)\">x</a></p><script>bad()</script>","homepage":"https://example.com","blob":"{\"k\":\"v\"}","attrs":{"color":"red","size":"M"},"releases":[{"version":"1.0","date":"2024-01-01","url":"https://example.com/r1"},{"version":"2.0","date":"2025-01-01","url":"http://127.0.0.1/x"},{"version":"1.0","date":"2023-01-01"}],"rows":[{"group":"g1","name":"n1"},{"group":"g2","name":"n2"},{"name":"n3"}],"total":99,"id":"42"}`,
		`[{"name":"one"},{"name":"two"}]`,
		`{"title":"\u202egpj.exe\u200b","tags":"`+strings.Repeat("x", 5000)+`","releases":`+strings.Repeat("[", 40)+`}`,
		`{"title":"| pipe | in | title |","attrs":{"k|ey":"v\nal","<img src=x onerror=1>":"y"},"rows":[{"group":"`+strings.Repeat("g", 300)+`"}]}`,
		`{"title":"[link](javascript:alert(1)) ![img](data:text/html,x)","body":"x"}`,
		`{"price":"NaN","bytes":-1,"published":"not a date","total":"-5"}`,
		`null`,
		``,
	)
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			return
		}
		assertFuzzedDocInvariants(t, "emitter", fuzzEmitterSpec, Input{Body: body, URL: "https://example.com/item/42", Params: map[string]string{"id": "42"}})
	})
}

// TestFuzzSpecsReachTheEmitter proves each fuzz spec produces a document on a well-formed input, so the fuzz
// targets exercise the readers and the emitter instead of stopping at a guard.
func TestFuzzSpecsReachTheEmitter(t *testing.T) {
	cases := []struct {
		label  string
		spec   Spec
		body   string
		url    string
		params map[string]string
		needle string
	}{
		{"html", fuzzHTMLReaderSpec, `<html><head><title>Widget</title><script type="application/ld+json">{"@type":"Product","name":"Widget Pro","offers":{"price":"19.99"}}</script></head><body><h1>Widget Pro</h1><ul class="items"><li><a href="/a">Alpha</a></li><li><a href="/b">Beta</a></li></ul><table class="specs"><tr><th>Weight</th><td>250 g</td></tr></table><article><p>SKU: ab-123 body</p></article></body></html>`, "https://shop.example.com/p/widget", nil, "| weight | 250 g |"},
		{"hydration#0", fuzzHydrationReaderSpecs[0], `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"product":{"name":"Gravel Pro","price":129900,"variants":[{"sku":"G-1"},{"sku":"G-2"}]}}}}</script>`, "https://app.example.com/item/1", nil, "G-2"},
		{"hydration#1", fuzzHydrationReaderSpecs[1], `<script>window.__INITIAL_STATE__ = {"title":"State Title"};</script>`, "https://app.example.com/item/1", nil, "State Title"},
		{"xml#0", fuzzXMLReaderSpecs[0], `<?xml version="1.0"?><rss xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><item><title>One</title><link>https://example.com/1</link><dc:creator>Writer A</dc:creator></item><item><title>Two</title></item></channel></rss>`, "https://feeds.example.com/rss", nil, "Writer A"},
		{"delimited#0", fuzzDelimitedSpecs[0], "name,value\nalpha,1200\nbeta,34.5\n", "https://data.example.com/export.csv", nil, "beta"},
		{"delimited#1", fuzzDelimitedSpecs[1], "a\tb\tc\n1\t2\t3\n", "https://data.example.com/export.tsv", nil, "| a |"},
		{"emitter", fuzzEmitterSpec, `{"title":"Pkg","author":{"name":"A"},"status":"1","tags":["a","b"],"attrs":{"color":"red"},"releases":[{"version":"1.0","date":"2024-01-01","url":"https://example.com/r1"},{"version":"2.0","date":"2025-01-01"}],"rows":[{"group":"g1","name":"n1"}],"total":99,"id":"42"}`, "https://example.com/item/42", map[string]string{"id": "42"}, "2.0"},
		{"emitter/rootArray", fuzzEmitterSpec, `[{"name":"one"},{"name":"two"}]`, "https://example.com/item/42", nil, "two"},
	}
	for _, c := range cases {
		doc, ok := Execute(c.spec, Input{Body: c.body, URL: c.url, Params: c.params}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Errorf("%s: expected a document, got ok=%v", c.label, ok)
			continue
		}
		if !strings.Contains(doc.Markdown, c.needle) {
			t.Errorf("%s: Markdown is missing %q:\n%s", c.label, c.needle, doc.Markdown)
		}
	}
}
