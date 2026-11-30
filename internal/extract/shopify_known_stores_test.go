package extract

import "testing"

func TestShopifyKnownCustomDomainStoresRoutePreFetch(t *testing.T) {
	cases := map[string]string{
		"https://www.aventon.com/products/abound-sr":     "https://www.aventon.com/products/abound-sr.json",
		"https://www.heybike.com/products/alpha-combo":   "https://www.heybike.com/products/alpha-combo.json",
		"https://ridealso.com/products/tm-b-performance": "https://ridealso.com/products/tm-b-performance.json",
		"https://aipasbike.com/products/a2":              "https://aipasbike.com/products/a2.json",
		"https://www.aventon.com/collections/ebikes":     "https://www.aventon.com/collections/ebikes/products.json?limit=50",
	}
	for page, want := range cases {
		m, ok := ResolveDeclarativeTwin(page)
		if !ok || m.FetchURL != want {
			t.Errorf("%s: twin=%v fetch=%q, want %q", page, ok, func() string {
				if m == nil {
					return ""
				}
				return m.FetchURL
			}(), want)
		}
	}
	// An unlisted custom domain keeps post-fetch detection (no pre-fetch guess about its platform).
	if m, ok := ResolveDeclarativeTwin("https://www.unlisted-store.example/products/thing"); ok && m.AdapterID == "shopify" {
		t.Errorf("unlisted custom domain must not pre-fetch route to Shopify: %+v", m)
	}
}
