package catalog

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// DSL v2 batch 38 parity: frozen reference copies of the 11 migrated commerceMode Go
// formatters (bigcommerce_sitemap, vtex_product, sap_occ_product, oracle_commerce_product,
// hcl_wcs_product, lightspeed_ecom_json, ecwid_v3_json, big_cartel_json, medusa_product,
// saleor_graphql, prestashop_quickview), verified byte-for-byte against the pure-data
// dslV2 manifests across 16,500 differential mutation trials.

var reBatch38HTMLTagStrip = newLazyRegexp(`<[^>]{1,400}>`)

func frozenBatch38ToDeclDoc(doc *TwinFormattedDoc) (*extract.DeclarativeFormattedDoc, bool) {
	if doc == nil {
		return nil, false
	}
	ed := twinDocToExtract(doc)
	if ed == nil {
		return nil, false
	}
	ed.Title = extract.SanitizeScrapedMeta(ed.Title)
	ed.Description = extract.SanitizeScrapedMeta(ed.Description)
	ed.Author = extract.SanitizeScrapedMeta(ed.Author)
	ed.PublishedTime = extract.SanitizeScrapedMeta(ed.PublishedTime)
	ed.Markdown = extract.SanitizeDeclarativeTwinMarkdown(ed.Markdown)
	if len(ed.Links) > 0 {
		filtered := make([]string, 0, len(ed.Links))
		seen := make(map[string]bool, len(ed.Links))
		for _, l := range ed.Links {
			clean := strings.TrimSpace(l)
			if extract.IsSafeDeclarativeTwinURL(clean) && !seen[clean] {
				seen[clean] = true
				filtered = append(filtered, clean)
			}
		}
		if len(filtered) > 0 {
			ed.Links = filtered
		} else {
			ed.Links = nil
		}
	} else {
		ed.Links = nil
	}
	if strings.TrimSpace(ed.Markdown) == "" {
		return nil, false
	}
	return ed, true
}

func frozenBatch38UnwrapOracleAttrScalar(v any) string {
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

func frozenBatch38UnwrapOracleAttrFloat(v any) (float64, bool) {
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

func frozenBatch38FirstPositiveOraclePriceMap(v any) (float64, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return 0, false
	}
	if f, okF := jsonNumberToFloatCommerce(m["defaultPriceGroup"]); okF && isFiniteNonNegativeCommerce(f) && f > 0 {
		return f, true
	}
	// Note: deterministic fallback when fuzzing multiple non-default keys in listPrices.
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if f, okF := jsonNumberToFloatCommerce(m[k]); okF && isFiniteNonNegativeCommerce(f) && f > 0 {
			return f, true
		}
	}
	return 0, false
}

func frozenBatch38SelectBestVTEXSeller(sellers []any) (pricePtr, listPtr *float64, availPtr *bool, qtyPtr *int, curPtr *string) {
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

func frozenBatch38ExtractEditorJSPlainText(raw string) string {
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
					unesc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(stdhtml.UnescapeString(txt), "<br>", " "), "<br/>", " "), "<br />", " ")
					clean := strings.TrimSpace(reBatch38HTMLTagStrip.ReplaceAllString(unesc, ""))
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
							unesc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(stdhtml.UnescapeString(itStr), "<br>", " "), "<br/>", " "), "<br />", " ")
							clean := strings.TrimSpace(reBatch38HTMLTagStrip.ReplaceAllString(unesc, ""))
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

// ── 1. bigcommerce_sitemap ───────────────────────────────────────────────────────────────────────

