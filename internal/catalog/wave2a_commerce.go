package catalog

import (
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	maxWave2aCommerceJSONBytes = 4 * 1024 * 1024
	maxWave2aCommerceRecords   = 25
)

func normalizeISOCurrency3Commerce(raw string) *string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if len(c) != 3 {
		return nil
	}
	for i := 0; i < 3; i++ {
		if c[i] < 'A' || c[i] > 'Z' {
			return nil
		}
	}
	return &c
}

func isFiniteNonNegativeCommerce(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func intPtrWave2aCommerce(n int) *int {
	v := n
	return &v
}

func boolPtrWave2aCommerce(b bool) *bool {
	v := b
	return &v
}

func honestCommerceTitleFromURL(rawURL string) string {
	return extract.ExtractSlugTitleFromURL(rawURL)
}

func unwrapOracleAttrScalar(v any) string {
	if arr, ok := v.([]any); ok {
		for _, el := range arr {
			if s := jsonScalarToStringCommerce(el); strings.TrimSpace(s) != "" {
				return s
			}
		}
		return ""
	}
	return jsonScalarToStringCommerce(v)
}

func unwrapOracleAttrFloat(v any) (float64, bool) {
	if arr, ok := v.([]any); ok {
		for _, el := range arr {
			if f, okF := jsonNumberToFloatCommerce(el); okF && isFiniteNonNegativeCommerce(f) {
				return f, true
			}
		}
		return 0, false
	}
	if f, okF := jsonNumberToFloatCommerce(v); okF && isFiniteNonNegativeCommerce(f) {
		return f, true
	}
	return 0, false
}

func firstPositiveOraclePriceMap(v any) (float64, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return 0, false
	}
	if f, okF := jsonNumberToFloatCommerce(m["defaultPriceGroup"]); okF && isFiniteNonNegativeCommerce(f) && f > 0 {
		return f, true
	}
	for _, val := range m {
		if f, okF := jsonNumberToFloatCommerce(val); okF && isFiniteNonNegativeCommerce(f) && f > 0 {
			return f, true
		}
	}
	return 0, false
}

func selectBestVTEXSeller(sellers []any) (pricePtr, listPtr *float64, availPtr *bool, qtyPtr *int, curPtr *string) {
	type vtexSellerParsed struct {
		price *float64
		list  *float64
		avail *bool
		qty   *int
		cur   *string
	}
	parseSeller := func(s map[string]any) (vtexSellerParsed, bool) {
		offer, okOf := s["commertialOffer"].(map[string]any)
		if !okOf {
			return vtexSellerParsed{}, false
		}
		var out vtexSellerParsed
		if p, okP := jsonNumberToFloatCommerce(offer["Price"]); okP && isFiniteNonNegativeCommerce(p) {
			out.price = &p
		}
		if lp, okLP := jsonNumberToFloatCommerce(offer["ListPrice"]); okLP && isFiniteNonNegativeCommerce(lp) && lp > 0 {
			out.list = &lp
		}
		if q, okQ := jsonNumberToFloatCommerce(offer["AvailableQuantity"]); okQ && isFiniteNonNegativeCommerce(q) {
			qi := int(q)
			out.qty = &qi
			av := qi > 0
			out.avail = &av
		} else if b, okB := offer["IsAvailable"].(bool); okB {
			out.avail = &b
		}
		if c := normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(offer["Currency"])); c != nil {
			out.cur = c
		}
		return out, true
	}

	var bestAvail *vtexSellerParsed
	var bestPriced *vtexSellerParsed
	var firstParsed *vtexSellerParsed
	for _, rawS := range sellers {
		sm, okSM := rawS.(map[string]any)
		if !okSM {
			continue
		}
		parsed, okP := parseSeller(sm)
		if !okP {
			continue
		}
		if firstParsed == nil {
			cp := parsed
			firstParsed = &cp
		}
		hasPosPrice := parsed.price != nil && *parsed.price > 0
		isAvail := parsed.avail != nil && *parsed.avail
		if isAvail && hasPosPrice && bestAvail == nil {
			cp := parsed
			bestAvail = &cp
			break
		}
		if hasPosPrice && bestPriced == nil {
			cp := parsed
			bestPriced = &cp
		}
	}
	chosen := bestAvail
	if chosen == nil {
		chosen = bestPriced
	}
	if chosen == nil {
		chosen = firstParsed
	}
	if chosen == nil {
		return nil, nil, nil, nil, nil
	}
	return chosen.price, chosen.list, chosen.avail, chosen.qty, chosen.cur
}

func htmlToMarkdownCommerce(rawHTML, baseURL string) string {
	trimmed := strings.TrimSpace(rawHTML)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "<") {
		return SanitizeCommerceField(trimmed, 4000)
	}
	ext := extract.ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", extract.FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: false,
		IncludeImages:   true,
		IsFragment:      true,
	})
	md := strings.TrimSpace(ext.Markdown)
	if md != "" {
		return md
	}
	return SanitizeCommerceField(trimmed, 4000)
}

func escapeCommerceMarkdownCell(s string) string {
	clean := SanitizeCommerceField(s, 240)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	return strings.TrimSpace(clean)
}

func formatCommerceGFMTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("| ")
	for i, h := range headers {
		if i > 0 {
			sb.WriteString(" | ")
		}
		sb.WriteString(escapeCommerceMarkdownCell(h))
	}
	sb.WriteString(" |\n|")
	for range headers {
		sb.WriteString(" --- |")
	}
	sb.WriteByte('\n')
	for _, r := range rows {
		sb.WriteString("| ")
		for i := range headers {
			if i > 0 {
				sb.WriteString(" | ")
			}
			cell := ""
			if i < len(r) {
				cell = escapeCommerceMarkdownCell(r[i])
			}
			if cell == "" {
				cell = "-"
			}
			sb.WriteString(cell)
		}
		sb.WriteString(" |\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func originFromURLStr(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func decodeWave2aCommerceJSON(rawJSON string) (any, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawJSON, "\uFEFF"))
	if trimmed == "" || len(trimmed) > maxWave2aCommerceJSONBytes {
		return nil, false
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
		return nil, false
	}
	return parsed, true
}

func firstNonEmptyStrWave2a(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// FormatWave2aCommerceMode dispatches Wave 2A commerce twin modes for Go WASM & declarative manifests.
func FormatWave2aCommerceMode(mode, rawJSON, origURL string) *TwinFormattedDoc {
	switch mode {
	case "vtex_product":
		return FormatVTEXProductJSON(rawJSON, origURL)
	case "sap_occ_product":
		return FormatSAPOCCProductJSON(rawJSON, origURL)
	case "oracle_commerce_product":
		return FormatOracleCommerceProductJSON(rawJSON, origURL)
	case "hcl_wcs_product":
		return FormatHCLWCSProductJSON(rawJSON, origURL)
	case "lightspeed_ecom_json":
		return FormatLightspeedEcomJSON(rawJSON, origURL)
	default:
		return FormatWave2bCommerceMode(mode, rawJSON, origURL)
	}
}

// FormatVTEXProductJSON formats VTEX `/api/catalog_system/pub/products/search` or `/variations/{id}` JSON.
func FormatVTEXProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	var prodObj map[string]any
	switch v := parsed.(type) {
	case []any:
		if len(v) == 0 {
			return nil
		}
		if m, okM := v[0].(map[string]any); okM {
			prodObj = m
		}
	case map[string]any:
		prodObj = v
	}
	if prodObj == nil {
		return nil
	}

	origin := originFromURLStr(origURL)
	title := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prodObj["productName"]),
		jsonScalarToStringCommerce(prodObj["name"]),
		jsonScalarToStringCommerce(prodObj["productTitle"]),
	), 400)
	if title == "" {
		// Handle VTEX `/api/catalog_system/pub/products/variations/<id>` shape
		if skus, okSkus := prodObj["skus"].([]any); okSkus && len(skus) > 0 {
			return formatVTEXVariationsPayload(prodObj, skus, origURL, origin)
		}
		return nil
	}

	prodID := SanitizeCommerceField(jsonScalarToStringCommerce(prodObj["productId"]), 120)
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(prodObj["brand"]), 200)
	descRaw := firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prodObj["description"]),
		jsonScalarToStringCommerce(prodObj["metaTagDescription"]),
	)
	descMD := htmlToMarkdownCommerce(descRaw, origURL)
	prodURL := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(prodObj["link"]), nil)
	if prodURL == "" {
		prodURL = origURL
	}

	var variants []CatalogVariantRecord
	var tableRows [][]string
	var imgs []string
	seenImgs := make(map[string]bool)
	prodCur := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prodObj["currency"]),
		jsonScalarToStringCommerce(prodObj["currencyCode"]),
	))
	totalItems := 0
	truncatedVariants := false

	if items, okItems := prodObj["items"].([]any); okItems {
		totalItems = len(items)
		for _, rawIt := range items {
			if len(variants) >= maxWave2aCommerceRecords {
				truncatedVariants = true
				break
			}
			it, okIt := rawIt.(map[string]any)
			if !okIt {
				continue
			}
			itemID := SanitizeCommerceField(jsonScalarToStringCommerce(it["itemId"]), 120)
			itemName := SanitizeCommerceField(firstNonEmptyStrWave2a(
				jsonScalarToStringCommerce(it["nameComplete"]),
				jsonScalarToStringCommerce(it["name"]),
				title,
			), 240)
			ean := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(it["ean"]), 64))

			if rawImgs, okIm := it["images"].([]any); okIm {
				for _, rIm := range rawImgs {
					if imObj, okImO := rIm.(map[string]any); okImO {
						if uStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(imObj["imageUrl"]), nil); uStr != "" && !seenImgs[uStr] {
							seenImgs[uStr] = true
							imgs = append(imgs, uStr)
						}
					}
				}
			}

			var pricePtr, listPtr *float64
			var availPtr *bool
			var qtyPtr *int
			var curPtr *string
			if sellers, okS := it["sellers"].([]any); okS && len(sellers) > 0 {
				pricePtr, listPtr, availPtr, qtyPtr, curPtr = selectBestVTEXSeller(sellers)
			}
			if curPtr == nil && pricePtr != nil {
				curPtr = prodCur
			}
			skuVal := itemID
			if skuVal == "" {
				skuVal = prodID
			}
			variants = append(variants, CatalogVariantRecord{
				VariantID:         itemID,
				SKU:               strPtrOrNil(skuVal),
				Barcode:           strPtrOrNil(ean),
				Title:             strPtrOrNil(itemName),
				Options:           []string{},
				Price:             pricePtr,
				CompareAt:         listPtr,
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
			tableRows = append(tableRows, []string{
				itemName,
				"`" + firstNonEmptyStrWave2a(skuVal, "-") + "`",
				formatGenericMoneyDisplay(pricePtr, curPtr),
				availLabel,
			})
		}
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if prodID != "" {
		bullets = append(bullets, "- **Product ID**: `"+prodID+"`")
	}
	if len(variants) > 0 && variants[0].SKU != nil {
		bullets = append(bullets, "- **SKU**: `"+*variants[0].SKU+"`")
	}
	if len(variants) > 0 && variants[0].Barcode != nil {
		bullets = append(bullets, "- **GTIN**: `"+*variants[0].Barcode+"`")
	}
	if len(variants) > 0 && variants[0].Price != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(variants[0].Price, variants[0].Currency))
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(tableRows) > 0 {
		blocks = append(blocks, "## Variants & SKUs\n\n"+formatCommerceGFMTable([]string{"Variant", "SKU", "Price", "Availability"}, tableRows))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}

	compactDesc := SanitizeCommerceField(descMD, 600)
	rec := CatalogRecord{
		Platform:        "vtex",
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(prodID, title),
		Handle:          firstNonEmptyStrWave2a(jsonScalarToStringCommerce(prodObj["linkText"]), prodID),
		URL:             prodURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(compactDesc),
		Images:          &imgs,
		Options:         []CatalogOption{},
		Variants:        variants,
	}
	outDoc := &TwinFormattedDoc{
		Title:       title,
		Description: SanitizeCommerceField(descMD, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       imgs,
		Records:     []CatalogRecord{rec},
	}
	if truncatedVariants {
		outDoc.Truncated = boolPtrWave2aCommerce(true)
		outDoc.Total = intPtrWave2aCommerce(totalItems)
		outDoc.Returned = intPtrWave2aCommerce(len(variants))
	}
	return outDoc
}

func formatVTEXVariationsPayload(prodObj map[string]any, skus []any, origURL, origin string) *TwinFormattedDoc {
	prodID := SanitizeCommerceField(jsonScalarToStringCommerce(prodObj["productId"]), 120)
	title := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prodObj["name"]),
		jsonScalarToStringCommerce(prodObj["productName"]),
		prodID,
		honestCommerceTitleFromURL(origURL),
	), 400)
	if title == "" {
		return nil
	}
	curProd := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prodObj["currency"]),
		jsonScalarToStringCommerce(prodObj["currencyCode"]),
	))
	var variants []CatalogVariantRecord
	var rows [][]string
	truncated := false
	for _, r := range skus {
		if len(variants) >= maxWave2aCommerceRecords {
			truncated = true
			break
		}
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		skuID := SanitizeCommerceField(jsonScalarToStringCommerce(m["sku"]), 120)
		name := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(m["skuname"]), skuID), 240)
		var pricePtr *float64
		var curPtr *string
		if p, okP := jsonNumberToFloatCommerce(m["bestPrice"]); okP && isFiniteNonNegativeCommerce(p) {
			val := p / 100.0
			pricePtr = &val
			curPtr = curProd
		}
		var availPtr *bool
		if av, okAv := m["available"].(bool); okAv {
			availPtr = &av
		}
		variants = append(variants, CatalogVariantRecord{
			VariantID: skuID,
			SKU:       strPtrOrNil(skuID),
			Title:     strPtrOrNil(name),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
			Available: availPtr,
		})
		rows = append(rows, []string{name, "`" + skuID + "`", formatGenericMoneyDisplay(pricePtr, curPtr)})
	}
	md := "# " + title + "\n\n" + formatCommerceGFMTable([]string{"SKU Name", "SKU", "Price"}, rows)
	rec := CatalogRecord{
		Platform:  "vtex",
		Origin:    origin,
		ProductID: prodID,
		URL:       origURL,
		Title:     title,
		Options:   []CatalogOption{},
		Variants:  variants,
	}
	out := &TwinFormattedDoc{Title: title, Markdown: md, Records: []CatalogRecord{rec}}
	if truncated {
		out.Truncated = boolPtrWave2aCommerce(true)
		out.Total = intPtrWave2aCommerce(len(skus))
		out.Returned = intPtrWave2aCommerce(len(variants))
	}
	return out
}

