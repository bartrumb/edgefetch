package catalog

import (
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// Frozen copy of the Go formatters that DSL v2 batch 48 replaced, for dsl_v2_batch48_parity_test.go only. Shared helpers
// that other storefront formatters still use are called, not copied.
//
// Intended differences between this Go and the specs:
//   - The platform marker is searched in the whole body without case. The Go read the first 150 KB with case.
//   - Every price that can be read gets its currency sign or code ("R$", "HK$" and priceSpecification included); a
//     negative price is no price; a price of 0 is printed for Microdata too.
//   - A Microdata product without a name takes the page heading. The Go refused it.
//   - The offer that is in stock and has a price is used for every field; the Go could mix fields of several offers. A
//     product whose offers hold no price keeps its name and brand.
//   - A GTIN-8 equal to the SKU is the shop's own number, not a GTIN. The Microdata MPN is no longer called a SKU.
//   - Added facts: availability, category, MPN, color, material, rating, variants, specifications, part numbers and all
//     images (lists, ImageObject and relative addresses). SmartEtailing pages with only a spec table get a record.
//   - SKU and MPN are printed and recorded as the shop wrote them. The Go put Markdown escapes into them ("A\_1").
//   - Each other field is escaped once. The Go escaped some once and others twice.
func b48LegacyExtractWave2aCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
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
	return b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, extractorID)
}

func b48LegacyExtractSmartEtailingHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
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

	res := b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, extractorID)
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

func b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, platform string) *PostFetchSiteResult {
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

func b48LegacyExtractEcwidHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "app.ecwid.com/script.js") ||
		strings.Contains(slice, "xProductBrowser") ||
		strings.Contains(slice, "ecwid-product") ||
		strings.Contains(slice, "data-ecwid-") ||
		strings.Contains(slice, "ecwid.com/store/") ||
		strings.Contains(slice, "ecwid-productBrowser-")
	if !hasMarker {
		return nil
	}
	if res := b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, "ecwid"); res != nil {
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

func b48LegacyIsExcludedBigCartelHost(rawURL string) bool {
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

func b48LegacyExtractBigCartelHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	if b48LegacyIsExcludedBigCartelHost(rawURL) {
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
	return b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, "big-cartel")
}

func b48LegacyExtractSpreeSolidusHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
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
	return b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, "spree-solidus")
}

func b48LegacyExtractSaleorHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	hasMarker := strings.Contains(slice, "saleor.cloud") ||
		strings.Contains(slice, "saleor-storefront") ||
		strings.Contains(slice, "@saleor/") ||
		(strings.Contains(strings.ToLower(rawURL), "saleor.") &&
			(strings.Contains(slice, "application/ld+json") || strings.Contains(slice, "itemscope")))
	if !hasMarker {
		return nil
	}
	return b48LegacyExtractGenericCommerceProductHTML(rawURL, rawHTML, "saleor")
}

// Helpers that only the frozen tests still use.

func intPtrWave2aCommerce(n int) *int {
	v := n
	return &v
}

func boolPtrWave2aCommerce(b bool) *bool {
	v := b
	return &v
}

func boolPtr(b bool) *bool { return &b }
