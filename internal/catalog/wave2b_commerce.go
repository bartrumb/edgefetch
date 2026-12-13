package catalog

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var (
	reWave2bShift4ShopProduct = newLazyRegexp(`(?i)_p_\d+\.html(?:[?#]|$)`)
	reWave2bInitialStateStart = newLazyRegexp(`(?:window\.)?__INITIAL_STATE__\s*=`)
	reWave2bErrorPathHint     = newLazyRegexp(`(?i)/(?:error|404|not-found|maintenance)(?:[/?#.]|$)`)
)

// IsTemplateNoiseGo rejects raw client-side template expressions (Kendo `# var ... #`, `#=`, Mustache `{{...}}`, `${...}`, `<%...%>`).
func IsTemplateNoiseGo(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "# var ") ||
		strings.Contains(trimmed, "#=") ||
		strings.Contains(trimmed, "{{") ||
		strings.Contains(trimmed, "}}") ||
		strings.Contains(trimmed, "${") ||
		strings.Contains(trimmed, "<%") ||
		strings.Contains(trimmed, "%>") {
		return true
	}
	if strings.HasPrefix(trimmed, "#") && strings.HasSuffix(trimmed, "#") && len(trimmed) > 4 {
		return true
	}
	return false
}

func containsFoldASCII(haystack, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	firstLo := needle[0]
	if firstLo >= 'A' && firstLo <= 'Z' {
		firstLo += 'a' - 'A'
	}
	firstHi := firstLo - ('a' - 'A')
	isLetter := firstLo >= 'a' && firstLo <= 'z'
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		b := haystack[i]
		if b != firstLo && (!isLetter || b != firstHi) {
			continue
		}
		if strings.EqualFold(haystack[i:i+n], needle) {
			return true
		}
	}
	return false
}

func extractScriptElementTextByIDWave2b(rawHTML, id string) string {
	if rawHTML == "" || id == "" {
		return ""
	}
	for _, pat := range []string{`id="` + id + `"`, `id='` + id + `'`} {
		start := 0
		for start < len(rawHTML) {
			idx := strings.Index(rawHTML[start:], pat)
			if idx < 0 {
				break
			}
			pos := start + idx
			openStart := strings.LastIndexByte(rawHTML[:pos], '<')
			if openStart >= 0 && pos-openStart <= 512 && containsFoldASCII(rawHTML[openStart:pos], "<script") {
				tagEnd := strings.IndexByte(rawHTML[pos:], '>')
				if tagEnd >= 0 {
					bodyStart := pos + tagEnd + 1
					endSearch := len(rawHTML)
					if endSearch-bodyStart > maxWave2aCommerceJSONBytes+4096 {
						endSearch = bodyStart + maxWave2aCommerceJSONBytes + 4096
					}
					closeRel := strings.Index(strings.ToLower(rawHTML[bodyStart:endSearch]), "</script")
					if closeRel >= 0 {
						return rawHTML[bodyStart : bodyStart+closeRel]
					}
				}
			}
			start = pos + len(pat)
		}
	}
	return ""
}

func isSoftErrorOrBlockedHTMLWave2b(rawURL, rawHTML, title, markdown string) bool {
	if reWave2bErrorPathHint.MatchString(rawURL) {
		return true
	}
	probeHTML := rawHTML
	if len(probeHTML) > 65_536 {
		probeHTML = probeHTML[:65_536]
	}
	cs := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status:   200,
		URL:      rawURL,
		Title:    title,
		Markdown: markdown,
		RawHTML:  probeHTML,
	})
	switch cs.State {
	case "soft_404", "temporarily_unavailable", "login_wall", "waf_challenge", "closed_posting", "blocked":
		return true
	}
	return false
}

func hasPrimaryShopifyOrWooMarkersWave2b(slice string) bool {
	if strings.Contains(slice, "window.Shopify") ||
		strings.Contains(slice, "Shopify.shop") ||
		strings.Contains(slice, "cdn.shopify.com/") {
		return true
	}
	if strings.Contains(slice, "/wp-content/plugins/woocommerce/") ||
		strings.Contains(slice, "woocommerce-page") {
		return true
	}
	return false
}

