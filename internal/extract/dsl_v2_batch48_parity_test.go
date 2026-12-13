package extract

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type b48IdentityPage struct {
	adapter, mode, url, page string
	sortRows                 bool // the Go read <dl> rows from a map and sorted their lowercased names
}

// Every text between two section signs is one slot that the sweep and the fuzz replace.
var b48IdentityPages = []b48IdentityPage{
	{"gs1-us-datahub", "gs1_us_html", "https://www.gs1us.org/tools/lookup", `<html><head><title>§Desk Lamp§ </title><meta name="description" content="§Summary for a lamp.§"></head><body><main><h1>§Lumo Desk Lamp§</h1>
<p>§Find and verify products, companies and locations here.§</p><p>§too short§</p><dl><dt>§GTIN:§</dt><dd>§4006381333931§</dd><dt>§Company Name§</dt><dd>§Lumo GmbH§</dd></dl>
<table><tr><th>§GLN§</th><td>§0012000000008§</td></tr><tr><th>§Company Name§</th><td>§Other§</td></tr><tr><th>§UPC§</th><td>§0 12000 16115 5§</td></tr></table></main></body></html>`, true},
	{"open-icecat", "open_icecat_html", "https://icecat.biz/en/p/lumo/l-8812/lamp-1.html", `<html><head><title>§Lumo L-8812 lamp§ | Icecat</title><meta property="og:description" content="§Product sheet for a lamp.§"><script type="application/ld+json">{"@type":"Product","name":"§Lumo L-8812§","gtin13":"§4006381333931§","brand":{"@type":"Brand","name":"§Lumo§"},"mpn":"§L-8812§","description":"§A warm lamp.§"}</script></head><body><main><h1>§Lumo lamp§</h1>
<table><tr><th>§Power§</th><td>§5 W§</td></tr><tr><th>§EAN§</th><td>§4006381333931§</td></tr></table></main></body></html>`, false},
	{"open-icecat", "open_icecat_html", "https://icecat.biz/en/p/lumo/l-8812/lamp-2.html", `<html><head><title>§Lumo L-8812 lamp§</title><meta name="description" content="§Product sheet for a lamp.§"></head><body><h1>§Lumo lamp§</h1><table><tr><td>§GTIN§</td><td>§4006381333931§</td></tr></table></body></html>`, false},
	{"upcitemdb-barcodelookup", "upcitemdb_barcodelookup_html", "https://www.upcitemdb.com/upc/012000161155", `<html><head><title>§UPC 012000161155 - Lamp§</title><meta name="description" content="§UPC 012000161155 is a lamp.§"></head><body><main><h1>§Lumo Desk Lamp§</h1><table class="detail-list"><tr><td>§UPC-A:§</td><td>§0 12000 16115 5§</td></tr><tr><td>§Brand:§</td><td>§Lumo§</td></tr><tr><td>§Model #:§</td><td>§L-8812§</td></tr><tr><td>§Category:§</td><td>§Lamps§</td></tr></table></main></body></html>`, false},
	{"open-product-wikidata-gtin", "open_product_wikidata_html", "https://opengtindb.org/lamp", `<html><head><title>§Lumo lamp§</title><meta name="description" content="§A warm lamp.§"></head><body><h1>§Desk Lamp§</h1><table><tr><td>§EAN:§</td><td>§4006381333931§</td></tr><tr><td>§Maker§</td><td>§Lumo§</td></tr></table></body></html>`, false},
	{"energy-star", "energy_star_html", "https://www.energystar.gov/product/1", `<html><head><title>§Fridge§</title><meta name="description" content="§A certified fridge.§"></head><body><main><h1>§Lumo Fridge 300§</h1><p>§This fridge saves energy every day of the year.§</p><dl><dt>§Volume§</dt><dd>§300 L§</dd><dt>§Annual Energy§</dt><dd>§250 kWh§</dd></dl><table><tr><th>§Width§</th><td>§60 cm§</td></tr><tr><th>§Depth§</th><td>§65 cm§</td></tr></table></main></body></html>`, true},
	{"fcc-test-report", "fcc_test_report_html", "https://apps.fcc.gov/oetcf/eas/reports/GenericSearchResult.cfm?fcc_id=ABC-123", `<html><head><title>§OET Exhibits§</title></head><body><h1>§Equipment Authorization FCC ID: XYZ-9§</h1><table><tr><td>§Frequency§</td><td>§2402 - 2480 MHz§</td></tr><tr><td>§Power§</td><td>§1 W§</td></tr></table><a href="§/eas/GetApplicationAttachment.html?id=1§">§Test Report§</a><a href="§https://apps.fcc.gov/a.pdf§">§Manual§</a><a href="§/ViewExhibitReport.cfm?id=2§">§Exhibit§</a></body></html>`, false},
	{"fcc-id", "fcc_id_html", "https://fccid.io/ABC-123", `<html><head><title>§FCC ID ABC-123§</title><meta name="description" content="§A radio lamp.§"></head><body><main><h1>§FCC ID ABC-123 lamp§</h1><p>§Grantee: Lumo GmbH.§</p><p>§short§</p><table><tr><th>§Frequency Range§</th><td>§2402 - 2480 MHz§</td></tr><tr><th>§Power§</th><td>§1 W§</td></tr></table><a href="§/ABC-123/User-Manual/1.pdf§">§User Manual§</a><a href="§/ABC-123/Test-Report/2§">§Report§</a><a href="§/ABC-123/ViewExhibitReport.cfm?id=2§">§Exhibit§</a><a href="§/about§">§About§</a></main></body></html>`, false},
}

