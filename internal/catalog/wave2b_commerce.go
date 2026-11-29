package catalog

import (
	"encoding/json"
	"html"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var (
	reWave2bPrestaShopDataProd        = newLazyRegexp(`(?i)\bdata-product\s*=\s*["']`)
	reWave2bHTMLTagStrip              = newLazyRegexp(`<[^>]{1,400}>`)
	reWave2bShift4ShopProduct         = newLazyRegexp(`(?i)_p_\d+\.html(?:[?#]|$)`)
	reWave2bMedusaRSCHandle           = newLazyRegexp(`\\"handle\\":\\"([A-Za-z0-9_.-]{1,160})\\"`)
	reWave2bMedusaRSCTitle            = newLazyRegexp(`\\"title\\":\\"([^\\"]{1,240})\\"`)
	reWave2bMedusaRSCSKU              = newLazyRegexp(`\\"sku\\":\\"([^\\"]{1,120})\\"`)
	reWave2bMedusaRSCBarcode          = newLazyRegexp(`\\"(?:barcode|ean|upc)\\":\\"([0-9]{8,14})\\"`)
	reWave2bMedusaRSCCalculatedAmount = newLazyRegexp(`\\"calculated_amount\\":(\d+(?:\.\d+)?)`)
	reWave2bMedusaRSCAmount           = newLazyRegexp(`\\"amount\\":(\d+(?:\.\d+)?)`)
	reWave2bMedusaRSCCurrency         = newLazyRegexp(`\\"currency_code\\":\\"([a-zA-Z]{3})\\"`)
	reWave2bMedusaRSCThumb            = newLazyRegexp(`\\"thumbnail\\":\\"(https://[^\\"]{4,400})\\"`)
	reWave2bBootstrapStateStart       = newLazyRegexp(`(?:window\.)?__BOOTSTRAP_STATE__\s*=`)
	reWave2bInitialStateStart         = newLazyRegexp(`(?:window\.)?__INITIAL_STATE__\s*=`)
	reWave2bErrorPathHint             = newLazyRegexp(`(?i)/(?:error|404|not-found|maintenance)(?:[/?#.]|$)`)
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

// ExtractEditorJSPlainTextGo decodes Saleor-style EditorJS JSON (`{"blocks":[{"type":"paragraph","data":{"text":"..."}}]}`)
// into clean sanitized plain text / Markdown, falling back cleanly if raw is already HTML or plain text.
func ExtractEditorJSPlainTextGo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var parsed struct {
			Blocks []struct {
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			} `json:"blocks"`
		}
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && len(parsed.Blocks) > 0 {
			var parts []string
			for _, blk := range parsed.Blocks {
				if blk.Data == nil {
					continue
				}
				if txt := jsonScalarToStringCommerce(blk.Data["text"]); txt != "" {
					unesc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(html.UnescapeString(txt), "<br>", " "), "<br/>", " "), "<br />", " ")
					clean := strings.TrimSpace(reWave2bHTMLTagStrip.ReplaceAllString(unesc, ""))
					if clean != "" {
						parts = append(parts, SanitizeCommerceField(clean, 1000))
					}
				}
				if items, ok := blk.Data["items"].([]any); ok {
					for _, it := range items {
						itStr := jsonScalarToStringCommerce(it)
						if itStr == "" {
							if itMap, okM := it.(map[string]any); okM {
								itStr = jsonScalarToStringCommerce(itMap["content"])
							}
						}
						if itStr != "" {
							unesc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(html.UnescapeString(itStr), "<br>", " "), "<br/>", " "), "<br />", " ")
							clean := strings.TrimSpace(reWave2bHTMLTagStrip.ReplaceAllString(unesc, ""))
							if clean != "" {
								parts = append(parts, "- "+SanitizeCommerceField(clean, 400))
							}
						}
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
	}
	if strings.Contains(trimmed, "<") {
		return htmlToMarkdownCommerce(trimmed, "")
	}
	return SanitizeCommerceField(trimmed, 2000)
}

var zeroDecimalCurrenciesCommerce = map[string]bool{
	"BIF": true, "CLP": true, "DJF": true, "GNF": true, "JPY": true,
	"KMF": true, "KRW": true, "MGA": true, "PYG": true, "RWF": true,
	"UGX": true, "VND": true, "VUV": true, "XAF": true, "XOF": true,
	"XPF": true,
}

// FormatMedusaPriceAmountGo normalizes Medusa v1 minor-unit integer/cent amounts vs v2 major-unit calculated amounts.
func FormatMedusaPriceAmountGo(amount float64, currency string, isMinorUnits bool) (float64, bool) {
	if !isFiniteNonNegativeCommerce(amount) {
		return 0, false
	}
	if !isMinorUnits {
		return amount, true
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if zeroDecimalCurrenciesCommerce[cur] {
		return amount, true
	}
	return math.Round(amount) / 100.0, true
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

func isExcludedBigCartelHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	switch strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") {
	case "www.bigcartel.com", "bigcartel.com", "api.bigcartel.com", "my.bigcartel.com",
		"developers.bigcartel.com", "blog.bigcartel.com", "assets.bigcartel.com", "help.bigcartel.com":
		return true
	}
	return false
}

// FormatWave2bCommerceMode dispatches Wave 2B commerce twin modes (`#6-#13`) for Go WASM & declarative manifests.
func FormatWave2bCommerceMode(mode, rawJSON, origURL string) *TwinFormattedDoc {
	switch mode {
	case "ecwid_v3_json":
		return FormatEcwidV3JSON(rawJSON, origURL)
	case "big_cartel_json":
		return FormatBigCartelJSON(rawJSON, origURL)
	case "spree_solidus_json":
		return FormatSpreeSolidusJSON(rawJSON, origURL)
	case "medusa_product":
		return FormatMedusaProductJSON(rawJSON, origURL)
	case "saleor_graphql":
		return FormatSaleorGraphQLJSON(rawJSON, origURL)
	case "prestashop_quickview":
		return FormatPrestaShopQuickviewJSON(rawJSON, origURL)
	default:
		return nil
	}
}

