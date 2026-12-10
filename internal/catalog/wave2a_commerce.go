package catalog

import (
	"encoding/json"
	"math"
	"net/url"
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

// FormatVTEXProductJSON delegates VTEX product and variations JSON formatting to the pure-data `vtex` dslV2 manifest.
func FormatVTEXProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("vtex", rawJSON, origURL)
}

// FormatSAPOCCProductJSON delegates SAP Commerce Cloud OCC JSON formatting to the pure-data `sap-commerce-occ` dslV2 manifest.
func FormatSAPOCCProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("sap-commerce-occ", rawJSON, origURL)
}

// FormatOracleCommerceProductJSON delegates Oracle Commerce Cloud JSON formatting to the pure-data `oracle-commerce` dslV2 manifest.
func FormatOracleCommerceProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("oracle-commerce", rawJSON, origURL)
}

// FormatHCLWCSProductJSON delegates HCL WebSphere Commerce JSON formatting to the pure-data `hcl-websphere-commerce` dslV2 manifest.
func FormatHCLWCSProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("hcl-websphere-commerce", rawJSON, origURL)
}

// FormatLightspeedEcomJSON delegates Lightspeed eCom JSON formatting to the pure-data `lightspeed-ecom` dslV2 manifest.
func FormatLightspeedEcomJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("lightspeed-ecom", rawJSON, origURL)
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