// FormatSAPOCCProductJSON formats SAP Commerce Cloud OCC v2 product or search JSON.
func FormatSAPOCCProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj {
		return nil
	}
	origin := originFromURLStr(origURL)

	// Search endpoint (`/occ/v2/{site}/products/search`)
	if prods, okProds := obj["products"].([]any); okProds {
		var rows [][]string
		var recs []CatalogRecord
		truncated := false
		totalCount := len(prods)
		if pag, okPag := obj["pagination"].(map[string]any); okPag {
			if tr, okTR := jsonNumberToFloatCommerce(pag["totalResults"]); okTR && isFiniteNonNegativeCommerce(tr) {
				totalCount = int(tr)
			}
		}
		for _, rp := range prods {
			if len(rows) >= maxWave2aCommerceRecords {
				truncated = true
				break
			}
			po, okP := rp.(map[string]any)
			if !okP {
				continue
			}
			name := SanitizeCommerceField(jsonScalarToStringCommerce(po["name"]), 240)
			code := SanitizeCommerceField(jsonScalarToStringCommerce(po["code"]), 120)
			if name == "" && code == "" {
				continue
			}
			var pricePtr *float64
			var curPtr *string
			if pObj, okPr := po["price"].(map[string]any); okPr {
				if v, okV := jsonNumberToFloatCommerce(pObj["value"]); okV && isFiniteNonNegativeCommerce(v) {
					pricePtr = &v
				}
				curPtr = normalizeISOCurrency3Commerce(SanitizeCommerceField(jsonScalarToStringCommerce(pObj["currencyIso"]), 8))
			}
			rows = append(rows, []string{firstNonEmptyStrWave2a(name, code), "`" + code + "`", formatGenericMoneyDisplay(pricePtr, curPtr)})
			recs = append(recs, CatalogRecord{
				Platform:  "sap-commerce-occ",
				Origin:    origin,
				ProductID: code,
				URL:       origURL,
				Title:     firstNonEmptyStrWave2a(name, code),
				Options:   []CatalogOption{},
				Variants: []CatalogVariantRecord{{
					VariantID: code,
					SKU:       strPtrOrNil(code),
					Title:     strPtrOrNil(name),
					Options:   []string{},
					Price:     pricePtr,
					Currency:  curPtr,
				}},
			})
		}
		if len(recs) == 0 {
			return nil
		}
		title := SanitizeCommerceField(firstNonEmptyStrWave2a(
			jsonScalarToStringCommerce(obj["freeTextSearch"]),
			honestCommerceTitleFromURL(origURL),
			recs[0].Title,
		), 240)
		md := "# " + title + "\n\n" + formatCommerceGFMTable([]string{"Product", "Code", "Price"}, rows)
		outDoc := &TwinFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
			Total:    intPtrWave2aCommerce(totalCount),
			Returned: intPtrWave2aCommerce(len(recs)),
		}
		if truncated || totalCount > len(recs) {
			outDoc.Truncated = boolPtrWave2aCommerce(true)
			outDoc.Pagination = &PaginationInfo{
				Page:     1,
				Returned: len(recs),
				Limit:    maxWave2aCommerceRecords,
				HasMore:  true,
			}
		}
		return outDoc
	}

	code := SanitizeCommerceField(jsonScalarToStringCommerce(obj["code"]), 120)
	name := SanitizeCommerceField(jsonScalarToStringCommerce(obj["name"]), 400)
	if name == "" && code == "" {
		return nil
	}
	title := firstNonEmptyStrWave2a(name, code)
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(obj["manufacturer"]), 200)
	descRaw := firstNonEmptyStrWave2a(jsonScalarToStringCommerce(obj["description"]), jsonScalarToStringCommerce(obj["summary"]))
	descMD := htmlToMarkdownCommerce(descRaw, origURL)

	var pricePtr *float64
	var curPtr *string
	if pObj, okPr := obj["price"].(map[string]any); okPr {
		if v, okV := jsonNumberToFloatCommerce(pObj["value"]); okV && isFiniteNonNegativeCommerce(v) {
			pricePtr = &v
		}
		curPtr = normalizeISOCurrency3Commerce(SanitizeCommerceField(jsonScalarToStringCommerce(pObj["currencyIso"]), 8))
	}
	var availPtr *bool
	stockStatus := ""
	if stObj, okSt := obj["stock"].(map[string]any); okSt {
		stockStatus = SanitizeCommerceField(jsonScalarToStringCommerce(stObj["stockLevelStatus"]), 64)
		low := strings.ToLower(stockStatus)
		if strings.Contains(low, "instock") || strings.Contains(low, "lowstock") {
			t := true
			availPtr = &t
		} else if strings.Contains(low, "outofstock") {
			f := false
			availPtr = &f
		}
	}

	var specRows [][]string
	if clsArr, okCls := obj["classifications"].([]any); okCls {
		for _, rc := range clsArr {
			cm, okCM := rc.(map[string]any)
			if !okCM {
				continue
			}
			if feats, okF := cm["features"].([]any); okF {
				for _, rf := range feats {
					fm, okFM := rf.(map[string]any)
					if !okFM {
						continue
					}
					fn := SanitizeCommerceField(jsonScalarToStringCommerce(fm["name"]), 120)
					var vals []string
					if fvArr, okFV := fm["featureValues"].([]any); okFV {
						for _, rfv := range fvArr {
							if fvm, okFVM := rfv.(map[string]any); okFVM {
								if val := SanitizeCommerceField(jsonScalarToStringCommerce(fvm["value"]), 120); val != "" {
									vals = append(vals, val)
								}
							}
						}
					}
					if fn != "" && len(vals) > 0 {
						specRows = append(specRows, []string{fn, strings.Join(vals, ", ")})
					}
				}
			}
		}
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Manufacturer**: "+brand)
	}
	if code != "" {
		bullets = append(bullets, "- **SKU / Code**: `"+code+"`")
	}
	if pricePtr != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(pricePtr, curPtr))
	}
	if stockStatus != "" {
		bullets = append(bullets, "- **Stock**: "+stockStatus)
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatCommerceGFMTable([]string{"Feature", "Value"}, specRows))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}

	rec := CatalogRecord{
		Platform:        "sap-commerce-occ",
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(code, title),
		Handle:          code,
		URL:             origURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
		Options:         []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: code,
			SKU:       strPtrOrNil(code),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
			Available: availPtr,
		}},
	}
	return &TwinFormattedDoc{
		Title:       title,
		Description: SanitizeCommerceField(descMD, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []CatalogRecord{rec},
	}
}