func buildWave2bListDoc(platformName, title, origURL string, recs []CatalogRecord, totalCount int, nextCursor string) *TwinFormattedDoc {
	if len(recs) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(recs))
	var imgs []string
	seenImgs := make(map[string]bool)
	for _, rec := range recs {
		skuStr := "-"
		priceStr := "-"
		availStr := "-"
		if len(rec.Variants) > 0 {
			v := rec.Variants[0]
			if v.SKU != nil && *v.SKU != "" {
				skuStr = "`" + *v.SKU + "`"
			}
			priceStr = formatGenericMoneyDisplay(v.Price, v.Currency)
			if v.Available != nil {
				if *v.Available {
					availStr = "In Stock"
				} else {
					availStr = "Out of Stock"
				}
			}
		}
		if rec.Images != nil {
			for _, im := range *rec.Images {
				if !seenImgs[im] && len(imgs) < 25 {
					seenImgs[im] = true
					imgs = append(imgs, im)
				}
			}
		}
		prodLabel := rec.Title
		if rec.URL != "" && strings.HasPrefix(rec.URL, "https://") {
			prodLabel = "[" + escapeCommerceMarkdownCell(rec.Title) + "](" + rec.URL + ")"
		}
		rows = append(rows, []string{prodLabel, skuStr, priceStr, availStr})
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	returned := len(recs)
	truncated := totalCount > returned || nextCursor != ""
	var sb strings.Builder
	sb.WriteString("# " + title + "\n\n")
	sb.WriteString("- **Platform**: " + platformName + "\n")
	sb.WriteString("- **Products Returned**: " + strconv.Itoa(returned) + " / " + strconv.Itoa(totalCount) + "\n\n")
	sb.WriteString(formatCommerceGFMTable([]string{"Product", "SKU", "Price", "Availability"}, rows))
	if truncated && nextCursor != "" {
		sb.WriteString("\n\n_Next cursor: `" + SanitizeCommerceField(nextCursor, 120) + "`_")
	}
	return &TwinFormattedDoc{
		Title:      title,
		Markdown:   sb.String(),
		Links:      imgs,
		Records:    recs,
		Total:      intPtrWave2aCommerce(totalCount),
		Returned:   intPtrWave2aCommerce(returned),
		Truncated:  boolPtrWave2aCommerce(truncated),
		NextCursor: extract.SanitizePlainMetadataText(nextCursor, 200),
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

// FormatEcwidV3JSON formats Ecwid REST API v3 `/api/v3/{storeId}/products` and `/products/{id}` JSON.
func FormatEcwidV3JSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	root, isObj := parsed.(map[string]any)
	if !isObj {
		return nil
	}
	origin := originFromURLStr(origURL)
	baseU, _ := url.Parse(strings.TrimSpace(origURL))

	parseEcwidProduct := func(p map[string]any) (CatalogRecord, string, [][]string, bool) {
		title := SanitizeCommerceField(jsonScalarToStringCommerce(p["name"]), 400)
		if title == "" || IsTemplateNoiseGo(title) {
			return CatalogRecord{}, "", nil, false
		}
		prodID := SanitizeCommerceField(jsonScalarToStringCommerce(p["id"]), 120)
		sku := SanitizeCommerceField(jsonScalarToStringCommerce(p["sku"]), 120)
		if IsTemplateNoiseGo(sku) {
			sku = ""
		}
		if prodID == "" && sku == "" && p["price"] == nil && p["inStock"] == nil {
			return CatalogRecord{}, "", nil, false
		}
		var gtin string
		for _, gk := range []string{"gtin", "upc", "ean", "gtin13", "gtin12", "gtin14", "gtin8"} {
			if g := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(p[gk]), 64)); g != "" {
				gtin = g
				break
			}
		}
		if gtin == "" {
			if attrs, okA := p["attributes"].([]any); okA {
				for _, ra := range attrs {
					am, okAM := ra.(map[string]any)
					if !okAM {
						continue
					}
					atType := strings.ToUpper(strings.TrimSpace(firstNonEmptyStrWave2a(
						jsonScalarToStringCommerce(am["type"]),
						jsonScalarToStringCommerce(am["name"]),
					)))
					if atType == "UPC" || atType == "EAN" || atType == "GTIN" {
						if g := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(am["value"]), 64)); g != "" {
							gtin = g
							break
						}
					}
				}
			}
		}

		var pricePtr, comparePtr *float64
		if pr, okP := jsonNumberToFloatCommerce(p["price"]); okP && isFiniteNonNegativeCommerce(pr) {
			pricePtr = &pr
		}
		if cp, okC := jsonNumberToFloatCommerce(p["compareToPrice"]); okC && isFiniteNonNegativeCommerce(cp) && cp > 0 {
			comparePtr = &cp
		}
		// Rule 4: strict 3-letter ISO currency only when explicitly provided in JSON; never fabricate USD.
		curPtr := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
			jsonScalarToStringCommerce(p["currency"]),
			jsonScalarToStringCommerce(p["currencyCode"]),
			jsonScalarToStringCommerce(p["priceCurrency"]),
		))
		var availPtr *bool
		var qtyPtr *int
		if q, okQ := jsonNumberToFloatCommerce(p["quantity"]); okQ && isFiniteNonNegativeCommerce(q) {
			qi := int(q)
			qtyPtr = &qi
		}
		if b, okB := p["inStock"].(bool); okB {
			availPtr = &b
		} else if unl, okU := p["unlimited"].(bool); okU && unl {
			availPtr = boolPtrWave2aCommerce(true)
		} else if qtyPtr != nil {
			availPtr = boolPtrWave2aCommerce(*qtyPtr > 0)
		}

		var imgs []string
		seenImgs := make(map[string]bool)
		for _, ik := range []string{"imageUrl", "hdThumbnailUrl", "thumbnailUrl", "originalImageUrl"} {
			if uStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(p[ik]), baseU); uStr != "" && !seenImgs[uStr] {
				seenImgs[uStr] = true
				imgs = append(imgs, uStr)
			}
		}
		if media, okM := p["media"].(map[string]any); okM {
			if rawImgs, okRI := media["images"].([]any); okRI {
				for _, rIm := range rawImgs {
					if imObj, okIO := rIm.(map[string]any); okIO {
						for _, ik := range []string{"imageOriginalUrl", "image1500pxUrl", "image800pxUrl", "image400pxUrl"} {
							if uStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(imObj[ik]), baseU); uStr != "" && !seenImgs[uStr] {
								seenImgs[uStr] = true
								imgs = append(imgs, uStr)
								break
							}
						}
					}
				}
			}
		}

		prodURL := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(p["url"]), baseU)
		if prodURL == "" {
			prodURL = origURL
		}
		descMD := htmlToMarkdownCommerce(jsonScalarToStringCommerce(p["description"]), prodURL)

		var opts []CatalogOption
		if rawOpts, okO := p["options"].([]any); okO {
			for _, ro := range rawOpts {
				om, okOM := ro.(map[string]any)
				if !okOM {
					continue
				}
				oname := SanitizeCommerceField(jsonScalarToStringCommerce(om["name"]), 120)
				if oname == "" {
					continue
				}
				var ovals []string
				if choices, okCh := om["choices"].([]any); okCh {
					for _, rc := range choices {
						if cm, okCM := rc.(map[string]any); okCM {
							if tv := SanitizeCommerceField(jsonScalarToStringCommerce(cm["text"]), 120); tv != "" {
								ovals = append(ovals, tv)
							}
						}
					}
				}
				opts = append(opts, CatalogOption{Name: oname, Values: ovals})
			}
		}

		var variants []CatalogVariantRecord
		var vRows [][]string
		if combs, okCmb := p["combinations"].([]any); okCmb && len(combs) > 0 {
			for _, rc := range combs {
				if len(variants) >= maxWave2aCommerceRecords {
					break
				}
				cm, okCM := rc.(map[string]any)
				if !okCM {
					continue
				}
				cid := SanitizeCommerceField(jsonScalarToStringCommerce(cm["id"]), 120)
				csku := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(cm["sku"]), sku), 120)
				cgtin := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(cm["gtin"]), 64))
				if cgtin == "" {
					cgtin = gtin
				}
				cPrice := pricePtr
				if cp, okCP := jsonNumberToFloatCommerce(cm["price"]); okCP && isFiniteNonNegativeCommerce(cp) {
					cPrice = &cp
				}
				cAvail := availPtr
				if cb, okCB := cm["inStock"].(bool); okCB {
					cAvail = &cb
				}
				var cQty *int
				if cq, okCQ := jsonNumberToFloatCommerce(cm["quantity"]); okCQ && isFiniteNonNegativeCommerce(cq) {
					cqi := int(cq)
					cQty = &cqi
					if cAvail == nil {
						cAvail = boolPtrWave2aCommerce(cqi > 0)
					}
				}
				var optVals []string
				if omap, okOM := cm["options"].([]any); okOM {
					for _, ro := range omap {
						if om, okO := ro.(map[string]any); okO {
							if val := SanitizeCommerceField(jsonScalarToStringCommerce(om["value"]), 80); val != "" {
								optVals = append(optVals, val)
							}
						}
					}
				}
				vTitle := strings.Join(optVals, " / ")
				if vTitle == "" {
					vTitle = title
				}
				variants = append(variants, CatalogVariantRecord{
					VariantID:         firstNonEmptyStrWave2a(cid, csku, "default"),
					SKU:               strPtrOrNil(csku),
					Barcode:           strPtrOrNil(cgtin),
					Title:             strPtrOrNil(vTitle),
					Options:           optVals,
					Price:             cPrice,
					CompareAt:         comparePtr,
					Currency:          curPtr,
					Available:         cAvail,
					InventoryQuantity: cQty,
				})
				availLabel := "-"
				if cAvail != nil {
					if *cAvail {
						availLabel = "In Stock"
					} else {
						availLabel = "Out of Stock"
					}
				}
				vRows = append(vRows, []string{vTitle, "`" + firstNonEmptyStrWave2a(csku, "-") + "`", formatGenericMoneyDisplay(cPrice, curPtr), availLabel})
			}
		}
		if len(variants) == 0 {
			variants = []CatalogVariantRecord{{
				VariantID:         firstNonEmptyStrWave2a(prodID, sku, "default"),
				SKU:               strPtrOrNil(sku),
				Barcode:           strPtrOrNil(gtin),
				Title:             strPtrOrNil(title),
				Options:           []string{},
				Price:             pricePtr,
				CompareAt:         comparePtr,
				Currency:          curPtr,
				Available:         availPtr,
				InventoryQuantity: qtyPtr,
			}}
		}
		var firstImg *string
		if len(imgs) > 0 {
			firstImg = &imgs[0]
			variants[0].Image = firstImg
		}

		rec := CatalogRecord{
			Platform:        "ecwid",
			Origin:          origin,
			ProductID:       firstNonEmptyStrWave2a(prodID, sku, title),
			Handle:          firstNonEmptyStrWave2a(sku, prodID),
			URL:             prodURL,
			Title:           title,
			DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
			Images:          &imgs,
			Options:         opts,
			Variants:        variants,
		}
		return rec, descMD, vRows, true
	}

	if items, okItems := root["items"].([]any); okItems {
		if len(items) == 0 {
			return nil
		}
		total := len(items)
		if t, okT := jsonNumberToFloatCommerce(root["total"]); okT && int(t) >= total {
			total = int(t)
		}
		offset := 0
		if off, okOff := jsonNumberToFloatCommerce(root["offset"]); okOff && off >= 0 {
			offset = int(off)
		}
		var recs []CatalogRecord
		for _, rawIt := range items {
			if len(recs) >= maxWave2aCommerceRecords {
				break
			}
			it, okIt := rawIt.(map[string]any)
			if !okIt {
				continue
			}
			if rec, _, _, okP := parseEcwidProduct(it); okP {
				recs = append(recs, rec)
			}
		}
		if len(recs) == 0 {
			return nil
		}
		nextCursor := ""
		if total > offset+len(recs) {
			nextCursor = strconv.Itoa(offset + len(recs))
		}
		hostTitle := "Ecwid Store Catalog"
		if baseU != nil && baseU.Hostname() != "" {
			hostTitle = baseU.Hostname() + " — Ecwid Catalog"
		}
		return buildWave2bListDoc("Ecwid", hostTitle, origURL, recs, total, nextCursor)
	}

	rec, descMD, vRows, okSingle := parseEcwidProduct(root)
	if !okSingle {
		return nil
	}
	return buildWave2bSingleDoc(rec, descMD, vRows, "", nil, nil)
}

