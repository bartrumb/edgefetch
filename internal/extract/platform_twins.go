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
	reVTEXProdID       = newLazyRegexp(`(?i)"productId"\s*:\s*"?([0-9A-Za-z_-]{1,64})"?`)
	reSAPSiteOccBase   = newLazyRegexp(`(?i)(?:occ/v2/|baseSite["']?\s*[:=]\s*["'])([a-z0-9_-]{2,40})`)
	reSAPPathCode      = newLazyRegexp(`(?i)/p/([A-Za-z0-9_.-]{2,80})(?:[/?#]|$)`)
	reOracleProdPath   = newLazyRegexp(`(?i)/product/([A-Za-z0-9_.-]{2,80})(?:[/?#]|$)`)
	reOracleRepoID     = newLazyRegexp(`(?i)"repositoryId"\s*:\s*"([A-Za-z0-9_.-]{2,80})"`)
	reHCLWCSStoreID    = newLazyRegexp(`(?i)(?:/wcs/resources/store/|storeId["']?\s*[:=]\s*["']?)(\d{2,12})`)
	reHCLWCSPartNum    = newLazyRegexp(`(?i)(?:partNumber["']?\s*[:=]\s*["']|/p/)([A-Za-z0-9_.-]{2,80})`)
	reSearchspringSite = newLazyRegexp(`(?i)(?:siteId["']?\s*[:=]\s*["']?|data-searchspring-site=["']|searchspring\.net/sites/|searchspring\.net/search/v\d+/js/searchspring\.catalog\.js\?)([a-z0-9_-]{3,32})`)
	reYotpoScript      = newLazyRegexp(`(?i)(?:staticw2\.yotpo\.com/([A-Za-z0-9]{12,64})/widget\.js|yotpo\.com/v1/loader/([A-Za-z0-9]{12,64}))`)
	reYotpoAppKey      = newLazyRegexp(`(?i)data-appkey=["']([A-Za-z0-9]{12,64})["']`)
	reYotpoProductID   = newLazyRegexp(`(?i)data-(?:yotpo-)?product-id=["']([A-Za-z0-9_.-]{1,80})["']`)
	reStockistTag      = newLazyRegexp(`(?i)(?:stockist\.co/api/v1/|data-stockist-widget-tag=["'])([a-z0-9_-]{2,40})`)
	reStoremapperID    = newLazyRegexp(`(?i)(?:storemapper\.co/api/users/|data-storemapper-id=["']|storemapper_user_id\s*[:=]\s*["']?)([A-Za-z0-9_-]{2,40})`)
	reStoreRocketID    = newLazyRegexp(`(?i)(?:storerocket\.io/api/user/|data-storerocket-id=["'])([A-Za-z0-9_-]{2,40})`)
	reAlgoliaSearch    = newLazyRegexp(`algoliasearch\(\s*["']([A-Za-z0-9]{6,20})["']\s*,\s*["']([a-zA-Z0-9]{16,64})["']`)
	reAlgoliaIndex     = newLazyRegexp(`(?i)(?:indexName|data-algolia-index)\s*[:=]\s*["']([A-Za-z0-9_.-]{1,80})["']`)
	reBVPasskey        = newLazyRegexp(`(?i)passkey["']?\s*[:=]\s*["']([A-Za-z0-9_-]{8,80})["']`)
	reBVProductID      = newLazyRegexp(`(?i)(?:data-bv-product-id=|productId["']?\s*[:=]\s*["'])([A-Za-z0-9_.-]{1,80})`)
	rePRApiKey         = newLazyRegexp(`(?i)(?:pr_api_key|api_key|apikey)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{8,80})["']`)
	rePRMerchantID     = newLazyRegexp(`(?i)(?:pr_merchant_id|merchant_id|merchantId)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{2,40})["']`)
	rePRPageID         = newLazyRegexp(`(?i)(?:pr_page_id|page_id|pageId)["']?\s*[:=]\s*["']([A-Za-z0-9_.-]{1,80})["']`)
	reYextApiKey       = newLazyRegexp(`(?i)(?:api_key|apiKey)["']?\s*[:=]\s*["']([A-Za-z0-9_-]{8,80})["']`)
	reKhorosMsgID      = newLazyRegexp(`(?i)/(?:td-p|m-p|ba-p|ta-p)/(\d{1,16})(?:[/?#]|$)`)
)

