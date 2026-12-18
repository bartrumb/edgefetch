package extract

import (
	"encoding/json"
	"net/url"
	"strings"
)

const (
	maxPlatformMarkerScanBytes = 150_000
	maxPlatformConfigScanBytes = 512_000
)

var (
	reVTEXProdID              = newLazyRegexp(`(?i)"productId"\s*:\s*"?([0-9A-Za-z_-]{1,64})"?`)
	reSAPSiteOccBase          = newLazyRegexp(`(?i)(?:occ/v2/|baseSite["']?\s*[:=]\s*["'])([a-z0-9_-]{2,40})`)
	reSAPBackendBaseURL       = newLazyRegexp(`(?i)occ-backend-base-url["']?\s*(?:content\s*=\s*|[:=]\s*)["'](https?://[^"'\s>]+)`)
	reSAPBackendMetaRev       = newLazyRegexp(`(?i)content\s*=\s*["'](https?://[^"'\s>]+)["'][^>]{0,120}name\s*=\s*["']occ-backend-base-url["']`)
	reSAPPathCode             = newLazyRegexp(`(?i)/p/([A-Za-z0-9_.-]{2,80})(?:[/?#]|$)`)
	reOracleProdPath          = newLazyRegexp(`(?i)/product/([A-Za-z0-9_.-]{2,80})(?:[/?#]|$)`)
	reOracleRepoID            = newLazyRegexp(`(?i)"repositoryId"\s*:\s*"([A-Za-z0-9_.-]{2,80})"`)
	reHCLWCSStoreID           = newLazyRegexp(`(?i)(?:/wcs/resources/store/|storeId["']?\s*[:=]\s*["']?)(\d{2,12})`)
	reHCLWCSPartNum           = newLazyRegexp(`(?i)(?:partNumber["']?\s*[:=]\s*["']|/p/)([A-Za-z0-9_.-]{2,80})`)
	reSearchspringSite        = newLazyRegexp(`(?i)(?:siteId["']?\s*[:=]\s*["']?|data-searchspring-site=["']|searchspring\.net/sites/|searchspring\.net/search/v\d+/js/searchspring\.catalog\.js\?)([a-z0-9_-]{3,32})`)
	reYotpoScript             = newLazyRegexp(`(?i)(?:staticw2\.yotpo\.com/([A-Za-z0-9]{12,64})/widget\.js|yotpo\.com/v1/loader/([A-Za-z0-9]{12,64}))`)
	reYotpoAppKey             = newLazyRegexp(`(?i)data-appkey=["']([A-Za-z0-9]{12,64})["']`)
	reYotpoProductID          = newLazyRegexp(`(?i)data-(?:yotpo-)?product-id=["']([A-Za-z0-9_.-]{1,80})["']`)
	reStockistTag             = newLazyRegexp(`(?i)(?:stockist\.co/api/v1/|data-stockist-widget-tag=["'])([a-z0-9_-]{2,40})`)
	reStoremapperID           = newLazyRegexp(`(?i)(?:storemapper\.co/api/users/|data-storemapper-id=["']|storemapper_user_id\s*[:=]\s*["']?)([A-Za-z0-9_-]{2,40})`)
	reStoreRocketID           = newLazyRegexp(`(?i)(?:storerocket\.io/api/user/|data-storerocket-id=["'])([A-Za-z0-9_-]{2,40})`)
	reAlgoliaSearch           = newLazyRegexp(`algoliasearch\(\s*["']([A-Za-z0-9]{6,20})["']\s*,\s*["']([a-zA-Z0-9]{16,64})["']`)
	reAlgoliaIndex            = newLazyRegexp(`(?i)(?:indexName|data-algolia-index)\s*[:=]\s*["']([A-Za-z0-9_.-]{1,80})["']`)
	reBVPasskey               = newLazyRegexp(`(?i)passkey["']?\s*[:=]\s*["']([A-Za-z0-9_-]{8,80})["']`)
	reBVProductID             = newLazyRegexp(`(?i)(?:data-bv-product-id=|productId["']?\s*[:=]\s*["'])([A-Za-z0-9_.-]{1,80})`)
	rePRApiKey                = newLazyRegexp(`(?i)(?:pr_api_key|api_key|apikey)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{8,80})["']`)
	rePRMerchantID            = newLazyRegexp(`(?i)(?:pr_merchant_id|merchant_id|merchantId)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{2,40})["']`)
	rePRPageID                = newLazyRegexp(`(?i)(?:pr_page_id|page_id|pageId)["']?\s*[:=]\s*["']([A-Za-z0-9_.-]{1,80})["']`)
	reYextApiKey              = newLazyRegexp(`(?i)(?:api_key|apiKey)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{8,80})["']`)
	reKhorosMsgID             = newLazyRegexp(`(?i)/(?:td-p|m-p|ba-p|ta-p)/(\d{1,16})(?:[/?#]|$)`)
	reEcwidScriptStore        = newLazyRegexp(`(?i)app\.ecwid\.com/script\.js\?(\d{2,16})`)
	reEcwidPublicTok          = newLazyRegexp(`\b(public_[A-Za-z0-9_-]{12,80})\b`)
	reMedusaPubKey            = newLazyRegexp(`\b(pk_[A-Za-z0-9]{16,120})\b`)
	reMedusaProdSlug          = newLazyRegexp(`(?i)/products/([A-Za-z0-9_.-]{1,160})(?:[/?#]|$)`)
	reBigCartelProd           = newLazyRegexp(`(?i)^/product/([A-Za-z0-9_.-]{1,160})/?$`)
	reSpreeProdPath           = newLazyRegexp(`(?i)/products/([A-Za-z0-9_.-]{1,160})(?:[/?#]|$)`)
	reStatusIOID              = newLazyRegexp(`(?i)/pages/(?:history/)?([0-9a-f]{24})(?:[/?#]|$)`)
	reBeamerProductID         = newLazyRegexp(`(?i)\b_product_id\s*=\s*["']([A-Za-z0-9_-]{4,40})["']`)
	reBeamerLanguage          = newLazyRegexp(`(?i)\b_language\s*=\s*["']([A-Za-z_-]{2,10})["']`)
	reHubSpotHubDBPath        = newLazyRegexp(`(?i)(/(?:_hcms/api/hubdb/v3|hs/api/hubdb/v2)/tables/[A-Za-z0-9_.-]{1,120}/rows)(?:[?"'\s<]|$)`)
	reCMSContentfulPath       = newLazyRegexp(`(?i)^/spaces/[^/]+/environments/[^/]+/entries/[^/]+/?$`)
	reCMSStoryblokPath        = newLazyRegexp(`(?i)^/v2/cdn/stories/.+`)
	reCMSBuilderPath          = newLazyRegexp(`(?i)^/api/v3/content/[^/]+/[^/]+/?$`)
	reCMSStrapiPath           = newLazyRegexp(`(?i)^/api/([A-Za-z0-9_-]{1,64})/([A-Za-z0-9_.-]{1,128})/?$`)
	reShopifyStorefrontToken  = newLazyRegexp(`(?i)(?:storefrontAccessToken|x-shopify-storefront-access-token)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{16,64})["']`)
	reShopifyStorefrontAPIVer = newLazyRegexp(`(?i)/api/(20\d\d-(?:01|04|07|10))/graphql\.json`)
	reShopifyProdHandlePath   = newLazyRegexp(`(?i)/products/([A-Za-z0-9_.-]{1,160})(?:[/?#]|$)`)
)