// FormatBigCartelJSON formats Big Cartel `/products.json` arrays and `/product/<slug>.js` objects.
func FormatBigCartelJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	origin := originFromURLStr(origURL)
	baseU, _ := url.Parse(strings.TrimSpace(origURL))

	isBigCartelProductShape := func(m map[string]any) bool {
		if SanitizeCommerceField(jsonScalarToStringCommerce(m["name"]), 400) == "" {
			return false
		}
		_, hasPermalink := m["permalink"]
		_, hasDefaultPrice := m["default_price"]
		_, hasOnSale := m["on_sale"]
		_, hasOptGroups := m["has_option_groups"]
		_, hasPwdProt := m["has_password_protection"]
		_, hasPrice := m["price"]
		_, hasOptions := m["options"]
		_, hasImages := m["images"]
		return hasPermalink || hasDefaultPrice || hasOnSale || hasOptGroups || hasPwdProt || (hasPrice && (hasOptions || hasImages))
	}

	parseBigCartelProduct := func(p map[string]any) (CatalogRecord, string, [][]string, bool) {
		if !isBigCartelProductShape(p) {
			return CatalogRecord{}, "", nil, false
		}
		title := SanitizeCommerceField(jsonScalarToStringCommerce(p["name"]), 400)
		prodID := SanitizeCommerceField(jsonScalarToStringCommerce(p["id"]), 120)
		permalink := SanitizeCommerceField(jsonScalarToStringCommerce(p["permalink"]), 160)
		prodURL := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(p["url"]), baseU)
		if prodURL == "" {
			prodURL = origURL
		}
		descMD := htmlToMarkdownCommerce(jsonScalarToStringCommerce(p["description"]), prodURL)

		var cats []string
		if rawCats, okC := p["categories"].([]any); okC {
			for _, rc := range rawCats {
				if cm, okCM := rc.(map[string]any); okCM {
					if cn := SanitizeCommerceField(jsonScalarToStringCommerce(cm["name"]), 80); cn != "" {
						cats = append(cats, cn)
					}
				}
			}
		}
		prodType := strings.Join(cats, ", ")

		var imgs []string
		seenImgs := make(map[string]bool)
		if rawImgs, okIm := p["images"].([]any); okIm {
			for _, rIm := range rawImgs {
				if imObj, okIO := rIm.(map[string]any); okIO {
					if uStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(imObj["url"]), baseU); uStr != "" && !seenImgs[uStr] {
						seenImgs[uStr] = true
						imgs = append(imgs, uStr)
					}
				}
			}
		}

		// Rule 4: Big Cartel JSON omits currency; do NOT fabricate "USD". Only extract if an explicit 3-letter ISO currency is present.
		curPtr := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
			jsonScalarToStringCommerce(p["currency"]),
			jsonScalarToStringCommerce(p["currency_code"]),
		))

		var basePricePtr, baseComparePtr *float64
		if pr, okP := jsonNumberToFloatCommerce(p["price"]); okP && isFiniteNonNegativeCommerce(pr) {
			basePricePtr = &pr
		}
		if dp, okDP := jsonNumberToFloatCommerce(p["default_price"]); okDP && isFiniteNonNegativeCommerce(dp) && dp > 0 {
			if basePricePtr == nil {
				basePricePtr = &dp
			} else if dp > *basePricePtr {
				baseComparePtr = &dp
			}
		}

		statusStr := strings.ToLower(strings.TrimSpace(jsonScalarToStringCommerce(p["status"])))
		var baseAvailPtr *bool
		if statusStr == "sold-out" {
			baseAvailPtr = boolPtrWave2aCommerce(false)
		} else if statusStr == "active" {
			baseAvailPtr = boolPtrWave2aCommerce(true)
		}

		var variants []CatalogVariantRecord
		var vRows [][]string
		if rawOpts, okO := p["options"].([]any); okO && len(rawOpts) > 0 {
			for _, ro := range rawOpts {
				if len(variants) >= maxWave2aCommerceRecords {
					break
				}
				om, okOM := ro.(map[string]any)
				if !okOM {
					continue
				}
				oid := SanitizeCommerceField(jsonScalarToStringCommerce(om["id"]), 120)
				oname := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(om["name"]), title), 240)
				vPrice := basePricePtr
				if op, okOP := jsonNumberToFloatCommerce(om["price"]); okOP && isFiniteNonNegativeCommerce(op) {
					vPrice = &op
				}
				vAvail := baseAvailPtr
				if soldOut, okSO := om["sold_out"].(bool); okSO {
					vAvail = boolPtrWave2aCommerce(!soldOut)
				}
				variants = append(variants, CatalogVariantRecord{
					VariantID: firstNonEmptyStrWave2a(oid, oname, "default"),
					Title:     strPtrOrNil(oname),
					Options:   []string{oname},
					Price:     vPrice,
					CompareAt: baseComparePtr,
					Currency:  curPtr,
					Available: vAvail,
				})
				availLabel := "-"
				if vAvail != nil {
					if *vAvail {
						availLabel = "In Stock"
					} else {
						availLabel = "Out of Stock"
					}
				}
				vRows = append(vRows, []string{oname, "-", formatGenericMoneyDisplay(vPrice, curPtr), availLabel})
			}
		}
		if len(variants) == 0 {
			variants = []CatalogVariantRecord{{
				VariantID: firstNonEmptyStrWave2a(prodID, permalink, "default"),
				Title:     strPtrOrNil(title),
				Options:   []string{},
				Price:     basePricePtr,
				CompareAt: baseComparePtr,
				Currency:  curPtr,
				Available: baseAvailPtr,
			}}
		}
		if len(imgs) > 0 {
			variants[0].Image = &imgs[0]
		}

		rec := CatalogRecord{
			Platform:        "big-cartel",
			Origin:          origin,
			ProductID:       firstNonEmptyStrWave2a(prodID, permalink, title),
			Handle:          firstNonEmptyStrWave2a(permalink, prodID),
			URL:             prodURL,
			Title:           title,
			ProductType:     strPtrOrNil(prodType),
			DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
			Images:          &imgs,
			Options:         []CatalogOption{},
			Variants:        variants,
		}
		return rec, descMD, vRows, true
	}

	switch v := parsed.(type) {
	case []any:
		if len(v) == 0 {
			return nil
		}
		var recs []CatalogRecord
		for _, el := range v {
			if len(recs) >= maxWave2aCommerceRecords {
				break
			}
			m, okM := el.(map[string]any)
			if !okM {
				continue
			}
			if rec, _, _, okP := parseBigCartelProduct(m); okP {
				recs = append(recs, rec)
			}
		}
		if len(recs) == 0 {
			return nil
		}
		nextCursor := ""
		if len(v) > len(recs) {
			nextCursor = strconv.Itoa(len(recs))
		}
		hostTitle := "Big Cartel Store Catalog"
		if baseU != nil && baseU.Hostname() != "" {
			hostTitle = baseU.Hostname() + " — Catalog"
		}
		return buildWave2bListDoc("Big Cartel", hostTitle, origURL, recs, len(v), nextCursor)
	case map[string]any:
		if products, okArr := v["products"].([]any); okArr {
			if len(products) == 0 {
				return nil
			}
			var recs []CatalogRecord
			for _, el := range products {
				if len(recs) >= maxWave2aCommerceRecords {
					break
				}
				if m, okM := el.(map[string]any); okM {
					if rec, _, _, okP := parseBigCartelProduct(m); okP {
						recs = append(recs, rec)
					}
				}
			}
			if len(recs) == 0 {
				return nil
			}
			nextCursor := ""
			if len(products) > len(recs) {
				nextCursor = strconv.Itoa(len(recs))
			}
			return buildWave2bListDoc("Big Cartel", "Big Cartel Store Catalog", origURL, recs, len(products), nextCursor)
		}
		rec, descMD, vRows, okSingle := parseBigCartelProduct(v)
		if !okSingle {
			return nil
		}
		return buildWave2bSingleDoc(rec, descMD, vRows, "", nil, nil)
	default:
		return nil
	}
}

// FormatSpreeSolidusJSON formats Spree/Solidus JSON:API `/api/v2/storefront/products` responses.
func FormatSpreeSolidusJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	root, isObj := parsed.(map[string]any)
	if !isObj {
		return nil
	}
	rawData := root["data"]
	if rawData == nil {
		return nil
	}
	origin := originFromURLStr(origURL)
	baseU, _ := url.Parse(strings.TrimSpace(origURL))

	includedMap := make(map[string]map[string]any)
	if incArr, okInc := root["included"].([]any); okInc {
		for _, el := range incArr {
			m, okM := el.(map[string]any)
			if !okM {
				continue
			}
			t := strings.ToLower(strings.TrimSpace(jsonScalarToStringCommerce(m["type"])))
			id := strings.TrimSpace(jsonScalarToStringCommerce(m["id"]))
			if t != "" && id != "" {
				includedMap[t+":"+id] = m
			}
		}
	}

	parseSpreeProduct := func(item map[string]any) (CatalogRecord, string, [][]string, bool) {
		attrs, _ := item["attributes"].(map[string]any)
		if attrs == nil {
			return CatalogRecord{}, "", nil, false
		}
		tStr := strings.ToLower(strings.TrimSpace(jsonScalarToStringCommerce(item["type"])))
		if tStr != "" && tStr != "product" {
			return CatalogRecord{}, "", nil, false
		}
		title := SanitizeCommerceField(jsonScalarToStringCommerce(attrs["name"]), 400)
		if title == "" {
			return CatalogRecord{}, "", nil, false
		}
		prodID := SanitizeCommerceField(jsonScalarToStringCommerce(item["id"]), 120)
		slug := SanitizeCommerceField(jsonScalarToStringCommerce(attrs["slug"]), 160)
		descMD := htmlToMarkdownCommerce(jsonScalarToStringCommerce(attrs["description"]), origURL)
		curPtr := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(attrs["currency"]))
		var basePricePtr *float64
		if pr, okP := jsonNumberToFloatCommerce(attrs["price"]); okP && isFiniteNonNegativeCommerce(pr) {
			basePricePtr = &pr
		}
		var baseAvailPtr *bool
		if b, okB := attrs["in_stock"].(bool); okB {
			baseAvailPtr = &b
		} else if b2, okB2 := attrs["purchasable"].(bool); okB2 {
			baseAvailPtr = &b2
		}
		pubAt := SanitizeCommerceTimestamp(jsonScalarToStringCommerce(attrs["available_on"]), 64)

		rels, _ := item["relationships"].(map[string]any)
		var imgs []string
		seenImgs := make(map[string]bool)
		if relImgs, okRI := rels["images"].(map[string]any); okRI {
			if imRefs, okIR := relImgs["data"].([]any); okIR {
				for _, rRef := range imRefs {
					rm, okRM := rRef.(map[string]any)
					if !okRM {
						continue
					}
					inc := includedMap["image:"+strings.TrimSpace(jsonScalarToStringCommerce(rm["id"]))]
					if inc == nil {
						continue
					}
					incAttrs, _ := inc["attributes"].(map[string]any)
					if incAttrs == nil {
						continue
					}
					candURL := jsonScalarToStringCommerce(incAttrs["original_url"])
					if candURL == "" {
						if styles, okSt := incAttrs["styles"].([]any); okSt && len(styles) > 0 {
							if lastStyle, okLS := styles[len(styles)-1].(map[string]any); okLS {
								candURL = jsonScalarToStringCommerce(lastStyle["url"])
							}
						}
					}
					if uStr := resolveSafeSameOriginOrPublicHTTPS(candURL, baseU); uStr != "" && !seenImgs[uStr] {
						seenImgs[uStr] = true
						imgs = append(imgs, uStr)
					}
				}
			}
		}

		var variants []CatalogVariantRecord
		var vRows [][]string
		var variantRefs []any
		if relVars, okRV := rels["variants"].(map[string]any); okRV {
			if arr, okArr := relVars["data"].([]any); okArr {
				variantRefs = arr
			}
		}
		if len(variantRefs) == 0 {
			if relDef, okRD := rels["default_variant"].(map[string]any); okRD {
				if m, okM := relDef["data"].(map[string]any); okM {
					variantRefs = []any{m}
				}
			}
		}
		for _, rRef := range variantRefs {
			if len(variants) >= maxWave2aCommerceRecords {
				break
			}
			rm, okRM := rRef.(map[string]any)
			if !okRM {
				continue
			}
			vid := strings.TrimSpace(jsonScalarToStringCommerce(rm["id"]))
			inc := includedMap["variant:"+vid]
			if inc == nil {
				continue
			}
			vAttrs, _ := inc["attributes"].(map[string]any)
			if vAttrs == nil {
				continue
			}
			vSKU := SanitizeCommerceField(jsonScalarToStringCommerce(vAttrs["sku"]), 120)
			vTitle := SanitizeCommerceField(firstNonEmptyStrWave2a(
				jsonScalarToStringCommerce(vAttrs["options_text"]),
				jsonScalarToStringCommerce(vAttrs["name"]),
				title,
			), 240)
			vPrice := basePricePtr
			if vp, okVP := jsonNumberToFloatCommerce(vAttrs["price"]); okVP && isFiniteNonNegativeCommerce(vp) {
				vPrice = &vp
			}
			var vCompare *float64
			if vcp, okVCP := jsonNumberToFloatCommerce(vAttrs["compare_at_price"]); okVCP && isFiniteNonNegativeCommerce(vcp) && vcp > 0 {
				vCompare = &vcp
			}
			vCur := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(vAttrs["currency"]))
			if vCur == nil {
				vCur = curPtr
			}
			vAvail := baseAvailPtr
			if vb, okVB := vAttrs["in_stock"].(bool); okVB {
				vAvail = &vb
			} else if vb2, okVB2 := vAttrs["purchasable"].(bool); okVB2 {
				vAvail = &vb2
			}
			variants = append(variants, CatalogVariantRecord{
				VariantID: firstNonEmptyStrWave2a(vid, vSKU, "default"),
				SKU:       strPtrOrNil(vSKU),
				Title:     strPtrOrNil(vTitle),
				Options:   []string{},
				Price:     vPrice,
				CompareAt: vCompare,
				Currency:  vCur,
				Available: vAvail,
			})
			availLabel := "-"
			if vAvail != nil {
				if *vAvail {
					availLabel = "In Stock"
				} else {
					availLabel = "Out of Stock"
				}
			}
			vRows = append(vRows, []string{vTitle, "`" + firstNonEmptyStrWave2a(vSKU, "-") + "`", formatGenericMoneyDisplay(vPrice, vCur), availLabel})
		}
		if len(variants) == 0 {
			variants = []CatalogVariantRecord{{
				VariantID: firstNonEmptyStrWave2a(prodID, slug, "default"),
				Title:     strPtrOrNil(title),
				Options:   []string{},
				Price:     basePricePtr,
				Currency:  curPtr,
				Available: baseAvailPtr,
			}}
		}
		if len(imgs) > 0 {
			variants[0].Image = &imgs[0]
		}
		prodURL := origURL
		if origin != "" && slug != "" {
			prodURL = origin + "/products/" + url.PathEscape(slug)
		}
		rec := CatalogRecord{
			Platform:        "spree-solidus",
			Origin:          origin,
			ProductID:       firstNonEmptyStrWave2a(prodID, slug, title),
			Handle:          firstNonEmptyStrWave2a(slug, prodID),
			URL:             prodURL,
			Title:           title,
			DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
			PublishedAt:     pubAt,
			Images:          &imgs,
			Options:         []CatalogOption{},
			Variants:        variants,
		}
		return rec, descMD, vRows, true
	}

	switch d := rawData.(type) {
	case []any:
		if len(d) == 0 {
			return nil
		}
		var recs []CatalogRecord
		for _, el := range d {
			if len(recs) >= maxWave2aCommerceRecords {
				break
			}
			if m, okM := el.(map[string]any); okM {
				if rec, _, _, okP := parseSpreeProduct(m); okP {
					recs = append(recs, rec)
				}
			}
		}
		if len(recs) == 0 {
			return nil
		}
		total := len(d)
		if meta, okM := root["meta"].(map[string]any); okM {
			if tc, okTC := jsonNumberToFloatCommerce(meta["total_count"]); okTC && int(tc) >= total {
				total = int(tc)
			}
		}
		nextCursor := ""
		if links, okL := root["links"].(map[string]any); okL {
			if nxt := strings.TrimSpace(jsonScalarToStringCommerce(links["next"])); nxt != "" {
				nextCursor = extract.SanitizePlainMetadataText(nxt, 200)
			}
		}
		if nextCursor == "" && total > len(recs) {
			nextCursor = strconv.Itoa(len(recs))
		}
		return buildWave2bListDoc("Spree / Solidus", "Spree / Solidus Storefront Catalog", origURL, recs, total, nextCursor)
	case map[string]any:
		rec, descMD, vRows, okSingle := parseSpreeProduct(d)
		if !okSingle {
			return nil
		}
		return buildWave2bSingleDoc(rec, descMD, vRows, "", nil, nil)
	default:
		return nil
	}
}

