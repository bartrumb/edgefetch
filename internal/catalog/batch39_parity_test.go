package catalog

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// DSL v2 batch 39 commerce parity: 9,000 differential mutation trials (1,500 per mode)
// verifying byte-for-byte parity between the legacy Go commerce formatters
// (spree_solidus_json, woocommerce_catalog_page, woocommerce_product,
// shopify_catalog_page, shopify_product, shopify_product_js) and the pure-data
// dslV2 manifests in spree-solidus, woocommerce, shopify, and used-bikes-shopify.

type batch39CommerceSeed struct {
	adapterID string
	fileName  string
	inURL     string
	fetchURL  string
	parsed    any
}

func loadBatch39CommerceSeeds(t *testing.T, adapterID string, filter func(fileName, inURL, fetchURL string) bool) []batch39CommerceSeed {
	t.Helper()
	fixDir := filepath.Join("..", "extract", "adapters", "commerce-social", adapterID, "fixtures")
	entries, err := os.ReadDir(fixDir)
	if err != nil {
		t.Fatalf("read fixtures %s: %v", fixDir, err)
	}
	var seeds []batch39CommerceSeed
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
		if filter != nil && !filter(e.Name(), fx.InputURL, tw.FetchURL) {
			continue
		}
		var p any
		if err := json.Unmarshal([]byte(fx.MockPayload), &p); err != nil || p == nil {
			continue
		}
		seeds = append(seeds, batch39CommerceSeed{
			adapterID: adapterID,
			fileName:  e.Name(),
			inURL:     fx.InputURL,
			fetchURL:  tw.FetchURL,
			parsed:    p,
		})
	}
	return seeds
}

