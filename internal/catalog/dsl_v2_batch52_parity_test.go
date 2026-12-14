package catalog

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// b52Shops are the storefronts of batch 52; each reads the Schema.org product of the seeds of batch 48.
var b52Shops = []b48Shop{
	{"headless-commerce", `<meta name="generator" content="commercetools">`, "https://shop.example.com/products/desk-lamp"},
	{"legacy-cart", `<link rel="stylesheet" href="/v/vspfiles/templates/1/css/template.css">`, "https://shop.example.com/product-p/desk-lamp.htm"},
	{"sfcc-demandware", `<script src="/on/demandware.static/Sites-Shop-Site/-/default/js/main.js"></script>`, "https://shop.example.com/p/desk-lamp/8812.html"},
}

func b52Legacy(id, page, pageURL string) *PostFetchSiteResult {
	if id == "sfcc-demandware" {
		return b52ExtractSFCCProductHTML(pageURL, page, "", id)
	}
	return b52ExtractWave2bCommerceHTML(pageURL, page, "", id)
}

var b52Stockless = regexp.MustCompile(`(?i)sold ?out|out ?of ?stock|discontinued`)

// b52Allow: a lone $ names no currency; a product without a code has no handle, and the code of its one offer is its ID.
// The old SFCC code linked the page to itself and took the first offer also when only a later one can be bought.
func b52Allow(lost, seed string) bool {
	switch {
	case strings.Contains(seed, "$") && !strings.Contains(strings.ToUpper(seed), "USD") && (strings.Contains(lost, `.currency: Go "USD"`) || strings.Contains(lost, "Price: USD ")),
		strings.HasPrefix(lost, `link: Go "https://shop.example.com/p/desk-lamp/8812.html"`),
		strings.Contains(lost, `.currency: Go "unknown"`),
		strings.HasPrefix(lost, `text: Go "A warm lamp. one two"`): // the spec keeps the list
		return true
	case strings.Contains(seed, `"sku":"L-8812"`):
		return false
	case strings.HasPrefix(lost, "records[0].productId: "):
		return !strings.HasSuffix(lost, `spec ""`) || strings.Contains(seed, `"sku":"javascript:`)
	case strings.HasPrefix(lost, "records[0].handle: "), strings.HasPrefix(lost, "records[0].variants[0].variantId: "):
		return true
	}
	if strings.Contains(lost, `.price: Go "0"`) || strings.Contains(lost, "- Price: 0.00") {
		return true // an offer without a price comes after one that has a price
	}
	return b52Stockless.MatchString(seed) && (strings.Contains(lost, `.available: Go "false"`) || strings.Contains(lost, "rice: ") || strings.Contains(lost, ".currency: ") || strings.Contains(lost, "601479130405"))
}

func TestDSLV2Batch52CommerceParity(t *testing.T) {
	cases := []b50Case{}
	for _, shop := range b52Shops {
		for i, seed := range b48LDSeeds {
			cases = append(cases, b50Case{fmt.Sprintf("%s schema %d", shop.id, i), shop.id, shop.url, seed, func(j string) string { return b48Page(shop, strings.ReplaceAll(j, "</", `<\/`), "") }, b52Allow})
		}
	}
	cases = append(cases, b50Case{"headless state", "headless-commerce", "https://shop.example.com/products/desk-lamp", `{"id":"p8812","name":"Desk Lamp","sku":"L-8812","brand":{"name":"Lumo"},"description":"A warm desk lamp."}`, func(j string) string {
		return `<html><head><title>Desk Lamp</title><meta name="generator" content="commercetools"></head><body><h1>Desk Lamp</h1><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"product":` + strings.ReplaceAll(j, "</", `<\/`) + `}}}</script></body></html>`
	}, func(lost, seed string) bool {
		return b52Allow(lost, seed) || b50MoreNames.MatchString(seed) || strings.Contains(seed, `"sku":true`) || strings.Contains(seed, `"sku":false`)
	}})
	b50RunAll(t, cases, 300)
}