// FormatOracleCommerceProductJSON formats Oracle Commerce Cloud `/ccstore/v1/products/{id}` or `/ccstore/v1/search`.
func FormatOracleCommerceProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj {
		return nil
	}
	origin := originFromURLStr(origURL)

	var recsArr []any
	totalNumRecs := 0
	if rl, okRL := obj["resultsList"].(map[string]any); okRL {
		if arr, okRecs := rl["records"].([]any); okRecs && len(arr) > 0 {
			recsArr = arr
			totalNumRecs = len(recsArr)
			if tn, okTN := jsonNumberToFloatCommerce(rl["totalNumRecs"]); okTN && isFiniteNonNegativeCommerce(tn) {
				totalNumRecs = int(tn)
			}
		}
	} else if arr, okRecs := obj["records"].([]any); okRecs && len(arr) > 0 {
		recsArr = arr
		totalNumRecs = len(recsArr)
		if tn, okTN := jsonNumberToFloatCommerce(obj["totalNumRecs"]); okTN && isFiniteNonNegativeCommerce(tn) {
			totalNumRecs = int(tn)
		}
	}
	if len(recsArr) > 0 {
		{
			var rows [][]string
			var recs []CatalogRecord
			truncated := false
			for _, rr := range recsArr {
				if len(rows) >= maxWave2aCommerceRecords {
					truncated = true
					break
				}
				rm, okRM := rr.(map[string]any)
				if !okRM {
					continue
				}
				attrs, _ := rm["attributes"].(map[string]any)
				if attrs == nil {
					attrs = rm
				}
				var nestedAttrs map[string]any
				if nestedRecs, okNR := rm["records"].([]any); okNR && len(nestedRecs) > 0 {
					if nr0, okNR0 := nestedRecs[0].(map[string]any); okNR0 {
						nestedAttrs, _ = nr0["attributes"].(map[string]any)
					}
				}
				pickAttrStr := func(keys ...string) string {
					for _, k := range keys {
						if s := unwrapOracleAttrScalar(attrs[k]); strings.TrimSpace(s) != "" {
							return s
						}
					}
					if nestedAttrs != nil {
						for _, k := range keys {
							if s := unwrapOracleAttrScalar(nestedAttrs[k]); strings.TrimSpace(s) != "" {
								return s
							}
						}
					}
					return ""
				}
				pickAttrFloat := func(keys ...string) *float64 {
					for _, k := range keys {
						if f, okF := unwrapOracleAttrFloat(attrs[k]); okF {
							return &f
						}
					}
					if nestedAttrs != nil {
						for _, k := range keys {
							if f, okF := unwrapOracleAttrFloat(nestedAttrs[k]); okF {
								return &f
							}
						}
					}
					return nil
				}
				name := SanitizeCommerceField(pickAttrStr("product.displayName", "displayName", "sku.displayName"), 240)
				pid := SanitizeCommerceField(pickAttrStr("product.repositoryId", "product.id", "id", "record.id"), 120)
				if name == "" && pid == "" {
					continue
				}
				pPtr := pickAttrFloat("sku.activePrice", "sku.minActivePrice", "product.listPrice", "sku.listPrice", "listPrice")
				if pPtr == nil {
					if lpM, okLPM := firstPositiveOraclePriceMap(attrs["listPrices"]); okLPM {
						pPtr = &lpM
					} else if nestedAttrs != nil {
						if lpM2, okLPM2 := firstPositiveOraclePriceMap(nestedAttrs["listPrices"]); okLPM2 {
							pPtr = &lpM2
						}
					}
				}
				brandAttr := SanitizeCommerceField(pickAttrStr("product.brand", "brand"), 120)
				rows = append(rows, []string{firstNonEmptyStrWave2a(name, pid), "`" + pid + "`", formatGenericMoneyDisplay(pPtr, nil)})
				recs = append(recs, CatalogRecord{
					Platform:  "oracle-commerce",
					Origin:    origin,
					ProductID: pid,
					URL:       origURL,
					Title:     firstNonEmptyStrWave2a(name, pid),
					Vendor:    strPtrOrNil(brandAttr),
					Options:   []CatalogOption{},
					Variants:  []CatalogVariantRecord{{VariantID: pid, SKU: strPtrOrNil(pid), Title: strPtrOrNil(name), Options: []string{}, Price: pPtr}},
				})
			}
			if len(recs) > 0 {
				title := SanitizeCommerceField(firstNonEmptyStrWave2a(
					recs[0].Title,
					honestCommerceTitleFromURL(origURL),
				), 240)
				outDoc := &TwinFormattedDoc{
					Title:    title,
					Markdown: "# " + title + "\n\n" + formatCommerceGFMTable([]string{"Product", "ID", "Price"}, rows),
					Records:  recs,
					Total:    intPtrWave2aCommerce(totalNumRecs),
					Returned: intPtrWave2aCommerce(len(recs)),
				}
				if truncated || totalNumRecs > len(recs) {
					outDoc.Truncated = boolPtrWave2aCommerce(true)
					outDoc.Pagination = &PaginationInfo{
						Page:     1,
						Returned: len(recs),
						Limit:    maxWave2aCommerceRecords,
						HasMore:  true,
					}
				}
				return outDoc
			}
		}
	}

	pid := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(obj["id"]),
		jsonScalarToStringCommerce(obj["repositoryId"]),
	), 120)
	title := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(obj["displayName"]),
		jsonScalarToStringCommerce(obj["name"]),
	), 400)
	if title == "" {
		return nil
	}
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(obj["brand"]), 200)
	descRaw := firstNonEmptyStrWave2a(jsonScalarToStringCommerce(obj["longDescription"]), jsonScalarToStringCommerce(obj["description"]))
	descMD := htmlToMarkdownCommerce(descRaw, origURL)

	var listPrice, salePrice *float64
	if lp, okLP := jsonNumberToFloatCommerce(obj["listPrice"]); okLP && isFiniteNonNegativeCommerce(lp) && lp > 0 {
		listPrice = &lp
	} else if lpMap, okLPM := firstPositiveOraclePriceMap(obj["listPrices"]); okLPM {
		listPrice = &lpMap
	}
	if sp, okSP := jsonNumberToFloatCommerce(obj["salePrice"]); okSP && isFiniteNonNegativeCommerce(sp) && sp > 0 {
		salePrice = &sp
	} else if spMap, okSPM := firstPositiveOraclePriceMap(obj["salePrices"]); okSPM {
		salePrice = &spMap
	}
	activePrice := salePrice
	if activePrice == nil {
		activePrice = listPrice
	}
	curPtr := normalizeISOCurrency3Commerce(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(obj["currency"]),
		jsonScalarToStringCommerce(obj["currencyCode"]),
	))

	var variants []CatalogVariantRecord
	var rows [][]string
	truncatedSkus := false
	totalSkus := 0
	if skus, okSkus := obj["childSKUs"].([]any); okSkus {
		totalSkus = len(skus)
		for _, rs := range skus {
			if len(variants) >= maxWave2aCommerceRecords {
				truncatedSkus = true
				break
			}
			sm, okSM := rs.(map[string]any)
			if !okSM {
				continue
			}
			sid := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(sm["repositoryId"]), jsonScalarToStringCommerce(sm["id"])), 120)
			sname := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(sm["displayName"]), sid), 240)
			spPtr := activePrice
			if sp2, okSP2 := jsonNumberToFloatCommerce(sm["salePrice"]); okSP2 && isFiniteNonNegativeCommerce(sp2) && sp2 > 0 {
				spPtr = &sp2
			} else if sp2m, okSP2M := firstPositiveOraclePriceMap(sm["salePrices"]); okSP2M {
				spPtr = &sp2m
			} else if lp2, okLP2 := jsonNumberToFloatCommerce(sm["listPrice"]); okLP2 && isFiniteNonNegativeCommerce(lp2) && lp2 > 0 {
				spPtr = &lp2
			} else if lp2m, okLP2M := firstPositiveOraclePriceMap(sm["listPrices"]); okLP2M {
				spPtr = &lp2m
			}
			if activePrice == nil && spPtr != nil && *spPtr > 0 {
				activePrice = spPtr
			}
			variants = append(variants, CatalogVariantRecord{
				VariantID: sid,
				SKU:       strPtrOrNil(sid),
				Title:     strPtrOrNil(sname),
				Options:   []string{},
				Price:     spPtr,
				CompareAt: listPrice,
				Currency:  curPtr,
			})
			rows = append(rows, []string{sname, "`" + sid + "`", formatGenericMoneyDisplay(spPtr, curPtr)})
		}
	}
	if activePrice == nil {
		if lp0, okLP0 := jsonNumberToFloatCommerce(obj["listPrice"]); okLP0 && isFiniteNonNegativeCommerce(lp0) {
			activePrice = &lp0
		}
	}
	if len(variants) == 0 {
		variants = append(variants, CatalogVariantRecord{
			VariantID: pid,
			SKU:       strPtrOrNil(pid),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     activePrice,
			CompareAt: listPrice,
			Currency:  curPtr,
		})
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if pid != "" {
		bullets = append(bullets, "- **SKU / ID**: `"+pid+"`")
	}
	if activePrice != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(activePrice, curPtr))
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Child SKUs\n\n"+formatCommerceGFMTable([]string{"SKU Name", "SKU", "Price"}, rows))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}

	rec := CatalogRecord{
		Platform:        "oracle-commerce",
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(pid, title),
		Handle:          pid,
		URL:             origURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
		Options:         []CatalogOption{},
		Variants:        variants,
	}
	outDoc := &TwinFormattedDoc{
		Title:       title,
		Description: SanitizeCommerceField(descMD, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []CatalogRecord{rec},
	}
	if truncatedSkus {
		outDoc.Truncated = boolPtrWave2aCommerce(true)
		outDoc.Total = intPtrWave2aCommerce(totalSkus)
		outDoc.Returned = intPtrWave2aCommerce(len(variants))
	}
	return outDoc
}