func runBatch39CommerceSeedsDiffFuzz(
	t *testing.T,
	label string,
	seeds []batch39CommerceSeed,
	seed int64,
	trials int,
	legacyFn func(payload, origURL, fetchURL string) *TwinFormattedDoc,
) {
	t.Helper()
	if len(seeds) == 0 {
		t.Fatalf("%s: no seeds loaded", label)
	}
	// 1. Exact unmutated fixture parity check (trial = -1 => strict byte-for-byte check).
	for _, sc := range seeds {
		rawBytes, err := json.Marshal(sc.parsed)
		if err != nil {
			t.Fatal(err)
		}
		payload := string(rawBytes)
		wDoc, wOK := frozenBatch38ToDeclDoc(legacyFn(payload, sc.inURL, sc.fetchURL))
		gDoc, gOK := extract.FormatAdapterDSLV2TwinWithFetchURL(sc.adapterID, payload, sc.inURL, sc.fetchURL)
		acc := 0
		assertBatch38DocParity(t, sc.adapterID+"/"+sc.fileName, -1, payload, sc.inURL, wOK, wDoc, gOK, gDoc, &acc)
	}

	// 2. 1,500 seeded differential mutation trials.
	rng := rand.New(rand.NewSource(seed))
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		sc := seeds[trial%len(seeds)]
		if rng.Intn(20) == 0 {
			negs := []string{"", "   ", "<!DOCTYPE html><html><body>404</body></html>", `[]`, `{}`, `{"error":"not found"}`}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch38ToDeclDoc(legacyFn(bad, sc.inURL, sc.fetchURL))
			gDoc, gOK := extract.FormatAdapterDSLV2TwinWithFetchURL(sc.adapterID, bad, sc.inURL, sc.fetchURL)
			assertBatch38DocParity(t, label, trial, bad, sc.inURL, wOK, wDoc, gOK, gDoc, &accepted)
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
		wDoc, wOK := frozenBatch38ToDeclDoc(legacyFn(payload, sc.inURL, sc.fetchURL))
		gDoc, gOK := extract.FormatAdapterDSLV2TwinWithFetchURL(sc.adapterID, payload, sc.inURL, sc.fetchURL)
		assertBatch38DocParity(t, label, trial, payload, sc.inURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatalf("%s: expected accepted documents > 0", label)
	}
}

func buildWave2bListDoc(platformName, title, origURL string, recs []CatalogRecord, totalCount int, nextCursor string) *TwinFormattedDoc {
	_ = origURL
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

func frozenBatch39SpreeSolidusJSON(rawJSON, origURL string) *TwinFormattedDoc {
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

func frozenBatch39ShopifyFeedTwin(rawBody, origURL string, opts ...ShopifyFeedFormatOptions) *TwinFormattedDoc {
	data, ok := parseJSONObjectCommerce(rawBody)
	if !ok {
		return nil
	}
	rawProducts, isArr := data["products"].([]any)
	if !isArr {
		return nil
	}
	var fmtOpt ShopifyFeedFormatOptions
	if len(opts) > 0 {
		fmtOpt = opts[0]
	}
	u, err := url.Parse(strings.TrimSpace(origURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	queryURL := u
	if strings.TrimSpace(fmtOpt.TwinURL) != "" {
		if tu, errT := url.Parse(strings.TrimSpace(fmtOpt.TwinURL)); errT == nil && tu.Scheme != "" && tu.Host != "" {
			queryURL = tu
		}
	}
	q := queryURL.Query()
	page := 1
	if p, errP := strconv.Atoi(q.Get("page")); errP == nil && p > 1 {
		page = p
	}
	limit := 30
	if l, errL := strconv.Atoi(q.Get("limit")); errL == nil && l > 0 {
		if l > 250 {
			limit = 250
		} else {
			limit = l
		}
	}

	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	var normOpts *ShopifyNormalizeOptions
	if strings.TrimSpace(fmtOpt.Currency) != "" {
		normOpts = &ShopifyNormalizeOptions{Currency: fmtOpt.Currency}
	}
	records := make([]CatalogRecord, 0, len(rawProducts))
	for _, rpAny := range rawProducts {
		if rp, okM := rpAny.(map[string]any); okM {
			if norm := NormalizeShopifyProductRecord(rp, origin, normOpts); norm != nil {
				records = append(records, *norm)
			}
		}
	}

	if tTwin := strings.TrimSpace(fmtOpt.TwinURL); tTwin != "" &&
		!strings.EqualFold(tTwin, strings.TrimSpace(origURL)) &&
		!strings.HasSuffix(strings.ToLower(u.Path), ".json") &&
		len(records) == 0 {
		return nil
	}

	returned := len(records)
	hasMore := returned > 0 && returned >= limit
	nextURL := ""
	if hasMore {
		nextU := *queryURL
		nq := nextU.Query()
		nq.Set("page", strconv.Itoa(page+1))
		if !nq.Has("limit") {
			nq.Set("limit", strconv.Itoa(limit))
		}
		nextU.RawQuery = nq.Encode()
		nextURL = nextU.String()
	}

	host := strings.ToLower(u.Hostname())
	scopeLabel := host
	rawPath := queryURL.EscapedPath()
	if rawPath == "" {
		rawPath = queryURL.Path
	}
	if colMatch := reShopifyCollectionURL.FindStringSubmatch(rawPath); len(colMatch) == 2 {
		if decCol, okDec := SafeDecodeURIComponent(colMatch[1]); okDec && decCol != "" {
			scopeLabel = fmt.Sprintf("%s (%s)", host, decCol)
		}
	} else if colMatch := reShopifyColPath.FindStringSubmatch(u.EscapedPath()); len(colMatch) == 2 {
		if decCol, okDec := SafeDecodeURIComponent(colMatch[1]); okDec && decCol != "" {
			scopeLabel = fmt.Sprintf("%s (%s)", host, decCol)
		}
	}
	totalVariants := 0
	for _, r := range records {
		totalVariants += len(r.Variants)
	}
	title := fmt.Sprintf("%s — Shopify Catalog Inventory (Page %d, %d products)", scopeLabel, page, returned)

	moreLine := "- **Has More Pages**: No"
	if hasMore {
		moreLine = "- **Has More Pages**: Yes (" + FormatMarkdownLinkCommerce(fmt.Sprintf("Page %d", page+1), nextURL) + ")"
	}
	summaryBullets := strings.Join([]string{
		"- **Store Origin**: " + origin,
		fmt.Sprintf("- **Page**: %d (%d products, %d variants)", page, returned, totalVariants),
		moreLine,
	}, "\n")

	rowCap := len(records)
	if rowCap > 120 {
		rowCap = 120
	}
	links := make([]string, 0, rowCap)
	rows := make([][]string, 0, rowCap)
	for i := 0; i < rowCap; i++ {
		r := records[i]
		links = append(links, r.URL)
		var minP, maxP *float64
		availCount := 0
		anyKnownAvail := false
		var skuSamples []string
		seenSKU := make(map[string]bool)
		for _, v := range r.Variants {
			if v.SKU != nil && *v.SKU != "" && !seenSKU[*v.SKU] && len(skuSamples) < 3 {
				seenSKU[*v.SKU] = true
				skuSamples = append(skuSamples, formatCommerceSKUDisplay(v.SKU, false))
			}
			if v.Price != nil {
				pv := *v.Price
				if minP == nil || pv < *minP {
					cp := pv
					minP = &cp
				}
				if maxP == nil || pv > *maxP {
					cp := pv
					maxP = &cp
				}
			}
			if v.Available != nil {
				anyKnownAvail = true
				if *v.Available {
					availCount++
				}
			}
		}
		skuCell := "-"
		if len(skuSamples) > 0 {
			skuCell = strings.Join(skuSamples, ", ")
		}
		priceCell := "-"
		if minP != nil && maxP != nil {
			var c0 *string
			if len(r.Variants) > 0 {
				c0 = r.Variants[0].Currency
			}
			if *minP == *maxP {
				priceCell = formatMoneyDisplay(minP, c0)
			} else {
				priceCell = formatMoneyDisplay(minP, c0) + "–" + formatMoneyDisplay(maxP, c0)
			}
		}
		availCell := fmt.Sprintf("%d variants", len(r.Variants))
		if anyKnownAvail {
			availCell = fmt.Sprintf("%d/%d in stock", availCount, len(r.Variants))
		}
		updatedDisplay := "-"
		if r.UpdatedAt != nil && *r.UpdatedAt != "" {
			if dm := reShopifyDatePrefix.FindString(*r.UpdatedAt); dm != "" {
				updatedDisplay = dm
			} else {
				updatedDisplay = *r.UpdatedAt
			}
		}
		vendorCell := "-"
		if r.Vendor != nil && *r.Vendor != "" {
			vendorCell = *r.Vendor
		}
		typeCell := "-"
		if r.ProductType != nil && *r.ProductType != "" {
			typeCell = *r.ProductType
		}
		rows = append(rows, []string{
			FormatMarkdownLinkCommerce(r.Title, r.URL),
			vendorCell,
			typeCell,
			skuCell,
			strconv.Itoa(len(r.Variants)),
			priceCell,
			availCell,
			updatedDisplay,
		})
	}

	tableSection := "No products returned on this page."
	if len(rows) > 0 {
		tableSection = FormatGFMTable([]string{"Product", "Vendor", "Type", "SKU", "Variants", "Price", "Stock", "Updated"}, rows)
	}
	return &TwinFormattedDoc{
		Title:    title,
		Markdown: strings.Join([]string{"# " + title, summaryBullets, tableSection}, "\n\n"),
		Links:    links,
		Records:  records,
		Pagination: &PaginationInfo{
			Page:     page,
			Returned: returned,
			Limit:    limit,
			HasMore:  hasMore,
			NextURL:  nextURL,
		},
	}
}

func frozenBatch39WCListTwinWithOptions(rawBody, origURL, twinURL string) *TwinFormattedDoc {
	parsed, ok := parseJSONValueCommerce(rawBody)
	if !ok {
		return nil
	}
	arr, isArr := parsed.([]any)
	if !isArr {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(origURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	queryURL := u
	if strings.TrimSpace(twinURL) != "" {
		if tu, errT := url.Parse(strings.TrimSpace(twinURL)); errT == nil && tu.Scheme != "" && tu.Host != "" {
			queryURL = tu
		}
	}
	q := queryURL.Query()
	page := 1
	if p, errP := strconv.Atoi(q.Get("page")); errP == nil && p > 1 {
		page = p
	}
	perPage := 100
	if pp, errPP := strconv.Atoi(q.Get("per_page")); errPP == nil && pp >= 1 {
		perPage = pp
	}

	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	records := make([]CatalogRecord, 0, len(arr))
	for _, itemAny := range arr {
		if item, okM := itemAny.(map[string]any); okM {
			if norm := NormalizeWooCommerceProductRecord(item, origin, nil); norm != nil {
				records = append(records, *norm)
			}
		}
	}
	if tTwin := strings.TrimSpace(twinURL); tTwin != "" && tTwin != strings.TrimSpace(origURL) && len(records) == 0 {
		return nil
	}

	returned := len(records)
	hasMore := returned > 0 && returned >= perPage
	nextURL := ""
	if hasMore {
		nextU := *queryURL
		nq := nextU.Query()
		nq.Set("page", strconv.Itoa(page+1))
		nextU.RawQuery = nq.Encode()
		nextURL = nextU.String()
	}

	title := fmt.Sprintf("%s — WooCommerce Catalog (Page %d, %d products)", strings.ToLower(u.Hostname()), page, returned)
	rowCap := len(records)
	if rowCap > 120 {
		rowCap = 120
	}
	links := make([]string, 0, rowCap)
	rows := make([][]string, 0, rowCap)
	for i := 0; i < rowCap; i++ {
		r := records[i]
		links = append(links, r.URL)
		var v0 *CatalogVariantRecord
		if len(r.Variants) > 0 {
			v0 = &r.Variants[0]
		}
		var sku *string
		var price *float64
		var cur *string
		var avail *bool
		if v0 != nil {
			sku = v0.SKU
			price = v0.Price
			cur = v0.Currency
			avail = v0.Available
		}
		catCell := "-"
		if r.ProductType != nil && *r.ProductType != "" {
			catCell = *r.ProductType
		}
		rows = append(rows, []string{
			FormatMarkdownLinkCommerce(r.Title, r.URL),
			formatCommerceSKUDisplay(sku, false),
			catCell,
			formatWooMoneyCell(price, cur),
			formatWooStockCell(avail),
		})
	}
	tableMD := "No products returned on this page."
	if len(rows) > 0 {
		tableMD = FormatGFMTable([]string{"Product", "SKU", "Category", "Price", "Stock"}, rows)
	}
	return &TwinFormattedDoc{
		Title:    title,
		Markdown: "# " + title + "\n\n" + tableMD,
		Links:    links,
		Records:  records,
		Pagination: &PaginationInfo{
			Page:     page,
			Returned: returned,
			Limit:    perPage,
			HasMore:  hasMore,
			NextURL:  nextURL,
		},
	}
}

func frozenBatch39WCProductTwin(rawBody, origURL string) *TwinFormattedDoc {
	obj, ok := parseJSONObjectCommerce(rawBody)
	if !ok {
		return nil
	}
	rec := NormalizeWooCommerceProductRecord(obj, origURL, nil)
	if rec == nil {
		return nil
	}
	descHTML, _ := obj["description"].(string)
	bodyMD := ""
	if descHTML != "" {
		bodyMD = strings.TrimSpace(stripNonPublicMarkdownImages(ConvertCommerceHTMLFragmentToMD(descHTML, origURL)))
	}
	rows := make([][]string, 0, len(rec.Variants))
	for _, v := range rec.Variants {
		vt := rec.Title
		if v.Title != nil && *v.Title != "" {
			vt = *v.Title
		}
		rows = append(rows, []string{
			vt,
			formatCommerceSKUDisplay(v.SKU, false),
			formatWooMoneyCell(v.Price, v.Currency),
			formatWooStockCell(v.Available),
		})
	}
	sections := []string{
		"# " + rec.Title,
		FormatGFMTable([]string{"Variant", "SKU", "Price", "Stock"}, rows),
	}
	if bodyMD != "" {
		sections = append(sections, "## Description\n\n"+bodyMD)
	}
	doc := &TwinFormattedDoc{
		Title:    rec.Title,
		Markdown: strings.Join(sections, "\n\n"),
		Links:    []string{rec.URL},
		Records:  []CatalogRecord{*rec},
	}
	if rec.DescriptionText != nil && *rec.DescriptionText != "" {
		doc.Description = sliceUTF16Safe(*rec.DescriptionText, 260)
	}
	if rec.Vendor != nil && *rec.Vendor != "" {
		doc.Author = *rec.Vendor
	}
	if rec.PublishedAt != nil && *rec.PublishedAt != "" {
		doc.PublishedTime = *rec.PublishedAt
	}
	return doc
}

func TestBatch39SpreeSolidusDiffFuzzParity(t *testing.T) {
	seeds := loadBatch39CommerceSeeds(t, "spree-solidus", nil)
	runBatch39CommerceSeedsDiffFuzz(t, "spree_solidus_json", seeds, 3901, 1500, func(payload, origURL, _ string) *TwinFormattedDoc {
		return frozenBatch39SpreeSolidusJSON(payload, origURL)
	})
}

func TestBatch39WooCommerceCatalogDiffFuzzParity(t *testing.T) {
	seeds := loadBatch39CommerceSeeds(t, "woocommerce", func(fileName, _, _ string) bool {
		return fileName == "default.json"
	})
	runBatch39CommerceSeedsDiffFuzz(t, "woocommerce_catalog_page", seeds, 3902, 1500, func(payload, origURL, fetchURL string) *TwinFormattedDoc {
		return frozenBatch39WCListTwinWithOptions(payload, origURL, wooListTwinURL(origURL, fetchURL))
	})
}

func TestBatch39WooCommerceProductDiffFuzzParity(t *testing.T) {
	seeds := loadBatch39CommerceSeeds(t, "woocommerce", func(fileName, _, _ string) bool {
		return fileName == "product.json"
	})
	runBatch39CommerceSeedsDiffFuzz(t, "woocommerce_product", seeds, 3903, 1500, func(payload, origURL, _ string) *TwinFormattedDoc {
		return frozenBatch39WCProductTwin(payload, origURL)
	})
}

func TestBatch39ShopifyCatalogDiffFuzzParity(t *testing.T) {
	seeds := append(
		loadBatch39CommerceSeeds(t, "shopify", func(_, _, fetchURL string) bool {
			return strings.Contains(fetchURL, "products.json")
		}),
		loadBatch39CommerceSeeds(t, "used-bikes-shopify", func(_, _, fetchURL string) bool {
			return strings.Contains(fetchURL, "products.json")
		})...,
	)
	runBatch39CommerceSeedsDiffFuzz(t, "shopify_catalog_page", seeds, 3904, 1500, func(payload, origURL, fetchURL string) *TwinFormattedDoc {
		return frozenBatch39ShopifyFeedTwin(payload, origURL, ShopifyFeedFormatOptions{TwinURL: fetchURL})
	})
}

func frozenBatch39EnrichShopifyProduct(params ShopifyEnrichParams) *TwinFormattedDoc {
	data, ok := parseJSONObjectCommerce(params.RawJSON)
	if !ok {
		return nil
	}
	prod := data
	if sub, okSub := data["product"].(map[string]any); okSub {
		prod = sub
	}
	rawTitle, isStr := prod["title"].(string)
	if !isStr || strings.TrimSpace(rawTitle) == "" {
		return nil
	}
	record := NormalizeShopifyProductRecord(prod, params.ProductURL, &ShopifyNormalizeOptions{
		Currency: params.Currency,
		IsAjaxJS: params.IsAjaxJS,
	})
	if record == nil {
		return nil
	}
	bodyHTML, _ := prod["body_html"].(string)
	if bodyHTML == "" {
		bodyHTML, _ = prod["description"].(string)
	}
	rawBodyMD := ConvertCommerceHTMLFragmentToMD(bodyHTML, params.ProductURL)
	bodyMD := strings.TrimSpace(stripNonPublicMarkdownImages(rawBodyMD))

	rowCap := len(record.Variants)
	if rowCap > 60 {
		rowCap = 60
	}
	rows := make([][]string, 0, rowCap)
	for i := 0; i < rowCap; i++ {
		v := record.Variants[i]
		vt := record.Title
		if v.Title != nil && *v.Title != "" {
			vt = *v.Title
		}
		compCell := "-"
		if v.CompareAt != nil {
			compCell = formatMoneyDisplay(v.CompareAt, v.Currency)
		}
		rows = append(rows, []string{
			vt,
			formatCommerceSKUDisplay(v.SKU, false),
			formatMoneyDisplay(v.Price, v.Currency),
			compCell,
			formatVariantAvailability(v),
		})
	}
	var bullets []string
	if record.Vendor != nil && *record.Vendor != "" {
		bullets = append(bullets, "- **Brand / Vendor**: "+*record.Vendor)
	}
	if record.ProductType != nil && *record.ProductType != "" {
		bullets = append(bullets, "- **Product Type**: "+*record.ProductType)
	}
	if len(record.Tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+strings.Join(record.Tags, ", "))
	}
	sections := []string{"# " + record.Title}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		sections = append(sections, "## Variants & Pricing\n\n"+FormatGFMTable([]string{"Variant", "SKU", "Price", "Compare At", "Availability"}, rows))
	}
	if bodyMD != "" {
		sections = append(sections, "## Product Details\n\n"+bodyMD)
	}
	doc := &TwinFormattedDoc{
		Title:    record.Title,
		Markdown: strings.Join(sections, "\n\n"),
		Links:    []string{record.URL},
		Records:  []CatalogRecord{*record},
	}
	if record.DescriptionText != nil && *record.DescriptionText != "" {
		doc.Description = sliceUTF16Safe(*record.DescriptionText, 260)
	}
	if record.Vendor != nil && *record.Vendor != "" {
		doc.Author = *record.Vendor
	}
	if record.PublishedAt != nil && *record.PublishedAt != "" {
		doc.PublishedTime = *record.PublishedAt
	}
	return doc
}

func TestBatch39ShopifyProductJSONDiffFuzzParity(t *testing.T) {
	seeds := append(
		loadBatch39CommerceSeeds(t, "shopify", func(_, _, fetchURL string) bool {
			return strings.HasSuffix(fetchURL, ".json") && !strings.Contains(fetchURL, "products.json")
		}),
		loadBatch39CommerceSeeds(t, "used-bikes-shopify", func(_, _, fetchURL string) bool {
			return strings.HasSuffix(fetchURL, ".json") && !strings.Contains(fetchURL, "products.json")
		})...,
	)
	runBatch39CommerceSeedsDiffFuzz(t, "shopify_product", seeds, 3905, 1500, func(payload, origURL, _ string) *TwinFormattedDoc {
		return frozenBatch39EnrichShopifyProduct(ShopifyEnrichParams{RawJSON: payload, ProductURL: origURL, IsAjaxJS: boolPtr(false)})
	})
}

func TestBatch39ShopifyProductJSDiffFuzzParity(t *testing.T) {
	seeds := loadBatch39CommerceSeeds(t, "shopify", func(_, _, fetchURL string) bool {
		return strings.HasSuffix(fetchURL, ".js")
	})
	runBatch39CommerceSeedsDiffFuzz(t, "shopify_product_js", seeds, 3906, 1500, func(payload, origURL, _ string) *TwinFormattedDoc {
		return frozenBatch39EnrichShopifyProduct(ShopifyEnrichParams{RawJSON: payload, ProductURL: origURL, IsAjaxJS: boolPtr(true)})
	})
}
