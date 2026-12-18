package extract

import (
	"strings"
	"testing"
)

// The pages below are cut down from production pages that a release read badly.

func TestProductionPageProseKeepsStructure(t *testing.T) {
	const page = `<html><head><title>REVEL RELAUNCH! | Revel Bikes</title><meta name="description" content="We are back."></head><body>
<div class="cart-drawer"><p>Have an account? Log in to check out faster.</p><p>Front Travel: 170mm Rear Travel: 165mm</p></div>
<main><h1>REVEL RELAUNCH!</h1><h2>Where things stand now</h2>
<p>Home base is now Golden, Colorado, with a showroom.</p>
<ul><li>Bikes and frames ship direct to riders around the world.</li><li>The lifetime warranty covers every bike ever sold.</li></ul>
<p>The founders</p></main></body></html>`
	res, _ := ApplyDeclarativeHTMLExtractor(page, "https://revelbikes.com/blogs/news-1/revel-relaunch", "", nil)
	if res == nil || res.ExtractorID != "mtb-geometry-brands" {
		t.Fatalf("want mtb-geometry-brands, got %+v", res)
	}
	for _, want := range []string{"\n## Where things stand now\n", "\nHome base is now Golden, Colorado, with a showroom.\n", "\n- Bikes and frames ship direct", "The founders"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("missing %q in:\n%s", want, res.Markdown)
		}
	}
	if strings.Contains(res.Markdown, "Log in to check out faster") {
		t.Errorf("text outside <main> must be left out:\n%s", res.Markdown)
	}
	if n := strings.Count(res.Markdown, "# REVEL RELAUNCH!"); n != 1 {
		t.Errorf("want the page title once, got %d:\n%s", n, res.Markdown)
	}
}

func TestVendorMarkersMatchWholeNamesOnly(t *testing.T) {
	const prose = `<p>This folding bike has a precise rear hub motor, a battery that lifts out, and wide tyres for rough paths.</p>`
	for _, tc := range []struct{ name, adapter, url, marker string }{
		{"theme class", "acalog", "https://www.example.com/reviews/folding-bike", `<div class="jeg_postblock_content">x</div>`},
		{"newsletter class", "acalog", "https://www.example.com/product/gauge", `<div id="newsletter-block_content-41-form">x</div>`},
		{"random token", "finalsite", "https://www.example.com/pages/faqs", `<meta name="t" content="Ercz/gczfEimrE/fs/bOuq29Zmn8tloORaX">`},
		{"precision", "company-newsrooms", "https://www.example.com/collections/parts", `<script type="application/ld+json">{"@type":"Article","headline":"Parts guide","url":"https://www.example.com/a","datePublished":"2026-01-02"}</script><p>From batteries to precision-engineered frames and decision_trees.</p>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := `<html><head><title>Folding bike review</title><meta property="og:title" content="Folding bike review"></head><body><article><h1>Folding bike review</h1><time datetime="2026-01-02">January 2, 2026</time>` + tc.marker + prose + `</article></body></html>`
			if res, _ := ApplyDeclarativeHTMLExtractor(page, tc.url, "", nil); res != nil && res.ExtractorID == tc.adapter {
				t.Fatalf("%s must not claim an unrelated page:\n%s", tc.adapter, res.Markdown)
			}
		})
	}
}

func TestProductionFoxProductKeepsLongDetails(t *testing.T) {
	long := strings.Repeat("<p>Optimized air spring reduces friction and bind under dynamic load.</p>", 60)
	page := `<html><head><title>38 Fork | FOX</title></head><body><main><h1>38 Fork</h1><p>$1,259.00</p>` + long +
		`<p>Composure in the chaos.</p><table><tr><th>PART NUMBER</th><td>910-21-411</td></tr><tr><th>SERIES</th><td>Performance Elite</td></tr><tr><th>RAKE</th><td>44mm</td></tr></table></main></body></html>`
	res, _ := ApplyDeclarativeHTMLExtractor(page, "https://ridefox.com/products/fox-38", "", nil)
	if res == nil || res.ExtractorID != "fox-ridefox" {
		t.Fatalf("want fox-ridefox, got %+v", res)
	}
	for _, want := range []string{"## Details", "$1,259.00", "Composure in the chaos."} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("missing %q in:\n%.600s", want, res.Markdown)
		}
	}
}
