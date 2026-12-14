package catalog

// Frozen copy of the storefront page extractors that DSL v2 batch 52 replaced, for tests only. Helpers without the b52
// prefix keep their names because tests of older batches call them.

import (
	"encoding/json"
	"fmt"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"math"
	"net/url"
	"strings"
)

// b52ExtractSFCCProductHTML extracts SFCC product JSON-LD, `data-pid`, variation options, and
// geometry/specification HTML tables as a zero-network fail-open fallback.
func b52ExtractSFCCProductHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if extractorID == "" {
		extractorID = "sfcc-demandware"
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	if !IsSFCCDemandwareHTMLOrHeaders(rawHTML, nil) {
		return nil
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	doc := extract.ParseHTMLDoc(rawHTML, 2*1024*1024)

	prodLD := firstJSONLDProductCommerce(rawHTML)
	specTables := ExtractSFCCGeometryAndSpecTables(doc)

	pid := ""
	if pidNode := doc.First("[data-pid]"); pidNode != nil {
		pid = strings.TrimSpace(pidNode.AttrOrEmpty("data-pid"))
	}
	title := ""
	if prodLD != nil {
		title = SanitizeCommerceField(prodLD["name"], 400)
	}
	if title == "" {
		title = SanitizeCommerceField(doc.Text("h1.product-name, h1.pdp-title, h1"), 400)
	}
	if title == "" || (prodLD == nil && pid == "" && len(specTables) == 0) {
		return nil
	}

	brand := ""
	if prodLD != nil {
		switch b := prodLD["brand"].(type) {
		case string:
			brand = SanitizeCommerceField(b, 200)
		case map[string]any:
			brand = SanitizeCommerceField(b["name"], 200)
		}
	}
	var skuPtr *string
	if prodLD != nil {
		skuPtr = sanitizeCommerceSKU(prodLD["sku"])
	}
	if skuPtr == nil && pid != "" {
		skuPtr = sanitizeCommerceSKU(pid)
	}
	var price *float64
	var cur *string
	var avail *bool
	offers := extractJSONLDOffersList(prodLD)
	if len(offers) > 0 {
		price, cur, avail = parseJSONLDPriceOffer(offers[0])
	}
	if price == nil {
		pText := doc.Text(".prices .sales .value, .price .sales, .product-price")
		price, cur = parseCommercePriceAndCurrency(pText)
	}

	options := make([]CatalogOption, 0)
	for _, attrBox := range doc.Select("[data-attr]", 16) {
		aName := SanitizeCommerceField(attrBox.AttrOrEmpty("data-attr"), 120)
		vals := make([]string, 0)
		for _, vEl := range attrBox.Select("[data-attr-value], option", 40) {
			vt := SanitizeCommerceField(firstNonEmptyCommerce(vEl.Text(), vEl.AttrOrEmpty("data-attr-value")), 120)
			if vt != "" && !strings.EqualFold(vt, "select") {
				vals = append(vals, vt)
			}
		}
		if aName != "" && len(vals) > 0 {
			options = append(options, CatalogOption{Name: aName, Values: vals})
		}
	}

	desc := ""
	if prodLD != nil {
		desc = SanitizeCommerceField(StripTagsInlineCommerce(jsonScalarToStringCommerce(prodLD["description"])), 1200)
	}
	prodID := firstNonEmptyCommerce(pid, jsonScalarToStringCommerce(prodLD["sku"]), title)
	rec := CatalogRecord{
		Platform:        "sfcc",
		Origin:          origin,
		ProductID:       prodID,
		Handle:          prodID,
		URL:             u.String(),
		Title:           title,
		Vendor:          strPtrOrNil(brand),
		Tags:            []string{},
		DescriptionText: strPtrAlways(desc),
		Options:         options,
		Variants: []CatalogVariantRecord{
			{
				VariantID: prodID,
				SKU:       skuPtr,
				Options:   []string{},
				Price:     price,
				Currency:  cur,
				Available: avail,
			},
		},
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if skuPtr != nil {
		bullets = append(bullets, "- **SKU**: "+formatCommerceSKUDisplay(skuPtr, true))
	}
	if price != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(price, cur))
	}
	for _, opt := range options {
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", opt.Name, strings.Join(opt.Values, ", ")))
	}

	sections := []string{"# " + title}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	for _, tbl := range specTables {
		sections = append(sections, "## "+tbl.Heading+"\n\n"+FormatGFMTable(tbl.Headers, tbl.Rows))
	}
	if desc != "" {
		sections = append(sections, "## Description\n\n"+desc)
	}
	return &PostFetchSiteResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      brand,
		Description: sliceUTF16Safe(desc, 260),
		Markdown:    strings.Join(sections, "\n\n"),
		Links:       []string{u.String()},
		Records:     []CatalogRecord{rec},
	}
}

const maxWave2aCommerceJSONBytes = 4 * 1024 * 1024

const maxWave2aCommerceRecords = 25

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