func TestDSLV2Batch52CommerceShells(t *testing.T) {
	b48Shells(t, b52Shops[:2])
	shop := b52Shops[2]
	for name, page := range map[string]string{
		"no product": b48Page(shop, "", "<h1>Our story</h1><p>We make lamps.</p>"),
		"listing":    b48Page(shop, `{"@type":"ItemList","itemListElement":[{"@type":"ListItem","url":"/a"}]}`, "<h1>Lamps</h1>"),
		"not found":  `<html><head><title>404 Not Found</title>` + shop.head + `</head><body><h1>Not Found</h1></body></html>`,
		"challenge":  `<html><head><title>Just a moment...</title>` + shop.head + `</head><body><div class="challenge-platform">Enable JavaScript</div></body></html>`,
		"other shop": b48Page(b48Shop{head: `<script src="https://cdn.shopify.com/s/a.js"></script>`}, b48LDSeeds[0], ""),
		"empty":      "",
	} {
		if res := extract.ApplyAdapterDSLV2HTML(shop.id, page, shop.url); res != nil {
			t.Errorf("%s %s: accepted\n%s", shop.id, name, res.Markdown)
		}
	}
}

// b52Slot finds every text and every attribute value of a page that a storefront reads.
var b52Slot = regexp.MustCompile(`>([^<>]+)<|\s(?:content|href|value|title|data-pid)="([^"<>]*)"`)

// TestDSLV2Batch52CommerceFixtures changes each text of the fixtures, among them the pages without product data.
func TestDSLV2Batch52CommerceFixtures(t *testing.T) {
	for _, shop := range b52Shops {
		files, _ := filepath.Glob("../extract/adapters/commerce-social/" + shop.id + "/fixtures/*.json")
		failed, cards := 0, 0
		for _, file := range append(files, "microdata") {
			fx := struct{ Mode, InputURL, MockPayload string }{"html", shop.url, b48Page(shop, "", strings.ReplaceAll(b48Microdata, "§", ""))}
			if file != "microdata" {
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if json.Unmarshal(raw, &fx) != nil || fx.Mode != "html" {
					continue
				}
			}
			check := func(label, page string) {
				legacy := b50Legacy(shop.id, page, fx.InputURL)
				if legacy == nil || failed > 5 {
					return
				}
				cards++
				spec := extract.ApplyAdapterDSLV2HTML(shop.id, page, fx.InputURL)
				lost := slices.DeleteFunc(b50Lost(legacy, spec), func(l string) bool { return b52Allow(l, page) || b52FixtureAllow(l, page, fx.InputURL) })
				if len(lost) > 0 {
					failed++
					got := ""
					if spec != nil {
						got = spec.Markdown
					}
					t.Errorf("%s %s\n%s\n--- Go\n%s\n--- spec\n%s", filepath.Base(file), label, strings.Join(lost, "\n"), legacy.Markdown, got)
				}
			}
			check("unchanged", fx.MockPayload)
			for _, m := range b52Slot.FindAllStringSubmatchIndex(fx.MockPayload, -1) {
				a, b := m[2], m[3]
				if a < 0 {
					a, b = m[4], m[5]
				}
				if strings.HasPrefix(strings.TrimSpace(fx.MockPayload[a:b]), "{") {
					continue // the JSON is changed by the parity test
				}
				for _, x := range b48Texts {
					check(fmt.Sprintf("%.40q = %.40q", fx.MockPayload[a:b], x), fx.MockPayload[:a]+html.EscapeString(x)+fx.MockPayload[b:])
				}
			}
		}
		if cards < 100 {
			t.Errorf("%s: the old Go read only %d pages", shop.id, cards)
		}
	}
}

func b52FixtureAllow(lost, page, pageURL string) bool {
	switch {
	case lost == `link: Go "`+pageURL+`", spec "[]"`, strings.Contains(lost, "long words here long words"): // cut at another length
		return true
	case strings.Contains(lost, "## Specifications & Geometry"), strings.Contains(lost, "| Attribute | Value |"):
		return true // a table without a header row keeps its own first row there
	case strings.Contains(pageURL, "route=product"):
		// the first line with a price was the price, also when it was not the price line
		return strings.Contains(lost, "rice: ") || strings.Contains(lost, ".currency: ")
	}
	return strings.Contains(page, "<td></td>") || strings.Contains(page, "<td>  </td>")
}