// FormatWave2bCommerceMode dispatches Wave 2B commerce twin modes (`#6-#13`) for Go WASM & declarative manifests.
func FormatWave2bCommerceMode(mode, rawJSON, origURL string) *TwinFormattedDoc {
	switch mode {
	case "ecwid_v3_json":
		return formatCommerceViaAdapterDSLV2("ecwid", rawJSON, origURL)
	case "big_cartel_json":
		return formatCommerceViaAdapterDSLV2("big-cartel", rawJSON, origURL)
	case "spree_solidus_json":
		return formatCommerceViaAdapterDSLV2("spree-solidus", rawJSON, origURL)
	case "medusa_product":
		return formatCommerceViaAdapterDSLV2("medusa", rawJSON, origURL)
	case "saleor_graphql":
		return formatCommerceViaAdapterDSLV2("saleor", rawJSON, origURL)
	case "prestashop_quickview":
		return FormatPrestaShopQuickviewJSON(rawJSON, origURL)
	default:
		return nil
	}
}

func buildWave2bSingleDoc(rec CatalogRecord, descMD string, variantRows [][]string, extraTableTitle string, extraHeaders []string, extraRows [][]string) *TwinFormattedDoc {
	var bullets []string
	if rec.Vendor != nil && *rec.Vendor != "" {
		bullets = append(bullets, "- **Brand**: "+*rec.Vendor)
	}
	if rec.ProductType != nil && *rec.ProductType != "" {
		bullets = append(bullets, "- **Category**: "+*rec.ProductType)
	}
	if len(rec.Variants) > 0 {
		v0 := rec.Variants[0]
		if v0.SKU != nil && *v0.SKU != "" {
			bullets = append(bullets, "- **SKU**: `"+*v0.SKU+"`")
		}
		if v0.Barcode != nil && *v0.Barcode != "" {
			bullets = append(bullets, "- **GTIN**: `"+*v0.Barcode+"`")
		}
		if v0.Price != nil {
			bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(v0.Price, v0.Currency))
		}
		if v0.CompareAt != nil {
			bullets = append(bullets, "- **Compare At**: "+formatGenericMoneyDisplay(v0.CompareAt, v0.Currency))
		}
		if v0.Available != nil {
			if *v0.Available {
				bullets = append(bullets, "- **Availability**: In Stock")
			} else {
				bullets = append(bullets, "- **Availability**: Out of Stock")
			}
		}
	}
	blocks := []string{"# " + rec.Title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(variantRows) > 0 {
		blocks = append(blocks, "## Variants\n\n"+formatCommerceGFMTable([]string{"Variant", "SKU", "Price", "Availability"}, variantRows))
	}
	if len(extraRows) > 0 && extraTableTitle != "" && len(extraHeaders) > 0 {
		blocks = append(blocks, "## "+extraTableTitle+"\n\n"+formatCommerceGFMTable(extraHeaders, extraRows))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}
	var links []string
	if rec.Images != nil {
		links = *rec.Images
	}
	author := ""
	if rec.Vendor != nil {
		author = *rec.Vendor
	}
	return &TwinFormattedDoc{
		Title:       rec.Title,
		Description: SanitizeCommerceField(descMD, 260),
		Author:      author,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []CatalogRecord{rec},
	}
}

// FormatSpreeSolidusJSON delegates Spree/Solidus JSON:API formatting to the pure-data `spree-solidus` dslV2 manifest.
func FormatSpreeSolidusJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("spree-solidus", rawJSON, origURL)
}

// FormatPrestaShopQuickviewJSON delegates PrestaShop quickview JSON formatting to the pure-data `prestashop` dslV2 manifest.
func FormatPrestaShopQuickviewJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("prestashop", rawJSON, origURL)
}

// ExtractWave2bCommerceHTML handles HTML extraction for the legacy-cart and headless-commerce adapters (#14, #15).
// The other Wave 2B storefronts run on their pure-data dslV2 html routes.
func ExtractWave2bCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if rawHTML == "" {
		return nil
	}
	slice := rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}
	if hasPrimaryShopifyOrWooMarkersWave2b(slice) {
		return nil
	}

	var res *PostFetchSiteResult
	switch extractorID {
	case "legacy-cart":
		res = extractLegacyCartHTML(rawURL, rawHTML, slice)
	case "headless-commerce":
		res = extractHeadlessCommerceHTML(rawURL, rawHTML, slice)
	default:
		return nil
	}
	if res == nil || isSoftErrorOrBlockedHTMLWave2b(rawURL, rawHTML, res.Title, res.Markdown) {
		return nil
	}
	return res
}

