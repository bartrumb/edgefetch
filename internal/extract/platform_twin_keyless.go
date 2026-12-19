package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// keylessTwins recognise platforms with a public endpoint that needs no key.
var keylessTwins = []func(*twinPage) PlatformTwinCandidate{
	(*twinPage).vtexTwin,
	(*twinPage).sapCommerceTwin,
	(*twinPage).oracleCommerceTwin,
	(*twinPage).webSphereCommerceTwin,
	(*twinPage).lightspeedTwin,
	(*twinPage).bigCartelTwin,
	(*twinPage).spreeTwin,
	(*twinPage).saleorTwin,
	(*twinPage).searchspringTwin,
	(*twinPage).yotpoTwin,
	(*twinPage).storeLocatorTwin,
	(*twinPage).khorosTwin,
	(*twinPage).aemTwin,
	(*twinPage).arcXPTwin,
	(*twinPage).townNewsTwin,
	(*twinPage).statusPageTwin,
	(*twinPage).beamerTwin,
	(*twinPage).hubSpotTwin,
}

func (p *twinPage) vtexTwin() PlatformTwinCandidate {
	runtime := p.hasMarker("__RUNTIME__") &&
		(p.hasMarker("vtex") || hasAllMarkers(p.markers, []string{`"account"`, `"workspace"`}))
	if !runtime && !readHeaderCIPlatform(p.headers, "x-vtex-") &&
		!p.hasMarker("vtexassets.com", "vteximg.com.br", "vtex.cmc", "vtex.render-runtime") {
		return PlatformTwinCandidate{}
	}
	if productID, ok := p.configValue(reVTEXProdID); ok {
		endpoint := fmt.Sprintf("https://%s/api/catalog_system/pub/products/search?fq=productId:%s", p.host, url.QueryEscape(productID))
		if found := p.twin("vtex", endpoint, PlatformTwinStoreAPI); found.Matched {
			return found
		}
	}
	if strings.HasSuffix(strings.ToLower(p.url.Path), "/p") && len(p.url.Path) > 3 {
		endpoint := fmt.Sprintf("https://%s/api/catalog_system/pub/products/search%s", p.host, p.url.EscapedPath())
		return p.twin("vtex", endpoint, PlatformTwinStoreAPI)
	}
	return PlatformTwinCandidate{}
}

func (p *twinPage) sapCommerceTwin() PlatformTwinCandidate {
	if !p.hasMarker("<cx-storefront", "occ-backend-base-url", "spartacus-", "cx-page-layout", "/occ/v2/") || p.hasForeignSAPBackend() {
		return PlatformTwinCandidate{}
	}
	code, ok := firstGroup(reSAPPathCode, p.url.Path)
	if !ok {
		return PlatformTwinCandidate{}
	}
	site, ok := p.configValue(reSAPSiteOccBase)
	if !ok {
		site = "electronics"
	}
	endpoint := fmt.Sprintf("https://%s/occ/v2/%s/products/%s?fields=FULL", p.host, url.PathEscape(site), url.PathEscape(code))
	return p.twin("sap-commerce-occ", endpoint, PlatformTwinStoreAPI)
}

// hasForeignSAPBackend reports that the storefront reads its products from another host, so that the same-origin
// endpoint would not exist.
func (p *twinPage) hasForeignSAPBackend() bool {
	if !p.hasMarker("occ-backend-base-url") {
		return false
	}
	backend, ok := firstGroup(reSAPBackendBaseURL, p.markers)
	if !ok {
		backend, _ = firstGroup(reSAPBackendMetaRev, p.markers)
	}
	u, err := url.Parse(strings.TrimSpace(backend))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host != "" && !strings.EqualFold(host, p.host)
}

func (p *twinPage) oracleCommerceTwin() PlatformTwinCandidate {
	if !p.hasMarker("/ccstore/", "/ccstoreui/", "ccStorePageData") {
		return PlatformTwinCandidate{}
	}
	productID, ok := firstGroup(reOracleProdPath, p.url.Path)
	if !ok {
		productID, ok = p.configValue(reOracleRepoID)
	}
	if !ok {
		return PlatformTwinCandidate{}
	}
	return p.twin("oracle-commerce", fmt.Sprintf("https://%s/ccstore/v1/products/%s", p.host, url.PathEscape(productID)), PlatformTwinStoreAPI)
}