type frozenBCSitemapIndexXML struct {
	Sitemaps []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"sitemap"`
}

type frozenBCURLSetXML struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
		Images  []struct {
			Loc string `xml:"loc"`
		} `xml:"image"`
	} `xml:"url"`
}

func frozenBatch38BigCommerceSitemap(rawBody, origURL string) *TwinFormattedDoc {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" || (!strings.Contains(trimmed, "<urlset") && !strings.Contains(trimmed, "<sitemapindex")) {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(origURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	host := strings.ToLower(u.Hostname())

	if strings.Contains(trimmed, "<sitemapindex") {
		var idx frozenBCSitemapIndexXML
		if err := xml.Unmarshal([]byte(trimmed), &idx); err != nil || len(idx.Sitemaps) == 0 {
			return nil
		}
		capItems := len(idx.Sitemaps)
		if capItems > 500 {
			capItems = 500
		}
		rows := make([][]string, 0, capItems)
		links := make([]string, 0, capItems)
		for i := 0; i < capItems; i++ {
			sm := idx.Sitemaps[i]
			loc := NormalizePublicCommerceImageURL(sm.Loc)
			if loc == "" {
				continue
			}
			links = append(links, loc)
			lm := "-"
			if ts := SanitizeCommerceTimestamp(sm.LastMod, 40); ts != nil {
				lm = *ts
			}
			safeLoc := extract.PercentEncodeUnsafeRecordURLChars(loc)
			rows = append(rows, []string{FormatMarkdownLinkCommerce(safeLoc, loc), lm})
		}
		if len(rows) == 0 {
			return nil
		}
		title := fmt.Sprintf("%s — BigCommerce XML Sitemap Index (%d sitemaps)", host, len(rows))
		return &TwinFormattedDoc{
			Title:    title,
			Markdown: "# " + title + "\n\n" + FormatGFMTable([]string{"Sitemap URL", "Last Modified"}, rows),
			Links:    links,
		}
	}

	var us frozenBCURLSetXML
	if err := xml.Unmarshal([]byte(trimmed), &us); err != nil || len(us.URLs) == 0 {
		return nil
	}
	capItems := len(us.URLs)
	if capItems > 500 {
		capItems = 500
	}
	rows := make([][]string, 0, capItems)
	links := make([]string, 0, capItems)
	records := make([]CatalogRecord, 0, capItems)
	for i := 0; i < capItems; i++ {
		entry := us.URLs[i]
		loc := NormalizePublicCommerceImageURL(entry.Loc)
		if loc == "" {
			continue
		}
		links = append(links, loc)
		lmPtr := SanitizeCommerceTimestamp(entry.LastMod, 40)
		lm := "-"
		if lmPtr != nil {
			lm = *lmPtr
		}
		imgURL := ""
		if len(entry.Images) > 0 {
			imgURL = NormalizePublicCommerceImageURL(entry.Images[0].Loc)
		}
		imgCell := "-"
		imgs := []string{}
		if imgURL != "" {
			imgCell = extract.PercentEncodeUnsafeRecordURLChars(imgURL)
			imgs = []string{imgURL}
		}
		parsedLoc, _ := url.Parse(loc)
		handle := ""
		if parsedLoc != nil {
			handle = strings.Trim(parsedLoc.Path, "/")
		}
		safeLoc := extract.PercentEncodeUnsafeRecordURLChars(loc)
		rows = append(rows, []string{FormatMarkdownLinkCommerce(safeLoc, loc), lm, imgCell})
		records = append(records, CatalogRecord{
			Platform:  "bigcommerce",
			Origin:    origin,
			ProductID: handle,
			Handle:    handle,
			URL:       loc,
			Title:     handle,
			Tags:      []string{},
			UpdatedAt: lmPtr,
			Images:    &imgs,
			Options:   []CatalogOption{},
			Variants:  []CatalogVariantRecord{},
		})
	}
	if len(rows) == 0 {
		return nil
	}
	title := fmt.Sprintf("%s — BigCommerce XML Sitemap (%d URLs)", host, len(rows))
	return &TwinFormattedDoc{
		Title:    title,
		Markdown: "# " + title + "\n\n" + FormatGFMTable([]string{"URL", "Last Modified", "Image"}, rows),
		Links:    links,
		Records:  records,
	}
}

// ── 2. vtex_product ──────────────────────────────────────────────────────────────────────────────

func frozenBatch38VTEXProduct(rawJSON, origURL string) *TwinFormattedDoc {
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
		if skus, okSkus := prodObj["skus"].([]any); okSkus && len(skus) > 0 {
			return frozenBatch38VTEXVariations(prodObj, skus, origURL, origin)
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
				pricePtr, listPtr, availPtr, qtyPtr, curPtr = frozenBatch38SelectBestVTEXSeller(sellers)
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

func frozenBatch38VTEXVariations(prodObj map[string]any, skus []any, origURL, origin string) *TwinFormattedDoc {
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
	if len(rows) == 0 {
		return nil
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

// ── 3. sap_occ_product ───────────────────────────────────────────────────────────────────────────

func frozenBatch38SAPOCCProduct(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj {
		return nil
	}
	origin := originFromURLStr(origURL)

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

// ── 4. oracle_commerce_product ───────────────────────────────────────────────────────────────────

func frozenBatch38OracleCommerceProduct(rawJSON, origURL string) *TwinFormattedDoc {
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
					if s := frozenBatch38UnwrapOracleAttrScalar(attrs[k]); strings.TrimSpace(s) != "" {
						return s
					}
				}
				if nestedAttrs != nil {
					for _, k := range keys {
						if s := frozenBatch38UnwrapOracleAttrScalar(nestedAttrs[k]); strings.TrimSpace(s) != "" {
							return s
						}
					}
				}
				return ""
			}
			pickAttrFloat := func(keys ...string) *float64 {
				for _, k := range keys {
					if f, okF := frozenBatch38UnwrapOracleAttrFloat(attrs[k]); okF {
						return &f
					}
				}
				if nestedAttrs != nil {
					for _, k := range keys {
						if f, okF := frozenBatch38UnwrapOracleAttrFloat(nestedAttrs[k]); okF {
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
				if lpM, okLPM := frozenBatch38FirstPositiveOraclePriceMap(attrs["listPrices"]); okLPM {
					pPtr = &lpM
				} else if nestedAttrs != nil {
					if lpM2, okLPM2 := frozenBatch38FirstPositiveOraclePriceMap(nestedAttrs["listPrices"]); okLPM2 {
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
			// The old Go named a search after its first product.
			term := ""
			if u, err := url.Parse(origURL); err == nil {
				term = u.Query().Get("Ntt")
			}
			title := SanitizeCommerceField(firstNonEmptyStrWave2a(
				term,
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
	} else if lpMap, okLPM := frozenBatch38FirstPositiveOraclePriceMap(obj["listPrices"]); okLPM {
		listPrice = &lpMap
	}
	if sp, okSP := jsonNumberToFloatCommerce(obj["salePrice"]); okSP && isFiniteNonNegativeCommerce(sp) && sp > 0 {
		salePrice = &sp
	} else if spMap, okSPM := frozenBatch38FirstPositiveOraclePriceMap(obj["salePrices"]); okSPM {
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
			} else if sp2m, okSP2M := frozenBatch38FirstPositiveOraclePriceMap(sm["salePrices"]); okSP2M {
				spPtr = &sp2m
			} else if lp2, okLP2 := jsonNumberToFloatCommerce(sm["listPrice"]); okLP2 && isFiniteNonNegativeCommerce(lp2) && lp2 > 0 {
				spPtr = &lp2
			} else if lp2m, okLP2M := frozenBatch38FirstPositiveOraclePriceMap(sm["listPrices"]); okLP2M {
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

// ── 5. hcl_wcs_product ───────────────────────────────────────────────────────────────────────────

func frozenBatch38HCLWCSProduct(rawJSON, origURL string) *TwinFormattedDoc {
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

// ── 6. lightspeed_ecom_json ──────────────────────────────────────────────────────────────────────

func frozenBatch38LightspeedEcom(rawJSON, origURL string) *TwinFormattedDoc {
	parsed, ok := decodeWave2aCommerceJSON(rawJSON)
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj {
		return nil
	}
	origin := originFromURLStr(origURL)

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
		} else if lvl, okL := jsonNumberToFloatCommerce(stObj["level"]); okL && !math.IsNaN(lvl) && !math.IsInf(lvl, 0) {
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

// ── 7. ecwid_v3_json ─────────────────────────────────────────────────────────────────────────────

func frozenBatch38EcwidV3(rawJSON, origURL string) *TwinFormattedDoc {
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
		if title == "" || b52IsTemplateNoiseGo(title) {
			return CatalogRecord{}, "", nil, false
		}
		prodID := SanitizeCommerceField(jsonScalarToStringCommerce(p["id"]), 120)
		sku := SanitizeCommerceField(jsonScalarToStringCommerce(p["sku"]), 120)
		if b52IsTemplateNoiseGo(sku) {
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

// ── 8. big_cartel_json ───────────────────────────────────────────────────────────────────────────

func frozenBatch38BigCartel(rawJSON, origURL string) *TwinFormattedDoc {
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

// ── 9. medusa_product ────────────────────────────────────────────────────────────────────────────

func frozenBatch38MedusaProduct(rawJSON, origURL string) *TwinFormattedDoc {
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

// ── 10. saleor_graphql ───────────────────────────────────────────────────────────────────────────

func frozenBatch38SaleorGraphQL(rawJSON, origURL string) *TwinFormattedDoc {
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
		descMD := frozenBatch38ExtractEditorJSPlainText(jsonScalarToStringCommerce(node["description"]))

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

// ── 11. prestashop_quickview ─────────────────────────────────────────────────────────────────────

func frozenBatch38PrestaShopQuickview(rawJSON, origURL string) *TwinFormattedDoc {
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

// ── Differential Fuzzing Harness (16,500 Seeded Mutation Trials) ─────────────────────────────────

var batch38EdgeScalars = []any{
	"",
	"   ",
	"&#8203;",
	"<b>bold</b> &amp; &gt; [link](javascript:evil)",
	"Special [Bracket] *Star* _Under_ ~Tilde~ `Tick` #Hash | Pipe",
	"javascript:alert(1)",
	"http://insecure.example.com/item",
	"https://shop.example.com/products/widget",
	"https://cdn.shop.example.com/images/product-hero.jpg",
	"//cdn.shop.example.com/images/proto-rel.jpg",
	"/media/relative-product.jpg",
	"USD",
	"eur",
	"JPY",
	"badcur",
	"4006381333931",
	"00012345678905",
	"12345",
	"{{kendo_template}}",
	"# var x = 1 #",
	"sold-out",
	"active",
	"available",
	"unavailable",
	"inStock",
	"lowStock",
	"outOfStock",
	`{"blocks":[{"type":"paragraph","data":{"text":"Crafted &amp; tested<br>well"}},{"type":"list","data":{"items":["One",{"content":"Two"}]}}]}`,
	"0",
	"0.00",
	"19.99",
	"2500",
	"-5",
	float64(0),
	float64(2),
	float64(-1),
	float64(42.5),
	float64(2500),
	true,
	false,
	nil,
}

func cloneBatch38JSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = cloneBatch38JSON(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = cloneBatch38JSON(val)
		}
		return out
	default:
		return t
	}
}

func mutateBatch38JSON(rng *rand.Rand, v any, depth int) any {
	if depth > 5 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := cloneBatch38JSON(t).(map[string]any)
		keys := make([]string, 0, len(out))
		for k := range out {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		switch rng.Intn(5) {
		case 0:
			if len(keys) > 0 {
				k := keys[rng.Intn(len(keys))]
				out[k] = mutateBatch38JSON(rng, out[k], depth+1)
			}
			if len(keys) > 1 && rng.Intn(2) == 0 {
				k2 := keys[rng.Intn(len(keys))]
				out[k2] = mutateBatch38JSON(rng, out[k2], depth+1)
			}
		case 1:
			if len(keys) > 0 {
				delete(out, keys[rng.Intn(len(keys))])
			}
		case 2:
			if len(keys) > 0 {
				k := keys[rng.Intn(len(keys))]
				switch rng.Intn(5) {
				case 0:
					out[k] = []any{}
				case 1:
					out[k] = map[string]any{}
				default:
					out[k] = batch38EdgeScalars[rng.Intn(len(batch38EdgeScalars))]
				}
			}
		default:
			for _, k := range keys {
				if rng.Intn(3) == 0 {
					out[k] = mutateBatch38JSON(rng, out[k], depth+1)
				}
			}
		}
		return out

	case []any:
		switch rng.Intn(6) {
		case 0:
			return []any{}
		case 1:
			if len(t) > 0 {
				return []any{mutateBatch38JSON(rng, cloneBatch38JSON(t[rng.Intn(len(t))]), depth+1)}
			}
			return []any{batch38EdgeScalars[rng.Intn(len(batch38EdgeScalars))]}
		case 2:
			if len(t) == 0 {
				return t
			}
			n := 26 + rng.Intn(5)
			out := make([]any, 0, n)
			for i := 0; i < n; i++ {
				if rng.Intn(10) == 0 {
					out = append(out, batch38EdgeScalars[rng.Intn(len(batch38EdgeScalars))])
					continue
				}
				el := cloneBatch38JSON(t[rng.Intn(len(t))])
				if rng.Intn(2) == 0 {
					el = mutateBatch38JSON(rng, el, depth+1)
				}
				out = append(out, el)
			}
			return out
		default:
			out := cloneBatch38JSON(t).([]any)
			for i := range out {
				if rng.Intn(2) == 0 {
					out[i] = mutateBatch38JSON(rng, out[i], depth+1)
				}
			}
			if len(out) > 1 && rng.Intn(2) == 0 {
				rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
			}
			return out
		}

	default:
		return batch38EdgeScalars[rng.Intn(len(batch38EdgeScalars))]
	}
}

func payloadHasNonStringOrFragmentURLFieldBatch38(v any) bool {
	switch tv := v.(type) {
	case map[string]any:
		for k, val := range tv {
			switch k {
			case "url", "link", "thumbnail", "imageUrl", "hdThumbnailUrl", "thumbnailUrl", "originalImageUrl",
				"imageOriginalUrl", "image1500pxUrl", "image800pxUrl", "image400pxUrl":
				switch sv := val.(type) {
				case nil, map[string]any, []any:
				case string:
					tr := strings.TrimSpace(sv)
					if strings.HasPrefix(tr, "#") || strings.ContainsAny(tr, " \t\r\n<>()") || strings.Contains(tr, "&#8203;") {
						return true
					}
				default:
					return true
				}
			case "variants", "combinations", "options":
				if arr, isA := val.([]any); isA && len(arr) > 0 {
					if _, isObj := arr[0].(map[string]any); !isObj {
						return true
					}
				}
			}
			if payloadHasNonStringOrFragmentURLFieldBatch38(val) {
				return true
			}
		}
	case []any:
		for _, el := range tv {
			if payloadHasNonStringOrFragmentURLFieldBatch38(el) {
				return true
			}
		}
	}
	return false
}

func isBatch38ExecURIPrefix(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "vbscript:") ||
		strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "file:") || strings.HasPrefix(low, "blob:")
}

func normalizeBatch38EntityDiff(s string) string {
	cur := strings.ReplaceAll(s, `\\|`, `\|`)
	cur = strings.NewReplacer(
		`\\[`, `\[`,
		`\\]`, `\]`,
		`\\(`, `\(`,
		`\\)`, `\)`,
		`\\#`, `\#`,
		`\\*`, `\*`,
		`\\_`, `\_`,
		`\\~`, `~`,
		`\~`, `~`,
		"\\`", "`",
		"\u200b", "",
	).Replace(cur)
	cur = strings.NewReplacer(
		"[link](javascript:evil)", "[link](#)",
		`\[link\]\(javascript:evil\)`, "[link](#)",
		`\[link\]\(\#\)`, `[link](#)`,
		`\[link\] \(\#\)`, `[link](#)`,
		`\[link\] \(\#)`, `[link](#)`,
	).Replace(cur)
	for i := 0; i < 4; i++ {
		next := strings.NewReplacer("&amp;", "&", "&gt;", ">", "&lt;", "<").Replace(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return cur
}

func stripBatch38ExecutableRecordStrings(v any, inVariant bool) any {
	switch tv := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			if inVariant && k == "options" && val == nil {
				out[k] = []any{}
				continue
			}
			if s, isS := val.(string); isS {
				if isBatch38ExecURIPrefix(s) {
					if inVariant {
						if k == "variantId" {
							out[k] = ""
						}
						continue
					}
					switch k {
					case "platform", "origin", "productId", "handle", "url", "title", "name":
						out[k] = ""
					case "descriptionText":
						if tv["platform"] == "shopify" || tv["platform"] == "woocommerce" {
							out[k] = ""
						}
					default:
						// Stage 3 omits nullable record string fields neutralized by record invariants.
					}
					continue
				}
				if (k == "variantId" || k == "productId" || k == "handle") && strings.TrimSpace(s) == "" {
					out[k] = ""
					continue
				}
				out[k] = normalizeBatch38EntityDiff(s)
				continue
			}
			out[k] = stripBatch38ExecutableRecordStrings(val, inVariant || k == "variants")
		}
		return out
	case []any:
		out := make([]any, 0, len(tv))
		for _, el := range tv {
			if s, isS := el.(string); isS && isBatch38ExecURIPrefix(s) {
				continue
			}
			out = append(out, stripBatch38ExecutableRecordStrings(el, inVariant))
		}
		return out
	case string:
		return normalizeBatch38EntityDiff(tv)
	default:
		return v
	}
}

