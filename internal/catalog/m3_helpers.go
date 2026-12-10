package catalog

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var (
	reM3CurrencyCodeWord = newLazyRegexp(`(?i)\b(USD|EUR|GBP|CAD|AUD|CHF|JPY|CNY|SEK|NOK|DKK|PLN|NZD|INR)\b`)
)

func init() {
	extract.RegisterExternalHTMLModeLazy("squarespace_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractSquarespaceCommerceHTML(baseURL, rawHTML, "", extractorID))
	})
	extract.RegisterExternalHTMLModeLazy("bigcommerce_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractBigCommerceHTML(baseURL, rawHTML, "", extractorID))
	})
	extract.RegisterExternalHTMLModeLazy("sfcc_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractSFCCProductHTML(baseURL, rawHTML, "", extractorID))
	})
	extract.RegisterExternalHTMLModeLazy("shopware_magento_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractShopwareOrMagentoHTML(baseURL, rawHTML, "", extractorID))
	})
	extract.RegisterExternalHTMLModeLazy("vtex_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractWave2aCommerceHTML(baseURL, rawHTML, "", "vtex"))
	})
	extract.RegisterExternalHTMLModeLazy("sap_occ_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractWave2aCommerceHTML(baseURL, rawHTML, "", "sap-commerce-occ"))
	})
	extract.RegisterExternalHTMLModeLazy("oracle_commerce_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractWave2aCommerceHTML(baseURL, rawHTML, "", "oracle-commerce"))
	})
	extract.RegisterExternalHTMLModeLazy("hcl_wcs_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractWave2aCommerceHTML(baseURL, rawHTML, "", "hcl-websphere-commerce"))
	})
	extract.RegisterExternalHTMLModeLazy("lightspeed_ecom_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractWave2aCommerceHTML(baseURL, rawHTML, "", "lightspeed-ecom"))
	})
	extract.RegisterExternalHTMLModeLazy("smartetailing_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
		return postFetchResultToExtract(ExtractSmartEtailingHTML(baseURL, rawHTML, "", extractorID))
	})
	for _, w2bHTML := range []struct {
		mode string
		id   string
	}{
		{"ecwid_html", "ecwid"},
		{"big_cartel_html", "big-cartel"},
		{"wix_stores_html", "wix-stores"},
		{"square_online_html", "square-online"},
		{"spree_solidus_html", "spree-solidus"},
		{"medusa_html", "medusa"},
		{"saleor_html", "saleor"},
		{"prestashop_html", "prestashop"},
		{"legacy_cart_html", "legacy-cart"},
		{"headless_commerce_html", "headless-commerce"},
	} {
		pair := w2bHTML
		extract.RegisterExternalHTMLModeLazy(pair.mode, func(rawHTML, baseURL string, _ func() string, extractorID string) *extract.DeclarativePostFetchResult {
			return postFetchResultToExtract(ExtractWave2bCommerceHTML(baseURL, rawHTML, "", pair.id))
		})
	}

	// The Shopify / WooCommerce twins. These are the formatters production serves; the Go node, the self-hosted Go
	// hub and the Worker (WASM manifest_format_twin) all reach them through extract's commerce registry, so one URL
	// gives byte-identical Markdown, records and pagination everywhere (batch 14 parity fix).
	extract.RegisterExternalCommerceMode("shopify_product", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := EnrichShopifyProductFromJSON(ShopifyEnrichParams{RawJSON: string(rawBytes), ProductURL: origURL, IsAjaxJS: boolPtr(false)})
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("shopify_product_js", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := EnrichShopifyProductFromJSON(ShopifyEnrichParams{RawJSON: string(rawBytes), ProductURL: origURL, IsAjaxJS: boolPtr(true)})
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("shopify_catalog_page", func(rawBytes []byte, origURL, fetchURL string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatShopifyProductsFeedTwin(string(rawBytes), origURL, ShopifyFeedFormatOptions{TwinURL: fetchURL})
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("woocommerce_catalog_page", func(rawBytes []byte, origURL, fetchURL string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatWCStoreAPIListTwinWithOptions(string(rawBytes), origURL, wooListTwinURL(origURL, fetchURL))
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("woocommerce_product", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatWCStoreAPIProductTwin(string(rawBytes), origURL)
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("squarespace_json", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatSquarespaceCommerceJSON(string(rawBytes), origURL)
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("sfcc_variation", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatSFCCProductVariationJSON(string(rawBytes), origURL, "", "")
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("magento2_render_info", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatMagento2RenderInfoJSON(string(rawBytes), origURL, "")
		return twinDocToExtract(doc), doc != nil
	})
	extract.RegisterExternalCommerceMode("spree_solidus_json", func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
		doc := FormatWave2aCommerceMode("spree_solidus_json", string(rawBytes), origURL)
		return twinDocToExtract(doc), doc != nil
	})
	for _, migrated := range []struct {
		mode      string
		adapterID string
	}{
		{"bigcommerce_sitemap", "bigcommerce-store"},
		{"vtex_product", "vtex"},
		{"sap_occ_product", "sap-commerce-occ"},
		{"oracle_commerce_product", "oracle-commerce"},
		{"hcl_wcs_product", "hcl-websphere-commerce"},
		{"lightspeed_ecom_json", "lightspeed-ecom"},
		{"ecwid_v3_json", "ecwid"},
		{"big_cartel_json", "big-cartel"},
		{"medusa_product", "medusa"},
		{"saleor_graphql", "saleor"},
		{"prestashop_quickview", "prestashop"},
	} {
		pair := migrated
		extract.RegisterExternalCommerceMode(pair.mode, func(rawBytes []byte, origURL, _ string) (*extract.DeclarativeFormattedDoc, bool) {
			return extract.FormatAdapterDSLV2Twin(pair.adapterID, string(rawBytes), origURL)
		})
	}
}

func catalogRecordsToMaps(recs []CatalogRecord) []map[string]any {
	if len(recs) == 0 {
		return nil
	}
	b, err := json.Marshal(recs)
	if err != nil {
		return nil
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func postFetchResultToExtract(res *PostFetchSiteResult) *extract.DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	return &extract.DeclarativePostFetchResult{
		ExtractorID:   res.ExtractorID,
		Title:         res.Title,
		Description:   res.Description,
		Author:        res.Author,
		PublishedTime: res.PublishedTime,
		Markdown:      res.Markdown,
		Links:         res.Links,
		Records:       catalogRecordsToMaps(res.Records),
	}
}

func boolPtr(b bool) *bool { return &b }

// wooListTwinURL passes the twin fetch URL to the WooCommerce list formatter only when it differs from the page URL
// (a custom-domain /shop/ or /product-category/<slug>/ page upgraded to the Store API), which is what makes an
// empty list fail open to the page HTML.
func wooListTwinURL(origURL, fetchURL string) string {
	if fetchURL == "" || fetchURL == origURL {
		return ""
	}
	return fetchURL
}

// twinDocToExtract converts a catalog twin document into the declarative twin document every commerceMode route
// returns. It applies the metadata caps the commerce twin path has always applied on the Worker (title 400,
// description 600, author 240, published time 120 via SanitizePlainMetadataText) and keeps only safe public twin
// links; DeclarativeTwinMatch.Format then runs the shared declarative sanitizer over the result.
func twinDocToExtract(doc *TwinFormattedDoc) *extract.DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	out := &extract.DeclarativeFormattedDoc{
		Title:         extract.SanitizePlainMetadataText(doc.Title, 400),
		Description:   extract.SanitizePlainMetadataText(doc.Description, 600),
		Author:        extract.SanitizePlainMetadataText(doc.Author, 240),
		PublishedTime: extract.SanitizePlainMetadataText(doc.PublishedTime, 120),
		Markdown:      doc.Markdown,
		Records:       catalogRecordsToMaps(doc.Records),
		Total:         doc.Total,
		Returned:      doc.Returned,
		Truncated:     doc.Truncated,
		NextCursor:    doc.NextCursor,
	}
	if len(doc.Links) > 0 {
		links := make([]string, 0, len(doc.Links))
		for _, l := range doc.Links {
			if extract.IsSafeDeclarativeTwinURL(strings.TrimSpace(l)) {
				links = append(links, l)
			}
		}
		out.Links = links
	}
	if p := doc.Pagination; p != nil {
		out.Pagination = &extract.DeclarativePagination{
			Page:     p.Page,
			Returned: p.Returned,
			Limit:    p.Limit,
			HasMore:  p.HasMore,
			NextURL:  p.NextURL,
		}
	}
	return out
}

func formatCommerceViaAdapterDSLV2(adapterID, rawBody, origURL string) *TwinFormattedDoc {
	doc, ok := extract.FormatAdapterDSLV2Twin(adapterID, rawBody, origURL)
	if !ok || doc == nil {
		return nil
	}
	out := &TwinFormattedDoc{
		Title:         doc.Title,
		Description:   doc.Description,
		Author:        doc.Author,
		PublishedTime: doc.PublishedTime,
		Markdown:      doc.Markdown,
		Links:         doc.Links,
		Total:         doc.Total,
		Returned:      doc.Returned,
		Truncated:     doc.Truncated,
		NextCursor:    doc.NextCursor,
	}
	if len(doc.Records) > 0 {
		if b, err := json.Marshal(doc.Records); err == nil {
			var recs []CatalogRecord
			if json.Unmarshal(b, &recs) == nil {
				out.Records = recs
			}
		}
	}
	if p := doc.Pagination; p != nil {
		out.Pagination = &PaginationInfo{
			Page:     p.Page,
			Returned: p.Returned,
			Limit:    p.Limit,
			HasMore:  p.HasMore,
			NextURL:  p.NextURL,
		}
	}
	return out
}

func resolveSafeSameOriginOrPublicHTTPS(raw string, base *url.URL) string {
	tr := strings.TrimSpace(raw)
	if tr == "" || strings.IndexByte(tr, '\\') >= 0 {
		return ""
	}
	low := strings.ToLower(tr)
	if strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "data:") ||
		strings.HasPrefix(low, "vbscript:") || strings.HasPrefix(low, "mailto:") || strings.HasPrefix(low, "tel:") {
		return ""
	}
	if strings.HasPrefix(tr, "//") {
		if strings.HasPrefix(tr, "///") {
			return ""
		}
		return NormalizePublicCommerceImageURL(tr)
	}
	ref, err := url.Parse(tr)
	if err != nil {
		return ""
	}
	if ref.IsAbs() {
		return NormalizePublicCommerceImageURL(tr)
	}
	if base == nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if resolved == nil {
		return ""
	}
	return NormalizePublicCommerceImageURL(resolved.String())
}

func parseCommercePriceAndCurrency(raw string) (*float64, *string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var cur string
	if m := reM3CurrencyCodeWord.FindStringSubmatch(trimmed); len(m) >= 2 {
		cur = strings.ToUpper(m[1])
	} else {
		up := strings.ToUpper(trimmed)
		switch {
		case strings.Contains(up, "US$"):
			cur = "USD"
		case strings.Contains(up, "CA$"), strings.Contains(up, "C$"):
			cur = "CAD"
		case strings.Contains(up, "AU$"), strings.Contains(up, "A$"):
			cur = "AUD"
		case strings.Contains(trimmed, "£"):
			cur = "GBP"
		case strings.Contains(trimmed, "€"):
			cur = "EUR"
		case strings.Contains(trimmed, "$"):
			cur = "USD"
		}
	}

	var span strings.Builder
	started := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= '0' && c <= '9') || (started && (c == '.' || c == ',')) {
			span.WriteByte(c)
			started = true
		} else if started {
			break
		}
	}
	s := strings.TrimRight(span.String(), ".,")
	if s == "" {
		return nil, strPtrOrNil(cur)
	}
	lastComma := strings.LastIndexByte(s, ',')
	lastDot := strings.LastIndexByte(s, '.')
	normalized := s
	if lastComma > lastDot {
		afterComma := s[lastComma+1:]
		if len(afterComma) == 1 || len(afterComma) == 2 {
			normalized = strings.ReplaceAll(s[:lastComma], ".", "") + "." + afterComma
		} else {
			normalized = strings.ReplaceAll(s, ",", "")
		}
	} else {
		normalized = strings.ReplaceAll(s, ",", "")
	}
	f, err := strconv.ParseFloat(normalized, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil, strPtrOrNil(cur)
	}
	return &f, strPtrOrNil(cur)
}

func firstJSONLDProductCommerce(rawHTML string) map[string]any {
	objs := extract.ExtractJSONLDObjects(rawHTML, 100)
	for _, o := range objs {
		tStr := strings.ToLower(fmt.Sprint(o["@type"]))
		if strings.Contains(tStr, "product") {
			return o
		}
	}
	return nil
}

func extractJSONLDOffersList(prodLD map[string]any) []map[string]any {
	if prodLD == nil {
		return nil
	}
	rawOffers := prodLD["hasVariant"]
	if hvArr, ok := rawOffers.([]any); ok && len(hvArr) == 0 {
		rawOffers = nil
	}
	if rawOffers == nil {
		rawOffers = prodLD["offers"]
	}
	var out []map[string]any
	switch ov := rawOffers.(type) {
	case []any:
		for _, el := range ov {
			if m, ok := el.(map[string]any); ok {
				out = append(out, m)
			}
		}
	case map[string]any:
		if subArr, ok := ov["offers"].([]any); ok && len(subArr) > 0 {
			for _, el := range subArr {
				if m, okM := el.(map[string]any); okM {
					out = append(out, m)
				}
			}
		} else {
			out = append(out, ov)
		}
	}
	return out
}

func formatGenericMoneyDisplay(amount *float64, currency *string) string {
	if amount == nil || math.IsNaN(*amount) || math.IsInf(*amount, 0) {
		return "-"
	}
	if currency != nil && strings.TrimSpace(*currency) != "" {
		return fmt.Sprintf("%s %.2f", strings.TrimSpace(*currency), *amount)
	}
	return fmt.Sprintf("%.2f", *amount)
}

func parseJSONLDPriceOffer(off map[string]any) (price *float64, currency *string, avail *bool) {
	if off == nil {
		return nil, nil, nil
	}
	sub := off
	if arr, ok := off["offers"].([]any); ok && len(arr) > 0 {
		if m0, ok0 := arr[0].(map[string]any); ok0 {
			sub = m0
		}
	} else if m0, ok := off["offers"].(map[string]any); ok {
		sub = m0
	}
	rawP := sub["price"]
	if rawP == nil {
		rawP = sub["lowPrice"]
	}
	if f, ok := jsonNumberToFloatCommerce(rawP); ok && f >= 0 {
		price = &f
	} else if s, okS := rawP.(string); okS {
		p2, c2 := parseCommercePriceAndCurrency(s)
		price = p2
		currency = c2
	}
	if curRaw, ok := sub["priceCurrency"].(string); ok {
		cu := strings.ToUpper(strings.TrimSpace(curRaw))
		if reISOCurrency3.MatchString(cu) {
			currency = &cu
		}
	}
	avStr := strings.ToLower(jsonScalarToStringCommerce(sub["availability"]))
	if strings.Contains(avStr, "outofstock") || strings.Contains(avStr, "soldout") || strings.Contains(avStr, "discontinued") {
		f := false
		avail = &f
	} else if strings.Contains(avStr, "instock") || strings.Contains(avStr, "preorder") || strings.Contains(avStr, "backorder") || strings.Contains(avStr, "onlineonly") {
		t := true
		avail = &t
	}
	return price, currency, avail
}
