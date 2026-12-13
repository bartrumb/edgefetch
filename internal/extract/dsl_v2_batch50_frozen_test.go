package extract

// Frozen copies of the Go storefront extractors that DSL v2 batch 50 replaced. Tests only: the parity suites compare
// the specs with them.

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

func b50Frozen(mode, rawHTML, pageURL string) *DeclarativePostFetchResult {
	u, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	ctx := &htmlExtractContextDeclHTML{u: u, baseURL: pageURL, host: u.Hostname(), path: u.Path, rawHTML: rawHTML, htmlToMD: func(frag, base string) (string, []string) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{BaseURL: base, IncludeImages: true})
		return ext.Markdown, ext.Links
	}}
	for _, p := range strings.Split(u.Path, "/") {
		if p != "" {
			ctx.parts = append(ctx.parts, p)
		}
	}
	var out *DeclarativePostFetchResult
	switch mode {
	case "shopify_html":
		out = b50ExtractShopifyProductHTMLDeclHTML(ctx, "shopify")
	case "woocommerce_html":
		out = b50ExtractWooCommerceProductHTMLDeclHTML(ctx, "woocommerce")
	}
	if out == nil {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(out, false)
}

func b50IsShopifyHTMLDeclHTML(rawHTML string) bool {
	if rawHTML == "" {
		return false
	}
	head := rawHTML
	if len(head) > 120_000 {
		head = head[:120_000]
	}
	if indexFoldASCIIExtract(head, "shopify") < 0 {
		return false
	}
	return b50ReShopifyDomainDeclHTML.MatchString(head) ||
		strings.Contains(head, "cdn.shopify.com") ||
		b50ReShopifyShopVarDeclHTML.MatchString(head) ||
		strings.Contains(head, "shopify-digital-wallet") ||
		strings.Contains(head, "ShopifyAnalytics") ||
		strings.Contains(head, "shopify-section")
}

func b50ExtractShopifyCurrencyFromHTMLDeclHTML(rawHTML string) string {
	if rawHTML == "" {
		return ""
	}
	slice := rawHTML
	if len(slice) > 120_000 {
		slice = slice[:120_000]
	}
	if m := b50ReShopifyActiveCurDeclHTML.FindStringSubmatch(slice); len(m) == 2 {
		return strings.ToUpper(m[1])
	}
	metaCur := extractMetaContentDeclHTML(slice, "og:price:currency")
	if metaCur == "" {
		metaCur = extractMetaContentDeclHTML(slice, "product:price:currency")
	}
	metaUpper := strings.ToUpper(strings.TrimSpace(metaCur))
	if reISOCurrency3DeclHTML.MatchString(metaUpper) {
		return metaUpper
	}
	if m := b50ReShopifyLDCurDeclHTML.FindStringSubmatch(slice); len(m) == 2 {
		return strings.ToUpper(m[1])
	}
	return ""
}

