package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// pageKeyTwins recognise vendors whose API needs the public key that the page itself carries.
var pageKeyTwins = []func(*twinPage) PlatformTwinCandidate{
	(*twinPage).algoliaTwin,
	(*twinPage).bazaarvoiceTwin,
	(*twinPage).powerReviewsTwin,
	(*twinPage).yextTwin,
	(*twinPage).ecwidTwin,
	(*twinPage).medusaTwin,
	(*twinPage).shopifyStorefrontTwin,
}

// embeddedConfigTwin uses the provider settings that a page states in its own configuration object.
func (p *twinPage) embeddedConfigTwin(cfg *pageKeyEmbeddedConfig) PlatformTwinCandidate {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "yext" {
		provider = "yext-locator"
	}
	endpoint := p.configuredEndpoint(provider, cfg)
	switch provider {
	case "algolia":
		return p.configuredAlgoliaTwin(endpoint, cfg)
	case "klevu":
		return p.keyedTwin("klevu", endpoint, PlatformTwinSiteAPI).post(klevuSearchBody(cfg.APIKey, p.searchQuery()))
	case "ecwid":
		return p.keyedTwin("ecwid", endpoint, PlatformTwinStoreAPI)
	case "medusa":
		return p.keyedTwin("medusa", endpoint, PlatformTwinStoreAPI).
			withHeader("x-publishable-api-key", strings.TrimSpace(cfg.APIKey))
	case "shopify-storefront-graphql":
		return p.keyedTwin(provider, endpoint, PlatformTwinSiteAPI).
			post(buildShopifyStorefrontGraphQLBody(p.url.Path)).
			withHeader("X-Shopify-Storefront-Access-Token", strings.TrimSpace(cfg.APIKey))
	case "bazaarvoice", "powerreviews", "yext-locator",
		"constructor-io", "bloomreach-discovery", "coveo", "small-search", "dealer-locator-pack":
		return p.keyedTwin(provider, endpoint, PlatformTwinSiteAPI)
	case "headless-cms-delivery", "sanity", "storyblok", "prismic", "contentful", "builder-io", "strapi":
		return p.keyedTwin("headless-cms-delivery", endpoint, PlatformTwinSiteAPI)
	}
	return PlatformTwinCandidate{}
}

// configuredEndpoint returns the endpoint that the configuration names, or the vendor's usual one for its ids and key.
// Empty means that the configuration does not say enough.
func (p *twinPage) configuredEndpoint(provider string, cfg *pageKeyEmbeddedConfig) string {
	named := strings.TrimSpace(cfg.Endpoint) != ""
	switch provider {
	case "headless-cms-delivery", "sanity", "storyblok", "prismic", "contentful", "builder-io", "strapi":
		if named && isSingleDocHeadlessCMSEndpoint(provider, cfg.Endpoint) {
			return cfg.Endpoint
		}
		if provider == "strapi" && cfg.Index != "" && cfg.PageID != "" {
			return fmt.Sprintf("https://%s/api/%s/%s", p.host, url.PathEscape(cfg.Index), url.PathEscape(cfg.PageID))
		}
		return ""
	}
	if named {
		return cfg.Endpoint
	}
	switch {
	case provider == "algolia" && cfg.AppID != "":
		return algoliaQueryURL(cfg.AppID, firstNonEmpty(cfg.Index, "products"))
	case provider == "bazaarvoice" && cfg.APIKey != "" && cfg.AppID != "":
		return bazaarvoiceReviewsURL(cfg.APIKey, cfg.AppID)
	case provider == "powerreviews" && cfg.APIKey != "" && cfg.AppID != "" && cfg.PageID != "":
		return powerReviewsURL(cfg.AppID, firstNonEmpty(cfg.Locale, "en_US"), cfg.PageID, cfg.APIKey)
	case provider == "yext-locator" && cfg.APIKey != "":
		return yextEntitiesURL(cfg.APIKey)
	case provider == "ecwid" && cfg.AppID != "" && cfg.APIKey != "":
		return ecwidProductsURL(cfg.AppID, cfg.APIKey)
	case provider == "medusa":
		return p.medusaProductsURL()
	case provider == "shopify-storefront-graphql":
		return p.shopifyGraphQLURL("2024-10")
	}
	return ""
}