func (p *twinPage) webSphereCommerceTwin() PlatformTwinCandidate {
	if !p.hasMarker("/wcsstore/", "/wcs/resources/store/", "WC.Catalog", "wc.render.getRefreshControllerById", "WCParamJS") {
		return PlatformTwinCandidate{}
	}
	storeID, hasStore := p.configValue(reHCLWCSStoreID)
	partNumber, hasPart := p.configValue(reHCLWCSPartNum)
	if !hasPart {
		partNumber, hasPart = firstGroup(reHCLWCSPartNum, p.url.Path)
	}
	if !hasStore || !hasPart {
		return PlatformTwinCandidate{}
	}
	endpoint := fmt.Sprintf("https://%s/wcs/resources/store/%s/productview/byPartNumber/%s", p.host, url.PathEscape(storeID), url.PathEscape(partNumber))
	return p.twin("hcl-websphere-commerce", endpoint, PlatformTwinStoreAPI)
}

func (p *twinPage) lightspeedTwin() PlatformTwinCandidate {
	if strings.Contains(p.url.RawQuery, "format=json") ||
		!p.hasMarker("cdn.shoplightspeed.com", "assets.shoplightspeed.com", "assets.webshopapp.com", "webshopapp.com/assets/",
			`name="seoshop"`, `name='seoshop'`) {
		return PlatformTwinCandidate{}
	}
	return p.twin("lightspeed-ecom", p.withQuery("format", "json"), PlatformTwinStoreAPI)
}

func (p *twinPage) bigCartelTwin() PlatformTwinCandidate {
	switch p.host {
	case "www.bigcartel.com", "bigcartel.com", "api.bigcartel.com", "my.bigcartel.com", "developers.bigcartel.com",
		"blog.bigcartel.com", "assets.bigcartel.com", "help.bigcartel.com":
		return PlatformTwinCandidate{} // the company's own sites, not a shop
	}
	if !p.hasMarker("Served from Big Cartel Storefront", `name="generator" content="Big Cartel"`,
		`name='generator' content='Big Cartel'`, "assets.bigcartel.com/product_images/") {
		return PlatformTwinCandidate{}
	}
	slug, ok := firstGroup(reBigCartelProd, p.url.Path)
	if ok && !strings.HasSuffix(strings.ToLower(slug), ".js") {
		return p.twin("big-cartel", fmt.Sprintf("https://%s/product/%s.js", p.host, url.PathEscape(slug)), PlatformTwinStoreAPI)
	}
	lowPath := strings.ToLower(p.url.Path)
	if lowPath == "" || lowPath == "/" || strings.HasPrefix(lowPath, "/products") || strings.HasPrefix(lowPath, "/category/") {
		return p.twin("big-cartel", fmt.Sprintf("https://%s/products.json", p.host), PlatformTwinStoreAPI)
	}
	return PlatformTwinCandidate{}
}

func (p *twinPage) spreeTwin() PlatformTwinCandidate {
	// The robots.txt of demo.solidus.io disallows /api.
	if p.host == "demo.solidus.io" || !p.hasMarker("spree_", `data-hook="product_`, "spree-product") ||
		!strings.Contains(p.config, "/api/v2/storefront") {
		return PlatformTwinCandidate{}
	}
	slug, ok := firstGroup(reSpreeProdPath, p.url.Path)
	if !ok {
		return PlatformTwinCandidate{}
	}
	endpoint := fmt.Sprintf("https://%s/api/v2/storefront/products/%s?include=variants,images", p.host, url.PathEscape(slug))
	return p.twin("spree-solidus", endpoint, PlatformTwinStoreAPI)
}

func (p *twinPage) saleorTwin() PlatformTwinCandidate {
	// storefront1.saleor.cloud is the shared demo backend: the page's own host has no GraphQL endpoint then.
	if !p.hasMarker("saleor-storefront", "@saleor/") && !strings.Contains(p.host, "saleor.") ||
		!strings.Contains(p.config, "/graphql") || strings.Contains(p.config, "storefront1.saleor.cloud") {
		return PlatformTwinCandidate{}
	}
	body, _ := json.Marshal(map[string]string{
		"query": `query EdgeFetchProducts { products(first: 25, channel: "default") { pageInfo { hasNextPage endCursor } edges { node { id slug name description category { name slug } thumbnail { url alt } pricing { priceRange { start { gross { amount currency } } stop { gross { amount currency } } } } variants { id name sku quantityAvailable pricing { price { gross { amount currency } } } } } } } }`,
	})
	return p.twin("saleor", fmt.Sprintf("https://%s/graphql/", p.host), PlatformTwinStoreAPI).post(string(body))
}