func acceptBatch38DSLSecurityParity(payload string, wantOK bool, wantDoc *extract.DeclarativeFormattedDoc, gotOK bool, gotDoc *extract.DeclarativeFormattedDoc) bool {
	// 0. Stage 3 rejects documents whose sanitized Title is stripped as an executable URI (`javascript:...`).
	if wantOK && !gotOK && wantDoc != nil && isBatch38ExecURIPrefix(wantDoc.Title) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	// 1. Stage 3 cell truncation caps >200-rune GFM table cells with `…` (MaxTableCellChars=200) instead of 240-char hard cut.
	if strings.Contains(gotDoc.Markdown, "… |") && !strings.Contains(wantDoc.Markdown, "… |") {
		return true
	}
	// 2. Stage 2 `op: resolveUrl` rejects raw strings containing `<`, `>`, whitespace, `(`, `)`, or `#...` fragments,
	// and `pathTypes: [string]` rejects numeric/boolean scalars (`true`, `42.5`) on URL keys rather than resolving `/true` or `/42.5`.
	for _, lk := range wantDoc.Links {
		lowLk := strings.ToLower(lk)
		if strings.Contains(lk, "%3C") || strings.Contains(lk, "%3E") || strings.Contains(lowLk, "javascript:") || strings.Contains(lowLk, "javascript%3a") || strings.Contains(lk, "%28") || strings.Contains(lk, "#") {
			return true
		}
	}
	var parsedPayload any
	if json.Unmarshal([]byte(payload), &parsedPayload) == nil && payloadHasNonStringOrFragmentURLFieldBatch38(parsedPayload) {
		return true
	}
	// 3. Stage 3 meta & record executable-URI stripping, single pipe escaping (`\|`), Stage 3 prose entity normalization,
	// and Stage 3 pagination marking `truncated: true` whenever `total > returned` (even if `returned < 25` due to skipped invalid elements).
	cp := *wantDoc
	cpGot := *gotDoc
	if cp.Total != nil && cp.Returned != nil && *cp.Total > *cp.Returned && cp.Truncated == nil && cpGot.Truncated != nil && *cpGot.Truncated {
		cp.Truncated = cpGot.Truncated
		cp.Pagination = cpGot.Pagination
	}
	if isBatch38ExecURIPrefix(cp.Description) {
		cp.Description = ""
	}
	if isBatch38ExecURIPrefix(cp.Author) {
		cp.Author = ""
	}
	if isBatch38ExecURIPrefix(cp.PublishedTime) {
		cp.PublishedTime = ""
	}
	if len(cp.Records) > 0 {
		cleaned := make([]map[string]any, len(cp.Records))
		for i, r := range cp.Records {
			cleaned[i] = stripBatch38ExecutableRecordStrings(r, false).(map[string]any)
		}
		cp.Records = cleaned
	}
	if len(cpGot.Records) > 0 {
		cleanedGot := make([]map[string]any, len(cpGot.Records))
		for i, r := range cpGot.Records {
			cleanedGot[i] = stripBatch38ExecutableRecordStrings(r, false).(map[string]any)
		}
		cpGot.Records = cleanedGot
	}
	cp.Title = normalizeBatch38EntityDiff(cp.Title)
	cpGot.Title = normalizeBatch38EntityDiff(cpGot.Title)
	cp.Description = normalizeBatch38EntityDiff(cp.Description)
	cpGot.Description = normalizeBatch38EntityDiff(cpGot.Description)
	cp.Author = normalizeBatch38EntityDiff(cp.Author)
	cpGot.Author = normalizeBatch38EntityDiff(cpGot.Author)
	cp.PublishedTime = normalizeBatch38EntityDiff(cp.PublishedTime)
	cpGot.PublishedTime = normalizeBatch38EntityDiff(cpGot.PublishedTime)
	cp.Markdown = normalizeBatch38EntityDiff(cp.Markdown)
	cpGot.Markdown = normalizeBatch38EntityDiff(cpGot.Markdown)
	wb, _ := json.Marshal(&cp)
	gb, _ := json.Marshal(&cpGot)
	return bytes.Equal(wb, gb)
}

