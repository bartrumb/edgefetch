package catalog

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var (
	reShopifyPoweredBy    = newLazyRegexp(`(?i)\bshopify\b`)
	reMyShopifyDomain     = newLazyRegexp(`(?i)[a-z0-9-]\.myshopify\.com\b`)
	reShopifyShopAssign   = newLazyRegexp(`Shopify\.shop\s*=`)
	reShopifyActiveCurr   = newLazyRegexp(`Shopify\.currency\s*=\s*\{[^}]{0,240}?"active"\s*:\s*"([A-Z]{3})"`)
	reShopifyJSONLDCurr   = newLazyRegexp(`(?i)"priceCurrency"\s*:\s*"([A-Z]{3})"`)
	reShopifyHandleSafe   = newLazyRegexp(`^[A-Za-z0-9_-]{1,160}$`)
	reShopifyDefaultTitle = newLazyRegexp(`(?i)^default(?:\s+title)?$`)
	reShopifyColPath      = newLazyRegexp(`(?i)^/collections/([A-Za-z0-9_-]+)`)
	reCatalogLocaleSeg    = newLazyRegexp(`(?i)^[a-z]{2}(?:-[a-z]{2})?$`)
)

// IsShopifyHTMLOrHeaders detects Shopify storefronts from HTTP response headers or HTML markers.
func IsShopifyHTMLOrHeaders(rawHTML string, headers map[string]string) bool {
	if len(headers) > 0 {
		if readHeaderCaseInsensitive(headers, "x-shopid") != "" ||
			readHeaderCaseInsensitive(headers, "x-shopify-stage") != "" ||
			readHeaderCaseInsensitive(headers, "x-sorting-hat-shopid") != "" {
			return true
		}
		powered := readHeaderCaseInsensitive(headers, "powered-by")
		if powered == "" {
			powered = readHeaderCaseInsensitive(headers, "x-powered-by")
		}
		if powered != "" && reShopifyPoweredBy.MatchString(powered) {
			return true
		}
	}
	if rawHTML == "" {
		return false
	}
	headSlice := rawHTML
	if len(headSlice) > 120_000 {
		headSlice = headSlice[:120_000]
	}
	return (containsFoldASCII(headSlice, ".myshopify.com") && reMyShopifyDomain.MatchString(headSlice)) ||
		strings.Contains(headSlice, "cdn.shopify.com") ||
		(strings.Contains(headSlice, "Shopify.shop") && reShopifyShopAssign.MatchString(headSlice)) ||
		strings.Contains(headSlice, "shopify-digital-wallet") ||
		strings.Contains(headSlice, "ShopifyAnalytics") ||
		strings.Contains(headSlice, "shopify-section")
}

// ExtractShopifyCurrencyFromHTML extracts a 3-letter ISO currency code from Shopify HTML globals, OpenGraph meta, or JSON-LD.
func ExtractShopifyCurrencyFromHTML(rawHTML string) string {
	if rawHTML == "" {
		return ""
	}
	slice := rawHTML
	if len(slice) > 120_000 {
		slice = slice[:120_000]
	}
	if m := reShopifyActiveCurr.FindStringSubmatch(slice); len(m) == 2 {
		return strings.ToUpper(m[1])
	}
	doc := extract.ParseHTMLDoc(slice, 80_000)
	for _, prop := range []string{"og:price:currency", "product:price:currency"} {
		if metaNode := doc.First(`meta[property="` + prop + `"]`); metaNode != nil {
			cand := strings.ToUpper(strings.TrimSpace(metaNode.AttrOrEmpty("content")))
			if reISOCurrency3.MatchString(cand) {
				return cand
			}
		}
		if metaNode := doc.First(`meta[name="` + prop + `"]`); metaNode != nil {
			cand := strings.ToUpper(strings.TrimSpace(metaNode.AttrOrEmpty("content")))
			if reISOCurrency3.MatchString(cand) {
				return cand
			}
		}
	}
	if m := reShopifyJSONLDCurr.FindStringSubmatch(slice); len(m) == 2 {
		return strings.ToUpper(m[1])
	}
	return ""
}

// ShopifyProductTwinURLs holds resolved `.json` and `.js` twin URLs for a custom-domain Shopify product page.
type ShopifyProductTwinURLs struct {
	JSONURL string `json:"jsonUrl"`
	JSURL   string `json:"jsUrl"`
	Handle  string `json:"handle"`
}

