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
	case "shopify_hydrogen_html", "recharge_bold_subscriptions_html", "klaviyo_attentive_forms_html":
		out = b50Wave3StoreAddonsRunHTML(mode, rawHTML, pageURL, wave3StoreDefaultExtractorID(mode))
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

func b50Wave3StoreAddonsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if mode == "shopify_filter_apps_html" || mode == "rebuy_searchanise_html" {
		return runCompanionNoOpHTML()
	}
	if !IsWave3StoreAddonsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3StoreMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3StoreMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if !b50Wave3StoreMatchesModePrefilter(mode, rawHTML) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", baseURL, &wave3StoreNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3StoreDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "shopify_hydrogen_html":
		res = b50Wave3StoreExtractHydrogenHTML(rawHTML, baseURL, extractorID)
	case "recharge_bold_subscriptions_html":
		res = b50Wave3StoreExtractRechargeBoldHTML(rawHTML, baseURL, extractorID)
	case "aftership_tracking_html":
		res = b53Wave3StoreExtractAfterShipHTML(rawHTML, baseURL, extractorID)
	case "branded_tracking_pack_html":
		res = b53Wave3StoreExtractBrandedTrackingHTML(rawHTML, baseURL, extractorID)
	case "gorgias_reamaze_html":
		res = b53Wave3StoreExtractGorgiasReamazeHTML(rawHTML, baseURL, extractorID)
	case "klaviyo_attentive_forms_html":
		res = b50Wave3StoreExtractKlaviyoAttentiveHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

func b50Wave3StoreMatchesModePrefilter(mode, rawHTML string) bool {
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "shopify_hydrogen_html":
		return containsAnyFoldASCIIExtract(probe256K, "__remixcontext")
	case "recharge_bold_subscriptions_html":
		return containsAnyFoldASCIIExtract(rawHTML,
			"rechargecdn.com", "rechargepayments.com", "rc-widget", "rc-selling-plans",
			"variant-purchase-selector", "selling_plans_size", "selling_plan_groups",
			"boldapps.net", "bold-subscriptions", "bold_subscriptions", "bold-ro__", "bsub-widget",
		)
	case "aftership_tracking_html":
		if containsAnyFoldASCIIExtract(probe256K, "aftership") {
			return true
		}
		return containsAnyFoldASCIIExtract(rawHTML, "__next_data__") && containsAnyFoldASCIIExtract(probe256K, "tracking", "checkpoint")
	case "branded_tracking_pack_html":
		return containsAnyFoldASCIIExtract(probe256K, "narvar", "parcelpanel", "routeapp.io", "tracking.route.com", "route tracking", "malomo", "wonderment")
	case "gorgias_reamaze_html":
		return containsAnyFoldASCIIExtract(rawHTML, "gorgias.help", "gorgias-help", "reamaze.com") || containsAnyFoldASCIIExtract(probe256K, "reamaze")
	case "klaviyo_attentive_forms_html":
		return containsAnyFoldASCIIExtract(rawHTML, "static.klaviyo.com", "klaviyo.js", "klaviyo-form", "_learnq", "cdn.attn.tv", "attn.tv")
	default:
		return true
	}
}

func b50Wave3StoreCollectWindows(rawHTML string, anchors []string, back, fwd, maxHits int) string {
	if rawHTML == "" || len(anchors) == 0 || maxHits <= 0 {
		return ""
	}
	var sb strings.Builder
	hits := 0
	for _, anchor := range anchors {
		pos := 0
		for pos < len(rawHTML) && hits < maxHits {
			rel := indexFoldASCIIExtract(rawHTML[pos:], anchor)
			if rel < 0 {
				break
			}
			hit := pos + rel
			start := hit - back
			if start < 0 {
				start = 0
			}
			end := hit + fwd
			if end > len(rawHTML) {
				end = len(rawHTML)
			}
			sb.WriteString(rawHTML[start:end])
			sb.WriteByte('\n')
			hits++
			pos = hit + len(anchor)
		}
		if hits >= maxHits {
			break
		}
	}
	return sb.String()
}

func b50Wave3StoreValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(c, false) {
		return c
	}
	return ""
}