// FormatHCLWCSProductJSON formats HCL / IBM WebSphere Commerce `/wcs/resources/store/{storeId}/productview/...` JSON.
func FormatHCLWCSProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj {
		return nil
	}
	origin := originFromURLStr(origURL)

	entry := obj
	if ceArr, okCE := obj["catalogEntryView"].([]any); okCE && len(ceArr) > 0 {
		if m0, okM0 := ceArr[0].(map[string]any); okM0 {
			entry = m0
		}
	}

	partNum := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(entry["partNumber"]),
		jsonScalarToStringCommerce(entry["uniqueID"]),
	), 120)
	title := SanitizeCommerceField(jsonScalarToStringCommerce(entry["name"]), 400)
	if title == "" {
		return nil
	}
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(entry["manufacturer"]), 200)
	descRaw := firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(entry["longDescription"]),
		jsonScalarToStringCommerce(entry["shortDescription"]),
	)
	descMD := htmlToMarkdownCommerce(descRaw, origURL)

	var pricePtr *float64
	var curPtr *string
	if prices, okP := entry["price"].([]any); okP {
		var offerZeroPrice *float64
		var offerZeroCur *string
		var anyPosPrice *float64
		var anyPosCur *string
		var anyZeroPrice *float64
		var anyZeroCur *string
		for _, rp := range prices {
			pm, okPM := rp.(map[string]any)
			if !okPM {
				continue
			}
			valStr := jsonScalarToStringCommerce(pm["value"])
			f, err := strconv.ParseFloat(strings.TrimSpace(valStr), 64)
			if err != nil || !isFiniteNonNegativeCommerce(f) {
				continue
			}
			curC := normalizeISOCurrency3Commerce(SanitizeCommerceField(jsonScalarToStringCommerce(pm["currency"]), 8))
			usage := strings.ToLower(jsonScalarToStringCommerce(pm["usage"]))
			isOffer := strings.Contains(usage, "offer")
			if isOffer && f > 0 {
				pricePtr = &f
				curPtr = curC
				break
			}
			if isOffer && offerZeroPrice == nil {
				v := f
				offerZeroPrice = &v
				offerZeroCur = curC
			} else if f > 0 && anyPosPrice == nil {
				v := f
				anyPosPrice = &v
				anyPosCur = curC
			} else if anyZeroPrice == nil {
				v := f
				anyZeroPrice = &v
				anyZeroCur = curC
			}
		}
		if pricePtr == nil {
			switch {
			case anyPosPrice != nil:
				pricePtr, curPtr = anyPosPrice, anyPosCur
			case offerZeroPrice != nil:
				pricePtr, curPtr = offerZeroPrice, offerZeroCur
			case anyZeroPrice != nil:
				pricePtr, curPtr = anyZeroPrice, anyZeroCur
			}
		}
	}

	var specRows [][]string
	if attrs, okA := entry["attributes"].([]any); okA {
		for _, ra := range attrs {
			if len(specRows) >= 40 {
				break
			}
			am, okAM := ra.(map[string]any)
			if !okAM {
				continue
			}
			aname := SanitizeCommerceField(jsonScalarToStringCommerce(am["name"]), 120)
			var vals []string
			if vArr, okVA := am["values"].([]any); okVA {
				for _, rv := range vArr {
					if vm, okVM := rv.(map[string]any); okVM {
						if vs := SanitizeCommerceField(jsonScalarToStringCommerce(vm["value"]), 120); vs != "" {
							vals = append(vals, vs)
						}
					}
				}
			}
			if aname != "" && len(vals) > 0 {
				specRows = append(specRows, []string{aname, strings.Join(vals, ", ")})
			}
		}
	}

	var availPtr *bool
	if buyable := strings.ToLower(jsonScalarToStringCommerce(entry["buyable"])); buyable == "true" {
		t := true
		availPtr = &t
	} else if buyable == "false" {
		f := false
		availPtr = &f
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Manufacturer**: "+brand)
	}
	if partNum != "" {
		bullets = append(bullets, "- **Part Number**: `"+partNum+"`")
	}
	if pricePtr != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(pricePtr, curPtr))
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatCommerceGFMTable([]string{"Attribute", "Value"}, specRows))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}

	rec := CatalogRecord{
		Platform:        "hcl-websphere-commerce",
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(partNum, title),
		Handle:          partNum,
		URL:             origURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
		Options:         []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: partNum,
			SKU:       strPtrOrNil(partNum),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
			Available: availPtr,
		}},
	}
	return &TwinFormattedDoc{
		Title:       title,
		Description: SanitizeCommerceField(descMD, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []CatalogRecord{rec},
	}
}

