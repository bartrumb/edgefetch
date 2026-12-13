package catalog

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ShopifyFeedFormatOptions configures FormatShopifyProductsFeedTwin.
type ShopifyFeedFormatOptions struct {
	TwinURL  string `json:"twinUrl,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// FormatShopifyProductsFeedTwin delegates `/products.json` and `/collections/<h>/products.json` formatting
// to the pure-data `shopify` dslV2 manifest.
func FormatShopifyProductsFeedTwin(rawBody, origURL string, opts ...ShopifyFeedFormatOptions) *TwinFormattedDoc {
	var fmtOpt ShopifyFeedFormatOptions
	if len(opts) > 0 {
		fmtOpt = opts[0]
	}
	var params map[string]string
	if cur := strings.TrimSpace(fmtOpt.Currency); cur != "" {
		params = map[string]string{"currency": cur}
	}
	return formatCommerceViaAdapterDSLV2FetchParams("shopify", rawBody, origURL, fmtOpt.TwinURL, params)
}

func shopifyCatalogFirstPage(cfg DeclarativeCatalogConfig, originURLStr, collection string) string {
	perPage := cfg.PerPage
	if perPage <= 0 {
		perPage = 250
	} else if perPage > 250 {
		perPage = 250
	}
	firstTpl := cfg.FirstPageTemplate
	if firstTpl == "" {
		firstTpl = fmt.Sprintf("{origin}/products.json?limit=%d&page=1", perPage)
	}
	colTpl := cfg.CollectionPageTemplate
	if colTpl == "" {
		colTpl = fmt.Sprintf("{origin}/collections/{collection}/products.json?limit=%d&page=1", perPage)
	}
	origin := cleanOriginString(originURLStr)
	col := strings.TrimSpace(collection)
	if col == "" {
		if u, err := url.Parse(originURLStr); err == nil {
			if m := reShopifyColPath.FindStringSubmatch(u.Path); len(m) == 2 {
				col = m[1]
			}
		}
	}
	if col != "" && reShopifyHandleSafe.MatchString(col) {
		out := strings.ReplaceAll(colTpl, "{origin}", origin)
		return strings.ReplaceAll(out, "{collection}", EncodeURIComponent(col))
	}
	return strings.ReplaceAll(firstTpl, "{origin}", origin)
}

func shopifyCatalogParsePage(cfg DeclarativeCatalogConfig, body, originStr, fields string) ([]CatalogRecord, bool, error) {
	parsed, ok := parseJSONObjectCommerce(body)
	if !ok {
		return nil, false, errors.New("non_json_or_invalid_shopify_catalog")
	}
	rawProducts, isArr := parsed["products"].([]any)
	if !isArr {
		return nil, false, errors.New("non_json_or_invalid_shopify_catalog")
	}
	maxImgs := clampProductBound(cfg.MaxImagesPerProduct, DefaultMaxImagesPerProduct)
	maxVars := clampProductBound(cfg.MaxVariantsPerProduct, DefaultMaxVariantsPerProduct)
	origin := cleanOriginString(originStr)
	records := make([]CatalogRecord, 0, len(rawProducts))
	for _, rpAny := range rawProducts {
		if rp, okM := rpAny.(map[string]any); okM {
			if norm := NormalizeShopifyProductRecord(rp, origin, &ShopifyNormalizeOptions{
				Fields:      fields,
				MaxImages:   maxImgs,
				MaxVariants: maxVars,
			}); norm != nil {
				records = append(records, *norm)
			}
		}
	}
	return records, len(rawProducts) == 0, nil
}

func shopifyCatalogNextPage(cfg DeclarativeCatalogConfig, prevURL, body string, pageIndex int) string {
	parsed, ok := parseJSONObjectCommerce(body)
	if !ok {
		return ""
	}
	prods, isArr := parsed["products"].([]any)
	if !isArr || len(prods) == 0 {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(prevURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	perPage := cfg.PerPage
	if perPage <= 0 || perPage > 250 {
		perPage = 250
	}
	q := u.Query()
	curPage := pageIndex + 1
	if curPage < 1 {
		curPage = 1
	}
	if pStr := q.Get("page"); pStr != "" {
		if p, errP := strconv.Atoi(pStr); errP == nil && p >= 1 {
			curPage = p
		} else {
			curPage = 1
		}
	}
	rq := setQueryParamPreservingOrder(u.RawQuery, "page", strconv.Itoa(curPage+1))
	if !q.Has("limit") {
		rq = setQueryParamPreservingOrder(rq, "limit", strconv.Itoa(perPage))
	}
	u.RawQuery = rq
	return u.String()
}
