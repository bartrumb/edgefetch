package extract

import (
	"net/url"
	"strings"
	"testing"
)

func TestResolveLearnedShopifyTwinProductAndCollection(t *testing.T) {
	// Static resolution for an unlisted custom domain stays false.
	if m, ok := ResolveDeclarativeTwin("https://www.unlisted-store.example/products/thing"); ok {
		t.Fatalf("static resolver must not match unlisted custom domain: %+v", m)
	}

	// Learned product twin uses preferredHost directly, prefers .js with .json fallback, and carries 2s pacing.
	m, ok := ResolveLearnedShopifyTwin("https://www.unlisted-store.example/products/carbon-road-frame?country=ca", "unlisted-store.example")
	if !ok || m == nil {
		t.Fatal("expected learned Shopify product twin to resolve")
	}
	if m.AdapterID != "shopify" {
		t.Fatalf("AdapterID=%q, want shopify", m.AdapterID)
	}
	if m.FetchURL != "https://unlisted-store.example/products/carbon-road-frame.js?country=CA" {
		t.Fatalf("FetchURL=%q", m.FetchURL)
	}
	if m.FallbackFetchURL != "https://unlisted-store.example/products/carbon-road-frame.json?country=CA" {
		t.Fatalf("FallbackFetchURL=%q", m.FallbackFetchURL)
	}
	if m.MinIntervalMs != 2000 {
		t.Fatalf("MinIntervalMs=%d, want 2000", m.MinIntervalMs)
	}

	// Same-store www. <-> apex redirects are trusted; foreign hosts and *.myshopify.com tenants are rejected.
	if !m.ValidateRedirectTarget("https://www.unlisted-store.example/products/carbon-road-frame.js") {
		t.Fatal("expected apex -> www redirect on same custom store to be trusted")
	}
	if m.ValidateRedirectTarget("https://evil.example/products/carbon-road-frame.js") {
		t.Fatal("foreign redirect host must be rejected")
	}
	if m.ValidateRedirectTarget("https://evil-tenant.myshopify.com/products/carbon-road-frame.js") {
		t.Fatal("myshopify.com tenant redirect must be rejected")
	}

	// Formats both Ajax .js and /products/<h>.json payloads via Shopify's dslV2 formatter.
	jsPayload := `{"id":9003,"title":"Carbon Road Frame","handle":"carbon-road-frame","vendor":"Synthetic Frames","type":"Frames","price":249900,"available":true,"tags":["carbon","road"],"variants":[{"id":90031,"title":"56cm","sku":"SYN-FRM-56","price":249900,"compare_at_price":279900,"available":true},{"id":90032,"title":"58cm","sku":"SYN-FRM-58","price":249900,"available":false}],"description":"<p>Synthetic carbon frame.</p>"}`
	doc, ok := m.Format(jsPayload)
	if !ok || doc == nil || !strings.Contains(doc.Title, "Carbon Road Frame") || !strings.Contains(doc.Markdown, "SYN-FRM-56") || !strings.Contains(doc.Markdown, "Out of Stock") {
		t.Fatalf("unexpected .js formatted doc: ok=%v doc=%+v", ok, doc)
	}

	jsonPayload := `{"product":{"id":9001,"title":"Trailhead Commuter E-Bike","handle":"trailhead-commuter-e-bike","vendor":"Synthetic Cycles","product_type":"E-Bikes","body_html":"<p>A synthetic commuter e-bike.</p>","variants":[{"id":90011,"title":"M","sku":"SYN-CMT-M","price":"1899.00","compare_at_price":"2099.00","available":true}]}}`
	docJSON, ok := m.Format(jsonPayload)
	if !ok || docJSON == nil || !strings.Contains(docJSON.Title, "Trailhead Commuter E-Bike") || !strings.Contains(docJSON.Markdown, "SYN-CMT-M") {
		t.Fatalf("unexpected .json formatted doc: ok=%v doc=%+v", ok, docJSON)
	}

	// Collection URL with leading locale and country query.
	col, ok := ResolveLearnedShopifyTwin("https://www.unlisted-store.example/en-us/collections/new-arrivals?country=ca", "unlisted-store.example")
	if !ok || col == nil {
		t.Fatal("expected learned Shopify collection twin to resolve")
	}
	parsedCol, err := url.Parse(col.FetchURL)
	if err != nil || parsedCol.Host != "unlisted-store.example" || parsedCol.Path != "/collections/new-arrivals/products.json" ||
		parsedCol.Query().Get("limit") != "50" || parsedCol.Query().Get("country") != "CA" {
		t.Fatalf("unexpected collection FetchURL=%q", col.FetchURL)
	}
}

func TestResolveLearnedShopifyTwinRejectsUnsafeExcludedAndNonProductPaths(t *testing.T) {
	rejected := []struct {
		raw  string
		pref string
	}{
		{"https://upway.co/products/bike-1", "upway.co"},
		{"https://www.bigcartel.com/products/shirt", "bigcartel.com"},
		{"https://shop.bigcartel.com/products/shirt", "shop.bigcartel.com"},
		{"https://acme.myshopify.com/products/shirt", "acme.myshopify.com"},
		{"https://shop.github.io/products/shirt", "shop.github.io"},
		{"https://www.unlisted-store.example/pages/about", "unlisted-store.example"},
		{"https://www.unlisted-store.example/products/shirt/reviews", "unlisted-store.example"},
		{"https://www.unlisted-store.example/products/shirt.xml", "unlisted-store.example"},
		{"https://www.aventon.com/products/abound-sr", "aventon.com"}, // already handled statically
		{"http://www.unlisted-store.example/products/shirt", "unlisted-store.example"},
		{"https://127.0.0.1/products/shirt", "127.0.0.1"},
	}
	for _, tc := range rejected {
		if m, ok := ResolveLearnedShopifyTwin(tc.raw, tc.pref); ok {
			t.Errorf("expected %q to be rejected, got %+v", tc.raw, m)
		}
	}

	// Mismatched preferredHost must be ignored (never redirects to another domain).
	m, ok := ResolveLearnedShopifyTwin("https://www.unlisted-store.example/products/shirt", "attacker.example")
	if !ok || m == nil || !strings.HasPrefix(m.FetchURL, "https://www.unlisted-store.example/") {
		t.Fatalf("mismatched preferredHost must be ignored: ok=%v m=%+v", ok, m)
	}
}
