package catalog

import (
	"strings"
	"testing"
)

// Production traces showed archived Shopify product pages
// (`https://web.archive.org/web/<ts>/https://<store>/products/<handle>`) yielding twins such as
// `https://web.archive.org/products/<handle>.json` and `.js`: the resolver scanned the whole path for a
// `products` segment and rebuilt the twin on the replay host, dropping the `/web/<ts>/https://<store>` prefix.
// Every such fetch 404s. A replay URL's path belongs to the archived site, so no host-derived twin may be built.
func TestShopifyTwinsRejectWaybackReplayURLs(t *testing.T) {
	for _, in := range []string{
		"https://web.archive.org/web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000id_/https://store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000if_/https://store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/2024/https:/store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20.json",
		"https://web.archive.org/web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20.js",
		"https://web.archive.org/web/20240101000000/https://shop.myshopify.com/products/fat-tire-electric-bike-20",
		"https://WEB.ARCHIVE.ORG./web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20",
		// Other mirrors that embed the archived absolute URL in their own path.
		"https://mirror.example.net/20240101/https://store.example.com/products/fat-tire-electric-bike-20",
	} {
		if got := ResolveCustomDomainShopifyProductTwinURL(in); got != nil {
			t.Errorf("ResolveCustomDomainShopifyProductTwinURL(%q) = {json:%q js:%q}; want nil", in, got.JSONURL, got.JSURL)
		}
	}
	for _, in := range []string{
		"https://web.archive.org/collections/bikes",
		"https://web.archive.org/web/20240101000000/https://store.example.com/collections/bikes",
	} {
		if got := ResolveCustomDomainShopifyCollectionTwinURL(in); got != nil {
			t.Errorf("ResolveCustomDomainShopifyCollectionTwinURL(%q) = %q; want nil", in, got.JSONURL)
		}
	}
	// A bare /products/<handle> path on the replay host is not a store either.
	if got := ResolveCustomDomainShopifyProductTwinURL("https://web.archive.org/products/fat-tire-electric-bike-20"); got != nil {
		t.Errorf("replay host must never be treated as a Shopify store, got %+v", got)
	}

	// Live storefronts keep resolving, including nested collection product routes and locale prefixes.
	for in, wantJSON := range map[string]string{
		"https://store.example.com/products/fat-tire-electric-bike-20":                "https://store.example.com/products/fat-tire-electric-bike-20.json",
		"https://store.example.com/collections/bikes/products/fat-tire-electric-bike": "https://store.example.com/products/fat-tire-electric-bike.json",
		"https://store.example.com/en-us/products/fat-tire-electric-bike-20":          "https://store.example.com/products/fat-tire-electric-bike-20.json",
	} {
		got := ResolveCustomDomainShopifyProductTwinURL(in)
		if got == nil || got.JSONURL != wantJSON || got.JSURL != strings.TrimSuffix(wantJSON, "on") {
			t.Errorf("ResolveCustomDomainShopifyProductTwinURL(%q) = %+v; want json %q", in, got, wantJSON)
		}
	}
}