// PlatformTwinDiscoveryInput configures post-HTML companion twin discovery.
type PlatformTwinDiscoveryInput struct {
	PageURL             string            `json:"pageUrl"`
	AllowPageKeyTwins   *bool             `json:"allowPageKeyTwins,omitempty"`
	Headers             map[string]string `json:"headers,omitempty"`
	SelfHost            string            `json:"selfHost,omitempty"`
	ExistingExtractorID string            `json:"existingExtractorId,omitempty"`
}

// PlatformTwinFormat says how to read the answer of a PlatformTwinCandidate.
type PlatformTwinFormat string

const (
	// PlatformTwinSiteAPI is an API answer that the candidate's adapter formats.
	PlatformTwinSiteAPI PlatformTwinFormat = "site-api"
	// PlatformTwinStoreAPI is a store API answer, which internal/catalog formats with the candidate's adapter.
	PlatformTwinStoreAPI PlatformTwinFormat = "store-api"
	// PlatformTwinBeamerPage is an HTML page of Beamer changelog entries.
	PlatformTwinBeamerPage PlatformTwinFormat = "beamer-page"
)

// PlatformTwinCandidate describes a discovered bounded companion twin endpoint.
type PlatformTwinCandidate struct {
	Matched              bool               `json:"matched"`
	AdapterID            string             `json:"adapterId,omitempty"`
	FetchURL             string             `json:"fetchUrl,omitempty"`
	FallbackFetchURL     string             `json:"fallbackFetchUrl,omitempty"`
	Method               string             `json:"method,omitempty"`
	RequestBody          string             `json:"requestBody,omitempty"`
	ContentType          string             `json:"contentType,omitempty"`
	Headers              map[string]string  `json:"headers,omitempty"`
	Accept               string             `json:"accept,omitempty"`
	RequiresPageKeyOptIn bool               `json:"requiresPageKeyOptIn,omitempty"`
	Format               PlatformTwinFormat `json:"format,omitempty"`
}

