package catalog

import (
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func sweepHTMLToMD(frag, base string) (string, []string) {
	doc := extract.ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", extract.FullExtractOptions{
		BaseURL:       base,
		IncludeImages: true,
		IsFragment:    true,
	})
	return doc.Markdown, doc.Links
}

func readSweepFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Regression (live sweep, demo.spreecommerce.org): the Next.js App Router storefront's RSC Flight payload carries the
// inline error-page CSS (`body{color:#000...}.next-error-h1{...}`), Tailwind `className` strings and JSON-LD `__html`
// blobs as plain string leaves. SSR-hydration recovery surfaced them as page prose (contentSource ssr-hydration),
// replacing the spree-solidus product. The adapter must keep emitting the product and hydration must never emit
// style/class/JSON leaves.
func TestSpreeNextjsProductAdapterAndHydrationIgnoreStyleTokens(t *testing.T) {
	raw := readSweepFixture(t, "spree_nextjs_product.html")
	const pageURL = "https://demo.spreecommerce.org/us/en/products/espresso-barista-kit"

	res, ok := extract.ApplyDeclarativeHTMLExtractor(raw, pageURL, "", nil)
	if !ok || res == nil || res.ExtractorID != "spree-solidus" {
		t.Fatalf("spree-solidus did not fire: ok=%v res=%+v", ok, res)
	}
	if res.Title != "Espresso Barista Kit" {
		t.Fatalf("title = %q", res.Title)
	}
	for _, want := range []string{
		"# Espresso Barista Kit",
		"`ESPRESSO-BARISTA-KIT-BLACK`",
		"USD 59.99",
		"58mm calibrated tamper, a rubber-lined knock box and a 600ml stainless milk jug",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("adapter markdown missing %q:\n%s", want, res.Markdown)
		}
	}
	if len(res.Records) != 1 {
		t.Fatalf("expected one product record, got %d", len(res.Records))
	}

	hyd := extract.RecoverSSRHydrationContent(raw, pageURL, sweepHTMLToMD)
	if hyd == nil {
		t.Fatal("expected RSC hydration result (storefront copy) on fixture")
	}
	for _, banned := range []string{
		"next-error-h1",
		"body{color:#000",
		"inline-flex shrink-0",
		"focus-visible:",
		`{"@context"`,
	} {
		if strings.Contains(hyd.Markdown, banned) {
			t.Fatalf("hydration markdown leaked style/class/JSON token %q:\n%s", banned, hyd.Markdown)
		}
	}
	if !strings.Contains(hyd.Markdown, "production-ready, open-source storefront") {
		t.Fatalf("hydration dropped genuine prose:\n%s", hyd.Markdown)
	}
}

// Regression (live sweep, trice-co.com): platform squarespace was detected but squarespace-commerce never fired.
// The page's only early commerce markers (`ProductItem`, `"productType"`) live inside the 80 KB static-context
// <script>, which the universal adapter scan strips, and ~700 KB of gallery markup pushes every DOM marker past the
// 120 KB probe. The `?format=json-pretty` twin is Disallowed by this store's robots.txt, so the HTML/JSON-LD fallback
// is the only honest path and must fire.
func TestSquarespaceProductPageFiresBehindLargeGallery(t *testing.T) {
	raw := readSweepFixture(t, "squarespace_product_page.html")
	start := strings.Index(raw, "<!--GALLERY-->")
	end := strings.Index(raw, "<!--/GALLERY-->")
	if start < 0 || end < start {
		t.Fatal("fixture gallery markers missing")
	}
	figure := raw[start+len("<!--GALLERY-->") : end]
	// Re-expand the gallery to the live page's size (~700 KB of lightbox/figure markup before the product block).
	page := raw[:start] + strings.Repeat(figure, 700_000/len(figure)+1) + raw[end:]
	if len(page) < 700_000 {
		t.Fatalf("expanded page too small: %d", len(page))
	}
	const pageURL = "https://trice-co.com/shop/p/pink-flare-leggings"

	if !IsSquarespaceCommerceHTMLOrHeaders(page, nil) {
		t.Fatal("expected Squarespace commerce detection")
	}
	res, ok := extract.ApplyDeclarativeHTMLExtractor(page, pageURL, "", nil)
	if !ok || res == nil || res.ExtractorID != "squarespace-commerce" {
		t.Fatalf("squarespace-commerce did not fire: ok=%v res=%+v", ok, res)
	}
	if res.Title != "Pink Flare Leggings" {
		t.Fatalf("title = %q, want the product heading", res.Title)
	}
	for _, want := range []string{"# Pink Flare Leggings", "USD 65.00", "moiré op art print", "UPF 50+"} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, res.Markdown)
		}
	}
	if len(res.Records) != 1 {
		t.Fatalf("expected one product record, got %d", len(res.Records))
	}

	// A non-commerce Squarespace page whose only "commerce-ish" token is the blog-shared `data-item-id`
	// deep in the page must still not be treated as a store.
	blog := `<!doctype html><html><head><!-- This is Squarespace. --><title>Journal</title></head><body>` +
		strings.Repeat(`<article class="blog-item"><p>Notes from the studio.</p></article>`, 3000) +
		`<div data-item-id="abc">Post</div></body></html>`
	if IsSquarespaceCommerceHTMLOrHeaders(blog, nil) {
		t.Fatal("non-commerce Squarespace blog wrongly detected as a store")
	}
}