// FormatMedusaProductJSON formats Medusa v1/v2 `/store/products` and `/store/products/{id}` JSON.
func FormatMedusaProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	root, isObj := parsed.(map[string]any)
	if !isObj {
		return nil
	}
	origin := originFromURLStr(origURL)
	baseU, _ := url.Parse(strings.TrimSpace(origURL))

	parseMedusaProduct := func(p map[string]any) (CatalogRecord, string, [][]string, bool) {
		title := SanitizeCommerceField(jsonScalarToStringCommerce(p["title"]), 400)
		if title == "" {
			return CatalogRecord{}, "", nil, false
		}
		prodID := SanitizeCommerceField(jsonScalarToStringCommerce(p["id"]), 120)
		handle := SanitizeCommerceField(jsonScalarToStringCommerce(p["handle"]), 160)
		if prodID == "" && handle == "" && p["variants"] == nil {
			return CatalogRecord{}, "", nil, false
		}
		descMD := htmlToMarkdownCommerce(jsonScalarToStringCommerce(p["description"]), origURL)

		var imgs []string
		seenImgs := make(map[string]bool)
		if thumb := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(p["thumbnail"]), baseU); thumb != "" {
			seenImgs[thumb] = true
			imgs = append(imgs, thumb)
		}
		if rawImgs, okIm := p["images"].([]any); okIm {
			for _, rIm := range rawImgs {
				if imObj, okIO := rIm.(map[string]any); okIO {
					if uStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(imObj["url"]), baseU); uStr != "" && !seenImgs[uStr] {
						seenImgs[uStr] = true
						imgs = append(imgs, uStr)
					}
				}
			}
		}

		var variants []CatalogVariantRecord
		var vRows [][]string
		if rawVars, okV := p["variants"].([]any); okV {
			for _, rv := range rawVars {
				if len(variants) >= maxWave2aCommerceRecords {
					break
				}
				vm, okVM := rv.(map[string]any)
				if !okVM {
					continue
				}
				vid := SanitizeCommerceField(jsonScalarToStringCommerce(vm["id"]), 120)
				vtitle := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(vm["title"]), title), 240)
				vsku := SanitizeCommerceField(jsonScalarToStringCommerce(vm["sku"]), 120)
				var gtin string
				for _, gk := range []string{"ean", "upc", "barcode"} {
					if g := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(vm[gk]), 64)); g != "" {
						gtin = g
						break
					}
				}

				var pricePtr, comparePtr *float64
				var curPtr *string
				// Medusa v2: calculated_price.calculated_amount (major units)
				if cp, okCP := vm["calculated_price"].(map[string]any); okCP {
					curPtr = normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(cp["currency_code"]))
					curStr := ""
					if curPtr != nil {
						curStr = *curPtr
					}
					if amt, okA := jsonNumberToFloatCommerce(cp["calculated_amount"]); okA {
						if norm, okN := FormatMedusaPriceAmountGo(amt, curStr, false); okN {
							pricePtr = &norm
						}
					}
					if origAmt, okOA := jsonNumberToFloatCommerce(cp["original_amount"]); okOA && pricePtr != nil && origAmt > *pricePtr {
						if normOA, okNOA := FormatMedusaPriceAmountGo(origAmt, curStr, false); okNOA {
							comparePtr = &normOA
						}
					}
				}
				// Medusa v1 (or fallback): prices[].amount (minor units / cents)
				if pricePtr == nil {
					if prices, okPr := vm["prices"].([]any); okPr && len(prices) > 0 {
						for _, rp := range prices {
							pm, okPM := rp.(map[string]any)
							if !okPM {
								continue
							}
							c := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(pm["currency_code"]))
							cStr := ""
							if c != nil {
								cStr = *c
							}
							if amt, okA := jsonNumberToFloatCommerce(pm["amount"]); okA {
								if norm, okN := FormatMedusaPriceAmountGo(amt, cStr, true); okN {
									pricePtr = &norm
									curPtr = c
									break
								}
							}
						}
					}
				}

				var qtyPtr *int
				var availPtr *bool
				if q, okQ := jsonNumberToFloatCommerce(vm["inventory_quantity"]); okQ && isFiniteNonNegativeCommerce(q) {
					qi := int(q)
					qtyPtr = &qi
					if qi > 0 {
						availPtr = boolPtrWave2aCommerce(true)
					} else if allowBO, okBO := vm["allow_backorder"].(bool); okBO {
						availPtr = boolPtrWave2aCommerce(allowBO)
					} else if manageInv, okMI := vm["manage_inventory"].(bool); okMI && !manageInv {
						availPtr = boolPtrWave2aCommerce(true)
					} else {
						availPtr = boolPtrWave2aCommerce(false)
					}
				}
				variants = append(variants, CatalogVariantRecord{
					VariantID:         firstNonEmptyStrWave2a(vid, vsku, "default"),
					SKU:               strPtrOrNil(vsku),
					Barcode:           strPtrOrNil(gtin),
					Title:             strPtrOrNil(vtitle),
					Options:           []string{},
					Price:             pricePtr,
					CompareAt:         comparePtr,
					Currency:          curPtr,
					Available:         availPtr,
					InventoryQuantity: qtyPtr,
				})
				availLabel := "-"
				if availPtr != nil {
					if *availPtr {
						availLabel = "In Stock"
					} else {
						availLabel = "Out of Stock"
					}
				}
				vRows = append(vRows, []string{vtitle, "`" + firstNonEmptyStrWave2a(vsku, "-") + "`", formatGenericMoneyDisplay(pricePtr, curPtr), availLabel})
			}
		}
		if len(variants) == 0 {
			variants = []CatalogVariantRecord{{
				VariantID: firstNonEmptyStrWave2a(prodID, handle, "default"),
				Title:     strPtrOrNil(title),
				Options:   []string{},
			}}
		}
		if len(imgs) > 0 {
			variants[0].Image = &imgs[0]
		}
		prodURL := origURL
		if origin != "" && handle != "" {
			prodURL = origin + "/products/" + url.PathEscape(handle)
		}
		rec := CatalogRecord{
			Platform:        "medusa",
			Origin:          origin,
			ProductID:       firstNonEmptyStrWave2a(prodID, handle, title),
			Handle:          firstNonEmptyStrWave2a(handle, prodID),
			URL:             prodURL,
			Title:           title,
			DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
			Images:          &imgs,
			Options:         []CatalogOption{},
			Variants:        variants,
		}
		return rec, descMD, vRows, true
	}

	if prods, okProds := root["products"].([]any); okProds {
		if len(prods) == 0 {
			return nil
		}
		var recs []CatalogRecord
		for _, el := range prods {
			if len(recs) >= maxWave2aCommerceRecords {
				break
			}
			if m, okM := el.(map[string]any); okM {
				if rec, _, _, okP := parseMedusaProduct(m); okP {
					recs = append(recs, rec)
				}
			}
		}
		if len(recs) == 0 {
			return nil
		}
		total := len(prods)
		if c, okC := jsonNumberToFloatCommerce(root["count"]); okC && int(c) >= total {
			total = int(c)
		}
		offset := 0
		if off, okOff := jsonNumberToFloatCommerce(root["offset"]); okOff && off >= 0 {
			offset = int(off)
		}
		nextCursor := ""
		if total > offset+len(recs) {
			nextCursor = strconv.Itoa(offset + len(recs))
		}
		return buildWave2bListDoc("Medusa", "Medusa Storefront Catalog", origURL, recs, total, nextCursor)
	}

	target := root
	if pObj, okPO := root["product"].(map[string]any); okPO {
		target = pObj
	}
	rec, descMD, vRows, okSingle := parseMedusaProduct(target)
	if !okSingle {
		return nil
	}
	return buildWave2bSingleDoc(rec, descMD, vRows, "", nil, nil)
}