// ResolveCustomDomainShopifyProductTwinURL resolves `/products/<handle>` URLs to `.json` and `.js` twin endpoints.
func ResolveCustomDomainShopifyProductTwinURL(productURL string) *ShopifyProductTwinURLs {
	host, rawPath, ok := parseHTTPSHostAndRawPath(productURL)
	if !ok {
		return nil
	}
	var nonEmpty []string
	for _, seg := range strings.Split(rawPath, "/") {
		if seg != "" {
			nonEmpty = append(nonEmpty, seg)
		}
	}
	prodIdx := -1
	for i, seg := range nonEmpty {
		if seg == "products" {
			prodIdx = i
			break
		}
		// A scheme segment (`https:`) means the path embeds another site's absolute URL (archive or mirror replay,
		// e.g. `/<ts>/https://<store>/products/<h>`): the twin would land on this host with that prefix dropped.
		if strings.HasSuffix(seg, ":") {
			return nil
		}
	}
	if prodIdx < 0 || prodIdx+1 >= len(nonEmpty) {
		return nil
	}
	rawSeg, ok := SafeDecodeURIComponent(nonEmpty[prodIdx+1])
	if !ok || rawSeg == "" {
		return nil
	}
	handle := rawSeg
	lowH := strings.ToLower(handle)
	if strings.HasSuffix(lowH, ".json") {
		handle = handle[:len(handle)-5]
	} else if strings.HasSuffix(lowH, ".js") {
		handle = handle[:len(handle)-3]
	}
	if !reShopifyHandleSafe.MatchString(handle) {
		return nil
	}
	origin := "https://" + host
	enc := EncodeURIComponent(handle)
	country := shopifyCountryFromURL(productURL)
	return &ShopifyProductTwinURLs{
		JSONURL: withOptionalShopifyCountry(origin+"/products/"+enc+".json", country),
		JSURL:   withOptionalShopifyCountry(origin+"/products/"+enc+".js", country),
		Handle:  handle,
	}
}

// shopifyCountryFromURL returns the Shopify market a page URL pins with exactly one valid `country=XX`, or "".
func shopifyCountryFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery == "" {
		return ""
	}
	var vals []string
	for k, vs := range u.Query() {
		if strings.EqualFold(k, "country") {
			vals = append(vals, vs...)
		}
	}
	if len(vals) != 1 {
		return ""
	}
	if cc := strings.ToUpper(strings.TrimSpace(vals[0])); isCountryCode(cc) {
		return cc
	}
	return ""
}

func withOptionalShopifyCountry(twinURL, country string) string {
	if country == "" {
		return twinURL
	}
	return WithShopifyCountry(twinURL, country)
}

// ShopifyCollectionTwinURL holds the resolved `/collections/<handle>/products.json?limit=50` twin URL.
type ShopifyCollectionTwinURL struct {
	JSONURL string `json:"jsonUrl"`
	Handle  string `json:"handle"`
}

// ResolveCustomDomainShopifyCollectionTwinURL resolves `/collections/<handle>` URLs (with optional leading locale)
// to `/collections/<handle>/products.json?limit=50`, rejecting product sub-routes (`/collections/<col>/products/<prod>`).
func ResolveCustomDomainShopifyCollectionTwinURL(pageURL string) *ShopifyCollectionTwinURL {
	host, rawPath, ok := parseHTTPSHostAndRawPath(pageURL)
	if !ok {
		return nil
	}
	var nonEmpty []string
	for _, seg := range strings.Split(rawPath, "/") {
		if seg != "" {
			nonEmpty = append(nonEmpty, seg)
		}
	}
	if len(nonEmpty) > 0 && reCatalogLocaleSeg.MatchString(nonEmpty[0]) {
		nonEmpty = nonEmpty[1:]
	}
	// Match /collections/<handle> or /collections/<handle>/products (without product handle).
	if len(nonEmpty) < 2 || len(nonEmpty) > 3 || !strings.EqualFold(nonEmpty[0], "collections") {
		return nil
	}
	if len(nonEmpty) == 3 && !strings.EqualFold(nonEmpty[2], "products") {
		return nil
	}
	rawSeg, okDec := SafeDecodeURIComponent(nonEmpty[1])
	if !okDec || rawSeg == "" {
		return nil
	}
	if strings.HasSuffix(strings.ToLower(rawSeg), ".json") || strings.HasSuffix(strings.ToLower(rawSeg), ".js") {
		return nil
	}
	if !reShopifyHandleSafe.MatchString(rawSeg) {
		return nil
	}
	origin := "https://" + host
	enc := EncodeURIComponent(rawSeg)
	return &ShopifyCollectionTwinURL{
		JSONURL: withOptionalShopifyCountry(origin+"/collections/"+enc+"/products.json?limit=50", shopifyCountryFromURL(pageURL)),
		Handle:  rawSeg,
	}
}