func honestCommerceTitleFromURL(rawURL string) string {
	return extract.ExtractSlugTitleFromURL(rawURL)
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

func b52ExtractGenericCommerceProductHTML(rawURL, rawHTML, platform string) *PostFetchSiteResult {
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

var b52ReWave2bShift4ShopProduct = newLazyRegexp(`(?i)_p_\d+\.html(?:[?#]|$)`)

var b52ReWave2bInitialStateStart = newLazyRegexp(`(?:window\.)?__INITIAL_STATE__\s*=`)

var b52ReWave2bErrorPathHint = newLazyRegexp(`(?i)/(?:error|404|not-found|maintenance)(?:[/?#.]|$)`)

// b52IsTemplateNoiseGo rejects raw client-side template expressions (Kendo `# var ... #`, `#=`, Mustache `{{...}}`, `${...}`, `<%...%>`).
func b52IsTemplateNoiseGo(s string) bool {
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
	if b52ReWave2bErrorPathHint.MatchString(rawURL) {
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

// b52ExtractWave2bCommerceHTML handles HTML extraction for the legacy-cart and headless-commerce adapters (#14, #15).
// The other Wave 2B storefronts run on their pure-data dslV2 html routes.
func b52ExtractWave2bCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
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
		res = b52ExtractLegacyCartHTML(rawURL, rawHTML, slice)
	case "headless-commerce":
		res = b52ExtractHeadlessCommerceHTML(rawURL, rawHTML, slice)
	default:
		return nil
	}
	if res == nil || isSoftErrorOrBlockedHTMLWave2b(rawURL, rawHTML, res.Title, res.Markdown) {
		return nil
	}
	return res
}

func b52ScrubCatalogRecordTemplateNoise(rec *CatalogRecord) bool {
	if rec == nil || b52IsTemplateNoiseGo(rec.Title) {
		return false
	}
	if rec.Vendor != nil && b52IsTemplateNoiseGo(*rec.Vendor) {
		rec.Vendor = nil
	}
	if rec.DescriptionText != nil && b52IsTemplateNoiseGo(*rec.DescriptionText) {
		rec.DescriptionText = nil
	}
	for i := range rec.Variants {
		if rec.Variants[i].SKU != nil && b52IsTemplateNoiseGo(*rec.Variants[i].SKU) {
			rec.Variants[i].SKU = nil
		}
		if rec.Variants[i].Barcode != nil && b52IsTemplateNoiseGo(*rec.Variants[i].Barcode) {
			rec.Variants[i].Barcode = nil
		}
		if rec.Variants[i].Title != nil && b52IsTemplateNoiseGo(*rec.Variants[i].Title) {
			rec.Variants[i].Title = &rec.Title
		}
	}
	return true
}

func b52ExtractLegacyCartHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
	isNop := strings.Contains(slice, "nopcommerce") ||
		strings.Contains(slice, "nopCommerce") ||
		strings.Contains(slice, "addproducttocart") ||
		strings.Contains(slice, "product-specs-box")
	isShift4 := strings.Contains(slice, "3d_cart") ||
		strings.Contains(slice, "3dcart") ||
		strings.Contains(slice, "shift4shop") ||
		(strings.Contains(slice, "catalogid") && b52ReWave2bShift4ShopProduct.MatchString(rawURL)) ||
		(b52ReWave2bShift4ShopProduct.MatchString(rawURL) && strings.Contains(slice, `id="product_id"`))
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
					if k != "" && v != "" && !b52IsTemplateNoiseGo(k) && !b52IsTemplateNoiseGo(v) {
						extraSpecRows = append(extraSpecRows, []string{k, v})
					}
				}
			}
		}
	}

	domSKU := ""
	for _, sel := range []string{".sku .value", "#product_id", ".product_code"} {
		cand := SanitizeCommerceField(doc.Text(sel), 120)
		if cand != "" && !b52IsTemplateNoiseGo(cand) {
			domSKU = cand
			break
		}
	}

	if res := b52ExtractGenericCommerceProductHTML(rawURL, rawHTML, "legacy-cart"); res != nil {
		if len(res.Records) > 0 {
			if !b52ScrubCatalogRecordTemplateNoise(&res.Records[0]) {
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
	if title == "" || b52IsTemplateNoiseGo(title) {
		return nil
	}
	sku := SanitizeCommerceField(firstNonEmptyStrWave2a(jsonScalarToStringCommerce(sp["sku"]), domSKU), 120)
	if b52IsTemplateNoiseGo(sku) {
		sku = ""
	}
	brand := SanitizeCommerceField(jsonScalarToStringCommerce(sp["brand"]), 200)
	if b52IsTemplateNoiseGo(brand) {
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

func b52ExtractHeadlessCommerceHTML(rawURL, rawHTML, slice string) *PostFetchSiteResult {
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

	if res := b52ExtractGenericCommerceProductHTML(rawURL, rawHTML, "headless-commerce"); res != nil {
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
		if loc := b52ReWave2bInitialStateStart.FindStringIndex(rawHTML); loc != nil {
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
		if prodMap := b52FindBoundedHeadlessProductMap(stateRoot, 0, 250); prodMap != nil {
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

func b52FindBoundedHeadlessProductMap(node any, depth, budget int) map[string]any {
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
				if hit := b52FindBoundedHeadlessProductMap(sub, depth+1, budget-1); hit != nil {
					return hit
				}
			}
		}
	case []any:
		for i, el := range v {
			if i >= 10 {
				break
			}
			if hit := b52FindBoundedHeadlessProductMap(el, depth+1, budget-1); hit != nil {
				return hit
			}
		}
	}
	return nil
}