func b50Wave3StoreValidatePrice(v any) (string, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return "", false
		}
		return strconv.FormatFloat(f, 'f', 2, 64), true
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 {
			return "", false
		}
		return strconv.FormatFloat(t, 'f', 2, 64), true
	case int:
		if t < 0 {
			return "", false
		}
		return strconv.Itoa(t) + ".00", true
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return "", false
		}
		clean := strings.TrimSpace(strings.TrimLeft(s, "$€£¥"))
		clean = strings.ReplaceAll(clean, ",", "")
		f, err := strconv.ParseFloat(clean, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return "", false
		}
		return strconv.FormatFloat(f, 'f', 2, 64), true
	default:
		return "", false
	}
}

func b50Wave3StoreFormatMoneyV2(m map[string]any) string {
	if m == nil {
		return ""
	}
	priceStr, okP := b50Wave3StoreValidatePrice(m["amount"])
	if !okP {
		return ""
	}
	cur := b50Wave3StoreValidateCurrency(wave3StorePlain(m["currencyCode"], 10))
	if cur != "" {
		return cur + " " + priceStr
	}
	return priceStr
}

func b50Wave3StoreExtractHydrogenHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	slice := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	if !strings.Contains(slice, "__remixContext") {
		return nil
	}
	idx := strings.Index(slice, "__remixContext")
	if idx < 0 {
		return nil
	}
	tail := rawHTML[idx:]
	if !b50Wave3StoreContainsShopifyHydrogenToken(truncateUTF8SafeFullDocGo(tail, 1024*1024)) {
		return nil
	}
	braceRel := strings.IndexByte(tail, '{')
	if braceRel < 0 || braceRel > 48 {
		return nil
	}
	rawJSON, _, ok := ExtractBalancedJSONAt(tail, braceRel, 1024*1024)
	if !ok || rawJSON == "" || !b50Wave3StoreContainsShopifyHydrogenToken(rawJSON) {
		return nil
	}
	parsed, okP := decodeJSONWithNumbers([]byte(rawJSON))
	if !okP || parsed == nil {
		return nil
	}
	root := waveCommonAsMap(parsed)
	state := waveCommonAsMap(root["state"])
	loaderData := waveCommonAsMap(state["loaderData"])
	if len(loaderData) == 0 {
		return nil
	}
	if errs := waveCommonAsMap(state["errors"]); len(errs) > 0 && len(loaderData) <= 1 {
		// Remix error boundary without active route data
		if _, hasRootOnly := loaderData["root"]; hasRootOnly && len(loaderData) == 1 {
			return nil
		}
	}

	var shopInfo map[string]any
	var products []map[string]any
	var collections []map[string]any
	b50Wave3StoreWalkHydrogenData(loaderData, &shopInfo, &products, &collections, 0)

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	shopName := wave3StorePlain(shopInfo["name"], 160)
	shopDesc := wave3StorePlain(shopInfo["description"], 400)
	pageTitle := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.Text("title"), 220),
		shopName,
	)

	if len(products) == 0 && len(collections) == 0 && shopName == "" {
		return nil
	}

	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	md = append(md, "# "+escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(pageTitle, "Shopify Hydrogen Storefront")))
	var metaBullets []string
	if shopName != "" {
		metaBullets = append(metaBullets, "- **Store**: "+escapeDeclMarkdownBrackets(shopName))
	}
	metaBullets = append(metaBullets, "- **Framework**: Shopify Hydrogen (Remix SSR)")
	if prim := waveCommonAsMap(shopInfo["primaryDomain"]); prim != nil {
		if pu := waveCommonResolveHTTPURL(wave3StorePlain(prim["url"], 300), baseURL, true); pu != "" {
			metaBullets = append(metaBullets, "- **Domain**: "+pu)
			wave3StoreAppendLink(&links, seenLinks, pu)
		}
	}
	md = append(md, strings.Join(metaBullets, "\n"))
	if shopDesc != "" {
		md = append(md, shopDesc)
	}

	seenProd := map[string]bool{}
	var prodRows []string
	for _, p := range products {
		if len(recs) >= wave3StoreMaxRecords {
			break
		}
		pt := wave3StorePlain(p["title"], 200)
		if pt == "" {
			continue
		}
		ph := wave3StorePlain(p["handle"], 140)
		key := strings.ToLower(pt + "|" + ph)
		if seenProd[key] {
			continue
		}
		seenProd[key] = true
		vendor := wave3StorePlain(p["vendor"], 120)
		pr := waveCommonAsMap(p["priceRange"])
		price := b50Wave3StoreFormatMoneyV2(waveCommonAsMap(pr["minVariantPrice"]))
		if price == "" {
			if sv := waveCommonAsMap(p["selectedVariant"]); sv != nil {
				price = b50Wave3StoreFormatMoneyV2(waveCommonAsMap(sv["price"]))
			}
		}
		pURL := ""
		if ph != "" {
			pURL = waveCommonResolveHTTPURL("/products/"+ph, baseURL, true)
			wave3StoreAppendLink(&links, seenLinks, pURL)
		}
		titleCell := escapeDeclMarkdownBrackets(pt)
		if pURL != "" {
			titleCell = fmt.Sprintf("[%s](%s)", titleCell, pURL)
		}
		prodRows = append(prodRows, fmt.Sprintf("| %s | %s | %s |",
			titleCell, escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(vendor, "-")), wave3StoreFirstNonEmpty(price, "-")))
		rec := map[string]any{"type": "product", "title": pt}
		if ph != "" {
			rec["handle"] = ph
		}
		if vendor != "" {
			rec["vendor"] = vendor
		}
		if price != "" {
			rec["price"] = price
		}
		if pURL != "" {
			rec["url"] = pURL
		}
		recs = append(recs, rec)
	}
	if len(prodRows) > 0 {
		md = append(md, "## Products\n\n| Product | Vendor | Price |\n|---|---|---|\n"+strings.Join(prodRows, "\n"))
	}

	var colLines []string
	for i, c := range collections {
		if i >= 15 {
			break
		}
		ct := wave3StorePlain(c["title"], 160)
		if ct == "" {
			continue
		}
		ch := wave3StorePlain(c["handle"], 120)
		cURL := ""
		if ch != "" {
			cURL = waveCommonResolveHTTPURL("/collections/"+ch, baseURL, true)
			wave3StoreAppendLink(&links, seenLinks, cURL)
		}
		if cURL != "" {
			colLines = append(colLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ct), cURL))
		} else {
			colLines = append(colLines, "- "+escapeDeclMarkdownBrackets(ct))
		}
		if len(recs) < wave3StoreMaxRecords {
			recs = append(recs, map[string]any{"type": "collection", "title": ct, "handle": ch})
		}
	}
	if len(colLines) > 0 {
		md = append(md, "## Collections\n\n"+strings.Join(colLines, "\n"))
	}

	if len(recs) == 0 && shopName != "" {
		// Shop metadata present — ensure meaningful DOM content exists so empty shell is rejected
		bodyText := waveCommonCleanText(doc.Text("main"))
		if bodyText == "" {
			bodyText = waveCommonCleanText(doc.Text("body"))
		}
		if len(bodyText) < 40 && shopDesc == "" {
			return nil
		}
		recs = append(recs, map[string]any{"type": "shop", "name": shopName, "framework": "shopify-hydrogen"})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Description: shopDesc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

func b50Wave3StoreWalkHydrogenData(val any, shopInfo *map[string]any, products *[]map[string]any, collections *[]map[string]any, depth int) {
	if depth > 6 || val == nil {
		return
	}
	switch t := val.(type) {
	case map[string]any:
		if s := waveCommonAsMap(t["shop"]); s != nil && wave3StorePlain(s["name"], 120) != "" && *shopInfo == nil {
			*shopInfo = s
		}
		if p := waveCommonAsMap(t["product"]); p != nil && wave3StorePlain(p["title"], 200) != "" {
			*products = append(*products, p)
		}
		for _, arrKey := range []string{"products", "recommendedProducts", "featuredProducts", "items"} {
			if conn := waveCommonAsMap(t[arrKey]); conn != nil {
				*products = append(*products, b50Wave3StoreExtractGraphQLNodes(conn)...)
			} else if arr := wave3StoreAsSlice(t[arrKey]); len(arr) > 0 {
				for _, it := range arr {
					if m := waveCommonAsMap(it); m != nil && wave3StorePlain(m["title"], 200) != "" {
						*products = append(*products, m)
					}
				}
			}
		}
		for _, colKey := range []string{"collections", "featuredCollections"} {
			if colConn := waveCommonAsMap(t[colKey]); colConn != nil {
				*collections = append(*collections, b50Wave3StoreExtractGraphQLNodes(colConn)...)
			} else if colArr := wave3StoreAsSlice(t[colKey]); len(colArr) > 0 {
				for _, it := range colArr {
					if m := waveCommonAsMap(it); m != nil && wave3StorePlain(m["title"], 160) != "" {
						*collections = append(*collections, m)
					}
				}
			}
		}
		for k, v := range t {
			if k == "shop" || k == "product" || k == "products" || k == "recommendedProducts" || k == "featuredProducts" || k == "items" || k == "collections" || k == "featuredCollections" {
				continue
			}
			b50Wave3StoreWalkHydrogenData(v, shopInfo, products, collections, depth+1)
		}
	case []any:
		for i, it := range t {
			if i >= 20 {
				break
			}
			b50Wave3StoreWalkHydrogenData(it, shopInfo, products, collections, depth+1)
		}
	}
}

func b50Wave3StoreContainsShopifyHydrogenToken(s string) bool {
	return strings.Contains(s, "gid://shopify/") ||
		strings.Contains(s, "checkout.hydrogen.shop") ||
		strings.Contains(s, "cdn.shopify.com") ||
		strings.Contains(s, "myshopify.com") ||
		strings.Contains(s, "shopify.com")
}

func b50Wave3StoreExtractGraphQLNodes(conn map[string]any) []map[string]any {
	if conn == nil {
		return nil
	}
	var out []map[string]any
	if edges := wave3StoreAsSlice(conn["edges"]); len(edges) > 0 {
		for _, e := range edges {
			if em := waveCommonAsMap(e); em != nil {
				if node := waveCommonAsMap(em["node"]); node != nil {
					out = append(out, node)
				}
			}
		}
		return out
	}
	if nodes := wave3StoreAsSlice(conn["nodes"]); len(nodes) > 0 {
		for _, n := range nodes {
			if nm := waveCommonAsMap(n); nm != nil {
				out = append(out, nm)
			}
		}
	}
	return out
}

func b50Wave3StoreExtractRechargeBoldHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Cheap byte prefilter: must contain Recharge or Bold Subscriptions markers
	hasRechargeMarker := strings.Contains(rawHTML, "rechargecdn.com") ||
		strings.Contains(rawHTML, "rechargepayments.com") ||
		strings.Contains(rawHTML, "rc-widget") ||
		strings.Contains(rawHTML, "rc-selling-plans") ||
		strings.Contains(rawHTML, "variant-purchase-selector") ||
		strings.Contains(rawHTML, "selling_plans_size") ||
		strings.Contains(rawHTML, "selling_plan_groups")
	hasBoldMarker := strings.Contains(rawHTML, "boldapps.net") ||
		strings.Contains(rawHTML, "bold-subscriptions") ||
		strings.Contains(rawHTML, "bold_subscriptions") ||
		strings.Contains(rawHTML, "bold-ro__") ||
		strings.Contains(rawHTML, "bsub-widget")
	if !hasRechargeMarker && !hasBoldMarker {
		return nil
	}

	// Non-preemption guard: verify genuine subscription / selling-plan data is present
	// so normal Shopify PDPs without active subscriptions fall through cleanly to shopify_html.
	hasSellingPlans := false
	explicitZeroPlans := false
	if idx := indexFoldASCIIExtract(rawHTML, "selling_plans_size"); idx >= 0 {
		winEnd := idx + 64
		if winEnd > len(rawHTML) {
			winEnd = len(rawHTML)
		}
		if m := b50Wave3StoreRxSellingSize.FindStringSubmatch(rawHTML[idx:winEnd]); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				if n > 0 {
					hasSellingPlans = true
				} else {
					explicitZeroPlans = true
				}
			}
		}
	}
	if !hasSellingPlans {
		hasSellingPlans = indexFoldASCIIExtract(rawHTML, "selling_plan_groups") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "rc-option--subsave") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "bold-ro__recurring") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "bsub-widget__plan") >= 0
		if !hasSellingPlans && !explicitZeroPlans {
			probe := truncateUTF8SafeFullDocGo(rawHTML, 128*1024)
			hasSellingPlans = indexFoldASCIIExtract(probe, `data-one-time-only="false"`) >= 0 ||
				indexFoldASCIIExtract(probe, `data-one-time-only='false'`) >= 0 ||
				indexFoldASCIIExtract(probe, "subscribe & save") >= 0 ||
				indexFoldASCIIExtract(probe, "subscribe &amp; save") >= 0 ||
				indexFoldASCIIExtract(probe, "subscribe and save") >= 0 ||
				indexFoldASCIIExtract(probe, "delivery every") >= 0
		}
	}
	if !hasSellingPlans {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 512*1024)
	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.AttrOf(`meta[property="og:title"]`, "content"), 220),
		wave3StorePlain(doc.Text("title"), 220),
	)
	if title == "" {
		return nil
	}

	var provider []string
	if hasRechargeMarker {
		provider = append(provider, "Recharge")
	}
	if hasBoldMarker {
		provider = append(provider, "Bold Subscriptions")
	}

	// Extract Product context from JSON-LD + meta tags + DOM
	brand := wave3StorePlain(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 140)
	price := ""
	currency := b50Wave3StoreValidateCurrency(doc.AttrOf(`meta[property="product:price:currency"]`, "content"))
	if pMeta := doc.AttrOf(`meta[property="product:price:amount"]`, "content"); pMeta != "" {
		if pv, okP := b50Wave3StoreValidatePrice(pMeta); okP {
			price = pv
		}
	}
	sku := ""
	desc := wave3StorePlain(doc.AttrOf(`meta[name="description"]`, "content"), 500)
	availability := ""

	for _, m := range ExtractJSONLDObjects(rawHTML, 25) {
		isProduct := false
		if tp, okT := m["@type"].(string); okT && strings.EqualFold(tp, "Product") {
			isProduct = true
		} else if tps, okArr := m["@type"].([]any); okArr {
			for _, t := range tps {
				if ts, okS := t.(string); okS && strings.EqualFold(ts, "Product") {
					isProduct = true
					break
				}
			}
		}
		if !isProduct {
			continue
		}
		if pt := wave3StorePlain(m["name"], 220); pt != "" {
			title = pt
		}
		if b := waveCommonAsMap(m["brand"]); b != nil {
			brand = wave3StoreFirstNonEmpty(wave3StorePlain(b["name"], 140), brand)
		} else if bs := wave3StorePlain(m["brand"], 140); bs != "" {
			brand = bs
		}
		sku = wave3StoreFirstNonEmpty(wave3StorePlain(m["sku"], 80), sku)
		desc = wave3StoreFirstNonEmpty(wave3StorePlain(m["description"], 1200), desc)
		offers := waveCommonAsMap(m["offers"])
		if offers == nil {
			if arr := wave3StoreAsSlice(m["offers"]); len(arr) > 0 {
				offers = waveCommonAsMap(arr[0])
			}
		}
		if offers != nil {
			if pv, okP := b50Wave3StoreValidatePrice(offers["price"]); okP {
				price = pv
			} else if pv, okP := b50Wave3StoreValidatePrice(offers["lowPrice"]); okP {
				price = pv
			}
			if c := b50Wave3StoreValidateCurrency(wave3StorePlain(offers["priceCurrency"], 10)); c != "" {
				currency = c
			}
			if av := wave3StorePlain(offers["availability"], 80); av != "" {
				availability = av
			}
		}
		break
	}

	// Extract selling_plan_groups JSON if embedded
	type planItem struct {
		Group string
		Name  string
		Info  string
	}
	var plans []planItem
	seenPlan := map[string]bool{}
	if idx := strings.Index(rawHTML, `"selling_plan_groups"`); idx >= 0 {
		tail := rawHTML[idx+len(`"selling_plan_groups"`):]
		if arrStart := strings.IndexByte(tail, '['); arrStart >= 0 && arrStart < 16 {
			if rawArr, _, okArr := ExtractBalancedJSONAt(tail, arrStart, 128*1024); okArr {
				if parsedArr, okJ := decodeJSONWithNumbers([]byte(rawArr)); okJ {
					for _, g := range wave3StoreAsSlice(parsedArr) {
						gm := waveCommonAsMap(g)
						if gm == nil {
							continue
						}
						gName := wave3StorePlain(gm["name"], 120)
						for _, sp := range wave3StoreAsSlice(gm["selling_plans"]) {
							spm := waveCommonAsMap(sp)
							if spm == nil {
								continue
							}
							spName := wave3StorePlain(spm["name"], 160)
							spDesc := wave3StorePlain(spm["description"], 200)
							if spName != "" && !seenPlan[spName] {
								seenPlan[spName] = true
								plans = append(plans, planItem{Group: gName, Name: spName, Info: spDesc})
							}
						}
					}
				}
			}
		}
	}

	// Also extract DOM subscription options (Recharge/Bold selectors)
	for _, opt := range doc.Select(`variant-purchase-selector option, .rc-selling-plans option, .rc-option__label, .bold-ro__recurring-lbl, .bsub-widget__plan-header, [data-selling-plan-id]`, 25) {
		txt := waveCommonCleanText(opt.Text())
		if len(txt) < 3 || len(txt) > 160 || seenPlan[txt] {
			continue
		}
		seenPlan[txt] = true
		plans = append(plans, planItem{Group: "Subscription Option", Name: txt})
	}

	shopDomain := ""
	if idx := indexFoldASCIIExtract(rawHTML, "rechargecdn.com"); idx >= 0 {
		winEnd := idx + 256
		if winEnd > len(rawHTML) {
			winEnd = len(rawHTML)
		}
		if sm := b50Wave3StoreRxRechargeShop.FindStringSubmatch(rawHTML[idx:winEnd]); len(sm) == 2 {
			shopDomain = sm[1]
		}
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Subscription Provider**: "+strings.Join(provider, ", "))
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if price != "" {
		priceOut := price
		if currency != "" {
			priceOut = currency + " " + price
		}
		bullets = append(bullets, "- **Price**: "+priceOut)
	}
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if availability != "" {
		bullets = append(bullets, "- **Availability**: "+escapeDeclMarkdownBrackets(availability))
	}
	if shopDomain != "" {
		bullets = append(bullets, "- **Shop**: `"+shopDomain+"`")
	}
	if m := b50Wave3StoreRxSellingSize.FindStringSubmatch(rawHTML); len(m) == 2 {
		bullets = append(bullets, "- **Selling Plans Count**: "+m[1])
	}
	md = append(md, strings.Join(bullets, "\n"))

	if desc != "" {
		md = append(md, "## Product Details\n\n"+desc)
	}

	var planRecs []map[string]any
	if len(plans) > 0 {
		var rows []string
		for i, p := range plans {
			if i >= 20 {
				break
			}
			rows = append(rows, fmt.Sprintf("| %s | %s | %s |",
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(p.Group, "-")),
				escapeDeclMarkdownBrackets(p.Name),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(p.Info, "-"))))
			planRecs = append(planRecs, map[string]any{
				"group": p.Group,
				"name":  p.Name,
				"info":  p.Info,
			})
		}
		md = append(md, "## Subscription Plans\n\n| Group | Plan | Details |\n|---|---|---|\n"+strings.Join(rows, "\n"))
	}

	rec := map[string]any{
		"title":     title,
		"providers": provider,
	}
	if price != "" {
		rec["price"] = price
	}
	if currency != "" {
		rec["currency"] = currency
	}
	if len(planRecs) > 0 {
		rec["selling_plans"] = planRecs
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3StorePlain(desc, 260),
		Markdown:    strings.Join(md, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

func b50Wave3StoreExtractKlaviyoAttentiveHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Cheap byte prefilter
	hasKlaviyo := strings.Contains(rawHTML, "static.klaviyo.com") ||
		strings.Contains(rawHTML, "klaviyo.js") ||
		strings.Contains(rawHTML, "klaviyo-form") ||
		strings.Contains(rawHTML, "_learnq")
	hasAttentive := strings.Contains(rawHTML, "cdn.attn.tv") ||
		strings.Contains(rawHTML, "attn.tv")
	if !hasKlaviyo && !hasAttentive {
		return nil
	}

	// CRITICAL Alphabetical Preemption Yield:
	// "klaviyo-attentive-forms" precedes "shopify" ("s") and "woocommerce" ("w") in reg.universal!
	// MUST yield (return nil) on product/collection PDPs, commerce platforms, and Product/Article/Recipe/Event/Course/JobPosting JSON-LD pages.
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		lowPath := strings.ToLower(u.Path)
		if strings.Contains(lowPath, "/products/") || strings.Contains(lowPath, "/product/") || strings.Contains(lowPath, "/collections/") {
			return nil
		}
	}
	probe := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	if indexFoldASCIIExtract(rawHTML, "shopify.shop") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "cdn.shopify.com") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "woocommerce-") >= 0 ||
		indexFoldASCIIExtract(probe, `og:type="product"`) >= 0 ||
		indexFoldASCIIExtract(probe, `og:type='product'`) >= 0 ||
		(indexFoldASCIIExtract(probe, "og:type") >= 0 && b50Wave3StoreRxOGTypeProduct.MatchString(probe)) {
		return nil
	}
	if hasJSONLDScriptToken(rawHTML) {
		for _, obj := range ExtractJSONLDObjects(rawHTML, 40) {
			for _, t := range normalizeSchemaTypesSchemaGo(obj["@type"]) {
				switch strings.ToLower(t) {
				case "product", "productgroup", "article", "newsarticle", "blogposting", "recipe", "event", "course", "jobposting":
					return nil
				}
			}
		}
	}
	if typeProbe := b50Wave3StoreCollectWindows(rawHTML, []string{`"@type"`}, 16, 256, 20); typeProbe != "" && b50Wave3StoreRxProductJSONLD.MatchString(typeProbe) {
		return nil
	}

	// Extract read-only Klaviyo & Attentive metadata (NEVER submit forms) using bounded anchor windows
	var companyIDs []string
	seenCID := map[string]bool{}
	if cidProbe := b50Wave3StoreCollectWindows(rawHTML, []string{"klaviyo.js", "company_id=", "_learnq"}, 96, 160, 12); cidProbe != "" {
		for _, m := range b50Wave3StoreRxKlaviyoCID.FindAllStringSubmatch(cidProbe, 10) {
			cid := wave3StoreFirstNonEmpty(m[1], m[2], m[3], m[4])
			if cid != "" && !seenCID[cid] {
				seenCID[cid] = true
				companyIDs = append(companyIDs, cid)
			}
		}
	}

	var formIDs []string
	seenFID := map[string]bool{}
	if fidProbe := b50Wave3StoreCollectWindows(rawHTML, []string{"klaviyo-form"}, 32, 96, 15); fidProbe != "" {
		for _, m := range b50Wave3StoreRxKlaviyoFormID.FindAllStringSubmatch(fidProbe, 15) {
			fid := wave3StoreFirstNonEmpty(m[1], m[2])
			if fid != "" && !seenFID[fid] {
				seenFID[fid] = true
				formIDs = append(formIDs, fid)
			}
		}
	}

	var attentiveSlugs []string
	seenAtt := map[string]bool{}
	if attProbe := b50Wave3StoreCollectWindows(rawHTML, []string{"cdn.attn.tv"}, 16, 120, 10); attProbe != "" {
		for _, m := range b50Wave3StoreRxAttentiveTag.FindAllStringSubmatch(attProbe, 10) {
			slug := strings.TrimSpace(m[1])
			if slug != "" && !seenAtt[slug] {
				seenAtt[slug] = true
				attentiveSlugs = append(attentiveSlugs, slug)
			}
		}
	}

	if len(companyIDs) == 0 && len(formIDs) == 0 && len(attentiveSlugs) == 0 {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	siteTitle := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 180),
		wave3StorePlain(doc.Text("h1"), 180),
		wave3StorePlain(doc.Text("title"), 180),
		ExtractSlugTitleFromURL(baseURL),
	)
	desc := wave3StorePlain(doc.AttrOf(`meta[name="description"]`, "content"), 400)

	// Collect read-only offer / signup prompt snippets if embedded in Klaviyo/Attentive form containers
	var offerSnippets []string
	seenOffer := map[string]bool{}
	for _, sel := range []string{`[class*="klaviyo-form"]`, `[data-testid*="klaviyo"]`, `[id*="attentive"]`} {
		for _, el := range doc.Select(sel, 8) {
			txt := waveCommonCleanText(el.Text())
			if len(txt) >= 6 && len(txt) <= 240 && !seenOffer[txt] {
				seenOffer[txt] = true
				offerSnippets = append(offerSnippets, txt)
			}
		}
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(siteTitle, "Klaviyo & Attentive Onsite Metadata")))
	var bullets []string
	bullets = append(bullets, "- **Extraction Mode**: Read-only onsite marketing & signup metadata (no form submission)")
	if len(companyIDs) > 0 {
		bullets = append(bullets, "- **Klaviyo Company IDs**: `"+strings.Join(companyIDs, "`, `")+"`")
	}
	if len(formIDs) > 0 {
		bullets = append(bullets, "- **Klaviyo Form IDs**: `"+strings.Join(formIDs, "`, `")+"`")
	}
	if len(attentiveSlugs) > 0 {
		bullets = append(bullets, "- **Attentive Tag Slugs**: `"+strings.Join(attentiveSlugs, "`, `")+"`")
	}
	md = append(md, strings.Join(bullets, "\n"))
	if desc != "" {
		md = append(md, desc)
	}
	if len(offerSnippets) > 0 {
		var lines []string
		for _, o := range offerSnippets {
			lines = append(lines, "- "+escapeDeclMarkdownBrackets(o))
		}
		md = append(md, "## Onsite Signup Offers (Read-Only)\n\n"+strings.Join(lines, "\n"))
	}

	var recs []map[string]any
	if len(companyIDs) > 0 || len(formIDs) > 0 {
		recs = append(recs, map[string]any{
			"platform":    "klaviyo",
			"company_ids": companyIDs,
			"form_ids":    formIDs,
			"read_only":   true,
		})
	}
	if len(attentiveSlugs) > 0 {
		recs = append(recs, map[string]any{
			"platform":   "attentive",
			"brand_slug": attentiveSlugs[0],
			"slugs":      attentiveSlugs,
			"read_only":  true,
		})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       siteTitle,
		Description: desc,
		Markdown:    strings.Join(md, "\n\n"),
		Records:     recs,
	}
}