func (p *twinPage) searchspringTwin() PlatformTwinCandidate {
	if !p.hasMarker("searchspring.net/", "searchspring.io/", "data-searchspring-site") {
		return PlatformTwinCandidate{}
	}
	siteID, ok := p.configValue(reSearchspringSite)
	if !ok {
		return PlatformTwinCandidate{}
	}
	endpoint := fmt.Sprintf("https://api.searchspring.net/api/search/search.json?siteId=%s&q=%s&resultsFormat=native", url.QueryEscape(siteID), url.QueryEscape(p.searchQuery()))
	return p.twin("searchspring", endpoint, PlatformTwinSiteAPI)
}

func (p *twinPage) yotpoTwin() PlatformTwinCandidate {
	if !p.hasMarker("staticw2.yotpo.com/", "yotpo.com/v1/loader/", "yotpo-main-widget") {
		return PlatformTwinCandidate{}
	}
	var appKey string
	if m := reYotpoScript.FindStringSubmatch(p.config); len(m) >= 3 {
		appKey = firstNonEmpty(m[1], m[2])
	} else {
		appKey, _ = p.configValue(reYotpoAppKey)
	}
	productID, ok := p.configValue(reYotpoProductID)
	if appKey == "" || !ok {
		return PlatformTwinCandidate{}
	}
	endpoint := fmt.Sprintf("https://api-cdn.yotpo.com/v1/widget/%s/products/%s/reviews.json", url.PathEscape(appKey), url.PathEscape(productID))
	return p.twin("yotpo", endpoint, PlatformTwinSiteAPI)
}

// storeLocators are widgets whose API lists every store of one account.
var storeLocators = []struct {
	adapterID string
	markers   []string
	account   *lazyRegexp
	endpoint  string
}{
	{"stockist", []string{"stockist.co/api/", "stockist.co/embed/", "data-stockist-widget-tag"}, reStockistTag, "https://stockist.co/api/v1/%s/locations/all"},
	{"storemapper", []string{"storemapper.co/api/", "storemapper.co/js/", "data-storemapper"}, reStoremapperID, "https://www.storemapper.co/api/users/%s/stores.json"},
	{"storerocket", []string{"storerocket.io/api/", "cdn.storerocket.io/", "data-storerocket-id"}, reStoreRocketID, "https://storerocket.io/api/user/%s/locations"},
}

func (p *twinPage) storeLocatorTwin() PlatformTwinCandidate {
	for _, locator := range storeLocators {
		if !p.hasMarker(locator.markers...) {
			continue
		}
		if account, ok := p.configValue(locator.account); ok {
			if found := p.twin(locator.adapterID, fmt.Sprintf(locator.endpoint, url.PathEscape(account)), PlatformTwinSiteAPI); found.Matched {
				return found
			}
		}
	}
	return PlatformTwinCandidate{}
}

func (p *twinPage) khorosTwin() PlatformTwinCandidate {
	if !p.hasMarker("lia-message", "LITHIUM.") {
		return PlatformTwinCandidate{}
	}
	messageID, ok := firstGroup(reKhorosMsgID, p.url.Path)
	if !ok {
		return PlatformTwinCandidate{}
	}
	return p.twin("khoros-lithium", fmt.Sprintf("https://%s/api/2.0/messages/%s", p.host, messageID), PlatformTwinSiteAPI)
}

func (p *twinPage) aemTwin() PlatformTwinCandidate {
	// govinfo.gov serves documents, not AEM pages, below /content/pkg/.
	if p.host == "www.govinfo.gov" || p.host == "govinfo.gov" ||
		strings.HasPrefix(strings.ToLower(p.url.Path), "/content/pkg/") ||
		!p.hasMarker("/etc.clientlibs/", "aem-Grid", "data-cmp-is", "data-cq-") {
		return PlatformTwinCandidate{}
	}
	path := p.url.EscapedPath()
	if base := len(path) - len(".html"); base >= 0 && strings.EqualFold(path[base:], ".html") {
		path = path[:base]
	}
	path = strings.TrimRight(path, "/")
	if path == "" {
		path = "/content"
	}
	lowPath := strings.ToLower(path)
	if strings.HasSuffix(lowPath, ".model.json") || strings.HasSuffix(lowPath, ".infinity.json") {
		return PlatformTwinCandidate{}
	}
	found := p.twin("aem", fmt.Sprintf("https://%s%s.model.json", p.host, path), PlatformTwinSiteAPI)
	if found.Matched {
		found.FallbackFetchURL = p.twin("aem", fmt.Sprintf("https://%s%s.infinity.json", p.host, path), PlatformTwinSiteAPI).FetchURL
	}
	return found
}