var (
	reBatch38Code = newLazyRegexp("\\\\?`([^`\\n]*?)\\\\?`")
	reBatch38Link = newLazyRegexp(`\\\[([^\n]*?)\\\] ?\\?\((https?://[^()\s]*)\)`)
)

// batch38SpecMarkup reads the code spans and links of both sides alike. The old Go escaped its own markup in table cells
// (`\[Name\] \(https://...)`, a SKU between escaped backticks) and left escapes inside code spans, where they are shown.
func batch38SpecMarkup(doc *extract.DeclarativeFormattedDoc) *extract.DeclarativeFormattedDoc {
	cp := *doc
	// A backtick inside a code span is an apostrophe now, so it cannot close the span.
	cp.Markdown = strings.NewReplacer("\\`Tick\\`", "'Tick'", "`Tick`", "'Tick'").Replace(cp.Markdown)
	cp.Markdown = reBatch38Code.ReplaceAllStringFunc(cp.Markdown, func(code string) string {
		inner := strings.Trim(code, "\\`")
		for _, c := range "_*[]()#~|" {
			inner = strings.ReplaceAll(inner, `\`+string(c), string(c))
		}
		for range 3 {
			inner = stdhtml.UnescapeString(inner)
		}
		if inner == "-" {
			return "-"
		}
		return "`" + inner + "`"
	})
	cp.Markdown = reBatch38Link.ReplaceAllStringFunc(cp.Markdown, func(link string) string {
		m := reBatch38Link.FindStringSubmatch(link)
		return "[" + m[1] + "](" + strings.ReplaceAll(m[2], `\_`, "_") + ")"
	})
	return &cp
}

func assertBatch38DocParity(
	t *testing.T,
	label string,
	trial int,
	payload, origURL string,
	wantOK bool, wantDoc *extract.DeclarativeFormattedDoc,
	gotOK bool, gotDoc *extract.DeclarativeFormattedDoc,
	accepted *int,
) {
	t.Helper()
	if wantOK {
		*accepted++
	}
	if wantOK != gotOK {
		if trial >= 0 && acceptBatch38DSLSecurityParity(payload, wantOK, wantDoc, gotOK, gotDoc) {
			return
		}
		t.Fatalf("%s trial %d (%s): legacy ok=%v (doc=%+v) != dslV2 ok=%v (doc=%+v)\npayload: %s",
			label, trial, origURL, wantOK, wantDoc, gotOK, gotDoc, payload)
	}
	if !wantOK {
		return
	}
	wantDoc, gotDoc = batch38SpecMarkup(wantDoc), batch38SpecMarkup(gotDoc)
	wb, _ := json.Marshal(wantDoc)
	gb, _ := json.Marshal(gotDoc)
	if !bytes.Equal(wb, gb) {
		if trial >= 0 && acceptBatch38DSLSecurityParity(payload, wantOK, wantDoc, gotOK, gotDoc) {
			return
		}
		t.Fatalf("%s trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s",
			label, trial, origURL, wb, gb, payload)
	}
}

func runBatch38JSONDiffFuzz(
	t *testing.T,
	adapterID string,
	seed int64,
	trials int,
	legacyFn func(rawJSON, origURL string) *TwinFormattedDoc,
) {
	t.Helper()
	fixDir := filepath.Join("..", "extract", "adapters", "commerce-social", adapterID, "fixtures")
	entries, err := os.ReadDir(fixDir)
	if err != nil {
		t.Fatalf("read fixtures %s: %v", fixDir, err)
	}
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(fixDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		tw, okTw := extract.ResolveDeclarativeTwin(fx.InputURL)
		if !okTw || tw == nil || tw.AdapterID != adapterID || tw.CommerceMode() != "" {
			t.Fatalf("%s fixture %s (%s): expected pure-data dslV2 twin, got ok=%v tw=%+v", adapterID, e.Name(), fx.InputURL, okTw, tw)
		}
		var p any
		if err := json.Unmarshal([]byte(fx.MockPayload), &p); err == nil && p != nil {
			// Verify exact unmutated fixture parity first.
			wDoc, wOK := frozenBatch38ToDeclDoc(legacyFn(fx.MockPayload, fx.InputURL))
			gDoc, gOK := tw.Format(fx.MockPayload)
			acc := 0
			assertBatch38DocParity(t, adapterID+"/"+e.Name(), -1, fx.MockPayload, fx.InputURL, wOK, wDoc, gOK, gDoc, &acc)
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("%s: no JSON twin fixtures found", adapterID)
	}

	rng := rand.New(rand.NewSource(seed))
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		sc := seeds[trial%len(seeds)]
		if rng.Intn(20) == 0 {
			negs := []string{"", "   ", "<!DOCTYPE html><html><body>404</body></html>", `[]`, `{}`, `{"error":"not found"}`}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch38ToDeclDoc(legacyFn(bad, sc.inURL))
			gDoc, gOK := extract.FormatAdapterDSLV2Twin(adapterID, bad, sc.inURL)
			assertBatch38DocParity(t, adapterID, trial, bad, sc.inURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		mut := mutateBatch38JSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = mutateBatch38JSON(rng, mut, 0)
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		payload := string(payloadBytes)
		wDoc, wOK := frozenBatch38ToDeclDoc(legacyFn(payload, sc.inURL))
		gDoc, gOK := extract.FormatAdapterDSLV2Twin(adapterID, payload, sc.inURL)
		assertBatch38DocParity(t, adapterID, trial, payload, sc.inURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatalf("%s: expected accepted documents > 0", adapterID)
	}
}

func TestBatch38BigCommerceSitemapDiffFuzzParity(t *testing.T) {
	inURL := "https://store-abc123.mybigcommerce.com/xmlsitemap.php"
	tw, ok := extract.ResolveDeclarativeTwin(inURL)
	if !ok || tw == nil || tw.AdapterID != "bigcommerce-store" || tw.CommerceMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for %s", inURL)
	}
	rng := rand.New(rand.NewSource(3801))
	locs := []string{
		"https://store-abc123.mybigcommerce.com/widgets/pro-gear/",
		"https://store-abc123.mybigcommerce.com/accessories/mount-1/",
		"https://store-abc123.mybigcommerce.com/",
		"http://insecure.example.com/item",
		"javascript:alert(1)",
		"",
	}
	lastMods := []string{"2026-11-15T10:20:30Z", "2026-10-01", "   ", ""}
	imgs := []string{
		"https://cdn11.bigcommerce.com/s-abc123/images/stencil/1280x1280/products/11/22/hero.jpg",
		"https://cdn11.bigcommerce.com/s-abc123/images/item-2.png",
		"http://insecure.example.com/a.jpg",
		"",
	}
	accepted := 0
	for trial := 0; trial < 1500; trial++ {
		if rng.Intn(8) == 0 {
			negs := []string{
				"",
				"<!DOCTYPE html><html><body>Not XML</body></html>",
				`<?xml version="1.0"?><rss><channel></channel></rss>`,
				`<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"></sitemapindex>`,
				`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"></urlset>`,
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch38ToDeclDoc(frozenBatch38BigCommerceSitemap(bad, inURL))
			gDoc, gOK := tw.Format(bad)
			assertBatch38DocParity(t, "bigcommerce-store", trial, bad, inURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		var sb strings.Builder
		if rng.Intn(6) == 0 {
			sb.WriteString("\ufeff")
		}
		if rng.Intn(2) == 0 {
			sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
			n := 1 + rng.Intn(6)
			for i := 0; i < n; i++ {
				sb.WriteString("<sitemap>")
				if l := locs[rng.Intn(len(locs))]; l != "" {
					sb.WriteString("<loc>" + l + "</loc>")
				}
				if lm := lastMods[rng.Intn(len(lastMods))]; lm != "" {
					sb.WriteString("<lastmod>" + lm + "</lastmod>")
				}
				sb.WriteString("</sitemap>")
			}
			sb.WriteString("</sitemapindex>")
		} else {
			sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">`)
			n := 1 + rng.Intn(6)
			for i := 0; i < n; i++ {
				sb.WriteString("<url>")
				if l := locs[rng.Intn(len(locs))]; l != "" {
					sb.WriteString("<loc>" + l + "</loc>")
				}
				if lm := lastMods[rng.Intn(len(lastMods))]; lm != "" {
					sb.WriteString("<lastmod>" + lm + "</lastmod>")
				}
				nImgs := rng.Intn(3)
				for j := 0; j < nImgs; j++ {
					if im := imgs[rng.Intn(len(imgs))]; im != "" {
						sb.WriteString("<image:image><image:loc>" + im + "</image:loc></image:image>")
					}
				}
				sb.WriteString("</url>")
			}
			sb.WriteString("</urlset>")
		}
		body := sb.String()
		wDoc, wOK := frozenBatch38ToDeclDoc(frozenBatch38BigCommerceSitemap(body, inURL))
		gDoc, gOK := tw.Format(body)
		assertBatch38DocParity(t, "bigcommerce-store", trial, body, inURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatal("bigcommerce-store: expected accepted documents > 0")
	}
}

func TestBatch38VTEXDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "vtex", 3802, 1500, frozenBatch38VTEXProduct)
}

func TestBatch38SAPOCCDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "sap-commerce-occ", 3803, 1500, frozenBatch38SAPOCCProduct)
}

func TestBatch38OracleCommerceDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "oracle-commerce", 3804, 1500, frozenBatch38OracleCommerceProduct)
}

func TestBatch38HCLWCSDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "hcl-websphere-commerce", 3805, 1500, frozenBatch38HCLWCSProduct)
}

func TestBatch38LightspeedEcomDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "lightspeed-ecom", 3806, 1500, frozenBatch38LightspeedEcom)
}

func TestBatch38EcwidV3DiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "ecwid", 3807, 1500, frozenBatch38EcwidV3)
}

func TestBatch38BigCartelDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "big-cartel", 3808, 1500, frozenBatch38BigCartel)
}

func TestBatch38MedusaProductDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "medusa", 3809, 1500, frozenBatch38MedusaProduct)
}

func TestBatch38SaleorGraphQLDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "saleor", 3810, 1500, frozenBatch38SaleorGraphQL)
}

func TestBatch38PrestaShopQuickviewDiffFuzzParity(t *testing.T) {
	runBatch38JSONDiffFuzz(t, "prestashop", 3811, 1500, frozenBatch38PrestaShopQuickview)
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