type pageKeyEmbeddedConfig struct {
	Provider string `json:"provider"`
	AppID    string `json:"appId"`
	APIKey   string `json:"apiKey"`
	Endpoint string `json:"endpoint"`
	Index    string `json:"indexName"`
	Locale   string `json:"locale"`
	PageID   string `json:"pageId"`
}

// Strictly enforce same-origin (`ch == ph`) for ALL platform companion twins so scraping a third-party site never
// initiates unreviewed cross-domain egress. Cross-domain widget API hosts (`algolia`, `searchspring`, `bazaarvoice`,
// `powerreviews`, `yotpo`, `stockist`, `storemapper`, `storerocket`, `yext-locator`) only operate via same-origin
// direct manifest routes unless separately security-reviewed.
func isAllowedPlatformTwinHost(adapterID, candHost, pageHost string) bool {
	ch := strings.TrimSuffix(strings.ToLower(candHost), ".")
	ph := strings.TrimSuffix(strings.ToLower(pageHost), ".")
	if ch == "" || ph == "" {
		return false
	}
	switch adapterID {
	case "vtex", "sap-commerce-occ", "oracle-commerce", "hcl-websphere-commerce", "lightspeed-ecom",
		"ecwid", "big-cartel", "spree-solidus", "medusa", "saleor",
		"khoros-lithium", "atlassian-statuspage", "aem", "arc-xp", "townnews-blox",
		"algolia", "searchspring", "bazaarvoice", "powerreviews", "yotpo",
		"stockist", "storemapper", "storerocket", "yext-locator",
		"constructor-io", "bloomreach-discovery", "klevu", "coveo", "small-search",
		"okendo", "judge-me", "stamped-loox-junip", "dealer-locator-pack",
		"vanilla-forums", "status-page-pack", "changelog-roadmap-pack", "headless-cms-delivery", "hubspot-cms",
		"shopify-storefront-graphql":
		return ch == ph
	default:
		return false
	}
}

var twinSecretQueryParams = map[string]bool{
	"api_key":                  true,
	"apikey":                   true,
	"api-key":                  true,
	"api_token":                true,
	"appkey":                   true,
	"passkey":                  true,
	"x-algolia-api-key":        true,
	"x-algolia-application-id": true,
	"x-publishable-api-key":    true,
	"publishable_api_key":      true,
	"x-key":                    true,
	"token":                    true,
	"auth_key":                 true,
	"access_token":             true,
	"key":                      true,
}

// ScrubTwinURLSecrets strips credential/key query parameters (`api_key`, `apikey`, `api_token`,
// `appkey`, `passkey`, `x-algolia-api-key`, `x-publishable-api-key`, `publishable_api_key`,
// `x-key`, `token`, `auth_key`, `access_token`, `key`) from twin URLs before returning
// `alternateMarkdownUrl` or response metadata.
func ScrubTwinURLSecrets(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	q := u.Query()
	changed := false
	for k := range q {
		if twinSecretQueryParams[strings.ToLower(k)] {
			q.Del(k)
			changed = true
		}
	}
	if !changed {
		return trimmed
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func isValidCpscRecallNumGo(s string) bool {
	if len(s) < 2 || len(s) > 24 {
		return false
	}
	strippedLen := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' {
			continue
		}
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			strippedLen++
			continue
		}
		return false
	}
	return strippedLen >= 2 && strippedLen <= 24
}