// FormatLightspeedEcomJSON formats Lightspeed eCom C-Series `?format=json` product or collection payloads.
func FormatLightspeedEcomJSON(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj {
		return nil
	}
	origin := originFromURLStr(origURL)

	// Collection payload
	var colTitle string
	var colProducts []any
	if col, okCol := obj["collection"].(map[string]any); okCol {
		colTitle = SanitizeCommerceField(jsonScalarToStringCommerce(col["title"]), 240)
		if pArr, okPA := col["products"].([]any); okPA {
			colProducts = pArr
		}
	} else if pArr, okPA := obj["products"].([]any); okPA {
		colTitle = SanitizeCommerceField(honestCommerceTitleFromURL(origURL), 240)
		colProducts = pArr
	}
	if len(colProducts) > 0 {
		var rows [][]string
		var recs []CatalogRecord
		truncated := false
		for _, rp := range colProducts {
			if len(rows) >= maxWave2aCommerceRecords {
				truncated = true
				break
			}
			pm, okPM := rp.(map[string]any)
			if !okPM {
				continue
			}
			pt := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(pm["fulltitle"]), jsonScalarToStringCommerce(pm["title"])), 240)
			code := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(pm["code"]), jsonScalarToStringCommerce(pm["id"])), 120)
			if pt == "" {
				continue
			}
			var pPtr *float64
			var cPtr *string
			if pObj, okPO := pm["price"].(map[string]any); okPO {
				if v, okV := jsonNumberToFloatCommerce(pObj["price_incl"]); okV && isFiniteNonNegativeCommerce(v) {
					pPtr = &v
				} else if v, okV := jsonNumberToFloatCommerce(pObj["price"]); okV && isFiniteNonNegativeCommerce(v) {
					pPtr = &v
				}
				cPtr = normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(pObj["currency"]))
			}
			rows = append(rows, []string{pt, "`" + code + "`", formatGenericMoneyDisplay(pPtr, cPtr)})
			recs = append(recs, CatalogRecord{
				Platform:  "lightspeed-ecom",
				Origin:    origin,
				ProductID: code,
				URL:       origURL,
				Title:     pt,
				Options:   []CatalogOption{},
				Variants:  []CatalogVariantRecord{{VariantID: code, SKU: strPtrOrNil(code), Title: strPtrOrNil(pt), Options: []string{}, Price: pPtr, Currency: cPtr}},
			})
		}
		if len(recs) > 0 {
			if colTitle == "" {
				colTitle = recs[0].Title
			}
			outDoc := &TwinFormattedDoc{
				Title:    colTitle,
				Markdown: "# " + colTitle + "\n\n" + formatCommerceGFMTable([]string{"Product", "Code", "Price"}, rows),
				Records:  recs,
				Total:    intPtrWave2aCommerce(len(colProducts)),
				Returned: intPtrWave2aCommerce(len(recs)),
			}
			if truncated {
				outDoc.Truncated = boolPtrWave2aCommerce(true)
				outDoc.Pagination = &PaginationInfo{
					Page:     1,
					Returned: len(recs),
					Limit:    maxWave2aCommerceRecords,
					HasMore:  true,
				}
			}
			return outDoc
		}
	}

	prod := obj
	if sub, okSub := obj["product"].(map[string]any); okSub {
		prod = sub
	}
	title := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prod["fulltitle"]),
		jsonScalarToStringCommerce(prod["title"]),
	), 400)
	if title == "" {
		return nil
	}
	sku := SanitizeCommerceField(firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prod["code"]),
		jsonScalarToStringCommerce(prod["sku"]),
		jsonScalarToStringCommerce(prod["id"]),
	), 120)
	brand := ""
	if bObj, okB := prod["brand"].(map[string]any); okB {
		brand = SanitizeCommerceField(jsonScalarToStringCommerce(bObj["title"]), 200)
	} else {
		brand = SanitizeCommerceField(jsonScalarToStringCommerce(prod["brand"]), 200)
	}
	descRaw := firstNonEmptyStrWave2a(
		jsonScalarToStringCommerce(prod["content"]),
		jsonScalarToStringCommerce(prod["description"]),
	)
	descMD := htmlToMarkdownCommerce(descRaw, origURL)

	var pricePtr *float64
	var curPtr *string
	if pObj, okPO := prod["price"].(map[string]any); okPO {
		if v, okV := jsonNumberToFloatCommerce(pObj["price_incl"]); okV && isFiniteNonNegativeCommerce(v) {
			pricePtr = &v
		} else if v, okV := jsonNumberToFloatCommerce(pObj["price"]); okV && isFiniteNonNegativeCommerce(v) {
			pricePtr = &v
		}
		curPtr = normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(pObj["currency"]))
	} else if v, okV := jsonNumberToFloatCommerce(prod["price"]); okV && isFiniteNonNegativeCommerce(v) {
		pricePtr = &v
	}
	if curPtr == nil {
		curPtr = normalizeISOCurrency3Commerce(jsonScalarToStringCommerce(prod["currency"]))
	}

	var availPtr *bool
	if stObj, okSt := prod["stock"].(map[string]any); okSt {
		if av, okAv := stObj["available"].(bool); okAv {
			availPtr = &av
		} else if lvl, okL := jsonNumberToFloatCommerce(stObj["level"]); okL {
			av := lvl > 0
			availPtr = &av
		}
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if sku != "" {
		bullets = append(bullets, "- **SKU / Code**: `"+sku+"`")
	}
	if pricePtr != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(pricePtr, curPtr))
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}

	rec := CatalogRecord{
		Platform:        "lightspeed-ecom",
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(sku, title),
		Handle:          sku,
		URL:             origURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(descMD, 600)),
		Options:         []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: sku,
			SKU:       strPtrOrNil(sku),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
			Available: availPtr,
		}},
	}
	return &TwinFormattedDoc{
		Title:       title,
		Description: SanitizeCommerceField(descMD, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []CatalogRecord{rec},
	}
}