func b50ExtractEmbeddedShopifyProductJSONDeclHTML(rawHTML string) map[string]any {
	scriptOpens := findAllOpenTagsLinearDeclHTML(rawHTML, "script", func(attr string) bool {
		t, _ := getAttrValueLinearDeclHTML(attr, "type")
		t = strings.ToLower(t)
		if t != "" && t != "application/json" && t != "text/json" {
			return false
		}
		id, _ := getAttrValueLinearDeclHTML(attr, "id")
		attrLow := strings.ToLower(attr)
		return strings.Contains(attrLow, "data-product-json") ||
			strings.Contains(attrLow, "data-product") ||
			b50ReShopifyProdJSONIDDeclHTML.MatchString(id)
	}, 12)
	for _, sc := range scriptOpens {
		closeStart, _, ok := findCloseTagLinearDeclHTML(rawHTML, "script", sc.openEnd)
		if !ok {
			break
		}
		cand := strings.TrimSpace(rawHTML[sc.openEnd:closeStart])
		if parsed, okP := parseJSONObjectDeclHTML(cand); okP {
			if _, hasT := parsed["title"].(string); hasT {
				return parsed
			}
			if sub, okSub := parsed["product"].(map[string]any); okSub {
				if _, hasT := sub["title"].(string); hasT {
					return parsed
				}
			}
		}
	}

	metaMarker := strings.Index(rawHTML, "var meta = {")
	if metaMarker != -1 && metaMarker < 200_000 {
		braceRel := strings.IndexByte(rawHTML[metaMarker:], '{')
		if braceRel >= 0 {
			startBrace := metaMarker + braceRel
			endRel := indexFoldASCIIExtract(rawHTML[startBrace:], "</script>")
			if endRel > 0 && endRel < 200_000 {
				block := rawHTML[startBrace : startBrace+endRel]
				if semiIdx := strings.Index(block, "};"); semiIdx >= 0 {
					if parsed, okP := parseJSONObjectDeclHTML(block[:semiIdx+1]); okP {
						if p, okSub := parsed["product"].(map[string]any); okSub && p["id"] != nil {
							if vars, okV := p["variants"].([]any); okV && len(vars) > 0 {
								inferredTitle, _ := p["title"].(string)
								if inferredTitle == "" {
									if fv, okFV := vars[0].(map[string]any); okFV {
										if nm, okNm := fv["name"].(string); okNm {
											inferredTitle = strings.TrimSpace(strings.Split(nm, " - ")[0])
										}
									}
								}
								if inferredTitle != "" {
									clone := make(map[string]any, len(p)+1)
									for k, v := range p {
										clone[k] = v
									}
									clone["title"] = inferredTitle
									return clone
								}
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func b50ParseShopifyMoneyDeclHTML(raw any, isAjaxJS bool) (float64, bool) {
	if raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case json.Number:
		s := v.String()
		if isAjaxJS && !strings.Contains(s, ".") {
			if cents, err := strconv.ParseInt(s, 10, 64); err == nil && cents >= 0 {
				return float64(cents) / 100.0, true
			}
		}
		f, err := v.Float64()
		if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		if isAjaxJS {
			return math.Round(f) / 100.0, true
		}
		return f, true
	case float64:
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		if isAjaxJS {
			return math.Round(v) / 100.0, true
		}
		return v, true
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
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
				cents, err := strconv.ParseInt(trimmed, 10, 64)
				if err == nil && cents >= 0 {
					return float64(cents) / 100.0, true
				}
			}
		}
		f, err := strconv.ParseFloat(strings.ReplaceAll(trimmed, ",", ""), 64)
		return f, err == nil && f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func b50IsRawJSONNumberDeclHTML(v any) bool {
	switch v.(type) {
	case json.Number, float64:
		return true
	default:
		return false
	}
}

func b50CleanVariantTitleDeclHTML(raw any) string {
	cleaned := sanitizeCommerceFieldDeclHTML(raw, 240)
	low := strings.ToLower(cleaned)
	if cleaned == "" || low == "default" || low == "default title" {
		return ""
	}
	return cleaned
}

func b50FormatMoneyDisplayDeclHTML(amount float64, hasAmount bool, currency string) string {
	if !hasAmount {
		return "-"
	}
	fixed := fmt.Sprintf("%.2f", amount)
	if currency == "" || currency == "USD" {
		return "$" + fixed
	}
	return currency + " " + fixed
}

func b50EnrichShopifyProductFromObjectDeclHTML(
	data map[string]any,
	productURL string,
	origin string,
	currency string,
	htmlToMD func(frag, base string) (string, []string),
	extractorID string,
) *DeclarativePostFetchResult {
	prod := data
	if sub, okSub := data["product"].(map[string]any); okSub {
		prod = sub
	}
	title := sanitizeCommerceFieldDeclHTML(prod["title"], 400)
	if title == "" {
		return nil
	}

	isAjaxJS := b50IsRawJSONNumberDeclHTML(prod["price"])
	if !isAjaxJS {
		if vars, okV := prod["variants"].([]any); okV && len(vars) > 0 {
			if v0, ok0 := vars[0].(map[string]any); ok0 && b50IsRawJSONNumberDeclHTML(v0["price"]) {
				isAjaxJS = true
			}
		}
	}

	productID := jsonScalarToString(prod["id"])
	handle := ""
	if h, okH := prod["handle"].(string); okH {
		handle = strings.TrimSpace(h)
	}
	prodCanonURL := origin
	if handle != "" {
		prodCanonURL = origin + "/products/" + encodeURIComponent(handle)
	}

	vendorStr := sanitizeCommerceFieldDeclHTML(prod["vendor"], 200)
	var vendorAny any
	if vendorStr != "" {
		vendorAny = vendorStr
	}

	rawType, _ := prod["product_type"].(string)
	if rawType == "" {
		rawType, _ = prod["type"].(string)
	}
	prodTypeStr := sanitizeCommerceFieldDeclHTML(rawType, 200)
	var prodTypeAny any
	if prodTypeStr != "" {
		prodTypeAny = prodTypeStr
	}

	var tags []string
	switch tv := prod["tags"].(type) {
	case []any:
		for _, el := range tv {
			if clean := sanitizeCommerceFieldDeclHTML(jsonScalarToString(el), 120); clean != "" {
				tags = append(tags, clean)
			}
		}
	case string:
		for _, tok := range strings.Split(tv, ",") {
			if clean := sanitizeCommerceFieldDeclHTML(tok, 120); clean != "" {
				tags = append(tags, clean)
			}
		}
	}
	if tags == nil {
		tags = []string{}
	}

	imageByID := make(map[string]string)
	imageByVariantID := make(map[string]string)
	allImageURLs := make([]string, 0)
	seenImg := make(map[string]bool)
	if rawImgs, okI := prod["images"].([]any); okI {
		for _, img := range rawImgs {
			switch iv := img.(type) {
			case string:
				u := normalizePublicCommerceImageURLDeclHTML(iv)
				if u != "" && !seenImg[u] && len(allImageURLs) < 250 {
					seenImg[u] = true
					allImageURLs = append(allImageURLs, u)
				}
			case map[string]any:
				cand := iv["src"]
				if cand == nil {
					cand = iv["url"]
				}
				u := normalizePublicCommerceImageURLDeclHTML(cand)
				if u == "" {
					continue
				}
				if !seenImg[u] && len(allImageURLs) < 250 {
					seenImg[u] = true
					allImageURLs = append(allImageURLs, u)
				}
				if idS := jsonScalarToString(iv["id"]); idS != "" && len(imageByID) < 1000 {
					imageByID[idS] = u
				}
				if vIDs, okVID := iv["variant_ids"].([]any); okVID {
					for _, vid := range vIDs {
						if vidS := jsonScalarToString(vid); vidS != "" && len(imageByVariantID) < 1000 {
							imageByVariantID[vidS] = u
						}
					}
				}
			}
		}
	}

	options := make([]map[string]any, 0)
	if rawOpts, okO := prod["options"].([]any); okO {
		for _, opt := range rawOpts {
			switch ov := opt.(type) {
			case string:
				cleanOpt := sanitizeCommerceFieldDeclHTML(ov, 120)
				if cleanOpt != "" && !strings.EqualFold(cleanOpt, "title") {
					options = append(options, map[string]any{"name": cleanOpt, "values": []string{}})
				}
			case map[string]any:
				oName := sanitizeCommerceFieldDeclHTML(ov["name"], 120)
				vals := make([]string, 0)
				if vArr, okVA := ov["values"].([]any); okVA {
					for _, rv := range vArr {
						cv := sanitizeCommerceFieldDeclHTML(jsonScalarToString(rv), 120)
						if cv != "" && !strings.EqualFold(cv, "default title") {
							vals = append(vals, cv)
						}
					}
				}
				if oName != "" && !(strings.EqualFold(oName, "title") && len(vals) == 0) {
					options = append(options, map[string]any{"name": oName, "values": vals})
				}
			}
		}
	}

	curNorm := strings.ToUpper(strings.TrimSpace(currency))
	var curAny any
	if reISOCurrency3DeclHTML.MatchString(curNorm) {
		curAny = curNorm
	} else {
		curNorm = ""
	}

	variants := make([]map[string]any, 0)
	var rows [][]string
	if rawVars, okRV := prod["variants"].([]any); okRV {
		if len(rawVars) > 250 {
			rawVars = rawVars[:250]
		}
		for idx, rvAny := range rawVars {
			rv, okM := rvAny.(map[string]any)
			if !okM {
				continue
			}
			variantID := jsonScalarToString(rv["id"])
			skuStr := sanitizeCommerceFieldDeclHTML(rv["sku"], 160)
			var skuAny any
			if skuStr != "" {
				skuAny = skuStr
			}
			barcodeStr := sanitizeCommerceFieldDeclHTML(rv["barcode"], 160)
			vTitleStr := b50CleanVariantTitleDeclHTML(rv["title"])
			var vTitleAny any
			if vTitleStr != "" {
				vTitleAny = vTitleStr
			}

			optValues := make([]string, 0)
			if oArr, okOA := rv["options"].([]any); okOA {
				for _, o := range oArr {
					co := sanitizeCommerceFieldDeclHTML(jsonScalarToString(o), 120)
					if co != "" && !strings.EqualFold(co, "default title") {
						optValues = append(optValues, co)
					}
				}
			} else {
				for _, okKey := range []string{"option1", "option2", "option3"} {
					co := sanitizeCommerceFieldDeclHTML(rv[okKey], 120)
					if co != "" && !strings.EqualFold(co, "default title") {
						optValues = append(optValues, co)
					}
				}
			}

			priceVal, hasPrice := b50ParseShopifyMoneyDeclHTML(rv["price"], isAjaxJS)
			var priceAny any
			if hasPrice {
				priceAny = priceVal
			}
			compVal, hasComp := b50ParseShopifyMoneyDeclHTML(rv["compare_at_price"], isAjaxJS)
			var compAny any
			if hasComp && compVal > 0 {
				compAny = compVal
			} else {
				hasComp = false
			}

			var availAny any
			hasAvail := false
			availBool := false
			if b, isB := rv["available"].(bool); isB {
				availAny = b
				hasAvail = true
				availBool = b
			}

			invPolicy := ""
			if pol, okPol := rv["inventory_policy"].(string); okPol && (pol == "continue" || pol == "deny") {
				invPolicy = pol
			}
			hasQty := false
			qtyInt := 0
			if qf, okQ := jsonValueToFloat(rv["inventory_quantity"]); okQ && b50IsRawJSONNumberDeclHTML(rv["inventory_quantity"]) {
				hasQty = true
				qtyInt = int(qf)
			}
			var gramsAny any
			if gf, okG := jsonValueToFloat(rv["grams"]); okG && b50IsRawJSONNumberDeclHTML(rv["grams"]) {
				gramsAny = int(math.Round(gf))
			}

			var imgStr string
			switch fi := rv["featured_image"].(type) {
			case string:
				imgStr = normalizePublicCommerceImageURLDeclHTML(fi)
			case map[string]any:
				cand := fi["src"]
				if cand == nil {
					cand = fi["url"]
				}
				imgStr = normalizePublicCommerceImageURLDeclHTML(cand)
			}
			if imgStr == "" {
				if imgID := jsonScalarToString(rv["image_id"]); imgID != "" {
					imgStr = imageByID[imgID]
				}
			}
			if imgStr == "" && variantID != "" {
				imgStr = imageByVariantID[variantID]
			}
			var imgAny any
			if imgStr != "" {
				imgAny = imgStr
			}

			vRec := map[string]any{
				"variantId": variantID,
				"sku":       skuAny,
				"title":     vTitleAny,
				"options":   optValues,
				"price":     priceAny,
				"compareAt": compAny,
				"currency":  curAny,
				"available": availAny,
				"grams":     gramsAny,
				"image":     imgAny,
			}
			if barcodeStr != "" {
				vRec["barcode"] = barcodeStr
			}
			if invPolicy != "" {
				vRec["inventoryPolicy"] = invPolicy
			}
			if hasQty {
				vRec["inventoryQuantity"] = qtyInt
			}
			variants = append(variants, vRec)

			if idx < 60 {
				dispTitle := vTitleStr
				if dispTitle == "" {
					dispTitle = title
				}
				availDisp := "-"
				if hasAvail {
					if !availBool {
						availDisp = "Out of Stock"
					} else if invPolicy == "continue" && hasQty && qtyInt <= 0 {
						availDisp = "Backorder / Preorder"
					} else {
						availDisp = "Available"
					}
				}
				rows = append(rows, []string{
					dispTitle,
					formatCommerceSKUDisplayDeclHTML(skuStr, false),
					b50FormatMoneyDisplayDeclHTML(priceVal, hasPrice, curNorm),
					b50FormatMoneyDisplayDeclHTML(compVal, hasComp, curNorm),
					availDisp,
				})
			}
		}
	}

	bodyHTML, _ := prod["body_html"].(string)
	if bodyHTML == "" {
		bodyHTML, _ = prod["description"].(string)
	}
	descriptionText := stripTagsInlineLinear(bodyHTML)
	bodyMD := ""
	if bodyHTML != "" {
		rawBodyMD, _ := htmlToMD(bodyHTML, productURL)
		bodyMD = strings.TrimSpace(stripNonPublicMarkdownImagesDeclHTML(strings.TrimSpace(rawBodyMD)))
	}

	publishedAt := sanitizeCommerceTimestampDeclHTML(prod["published_at"])
	updatedAt := sanitizeCommerceTimestampDeclHTML(prod["updated_at"])
	var pubAny, updAny any
	if publishedAt != "" {
		pubAny = publishedAt
	}
	if updatedAt != "" {
		updAny = updatedAt
	}

	record := map[string]any{
		"platform":        "shopify",
		"origin":          origin,
		"productId":       productID,
		"handle":          handle,
		"url":             prodCanonURL,
		"title":           title,
		"vendor":          vendorAny,
		"productType":     prodTypeAny,
		"tags":            tags,
		"descriptionText": descriptionText,
		"publishedAt":     pubAny,
		"updatedAt":       updAny,
		"images":          allImageURLs,
		"options":         options,
		"variants":        variants,
	}

	var bullets []string
	if vendorStr != "" {
		bullets = append(bullets, "- **Brand / Vendor**: "+vendorStr)
	}
	if prodTypeStr != "" {
		bullets = append(bullets, "- **Product Type**: "+prodTypeStr)
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+strings.Join(tags, ", "))
	}
	if curNorm != "" {
		bullets = append(bullets, "- **Currency**: "+curNorm)
	}

	sections := []string{"# " + title}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		sections = append(sections, "## Variants & Pricing\n\n"+formatDeclarativeGFMTable([]string{"Variant", "SKU", "Price", "Compare At", "Availability"}, rows))
	}
	if bodyMD != "" {
		sections = append(sections, "## Product Details\n\n"+bodyMD)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(descriptionText, 260),
		Author:        vendorStr,
		PublishedTime: publishedAt,
		Markdown:      strings.Join(sections, "\n\n"),
		Links:         []string{prodCanonURL},
		Records:       []map[string]any{record},
	}
}

func b50ExtractShopifyProductHTMLDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !b50ReShopifyPathDeclHTML.MatchString(ctx.path) {
		return nil
	}
	if !b50IsShopifyHTMLDeclHTML(ctx.rawHTML) {
		return nil
	}
	origin := ctx.u.Scheme + "://" + strings.ToLower(ctx.u.Host)
	currency := b50ExtractShopifyCurrencyFromHTMLDeclHTML(ctx.rawHTML)

	if embeddedObj := b50ExtractEmbeddedShopifyProductJSONDeclHTML(ctx.rawHTML); embeddedObj != nil {
		if res := b50EnrichShopifyProductFromObjectDeclHTML(embeddedObj, ctx.u.String(), origin, currency, ctx.htmlToMD, extractorID); res != nil {
			return res
		}
	}

	ldObjects := extractJSONLDObjectsDeclHTML(ctx.rawHTML, 100)
	var prodLD map[string]any
	for _, o := range ldObjects {
		tLower := strings.ToLower(jsonLDTypeStringDeclHTML(o))
		if strings.Contains(tLower, "product") {
			prodLD = o
			break
		}
	}
	if prodLD == nil {
		return nil
	}
	prodName, okName := prodLD["name"].(string)
	if !okName {
		return nil
	}
	title := sanitizeCommerceFieldDeclHTML(prodName, 400)
	if title == "" {
		return nil
	}

	brand := ""
	switch b := prodLD["brand"].(type) {
	case string:
		brand = sanitizeCommerceFieldDeclHTML(b, 200)
	case map[string]any:
		brand = sanitizeCommerceFieldDeclHTML(b["name"], 200)
	}
	desc := ""
	if dStr, okD := prodLD["description"].(string); okD {
		desc = sanitizeCommerceFieldDeclHTML(stripTagsInlineLinear(dStr), 1200)
	}

	rawOffers := prodLD["hasVariant"]
	if rawOffers == nil {
		rawOffers = prodLD["offers"]
	}
	var offersList []map[string]any
	switch ov := rawOffers.(type) {
	case []any:
		for _, el := range ov {
			if m, okM := el.(map[string]any); okM {
				offersList = append(offersList, m)
			}
		}
	case map[string]any:
		offersList = []map[string]any{ov}
	}

	handle := ""
	for idx, seg := range ctx.parts {
		if strings.EqualFold(seg, "products") && idx+1 < len(ctx.parts) {
			if dec, err := url.PathUnescape(ctx.parts[idx+1]); err == nil {
				handle = dec
			} else {
				handle = ctx.parts[idx+1]
			}
			break
		}
	}

	if len(offersList) > 60 {
		offersList = offersList[:60]
	}
	variants := make([]map[string]any, 0, len(offersList))
	var rows [][]string
	for i, off := range offersList {
		subOffer := off
		if subArr, okSA := off["offers"].([]any); okSA && len(subArr) > 0 {
			if sm, okSM := subArr[0].(map[string]any); okSM {
				subOffer = sm
			}
		} else if sm, okSM := off["offers"].(map[string]any); okSM {
			subOffer = sm
		}
		rawVName, _ := off["name"].(string)
		rawVName = strings.TrimSpace(rawVName)
		vTitleStr := ""
		if rawVName != "" && sanitizeCommerceFieldDeclHTML(rawVName, 240) != title {
			vTitleStr = b50CleanVariantTitleDeclHTML(rawVName)
		}
		var vTitleAny any
		vOpts := []string{}
		if vTitleStr != "" {
			vTitleAny = vTitleStr
			vOpts = []string{vTitleStr}
		}

		skuRaw := off["sku"]
		if skuRaw == nil {
			skuRaw = subOffer["sku"]
		}
		skuStr := sanitizeCommerceFieldDeclHTML(skuRaw, 160)
		var skuAny any
		if skuStr != "" {
			skuAny = skuStr
		}

		barcodeStr := ""
		for _, bk := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
			if off[bk] != nil {
				if norm := NormalizeStrictGTIN(sanitizeCommerceFieldDeclHTML(off[bk], 64)); norm != "" {
					barcodeStr = norm
					break
				}
			}
		}
		if barcodeStr == "" {
			for _, bk := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
				if subOffer[bk] != nil {
					if norm := NormalizeStrictGTIN(sanitizeCommerceFieldDeclHTML(subOffer[bk], 64)); norm != "" {
						barcodeStr = norm
						break
					}
				}
			}
		}

		rawPrice := subOffer["price"]
		if rawPrice == nil {
			rawPrice = subOffer["lowPrice"]
		}
		var priceVal float64
		hasPrice := false
		if sPrice, isS := rawPrice.(string); isS {
			if f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(sPrice), ",", ""), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				priceVal = f
				hasPrice = true
			}
		} else if f, okF := jsonValueToFloat(rawPrice); okF {
			priceVal = f
			hasPrice = true
		}
		var priceAny any
		if hasPrice {
			priceAny = priceVal
		}

		curRaw, _ := subOffer["priceCurrency"].(string)
		curRaw = strings.ToUpper(strings.TrimSpace(curRaw))
		vCur := currency
		if reISOCurrency3DeclHTML.MatchString(curRaw) {
			vCur = curRaw
		}
		var vCurAny any
		if vCur != "" {
			vCurAny = vCur
		}

		availRaw := jsonScalarToString(subOffer["availability"])
		var availAny any
		availState := 0 // 0=null, 1=true, -1=false
		if b50ReShopifyAvailTrueDeclHTML.MatchString(availRaw) {
			availAny = true
			availState = 1
		} else if b50ReShopifyAvailFalseDeclHTML.MatchString(availRaw) {
			availAny = false
			availState = -1
		}
		invPol := ""
		if b50ReShopifyPreorderDeclHTML.MatchString(availRaw) {
			invPol = "continue"
		}

		imgCand := off["image"]
		if arrI, isA := imgCand.([]any); isA && len(arrI) > 0 {
			imgCand = arrI[0]
		}
		if mI, isM := imgCand.(map[string]any); isM {
			imgCand = mI["url"]
		}
		imgStr := normalizePublicCommerceImageURLDeclHTML(imgCand)
		var imgAny any
		if imgStr != "" {
			imgAny = imgStr
		}

		vID := jsonScalarToString(off["@id"])
		if vID == "" {
			vID = skuStr
		}
		if vID == "" {
			vID = strconv.Itoa(i + 1)
		}
		vRec := map[string]any{
			"variantId": b50VariantIDOrFallbackDeclHTML(vID, i+1),
			"sku":       skuAny,
			"title":     vTitleAny,
			"options":   vOpts,
			"price":     priceAny,
			"compareAt": nil,
			"currency":  vCurAny,
			"available": availAny,
			"grams":     nil,
			"image":     imgAny,
		}
		if barcodeStr != "" {
			vRec["barcode"] = barcodeStr
		}
		if invPol != "" {
			vRec["inventoryPolicy"] = invPol
		}
		variants = append(variants, vRec)

		statusText := "-"
		if availState == 1 {
			if invPol == "continue" {
				statusText = "Backorder / Preorder"
			} else {
				statusText = "In Stock"
			}
		} else if availState == -1 {
			statusText = "Out of Stock"
		} else if availRaw != "" {
			parts := strings.Split(availRaw, "/")
			if last := parts[len(parts)-1]; last != "" {
				statusText = last
			}
		}

		dispV := vTitleStr
		if dispV == "" {
			dispV = title
		}
		dispSKU := "-"
		if skuStr != "" {
			dispSKU = formatCommerceSKUDisplayDeclHTML(skuStr, false)
		}
		dispPrice := "-"
		if hasPrice {
			curCode := vCur
			if curCode == "" {
				curCode = "USD"
			}
			dispPrice = fmt.Sprintf("%s %.2f", curCode, priceVal)
		}
		rows = append(rows, []string{dispV, dispSKU, dispPrice, statusText})
	}

	pubAt := sanitizeCommerceTimestampDeclHTML(prodLD["releaseDate"])
	if pubAt == "" {
		pubAt = sanitizeCommerceTimestampDeclHTML(prodLD["datePublished"])
	}
	updAt := sanitizeCommerceTimestampDeclHTML(prodLD["dateModified"])
	var pubAny, updAny, vendorAny, prodTypeAny any
	if pubAt != "" {
		pubAny = pubAt
	}
	if updAt != "" {
		updAny = updAt
	}
	if brand != "" {
		vendorAny = brand
	}
	if catStr := sanitizeCommerceFieldDeclHTML(prodLD["category"], 200); catStr != "" {
		prodTypeAny = catStr
	}
	prodID := jsonScalarToString(prodLD["productID"])
	if prodID == "" {
		prodID = jsonScalarToString(prodLD["sku"])
	}
	if prodID == "" {
		prodID = handle
	}

	record := map[string]any{
		"platform":        "shopify",
		"origin":          origin,
		"productId":       prodID,
		"handle":          handle,
		"url":             ctx.u.String(),
		"title":           title,
		"vendor":          vendorAny,
		"productType":     prodTypeAny,
		"tags":            []string{},
		"descriptionText": desc,
		"publishedAt":     pubAny,
		"updatedAt":       updAny,
		"images":          []string{},
		"options":         []any{},
		"variants":        variants,
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if cleanTopSKU := sanitizeCommerceFieldDeclHTML(prodLD["sku"], 160); cleanTopSKU != "" {
		bullets = append(bullets, "- **SKU**: "+formatCommerceSKUDisplayDeclHTML(cleanTopSKU, true))
	}
	sections := []string{"# " + title}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		sections = append(sections, "## Pricing & Availability\n\n"+formatDeclarativeGFMTable([]string{"Variant", "SKU", "Price", "Status"}, rows))
	}
	if desc != "" {
		sections = append(sections, "## Description\n\n"+desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      brand,
		Markdown:    strings.Join(sections, "\n\n"),
		Records:     []map[string]any{record},
	}
}

func b50VariantIDOrFallbackDeclHTML(id string, idx1 int) string {
	if id != "" {
		return id
	}
	return strconv.Itoa(idx1)
}

func b50IsWooCommerceHTMLDeclHTML(rawHTML string) bool {
	if rawHTML == "" {
		return false
	}
	slice := rawHTML
	if len(slice) > 100_000 {
		slice = slice[:100_000]
	}
	return strings.Contains(slice, "woocommerce-page") ||
		strings.Contains(slice, "wc-block-grid") ||
		strings.Contains(slice, "/plugins/woocommerce/") ||
		strings.Contains(slice, "WooCommerce") ||
		strings.Contains(slice, "wc_add_to_cart_params") ||
		strings.Contains(slice, "/wp-json/wc/store/")
}

func b50ExtractWooCommerceProductHTMLDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !b50IsWooCommerceHTMLDeclHTML(ctx.rawHTML) {
		return nil
	}
	bodyOpen, hasBody := findOpenTagLinearDeclHTML(ctx.rawHTML, "body", nil, 0)
	isSingleProduct := (hasBody && attrHasTokenLinearDeclHTML(bodyOpen.attrStr, "class", "single-product")) ||
		b50ReWooSinglePathDeclHTML.MatchString(ctx.u.Path)
	if !isSingleProduct {
		return nil
	}

	ldObjects := extractJSONLDObjectsDeclHTML(ctx.rawHTML, 100)
	var prodLD map[string]any
	for _, o := range ldObjects {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(o)), "product") {
			prodLD = o
			break
		}
	}
	clean := stripScriptsAndStylesDeclHTML(ctx.rawHTML)

	rawTitle := ""
	if prodLD != nil {
		if nm, ok := prodLD["name"].(string); ok && strings.TrimSpace(nm) != "" {
			rawTitle = strings.TrimSpace(nm)
		}
	}
	if rawTitle == "" {
		h1Inner, _ := findElementInnerLinearDeclHTML(clean, "h1", func(a string) bool {
			return attrHasTokenLinearDeclHTML(a, "class", "product_title")
		}, 0)
		rawTitle = stripTagsInlineLinear(h1Inner)
	}
	title := sanitizeCommerceFieldDeclHTML(rawTitle, 400)
	if title == "" {
		return nil
	}

	rawSKU := ""
	if prodLD != nil {
		if sk, ok := prodLD["sku"].(string); ok && strings.TrimSpace(sk) != "" {
			rawSKU = strings.TrimSpace(sk)
		}
	}
	if rawSKU == "" {
		skuInner, _ := findElementInnerLinearDeclHTML(clean, "span", func(a string) bool {
			return attrHasTokenLinearDeclHTML(a, "class", "sku")
		}, 0)
		rawSKU = stripTagsInlineLinear(skuInner)
	}
	sku := sanitizeCommerceFieldDeclHTML(rawSKU, 160)

	var offer map[string]any
	if prodLD != nil {
		switch ov := prodLD["offers"].(type) {
		case []any:
			if len(ov) > 0 {
				offer, _ = ov[0].(map[string]any)
			}
		case map[string]any:
			offer = ov
		}
	}
	var priceVal float64
	hasPrice := false
	if offer != nil {
		if f, okF := jsonValueToFloat(offer["price"]); okF {
			priceVal = f
			hasPrice = true
		}
	}
	var currencyAny any
	currencyStr := ""
	if offer != nil {
		if cr, ok := offer["priceCurrency"].(string); ok {
			crUp := strings.ToUpper(strings.TrimSpace(cr))
			if reISOCurrency3DeclHTML.MatchString(crUp) {
				currencyStr = crUp
				currencyAny = crUp
			}
		}
	}
	availRaw := ""
	if offer != nil {
		availRaw = jsonScalarToString(offer["availability"])
	}
	var availAny any
	availState := 0
	if strings.Contains(strings.ToLower(availRaw), "instock") {
		availAny = true
		availState = 1
	} else if strings.Contains(strings.ToLower(availRaw), "outofstock") {
		availAny = false
		availState = -1
	}

	desc := ""
	if prodLD != nil {
		if dStr, ok := prodLD["description"].(string); ok {
			desc = sanitizeCommerceFieldDeclHTML(stripTagsInlineLinear(dStr), 1200)
		}
	}
	if !hasPrice && sku == "" && desc == "" {
		return nil
	}

	var ldImgRaw any
	if prodLD != nil {
		ldImgRaw = prodLD["image"]
		if arr, isA := ldImgRaw.([]any); isA && len(arr) > 0 {
			ldImgRaw = arr[0]
		}
		if m, isM := ldImgRaw.(map[string]any); isM {
			ldImgRaw = m["url"]
		}
	}
	safeImg := normalizePublicCommerceImageURLDeclHTML(ldImgRaw)
	var imgAny any
	images := []string{}
	if safeImg != "" {
		imgAny = safeImg
		images = []string{safeImg}
	}

	pubAt := ""
	updAt := ""
	if prodLD != nil {
		pubAt = sanitizeCommerceTimestampDeclHTML(prodLD["releaseDate"])
		if pubAt == "" {
			pubAt = sanitizeCommerceTimestampDeclHTML(prodLD["datePublished"])
		}
		updAt = sanitizeCommerceTimestampDeclHTML(prodLD["dateModified"])
	}
	var pubAny, updAny, skuAny, priceAny any
	if pubAt != "" {
		pubAny = pubAt
	}
	if updAt != "" {
		updAny = updAt
	}
	if sku != "" {
		skuAny = sku
	}
	if hasPrice {
		priceAny = priceVal
	}

	handle := ""
	if len(ctx.parts) > 0 {
		handle = ctx.parts[len(ctx.parts)-1]
	}
	if handle == "" {
		handle = strings.ToLower(title)
	}
	prodID := sku
	if prodID == "" {
		prodID = handle
	}
	origin := ctx.u.Scheme + "://" + strings.ToLower(ctx.u.Host)

	record := map[string]any{
		"platform":        "woocommerce",
		"origin":          origin,
		"productId":       prodID,
		"handle":          handle,
		"url":             ctx.u.String(),
		"title":           title,
		"vendor":          nil,
		"productType":     nil,
		"tags":            []string{},
		"descriptionText": desc,
		"publishedAt":     pubAny,
		"updatedAt":       updAny,
		"images":          images,
		"options":         []any{},
		"variants": []map[string]any{
			{
				"variantId": prodID,
				"sku":       skuAny,
				"title":     nil,
				"options":   []string{},
				"price":     priceAny,
				"compareAt": nil,
				"currency":  currencyAny,
				"available": availAny,
				"grams":     nil,
				"image":     imgAny,
			},
		},
	}

	var bullets []string
	if sku != "" {
		bullets = append(bullets, "- **SKU**: "+formatCommerceSKUDisplayDeclHTML(sku, true))
	}
	if hasPrice {
		curDisp := currencyStr
		if curDisp == "" {
			curDisp = "USD"
		}
		bullets = append(bullets, fmt.Sprintf("- **Price**: %s %.2f", curDisp, priceVal))
	}
	if availState == 1 {
		bullets = append(bullets, "- **Availability**: In Stock")
	} else if availState == -1 {
		bullets = append(bullets, "- **Availability**: Out of Stock")
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.u.String()},
		Records:     []map[string]any{record},
	}
}

