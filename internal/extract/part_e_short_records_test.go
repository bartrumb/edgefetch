package extract

import (
	"strings"
	"testing"
)

func TestPartEShortColourAndLocationSlotsKeptWhileNavFooterChromeExcluded(t *testing.T) {
	t.Run("short_colour_and_location_slots_extracted", func(t *testing.T) {
		html := `<!doctype html><html><body>
<header>
  <nav aria-label="Main">
    <a href="/">Home</a>
    <a href="/about">About</a>
    <a href="/pricing">Pricing</a>
    <a href="/docs">Docs</a>
    <a href="/login">Sign in</a>
  </nav>
</header>
<main>
  <section class="catalog-grid">
    <article class="product-card">
      <h3><a href="/items/merino-shell-1">Alpine Merino Shell</a></h3>
      <span class="price">$185</span>
      <span class="swatch-color">Red</span>
      <span class="store-location">NYC</span>
    </article>
    <article class="product-card">
      <h3><a href="/items/merino-shell-2">Harbor Rain Anorak</a></h3>
      <span class="price">$140</span>
      <span class="swatch-color">Navy</span>
      <span class="store-location">SF</span>
    </article>
    <article class="product-card">
      <h3><a href="/items/merino-shell-3">Summit Fleece Pullover</a></h3>
      <span class="price">$98</span>
      <span class="swatch-color">Jet Black</span>
      <span class="store-location">Austin, TX</span>
    </article>
  </section>
</main>
<footer>
  <nav aria-label="Footer">
    <a href="/privacy">Privacy</a>
    <a href="/terms">Terms</a>
    <a href="/cookies">Cookies</a>
    <a href="/contact">Contact</a>
  </nav>
  <p>© 2026 Meadowlark Outdoor Co.</p>
</footer>
</body></html>`

		recs := ExtractListRecords(html, "https://shop.meadowlark.example/outerwear")
		if len(recs) != 3 {
			t.Fatalf("expected exactly 3 product records (excluding nav/footer links), got %d: %+v", len(recs), recs)
		}

		wantColors := []string{"Red", "Navy", "Jet Black"}
		wantLocs := []string{"NYC", "SF", "Austin, TX"}
		forbiddenChrome := []string{"Home", "About", "Pricing", "Docs", "Sign in", "Privacy", "Terms", "Cookies", "Contact", "2026"}

		for i, r := range recs {
			if r.Fields["color"] != wantColors[i] {
				t.Errorf("record[%d] expected Fields[color]=%q, got %v", i, wantColors[i], r.Fields)
			}
			if r.Fields["location"] != wantLocs[i] {
				t.Errorf("record[%d] expected Fields[location]=%q, got %v", i, wantLocs[i], r.Fields)
			}
			for k, v := range r.Fields {
				for _, bad := range forbiddenChrome {
					if strings.EqualFold(strings.TrimSpace(v), bad) || strings.Contains(v, "©") {
						t.Errorf("record[%d] field %q=%q leaked nav/footer chrome %q", i, k, v, bad)
					}
				}
			}
		}
	})

	t.Run("page_with_only_nav_header_and_footer_yields_zero_records", func(t *testing.T) {
		chromeOnlyHTML := `<!doctype html><html><body>
<header>
  <nav>
    <ul>
      <li><a href="/">Home</a></li>
      <li><a href="/products">Products</a></li>
      <li><a href="/pricing">Pricing</a></li>
      <li><a href="/blog">Blog</a></li>
      <li><a href="/careers">Careers</a></li>
    </ul>
  </nav>
</header>
<main>
  <h1>About Our Workshop</h1>
  <p>We repair steel commuter frames and build custom dynamo wheels in small batches.</p>
</main>
<footer>
  <ul>
    <li><a href="/privacy">Privacy Policy</a></li>
    <li><a href="/terms">Terms of Service</a></li>
    <li><a href="/security">Security</a></li>
    <li><a href="/status">Status</a></li>
  </ul>
  <small>© 2026 Spokes &amp; Lantern LLC</small>
</footer>
</body></html>`

		if recs := ExtractListRecords(chromeOnlyHTML, "https://spokes.example/about"); len(recs) != 0 {
			t.Fatalf("expected 0 records on nav/footer + prose page, got %d: %+v", len(recs), recs)
		}
	})
}