// ExtractWave2aCommerceHTML handles HTML extraction for Wave 2A commerce adapters (#1-#5) when structural markers and product data match.
func ExtractWave2aCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if rawHTML == "" {
		return nil
	}
	slice := rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}
	matched := false
	switch extractorID {
	case "vtex":
		matched = strings.Contains(slice, "vtexassets.com") ||
			strings.Contains(slice, "vteximg.com.br") ||
			strings.Contains(slice, "vtex.cmc") ||
			strings.Contains(slice, "vtex.render-runtime") ||
			(strings.Contains(slice, "__RUNTIME__") &&
				(strings.Contains(slice, "vtex") || (strings.Contains(slice, `"account"`) && strings.Contains(slice, `"workspace"`))))
	case "sap-commerce-occ":
		matched = strings.Contains(slice, "<cx-storefront") ||
			strings.Contains(slice, "occ-backend-base-url") ||
			strings.Contains(slice, "spartacus-") ||
			strings.Contains(slice, "cx-page-layout") ||
			strings.Contains(slice, "/occ/v2/")
	case "oracle-commerce":
		matched = strings.Contains(slice, "/ccstore/") ||
			strings.Contains(slice, "/ccstoreui/") ||
			strings.Contains(slice, "ccStorePageData")
	case "hcl-websphere-commerce":
		matched = strings.Contains(slice, "/wcsstore/") ||
			strings.Contains(slice, "/wcs/resources/store/") ||
			strings.Contains(slice, "WC.Catalog") ||
			strings.Contains(slice, "wc.render.getRefreshControllerById") ||
			strings.Contains(slice, "wc.service.declare") ||
			strings.Contains(slice, "WCParamJS") ||
			strings.Contains(slice, "CatalogEntryView")
	case "lightspeed-ecom":
		matched = strings.Contains(slice, "cdn.shoplightspeed.com") ||
			strings.Contains(slice, "assets.shoplightspeed.com") ||
			strings.Contains(slice, "assets.webshopapp.com") ||
			strings.Contains(slice, "webshopapp.com/assets/") ||
			strings.Contains(slice, `name="seoshop"`) ||
			strings.Contains(slice, `name='seoshop'`)
	}
	if !matched {
		return nil
	}
	return extractGenericCommerceProductHTML(rawURL, rawHTML, extractorID)
}

// ExtractSmartEtailingHTML extracts SmartEtailing IBD bike shop product, specs, and dealer pickup details.
func ExtractSmartEtailingHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if extractorID == "" {
		extractorID = "smartetailing"
	}
	if rawHTML == "" {
		return nil
	}
	slice := rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}
	hasMarker := strings.Contains(slice, "seProductDetail") ||
		strings.Contains(slice, "seSpecTable") ||
		strings.Contains(slice, "seDealerInfo") ||
		strings.Contains(slice, "data-se-product") ||
		strings.Contains(slice, "data-se-dealer") ||
		strings.Contains(slice, "secdn.com") ||
		strings.Contains(slice, "sefiles.net/") ||
		strings.Contains(slice, "workstand.com/") ||
		strings.Contains(slice, "smartetailing.piwik.pro") ||
		strings.Contains(slice, "images.smartetailing.com") ||
		strings.Contains(slice, "cdn.smartetailing.com") ||
		strings.Contains(slice, "smartetailing.com/images/") ||
		strings.Contains(slice, "smartetailing.com/includes/") ||
		strings.Contains(slice, "smartetailing.com/js/") ||
		strings.Contains(slice, "smartetailing.com/css/")
	if !hasMarker {
		if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
			h := strings.ToLower(u.Hostname())
			if h == "www.smartetailing.com" || h == "smartetailing.com" {
				hasMarker = true
			}
		}
	}
	if !hasMarker {
		return nil
	}

	doc := extract.ParseHTMLDoc(rawHTML, 512*1024)
	dealerText := SanitizeCommerceField(firstNonEmptyStrWave2a(
		doc.Text(".seDealerInfo"),
		doc.Text("[data-se-dealer]"),
	), 240)

	var specRows [][]string
	for _, tbl := range doc.Select("table.seSpecTable, .seSpecTable, .seProductDetail table", 4) {
		for _, tr := range tbl.Select("tr", 40) {
			ths := tr.Select("th", 8)
			tds := tr.Select("td", 8)
			if len(ths) >= 1 && len(tds) >= 1 {
				k := SanitizeCommerceField(ths[0].Text(), 120)
				v := SanitizeCommerceField(tds[0].Text(), 240)
				if k != "" && v != "" {
					specRows = append(specRows, []string{k, v})
				}
			} else if len(tds) >= 2 {
				k := SanitizeCommerceField(tds[0].Text(), 120)
				v := SanitizeCommerceField(tds[1].Text(), 240)
				if k != "" && v != "" {
					specRows = append(specRows, []string{k, v})
				}
			}
		}
	}

	res := extractGenericCommerceProductHTML(rawURL, rawHTML, extractorID)
	if res == nil {
		if len(specRows) == 0 {
			return nil
		}
		title := SanitizeCommerceField(firstNonEmptyStrWave2a(
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:site_name"]`, "content"),
			doc.Text("title"),
			honestCommerceTitleFromURL(rawURL),
		), 300)
		if title == "" {
			return nil
		}
		res = &PostFetchSiteResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    "# " + title,
		}
	}
	if dealerText != "" {
		res.Markdown = res.Markdown + "\n\n- **Dealer**: " + dealerText
	}
	if len(specRows) > 0 {
		res.Markdown = res.Markdown + "\n\n## Specifications\n\n" + formatCommerceGFMTable([]string{"Specification", "Value"}, specRows)
	}
	return res
}