var b50Wave3StoreRxKlaviyoCID = newLazyRegexp(`(?i)(?:static\.klaviyo\.com/onsite/js/(?:([A-Za-z0-9]{4,16})/klaviyo\.js|klaviyo\.js\?company_id=([A-Za-z0-9]{4,16}))|[?&]company_id=([A-Za-z0-9]{4,16})|_learnq\.push\(\s*\[\s*['"]account['"]\s*,\s*['"]([A-Za-z0-9]{4,16})['"])`)

var b50Wave3StoreRxKlaviyoFormID = newLazyRegexp(`(?i)(?:data-klaviyo-form-id\s*=\s*["']([A-Za-z0-9]{4,16})["']|klaviyo-form-([A-Za-z0-9]{4,16}))`)

var b50Wave3StoreRxAttentiveTag = newLazyRegexp(`(?i)https?://cdn\.attn\.tv/([a-z0-9_-]{2,64})/dtag\.js`)

var b50Wave3StoreRxSellingSize = newLazyRegexp(`(?i)selling_plans_size\s*[:=]\s*["']?(\d+)["']?`)

var b50Wave3StoreRxRechargeShop = newLazyRegexp(`(?i)rechargecdn\.com/[^\s"'<>]*[?&]shop=([a-z0-9.-]+)`)

var b50Wave3StoreRxProductJSONLD = newLazyRegexp(`(?i)"@type"\s*:\s*(?:"(?:https?://schema\.org/)?(?:Product|ProductGroup|Article|NewsArticle|BlogPosting|Recipe|Event|Course|JobPosting)"|\[[^\]]{0,240}"(?:https?://schema\.org/)?(?:Product|ProductGroup|Article|NewsArticle|BlogPosting|Recipe|Event|Course|JobPosting)")`)

var b50Wave3StoreRxOGTypeProduct = newLazyRegexp(`(?is)<meta\b[^>]*(?:property\s*=\s*["']og:type["'][^>]*content\s*=\s*["']product["']|content\s*=\s*["']product["'][^>]*property\s*=\s*["']og:type["'])`)
