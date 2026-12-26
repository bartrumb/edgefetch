package extract

import "testing"

func TestWaybackRawSnapshotURL(t *testing.T) {
	rewrites := map[string]string{
		"https://web.archive.org/web/20200101000000/https://example.com/":             "https://web.archive.org/web/20200101000000id_/https://example.com/",
		"https://web.archive.org/web/2020/https://example.com/docs?page=2":            "https://web.archive.org/web/2020id_/https://example.com/docs?page=2",
		"https://WEB.archive.org/web/20190101000000if_/http://example.com/a%20b.html": "https://web.archive.org/web/20190101000000id_/http://example.com/a%20b.html",
		"https://web.archive.org/web/20190101000000fw_/https:/example.com/":           "https://web.archive.org/web/20190101000000id_/https:/example.com/",
	}
	for in, want := range rewrites {
		got, ok := WaybackRawSnapshotURL(in)
		if !ok || got != want {
			t.Errorf("WaybackRawSnapshotURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"https://web.archive.org/web/20200101000000id_/https://example.com/",      // already raw
		"https://web.archive.org/web/20200101000000im_/https://example.com/a.png", // asset mode
		"https://web.archive.org/web/20200101000000js_/https://example.com/a.js",
		"https://web.archive.org/web/*/https://example.com/*", // calendar / search
		"https://web.archive.org/web/2020*/example.com",
		"https://web.archive.org/web/20200101000000/example.com/",          // archived part not absolute
		"https://web.archive.org/web/123456789012345/https://example.com/", // >14 digits
		"https://web.archive.org/save/https://example.com/",
		"https://web.archive.org/web/20200101000000/",
		"https://archive.org/web/20200101000000/https://example.com/",
		"http://web.archive.org/web/20200101000000/https://example.com/",
		"https://user@web.archive.org/web/20200101000000/https://example.com/",
		"https://web.archive.org:8443/web/20200101000000/https://example.com/",
		"https://example.com/web/20200101000000/https://example.com/",
	} {
		if got, ok := WaybackRawSnapshotURL(in); ok {
			t.Errorf("WaybackRawSnapshotURL(%q) rewrote to %q; want no rewrite", in, got)
		}
	}
}

// Archived Shopify product pages must never resolve a declarative or companion twin on the replay host: the
// any-domain `/products/<handle>.json` and `.js` routes would otherwise rebuild `https://web.archive.org/products/...`
// and drop the archived `/web/<ts>/https://<store>` prefix (seen as 404s in production traces).
func TestWaybackReplayURLsNeverYieldHostDerivedTwins(t *testing.T) {
	for _, in := range []string{
		"https://web.archive.org/web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000id_/https://store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20.json",
		"https://web.archive.org/web/20240101000000id_/https://store.example.com/products/fat-tire-electric-bike-20.js",
		"https://web.archive.org/web/20240101000000/https://shop.myshopify.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000/https://store.example.com/products.json",
		"https://web.archive.org/products/fat-tire-electric-bike-20.json",
		"https://web.archive.org/products/fat-tire-electric-bike-20.js",
	} {
		if m, ok := ResolveDeclarativeTwin(in); ok && m != nil {
			t.Errorf("ResolveDeclarativeTwin(%q) matched %s -> %s; want no match", in, m.AdapterID, m.FetchURL)
		} else if ok || m != nil {
			t.Errorf("ResolveDeclarativeTwin(%q) = %v, %v; want no match", in, m != nil, ok)
		}
	}
	// Live storefront .json / .js URLs keep resolving through the any-domain Shopify routes.
	for _, in := range []string{
		"https://store.example.com/products/fat-tire-electric-bike-20.json",
		"https://store.example.com/products/fat-tire-electric-bike-20.js",
	} {
		if m, ok := ResolveDeclarativeTwin(in); !ok || m == nil || m.AdapterID != "shopify" {
			t.Errorf("ResolveDeclarativeTwin(%q) = %+v, %v; want shopify", in, m, ok)
		}
	}

	html := `<!doctype html><html><head><script src="https://cdn.shopify.com/s/files/x.js"></script><script>const storefrontAccessToken = "c6f547549c3f539b991db94e4c0fb111";</script></head><body></body></html>`
	live := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{PageURL: "https://store.example.com/products/fat-tire-electric-bike-20", AllowPageKeyTwins: BoolPtr(true)})
	if !live.Matched || live.FetchURL != "https://store.example.com/api/2024-10/graphql.json" {
		t.Fatalf("live storefront companion twin = %+v; want same-origin storefront GraphQL", live)
	}
	for _, in := range []string{
		"https://web.archive.org/web/20240101000000/https://store.example.com/products/fat-tire-electric-bike-20",
		"https://web.archive.org/web/20240101000000id_/https://store.example.com/products/fat-tire-electric-bike-20",
	} {
		if cand := DiscoverPlatformCompanionTwin(html, PlatformTwinDiscoveryInput{PageURL: in}); cand.Matched {
			t.Errorf("DiscoverPlatformCompanionTwin(%q) = %+v; want no companion twin on the replay host", in, cand)
		}
	}
}