func (p *twinPage) configuredAlgoliaTwin(endpoint string, cfg *pageKeyEmbeddedConfig) PlatformTwinCandidate {
	found := p.keyedTwin("algolia", endpoint, PlatformTwinSiteAPI).post(algoliaSearchBody(p.searchQuery()))
	if found.Matched {
		found.FetchURL = addMissingQuery(found.FetchURL, [][2]string{
			{"x-algolia-application-id", cfg.AppID},
			{"x-algolia-api-key", cfg.APIKey},
		})
	}
	return found
}

// addMissingQuery adds the non-empty parameters that the URL does not have yet, whatever the case of their names.
func addMissingQuery(target string, params [][2]string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	q := u.Query()
	present := map[string]bool{}
	for k := range q {
		present[strings.ToLower(k)] = true
	}
	changed := false
	for _, param := range params {
		if param[1] != "" && !present[param[0]] {
			q.Set(param[0], param[1])
			changed = true
		}
	}
	if !changed {
		return target
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func algoliaQueryURL(appID, index string) string {
	return fmt.Sprintf("https://%s-dsn.algolia.net/1/indexes/%s/query", strings.ToLower(appID), url.PathEscape(index))
}

func algoliaSearchBody(query string) string {
	body, _ := json.Marshal(map[string]any{"query": query, "hitsPerPage": 20})
	return string(body)
}

func klevuSearchBody(apiKey, query string) string {
	body, _ := json.Marshal(map[string]any{
		"context": map[string]any{"apiKeys": []string{apiKey}},
		"recordQueries": []map[string]any{{
			"id":            "productList",
			"typeOfRequest": "SEARCH",
			"settings": map[string]any{
				"query": map[string]any{"term": query},
				"limit": 10,
			},
		}},
	})
	return string(body)
}

func bazaarvoiceReviewsURL(passkey, productID string) string {
	return fmt.Sprintf("https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=%s&Filter=ProductId:%s&Include=Products&Stats=Reviews&Limit=25",
		url.QueryEscape(passkey), url.QueryEscape(productID))
}

func powerReviewsURL(merchantID, locale, pageID, apiKey string) string {
	return fmt.Sprintf("https://readservices-b2c.powerreviews.com/m/%s/l/%s/product/%s/reviews?apikey=%s",
		url.PathEscape(merchantID), url.PathEscape(locale), url.PathEscape(pageID), url.QueryEscape(apiKey))
}

func yextEntitiesURL(apiKey string) string {
	return fmt.Sprintf("https://liveapi.yext.com/v2/accounts/me/entities?api_key=%s&v=20261101", url.QueryEscape(apiKey))
}

func ecwidProductsURL(storeID, token string) string {
	return fmt.Sprintf("https://app.ecwid.com/api/v3/%s/products?token=%s&limit=25", url.PathEscape(storeID), url.QueryEscape(token))
}

func (p *twinPage) medusaProductsURL() string {
	if handle, ok := firstGroup(reMedusaProdSlug, p.url.Path); ok {
		return fmt.Sprintf("https://%s/store/products?handle=%s&limit=25", p.host, url.QueryEscape(handle))
	}
	return fmt.Sprintf("https://%s/store/products?limit=25", p.host)
}

func (p *twinPage) shopifyGraphQLURL(apiVersion string) string {
	return fmt.Sprintf("https://%s/api/%s/graphql.json", p.host, apiVersion)
}

func (p *twinPage) algoliaTwin() PlatformTwinCandidate {
	if !p.hasMarker("algoliasearch") {
		return PlatformTwinCandidate{}
	}
	keys := reAlgoliaSearch.FindStringSubmatch(p.config)
	if len(keys) != 3 {
		return PlatformTwinCandidate{}
	}
	index, ok := p.configValue(reAlgoliaIndex)
	if !ok {
		index = "products"
	}
	endpoint := fmt.Sprintf("%s?x-algolia-application-id=%s&x-algolia-api-key=%s",
		algoliaQueryURL(keys[1], index), url.QueryEscape(keys[1]), url.QueryEscape(keys[2]))
	return p.keyedTwin("algolia", endpoint, PlatformTwinSiteAPI).
		post(algoliaSearchBody(strings.TrimSpace(p.url.Query().Get("q"))))
}

func (p *twinPage) bazaarvoiceTwin() PlatformTwinCandidate {
	if !p.hasMarker("bazaarvoice.com/", "bvapi.js", "BV.configure") {
		return PlatformTwinCandidate{}
	}
	passkey, hasKey := p.configValue(reBVPasskey)
	productID, hasProduct := p.configValue(reBVProductID)
	if !hasKey || !hasProduct {
		return PlatformTwinCandidate{}
	}
	return p.keyedTwin("bazaarvoice", bazaarvoiceReviewsURL(passkey, productID), PlatformTwinSiteAPI)
}

func (p *twinPage) powerReviewsTwin() PlatformTwinCandidate {
	if !p.hasMarker("powerreviews.com/", "POWERREVIEWS.") {
		return PlatformTwinCandidate{}
	}
	apiKey, hasKey := p.configValue(rePRApiKey)
	merchantID, hasMerchant := p.configValue(rePRMerchantID)
	pageID, hasPage := p.configValue(rePRPageID)
	if !hasKey || !hasMerchant || !hasPage {
		return PlatformTwinCandidate{}
	}
	return p.keyedTwin("powerreviews", powerReviewsURL(merchantID, "en_US", pageID, apiKey), PlatformTwinSiteAPI)
}

func (p *twinPage) yextTwin() PlatformTwinCandidate {
	if !p.hasMarker("liveapi.yext.com/", "ANSWERS.init") {
		return PlatformTwinCandidate{}
	}
	apiKey, ok := p.configValue(reYextApiKey)
	if !ok {
		return PlatformTwinCandidate{}
	}
	return p.keyedTwin("yext-locator", yextEntitiesURL(apiKey), PlatformTwinSiteAPI)
}

func (p *twinPage) ecwidTwin() PlatformTwinCandidate {
	if p.host != "app.ecwid.com" || !p.hasMarker("app.ecwid.com/script.js", "xProductBrowser") {
		return PlatformTwinCandidate{}
	}
	storeID, hasStore := p.configValue(reEcwidScriptStore)
	token, hasToken := p.configValue(reEcwidPublicTok)
	if !hasStore || !hasToken {
		return PlatformTwinCandidate{}
	}
	return p.keyedTwin("ecwid", ecwidProductsURL(storeID, token), PlatformTwinStoreAPI)
}

func (p *twinPage) medusaTwin() PlatformTwinCandidate {
	if !p.hasMarker("_medusa_", "medusajs") && !hasAllMarkers(p.config, []string{"prod_01", "variant_01"}) {
		return PlatformTwinCandidate{}
	}
	apiKey, ok := p.configValue(reMedusaPubKey)
	if !ok {
		return PlatformTwinCandidate{}
	}
	return p.keyedTwin("medusa", p.medusaProductsURL(), PlatformTwinStoreAPI).withHeader("x-publishable-api-key", apiKey)
}

func (p *twinPage) shopifyStorefrontTwin() PlatformTwinCandidate {
	if !p.hasMarker("StorefrontAccessToken", "x-shopify-storefront-access-token") &&
		!strings.Contains(p.config, "storefrontAccessToken") {
		return PlatformTwinCandidate{}
	}
	token, ok := p.configValue(reShopifyStorefrontToken)
	if !ok {
		return PlatformTwinCandidate{}
	}
	apiVersion, ok := p.configValue(reShopifyStorefrontAPIVer)
	if !ok {
		apiVersion = "2024-10"
	}
	return p.keyedTwin("shopify-storefront-graphql", p.shopifyGraphQLURL(apiVersion), PlatformTwinSiteAPI).
		post(buildShopifyStorefrontGraphQLBody(p.url.Path)).
		withHeader("X-Shopify-Storefront-Access-Token", token)
}