func extractGenericCommerceProductHTML(rawURL, rawHTML, platform string) *PostFetchSiteResult {
	origin := originFromURLStr(rawURL)
	prodLD := firstJSONLDProductCommerce(rawHTML)
	var microProd map[string]any
	if prodLD == nil {
		microProd = extract.ExtractMicrodataProduct(rawHTML, rawURL, "", "")
	}
	var doc *extract.HTMLDoc
	getDoc := func() *extract.HTMLDoc {
		if doc == nil {
			doc = extract.ParseHTMLDoc(rawHTML, 512*1024)
		}
		return doc
	}

	var title, sku, brand, barcode, desc string
	var pricePtr *float64
	var curPtr *string
	var availPtr *bool
	var imgs []string

	if prodLD != nil {
		title = SanitizeCommerceField(jsonScalarToStringCommerce(prodLD["name"]), 400)
		sku = SanitizeCommerceField(jsonScalarToStringCommerce(prodLD["sku"]), 120)
		for _, gk := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
			if normG := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(prodLD[gk]), 64)); normG != "" {
				barcode = normG
				break
			}
		}
		brandRaw := prodLD["brand"]
		if brandRaw == nil {
			brandRaw = prodLD["Brand"]
		}
		if bm, okB := brandRaw.(map[string]any); okB {
			brand = SanitizeCommerceField(jsonScalarToStringCommerce(bm["name"]), 200)
		} else {
			brand = SanitizeCommerceField(jsonScalarToStringCommerce(brandRaw), 200)
		}
		desc = htmlToMarkdownCommerce(jsonScalarToStringCommerce(prodLD["description"]), rawURL)

		var bestInStock [3]any
		var bestAny [3]any
		hasBestInStock := false
		hasBestAny := false
		for _, off := range extractJSONLDOffersList(prodLD) {
			p, c, av := parseJSONLDPriceOffer(off)
			if p != nil && !isFiniteNonNegativeCommerce(*p) {
				p = nil
			}
			var cleanC *string
			if c != nil {
				cleanC = normalizeISOCurrency3Commerce(*c)
			}
			if barcode == "" {
				for _, gk := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
					if normG := extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(off[gk]), 64)); normG != "" {
						barcode = normG
						break
					}
				}
			}
			inStock := av == nil || *av
			if !hasBestAny && (p != nil || cleanC != nil || av != nil) {
				bestAny = [3]any{p, cleanC, av}
				hasBestAny = true
			}
			if inStock && p != nil && *p > 0 && !hasBestInStock {
				bestInStock = [3]any{p, cleanC, av}
				hasBestInStock = true
				break
			}
		}
		chosen := bestAny
		hasChosen := hasBestAny
		if hasBestInStock {
			chosen = bestInStock
			hasChosen = true
		}
		if hasChosen {
			if p, okP := chosen[0].(*float64); okP {
				pricePtr = p
			}
			if c, okC := chosen[1].(*string); okC {
				curPtr = c
			}
			if av, okA := chosen[2].(*bool); okA {
				availPtr = av
			}
		}
		if imStr := resolveSafeSameOriginOrPublicHTTPS(jsonScalarToStringCommerce(prodLD["image"]), nil); imStr != "" {
			imgs = append(imgs, imStr)
		}
	} else if microProd != nil {
		title = SanitizeCommerceField(jsonScalarToStringCommerce(microProd["title"]), 400)
		sku = SanitizeCommerceField(jsonScalarToStringCommerce(microProd["sku"]), 120)
		barcode = extract.NormalizeStrictGTIN(SanitizeCommerceField(jsonScalarToStringCommerce(microProd["gtin"]), 64))
		brand = SanitizeCommerceField(jsonScalarToStringCommerce(microProd["brand"]), 200)
		desc = SanitizeCommerceField(jsonScalarToStringCommerce(microProd["description"]), 1000)
		if p, okP := jsonNumberToFloatCommerce(microProd["price"]); okP && isFiniteNonNegativeCommerce(p) {
			pricePtr = &p
		}
		if cu := normalizeISOCurrency3Commerce(SanitizeCommerceField(jsonScalarToStringCommerce(microProd["currency"]), 12)); cu != nil {
			curPtr = cu
		}
		if av, okAv := microProd["available"].(bool); okAv {
			availPtr = &av
		}
		if rawImgs, okIm := microProd["images"].([]string); okIm {
			for _, im := range rawImgs {
				if safeIm := resolveSafeSameOriginOrPublicHTTPS(im, nil); safeIm != "" {
					imgs = append(imgs, safeIm)
					break
				}
			}
		}
	} else if platform == "hcl-websphere-commerce" {
		// Only match HCL WCS DOM when genuine product DOM (partNumber input or offerPrice/CatalogEntry) exists.
		d := getDoc()
		partEl := d.First(`input[name="partNumber"]`)
		priceEl := d.First(`[id^="offerPrice_"], .product_info .price`)
		entryEl := d.First(`[id^="WC_CatalogEntryDBThumbnailDisplayJSPF_"], [id^="ProductInfoName_"]`)
		if partEl == nil && priceEl == nil && entryEl == nil {
			return nil
		}
		if partEl != nil {
			if pv, okPV := partEl.Attr("value"); okPV {
				sku = SanitizeCommerceField(pv, 120)
			}
		}
		if priceEl != nil {
			pricePtr, curPtr = parseCommercePriceAndCurrency(priceEl.Text())
			if curPtr != nil {
				curPtr = normalizeISOCurrency3Commerce(*curPtr)
			}
		}
		if sku == "" && pricePtr == nil {
			return nil
		}
	} else {
		// Never wipe non-commerce page prose or emit a fabricated CatalogRecord without genuine product JSON-LD/Microdata.
		return nil
	}

	if title == "" {
		d := getDoc()
		title = SanitizeCommerceField(firstNonEmptyStrWave2a(
			d.Text("h1"),
			d.AttrOf(`meta[property="og:title"]`, "content"),
			d.AttrOf(`meta[property="og:site_name"]`, "content"),
			d.Text("title"),
			honestCommerceTitleFromURL(rawURL),
		), 400)
	}
	if title == "" {
		return nil
	}
	if desc == "" {
		d := getDoc()
		desc = SanitizeCommerceField(d.AttrOf(`meta[name="description"]`, "content"), 1000)
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if barcode != "" {
		bullets = append(bullets, "- **GTIN**: `"+barcode+"`")
	}
	if pricePtr != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(pricePtr, curPtr))
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}

	rec := CatalogRecord{
		Platform:        platform,
		Origin:          origin,
		ProductID:       firstNonEmptyStrWave2a(sku, title),
		Handle:          sku,
		URL:             rawURL,
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		DescriptionText: strPtrOrNil(SanitizeCommerceField(desc, 600)),
		Images:          &imgs,
		Options:         []CatalogOption{},
		Variants: []CatalogVariantRecord{{
			VariantID: sku,
			SKU:       strPtrOrNil(sku),
			Barcode:   strPtrOrNil(barcode),
			Title:     strPtrOrNil(title),
			Options:   []string{},
			Price:     pricePtr,
			Currency:  curPtr,
			Available: availPtr,
		}},
	}
	return &PostFetchSiteResult{
		ExtractorID: platform,
		Title:       title,
		Description: SanitizeCommerceField(desc, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       imgs,
		Records:     []CatalogRecord{rec},
	}
}
