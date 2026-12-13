package catalog

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// Frozen copy of the storefront page extractors that DSL v2 batch 50 replaced, for dsl_v2_batch50_parity_test.go only.

func b50ExtractSquarespaceCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if extractorID == "" {
		extractorID = "squarespace-commerce"
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	if !IsSquarespaceCommerceHTMLOrHeaders(rawHTML, nil) {
		return nil
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)

	if prodLD := firstJSONLDProductCommerce(rawHTML); prodLD != nil {
		title := SanitizeCommerceField(prodLD["name"], 400)
		// Squarespace JSON-LD `name` is the SEO title (`Product | Tagline — Site`); the product block's own
		// heading is the clean product name when the theme renders it.
		if strings.Contains(rawHTML, "product-title") || strings.Contains(rawHTML, "ProductItem-details-title") {
			if h := SanitizeCommerceField(extract.ParseHTMLDoc(rawHTML, 2*1024*1024).Text("h1.ProductItem-details-title, h1.product-title"), 400); h != "" {
				title = h
			}
		}
		if title != "" {
			offers := extractJSONLDOffersList(prodLD)
			var price *float64
			var cur *string
			var avail *bool
			if len(offers) > 0 {
				price, cur, avail = parseJSONLDPriceOffer(offers[0])
			}
			skuPtr := sanitizeCommerceSKU(prodLD["sku"])
			desc := SanitizeCommerceField(StripTagsInlineCommerce(jsonScalarToStringCommerce(prodLD["description"])), 1200)
			if price != nil || skuPtr != nil || desc != "" {
				rec := CatalogRecord{
					Platform:        "squarespace",
					Origin:          origin,
					ProductID:       firstNonEmptyCommerce(jsonScalarToStringCommerce(prodLD["sku"]), title),
					Handle:          strings.Trim(u.Path, "/"),
					URL:             u.String(),
					Title:           title,
					Tags:            []string{},
					DescriptionText: strPtrAlways(desc),
					Options:         []CatalogOption{},
					Variants: []CatalogVariantRecord{
						{
							VariantID: "1",
							SKU:       skuPtr,
							Options:   []string{},
							Price:     price,
							Currency:  cur,
							Available: avail,
						},
					},
				}
				rows := [][]string{{
					title,
					formatCommerceSKUDisplay(skuPtr, false),
					formatGenericMoneyDisplay(price, cur),
				}}
				sections := []string{"# " + title, FormatGFMTable([]string{"Product", "SKU", "Price"}, rows)}
				if desc != "" {
					sections = append(sections, "## Description\n\n"+desc)
				}
				return &PostFetchSiteResult{
					ExtractorID: extractorID,
					Title:       title,
					Description: sliceUTF16Safe(desc, 260),
					Markdown:    strings.Join(sections, "\n\n"),
					Links:       []string{u.String()},
					Records:     []CatalogRecord{rec},
				}
			}
		}
	}

	doc := extract.ParseHTMLDoc(rawHTML, 2*1024*1024)
	cards := doc.Select(".ProductList-item, .product-item, .grid-item", 60)
	if len(cards) == 0 {
		return nil
	}
	records := make([]CatalogRecord, 0, len(cards))
	rows := make([][]string, 0, len(cards))
	links := make([]string, 0, len(cards))
	for idx, card := range cards {
		name := SanitizeCommerceField(card.Text(".ProductList-title, .grid-title, .product-title, h2, h3"), 300)
		if name == "" {
			continue
		}
		href := ""
		if a := card.First("a[href]"); a != nil {
			href = a.AttrOrEmpty("href")
		}
		itemURL := resolveSafeSameOriginOrPublicHTTPS(href, u)
		if itemURL == "" {
			itemURL = u.String()
		} else {
			links = append(links, itemURL)
		}
		priceText := card.Text(".product-price, .sqs-money-native, .ProductList-price")
		price, cur := parseCommercePriceAndCurrency(priceText)
		pid := strings.TrimSpace(card.AttrOrEmpty("data-item-id"))
		if pid == "" {
			pid = strconv.Itoa(idx + 1)
		}
		records = append(records, CatalogRecord{
			Platform:  "squarespace",
			Origin:    origin,
			ProductID: pid,
			Handle:    pid,
			URL:       itemURL,
			Title:     name,
			Tags:      []string{},
			Options:   []CatalogOption{},
			Variants: []CatalogVariantRecord{
				{VariantID: pid, Options: []string{}, Price: price, Currency: cur},
			},
		})
		rows = append(rows, []string{FormatMarkdownLinkCommerce(name, itemURL), formatGenericMoneyDisplay(price, cur)})
	}
	if len(records) == 0 {
		return nil
	}
	title := SanitizeCommerceField(doc.Text("h1"), 300)
	if title == "" {
		title = fmt.Sprintf("%s — Squarespace Store", strings.ToLower(u.Hostname()))
	}
	return &PostFetchSiteResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + title + "\n\n" + FormatGFMTable([]string{"Product", "Price"}, rows),
		Links:       links,
		Records:     records,
	}
}

