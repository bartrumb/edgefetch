package extract

import (
	"encoding/json"
	"fmt"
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
	if !isSafePublicHostnameWithSelfSchemaGo(u.Hostname(), selfHost) {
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

// DiscoverPlatformCompanionTwin inspects bounded HTML and headers to discover a safe companion twin endpoint.
// When `in.AllowPageKeyTwins` is false, `page-key` adapters (`algolia`, `bazaarvoice`, `powerreviews`,
// `yext-locator`, etc.) are NEVER scanned or returned. Domain-specific adapters (and explicit `arc-xp` /
// `smartetailing` / `gs1-us-datahub` / `recharge-bold-subscriptions` / `suspension-cockpit-compat`) suppress
// companion twin discovery so generic platform twins (e.g. `aem`, `shopify-storefront-graphql`) do not preempt them.
func DiscoverPlatformCompanionTwin(rawHTML string, in PlatformTwinDiscoveryInput) PlatformTwinCandidate {
	if existingID := strings.ToLower(strings.TrimSpace(in.ExistingExtractorID)); existingID != "" {
		if !isGenericPlatformFallbackForCompanionTwin(existingID) {
			return PlatformTwinCandidate{}
		}
	}
	pageU, err := url.Parse(strings.TrimSpace(in.PageURL))
	if err != nil || strings.ToLower(pageU.Scheme) != "https" || pageU.User != nil {
		return PlatformTwinCandidate{}
	}
	if port := pageU.Port(); port != "" && port != "443" {
		return PlatformTwinCandidate{}
	}
	pageHost := strings.TrimSuffix(strings.ToLower(pageU.Hostname()), ".")
	if !isSafePublicHostnameWithSelfSchemaGo(pageHost, in.SelfHost) {
		return PlatformTwinCandidate{}
	}
	// An archived page carries the archived site's platform markers, but its host is the replay host: same-origin
	// candidates would target web.archive.org with the archived path stripped.
	if IsWaybackReplayHost(pageHost) {
		return PlatformTwinCandidate{}
	}
	if rawHTML == "" && len(in.Headers) == 0 {
		return PlatformTwinCandidate{}
	}

	markerSlice := rawHTML
	if len(markerSlice) > maxPlatformMarkerScanBytes {
		markerSlice = markerSlice[:maxPlatformMarkerScanBytes]
	}
	configSlice := rawHTML
	if len(configSlice) > maxPlatformConfigScanBytes {
		configSlice = configSlice[:maxPlatformConfigScanBytes]
	}

	// --- Gate 1: page-key adapters (ON by default; opt-out via AllowPageKeyTwins = false) ---
	if allowPageKeyTwinsEnabled(in.AllowPageKeyTwins) {
		if cfg := extractPageKeyEmbeddedConfig(configSlice); cfg != nil {
			prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
			if prov == "yext" {
				prov = "yext-locator"
			}
			switch prov {
			case "algolia":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("algolia", cfg.Endpoint, pageHost, in.SelfHost)
				} else if cfg.AppID != "" {
					idxName := firstNonEmpty(cfg.Index, "products")
					cand := fmt.Sprintf("https://%s-dsn.algolia.net/1/indexes/%s/query", strings.ToLower(cfg.AppID), url.PathEscape(idxName))
					target = validatePlatformCandidateURL("algolia", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					if uTarget, errU := url.Parse(target); errU == nil {
						q := uTarget.Query()
						hasAppIDParam := false
						hasAPIKeyParam := false
						for k := range q {
							lk := strings.ToLower(k)
							if lk == "x-algolia-application-id" {
								hasAppIDParam = true
							} else if lk == "x-algolia-api-key" {
								hasAPIKeyParam = true
							}
						}
						changed := false
						if cfg.AppID != "" && !hasAppIDParam {
							q.Set("x-algolia-application-id", cfg.AppID)
							changed = true
						}
						if cfg.APIKey != "" && !hasAPIKeyParam {
							q.Set("x-algolia-api-key", cfg.APIKey)
							changed = true
						}
						if changed {
							uTarget.RawQuery = q.Encode()
							target = uTarget.String()
						}
					}
					qText := strings.TrimSpace(pageU.Query().Get("q"))
					if qText == "" {
						qText = strings.TrimSpace(pageU.Query().Get("query"))
					}
					reqBody, _ := json.Marshal(map[string]any{"query": qText, "hitsPerPage": 20})
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "algolia",
						FetchURL:             target,
						Method:               "POST",
						RequestBody:          string(reqBody),
						ContentType:          "application/json",
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinSiteAPI,
					}
				}
			case "bazaarvoice":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("bazaarvoice", cfg.Endpoint, pageHost, in.SelfHost)
				} else if cfg.APIKey != "" && cfg.AppID != "" {
					cand := fmt.Sprintf("https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=%s&Filter=ProductId:%s&Include=Products&Stats=Reviews&Limit=25",
						url.QueryEscape(cfg.APIKey), url.QueryEscape(cfg.AppID))
					target = validatePlatformCandidateURL("bazaarvoice", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "bazaarvoice",
						FetchURL:             target,
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinSiteAPI,
					}
				}
			case "powerreviews":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("powerreviews", cfg.Endpoint, pageHost, in.SelfHost)
				} else if cfg.APIKey != "" && cfg.AppID != "" && cfg.PageID != "" {
					loc := firstNonEmpty(cfg.Locale, "en_US")
					cand := fmt.Sprintf("https://readservices-b2c.powerreviews.com/m/%s/l/%s/product/%s/reviews?apikey=%s",
						url.PathEscape(cfg.AppID), url.PathEscape(loc), url.PathEscape(cfg.PageID), url.QueryEscape(cfg.APIKey))
					target = validatePlatformCandidateURL("powerreviews", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "powerreviews",
						FetchURL:             target,
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinSiteAPI,
					}
				}
			case "yext-locator":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("yext-locator", cfg.Endpoint, pageHost, in.SelfHost)
				} else if cfg.APIKey != "" {
					cand := fmt.Sprintf("https://liveapi.yext.com/v2/accounts/me/entities?api_key=%s&v=20261101", url.QueryEscape(cfg.APIKey))
					target = validatePlatformCandidateURL("yext-locator", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "yext-locator",
						FetchURL:             target,
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinSiteAPI,
					}
				}
			case "ecwid":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("ecwid", cfg.Endpoint, pageHost, in.SelfHost)
				} else if cfg.AppID != "" && cfg.APIKey != "" {
					cand := fmt.Sprintf("https://app.ecwid.com/api/v3/%s/products?token=%s&limit=25",
						url.PathEscape(cfg.AppID), url.QueryEscape(cfg.APIKey))
					target = validatePlatformCandidateURL("ecwid", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "ecwid",
						FetchURL:             target,
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinStoreAPI,
					}
				}
			case "medusa":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("medusa", cfg.Endpoint, pageHost, in.SelfHost)
				} else {
					cand := fmt.Sprintf("https://%s/store/products?limit=25", pageHost)
					if pm := reMedusaProdSlug.FindStringSubmatch(pageU.Path); len(pm) == 2 {
						cand = fmt.Sprintf("https://%s/store/products?handle=%s&limit=25", pageHost, url.QueryEscape(pm[1]))
					}
					target = validatePlatformCandidateURL("medusa", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					var hdrs map[string]string
					if strings.TrimSpace(cfg.APIKey) != "" {
						hdrs = map[string]string{"x-publishable-api-key": strings.TrimSpace(cfg.APIKey)}
					}
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "medusa",
						FetchURL:             target,
						Headers:              hdrs,
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinStoreAPI,
					}
				}
			case "constructor-io", "bloomreach-discovery", "coveo", "small-search", "dealer-locator-pack":
				if strings.TrimSpace(cfg.Endpoint) != "" {
					if target := validatePlatformCandidateURL(prov, cfg.Endpoint, pageHost, in.SelfHost); target != "" {
						return PlatformTwinCandidate{
							Matched:              true,
							AdapterID:            prov,
							FetchURL:             target,
							Accept:               "application/json",
							RequiresPageKeyOptIn: true,
							Format:               PlatformTwinSiteAPI,
						}
					}
				}
			case "klevu":
				if strings.TrimSpace(cfg.Endpoint) != "" {
					if target := validatePlatformCandidateURL("klevu", cfg.Endpoint, pageHost, in.SelfHost); target != "" {
						qText := firstNonEmpty(pageU.Query().Get("q"), pageU.Query().Get("query"))
						reqBody, _ := json.Marshal(map[string]any{
							"context": map[string]any{"apiKeys": []string{cfg.APIKey}},
							"recordQueries": []map[string]any{
								{
									"id":            "productList",
									"typeOfRequest": "SEARCH",
									"settings": map[string]any{
										"query": map[string]any{"term": qText},
										"limit": 10,
									},
								},
							},
						})
						return PlatformTwinCandidate{
							Matched:              true,
							AdapterID:            "klevu",
							FetchURL:             target,
							Method:               "POST",
							RequestBody:          string(reqBody),
							ContentType:          "application/json",
							Accept:               "application/json",
							RequiresPageKeyOptIn: true,
							Format:               PlatformTwinSiteAPI,
						}
					}
				}
			case "headless-cms-delivery", "sanity", "storyblok", "prismic", "contentful", "builder-io", "strapi":
				var cand string
				if strings.TrimSpace(cfg.Endpoint) != "" && isSingleDocHeadlessCMSEndpoint(prov, cfg.Endpoint) {
					cand = cfg.Endpoint
				} else if prov == "strapi" && cfg.Index != "" && cfg.PageID != "" {
					cand = fmt.Sprintf("https://%s/api/%s/%s", pageHost, url.PathEscape(cfg.Index), url.PathEscape(cfg.PageID))
				}
				if cand != "" {
					if target := validatePlatformCandidateURL("headless-cms-delivery", cand, pageHost, in.SelfHost); target != "" {
						return PlatformTwinCandidate{
							Matched:              true,
							AdapterID:            "headless-cms-delivery",
							FetchURL:             target,
							Accept:               "application/json",
							RequiresPageKeyOptIn: true,
							Format:               PlatformTwinSiteAPI,
						}
					}
				}
			case "shopify-storefront-graphql":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("shopify-storefront-graphql", cfg.Endpoint, pageHost, in.SelfHost)
				} else {
					cand := fmt.Sprintf("https://%s/api/2024-10/graphql.json", pageHost)
					target = validatePlatformCandidateURL("shopify-storefront-graphql", cand, pageHost, in.SelfHost)
				}
				if target != "" {
					reqBody := buildShopifyStorefrontGraphQLBody(pageU.Path)
					var hdrs map[string]string
					if tok := strings.TrimSpace(cfg.APIKey); tok != "" {
						hdrs = map[string]string{"X-Shopify-Storefront-Access-Token": tok}
					}
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "shopify-storefront-graphql",
						FetchURL:             target,
						Method:               "POST",
						RequestBody:          reqBody,
						ContentType:          "application/json",
						Headers:              hdrs,
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinSiteAPI,
					}
				}
			}
		}

		// Real-world vendor page-key markers (also strictly gated on AllowPageKeyTwins!)
		if strings.Contains(markerSlice, "algoliasearch") {
			if m := reAlgoliaSearch.FindStringSubmatch(configSlice); len(m) == 3 {
				idxName := "products"
				if im := reAlgoliaIndex.FindStringSubmatch(configSlice); len(im) == 2 {
					idxName = im[1]
				}
				cand := fmt.Sprintf("https://%s-dsn.algolia.net/1/indexes/%s/query?x-algolia-application-id=%s&x-algolia-api-key=%s",
					strings.ToLower(m[1]), url.PathEscape(idxName), url.QueryEscape(m[1]), url.QueryEscape(m[2]))
				if target := validatePlatformCandidateURL("algolia", cand, pageHost, in.SelfHost); target != "" {
					qText := strings.TrimSpace(pageU.Query().Get("q"))
					reqBody, _ := json.Marshal(map[string]any{"query": qText, "hitsPerPage": 20})
					return PlatformTwinCandidate{
						Matched: true, AdapterID: "algolia", FetchURL: target, Method: "POST",
						RequestBody: string(reqBody), ContentType: "application/json", Accept: "application/json",
						RequiresPageKeyOptIn: true, Format: PlatformTwinSiteAPI,
					}
				}
			}
		}
		if strings.Contains(markerSlice, "bazaarvoice.com/") || strings.Contains(markerSlice, "bvapi.js") || strings.Contains(markerSlice, "BV.configure") {
			pm := reBVPasskey.FindStringSubmatch(configSlice)
			idm := reBVProductID.FindStringSubmatch(configSlice)
			if len(pm) == 2 && len(idm) == 2 {
				cand := fmt.Sprintf("https://api.bazaarvoice.com/data/reviews.json?apiversion=5.4&passkey=%s&Filter=ProductId:%s&Include=Products&Stats=Reviews&Limit=25",
					url.QueryEscape(pm[1]), url.QueryEscape(idm[1]))
				if target := validatePlatformCandidateURL("bazaarvoice", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{
						Matched: true, AdapterID: "bazaarvoice", FetchURL: target, Accept: "application/json",
						RequiresPageKeyOptIn: true, Format: PlatformTwinSiteAPI,
					}
				}
			}
		}
		if strings.Contains(markerSlice, "powerreviews.com/") || strings.Contains(markerSlice, "POWERREVIEWS.") {
			km := rePRApiKey.FindStringSubmatch(configSlice)
			mm := rePRMerchantID.FindStringSubmatch(configSlice)
			pm := rePRPageID.FindStringSubmatch(configSlice)
			if len(km) == 2 && len(mm) == 2 && len(pm) == 2 {
				cand := fmt.Sprintf("https://readservices-b2c.powerreviews.com/m/%s/l/en_US/product/%s/reviews?apikey=%s",
					url.PathEscape(mm[1]), url.PathEscape(pm[1]), url.QueryEscape(km[1]))
				if target := validatePlatformCandidateURL("powerreviews", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{
						Matched: true, AdapterID: "powerreviews", FetchURL: target, Accept: "application/json",
						RequiresPageKeyOptIn: true, Format: PlatformTwinSiteAPI,
					}
				}
			}
		}
		if strings.Contains(markerSlice, "liveapi.yext.com/") || strings.Contains(markerSlice, "ANSWERS.init") {
			if km := reYextApiKey.FindStringSubmatch(configSlice); len(km) == 2 {
				cand := fmt.Sprintf("https://liveapi.yext.com/v2/accounts/me/entities?api_key=%s&v=20261101", url.QueryEscape(km[1]))
				if target := validatePlatformCandidateURL("yext-locator", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{
						Matched: true, AdapterID: "yext-locator", FetchURL: target, Accept: "application/json",
						RequiresPageKeyOptIn: true, Format: PlatformTwinSiteAPI,
					}
				}
			}
		}
		// ecwid (strictly same-origin)
		if pageHost == "app.ecwid.com" && (strings.Contains(markerSlice, "app.ecwid.com/script.js") || strings.Contains(markerSlice, "xProductBrowser")) {
			sm := reEcwidScriptStore.FindStringSubmatch(configSlice)
			tm := reEcwidPublicTok.FindStringSubmatch(configSlice)
			if len(sm) == 2 && len(tm) == 2 {
				cand := fmt.Sprintf("https://app.ecwid.com/api/v3/%s/products?token=%s&limit=25", url.PathEscape(sm[1]), url.QueryEscape(tm[1]))
				if target := validatePlatformCandidateURL("ecwid", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{
						Matched: true, AdapterID: "ecwid", FetchURL: target, Accept: "application/json",
						RequiresPageKeyOptIn: true, Format: PlatformTwinStoreAPI,
					}
				}
			}
		}
		// medusa (strictly same-origin; passes x-publishable-api-key header)
		if strings.Contains(markerSlice, "_medusa_") || strings.Contains(markerSlice, "medusajs") ||
			(strings.Contains(configSlice, "prod_01") && strings.Contains(configSlice, "variant_01")) {
			if km := reMedusaPubKey.FindStringSubmatch(configSlice); len(km) == 2 {
				cand := fmt.Sprintf("https://%s/store/products?limit=25", pageHost)
				if pm := reMedusaProdSlug.FindStringSubmatch(pageU.Path); len(pm) == 2 {
					cand = fmt.Sprintf("https://%s/store/products?handle=%s&limit=25", pageHost, url.QueryEscape(pm[1]))
				}
				if target := validatePlatformCandidateURL("medusa", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{
						Matched: true, AdapterID: "medusa", FetchURL: target,
						Headers:              map[string]string{"x-publishable-api-key": km[1]},
						Accept:               "application/json",
						RequiresPageKeyOptIn: true, Format: PlatformTwinStoreAPI,
					}
				}
			}
		}
		// shopify-storefront-graphql (strictly same-origin; POST /api/<ver>/graphql.json)
		if strings.Contains(markerSlice, "storefrontAccessToken") ||
			strings.Contains(markerSlice, "StorefrontAccessToken") ||
			strings.Contains(markerSlice, "x-shopify-storefront-access-token") ||
			strings.Contains(configSlice, "storefrontAccessToken") {
			if tm := reShopifyStorefrontToken.FindStringSubmatch(configSlice); len(tm) == 2 {
				apiVer := "2024-10"
				if vm := reShopifyStorefrontAPIVer.FindStringSubmatch(configSlice); len(vm) == 2 {
					apiVer = vm[1]
				}
				cand := fmt.Sprintf("https://%s/api/%s/graphql.json", pageHost, apiVer)
				if target := validatePlatformCandidateURL("shopify-storefront-graphql", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{
						Matched:              true,
						AdapterID:            "shopify-storefront-graphql",
						FetchURL:             target,
						Method:               "POST",
						RequestBody:          buildShopifyStorefrontGraphQLBody(pageU.Path),
						ContentType:          "application/json",
						Headers:              map[string]string{"X-Shopify-Storefront-Access-Token": tm[1]},
						Accept:               "application/json",
						RequiresPageKeyOptIn: true,
						Format:               PlatformTwinSiteAPI,
					}
				}
			}
		}
	}

	// --- Gate 2: Keyless (`pub`) platform multipliers ---

	if readHeaderCIPlatform(in.Headers, "x-vtex-") ||
		strings.Contains(markerSlice, "vtexassets.com") ||
		strings.Contains(markerSlice, "vteximg.com.br") ||
		strings.Contains(markerSlice, "vtex.cmc") ||
		strings.Contains(markerSlice, "vtex.render-runtime") ||
		(strings.Contains(markerSlice, "__RUNTIME__") &&
			(strings.Contains(markerSlice, "vtex") || (strings.Contains(markerSlice, `"account"`) && strings.Contains(markerSlice, `"workspace"`)))) {
		if pm := reVTEXProdID.FindStringSubmatch(configSlice); len(pm) == 2 {
			cand := fmt.Sprintf("https://%s/api/catalog_system/pub/products/search?fq=productId:%s", pageHost, url.QueryEscape(pm[1]))
			if target := validatePlatformCandidateURL("vtex", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "vtex", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		}
		if strings.HasSuffix(strings.ToLower(pageU.Path), "/p") && len(pageU.Path) > 3 {
			cand := fmt.Sprintf("https://%s/api/catalog_system/pub/products/search%s", pageHost, pageU.EscapedPath())
			if target := validatePlatformCandidateURL("vtex", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "vtex", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		}
	}

	// sap-commerce-occ
	if strings.Contains(markerSlice, "<cx-storefront") ||
		strings.Contains(markerSlice, "occ-backend-base-url") ||
		strings.Contains(markerSlice, "spartacus-") ||
		strings.Contains(markerSlice, "cx-page-layout") ||
		strings.Contains(markerSlice, "/occ/v2/") {
		crossHostBackend := false
		if strings.Contains(markerSlice, "occ-backend-base-url") {
			rawBackend := ""
			if bm := reSAPBackendBaseURL.FindStringSubmatch(markerSlice); len(bm) == 2 {
				rawBackend = bm[1]
			} else if bm := reSAPBackendMetaRev.FindStringSubmatch(markerSlice); len(bm) == 2 {
				rawBackend = bm[1]
			}
			if rawBackend != "" {
				if bu, bErr := url.Parse(strings.TrimSpace(rawBackend)); bErr == nil {
					if bHost := strings.ToLower(strings.TrimSuffix(bu.Hostname(), ".")); bHost != "" && !strings.EqualFold(bHost, pageHost) {
						crossHostBackend = true
					}
				}
			}
		}
		if !crossHostBackend {
			if cm := reSAPPathCode.FindStringSubmatch(pageU.Path); len(cm) == 2 {
				site := "electronics"
				if sm := reSAPSiteOccBase.FindStringSubmatch(configSlice); len(sm) == 2 {
					site = sm[1]
				}
				cand := fmt.Sprintf("https://%s/occ/v2/%s/products/%s?fields=FULL", pageHost, url.PathEscape(site), url.PathEscape(cm[1]))
				if target := validatePlatformCandidateURL("sap-commerce-occ", cand, pageHost, in.SelfHost); target != "" {
					return PlatformTwinCandidate{Matched: true, AdapterID: "sap-commerce-occ", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
				}
			}
		}
	}

	// oracle-commerce
	if strings.Contains(markerSlice, "/ccstore/") || strings.Contains(markerSlice, "/ccstoreui/") || strings.Contains(markerSlice, "ccStorePageData") {
		prodID := ""
		if pm := reOracleProdPath.FindStringSubmatch(pageU.Path); len(pm) == 2 {
			prodID = pm[1]
		} else if rm := reOracleRepoID.FindStringSubmatch(configSlice); len(rm) == 2 {
			prodID = rm[1]
		}
		if prodID != "" {
			cand := fmt.Sprintf("https://%s/ccstore/v1/products/%s", pageHost, url.PathEscape(prodID))
			if target := validatePlatformCandidateURL("oracle-commerce", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "oracle-commerce", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		}
	}

	// hcl-websphere-commerce
	if strings.Contains(markerSlice, "/wcsstore/") ||
		strings.Contains(markerSlice, "/wcs/resources/store/") ||
		strings.Contains(markerSlice, "WC.Catalog") ||
		strings.Contains(markerSlice, "wc.render.getRefreshControllerById") ||
		strings.Contains(markerSlice, "WCParamJS") {
		sm := reHCLWCSStoreID.FindStringSubmatch(configSlice)
		pm := reHCLWCSPartNum.FindStringSubmatch(configSlice)
		if len(pm) != 2 {
			pm = reHCLWCSPartNum.FindStringSubmatch(pageU.Path)
		}
		if len(sm) == 2 && len(pm) == 2 {
			cand := fmt.Sprintf("https://%s/wcs/resources/store/%s/productview/byPartNumber/%s", pageHost, url.PathEscape(sm[1]), url.PathEscape(pm[1]))
			if target := validatePlatformCandidateURL("hcl-websphere-commerce", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "hcl-websphere-commerce", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		}
	}

	// lightspeed-ecom
	if (strings.Contains(markerSlice, "cdn.shoplightspeed.com") ||
		strings.Contains(markerSlice, "assets.shoplightspeed.com") ||
		strings.Contains(markerSlice, "assets.webshopapp.com") ||
		strings.Contains(markerSlice, "webshopapp.com/assets/") ||
		strings.Contains(markerSlice, `name="seoshop"`) ||
		strings.Contains(markerSlice, `name='seoshop'`)) &&
		!strings.Contains(pageU.RawQuery, "format=json") {
		uCopy := *pageU
		uCopy.Fragment = ""
		uCopy.User = nil
		q := uCopy.Query()
		q.Set("format", "json")
		uCopy.RawQuery = q.Encode()
		if target := validatePlatformCandidateURL("lightspeed-ecom", uCopy.String(), pageHost, in.SelfHost); target != "" {
			return PlatformTwinCandidate{Matched: true, AdapterID: "lightspeed-ecom", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
		}
	}

	// big-cartel (same-origin `/product/<slug>.js` or `/products.json`)
	if pageHost != "www.bigcartel.com" && pageHost != "bigcartel.com" &&
		pageHost != "api.bigcartel.com" && pageHost != "my.bigcartel.com" &&
		pageHost != "developers.bigcartel.com" && pageHost != "blog.bigcartel.com" &&
		pageHost != "assets.bigcartel.com" && pageHost != "help.bigcartel.com" &&
		(strings.Contains(markerSlice, "Served from Big Cartel Storefront") ||
			strings.Contains(markerSlice, `name="generator" content="Big Cartel"`) ||
			strings.Contains(markerSlice, `name='generator' content='Big Cartel'`) ||
			strings.Contains(markerSlice, "assets.bigcartel.com/product_images/")) {
		if pm := reBigCartelProd.FindStringSubmatch(pageU.Path); len(pm) == 2 && !strings.HasSuffix(strings.ToLower(pm[1]), ".js") {
			cand := fmt.Sprintf("https://%s/product/%s.js", pageHost, url.PathEscape(pm[1]))
			if target := validatePlatformCandidateURL("big-cartel", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "big-cartel", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		} else if pageU.Path == "" || pageU.Path == "/" || strings.HasPrefix(strings.ToLower(pageU.Path), "/products") || strings.HasPrefix(strings.ToLower(pageU.Path), "/category/") {
			cand := fmt.Sprintf("https://%s/products.json", pageHost)
			if target := validatePlatformCandidateURL("big-cartel", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "big-cartel", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		}
	}

	// spree-solidus (same-origin `/api/v2/storefront/products/<slug>` when v2 API hint is present; skip demo.solidus.io where robots disallows /api)
	if pageHost != "demo.solidus.io" &&
		(strings.Contains(markerSlice, "spree_") || strings.Contains(markerSlice, `data-hook="product_`) || strings.Contains(markerSlice, "spree-product")) &&
		strings.Contains(configSlice, "/api/v2/storefront") {
		if pm := reSpreeProdPath.FindStringSubmatch(pageU.Path); len(pm) == 2 {
			cand := fmt.Sprintf("https://%s/api/v2/storefront/products/%s?include=variants,images", pageHost, url.PathEscape(pm[1]))
			if target := validatePlatformCandidateURL("spree-solidus", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "spree-solidus", FetchURL: target, Accept: "application/json", Format: PlatformTwinStoreAPI}
			}
		}
	}

	// saleor (strictly same-origin POST `/graphql/` when same-origin GraphQL hint is present; never cross-origin)
	if (strings.Contains(markerSlice, "saleor-storefront") || strings.Contains(markerSlice, "@saleor/") || strings.Contains(pageHost, "saleor.")) &&
		strings.Contains(configSlice, "/graphql") &&
		!strings.Contains(configSlice, "storefront1.saleor.cloud") {
		cand := fmt.Sprintf("https://%s/graphql/", pageHost)
		if target := validatePlatformCandidateURL("saleor", cand, pageHost, in.SelfHost); target != "" {
			reqBody, _ := json.Marshal(map[string]string{
				"query": `query EdgeFetchProducts { products(first: 25, channel: "default") { pageInfo { hasNextPage endCursor } edges { node { id slug name description category { name slug } thumbnail { url alt } pricing { priceRange { start { gross { amount currency } } stop { gross { amount currency } } } } variants { id name sku quantityAvailable pricing { price { gross { amount currency } } } } } } } }`,
			})
			return PlatformTwinCandidate{
				Matched: true, AdapterID: "saleor", FetchURL: target, Method: "POST",
				RequestBody: string(reqBody), ContentType: "application/json", Accept: "application/json",
				Format: PlatformTwinStoreAPI,
			}
		}
	}

	if strings.Contains(markerSlice, "searchspring.net/") || strings.Contains(markerSlice, "searchspring.io/") || strings.Contains(markerSlice, "data-searchspring-site") {
		if sm := reSearchspringSite.FindStringSubmatch(configSlice); len(sm) == 2 {
			qText := firstNonEmpty(pageU.Query().Get("q"), pageU.Query().Get("query"))
			cand := fmt.Sprintf("https://api.searchspring.net/api/search/search.json?siteId=%s&q=%s&resultsFormat=native", url.QueryEscape(sm[1]), url.QueryEscape(qText))
			if target := validatePlatformCandidateURL("searchspring", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "searchspring", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	if strings.Contains(markerSlice, "staticw2.yotpo.com/") || strings.Contains(markerSlice, "yotpo.com/v1/loader/") || strings.Contains(markerSlice, "yotpo-main-widget") {
		var appKey string
		if sm := reYotpoScript.FindStringSubmatch(configSlice); len(sm) >= 3 {
			appKey = firstNonEmpty(sm[1], sm[2])
		} else if am := reYotpoAppKey.FindStringSubmatch(configSlice); len(am) == 2 {
			appKey = am[1]
		}
		pm := reYotpoProductID.FindStringSubmatch(configSlice)
		if appKey != "" && len(pm) == 2 {
			cand := fmt.Sprintf("https://api-cdn.yotpo.com/v1/widget/%s/products/%s/reviews.json", url.PathEscape(appKey), url.PathEscape(pm[1]))
			if target := validatePlatformCandidateURL("yotpo", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "yotpo", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	if strings.Contains(markerSlice, "stockist.co/api/") || strings.Contains(markerSlice, "stockist.co/embed/") || strings.Contains(markerSlice, "data-stockist-widget-tag") {
		if tm := reStockistTag.FindStringSubmatch(configSlice); len(tm) == 2 {
			cand := fmt.Sprintf("https://stockist.co/api/v1/%s/locations/all", url.PathEscape(tm[1]))
			if target := validatePlatformCandidateURL("stockist", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "stockist", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	if strings.Contains(markerSlice, "storemapper.co/api/") || strings.Contains(markerSlice, "storemapper.co/js/") || strings.Contains(markerSlice, "data-storemapper") {
		if sm := reStoremapperID.FindStringSubmatch(configSlice); len(sm) == 2 {
			cand := fmt.Sprintf("https://www.storemapper.co/api/users/%s/stores.json", url.PathEscape(sm[1]))
			if target := validatePlatformCandidateURL("storemapper", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "storemapper", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	if strings.Contains(markerSlice, "storerocket.io/api/") || strings.Contains(markerSlice, "cdn.storerocket.io/") || strings.Contains(markerSlice, "data-storerocket-id") {
		if sm := reStoreRocketID.FindStringSubmatch(configSlice); len(sm) == 2 {
			cand := fmt.Sprintf("https://storerocket.io/api/user/%s/locations", url.PathEscape(sm[1]))
			if target := validatePlatformCandidateURL("storerocket", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "storerocket", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	if strings.Contains(markerSlice, "lia-message") || strings.Contains(markerSlice, "LITHIUM.") {
		if km := reKhorosMsgID.FindStringSubmatch(pageU.Path); len(km) == 2 {
			cand := fmt.Sprintf("https://%s/api/2.0/messages/%s", pageHost, km[1])
			if target := validatePlatformCandidateURL("khoros-lithium", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "khoros-lithium", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	// aem (excluding govinfo.gov and /content/pkg/)
	if pageHost != "www.govinfo.gov" && pageHost != "govinfo.gov" &&
		!strings.HasPrefix(strings.ToLower(pageU.Path), "/content/pkg/") &&
		(strings.Contains(markerSlice, "/etc.clientlibs/") || strings.Contains(markerSlice, "aem-Grid") || strings.Contains(markerSlice, "data-cmp-is") || strings.Contains(markerSlice, "data-cq-")) {
		cleanPath := pageU.EscapedPath()
		if len(cleanPath) >= 5 && strings.EqualFold(cleanPath[len(cleanPath)-5:], ".html") {
			cleanPath = cleanPath[:len(cleanPath)-5]
		}
		cleanPath = strings.TrimRight(cleanPath, "/")
		if cleanPath == "" {
			cleanPath = "/content"
		}
		lowerClean := strings.ToLower(cleanPath)
		if !strings.HasSuffix(lowerClean, ".model.json") && !strings.HasSuffix(lowerClean, ".infinity.json") {
			modelURL := validatePlatformCandidateURL("aem", fmt.Sprintf("https://%s%s.model.json", pageHost, cleanPath), pageHost, in.SelfHost)
			infURL := validatePlatformCandidateURL("aem", fmt.Sprintf("https://%s%s.infinity.json", pageHost, cleanPath), pageHost, in.SelfHost)
			if modelURL != "" {
				return PlatformTwinCandidate{
					Matched: true, AdapterID: "aem", FetchURL: modelURL, FallbackFetchURL: infURL,
					Accept: "application/json", Format: PlatformTwinSiteAPI,
				}
			}
		}
	}

	// arc-xp (only if Fusion.globalContent was not already present inline)
	if !strings.Contains(configSlice, "Fusion.globalContent") &&
		(strings.Contains(markerSlice, "Fusion.contextPath") ||
			strings.Contains(markerSlice, "/pf/resources/") ||
			strings.Contains(markerSlice, "arcpublishing.com/pf/") ||
			strings.Contains(markerSlice, "arcpublishing.com/resizer/")) {
		qPayload, _ := json.Marshal(map[string]string{"website_url": pageU.Path})
		cand := fmt.Sprintf("https://%s/pf/api/v3/content/fetch/story-by-url?query=%s", pageHost, url.QueryEscape(string(qPayload)))
		if target := validatePlatformCandidateURL("arc-xp", cand, pageHost, in.SelfHost); target != "" {
			return PlatformTwinCandidate{Matched: true, AdapterID: "arc-xp", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
		}
	}

	// townnews-blox
	if (strings.Contains(markerSlice, "cdn.bloxcms.com") ||
		strings.Contains(markerSlice, "bloxcms.com/shared-content/") ||
		strings.Contains(markerSlice, "bloxcms.com/content/") ||
		strings.Contains(markerSlice, "tncms-") ||
		strings.Contains(markerSlice, "TN.Asset")) &&
		!strings.Contains(pageU.RawQuery, "f=json") {
		uCopy := *pageU
		uCopy.Fragment = ""
		uCopy.User = nil
		q := uCopy.Query()
		q.Set("f", "json")
		uCopy.RawQuery = q.Encode()
		if target := validatePlatformCandidateURL("townnews-blox", uCopy.String(), pageHost, in.SelfHost); target != "" {
			return PlatformTwinCandidate{Matched: true, AdapterID: "townnews-blox", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
		}
	}

	// status-page-pack (avoid Atlassian Statuspage markers)
	lowPath := strings.ToLower(pageU.Path)
	if !strings.Contains(markerSlice, "cdn.statuspage.io") &&
		!strings.Contains(markerSlice, "sp-container") &&
		!strings.Contains(markerSlice, "Powered by Statuspage") &&
		!strings.HasSuffix(lowPath, ".json") &&
		!strings.HasPrefix(lowPath, "/1.0/status/") &&
		!strings.HasPrefix(lowPath, "/api/v1/") {
		var statusCand string
		if strings.Contains(markerSlice, "instatus") || strings.Contains(markerSlice, "Powered by Instatus") {
			statusCand = fmt.Sprintf("https://%s/summary.json", pageHost)
		} else if strings.Contains(markerSlice, "betterstack") || strings.Contains(markerSlice, "betteruptime") {
			statusCand = fmt.Sprintf("https://%s/index.json", pageHost)
		} else if strings.Contains(markerSlice, "status.io") || strings.Contains(markerSlice, "statusio") {
			if sm := reStatusIOID.FindStringSubmatch(configSlice); len(sm) == 2 {
				statusCand = fmt.Sprintf("https://%s/1.0/status/%s", pageHost, sm[1])
			} else if sm := reStatusIOID.FindStringSubmatch(pageU.Path); len(sm) == 2 {
				statusCand = fmt.Sprintf("https://%s/1.0/status/%s", pageHost, sm[1])
			}
		} else if strings.Contains(markerSlice, "Powered by Cachet") || strings.Contains(markerSlice, "cachethq") {
			statusCand = fmt.Sprintf("https://%s/api/v1/components", pageHost)
		}
		if statusCand != "" {
			if target := validatePlatformCandidateURL("status-page-pack", statusCand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "status-page-pack", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	// changelog-roadmap-pack (Beamer empty .feature.mockup skeleton -> same-origin /loadMoreNews)
	if (strings.Contains(markerSlice, "feature mockup") || strings.Contains(markerSlice, "Powered by Beamer") || strings.Contains(markerSlice, "getbeamer.com")) &&
		!strings.Contains(lowPath, "/loadmorenews") &&
		!reBeamerIDAttr.MatchString(markerSlice) {
		if pm := reBeamerProductID.FindStringSubmatch(configSlice); len(pm) == 2 {
			lang := "EN"
			if lm := reBeamerLanguage.FindStringSubmatch(configSlice); len(lm) == 2 {
				lang = lm[1]
			}
			cand := fmt.Sprintf("https://%s/loadMoreNews?app_id=%s&language=%s&page=0", pageHost, url.QueryEscape(pm[1]), url.QueryEscape(lang))
			if target := validatePlatformCandidateURL("changelog-roadmap-pack", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "changelog-roadmap-pack", FetchURL: target, Accept: "text/html", Format: PlatformTwinBeamerPage}
			}
		}
	}

	// hubspot-cms (strictly same-origin HubDB table endpoint; never target api.hubapi.com)
	if (strings.Contains(markerSlice, `content="HubSpot"`) || strings.Contains(markerSlice, `content='HubSpot'`) || strings.Contains(markerSlice, "hsVars") || strings.Contains(markerSlice, "hs_cos_wrapper")) &&
		!reHubSpotZeroPageID.MatchString(configSlice) &&
		!strings.Contains(lowPath, "/hubdb/") {
		if hm := reHubSpotHubDBPath.FindStringSubmatch(configSlice); len(hm) == 2 {
			cand := fmt.Sprintf("https://%s%s", pageHost, hm[1])
			if target := validatePlatformCandidateURL("hubspot-cms", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "hubspot-cms", FetchURL: target, Accept: "application/json", Format: PlatformTwinSiteAPI}
			}
		}
	}

	return PlatformTwinCandidate{}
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