var b48IdentityTexts = []string{
	"", "   ", "Plain text", "a | b", "[site](https://example.org/x)", "# not a heading", "*star* _under_ `tick`", "Tom &amp; Jerry &lt;3", "line one\nline two", strings.Repeat("long words here ", 40),
	"{title}", "0", "GTIN", "ean code", "Brand", "Model", "Category:", "40112002", "0140328726", "4006381333931", "0 12000 16115 5", "0-14-032872-6", "B08N5WRWNW", "https://example.org/Test-Report/a.pdf?x=1", "http://example.org/a.pdf", "#exhibit", "FCC ID: QQ-77", "search", "Icecat", "Product not found", "Wörter über Straße",
}

// The Go printed "-" for an empty cell; the specs leave out rows that carry nothing.
var (
	b48IdentityDash       = regexp.MustCompile(`(?m)^\|(?: - \|.*| .* \| - \|)\n?`)
	b48IdentityEmptyTable = regexp.MustCompile(`\n\n## [^\n]+\n\n\|[^\n]+\n\| --- \| --- \|(?:\n(\n)|\n*\z)`)
	b48IdentityBlank      = regexp.MustCompile(`\n\s*(?:\n|\z)`)
	// Pages the shared guard refuses and the Go did not: a bare "search" title, a not-found heading, and a small page
	// with maintenance wording.
	b48IdentityRefused = regexp.MustCompile(`(?i)<title>search\s*</title>|<h1>(?:page|product) not found</h1>|temporarily unavailable`)
)