// FormatSaleorGraphQLJSON formats Saleor Storefront GraphQL `data.products.edges` and `data.product` payloads.
func FormatSaleorGraphQLJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	root, isObj := parsed.(map[string]any)
	if !isObj {
		return nil
	}
	dataMap, okData := root["data"].(map[string]any)
	if !okData || dataMap == nil {
		return nil
	}
	origin := originFromURLStr(origURL)
	baseU, _ := url.Parse(strings.TrimSpace(origURL))

	parseMoneyGross := func(v any) (*float64, *string) {
		m, okM := v.(map[string]any)
		if !okM {
			return nil, nil
		}
		gross, okG := m["gross"].(map[string]any)
		if !okG {
			gross = m
		}
		var pricePtr *float64
		if amt, okA := jsonNumberToFloatCommerce(gross["amount"]); okA && isFiniteNonNegativeCommerce(amt) {
			pricePtr = &amt
		}
		curPtr := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(gross["currency"]))
		return pricePtr, curPtr
	}

	parseSaleorNode := func(node map[string]any) (CatalogRecord, string, [][]string, bool) {
		title := SanitizeCommerceField(jsonScalarToStringCommerce(node["name"]), 400)
		if title == "" {
			return CatalogRecord{}, "", nil, false
		}
		prodID := SanitizeCommerceField(jsonScalarToStringCommerce(node["id"]), 120)
		slug := SanitizeCommerceField(jsonScalarToStringCommerce(node["slug"]), 160)
		descMD := ExtractEditorJSPlainTextGo(jsonScalarToStringCommerce(node["description"]))

		var catName string
		if cat, okC := node["category"].(map[string]any); okC {
			catName = SanitizeCommerceField(jsonScalarToStringCommerce(cat["name"]), 120)
		}

		var imgs []string
		if thumb, okT := node["thumbnail"].(map[string]any); okT {
			if uStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(thumb["url"]), baseU); uStr != "" {
				imgs = append(imgs, uStr)
			}
		}

		var basePricePtr *float64
		var baseCurPtr *string
		if pricing, okP := node["pricing"].(map[string]any); okP {
			if pr, okPR := pricing["priceRange"].(map[string]any); okPR {
				basePricePtr, baseCurPtr = parseMoneyGross(pr["start"])
			}
		}

		var variants []CatalogVariantRecord
		var vRows [][]string
		if rawVars, okV := node["variants"].([]any); okV {
			for _, rv := range rawVars {
				if len(variants) >= maxWave2aCommerceRecords {
					break
				}
				vm, okVM := rv.(map[string]any)
				if !okVM {
					continue
				}
				vid := SanitizeCommerceField(jsonScalarToStringCommerce(vm["id"]), 120)
				vname := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(vm["name"]), title), 240)
				vsku := SanitizeCommerceField(jsonScalarToStringCommerce(vm["sku"]), 120)
				vPrice, vCur := basePricePtr, baseCurPtr
				if vp, okVP := vm["pricing"].(map[string]any); okVP {
					p2, c2 := parseMoneyGross(vp["price"])
					if p2 != nil {
						vPrice = p2
					}
					if c2 != nil {
						vCur = c2
					}
				}
				var vQty *int
				var vAvail *bool
				if q, okQ := jsonNumberToFloatCommerce(vm["quantityAvailable"]); okQ && isFiniteNonNegativeCommerce(q) {
					qi := int(q)
					vQty = &qi
					vAvail = boolPtrWave2aCommerce(qi > 0)
				}
				variants = append(variants, CatalogVariantRecord{
					VariantID:         firstNonEmptyStrWave2a(vid, vsku, "default"),
					SKU:               strPtrOrNil(vsku),
					Title:             strPtrOrNil(vname),
					Options:           []string{},
					Price:             vPrice,
					Currency:          vCur,
					Available:         vAvail,
					InventoryQuantity: vQty,
				})
				availLabel := "-"
				if vAvail != nil {
					if *vAvail {
						availLabel = "In Stock"
					} else {
						availLabel = "Out of Stock"
					}
				}
				vRows = append(vRows, []string{vname, "`" + firstNonEmptyStrWave2a(vsku, "-") + "`", formatGenericMoneyDisplay(vPrice, vCur), availLabel})
			}
		}
		if len(variants) == 0 {
			variants = []CatalogVariantRecord{{
				VariantID: firstNonEmptyStrWave2a(prodID, slug, "default"),
				Title:     strPtrOrNil(title),
				Options:   []string{},
				Price:     basePricePtr,
				Currency:  baseCurPtr,
			}}
		}
		if len(imgs) > 0 {
			variants[0].Image = &imgs[0]
		}
		prodURL := origURL
		if origin != "" && slug != "" {
			prodURL = origin + "/products/" + url.PathEscape(slug)
		}
		rec := CatalogRecord{
			Platform:        "saleor",
			Origin:          origin,
			ProductID:       firstNonEmptyStrWave2a(prodID, slug, title),
			Handle:          firstNonEmptyStrWave2a(slug, prodID),
			URL:             prodURL,
			Title:           title,
			ProductType:     strPtrOrNil(catName),
			DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
			Images:          &imgs,
			Options:         []CatalogOption{},
			Variants:        variants,
		}
		return rec, descMD, vRows, true
	}

	if prods, okProds := dataMap["products"].(map[string]any); okProds && prods != nil {
		edges, okEdges := prods["edges"].([]any)
		if !okEdges || len(edges) == 0 {
			return nil
		}
		var recs []CatalogRecord
		for _, re := range edges {
			if len(recs) >= maxWave2aCommerceRecords {
				break
			}
			em, okEM := re.(map[string]any)
			if !okEM {
				continue
			}
			node, okN := em["node"].(map[string]any)
			if !okN {
				continue
			}
			if rec, _, _, okP := parseSaleorNode(node); okP {
				recs = append(recs, rec)
			}
		}
		if len(recs) == 0 {
			return nil
		}
		nextCursor := ""
		if pi, okPI := prods["pageInfo"].(map[string]any); okPI {
			if hasNext, okHN := pi["hasNextPage"].(bool); okHN && hasNext {
				nextCursor = extract.SanitizePlainMetadataText(jsonScalarToStringCommerce(pi["endCursor"]), 200)
			}
		}
		total := len(edges)
		if tc, okTC := jsonNumberToFloatCommerce(prods["totalCount"]); okTC && int(tc) >= total {
			total = int(tc)
		}
		return buildWave2bListDoc("Saleor", "Saleor Storefront Catalog", origURL, recs, total, nextCursor)
	}

	if prodNode, okProd := dataMap["product"].(map[string]any); okProd && prodNode != nil {
		rec, descMD, vRows, okSingle := parseSaleorNode(prodNode)
		if !okSingle {
			return nil
		}
		return buildWave2bSingleDoc(rec, descMD, vRows, "", nil, nil)
	}
	return nil
}