func parseShopifyMoney(raw any, isAjaxJS bool) (*float64, bool) {
	if raw == nil || raw == "" {
		return nil, false
	}
	if isRawJSONNumberCommerce(raw) {
		f, ok := jsonNumberToFloatCommerce(raw)
		if !ok || f < 0 {
			return nil, false
		}
		val := f
		if isAjaxJS {
			val = math.Round(f) / 100.0
		}
		return &val, true
	}
	if s, isStr := raw.(string); isStr {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return nil, false
		}
		if isAjaxJS {
			allDigits := true
			for i := 0; i < len(trimmed); i++ {
				if trimmed[i] < '0' || trimmed[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				cents, err := strconv.ParseFloat(trimmed, 64)
				if err == nil && !math.IsNaN(cents) && !math.IsInf(cents, 0) {
					v := math.Round(cents) / 100.0
					return &v, true
				}
				return nil, false
			}
		}
		f, err := strconv.ParseFloat(strings.ReplaceAll(trimmed, ",", ""), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return nil, false
		}
		return &f, true
	}
	return nil, false
}

func cleanVariantTitle(rawTitle any) *string {
	cleaned := SanitizeCommerceField(rawTitle, 240)
	if cleaned == "" || reShopifyDefaultTitle.MatchString(cleaned) {
		return nil
	}
	return &cleaned
}

// ShopifyNormalizeOptions configures NormalizeShopifyProductRecord.
type ShopifyNormalizeOptions struct {
	Currency         string                    `json:"currency,omitempty"`
	Fields           string                    `json:"fields,omitempty"`
	IsAjaxJS         *bool                     `json:"isAjaxJs,omitempty"`
	AjaxVariantsByID map[string]map[string]any `json:"ajaxVariantsById,omitempty"`
	MaxImages        int                       `json:"maxImages,omitempty"`
	MaxVariants      int                       `json:"maxVariants,omitempty"`
}

func clampProductBound(v, def int) int {
	if v <= 0 {
		v = def
	}
	if v < 1 {
		return 1
	}
	if v > 250 {
		return 250
	}
	return v
}

func formatMoneyDisplay(amount *float64, currency *string) string {
	if amount == nil || math.IsNaN(*amount) || math.IsInf(*amount, 0) {
		return "-"
	}
	fixed := fmt.Sprintf("%.2f", *amount)
	cur := ""
	if currency != nil {
		cur = *currency
	}
	if cur == "" || cur == "USD" {
		return "$" + fixed
	}
	return cur + " " + fixed
}

func formatVariantAvailability(v CatalogVariantRecord) string {
	if v.Available == nil {
		return "-"
	}
	if !*v.Available {
		return "Out of Stock"
	}
	if v.InventoryPolicy != nil && *v.InventoryPolicy == "continue" && v.InventoryQuantity != nil && *v.InventoryQuantity <= 0 {
		return "Backorder / Preorder"
	}
	return "Available"
}

// ShopifyEnrichParams configures EnrichShopifyProductFromJSON.
type ShopifyEnrichParams struct {
	RawJSON    string `json:"rawJson"`
	ProductURL string `json:"productUrl"`
	Currency   string `json:"currency,omitempty"`
	IsAjaxJS   *bool  `json:"isAjaxJs,omitempty"`
	AjaxJSBody string `json:"ajaxJsBody,omitempty"`
}