var b50ReShopifyPathDeclHTML = newLazyRegexp(`(?i)/products/[^/]+`)

var b50ReShopifyDomainDeclHTML = newLazyRegexp(`(?i)[a-z0-9-]\.myshopify\.com\b`)

var b50ReShopifyShopVarDeclHTML = newLazyRegexp(`Shopify\.shop\s*=`)

var b50ReShopifyActiveCurDeclHTML = newLazyRegexp(`Shopify\.currency\s*=\s*\{[^}]{0,240}?"active"\s*:\s*"([A-Z]{3})"`)

var b50ReShopifyLDCurDeclHTML = newLazyRegexp(`(?i)"priceCurrency"\s*:\s*"([A-Z]{3})"`)

var b50ReShopifyProdJSONIDDeclHTML = newLazyRegexp(`(?i)^productjson\b`)

var b50ReShopifyAvailTrueDeclHTML = newLazyRegexp(`(?i)InStock|PreOrder|BackOrder|OnlineOnly`)

var b50ReShopifyAvailFalseDeclHTML = newLazyRegexp(`(?i)OutOfStock|SoldOut|Discontinued`)

var b50ReShopifyPreorderDeclHTML = newLazyRegexp(`(?i)PreOrder|BackOrder`)

var b50ReWooSinglePathDeclHTML = newLazyRegexp(`(?i)/product/[^/]+`)