func scrubCatalogRecordTemplateNoise(rec *CatalogRecord) bool {
	if rec == nil || IsTemplateNoiseGo(rec.Title) {
		return false
	}
	if rec.Vendor != nil && IsTemplateNoiseGo(*rec.Vendor) {
		rec.Vendor = nil
	}
	if rec.DescriptionText != nil && IsTemplateNoiseGo(*rec.DescriptionText) {
		rec.DescriptionText = nil
	}
	for i := range rec.Variants {
		if rec.Variants[i].SKU != nil && IsTemplateNoiseGo(*rec.Variants[i].SKU) {
			rec.Variants[i].SKU = nil
		}
		if rec.Variants[i].Barcode != nil && IsTemplateNoiseGo(*rec.Variants[i].Barcode) {
			rec.Variants[i].Barcode = nil
		}
		if rec.Variants[i].Title != nil && IsTemplateNoiseGo(*rec.Variants[i].Title) {
			rec.Variants[i].Title = &rec.Title
		}
	}
	return true
}

func extractLegacyCartHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	isNop := strings.Contains(slice, "nopcommerce") ||
		strings.Contains(slice, "nopCommerce") ||
		strings.Contains(slice, "addproducttocart") ||
		strings.Contains(slice, "product-specs-box")
	isShift4 := strings.Contains(slice, "3d_cart") ||
		strings.Contains(slice, "3dcart") ||
		strings.Contains(slice, "shift4shop") ||
		(strings.Contains(slice, "catalogid") && reWave2bShift4ShopProduct.MatchString(rawURL)) ||
		(reWave2bShift4ShopProduct.MatchString(rawURL) && strings.Contains(slice, `id="product_id"`))
	isVolusion := strings.Contains(slice, "/v/vspfiles/") ||
		strings.Contains(slice, "v65-product-parent") ||
		strings.Contains(slice, "colors_pricebox") ||
		strings.Contains(slice, "product_productprice")
	isOpenCart := (strings.Contains(slice, "catalog/view/theme/") &&
		(strings.Contains(slice, "route=product/product") || strings.Contains(slice, `id="button-cart"`) || strings.Contains(slice, `id="product"`))) ||
		strings.Contains(strings.ToLower(rawURL), "route=product/product")

	if !isNop && !isShift4 && !isVolusion && !isOpenCart {
		return nil
	}

	doc := extract.ParseHTMLDoc(rawHTML, 512*1024)
	var extraSpecRows [][]string
	if isNop {
		for _, tbl := range doc.Select(".product-specs-box table.data-table, .product-specs-box table", 4) {
			for _, tr := range tbl.Select("tr", 30) {
				tds := tr.Select("td", 4)
				if len(tds) >= 2 {
					k := SanitizeCommerceField(tds[0].Text(), 120)
					v := SanitizeCommerceField(tds[1].Text(), 240)
					if k != "" && v != "" && !IsTemplateNoiseGo(k) && !IsTemplateNoiseGo(v) {
						extraSpecRows = append(extraSpecRows, []string{k, v})
					}
				}
			}
		}
	}

	domSKU := ""
	for _, sel := range []string{".sku .value", "#product_id", ".product_code"} {
		cand := SanitizeCommerceField(doc.Text(sel), 120)
		if cand != "" && !IsTemplateNoiseGo(cand) {
			domSKU = cand
			break
		}
	}

	if res := extractGenericCommerceProductHTML(rawURL, rawHTML, "legacy-cart"); res != nil {
		if len(res.Records) > 0 {
			if !scrubCatalogRecordTemplateNoise(&res.Records[0]) {
				return nil
			}
			if domSKU != "" && len(res.Records[0].Variants) > 0 && res.Records[0].Variants[0].SKU == nil {
				res.Records[0].Variants[0].SKU = &domSKU
				res.Markdown += "\n\n- **SKU**: `" + domSKU + "`"
			}
		}
		if len(extraSpecRows) > 0 {
			res.Markdown += "\n\n## Specifications\n\n" + formatCommerceGFMTable([]string{"Specification", "Value"}, extraSpecRows)
		}
		return res
	}

	// Fallback to ExtractStructuredProduct (handles spec-table / DOM without JSON-LD/Microdata, e.g. OpenCart ul.list-unstyled).
	sp := extract.ExtractStructuredProduct(rawHTML, rawURL, "", "")
	if sp == nil {
		return nil
	}
	title := SanitizeCommerceField(jsonScalarToStringCommerce(sp["title"]), 300)
	if title == "" || IsTemplateNoiseGo(title) {
		return nil
	}
	sku := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(sp["sku"]), domSKU), 120)
	if IsTemplateNoiseGo(sku) {
		sku = ""
	}
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(sp["brand"]), 200)
	if IsTemplateNoiseGo(brand) {
		brand = ""
	}
	gtin := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(sp["gtin"]), 64))
	var pricePtr *float64
	if pr, okP := jsonNumberToFloatCommerce(sp["price"]); okP && isFiniteNonNegativeCommerce(pr) {
		pricePtr = &pr
	}
	curPtr := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(sp["currency"]))
	if sku == "" && pricePtr == nil {
		return nil
	}

	rec := CatalogRecord{
		Platform:  "legacy-cart",
		Origin:    originFromURLStr(rawURL),
		ProductID: firstNonEmptyStrWave2a(sku, title),
		Handle:    sku,
		URL:       rawURL,
		Title:     title,
		Vendor:    strPtrOrNil(brand),
		Options:   []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: firstNonEmptyStrWave2a(sku, "default"),
			SKU:       strPtrOrNil(sku),
			Barcode:   strPtrOrNil(gtin),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
		}},
	}
	docOut := buildWave2bSingleDoc(rec, SanitizeCommerceField(jsonScalarToStringCommerce(sp["description"]), 1000), nil, "Specifications", []string{"Specification", "Value"}, extraSpecRows)
	return &PostFetchSiteResult{
		ExtractorID: "legacy-cart",
		Title:       docOut.Title,
		Description: docOut.Description,
		Author:      docOut.Author,
		Markdown:    docOut.Markdown,
		Links:       docOut.Links,
		Records:     docOut.Records,
	}
}

func extractHeadlessCommerceHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	headlessSlice := rawHTML
	if len(headlessSlice) > 512*1024 {
		headlessSlice = headlessSlice[:512*1024]
	}
	hasMarker := strings.Contains(headlessSlice, "commercetools") ||
		strings.Contains(headlessSlice, "productDetailPageSaga") ||
		strings.Contains(headlessSlice, "page_ProductDetailsPage") ||
		strings.Contains(headlessSlice, "productDetails_htmlContent") ||
		strings.Contains(headlessSlice, "insitesofthosting.com") ||
		strings.Contains(headlessSlice, "api/v1/websites/current") ||
		strings.Contains(headlessSlice, "MozuData") ||
		strings.Contains(headlessSlice, "kibo-") ||
		strings.Contains(headlessSlice, "elasticpath") ||
		strings.Contains(headlessSlice, "ep-product")
	if !hasMarker {
		return nil
	}

	if res := extractGenericCommerceProductHTML(rawURL, rawHTML, "headless-commerce"); res != nil {
		if strings.Contains(rawHTML, "additionalProperty") {
			if prodLD := firstJSONLDProductCommerce(rawHTML); prodLD != nil {
				if addProps, okAP := prodLD["additionalProperty"].([]any); okAP && len(addProps) > 0 {
					var propRows [][]string
					for _, rp := range addProps {
						if len(propRows) >= maxWave2aCommerceRecords {
							break
						}
						if pm, okPM := rp.(map[string]any); okPM {
							pn := SanitizeCommerceField(jsonScalarToStringCommerce(pm["name"]), 120)
							pv := SanitizeCommerceField(jsonScalarToStringCommerce(pm["value"]), 240)
							if pn != "" && pv != "" {
								propRows = append(propRows, []string{pn, pv})
							}
						}
					}
					if len(propRows) > 0 {
						res.Markdown += "\n\n## Specifications\n\n" + formatCommerceGFMTable([]string{"Attribute", "Value"}, propRows)
					}
				}
			}
		}
		return res
	}

	// Fallback: bounded __NEXT_DATA__ / __INITIAL_STATE__ product JSON extraction.
	var stateRoot map[string]any
	if nextRaw := strings.TrimSpace(extractScriptElementTextByIDWave2b(rawHTML, "__NEXT_DATA__")); nextRaw != "" && len(nextRaw) <= maxWave2aCommerceJSONBytes {
		if parsed, ok := decodeWave2aCommerceJSON(nextRaw); ok {
			if rm, okRM := parsed.(map[string]any); okRM {
				stateRoot = rm
			}
		}
	}
	if stateRoot == nil {
		if loc := reWave2bInitialStateStart.FindStringIndex(rawHTML); loc != nil {
			tail := rawHTML[loc[1]:]
			if brace := strings.IndexByte(tail, '{'); brace >= 0 && brace < 32 {
				if rawState, _, okBal := extract.ExtractBalancedJSONAt(tail, brace, 512_000); okBal {
					if parsed, okJ := decodeWave2aCommerceJSON(rawState); okJ {
						if rm, okRM := parsed.(map[string]any); okRM {
							stateRoot = rm
						}
					}
				}
			}
		}
	}
	if stateRoot != nil {
		if prodMap := findBoundedHeadlessProductMap(stateRoot, 0, 250); prodMap != nil {
			title := SanitizeCommerceField(firstNonEmptyStrWave2a(
				jsonScalarToStringCommerce(prodMap["name"]),
				jsonScalarToStringCommerce(prodMap["title"]),
				jsonScalarToStringCommerce(prodMap["productName"]),
			), 400)
			sku := SanitizeCommerceField(firstNonEmptyStrWave2a(
				jsonScalarToStringCommerce(prodMap["sku"]),
				jsonScalarToStringCommerce(prodMap["code"]),
				jsonScalarToStringCommerce(prodMap["productCode"]),
			), 120)
			if title != "" && (sku != "" || prodMap["price"] != nil) {
				var pricePtr *float64
				if pr, okP := jsonNumberToFloatCommerce(prodMap["price"]); okP && isFiniteNonNegativeCommerce(pr) {
					pricePtr = &pr
				}
				curPtr := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
					jsonScalarToStringCommerce(prodMap["currency"]),
					jsonScalarToStringCommerce(prodMap["currencyCode"]),
				))
				descMD := htmlToMarkdownCommerce(jsonScalarToStringCommerce(prodMap["description"]), rawURL)
				rec := CatalogRecord{
					Platform:        "headless-commerce",
					Origin:          originFromURLStr(rawURL),
					ProductID:       firstNonEmptyStrWave2a(sku, title),
					Handle:          sku,
					URL:             rawURL,
					Title:           title,
					DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
					Options:         []CatalogOption{},
					Variants: []CatalogVariantRecord{{
						VariantID: firstNonEmptyStrWave2a(sku, "default"),
						SKU:       strPtrOrNil(sku),
						Title:     strPtrOrNil(title),
						Options:   []string{},
						Price:     pricePtr,
						Currency:  curPtr,
					}},
				}
				docOut := buildWave2bSingleDoc(rec, descMD, nil, "", nil, nil)
				return &PostFetchSiteResult{
					ExtractorID: "headless-commerce",
					Title:       docOut.Title,
					Description: docOut.Description,
					Markdown:    docOut.Markdown,
					Records:     docOut.Records,
				}
			}
		}
	}

	if sp := extract.ExtractStructuredProduct(rawHTML, rawURL, "", ""); sp != nil {
		title := SanitizeCommerceField(jsonScalarToStringCommerce(sp["title"]), 300)
		sku := SanitizeCommerceField(jsonScalarToStringCommerce(sp["sku"]), 120)
		var pricePtr *float64
		if pr, okP := jsonNumberToFloatCommerce(sp["price"]); okP && isFiniteNonNegativeCommerce(pr) {
			pricePtr = &pr
		}
		if title != "" && (sku != "" || pricePtr != nil) {
			curPtr := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(sp["currency"]))
			rec := CatalogRecord{
				Platform:  "headless-commerce",
				Origin:    originFromURLStr(rawURL),
				ProductID: firstNonEmptyStrWave2a(sku, title),
				Handle:    sku,
				URL:       rawURL,
				Title:     title,
				Options:   []CatalogOption{},
				Variants: []CatalogVariantRecord{{
					VariantID: firstNonEmptyStrWave2a(sku, "default"),
					SKU:       strPtrOrNil(sku),
					Title:     strPtrOrNil(title),
					Options:   []string{},
					Price:     pricePtr,
					Currency:  curPtr,
				}},
			}
			docOut := buildWave2bSingleDoc(rec, SanitizeCommerceField(jsonScalarToStringCommerce(sp["description"]), 1000), nil, "", nil, nil)
			return &PostFetchSiteResult{
				ExtractorID: "headless-commerce",
				Title:       docOut.Title,
				Description: docOut.Description,
				Markdown:    docOut.Markdown,
				Records:     docOut.Records,
			}
		}
	}
	return nil
}

func findBoundedHeadlessProductMap(node any, depth, budget int) map[string]any {
	if node == nil || depth > 8 || budget <= 0 {
		return nil
	}
	switch v := node.(type) {
	case map[string]any:
		if (v["name"] != nil || v["title"] != nil || v["productName"] != nil) &&
			(v["sku"] != nil || v["productCode"] != nil || v["price"] != nil) {
			return v
		}
		for _, k := range []string{"props", "pageProps", "initialState", "product", "productDetail", "currentProduct", "data"} {
			if sub, ok := v[k]; ok {
				if hit := findBoundedHeadlessProductMap(sub, depth+1, budget-1); hit != nil {
					return hit
				}
			}
		}
	case []any:
		for i, el := range v {
			if i >= 10 {
				break
			}
			if hit := findBoundedHeadlessProductMap(el, depth+1, budget-1); hit != nil {
				return hit
			}
		}
	}
	return nil
}