// FormatPrestaShopQuickviewJSON formats PrestaShop `?action=quickview` JSON responses (`{product:{...}}`).
func FormatPrestaShopQuickviewJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	root, isObj := parsed.(map[string]any)
	if !isObj {
		return nil
	}
	p := root
	if prodObj, okPO := root["product"].(map[string]any); okPO && prodObj != nil {
		p = prodObj
	}
	title := SanitizeCommerceField(jsonScalarToStringCommerce(p["name"]), 400)
	if title == "" {
		return nil
	}
	prodID := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(p["id"]),
		jsonScalarToStringCommerce(p["id_product"]),
	), 120)
	ref := SanitizeCommerceField(jsonScalarToStringCommerce(p["reference"]), 120)
	if prodID == "" && ref == "" && p["price_amount"] == nil {
		return nil
	}
	origin := originFromURLStr(origURL)
	baseU, _ := url.Parse(strings.TrimSpace(origURL))

	var pricePtr, comparePtr *float64
	if pa, okPA := jsonNumberToFloatCommerce(p["price_amount"]); okPA && isFiniteNonNegativeCommerce(pa) {
		pricePtr = &pa
	}
	if rpa, okRPA := jsonNumberToFloatCommerce(p["regular_price_amount"]); okRPA && isFiniteNonNegativeCommerce(rpa) && rpa > 0 {
		if pricePtr == nil {
			pricePtr = &rpa
		} else if rpa > *pricePtr {
			comparePtr = &rpa
		}
	}
	curPtr := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(p["currency"]),
		jsonScalarToStringCommerce(p["currency_iso_code"]),
	))
	var qtyPtr *int
	var availPtr *bool
	if q, okQ := jsonNumberToFloatCommerce(p["quantity"]); okQ && isFiniteNonNegativeCommerce(q) {
		qi := int(q)
		qtyPtr = &qi
	}
	avStr := strings.ToLower(strings.TrimSpace(jsonScalarToStringCommerce(p["availability"])))
	switch avStr {
	case "available":
		availPtr = boolPtrWave2aCommerce(true)
	case "unavailable":
		availPtr = boolPtrWave2aCommerce(false)
	default:
		if qtyPtr != nil {
			availPtr = boolPtrWave2aCommerce(*qtyPtr > 0)
		}
	}
	gtin := ""
	for _, gk := range []string{"ean13", "upc", "isbn", "gtin"} {
		if g := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(p[gk]), 64)); g != "" {
			gtin = g
			break
		}
	}

	var imgs []string
	seenImgs := make(map[string]bool)
	if rawImgs, okIm := p["images"].([]any); okIm {
		for _, rIm := range rawImgs {
			imObj, okIO := rIm.(map[string]any)
			if !okIO {
				continue
			}
			var cand string
			if lg, okLg := imObj["large"].(map[string]any); okLg {
				cand = jsonScalarToStringCommerce(lg["url"])
			}
			if cand == "" {
				if bySize, okBS := imObj["bySize"].(map[string]any); okBS {
					if lg, okLg := bySize["large_default"].(map[string]any); okLg {
						cand = jsonScalarToStringCommerce(lg["url"])
					}
				}
			}
			if cand == "" {
				cand = jsonScalarToStringCommerce(imObj["url"])
			}
			if uStr := resolveSafeSameOriginOrPublicHTTPS(cand, baseU); uStr != "" && !seenImgs[uStr] {
				seenImgs[uStr] = true
				imgs = append(imgs, uStr)
			}
		}
	}

	var featureRows [][]string
	if rawFeats, okF := p["features"].([]any); okF {
		for _, rf := range rawFeats {
			if len(featureRows) >= maxWave2aCommerceRecords {
				break
			}
			fm, okFM := rf.(map[string]any)
			if !okFM {
				continue
			}
			fn := SanitizeCommerceField(jsonScalarToStringCommerce(fm["name"]), 120)
			fv := SanitizeCommerceField(jsonScalarToStringCommerce(fm["value"]), 240)
			if fn != "" && fv != "" {
				featureRows = append(featureRows, []string{fn, fv})
			}
		}
	}

	descMD := htmlToMarkdownCommerce(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(p["description_short"]),
		jsonScalarToStringCommerce(p["description"]),
	), origURL)
	catName := SanitizeCommerceField(jsonScalarToStringCommerce(p["category_name"]), 160)
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(p["manufacturer_name"]), 200)
	prodURL := resolveSafeSameOriginOrPublicHTTPS(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(p["url"]),
		jsonScalarToStringCommerce(p["link"]),
	), baseU)
	if prodURL == "" {
		prodURL = origURL
	}

	v := CatalogVariantRecord{
		VariantID:         firstNonEmptyStrWave2a(prodID, ref, "default"),
		SKU:               strPtrOrNil(ref),
		Barcode:           strPtrOrNil(gtin),
		Title:             strPtrOrNil(title),
		Options:           []string{},
		Price:             pricePtr,
		CompareAt:         comparePtr,
		Currency:          curPtr,
		Available:         availPtr,
		InventoryQuantity: qtyPtr,
	}
	if len(imgs) > 0 {
		v.Image = &imgs[0]
	}
	rec := CatalogRecord{
		Platform:        "prestashop",
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(prodID, ref, title),
		Handle:          firstNonEmptyStrWave2a(ref, prodID),
		URL:             prodURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		ProductType:     strPtrOrNil(catName),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
		Images:          &imgs,
		Options:         []CatalogOption{},
		Variants:        []CatalogVariantRecord{v},
	}
	return buildWave2bSingleDoc(rec, descMD, nil, "Specifications", []string{"Feature", "Value"}, featureRows)
}

// ExtractWave2bCommerceHTML handles HTML extraction for Wave 2B commerce adapters (#6-#15).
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
	case "ecwid":
		res = extractEcwidHTML(rawURL, rawHTML, slice)
	case "big-cartel":
		res = extractBigCartelHTML(rawURL, rawHTML, slice)
	case "wix-stores":
		res = extractWixStoresHTML(rawURL, rawHTML, slice)
	case "square-online":
		res = extractSquareOnlineHTML(rawURL, rawHTML, slice)
	case "spree-solidus":
		res = extractSpreeSolidusHTML(rawURL, rawHTML, slice)
	case "medusa":
		res = extractMedusaHTML(rawURL, rawHTML, slice)
	case "saleor":
		res = extractSaleorHTML(rawURL, rawHTML, slice)
	case "prestashop":
		res = extractPrestaShopHTML(rawURL, rawHTML, slice)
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

func extractEcwidHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "app.ecwid.com/script.js") ||
		strings.Contains(slice, "xProductBrowser") ||
		strings.Contains(slice, "ecwid-product") ||
		strings.Contains(slice, "data-ecwid-") ||
		strings.Contains(slice, "ecwid.com/store/") ||
		strings.Contains(slice, "ecwid-productBrowser-")
	if !hasMarker {
		return nil
	}
	if res := extractGenericCommerceProductHTML(rawURL, rawHTML, "ecwid"); res != nil {
		return res
	}
	doc := extract.ParseHTMLDoc(rawHTML, 512*1024)
	title := SanitizeCommerceField(firstNonEmptyStrWave2a(
		doc.Text(".ecwid-productBrowser-head"),
		doc.Text(".ecwid-productBrowser-details-name"),
		doc.Text("h1"),
	), 300)
	priceText := doc.Text(".ecwid-productBrowser-price-value")
	if title == "" || strings.TrimSpace(priceText) == "" {
		return nil
	}
	pricePtr, curPtr := parseCommercePriceAndCurrency(priceText)
	if curPtr != nil {
		curPtr = normalizeISOCurrency3Commerce(*curPtr)
	}
	if pricePtr == nil {
		return nil
	}
	sku := SanitizeCommerceField(doc.Text(".ecwid-productBrowser-sku"), 120)
	rec := CatalogRecord{
		Platform:  "ecwid",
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
	md := "# " + title + "\n\n- **Price**: " + formatGenericMoneyDisplay(pricePtr, curPtr)
	if sku != "" {
		md += "\n- **SKU**: `" + sku + "`"
	}
	return &PostFetchSiteResult{
		ExtractorID: "ecwid",
		Title:       title,
		Markdown:    md,
		Records:     []CatalogRecord{rec},
	}
}

func extractBigCartelHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	if isExcludedBigCartelHost(rawURL) {
		return nil
	}
	hasMarker := strings.Contains(slice, "Served from Big Cartel Storefront") ||
		strings.Contains(slice, `name="generator" content="Big Cartel"`) ||
		strings.Contains(slice, `name='generator' content='Big Cartel'`) ||
		strings.Contains(slice, "assets.bigcartel.com/product_images/") ||
		strings.Contains(slice, "images.bigcartel.com/")
	if !hasMarker {
		return nil
	}
	return extractGenericCommerceProductHTML(rawURL, rawHTML, "big-cartel")
}

func extractWixStoresHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	const wixStoresAppID = "1380b703-ce81-ff05-f115-39571d94dfcd"
	hasWarmupApp := strings.Contains(rawHTML, wixStoresAppID) && strings.Contains(rawHTML, "wix-warmup-data")
	hasViewerStores := strings.Contains(slice, "wix-viewer-model") &&
		(strings.Contains(slice, "wixstores") || strings.Contains(strings.ToLower(rawURL), "/product-page/"))
	if !hasWarmupApp && !hasViewerStores {
		return nil
	}

	if hasWarmupApp {
		warmupRaw := strings.TrimSpace(extractScriptElementTextByIDWave2b(rawHTML, "wix-warmup-data"))
		if warmupRaw != "" && len(warmupRaw) <= maxWave2aCommerceJSONBytes {
			if parsed, ok := decodeWave2aCommerceJSON(warmupRaw); ok {
				if root, okR := parsed.(map[string]any); okR {
					if apps, okA := root["appsWarmupData"].(map[string]any); okA {
						if appData, okAD := apps[wixStoresAppID].(map[string]any); okAD {
							for _, entry := range appData {
								em, okEM := entry.(map[string]any)
								if !okEM {
									continue
								}
								catObj, okCat := em["catalog"].(map[string]any)
								if !okCat {
									continue
								}
								prod, okP := catObj["product"].(map[string]any)
								if !okP {
									continue
								}
								if res := buildWixStoresWarmupResult(rawURL, rawHTML, prod); res != nil {
									return res
								}
							}
						}
					}
				}
			}
		}
	}

	return extractGenericCommerceProductHTML(rawURL, rawHTML, "wix-stores")
}