func b50ExtractWave2bCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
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
	case "wix-stores":
		res = b50ExtractWixStoresHTML(rawURL, rawHTML, slice)
	case "square-online":
		res = b50ExtractSquareOnlineHTML(rawURL, rawHTML, slice)
	case "medusa":
		res = b50ExtractMedusaHTML(rawURL, rawHTML, slice)
	case "prestashop":
		res = b50ExtractPrestaShopHTML(rawURL, rawHTML, slice)
	default:
		return nil
	}
	if res == nil || isSoftErrorOrBlockedHTMLWave2b(rawURL, rawHTML, res.Title, res.Markdown) {
		return nil
	}
	return res
}

func b50ExtractWixStoresHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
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
								if res := b50BuildWixStoresWarmupResult(rawURL, rawHTML, prod); res != nil {
									return res
								}
							}
						}
					}
				}
			}
		}
	}

	return b50ExtractGenericCommerceProductHTML(rawURL, rawHTML, "wix-stores")
}

func b50BuildWixStoresWarmupResult(rawURL, rawHTML string, prod map[string]any) *PostFetchSiteResult {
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

func b50ExtractSquareOnlineHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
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
	if res := b50ExtractGenericCommerceProductHTML(rawURL, rawHTML, "square-online"); res != nil {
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

func b50ExtractMedusaHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "_medusa_") ||
		strings.Contains(slice, "medusajs") ||
		(strings.Contains(rawHTML, "prod_01") && strings.Contains(rawHTML, "variant_01")) ||
		(strings.Contains(rawHTML, `data-testid="product-title"`) && (strings.Contains(rawHTML, `\"variants\":`) || strings.Contains(rawHTML, `\"handle\":`))) ||
		(strings.Contains(rawHTML, `data-testid='product-title'`) && strings.Contains(rawHTML, `\"variants\":`))
	if !hasMarker {
		return nil
	}
	if res := b50ExtractGenericCommerceProductHTML(rawURL, rawHTML, "medusa"); res != nil {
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

func b50ExtractPrestaShopHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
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

	res := b50ExtractGenericCommerceProductHTML(rawURL, rawHTML, "prestashop")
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

func b50ExtractGenericCommerceProductHTML(rawURL, rawHTML, platform string) *PostFetchSiteResult {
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

var (
	reWave2bPrestaShopDataProd        = newLazyRegexp(`(?i)\bdata-product\s*=\s*["']`)
	reWave2bMedusaRSCHandle           = newLazyRegexp(`\\"handle\\":\\"([A-Za-z0-9_.-]{1,160})\\"`)
	reWave2bMedusaRSCTitle            = newLazyRegexp(`\\"title\\":\\"([^\\"]{1,240})\\"`)
	reWave2bMedusaRSCSKU              = newLazyRegexp(`\\"sku\\":\\"([^\\"]{1,120})\\"`)
	reWave2bMedusaRSCBarcode          = newLazyRegexp(`\\"(?:barcode|ean|upc)\\":\\"([0-9]{8,14})\\"`)
	reWave2bMedusaRSCCalculatedAmount = newLazyRegexp(`\\"calculated_amount\\":(\d+(?:\.\d+)?)`)
	reWave2bMedusaRSCAmount           = newLazyRegexp(`\\"amount\\":(\d+(?:\.\d+)?)`)
	reWave2bMedusaRSCCurrency         = newLazyRegexp(`\\"currency_code\\":\\"([a-zA-Z]{3})\\"`)
	reWave2bMedusaRSCThumb            = newLazyRegexp(`\\"thumbnail\\":\\"(https://[^\\"]{4,400})\\"`)
	reWave2bBootstrapStateStart       = newLazyRegexp(`(?:window\.)?__BOOTSTRAP_STATE__\s*=`)
)