// PlatformTwinDiscoveryInput configures post-HTML companion twin discovery.
type PlatformTwinDiscoveryInput struct {
	PageURL             string            `json:"pageUrl"`
	AllowPageKeyTwins   bool              `json:"allowPageKeyTwins"`
	Headers             map[string]string `json:"headers,omitempty"`
	SelfHost            string            `json:"selfHost,omitempty"`
	ExistingExtractorID string            `json:"existingExtractorId,omitempty"`
}

// PlatformTwinCandidate describes a discovered bounded companion twin endpoint.
type PlatformTwinCandidate struct {
	Matched              bool   `json:"matched"`
	AdapterID            string `json:"adapterId,omitempty"`
	FetchURL             string `json:"fetchUrl,omitempty"`
	FallbackFetchURL     string `json:"fallbackFetchUrl,omitempty"`
	Method               string `json:"method,omitempty"`
	RequestBody          string `json:"requestBody,omitempty"`
	ContentType          string `json:"contentType,omitempty"`
	Accept               string `json:"accept,omitempty"`
	RequiresPageKeyOptIn bool   `json:"requiresPageKeyOptIn,omitempty"`
	FormatMode           string `json:"formatMode,omitempty"`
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

// Rule 7: Strictly enforce same-origin (`ch == ph`) for ALL platform companion twins so scraping a
// third-party site never initiates unreviewed cross-domain egress. Cross-domain widget API hosts
// (`algolia`, `searchspring`, `bazaarvoice`, `powerreviews`, `yotpo`, `stockist`, `storemapper`,
// `storerocket`, `yext-locator`) only operate via same-origin direct manifest routes unless separately
// security-reviewed.
func isAllowedPlatformTwinHost(adapterID, candHost, pageHost string) bool {
	ch := strings.TrimSuffix(strings.ToLower(candHost), ".")
	ph := strings.TrimSuffix(strings.ToLower(pageHost), ".")
	if ch == "" || ph == "" {
		return false
	}
	switch adapterID {
	case "vtex", "sap-commerce-occ", "oracle-commerce", "hcl-websphere-commerce", "lightspeed-ecom",
		"khoros-lithium", "atlassian-statuspage", "aem", "arc-xp", "townnews-blox",
		"algolia", "searchspring", "bazaarvoice", "powerreviews", "yotpo",
		"stockist", "storemapper", "storerocket", "yext-locator":
		return ch == ph
	default:
		return false
	}
}

var twinSecretQueryParams = map[string]bool{
	"api_key":                  true,
	"apikey":                   true,
	"api-key":                  true,
	"passkey":                  true,
	"x-algolia-api-key":        true,
	"x-algolia-application-id": true,
	"token":                    true,
	"auth_key":                 true,
	"access_token":             true,
	"key":                      true,
}

// ScrubTwinURLSecrets strips credential/key query parameters (`api_key`, `apikey`, `passkey`,
// `x-algolia-api-key`, `token`, `auth_key`, `access_token`, `key`) from twin URLs before returning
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

// DiscoverPlatformCompanionTwin inspects bounded HTML and headers to discover a safe companion twin endpoint.
// When `in.AllowPageKeyTwins` is false (default), `page-key` adapters (`algolia`, `bazaarvoice`, `powerreviews`,
// `yext-locator`) are NEVER scanned or returned.
func DiscoverPlatformCompanionTwin(rawHTML string, in PlatformTwinDiscoveryInput) PlatformTwinCandidate {
	switch strings.ToLower(strings.TrimSpace(in.ExistingExtractorID)) {
	case "arc-xp", "smartetailing":
		return PlatformTwinCandidate{}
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

	// --- Gate 1: page-key adapters (ONLY when AllowPageKeyTwins is true) ---
	if in.AllowPageKeyTwins {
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
					idxName := firstNonEmptyWave2a(cfg.Index, "products")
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
						FormatMode:           "json:algolia_search",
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
						FormatMode:           "json:bazaarvoice_reviews",
					}
				}
			case "powerreviews":
				var target string
				if strings.TrimSpace(cfg.Endpoint) != "" {
					target = validatePlatformCandidateURL("powerreviews", cfg.Endpoint, pageHost, in.SelfHost)
				} else if cfg.APIKey != "" && cfg.AppID != "" && cfg.PageID != "" {
					loc := firstNonEmptyWave2a(cfg.Locale, "en_US")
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
						FormatMode:           "json:powerreviews_reviews",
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
						FormatMode:           "json:yext_locator",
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
						RequiresPageKeyOptIn: true, FormatMode: "json:algolia_search",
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
						RequiresPageKeyOptIn: true, FormatMode: "json:bazaarvoice_reviews",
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
						RequiresPageKeyOptIn: true, FormatMode: "json:powerreviews_reviews",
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
						RequiresPageKeyOptIn: true, FormatMode: "json:yext_locator",
					}
				}
			}
		}
	}

	// --- Gate 2: Keyless (`pub`) platform multipliers ---

	// #1 vtex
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
				return PlatformTwinCandidate{Matched: true, AdapterID: "vtex", FetchURL: target, Accept: "application/json", FormatMode: "commerce:vtex_product"}
			}
		}
		if strings.HasSuffix(strings.ToLower(pageU.Path), "/p") && len(pageU.Path) > 3 {
			cand := fmt.Sprintf("https://%s/api/catalog_system/pub/products/search%s", pageHost, pageU.EscapedPath())
			if target := validatePlatformCandidateURL("vtex", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "vtex", FetchURL: target, Accept: "application/json", FormatMode: "commerce:vtex_product"}
			}
		}
	}

	// #2 sap-commerce-occ
	if strings.Contains(markerSlice, "<cx-storefront") ||
		strings.Contains(markerSlice, "occ-backend-base-url") ||
		strings.Contains(markerSlice, "spartacus-") ||
		strings.Contains(markerSlice, "cx-page-layout") ||
		strings.Contains(markerSlice, "/occ/v2/") {
		if cm := reSAPPathCode.FindStringSubmatch(pageU.Path); len(cm) == 2 {
			site := "electronics"
			if sm := reSAPSiteOccBase.FindStringSubmatch(configSlice); len(sm) == 2 {
				site = sm[1]
			}
			cand := fmt.Sprintf("https://%s/occ/v2/%s/products/%s?fields=FULL", pageHost, url.PathEscape(site), url.PathEscape(cm[1]))
			if target := validatePlatformCandidateURL("sap-commerce-occ", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "sap-commerce-occ", FetchURL: target, Accept: "application/json", FormatMode: "commerce:sap_occ_product"}
			}
		}
	}

	// #3 oracle-commerce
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
				return PlatformTwinCandidate{Matched: true, AdapterID: "oracle-commerce", FetchURL: target, Accept: "application/json", FormatMode: "commerce:oracle_commerce_product"}
			}
		}
	}

	// #4 hcl-websphere-commerce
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
				return PlatformTwinCandidate{Matched: true, AdapterID: "hcl-websphere-commerce", FetchURL: target, Accept: "application/json", FormatMode: "commerce:hcl_wcs_product"}
			}
		}
	}

	// #5 lightspeed-ecom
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
			return PlatformTwinCandidate{Matched: true, AdapterID: "lightspeed-ecom", FetchURL: target, Accept: "application/json", FormatMode: "commerce:lightspeed_ecom_json"}
		}
	}

	// #17 searchspring
	if strings.Contains(markerSlice, "searchspring.net/") || strings.Contains(markerSlice, "searchspring.io/") || strings.Contains(markerSlice, "data-searchspring-site") {
		if sm := reSearchspringSite.FindStringSubmatch(configSlice); len(sm) == 2 {
			qText := firstNonEmptyWave2a(pageU.Query().Get("q"), pageU.Query().Get("query"))
			cand := fmt.Sprintf("https://api.searchspring.net/api/search/search.json?siteId=%s&q=%s&resultsFormat=native", url.QueryEscape(sm[1]), url.QueryEscape(qText))
			if target := validatePlatformCandidateURL("searchspring", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "searchspring", FetchURL: target, Accept: "application/json", FormatMode: "json:searchspring_search"}
			}
		}
	}

	// #25 yotpo
	if strings.Contains(markerSlice, "staticw2.yotpo.com/") || strings.Contains(markerSlice, "yotpo.com/v1/loader/") || strings.Contains(markerSlice, "yotpo-main-widget") {
		var appKey string
		if sm := reYotpoScript.FindStringSubmatch(configSlice); len(sm) >= 3 {
			appKey = firstNonEmptyWave2a(sm[1], sm[2])
		} else if am := reYotpoAppKey.FindStringSubmatch(configSlice); len(am) == 2 {
			appKey = am[1]
		}
		pm := reYotpoProductID.FindStringSubmatch(configSlice)
		if appKey != "" && len(pm) == 2 {
			cand := fmt.Sprintf("https://api-cdn.yotpo.com/v1/widget/%s/products/%s/reviews.json", url.PathEscape(appKey), url.PathEscape(pm[1]))
			if target := validatePlatformCandidateURL("yotpo", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "yotpo", FetchURL: target, Accept: "application/json", FormatMode: "json:yotpo_reviews"}
			}
		}
	}

	// #30 stockist
	if strings.Contains(markerSlice, "stockist.co/api/") || strings.Contains(markerSlice, "stockist.co/embed/") || strings.Contains(markerSlice, "data-stockist-widget-tag") {
		if tm := reStockistTag.FindStringSubmatch(configSlice); len(tm) == 2 {
			cand := fmt.Sprintf("https://stockist.co/api/v1/%s/locations/all", url.PathEscape(tm[1]))
			if target := validatePlatformCandidateURL("stockist", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "stockist", FetchURL: target, Accept: "application/json", FormatMode: "json:stockist_locations"}
			}
		}
	}

	// #31 storemapper
	if strings.Contains(markerSlice, "storemapper.co/api/") || strings.Contains(markerSlice, "storemapper.co/js/") || strings.Contains(markerSlice, "data-storemapper") {
		if sm := reStoremapperID.FindStringSubmatch(configSlice); len(sm) == 2 {
			cand := fmt.Sprintf("https://www.storemapper.co/api/users/%s/stores.json", url.PathEscape(sm[1]))
			if target := validatePlatformCandidateURL("storemapper", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "storemapper", FetchURL: target, Accept: "application/json", FormatMode: "json:storemapper_locations"}
			}
		}
	}

	// #32 storerocket
	if strings.Contains(markerSlice, "storerocket.io/api/") || strings.Contains(markerSlice, "cdn.storerocket.io/") || strings.Contains(markerSlice, "data-storerocket-id") {
		if sm := reStoreRocketID.FindStringSubmatch(configSlice); len(sm) == 2 {
			cand := fmt.Sprintf("https://storerocket.io/api/user/%s/locations", url.PathEscape(sm[1]))
			if target := validatePlatformCandidateURL("storerocket", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "storerocket", FetchURL: target, Accept: "application/json", FormatMode: "json:storerocket_locations"}
			}
		}
	}

	// #51 khoros-lithium
	if strings.Contains(markerSlice, "lia-message") || strings.Contains(markerSlice, "LITHIUM.") {
		if km := reKhorosMsgID.FindStringSubmatch(pageU.Path); len(km) == 2 {
			cand := fmt.Sprintf("https://%s/api/2.0/messages/%s", pageHost, km[1])
			if target := validatePlatformCandidateURL("khoros-lithium", cand, pageHost, in.SelfHost); target != "" {
				return PlatformTwinCandidate{Matched: true, AdapterID: "khoros-lithium", FetchURL: target, Accept: "application/json", FormatMode: "json:khoros_message"}
			}
		}
	}

	// #58 aem (excluding govinfo.gov and /content/pkg/)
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
					Accept: "application/json", FormatMode: "json:aem_model",
				}
			}
		}
	}

	// #145 arc-xp (only if Fusion.globalContent was not already present inline)
	if !strings.Contains(configSlice, "Fusion.globalContent") &&
		(strings.Contains(markerSlice, "Fusion.contextPath") ||
			strings.Contains(markerSlice, "/pf/resources/") ||
			strings.Contains(markerSlice, "arcpublishing.com/pf/") ||
			strings.Contains(markerSlice, "arcpublishing.com/resizer/")) {
		qPayload, _ := json.Marshal(map[string]string{"website_url": pageU.Path})
		cand := fmt.Sprintf("https://%s/pf/api/v3/content/fetch/story-by-url?query=%s", pageHost, url.QueryEscape(string(qPayload)))
		if target := validatePlatformCandidateURL("arc-xp", cand, pageHost, in.SelfHost); target != "" {
			return PlatformTwinCandidate{Matched: true, AdapterID: "arc-xp", FetchURL: target, Accept: "application/json", FormatMode: "json:arc_xp_ans"}
		}
	}

	// #146 townnews-blox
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
			return PlatformTwinCandidate{Matched: true, AdapterID: "townnews-blox", FetchURL: target, Accept: "application/json", FormatMode: "json:townnews_blox_json"}
		}
	}

	return PlatformTwinCandidate{}
}