func b48IdentityText(res, legacy *DeclarativePostFetchResult, sortRows bool) string {
	if res == nil {
		return "nil"
	}
	md, desc := b48IdentityDash.ReplaceAllString(res.Markdown, ""), res.Description
	md = b48IdentityEmptyTable.ReplaceAllString(md, "$1$1")
	md = strings.NewReplacer("] (", "](", ": |", " |", ":**", "**").Replace(strings.ReplaceAll(md, `\`, ""))
	if res.ExtractorID == "fcc-id" {
		desc = "" // the spec prefers the page's own summary to its first grant note
	}
	md = strings.TrimSpace(b48IdentityBlank.ReplaceAllString(md, "\n"))
	if sortRows {
		lines := strings.Split(strings.ToLower(md), "\n")
		slices.Sort(lines)
		md = strings.Join(lines, "\n")
	}
	recs := make([]map[string]any, len(res.Records))
	for i, r := range res.Records {
		recs[i] = maps.Clone(r)
		maps.DeleteFunc(recs[i], func(k string, _ any) bool { _, had := legacy.Records[i][k]; return !had })
	}
	raw, _ := json.Marshal(recs)
	return fmt.Sprintf("title %s\ndescription %s\nauthor %s\nlinks %q replace %v\n%s\n%s", strings.TrimSpace(res.Title), desc, res.Author, res.Links, res.ReplaceLinks, md, raw)
}

func b48IdentityCompare(t *testing.T, p b48IdentityPage, label, page string) bool {
	t.Helper()
	legacy := b48FrozenWave3GTINIdentityRunHTML(p.mode, page, p.url, p.adapter)
	spec := ApplyAdapterDSLV2HTML(p.adapter, page, p.url)
	if legacy == nil {
		// The Go refused every page with Cloudflare's passive script, and one with an empty app mount, whatever its content.
		if spec != nil && !strings.Contains(page, "cdn-cgi/challenge-platform") && !strings.Contains(page, `<div id="root"></div><table>`) {
			t.Errorf("%s %s: only the spec accepts the page\n%s\n--- page\n%s", p.adapter, label, spec.Markdown, page)
		}
		return false
	}
	if spec == nil && b48IdentityRefused.MatchString(page) {
		return false
	}
	if p.adapter == "upcitemdb-barcodelookup" && spec != nil && legacy.Records[0]["model"] != nil && spec.Records[0]["model"] == nil {
		// The Go repeated the barcode as the model number.
		model := legacy.Records[0]["model"].(string)
		if strings.NewReplacer(" ", "", "-", "").Replace(model) != legacy.Records[0]["gtin"] {
			t.Errorf("%s %s: lost the model %q", p.adapter, label, model)
		}
		legacy.Markdown = strings.Replace(legacy.Markdown, "- **Model**: "+model+"\n", "", 1)
		legacy.Markdown = strings.Replace(legacy.Markdown, "\n- **Model**: "+model+"\n", "\n", 1)
		delete(legacy.Records[0], "model")
	}
	if want, got := b48IdentityText(legacy, legacy, p.sortRows), b48IdentityText(spec, legacy, p.sortRows); want != got {
		t.Errorf("%s %s: output differs\n--- Go\n%s\n--- spec\n%s\n--- page\n%s", p.adapter, label, want, got, page)
	}
	return true
}

// b48IdentitySkip leaves out links with "<": the spec percent-encodes it, the Go printed an entity.
func b48IdentitySkip(before, text string) bool {
	return strings.Contains(text, "&lt;") && strings.HasSuffix(before, `href="`)
}

func b48Escape(slot, x string) string {
	if slot == "ld" {
		raw, _ := json.Marshal(x)
		return string(raw[1 : len(raw)-1])
	}
	return strings.NewReplacer(`"`, "&quot;", "<", "&lt;").Replace(x)
}

// b48Slots splits a page into text pieces (even) and slots (odd), and tells which slots are inside JSON-LD.
func b48Slots(page string) (pieces []string, kind []string) {
	pieces = strings.Split(page, "§")
	kind = make([]string, len(pieces))
	inLD := false
	for i, p := range pieces {
		if i%2 == 0 {
			if strings.Contains(p, "ld+json") {
				inLD = true
			}
			if strings.Contains(p, "</script>") {
				inLD = false
			}
		} else if inLD {
			kind[i] = "ld"
		}
	}
	return pieces, kind
}

func TestDSLV2Batch48IdentitySweep(t *testing.T) {
	for _, p := range b48IdentityPages {
		t.Run(p.adapter, func(t *testing.T) {
			pieces, kind := b48Slots(p.page)
			if !b48IdentityCompare(t, p, "seed", strings.Join(pieces, "")) {
				t.Errorf("the seed page must give a card")
			}
			for i := 1; i < len(pieces); i += 2 {
				for _, x := range b48IdentityTexts {
					if b48IdentitySkip(pieces[i-1], x) {
						continue
					}
					c := slices.Clone(pieces)
					c[i] = b48Escape(kind[i], x)
					b48IdentityCompare(t, p, fmt.Sprintf("slot %q = %.30q", pieces[i], x), strings.Join(c, ""))
				}
			}
		})
	}
}

var b48Tag = regexp.MustCompile(`(?s)<(?:tr|p|dl|h1|table|meta|a|script)\b[^>]*>.*?(?:</(?:tr|p|dl|h1|table|a|script)>|$)`)

func TestDSLV2Batch48IdentityFuzz(t *testing.T) {
	for seed, p := range b48IdentityPages {
		t.Run(p.adapter, func(t *testing.T) {
			rng := rand.New(rand.NewSource(int64(4848 + seed)))
			cards, trials := 0, 1500
			for n := range trials {
				pieces, kind := b48Slots(p.page)
				for range rng.Intn(5) {
					i := 1 + 2*rng.Intn(len(pieces)/2)
					if x := b48IdentityTexts[rng.Intn(len(b48IdentityTexts))]; !b48IdentitySkip(pieces[i-1], x) {
						pieces[i] = b48Escape(kind[i], x)
					}
				}
				page := strings.Join(pieces, "")
				for range rng.Intn(3) { // drop or repeat one element
					at := b48Tag.FindAllStringIndex(page, -1)
					if len(at) == 0 {
						break
					}
					e := at[rng.Intn(len(at))]
					if rng.Intn(2) == 0 {
						page = page[:e[0]] + page[e[1]:]
					} else {
						page = page[:e[1]] + page[e[0]:]
					}
				}
				if b48IdentityCompare(t, p, fmt.Sprintf("trial %d", n), page) {
					cards++
				}
				if t.Failed() {
					return
				}
			}
			if cards < trials/4 {
				t.Errorf("only %d of %d pages gave a card", cards, trials)
			}
		})
	}
}

func TestDSLV2Batch48IdentityShells(t *testing.T) {
	long := "<p>" + strings.Repeat("Real text about a product that is sold here. ", 20) + "</p>"
	bodies := map[string]string{
		"plain":       `<h1>Desk Lamp</h1>` + long,
		"incapsula":   `<h1>Desk Lamp</h1>` + long + `<script src="/_Incapsula_Resource?x=1"></script>`,
		"mitigated":   `<h1>Desk Lamp</h1>` + long + `<p>cf-mitigated</p>`,
		"challenge":   `<h1>Desk Lamp</h1>` + long + `<script src="/cdn-cgi/challenge-platform/x.js"></script>`,
		"moment":      `<h1>Just a moment...</h1><p>Enable JavaScript and cookies to continue</p>`,
		"maintenance": `<h1>Desk Lamp</h1><p>Scheduled maintenance, please come back later today.</p>`,
		"maintained":  `<h1>Desk Lamp</h1><p>This lamp is temporarily unavailable.</p>` + long,
		"emptyRoot":   `<div id="root"></div>`,
		"nextError":   `<html id="__next_error__"><h1>Desk Lamp</h1>` + long,
		"notFound":    `<h1>Page not found</h1>` + long,
		"empty":       ``,
	}
	heads := []string{`<title>Desk Lamp</title>`, `<title>404 Not Found</title>`, `<title>Attention Required! | Cloudflare</title>`, `<title>Desk Lamp</title><meta name="robots" content="noindex, nofollow"><meta name="description" content="A lamp.">`, ``}
	for _, p := range b48IdentityPages {
		for _, name := range slices.Sorted(maps.Keys(bodies)) {
			for i, h := range heads {
				for _, u := range []string{p.url, "https://shop.example.org/lamp", "https://shop.example.org/login", p.url + "/error1"} {
					for _, extra := range []string{"", `<table><tr><td>Width</td><td>5 cm</td></tr></table>`} {
						q := p
						q.url = u
						b48IdentityCompare(t, q, fmt.Sprintf("shell %s %d %s", name, i, u), `<html><head>`+h+`</head><body><main>`+bodies[name]+extra+`</main></body></html>`)
					}
				}
			}
		}
	}
}