// EnrichShopifyProductFromJSON formats a single-product Shopify `.json` or `.js` payload into a TwinFormattedDoc.
func EnrichShopifyProductFromJSON(params ShopifyEnrichParams) *TwinFormattedDoc {
	data, ok := parseJSONObjectCommerce(params.RawJSON)
	if !ok {
		return nil
	}
	prod := data
	if sub, okSub := data["product"].(map[string]any); okSub {
		prod = sub
	}
	rawTitle, isStr := prod["title"].(string)
	if !isStr || strings.TrimSpace(rawTitle) == "" {
		return nil
	}
	if _, hasProductsArr := data["products"].([]any); !hasProductsArr && params.AjaxJSBody == "" && strings.TrimSpace(params.Currency) == "" {
		fetchHint := ""
		if params.IsAjaxJS != nil {
			if *params.IsAjaxJS {
				fetchHint = "https://shopify.invalid/products/x.js"
			} else {
				fetchHint = "https://shopify.invalid/products/x.json"
			}
		}
		return formatStoreTwinWithParams("shopify", params.RawJSON, params.ProductURL, fetchHint, nil)
	}

	var ajaxVariantsByID map[string]map[string]any
	if params.AjaxJSBody != "" {
		if ajaxObj, okA := parseJSONObjectCommerce(params.AjaxJSBody); okA {
			if arr, okV := ajaxObj["variants"].([]any); okV {
				ajaxVariantsByID = make(map[string]map[string]any, len(arr))
				for _, avAny := range arr {
					if av, okM := avAny.(map[string]any); okM && av["id"] != nil {
						ajaxVariantsByID[jsonScalarToStringCommerce(av["id"])] = av
					}
				}
			}
		}
	}

	record := NormalizeShopifyProductRecord(prod, params.ProductURL, &ShopifyNormalizeOptions{
		Currency:         params.Currency,
		IsAjaxJS:         params.IsAjaxJS,
		AjaxVariantsByID: ajaxVariantsByID,
	})
	if record == nil {
		return nil
	}

	bodyHTML, _ := prod["body_html"].(string)
	if bodyHTML == "" {
		bodyHTML, _ = prod["description"].(string)
	}
	rawBodyMD := ConvertCommerceHTMLFragmentToMD(bodyHTML, params.ProductURL)
	bodyMD := strings.TrimSpace(stripNonPublicMarkdownImages(rawBodyMD))

	rowCap := len(record.Variants)
	if rowCap > 60 {
		rowCap = 60
	}
	rows := make([][]string, 0, rowCap)
	for i := 0; i < rowCap; i++ {
		v := record.Variants[i]
		vt := record.Title
		if v.Title != nil && *v.Title != "" {
			vt = *v.Title
		}
		compCell := "-"
		if v.CompareAt != nil {
			compCell = formatMoneyDisplay(v.CompareAt, v.Currency)
		}
		rows = append(rows, []string{
			vt,
			formatCommerceSKUDisplay(v.SKU, false),
			formatMoneyDisplay(v.Price, v.Currency),
			compCell,
			formatVariantAvailability(v),
		})
	}

	activeCur := ""
	if len(record.Variants) > 0 && record.Variants[0].Currency != nil {
		activeCur = *record.Variants[0].Currency
	} else if params.Currency != "" {
		activeCur = params.Currency
	}
	var bullets []string
	if record.Vendor != nil && *record.Vendor != "" {
		bullets = append(bullets, "- **Brand / Vendor**: "+*record.Vendor)
	}
	if record.ProductType != nil && *record.ProductType != "" {
		bullets = append(bullets, "- **Product Type**: "+*record.ProductType)
	}
	if len(record.Tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+strings.Join(record.Tags, ", "))
	}
	if activeCur != "" {
		bullets = append(bullets, "- **Currency**: "+activeCur)
	}

	sections := []string{"# " + record.Title}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		sections = append(sections, "## Variants & Pricing\n\n"+FormatGFMTable([]string{"Variant", "SKU", "Price", "Compare At", "Availability"}, rows))
	}
	if bodyMD != "" {
		sections = append(sections, "## Product Details\n\n"+bodyMD)
	}

	doc := &TwinFormattedDoc{
		Title:    record.Title,
		Markdown: strings.Join(sections, "\n\n"),
		Links:    []string{record.URL},
		Records:  []CatalogRecord{*record},
	}
	if record.DescriptionText != nil && *record.DescriptionText != "" {
		doc.Description = sliceUTF16Safe(*record.DescriptionText, 260)
	}
	if record.Vendor != nil && *record.Vendor != "" {
		doc.Author = *record.Vendor
	}
	if record.PublishedAt != nil && *record.PublishedAt != "" {
		doc.PublishedTime = *record.PublishedAt
	}
	return doc
}
