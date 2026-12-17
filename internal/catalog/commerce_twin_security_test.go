package catalog

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func hasUnescapedClickableEvilLinkCommerce(s string) bool {
	// Match `[label](https://evil.example...)` ONLY when neither `[` nor `]` is backslash-escaped (`\[` / `\]`).
	return regexp.MustCompile(`(?:^|[^\\])\[[^\]\\\n]*\](?:\\)*\(\s*https?://evil\.example`).MatchString(s)
}

// TestR10P3CommerceTwinEscapes... runs the R10 P3 hostile payloads through the declarative commerce twin path
// (extract's commerce registry, which internal/catalog fills). Before batch 14 this test pinned the Go-only
// formatCommerceTwinGo; the Go node now formats commerce twins with the internal/catalog formatters production serves.
func TestR10P3CommerceTwinEscapesWithoutStrippingSKUsOrTitlesAndBlocksInjectedHeadingsLinksImages(t *testing.T) {
	reInjectedHeading := regexp.MustCompile(`(?m)^#{1,6}[ \t]+.*(?:Injected|Pwned|EvilHeading)`)

	const trickySKU = "SKU-`PRO`|v2[A]<1>#9"
	const trickyTitle = "Widget #1 [Deluxe] `Gen2` | <Fast> & # Injected"

	shopifyPayload, err := json.Marshal(map[string]any{
		"product": map[string]any{
			"title":        trickyTitle,
			"vendor":       "Acme [Vendor](https://evil.example/vendor) <script>alert(1)</script>",
			"product_type": "Hardware\n# EvilHeading",
			"tags":         "winter, [Promo](https://evil.example/tag), # InjectedTag, <svg onload=1>",
			"published_at": "2026-03-15T10:00:00Z\n# Pwned\n[click](https://evil.example/date) <img src=x onerror=1>",
			"updated_at":   "2026-03-16T12:00:00Z [upd](https://evil.example/upd)",
			"options": []any{
				map[string]any{
					"name":   "Size [Chart](https://evil.example/opt)",
					"values": []any{"Small | Medium", "`Large` <XL>"},
				},
			},
			// Put non-public URLs FIRST so safeImgs[0] proves all 5 unsafe URLs were dropped and // was upgraded to https://!
			"images": []any{
				map[string]any{"src": "http://cdn.shopify.com/s/files/1/insecure-http.jpg"},
				map[string]any{"src": "https://127.0.0.1/loopback.jpg"},
				map[string]any{"src": "https://169.254.169.254/latest/meta-data/iam"},
				map[string]any{"src": "https://localhost/internal.jpg"},
				map[string]any{"src": "javascript:alert(1)"},
				map[string]any{"src": "//cdn.shopify.com/s/files/1/protocol-rel.jpg"},
			},
			"variants": []any{
				map[string]any{
					"title":     "Blue | [Link](https://evil.example/var) <b onload=1>",
					"sku":       trickySKU,
					"price":     "29.99",
					"available": true,
				},
			},
			"body_html": `<h1>EvilHeading</h1><p>Great jacket. <a href="https://evil.example/phish">Claim Prize</a></p>` +
				"\n# Injected Markdown Heading\n[Markdown Phish](https://evil.example/md)\n<script>stealCookies()</script>",
		},
	})
	if err != nil {
		t.Fatalf("marshal shopifyPayload: %v", err)
	}

	doc, ok := extract.FormatJSONWithExtractSpec(string(shopifyPayload), extract.DeclarativeExtractSpec{CommerceMode: "shopify_product"}, nil, "https://shop.example.com/products/widget")
	if !ok || doc == nil {
		t.Fatal("expected the shopify_product commerce twin to succeed")
	}

	recJSON, _ := json.Marshal(doc.Records)
	for _, checkMD := range []string{doc.Markdown, extract.SanitizeScrapedMarkdown(doc.Markdown)} {
		if strings.IndexByte(checkMD, '<') >= 0 {
			t.Fatalf("SECURITY (P3): raw `<` survived in commerce Markdown:\n%s", checkMD)
		}
		// Every structured field (title, vendor, type, tags, variant titles and SKUs) is escaped inline: no injected
		// heading after the H1 and no clickable link before the description section.
		structured, desc, hasDesc := strings.Cut(checkMD, "\n## Product Details\n")
		if !hasDesc {
			t.Fatalf("expected a Product Details section:\n%s", checkMD)
		}
		if mdLines := strings.Split(structured, "\n"); len(mdLines) > 1 && reInjectedHeading.MatchString(strings.Join(mdLines[1:], "\n")) {
			t.Fatalf("SECURITY (P3): injected ATX heading survived in commerce structured fields:\n%s", checkMD)
		}
		if hasUnescapedClickableEvilLinkCommerce(structured) {
			t.Fatalf("SECURITY (P3): injected clickable Markdown link survived in commerce structured fields:\n%s", checkMD)
		}
		// SKU and title characters are ESCAPED, NOT stripped.
		for _, mustKeepToken := range []string{"SKU-", "\\`PRO\\`", `\|v2`, `\[A\]`, "&lt;1", `\#9`, `Widget \#1`, `\# Injected`} {
			if !strings.Contains(structured, mustKeepToken) {
				t.Fatalf("expected commerce output to preserve escaped token %q without stripping characters, got:\n%s", mustKeepToken, checkMD)
			}
		}
		// The description is merchant HTML converted to Markdown (internal/catalog ConvertCommerceHTMLFragmentToMD),
		// as production has always served it: scripts are dropped, while merchant headings and links stay live
		// Markdown, as in any page scrape. Pinned both ways so a change to that policy is deliberate.
		if strings.Contains(desc, "stealCookies") {
			t.Fatalf("SECURITY (P3): script body leaked into the description:\n%s", checkMD)
		}
		if !strings.Contains(desc, "# EvilHeading") || !strings.Contains(desc, "[Claim Prize](https://evil.example/phish)") {
			t.Fatalf("description HTML is no longer converted to Markdown as production serves it:\n%s", checkMD)
		}
		for _, forbiddenImg := range []string{"insecure-http.jpg", "127.0.0.1", "169.254.169.254", "localhost", "javascript:"} {
			if strings.Contains(checkMD, forbiddenImg) || strings.Contains(string(recJSON), forbiddenImg) {
				t.Fatalf("SECURITY (P3): non-public image URL %q leaked into commerce output:\n%s\n%s", forbiddenImg, checkMD, recJSON)
			}
		}
	}
	// The 5 non-public image URLs are dropped from the record and //cdn.shopify.com/... is upgraded to https://.
	if !strings.Contains(string(recJSON), "https://cdn.shopify.com/s/files/1/protocol-rel.jpg") {
		t.Fatalf("expected the protocol-relative public image upgraded to HTTPS in the record:\n%s", recJSON)
	}

	// Also verify WooCommerce single product & catalog modes escape titles, SKUs, dates, and descriptions identically.
	wooCatalogPayload, _ := json.Marshal([]any{
		map[string]any{
			"name":              "Woo #1 [Item](https://evil.example/woo) `X` | <Y>",
			"sku":               trickySKU,
			"date_created":      "2026-04-01\n# Injected Date Heading",
			"on_sale":           true,
			"is_in_stock":       true,
			"prices":            map[string]any{"price": "1999", "currency_minor_unit": 2, "currency_symbol": "$"},
			"categories":        []any{map[string]any{"name": "[Cat](https://evil.example/cat) <svg>"}},
			"short_description": "<h2>EvilHeading</h2><a href=\"https://evil.example/woo-desc\">Click</a>\n# Injected\n[bad](https://evil.example/woo2)",
		},
	})
	wooDoc, ok := extract.FormatJSONWithExtractSpec(string(wooCatalogPayload), extract.DeclarativeExtractSpec{CommerceMode: "woocommerce_catalog_page"}, nil, "https://woo.example.com/shop")
	if !ok || wooDoc == nil {
		t.Fatal("expected the woocommerce_catalog_page commerce twin to succeed")
	}
	if strings.IndexByte(wooDoc.Markdown, '<') >= 0 ||
		reInjectedHeading.MatchString(wooDoc.Markdown) ||
		hasUnescapedClickableEvilLinkCommerce(wooDoc.Markdown) ||
		!strings.Contains(wooDoc.Markdown, "\\`PRO\\`") ||
		!strings.Contains(wooDoc.Markdown, `Woo \#1`) {
		t.Fatalf("unexpected WooCommerce catalog output:\n%s", wooDoc.Markdown)
	}
}