func (p *twinPage) arcXPTwin() PlatformTwinCandidate {
	// A page with Fusion.globalContent already holds the story.
	if strings.Contains(p.config, "Fusion.globalContent") ||
		!p.hasMarker("Fusion.contextPath", "/pf/resources/", "arcpublishing.com/pf/", "arcpublishing.com/resizer/") {
		return PlatformTwinCandidate{}
	}
	query, _ := json.Marshal(map[string]string{"website_url": p.url.Path})
	endpoint := fmt.Sprintf("https://%s/pf/api/v3/content/fetch/story-by-url?query=%s", p.host, url.QueryEscape(string(query)))
	return p.twin("arc-xp", endpoint, PlatformTwinSiteAPI)
}

func (p *twinPage) townNewsTwin() PlatformTwinCandidate {
	if strings.Contains(p.url.RawQuery, "f=json") ||
		!p.hasMarker("cdn.bloxcms.com", "bloxcms.com/shared-content/", "bloxcms.com/content/", "tncms-", "TN.Asset") {
		return PlatformTwinCandidate{}
	}
	return p.twin("townnews-blox", p.withQuery("f", "json"), PlatformTwinSiteAPI)
}

func (p *twinPage) statusPageTwin() PlatformTwinCandidate {
	lowPath := strings.ToLower(p.url.Path)
	// Atlassian Statuspage has an adapter of its own.
	if p.hasMarker("cdn.statuspage.io", "sp-container", "Powered by Statuspage") ||
		strings.HasSuffix(lowPath, ".json") ||
		strings.HasPrefix(lowPath, "/1.0/status/") ||
		strings.HasPrefix(lowPath, "/api/v1/") {
		return PlatformTwinCandidate{}
	}
	path := ""
	switch {
	case p.hasMarker("instatus", "Powered by Instatus"):
		path = "/summary.json"
	case p.hasMarker("betterstack", "betteruptime"):
		path = "/index.json"
	case p.hasMarker("status.io", "statusio"):
		id, ok := p.configValue(reStatusIOID)
		if !ok {
			id, ok = firstGroup(reStatusIOID, p.url.Path)
		}
		if ok {
			path = "/1.0/status/" + id
		}
	case p.hasMarker("Powered by Cachet", "cachethq"):
		path = "/api/v1/components"
	}
	if path == "" {
		return PlatformTwinCandidate{}
	}
	return p.twin("status-page-pack", "https://"+p.host+path, PlatformTwinSiteAPI)
}

// beamerTwin finds the changelog entries that a Beamer page loads by script: the page itself only has empty mock-ups.
func (p *twinPage) beamerTwin() PlatformTwinCandidate {
	if !p.hasMarker("feature mockup", "Powered by Beamer", "getbeamer.com") ||
		strings.Contains(strings.ToLower(p.url.Path), "/loadmorenews") ||
		reBeamerIDAttr.MatchString(p.markers) {
		return PlatformTwinCandidate{}
	}
	productID, ok := p.configValue(reBeamerProductID)
	if !ok {
		return PlatformTwinCandidate{}
	}
	language, ok := p.configValue(reBeamerLanguage)
	if !ok {
		language = "EN"
	}
	endpoint := fmt.Sprintf("https://%s/loadMoreNews?app_id=%s&language=%s&page=0", p.host, url.QueryEscape(productID), url.QueryEscape(language))
	found := p.twin("changelog-roadmap-pack", endpoint, PlatformTwinBeamerPage)
	if found.Matched {
		found.Accept = "text/html"
	}
	return found
}

// hubSpotTwin only uses the HubDB endpoint on the page's own host, never api.hubapi.com.
func (p *twinPage) hubSpotTwin() PlatformTwinCandidate {
	if !p.hasMarker(`content="HubSpot"`, `content='HubSpot'`, "hsVars", "hs_cos_wrapper") ||
		reHubSpotZeroPageID.MatchString(p.config) ||
		strings.Contains(strings.ToLower(p.url.Path), "/hubdb/") {
		return PlatformTwinCandidate{}
	}
	path, ok := p.configValue(reHubSpotHubDBPath)
	if !ok {
		return PlatformTwinCandidate{}
	}
	return p.twin("hubspot-cms", "https://"+p.host+path, PlatformTwinSiteAPI)
}