func buildWixStoresWarmupResult(rawURL, rawHTML string, prod map[string]any) *PostFetchSiteResult {
	title := SanitizeCommerceField(jsonScalarToStringCommerce(prod["name"]), 400)
	if title == "" {
		return nil
	}
	prodID := SanitizeCommerceField(jsonScalarToStringCommerce(prod["id"]), 120)
	sku := SanitizeCommerceField(jsonScalarToStringCommerce(prod["sku"]), 120)
	descMD := htmlToMarkdownCommerce(jsonScalarToStringCommerce(prod["description"]), rawURL)
	curPtr := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(prod["currency"]))

	var listPricePtr, activePricePtr, comparePtr *float64
	if lp, okLP := jsonNumberToFloatCommerce(prod["price"]); okLP && isFiniteNonNegativeCommerce(lp) {
		listPricePtr = &lp
		activePricePtr = &lp
	}
	if dp, okDP := jsonNumberToFloatCommerce(prod["discountedPrice"]); okDP && isFiniteNonNegativeCommerce(dp) && dp > 0 {
		if listPricePtr != nil && dp < *listPricePtr {
			comparePtr = listPricePtr
		}
		activePricePtr = &dp
	}
	var availPtr *bool
	if b, okB := prod["isInStock"].(bool); okB {
		availPtr = &b
	}

	baseU, _ := url.Parse(strings.TrimSpace(rawURL))
	var imgs []string
	seenImgs := make(map[string]bool)
	if rawMedia, okM := prod["media"].([]any); okM {
		for _, rm := range rawMedia {
			if mm, okMM := rm.(map[string]any); okMM {
				if uStr := resolveSafeSameOriginOrPublicHTTPS(firstNonEmptyStrWave2a(
					jsonScalarToStringCommerce(mm["fullUrl"]),
					jsonScalarToStringCommerce(mm["url"]),
				), baseU); uStr != "" && !seenImgs[uStr] {
					seenImgs[uStr] = true
					imgs = append(imgs, uStr)
				}
			}
		}
	}

	var opts []CatalogOption
	if rawOpts, okO := prod["options"].([]any); okO {
		for _, ro := range rawOpts {
			om, okOM := ro.(map[string]any)
			if !okOM {
				continue
			}
			oname := SanitizeCommerceField(jsonScalarToStringCommerce(om["name"]), 120)
			if oname == "" {
				continue
			}
			var ovals []string
			if choices, okCh := om["choices"].([]any); okCh {
				for _, rc := range choices {
					if cm, okCM := rc.(map[string]any); okCM {
						if v := SanitizeCommerceField(firstNonEmptyStrWave2a(
							jsonScalarToStringCommerce(cm["description"]),
							jsonScalarToStringCommerce(cm["value"]),
						), 120); v != "" {
							ovals = append(ovals, v)
						}
					}
				}
			}
			opts = append(opts, CatalogOption{Name: oname, Values: ovals})
		}
	}

	var variants []CatalogVariantRecord
	var vRows [][]string
	if pItems, okPI := prod["productItems"].([]any); okPI && len(pItems) > 0 {
		for _, rpi := range pItems {
			if len(variants) >= maxWave2aCommerceRecords {
				break
			}
			pm, okPM := rpi.(map[string]any)
			if !okPM {
				continue
			}
			vid := SanitizeCommerceField(jsonScalarToStringCommerce(pm["id"]), 120)
			vsku := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(pm["sku"]), sku), 120)
			vPrice := activePricePtr
			vCompare := comparePtr
			if vp, okVP := jsonNumberToFloatCommerce(pm["price"]); okVP && isFiniteNonNegativeCommerce(vp) {
				vPrice = &vp
			}
			if vcp, okVCP := jsonNumberToFloatCommerce(pm["comparePrice"]); okVCP && isFiniteNonNegativeCommerce(vcp) && vcp > 0 {
				vCompare = &vcp
			}
			vAvail := availPtr
			var vQty *int
			if inv, okInv := pm["inventory"].(map[string]any); okInv {
				if ib, okIB := inv["inStock"].(bool); okIB {
					vAvail = &ib
				}
				if iq, okIQ := jsonNumberToFloatCommerce(inv["quantity"]); okIQ && isFiniteNonNegativeCommerce(iq) {
					qi := int(iq)
					vQty = &qi
				}
			}
			vTitle := title
			if osel, okOS := pm["optionsSelections"].([]any); okOS && len(osel) > 0 {
				var selParts []string
				for _, s := range osel {
					if sv := SanitizeCommerceField(jsonScalarToStringCommerce(s), 80); sv != "" {
						selParts = append(selParts, sv)
					}
				}
				if len(selParts) > 0 {
					vTitle = strings.Join(selParts, " / ")
				}
			}
			variants = append(variants, CatalogVariantRecord{
				VariantID:         firstNonEmptyStrWave2a(vid, vsku, "default"),
				SKU:               strPtrOrNil(vsku),
				Title:             strPtrOrNil(vTitle),
				Options:           []string{},
				Price:             vPrice,
				CompareAt:         vCompare,
				Currency:          curPtr,
				Available:         vAvail,
				InventoryQuantity: vQty,
			})
			availLabel := "-"
			if vAvail != nil {
				if *vAvail {
					availLabel = "In Stock"
				} else {
					availLabel = "Out of Stock"
				}
			}
			vRows = append(vRows, []string{vTitle, "`" + firstNonEmptyStrWave2a(vsku, "-") + "`", formatGenericMoneyDisplay(vPrice, curPtr), availLabel})
		}
	}
	if len(variants) == 0 {
		variants = []CatalogVariantRecord{{
			VariantID: firstNonEmptyStrWave2a(prodID, sku, "default"),
			SKU:       strPtrOrNil(sku),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     activePricePtr,
			CompareAt: comparePtr,
			Currency:  curPtr,
			Available: availPtr,
		}}
	}
	if len(imgs) > 0 {
		variants[0].Image = &imgs[0]
	}

	var brand, gtin string
	if prodLD := firstJSONLDProductCommerce(rawHTML); prodLD != nil {
		brandRaw := prodLD["brand"]
		if bm, okB := brandRaw.(map[string]any); okB {
			brand = SanitizeCommerceField(jsonScalarToStringCommerce(bm["name"]), 200)
		} else {
			brand = SanitizeCommerceField(jsonScalarToStringCommerce(brandRaw), 200)
		}
		for _, gk := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
			if g := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(prodLD[gk]), 64)); g != "" {
				gtin = g
				break
			}
		}
	}
	if gtin != "" {
		variants[0].Barcode = &gtin
	}

	rec := CatalogRecord{
		Platform:        "wix-stores",
		Origin:          originFromURLStr(rawURL),
		ProductID:       firstNonEmptyStrWave2a(prodID, sku, title),
		Handle:          firstNonEmptyStrWave2a(sku, prodID),
		URL:             rawURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
		Images:          &imgs,
		Options:         opts,
		Variants:        variants,
	}
	twinDoc := buildWave2bSingleDoc(rec, descMD, vRows, "", nil, nil)
	return &PostFetchSiteResult{
		ExtractorID: "wix-stores",
		Title:       twinDoc.Title,
		Description: twinDoc.Description,
		Author:      twinDoc.Author,
		Markdown:    twinDoc.Markdown,
		Links:       twinDoc.Links,
		Records:     twinDoc.Records,
	}
}

func extractSquareOnlineHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "square-online-featureflags") ||
		strings.Contains(slice, "cdn3.editmysite.com/app/website/") ||
		strings.Contains(slice, "https://square.online") ||
		(strings.Contains(rawHTML, "__BOOTSTRAP_STATE__") &&
			(strings.Contains(rawHTML, `"storeInfo"`) || strings.Contains(rawHTML, `"squareMerchantId"`) || strings.Contains(rawHTML, `"commerceLinks"`)))
	if !hasMarker {
		return nil
	}
	// Yield Square restaurant / online-menu verticals to #257 square-toast-menu (`square_toast_menu_html`).
	if strings.Contains(rawHTML, `"selectedVertical":"restaurant"`) ||
		strings.Contains(rawHTML, `"selectedVertical": "restaurant"`) ||
		strings.Contains(rawHTML, `"quick-serve-restaurant"`) ||
		strings.Contains(rawHTML, "/shop/online-menu/") ||
		strings.Contains(rawURL, "/shop/online-menu/") ||
		strings.Contains(rawHTML, `"Online Menu"`) {
		return nil
	}
	if res := extractGenericCommerceProductHTML(rawURL, rawHTML, "square-online"); res != nil {
		return res
	}

	loc := reWave2bBootstrapStateStart.FindStringIndex(rawHTML)
	if loc == nil {
		return nil
	}
	tail := rawHTML[loc[1]:]
	brace := strings.IndexByte(tail, '{')
	if brace < 0 || brace > 32 {
		return nil
	}
	rawBoot, _, okBal := extract.ExtractBalancedJSONAt(tail, brace, 512_000)
	if !okBal {
		return nil
	}
	parsed, okJ := decodeWave2aCommerceJSON(rawBoot)
	if !okJ {
		return nil
	}
	boot, okM := parsed.(map[string]any)
	if !okM {
		return nil
	}
	storeInfo, _ := boot["storeInfo"].(map[string]any)
	commerceLinks, _ := boot["commerceLinks"].(map[string]any)
	if storeInfo == nil && commerceLinks == nil {
		return nil
	}

	doc := extract.ParseHTMLDoc(rawHTML, 512*1024)
	ogTitle := SanitizeCommerceField(doc.AttrOf(`meta[property="og:title"]`, "content"), 300)
	ogSite := SanitizeCommerceField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 200)
	ogDesc := SanitizeCommerceField(firstNonEmptyStrWave2a(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 1000)
	rawTitleTag := SanitizeCommerceField(doc.Text("title"), 300)
	if strings.EqualFold(rawTitleTag, "loading") {
		rawTitleTag = ""
	}
	title := firstNonEmptyStrWave2a(ogTitle, rawTitleTag, honestCommerceTitleFromURL(rawURL))
	if title == "" {
		return nil
	}

	var curPtr *string
	var merchantID, storeMode string
	var availPtr *bool
	if storeInfo != nil {
		curPtr = normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(storeInfo["currency"]))
		merchantID = SanitizeCommerceField(jsonScalarToStringCommerce(storeInfo["merchant_id"]), 120)
		storeMode = SanitizeCommerceField(jsonScalarToStringCommerce(storeInfo["store_mode"]), 64)
		if b, okB := storeInfo["accepting_orders"].(bool); okB {
			availPtr = &b
		}
	}

	baseU, _ := url.Parse(strings.TrimSpace(rawURL))
	var imgs []string
	if ogImg := resolveSafeSameOriginOrPublicHTTPS(doc.AttrOf(`meta[property="og:image"]`, "content"), baseU); ogImg != "" {
		imgs = append(imgs, ogImg)
	}

	var catLines []string
	if commerceLinks != nil {
		if cats, okC := commerceLinks["categories"].(map[string]any); okC {
			for _, rc := range cats {
				if len(catLines) >= maxWave2aCommerceRecords {
					break
				}
				cm, okCM := rc.(map[string]any)
				if !okCM {
					continue
				}
				cn := SanitizeCommerceField(jsonScalarToStringCommerce(cm["name"]), 120)
				cl := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(cm["site_link"]), baseU)
				if cn != "" {
					if cl != "" {
						catLines = append(catLines, "- ["+escapeCommerceMarkdownCell(cn)+"]("+cl+")")
					} else {
						catLines = append(catLines, "- "+escapeCommerceMarkdownCell(cn))
					}
				}
			}
		}
	}

	var bullets []string
	if ogSite != "" {
		bullets = append(bullets, "- **Store**: "+ogSite)
	}
	if curPtr != nil {
		bullets = append(bullets, "- **Currency**: `"+*curPtr+"`")
	}
	if storeMode != "" {
		bullets = append(bullets, "- **Store Mode**: "+storeMode)
	}
	if availPtr != nil {
		if *availPtr {
			bullets = append(bullets, "- **Accepting Orders**: Yes")
		} else {
			bullets = append(bullets, "- **Accepting Orders**: No")
		}
	}
	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if ogDesc != "" {
		blocks = append(blocks, "## Description\n\n"+ogDesc)
	}
	if len(catLines) > 0 {
		blocks = append(blocks, "## Store Categories\n\n"+strings.Join(catLines, "\n"))
	}

	rec := CatalogRecord{
		Platform:        "square-online",
		Origin:          originFromURLStr(rawURL),
		ProductID:       firstNonEmptyStrWave2a(merchantID, honestCommerceTitleFromURL(rawURL), title),
		Handle:          honestCommerceTitleFromURL(rawURL),
		URL:             rawURL,
		Title:           title,
		Vendor:          strPtrOrNil(ogSite),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(ogDesc, 600)),
		Images:          &imgs,
		Options:         []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: firstNonEmptyStrWave2a(merchantID, "default"),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Currency:  curPtr,
			Available: availPtr,
		}},
	}
	return &PostFetchSiteResult{
		ExtractorID: "square-online",
		Title:       title,
		Description: SanitizeCommerceField(ogDesc, 260),
		Author:      ogSite,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       imgs,
		Records:     []CatalogRecord{rec},
	}
}

func extractSpreeSolidusHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "spree_") ||
		strings.Contains(slice, `data-hook="product_`) ||
		strings.Contains(slice, `data-hook='product_`) ||
		strings.Contains(slice, "spree-product") ||
		strings.Contains(slice, `data-js="variant-radio"`) ||
		strings.Contains(slice, `data-js='variant-radio'`) ||
		strings.Contains(slice, "Solidus") ||
		strings.Contains(slice, "spreecommerce")
	if !hasMarker {
		return nil
	}
	return extractGenericCommerceProductHTML(rawURL, rawHTML, "spree-solidus")
}

func extractMedusaHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "_medusa_") ||
		strings.Contains(slice, "medusajs") ||
		(strings.Contains(rawHTML, "prod_01") && strings.Contains(rawHTML, "variant_01")) ||
		(strings.Contains(rawHTML, `data-testid="product-title"`) && (strings.Contains(rawHTML, `\"variants\":`) || strings.Contains(rawHTML, `\"handle\":`))) ||
		(strings.Contains(rawHTML, `data-testid='product-title'`) && strings.Contains(rawHTML, `\"variants\":`))
	if !hasMarker {
		return nil
	}
	if res := extractGenericCommerceProductHTML(rawURL, rawHTML, "medusa"); res != nil {
		return res
	}

	doc := extract.ParseHTMLDoc(rawHTML, 512*1024)
	rscTitle := ""
	if strings.Contains(rawHTML, `title":`) || strings.Contains(rawHTML, `title\":`) {
		if m := reWave2bMedusaRSCTitle.FindStringSubmatch(rawHTML); len(m) == 2 {
			rscTitle = SanitizeCommerceField(m[1], 300)
		}
	}
	rscHandle := ""
	if strings.Contains(rawHTML, `handle":`) || strings.Contains(rawHTML, `handle\":`) {
		if m := reWave2bMedusaRSCHandle.FindStringSubmatch(rawHTML); len(m) == 2 {
			rscHandle = SanitizeCommerceField(m[1], 160)
		}
	}
	rscSKU := ""
	if strings.Contains(rawHTML, `sku":`) || strings.Contains(rawHTML, `sku\":`) {
		if m := reWave2bMedusaRSCSKU.FindStringSubmatch(rawHTML); len(m) == 2 {
			rscSKU = SanitizeCommerceField(m[1], 120)
		}
	}
	rscBarcode := ""
	if strings.Contains(rawHTML, `barcode":`) || strings.Contains(rawHTML, `barcode\":`) {
		if m := reWave2bMedusaRSCBarcode.FindStringSubmatch(rawHTML); len(m) == 2 {
			rscBarcode = extract.NormalizeStrictGTIN(m[1])
		}
	}
	var curPtr *string
	if strings.Contains(rawHTML, `currency_code":`) || strings.Contains(rawHTML, `currency_code\":`) {
		if m := reWave2bMedusaRSCCurrency.FindStringSubmatch(rawHTML); len(m) == 2 {
			curPtr = normalizeISOCurrency3Commerce(m[1])
		}
	}
	var pricePtr *float64
	curStr := ""
	if curPtr != nil {
		curStr = *curPtr
	}
	if strings.Contains(rawHTML, `calculated_amount`) {
		if m := reWave2bMedusaRSCCalculatedAmount.FindStringSubmatch(rawHTML); len(m) == 2 {
			if amt, err := strconv.ParseFloat(m[1], 64); err == nil && isFiniteNonNegativeCommerce(amt) {
				if norm, okN := FormatMedusaPriceAmountGo(amt, curStr, false); okN {
					pricePtr = &norm
				}
			}
		}
	}
	if pricePtr == nil && (strings.Contains(rawHTML, `amount":`) || strings.Contains(rawHTML, `amount\":`)) {
		if m := reWave2bMedusaRSCAmount.FindStringSubmatch(rawHTML); len(m) == 2 {
			if amt, err := strconv.ParseFloat(m[1], 64); err == nil && isFiniteNonNegativeCommerce(amt) {
				isMinor := !strings.Contains(m[1], ".")
				if norm, okN := FormatMedusaPriceAmountGo(amt, curStr, isMinor); okN {
					pricePtr = &norm
				}
			}
		}
	}
	var imgs []string
	if strings.Contains(rawHTML, `thumbnail":`) || strings.Contains(rawHTML, `thumbnail\":`) {
		if m := reWave2bMedusaRSCThumb.FindStringSubmatch(rawHTML); len(m) == 2 {
			if safeIm := resolveSafeSameOriginOrPublicHTTPS(m[1], nil); safeIm != "" {
				imgs = append(imgs, safeIm)
			}
		}
	}

	domTitle := SanitizeCommerceField(firstNonEmptyStrWave2a(
		doc.Text(`[data-testid="product-title"]`),
		doc.Text("h1"),
		rscTitle,
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		honestCommerceTitleFromURL(rawURL),
	), 300)
	domDesc := SanitizeCommerceField(firstNonEmptyStrWave2a(
		doc.Text(`[data-testid="product-description"]`),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 1000)

	if domTitle == "" || (rscHandle == "" && rscSKU == "" && pricePtr == nil && doc.First(`[data-testid="product-title"]`) == nil) {
		return nil
	}

	var bullets []string
	if rscHandle != "" {
		bullets = append(bullets, "- **Handle**: `"+rscHandle+"`")
	}
	if rscSKU != "" {
		bullets = append(bullets, "- **SKU**: `"+rscSKU+"`")
	}
	if rscBarcode != "" {
		bullets = append(bullets, "- **GTIN**: `"+rscBarcode+"`")
	}
	if pricePtr != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(pricePtr, curPtr))
	}
	blocks := []string{"# " + domTitle}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if domDesc != "" {
		blocks = append(blocks, "## Description\n\n"+domDesc)
	}
	rec := CatalogRecord{
		Platform:        "medusa",
		Origin:          originFromURLStr(rawURL),
		ProductID:       firstNonEmptyStrWave2a(rscSKU, rscHandle, domTitle),
		Handle:          firstNonEmptyStrWave2a(rscHandle, rscSKU),
		URL:             rawURL,
		Title:           domTitle,
		DescriptionText: strPtrOrNil(SanitizeCommerceField(domDesc, 600)),
		Images:          &imgs,
		Options:         []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: firstNonEmptyStrWave2a(rscSKU, rscHandle, "default"),
			SKU:       strPtrOrNil(rscSKU),
			Barcode:   strPtrOrNil(rscBarcode),
			Title:     strPtrOrNil(domTitle),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
		}},
	}
	return &PostFetchSiteResult{
		ExtractorID: "medusa",
		Title:       domTitle,
		Description: SanitizeCommerceField(domDesc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       imgs,
		Records:     []CatalogRecord{rec},
	}
}

func extractSaleorHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "saleor.cloud") ||
		strings.Contains(slice, "saleor-storefront") ||
		strings.Contains(slice, "@saleor/") ||
		(strings.Contains(strings.ToLower(rawURL), "saleor.") &&
			(strings.Contains(slice, "application/ld+json") || strings.Contains(slice, "itemscope")))
	if !hasMarker {
		return nil
	}
	return extractGenericCommerceProductHTML(rawURL, rawHTML, "saleor")
}

func extractPrestaShopHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasDataProd := strings.Contains(rawHTML, "id_product") &&
		containsFoldASCII(rawHTML, "data-product") &&
		reWave2bPrestaShopDataProd.MatchString(rawHTML)
	hasMarker := strings.Contains(slice, "var prestashop") ||
		strings.Contains(slice, "prestashop.urls") ||
		strings.Contains(slice, `content="PrestaShop`) ||
		strings.Contains(slice, `content='PrestaShop`) ||
		hasDataProd
	if !hasMarker {
		return nil
	}

	var dataProd map[string]any
	if hasDataProd || (containsFoldASCII(rawHTML, "data-product") && reWave2bPrestaShopDataProd.MatchString(rawHTML)) {
		doc := extract.ParseHTMLDoc(rawHTML, 512*1024)
		for _, sel := range []string{"#product-details[data-product]", "[data-product]"} {
			rawAttr := strings.TrimSpace(doc.AttrOf(sel, "data-product"))
			if rawAttr == "" {
				continue
			}
			if parsed, ok := decodeWave2aCommerceJSON(html.UnescapeString(rawAttr)); ok {
				if pm, okM := parsed.(map[string]any); okM {
					dataProd = pm
					break
				}
			}
		}
	}

	res := extractGenericCommerceProductHTML(rawURL, rawHTML, "prestashop")
	if res == nil && dataProd != nil {
		b, err := json.Marshal(map[string]any{"product": dataProd})
		if err == nil {
			if qv := FormatPrestaShopQuickviewJSON(string(b), rawURL); qv != nil {
				return &PostFetchSiteResult{
					ExtractorID: "prestashop",
					Title:       qv.Title,
					Description: qv.Description,
					Author:      qv.Author,
					Markdown:    qv.Markdown,
					Links:       qv.Links,
					Records:     qv.Records,
				}
			}
		}
		return nil
	}
	if res == nil {
		return nil
	}

	// Enrich JSON-LD/Microdata result with PrestaShop data-product features & reference/regular price if present.
	if dataProd != nil {
		if rawFeats, okF := dataProd["features"].([]any); okF && len(rawFeats) > 0 {
			var fRows [][]string
			for _, rf := range rawFeats {
				if len(fRows) >= maxWave2aCommerceRecords {
					break
				}
				if fm, okFM := rf.(map[string]any); okFM {
					fn := SanitizeCommerceField(jsonScalarToStringCommerce(fm["name"]), 120)
					fv := SanitizeCommerceField(jsonScalarToStringCommerce(fm["value"]), 240)
					if fn != "" && fv != "" {
						fRows = append(fRows, []string{fn, fv})
					}
				}
			}
			if len(fRows) > 0 {
				res.Markdown += "\n\n## Specifications\n\n" + formatCommerceGFMTable([]string{"Feature", "Value"}, fRows)
			}
		}
		if len(res.Records) > 0 && len(res.Records[0].Variants) > 0 {
			if ref := SanitizeCommerceField(jsonScalarToStringCommerce(dataProd["reference"]), 120); ref != "" && res.Records[0].Variants[0].SKU == nil {
				res.Records[0].Variants[0].SKU = &ref
			}
			if rpa, okRPA := jsonNumberToFloatCommerce(dataProd["regular_price_amount"]); okRPA && isFiniteNonNegativeCommerce(rpa) && rpa > 0 {
				if res.Records[0].Variants[0].Price != nil && rpa > *res.Records[0].Variants[0].Price {
					res.Records[0].Variants[0].CompareAt = &rpa
				}
			}
		}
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