func isValidCpscQueryTermGo(s string, maxLen int) bool {
	if len(s) < 2 || len(s) > maxLen || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '~' || c == ' ' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func hasInvalidPercentEscapeGo(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			if i+2 >= len(s) || !isHexDigitGo(s[i+1]) || !isHexDigitGo(s[i+2]) {
				return true
			}
			i += 2
		}
	}
	return false
}

func isHexDigitGo(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

const unboundedCpscRecallMessage = "saferproducts.gov/RestWebServices/Recall without a filter returns every recall (over 25 MiB). Add at least one filter the API supports: RecallNumber, RecallID, RecallTitle, RecallDescription, RecallDateStart, RecallDateEnd, LastPublishDateStart, LastPublishDateEnd, ProductName, ProductModel, ProductType, ProductDescription, Manufacturer, Importer, Distributor, Retailer, ManufacturerCountry, UPC, Hazard, Injury, Remedy or RemedyOption (e.g., ?RecallTitle=bicycle)."

// cpscRecallFilters are the other filters the recall API applies, in lower case. The API ignores a name it does not
// know (RecallHeading, Units) and then returns every recall, so only names listed here count as a filter.
var cpscRecallFilters = map[string]bool{
	"recallid": true, "recalltitle": true, "recalldescription": true,
	"recalldatestart": true, "recalldateend": true, "lastpublishdatestart": true, "lastpublishdateend": true,
	"productname": true, "productmodel": true, "manufacturer": true, "importer": true, "distributor": true,
	"retailer": true, "manufacturercountry": true, "upc": true, "hazard": true, "injury": true, "remedy": true,
	"remedyoption": true,
}

// CheckUnboundedTwinEndpointGuard blocks unfiltered saferproducts.gov/RestWebServices/Recall dumps (> 25 MiB)
// that lack a filter the API applies.
func CheckUnboundedTwinEndpointGuard(rawURL string) (blocked bool, message string) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil {
		if schemeSep := strings.Index(trimmed, "://"); schemeSep > 0 {
			rest := trimmed[schemeSep+3:]
			slash := strings.IndexAny(rest, "/?#")
			auth := rest
			pathPart := "/"
			if slash >= 0 {
				auth = rest[:slash]
				pathPart = rest[slash:]
			}
			if colon := strings.IndexByte(auth, ':'); colon >= 0 {
				auth = auth[:colon]
			}
			h := strings.TrimSuffix(strings.ToLower(auth), ".")
			if (h == "www.saferproducts.gov" || h == "saferproducts.gov") && hasInvalidPercentEscapeGo(pathPart) {
				return true, "Malformed percent-encoding on saferproducts.gov endpoint."
			}
		}
		return false, ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host != "www.saferproducts.gov" && host != "saferproducts.gov" {
		return false, ""
	}
	decodedPath := u.EscapedPath()
	if decodedPath == "" {
		decodedPath = u.Path
	}
	for pass := 0; pass < 2; pass++ {
		next, pErr := url.PathUnescape(decodedPath)
		if pErr != nil {
			return true, "Malformed percent-encoding on saferproducts.gov endpoint."
		}
		if next == decodedPath {
			break
		}
		decodedPath = next
	}
	var normBuf strings.Builder
	prevSlash := false
	for i := 0; i < len(decodedPath); i++ {
		c := decodedPath[i]
		if c == '/' || c == '\\' {
			if !prevSlash {
				normBuf.WriteByte('/')
				prevSlash = true
			}
			continue
		}
		prevSlash = false
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		normBuf.WriteByte(c)
	}
	normPath := normBuf.String()
	if normPath != "/restwebservices/recall" && !strings.HasPrefix(normPath, "/restwebservices/recall/") {
		return false, ""
	}
	q, qErr := url.ParseQuery(u.RawQuery)
	if qErr != nil {
		return true, unboundedCpscRecallMessage
	}
	var recallMatches, productTypeMatches, productDescMatches []string
	hasOtherFilter := false
	for k, vals := range q {
		key := strings.ToLower(k)
		if cpscRecallFilters[key] {
			for _, v := range vals {
				if v = strings.TrimSpace(v); v != "" && len(v) <= 200 {
					hasOtherFilter = true
				}
			}
		}
		switch key {
		case "recallnumber":
			for _, v := range vals {
				recallMatches = append(recallMatches, strings.TrimSpace(v))
			}
		case "producttype":
			for _, v := range vals {
				productTypeMatches = append(productTypeMatches, strings.TrimSpace(v))
			}
		case "productdescription":
			for _, v := range vals {
				productDescMatches = append(productDescMatches, strings.TrimSpace(v))
			}
		}
	}
	hasValidRecall := len(recallMatches) == 1 && isValidCpscRecallNumGo(recallMatches[0])
	hasValidType := len(recallMatches) == 0 && len(productTypeMatches) == 1 && isValidCpscQueryTermGo(productTypeMatches[0], 60)
	hasValidDesc := len(recallMatches) == 0 && len(productDescMatches) == 1 && isValidCpscQueryTermGo(productDescMatches[0], 80)
	if !hasValidRecall && !hasValidType && !hasValidDesc && !(hasOtherFilter && len(recallMatches) == 0) {
		return true, unboundedCpscRecallMessage
	}
	return false, ""
}

func validatePlatformCandidateURL(adapterID, rawCandidate, pageHost, selfHost string) string {
	trimmed := strings.TrimSpace(rawCandidate)
	if trimmed == "" || !IsSafeDeclarativeTwinURL(trimmed) {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if !isOtherPublicHost(u.Hostname(), selfHost) {
		return ""
	}
	if !isAllowedPlatformTwinHost(adapterID, u.Hostname(), pageHost) {
		return ""
	}
	return u.String()
}

func readHeaderCIPlatform(headers map[string]string, prefix string) bool {
	for k := range headers {
		if strings.HasPrefix(strings.ToLower(k), prefix) {
			return true
		}
	}
	return false
}

func extractPageKeyEmbeddedConfig(scan string) *pageKeyEmbeddedConfig {
	// 1. `<script id="page-key-config" ...>...</script>` or `<script id='page-key-config' ...>...</script>`
	pos := 0
	for pos < len(scan) {
		open, ok := findOpenTagLinearDeclHTML(scan, "script", func(attrStr string) bool {
			idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
			return hasID && strings.EqualFold(strings.TrimSpace(idVal), "page-key-config")
		}, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(scan, "script", open.openEnd)
		if !okClose {
			break
		}
		if closeStart > open.openEnd && closeStart-open.openEnd < 16_384 {
			var cfg pageKeyEmbeddedConfig
			if err := json.Unmarshal([]byte(strings.TrimSpace(scan[open.openEnd:closeStart])), &cfg); err == nil && cfg.Provider != "" {
				return &cfg
			}
		}
		pos = closeEnd
	}
	// 2. `window.__EDGE_PAGE_KEY__ = {...}`
	if idx := strings.Index(scan, "__EDGE_PAGE_KEY__"); idx >= 0 {
		tail := scan[idx:]
		if brace := strings.IndexByte(tail, '{'); brace >= 0 && brace < 32 {
			if rawJSON, _, ok := ExtractBalancedJSONAt(tail, brace, 16_384); ok {
				var cfg pageKeyEmbeddedConfig
				if err := json.Unmarshal([]byte(rawJSON), &cfg); err == nil && cfg.Provider != "" {
					return &cfg
				}
			}
		}
	}
	return nil
}

func isGenericPlatformFallbackForCompanionTwin(existingID string) bool {
	if strings.HasPrefix(existingID, "schema-") {
		return true
	}
	switch existingID {
	case "shopify",
		"woocommerce",
		"bigcommerce-store",
		"squarespace-commerce",
		"sfcc-demandware",
		"shopware-magento",
		"shopify-hydrogen",
		"wix-stores",
		"prestashop",
		"legacy-cart",
		"headless-commerce",
		"square-online",
		"aem",
		"townnews-blox",
		"brightspot",
		"wordpress-vip-newspack",
		"hubspot-cms",
		"headless-cms-delivery",
		"status-page-pack",
		"changelog-roadmap-pack",
		"big-cartel",
		"lightspeed-ecom",
		"medusa",
		"saleor",
		"vtex",
		"sap-commerce-occ",
		"oracle-commerce",
		"hcl-websphere-commerce",
		"spree-solidus",
		"ecwid",
		"khoros-lithium":
		return true
	}
	return false
}

func isSingleDocHeadlessCMSEndpoint(prov, rawEndpoint string) bool {
	u, err := url.Parse(strings.TrimSpace(rawEndpoint))
	if err != nil || strings.ToLower(u.Scheme) != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	p := u.Path
	switch prov {
	case "contentful":
		return reCMSContentfulPath.MatchString(p)
	case "storyblok":
		return reCMSStoryblokPath.MatchString(p)
	case "builder-io":
		return reCMSBuilderPath.MatchString(p)
	case "sanity":
		return strings.Contains(p, "/data/query/") && isSanitySingleDocGROQ(u.Query().Get("query"))
	case "prismic":
		return p == "/api/v2/documents/search" && isPrismicSingleDocQuery(u.Query().Get("q"), hasExactPageSize1(u.Query()))
	case "strapi":
		m := reCMSStrapiPath.FindStringSubmatch(p)
		if len(m) != 3 {
			return false
		}
		return isValidStrapiContentType(m[1]) && isValidStrapiDocID(m[2])
	default:
		// Generic headless-cms-delivery single-doc check across any supported provider endpoint
		if strings.Contains(host, "contentful") {
			return reCMSContentfulPath.MatchString(p)
		}
		if strings.Contains(host, "storyblok") {
			return reCMSStoryblokPath.MatchString(p)
		}
		if strings.Contains(host, "builder.io") {
			return reCMSBuilderPath.MatchString(p)
		}
		if strings.Contains(host, "sanity.io") {
			return strings.Contains(p, "/data/query/") && isSanitySingleDocGROQ(u.Query().Get("query"))
		}
		if strings.Contains(host, "prismic.io") {
			return p == "/api/v2/documents/search" && isPrismicSingleDocQuery(u.Query().Get("q"), hasExactPageSize1(u.Query()))
		}
		m := reCMSStrapiPath.FindStringSubmatch(p)
		if len(m) != 3 {
			return false
		}
		return isValidStrapiContentType(m[1]) && isValidStrapiDocID(m[2])
	}
}

func buildShopifyStorefrontGraphQLBody(urlPath string) string {
	if pm := reShopifyProdHandlePath.FindStringSubmatch(urlPath); len(pm) == 2 {
		payload := map[string]any{
			"query": `query EdgeFetchStorefrontProduct($handle: String!) { product(handle: $handle) { id handle title description vendor productType onlineStoreUrl priceRange { minVariantPrice { amount currencyCode } maxVariantPrice { amount currencyCode } } images(first: 3) { edges { node { url altText } } } variants(first: 15) { edges { node { id title sku availableForSale price { amount currencyCode } } } } } }`,
			"variables": map[string]string{
				"handle": pm[1],
			},
		}
		b, _ := json.Marshal(payload)
		return string(b)
	}
	payload := map[string]any{
		"query": `query EdgeFetchStorefrontProducts { products(first: 20) { edges { node { id handle title description vendor productType onlineStoreUrl priceRange { minVariantPrice { amount currencyCode } maxVariantPrice { amount currencyCode } } images(first: 1) { edges { node { url altText } } } variants(first: 10) { edges { node { id title sku availableForSale price { amount currencyCode } } } } } } } }`,
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// FormatPlatformTwin formats the answer of a PlatformTwinSiteAPI or PlatformTwinBeamerPage candidate.
func FormatPlatformTwin(found PlatformTwinCandidate, body, pageURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	if body == "" || len(body) > maxSiteJSONBytes {
		return nil, false
	}
	if found.Format == PlatformTwinBeamerPage {
		return formatChangelogBeamerHTML(body, pageURL, htmlToMD)
	}
	return formatWithFirstJSONRoute(found.AdapterID, body, pageURL)
}
