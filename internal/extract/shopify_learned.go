package extract

import (
	"net/url"
	"strings"
)

// CanonicalShopHost returns the normalized apex key for a custom-domain storefront host, stripping a leading
// "www." when a dot remains. It returns "" for private/unsafe hosts, Wayback replay hosts, public or private
// suffixes, shared-hosting domains (such as github.io or myshopify.com), and *.myshopify.com subdomains.
func CanonicalShopHost(rawHost string) string {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if !IsSafePublicHostname(h) || IsWaybackReplayHost(h) {
		return ""
	}
	canon := h
	if rest, ok := strings.CutPrefix(h, "www."); ok && strings.Contains(rest, ".") {
		canon = rest
	}
	if IsPublicOrPrivateSuffix(canon) || HasPrivateSharedHostingSuffix(h) || HasPrivateSharedHostingSuffix(canon) {
		return ""
	}
	if canon == "myshopify.com" || strings.HasSuffix(canon, ".myshopify.com") {
		return ""
	}
	return canon
}

// sameCustomShopHost reports whether two custom-domain storefront hosts represent the same non-shared storefront
// (allowing only exact match or www.<host> <-> <host> equivalence).
func sameCustomShopHost(a, b string) bool {
	ca := CanonicalShopHost(a)
	return ca != "" && ca == CanonicalShopHost(b)
}

func isExcludedLearnedShopifyHost(canon string) bool {
	return canon == "upway.co" || canon == "bigcartel.com" || strings.HasSuffix(canon, ".bigcartel.com")
}

func hasNonPageShopifySuffix(path string) bool {
	lp := strings.ToLower(path)
	for _, suf := range []string{".js", ".json", ".xml", ".atom", ".rss"} {
		if strings.HasSuffix(lp, suf) {
			return true
		}
	}
	return false
}

// ResolveLearnedShopifyTwin resolves a 1-hop Shopify twin (.js with .json fallback for products, or
// /collections/<handle>/products.json?limit=50 for collections) for a custom-domain storefront that the hub has
// already confirmed runs Shopify. It never overrides static adapters and returns false for unlisted non-product
// or excluded paths. When preferredHost shares the same CanonicalShopHost as rawURL, the twin fetches that host
// directly to avoid a www. <-> apex redirect hop.
func ResolveLearnedShopifyTwin(rawURL, preferredHost string) (*DeclarativeTwinMatch, bool) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil, false
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, false
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	canon := CanonicalShopHost(host)
	if canon == "" || isExcludedLearnedShopifyHost(canon) {
		return nil, false
	}
	if _, ok := ResolveDeclarativeTwin(trimmed); ok {
		return nil, false
	}
	if hasNonPageShopifySuffix(u.Path) {
		return nil, false
	}

	adapter := LookupBuiltInManifest("shopify")
	if adapter == nil {
		return nil, false
	}

	var baseProd, baseCol *DeclarativeRouteSpec
	for i := range adapter.Routes {
		r := &adapter.Routes[i]
		switch {
		case baseProd == nil && strings.HasSuffix(r.Twin.FetchURL, "/products/{handle}.js"):
			baseProd = r
		case baseCol == nil && strings.Contains(r.Twin.FetchURL, "/collections/{handle}/products.json"):
			baseCol = r
		}
	}
	if baseProd == nil && baseCol == nil {
		return nil, false
	}

	targetHost := host
	if pref := strings.TrimRight(strings.ToLower(strings.TrimSpace(preferredHost)), "."); pref != "" && sameCustomShopHost(host, pref) {
		targetHost = pref
	}
	targetURL := *u
	targetURL.Host = targetHost

	cleanOrig := *u
	cleanOrig.Fragment = ""
	cleanOrig.User = nil

	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	if baseProd != nil && len(rawParts) >= 2 && strings.EqualFold(rawParts[len(rawParts)-2], "products") {
		prodRoute := *baseProd
		prodRoute.Match = DeclarativeMatchSpec{
			ScanSegment: &DeclarativeScanSegmentSpec{
				AfterLiteral: "products",
				Param:        "handle",
				Charset:      "slug",
				MaxLen:       160,
			},
		}
		prodRoute.Twin.FetchURL = "https://{host}/products/{handle}.js"
		prodRoute.Twin.FallbackFetchURL = "https://{host}/products/{handle}.json"
		if match, ok := resolveSingleTwinRouteOnParsedURL(adapter, prodRoute, &targetURL, targetHost, rawParts, DeclarativeResolveOptions{}); ok {
			match.origURL = cleanOrig.String()
			return match, true
		}
	}
	if baseCol != nil {
		colRoute := *baseCol
		colRoute.Match.Hosts = nil
		if match, ok := resolveSingleTwinRouteOnParsedURL(adapter, colRoute, &targetURL, targetHost, rawParts, DeclarativeResolveOptions{}); ok {
			match.origURL = cleanOrig.String()
			return match, true
		}
	}
	return nil, false
}
