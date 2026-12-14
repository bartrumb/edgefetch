package extract

// Frozen copies of the Go page extractors that DSL v2 batch 52 replaced. Tests only: the parity suite compares the specs
// with them. Helpers without the b52 prefix keep their names because tests of older batches call them.

import (
	"encoding/json"
	"html"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// b52Frozen runs the old Go of one mode with the page checks its dispatcher made.
func b52Frozen(mode, rawHTML, pageURL string) *DeclarativePostFetchResult {
	u, err := url.Parse(pageURL)
	if err != nil || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	ctx := &htmlExtractContextDeclHTML{u: u, baseURL: pageURL, host: strings.ToLower(u.Hostname()), path: u.Path, rawHTML: rawHTML, getCurrentMD: func() string { return b51PageMD(rawHTML, pageURL) }, htmlToMD: func(frag, base string) (string, []string) {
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
	case "costco_sams_club_html", "target_html":
		if waveCommonHasNegativeShell(mode, rawHTML, "", pageURL, &wave2UpgradedNegShellOpts) {
			return nil
		}
		if mode == "target_html" {
			out = b52Wave2UpgradedExtractTargetHTML(rawHTML, pageURL, "target")
		} else {
			out = b52Wave2UpgradedExtractCostcoSamsClubHTML(rawHTML, pageURL, "costco-sams-club")
		}
	case "schema_recipe_html":
		if !hasJSONLDScriptToken(rawHTML) || waveCommonHasNegativeShell("", rawHTML, "", pageURL, &wave2dDevNegShellOpts) {
			return nil
		}
		out = b52Round2RunSchemaRecipe(rawHTML, u, "schema-recipe")
	case "schema_software_app_html":
		if !hasJSONLDScriptToken(rawHTML) || waveCommonHasNegativeShell(mode, rawHTML, "", pageURL, &wave3SchemaNegShellOpts) {
			return nil
		}
		out = b52Wave3SchemaExtractSoftwareApp(wave3SchemaBuildGraph(ExtractJSONLDObjects(rawHTML, 250)), rawHTML, pageURL, "schema-software-app")
	default:
		run := map[string]func(*htmlExtractContextDeclHTML, string) *DeclarativePostFetchResult{
			"freshdesk_portal_html":     b52RunFreshdeskPortalHTML,
			"intercom_help_html":        b52RunIntercomHelpHTML,
			"helpscout_docs_html":       b52RunHelpScoutDocsHTML,
			"kb_platform_pack_html":     b52RunKBPlatformPackHTML,
			"servicenow_kb_html":        b52RunServiceNowKBHTML,
			"salesforce_knowledge_html": b52RunSalesforceKnowledgeHTML,
			"confluence_public_html":    b52RunConfluencePublicHTML,
			"hubspot_cms_html":          b52RunHubSpotCMSHTML,
		}[mode]
		out = run(ctx, strings.ReplaceAll(strings.TrimSuffix(mode, "_html"), "_", "-"))
		if out != nil && (isHelpCenterExactErrorHeading(out.Title) || waveCommonIsNegativeTitle(out.Title, &wave2bHelpCenterNegShellOpts.Title)) {
			return nil
		}
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(out, false)
}

// b52Round2Duration renders an ISO-8601 duration (PT1H30M, P0DT0H20M) as "1 hr 30 min".
func b52Round2Duration(v any) string {
	s := strings.ToUpper(round2Plain(v, 40))
	if !strings.HasPrefix(s, "P") {
		return s
	}
	var out []string
	num := ""
	inTime := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9' || c == '.':
			num += string(c)
		case c == 'T':
			inTime = true
		default:
			if n, err := strconv.ParseFloat(num, 64); err == nil && n > 0 {
				val := strconv.FormatFloat(n, 'f', -1, 64)
				switch {
				case c == 'D':
					out = append(out, val+" day")
				case c == 'H':
					out = append(out, val+" hr")
				case c == 'M' && inTime:
					out = append(out, val+" min")
				case c == 'S':
					out = append(out, val+" sec")
				}
			}
			num = ""
		}
	}
	return strings.Join(out, " ")
}

var b52Round2RecipeTypes = map[string]bool{"recipe": true}

func b52Round2Instructions(ld *round2LD, v any, out *[]string, depth int) {
	if depth > 6 || len(*out) >= 60 {
		return
	}
	switch t := ld.resolve(v).(type) {
	case string:
		for _, line := range strings.Split(t, "\n") {
			if s := SanitizeSchemaPlainField(line, 1200); s != "" && len(*out) < 60 {
				*out = append(*out, s)
			}
		}
	case []any:
		for _, el := range t {
			b52Round2Instructions(ld, el, out, depth+1)
		}
	case map[string]any:
		if items, ok := t["itemListElement"]; ok {
			if name := round2Plain(t["name"], 200); name != "" {
				*out = append(*out, "**"+name+"**")
			}
			b52Round2Instructions(ld, items, out, depth+1)
			return
		}
		if s := round2Plain(t["text"], 1200); s != "" {
			*out = append(*out, s)
		} else if s := round2Plain(t["name"], 1200); s != "" {
			*out = append(*out, s)
		}
	}
}

func b52Round2RunSchemaRecipe(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	ld := round2CollectLD(rawHTML, false)
	recipes := ld.ofType(b52Round2RecipeTypes)
	if len(recipes) == 0 {
		return nil
	}
	r := recipes[0]
	name := round2Plain(r["name"], 300)
	if name == "" {
		return nil
	}
	author := ld.nameOf(r["author"], 160)
	desc := round2Plain(r["description"], 2000)
	published := round2Plain(r["datePublished"], 40)
	ingredients := round2StringList(r["recipeIngredient"], 80)
	if len(ingredients) == 0 {
		ingredients = round2StringList(r["ingredients"], 80)
	}
	var steps []string
	b52Round2Instructions(ld, r["recipeInstructions"], &steps, 0)
	yield := strings.Join(round2StringList(r["recipeYield"], 3), " / ")
	rec := map[string]any{"name": name, "ingredients": ingredients, "instructions": steps}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(name) + "\n\n")
	round2Bullet(&sb, "Author", round2Inline(author))
	for _, f := range []struct{ key, label string }{{"prepTime", "Prep Time"}, {"cookTime", "Cook Time"}, {"totalTime", "Total Time"}} {
		if d := b52Round2Duration(r[f.key]); d != "" {
			round2Bullet(&sb, f.label, d)
			rec[f.key] = d
		}
	}
	round2Bullet(&sb, "Yield", round2Inline(yield))
	cat := strings.Join(round2StringList(r["recipeCategory"], 6), ", ")
	cuisine := strings.Join(round2StringList(r["recipeCuisine"], 6), ", ")
	round2Bullet(&sb, "Category", round2Inline(cat))
	round2Bullet(&sb, "Cuisine", round2Inline(cuisine))
	if ar, ok := r["aggregateRating"].(map[string]any); ok {
		rv := round2Plain(ar["ratingValue"], 10)
		rc := round2Plain(firstNonNilSchemaGo(ar["ratingCount"], ar["reviewCount"]), 12)
		if rv != "" {
			round2Bullet(&sb, "Rating", rv+" ("+rc+" ratings)")
			rec["ratingValue"] = rv
			rec["ratingCount"] = rc
		}
	}
	round2Bullet(&sb, "Published", published)
	for k, v := range map[string]string{"author": author, "yield": yield, "category": cat, "cuisine": cuisine, "description": desc, "datePublished": published} {
		if v != "" {
			rec[k] = v
		}
	}
	if desc != "" {
		sb.WriteString("\n" + round2Inline(desc) + "\n")
	}
	if len(ingredients) > 0 {
		sb.WriteString("\n## Ingredients\n\n")
		for _, ing := range ingredients {
			sb.WriteString("- " + round2Inline(ing) + "\n")
		}
	}
	if len(steps) > 0 {
		sb.WriteString("\n## Instructions\n\n")
		n := 0
		for _, s := range steps {
			if strings.HasPrefix(s, "**") {
				sb.WriteString("\n" + s + "\n\n")
				n = 0
				continue
			}
			n++
			sb.WriteString(strconv.Itoa(n) + ". " + round2Inline(s) + "\n")
		}
	}
	if nut, ok := r["nutrition"].(map[string]any); ok {
		nutRec := map[string]any{}
		var lines []string
		for _, k := range []string{"servingSize", "calories", "carbohydrateContent", "proteinContent", "fatContent", "saturatedFatContent",
			"cholesterolContent", "sodiumContent", "fiberContent", "sugarContent"} {
			if v := round2Plain(nut[k], 40); v != "" {
				nutRec[k] = v
				label := strings.TrimSuffix(k, "Content")
				lines = append(lines, "| "+round2Cell(label)+" | "+round2Cell(v)+" |")
			}
		}
		if len(lines) > 0 {
			sb.WriteString("\n## Nutrition\n\n| Nutrient | Amount |\n| --- | --- |\n" + strings.Join(lines, "\n") + "\n")
			rec["nutrition"] = nutRec
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: name, Description: sliceRunesMax(desc, 300), Author: author,
		PublishedTime: published, Markdown: sb.String(), Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
}

var b52Wave2UpgradedRxTargetTCIN = newLazyRegexp(`(?i)/-/A-(\d{5,12})(?:[/?#]|$)`)

var b52Wave2UpgradedRxTargetBrand = newLazyRegexp(`"primary_brand"\s*:\s*\{\s*"name"\s*:\s*"([^"]{1,120})"`)

var b52Wave2UpgradedRxTargetPrice = newLazyRegexp(`"formatted_current_price"\s*:\s*"([^"]{1,40})"`)

var b52Wave2UpgradedRxTargetRetail = newLazyRegexp(`"current_retail"\s*:\s*([0-9]+(?:\.[0-9]{1,2})?)`)

func wave2UpgradedFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.ReplaceAll(strings.TrimSpace(tv), ",", "")
		if numStr := waveCommonExtractPriceNum(s); numStr != "" {
			clean := strings.ReplaceAll(numStr, ",", "")
			f, err := strconv.ParseFloat(clean, 64)
			if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f, true
			}
		}
	}
	return 0, false
}

func b52Wave2UpgradedFormatPrice(v any) string {
	f, ok := wave2UpgradedFloatVal(v)
	if !ok || f <= 0 {
		return ""
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

func b52Wave2UpgradedNormalizeCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if waveCommonIsCurrency3(c, false) {
		return c
	}
	return ""
}

func b52Wave2UpgradedNormalizeAvailability(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "instock") || strings.Contains(s, "in_stock") || s == "available" {
		return "InStock"
	}
	if strings.Contains(s, "outofstock") || strings.Contains(s, "out_of_stock") || strings.Contains(s, "soldout") {
		return "OutOfStock"
	}
	if strings.Contains(s, "preorder") {
		return "PreOrder"
	}
	if strings.Contains(s, "backorder") {
		return "BackOrder"
	}
	return strings.TrimSpace(raw)
}

func b52Wave2UpgradedExtractCanonical(rawHTML string) string {
	pos := 0
	for i := 0; i < 64 && pos < len(rawHTML); i++ {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "link", nil, pos)
		if !ok {
			break
		}
		pos = open.openEnd
		rel, _ := getAttrValueLinearDeclHTML(open.attrStr, "rel")
		if strings.EqualFold(strings.TrimSpace(rel), "canonical") {
			if href, okH := getAttrValueLinearDeclHTML(open.attrStr, "href"); okH && strings.HasPrefix(strings.ToLower(strings.TrimSpace(href)), "https://") {
				return strings.TrimSpace(href)
			}
		}
	}
	return ""
}

func b52Wave2UpgradedExtractScriptByID(rawHTML, id string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "script", func(attrStr string) bool {
		v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
		return okID && strings.EqualFold(strings.TrimSpace(v), id)
	}, 0)
	if !ok {
		return ""
	}
	return strings.TrimSpace(inner)
}

func b52Wave2UpgradedStrictGTINFromObj(obj map[string]any) string {
	for _, k := range []string{"gtin14", "gtin13", "gtin12", "gtin8", "gtin", "upc"} {
		if raw := wave2UpgradedStringVal(obj[k]); raw != "" {
			if g := NormalizeStrictGTIN(raw); g != "" {
				return g
			}
		}
	}
	return ""
}

func b52Wave2UpgradedExtractOffer(offersRaw any) (price, currency, availability string) {
	pick := func(m map[string]any) {
		if price == "" {
			price = b52Wave2UpgradedFormatPrice(m["price"])
			if price == "" {
				price = b52Wave2UpgradedFormatPrice(m["lowPrice"])
			}
		}
		if currency == "" {
			currency = b52Wave2UpgradedNormalizeCurrency(wave2UpgradedStringVal(m["priceCurrency"]))
		}
		if availability == "" {
			availability = b52Wave2UpgradedNormalizeAvailability(wave2UpgradedStringVal(m["availability"]))
		}
	}
	switch tv := offersRaw.(type) {
	case map[string]any:
		pick(tv)
		if nested, ok := tv["offers"].([]any); ok {
			for _, el := range nested {
				if sub, okM := el.(map[string]any); okM {
					pick(sub)
				}
			}
		}
	case []any:
		for _, el := range tv {
			if sub, okM := el.(map[string]any); okM {
				pick(sub)
			}
		}
	}
	return price, currency, availability
}

func b52Wave2UpgradedExtractCostcoSamsClubHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	if strings.HasPrefix(strings.ToLower(h1), "uh-oh") || waveCommonIsNegativeTitle(h1, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}

	var prodObj map[string]any
	var breadcrumbs []string
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 40) {
		if prodObj == nil && wave2UpgradedHasType(obj, "Product", "ProductGroup") {
			prodObj = obj
		} else if len(breadcrumbs) == 0 && wave2UpgradedHasType(obj, "BreadcrumbList") {
			if els, ok := obj["itemListElement"].([]any); ok {
				for _, el := range els {
					if m, okM := el.(map[string]any); okM {
						name := wave2UpgradedExtractNameField(m["name"])
						if name == "" {
							if itm, okI := m["item"].(map[string]any); okI {
								name = wave2UpgradedExtractNameField(itm["name"])
							}
						}
						if name != "" {
							breadcrumbs = append(breadcrumbs, name)
						}
					}
				}
			}
		}
	}

	var nextProd map[string]any
	if strings.Contains(rawHTML, "__NEXT_DATA__") {
		if rawNext := b52Wave2UpgradedExtractScriptByID(rawHTML, "__NEXT_DATA__"); rawNext != "" {
			if parsed, ok := decodeJSONWithNumbers([]byte(rawNext)); ok {
				if root, okM := parsed.(map[string]any); okM {
					if p, okP := getByDotPath(root, "props.pageProps.initialData.data.product").(map[string]any); okP && len(p) > 0 {
						nextProd = p
					}
				}
			}
		}
	}

	if prodObj == nil && nextProd == nil {
		return nil
	}

	var name, sku, gtin, brand, price, currency, availability, desc, ratingVal, reviewCount, model string
	if prodObj != nil {
		name = waveCommonCleanText(wave2UpgradedStringVal(prodObj["name"]))
		sku = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(prodObj["sku"]), wave2UpgradedStringVal(prodObj["productID"]))
		gtin = b52Wave2UpgradedStrictGTINFromObj(prodObj)
		brand = wave2UpgradedExtractNameField(prodObj["brand"])
		price, currency, availability = b52Wave2UpgradedExtractOffer(prodObj["offers"])
		desc = waveCommonCleanText(wave2UpgradedStringVal(prodObj["description"]))
		model = waveCommonCleanText(wave2UpgradedStringVal(prodObj["mpn"]))
		if ar, ok := prodObj["aggregateRating"].(map[string]any); ok {
			if rf, okF := wave2UpgradedFloatVal(ar["ratingValue"]); okF && rf > 0 {
				ratingVal = strconv.FormatFloat(rf, 'f', 2, 64)
			}
			if rc, okC := wave2UpgradedFloatVal(ar["reviewCount"]); okC && rc > 0 {
				reviewCount = strconv.FormatInt(int64(rc), 10)
			} else if rc, okC := wave2UpgradedFloatVal(ar["ratingCount"]); okC && rc > 0 {
				reviewCount = strconv.FormatInt(int64(rc), 10)
			}
		}
	}

	if nextProd != nil {
		name = wave2UpgradedFirstNonEmpty(name, waveCommonCleanText(wave2UpgradedStringVal(nextProd["name"])))
		sku = wave2UpgradedFirstNonEmpty(sku, wave2UpgradedStringVal(nextProd["usItemId"]), wave2UpgradedStringVal(nextProd["id"]))
		if gtin == "" {
			gtin = NormalizeStrictGTIN(wave2UpgradedStringVal(nextProd["upc"]))
		}
		brand = wave2UpgradedFirstNonEmpty(brand, waveCommonCleanText(wave2UpgradedStringVal(nextProd["brand"])))
		model = wave2UpgradedFirstNonEmpty(model, waveCommonCleanText(wave2UpgradedStringVal(nextProd["model"])))
		desc = wave2UpgradedFirstNonEmpty(desc, waveCommonCleanText(wave2UpgradedStringVal(nextProd["shortDescription"])))
		availability = wave2UpgradedFirstNonEmpty(availability, b52Wave2UpgradedNormalizeAvailability(wave2UpgradedStringVal(nextProd["availabilityStatus"])))
		if price == "" {
			if pInfo, okP := nextProd["priceInfo"].(map[string]any); okP {
				if curP, okC := pInfo["currentPrice"].(map[string]any); okC {
					price = b52Wave2UpgradedFormatPrice(curP["price"])
					if currency == "" {
						currency = b52Wave2UpgradedNormalizeCurrency(wave2UpgradedStringVal(curP["currencyUnit"]))
					}
				}
			}
		}
		if ratingVal == "" {
			if rf, okF := wave2UpgradedFloatVal(nextProd["averageRating"]); okF && rf > 0 {
				ratingVal = strconv.FormatFloat(rf, 'f', 2, 64)
			}
		}
	}

	name = wave2UpgradedFirstNonEmpty(name, h1)
	if name == "" || waveCommonIsNegativeTitle(name, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(name, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}
	if price != "" && currency == "" {
		if strings.Contains(strings.ToLower(baseURL), "costco.ca") {
			currency = "CAD"
		} else {
			currency = "USD"
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(name)
	md.WriteString("\n\n")
	if brand != "" {
		md.WriteString("- **Brand**: ")
		md.WriteString(brand)
		md.WriteByte('\n')
	}
	if sku != "" {
		md.WriteString("- **SKU**: ")
		md.WriteString(sku)
		md.WriteByte('\n')
	}
	if gtin != "" {
		md.WriteString("- **GTIN**: ")
		md.WriteString(gtin)
		md.WriteByte('\n')
	}
	if model != "" {
		md.WriteString("- **Model**: ")
		md.WriteString(model)
		md.WriteByte('\n')
	}
	if price != "" {
		md.WriteString("- **Price**: ")
		md.WriteString(price)
		if currency != "" {
			md.WriteByte(' ')
			md.WriteString(currency)
		}
		md.WriteByte('\n')
	}
	if availability != "" {
		md.WriteString("- **Availability**: ")
		md.WriteString(availability)
		md.WriteByte('\n')
	}
	if ratingVal != "" {
		md.WriteString("- **Rating**: ")
		md.WriteString(ratingVal)
		if reviewCount != "" {
			md.WriteString(" (")
			md.WriteString(reviewCount)
			md.WriteString(" reviews)")
		}
		md.WriteByte('\n')
	}
	if len(breadcrumbs) > 0 {
		md.WriteString("- **Category**: ")
		md.WriteString(strings.Join(breadcrumbs, " > "))
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"title": name,
		"url":   baseURL,
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if sku != "" {
		rec["sku"] = sku
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if price != "" {
		rec["price"] = price
		if currency != "" {
			rec["currency"] = currency
		}
	}
	if availability != "" {
		rec["availability"] = availability
	}
	if ratingVal != "" {
		rec["rating"] = ratingVal
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{rec},
	}
}

func b52Wave2UpgradedExtractTargetHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var prodObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 30) {
		if wave2UpgradedHasType(obj, "Product", "ProductGroup") {
			prodObj = obj
			break
		}
	}

	h1 := waveCommonExtractH1(rawHTML)
	titleTag := waveCommonCleanText(extractTitleLinearQuick(truncateUTF8SafeFullDocGo(rawHTML, 32768)))
	titleTag = strings.TrimSpace(strings.TrimSuffix(titleTag, ": Target"))
	canonical := b52Wave2UpgradedExtractCanonical(rawHTML)
	metaDesc := wave2UpgradedFirstNonEmpty(waveCommonExtractMetaBounded(rawHTML, "description"), waveCommonExtractMetaBounded(rawHTML, "og:description"))

	tcin := ""
	if m := b52Wave2UpgradedRxTargetTCIN.FindStringSubmatch(baseURL); len(m) == 2 {
		tcin = m[1]
	} else if canonical != "" {
		if m := b52Wave2UpgradedRxTargetTCIN.FindStringSubmatch(canonical); len(m) == 2 {
			tcin = m[1]
		}
	}

	var name, sku, gtin, brand, price, currency, availability, desc string
	if prodObj != nil {
		name = waveCommonCleanText(wave2UpgradedStringVal(prodObj["name"]))
		sku = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(prodObj["sku"]), tcin)
		gtin = b52Wave2UpgradedStrictGTINFromObj(prodObj)
		brand = wave2UpgradedExtractNameField(prodObj["brand"])
		price, currency, availability = b52Wave2UpgradedExtractOffer(prodObj["offers"])
		desc = waveCommonCleanText(wave2UpgradedStringVal(prodObj["description"]))
	} else {
		// Tier 2: Live Target SSR HTML without JSON-LD (verified on A-1000000076)
		if h1 == "" || waveCommonIsNegativeTitle(h1, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(h1, &wave2UpgradedNegShellOpts.Title) {
			return nil
		}
		if tcin == "" && metaDesc == "" && canonical == "" {
			return nil
		}
		name = h1
		sku = tcin
		desc = metaDesc
		if bm := b52Wave2UpgradedRxTargetBrand.FindStringSubmatch(rawHTML); len(bm) == 2 {
			brand = waveCommonCleanText(bm[1])
		}
		if pm := b52Wave2UpgradedRxTargetPrice.FindStringSubmatch(rawHTML); len(pm) == 2 {
			price = b52Wave2UpgradedFormatPrice(pm[1])
		} else if rm := b52Wave2UpgradedRxTargetRetail.FindStringSubmatch(rawHTML); len(rm) == 2 {
			price = b52Wave2UpgradedFormatPrice(rm[1])
		}
		if price != "" {
			currency = "USD"
		}
	}

	name = wave2UpgradedFirstNonEmpty(name, h1, titleTag)
	if name == "" || waveCommonIsNegativeTitle(name, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(name, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}
	if price != "" && currency == "" {
		currency = "USD"
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(name)
	md.WriteString("\n\n")
	if brand != "" {
		md.WriteString("- **Brand**: ")
		md.WriteString(brand)
		md.WriteByte('\n')
	}
	if sku != "" {
		md.WriteString("- **TCIN**: ")
		md.WriteString(sku)
		md.WriteByte('\n')
	}
	if gtin != "" {
		md.WriteString("- **GTIN**: ")
		md.WriteString(gtin)
		md.WriteByte('\n')
	}
	if price != "" {
		md.WriteString("- **Price**: ")
		md.WriteString(price)
		if currency != "" {
			md.WriteByte(' ')
			md.WriteString(currency)
		}
		md.WriteByte('\n')
	}
	if availability != "" {
		md.WriteString("- **Availability**: ")
		md.WriteString(availability)
		md.WriteByte('\n')
	}
	if canonical != "" {
		md.WriteString("- **Canonical**: ")
		md.WriteString(canonical)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"title": name,
		"url":   wave2UpgradedFirstNonEmpty(canonical, baseURL),
	}
	if sku != "" {
		rec["tcin"] = sku
	}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	if brand != "" {
		rec["brand"] = brand
	}
	if price != "" {
		rec["price"] = price
		if currency != "" {
			rec["currency"] = currency
		}
	}
	if availability != "" {
		rec["availability"] = availability
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{rec},
	}
}

var b52ReWave2bHCHelpjuiceWhen = newLazyRegexp(`(?i)\b(\d{1,2}/\d{1,2}/\d{4}(?:\s+\d{1,2}:\d{2}\s*(?:am|pm))?|(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\s+\d{1,2},\s*\d{4})\b`)

var b52ReWave2bHCD360Date = newLazyRegexp(`(?i)(?:Updated|Published)\s+on\s+([A-Za-z]+\s+\d{1,2},\s*\d{4})`)

func extractJSONLDAuthorName(v any) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, 120)
	case map[string]any:
		return wave2aPlain(tv["name"], 120)
	case []any:
		var names []string
		for _, item := range tv {
			if n := extractJSONLDAuthorName(item); n != "" {
				names = append(names, n)
			}
			if len(names) >= 3 {
				break
			}
		}
		return strings.Join(names, ", ")
	default:
		return ""
	}
}

func b52ExtractBreadcrumbTrailFromLD(rawHTML string) []string {
	lds := extractHelpCenterJSONLDArticles(rawHTML, "BreadcrumbList")
	for _, ld := range lds {
		items, ok := ld["itemListElement"].([]any)
		if !ok || len(items) == 0 {
			continue
		}
		var out []string
		for _, it := range items {
			obj, okObj := it.(map[string]any)
			if !okObj {
				continue
			}
			name := wave2aPlain(obj["name"], 120)
			if name == "" {
				if sub, okSub := obj["item"].(map[string]any); okSub {
					name = wave2aPlain(sub["name"], 120)
				}
			}
			if name != "" {
				out = append(out, name)
			}
			if len(out) >= 10 {
				break
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func b52ResolveHelpCenterHref(rawHref, baseURL string) string {
	href := strings.TrimSpace(rawHref)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
		return ""
	}
	if strings.HasPrefix(href, "https://") {
		return SanitizeSchemaHTTPSURL(href, baseURL)
	}
	bu, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	ref, rErr := url.Parse(href)
	if rErr != nil {
		return ""
	}
	resolved := bu.ResolveReference(ref)
	if resolved.Scheme != "https" {
		return ""
	}
	return SanitizeSchemaHTTPSURL(resolved.String(), baseURL)
}

func b52NormalizeHelpCenterKeywords(v any) []string {
	switch tv := v.(type) {
	case string:
		var out []string
		for _, p := range strings.Split(tv, ",") {
			if clean := SanitizeSchemaPlainField(p, 64); clean != "" {
				out = append(out, clean)
			}
			if len(out) >= 10 {
				break
			}
		}
		return out
	case []any:
		var out []string
		for _, it := range tv {
			if clean := wave2aPlain(it, 64); clean != "" {
				out = append(out, clean)
			}
			if len(out) >= 10 {
				break
			}
		}
		return out
	default:
		return nil
	}
}

// #43 freshdesk-portal
func b52RunFreshdeskPortalHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 180_000 {
		slice = slice[:180_000]
	}
	lowerPath := strings.ToLower(ctx.path)
	hostHit := strings.HasSuffix(ctx.host, ".freshdesk.com") &&
		(strings.Contains(lowerPath, "/solutions/") || strings.Contains(lowerPath, "/support/"))
	rawDomCandidate := strings.Contains(slice, "fw-content--single-article") ||
		strings.Contains(slice, "article-content-wrapper") ||
		strings.Contains(slice, "sol-breadcrumb") ||
		strings.Contains(slice, "folder-items") ||
		strings.Contains(slice, "folder-content")
	scriptMarkerHit := strings.Contains(slice, "window.store") && strings.Contains(slice, "currentPageName")
	if !hostHit && !rawDomCandidate && !scriptMarkerHit {
		return nil
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		domMarkerHit = strings.Contains(stripped, "fw-content--single-article") ||
			strings.Contains(stripped, "article-content-wrapper") ||
			strings.Contains(stripped, "sol-breadcrumb") ||
			strings.Contains(stripped, "folder-items") ||
			strings.Contains(stripped, "folder-content")
	}
	if !hostHit && !domMarkerHit && !scriptMarkerHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe180K()
	if strings.Contains(lowerSlice, "the page you were looking for doesn") ||
		strings.Contains(lowerSlice, "doesn't exist (404)") {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	hasExplicitFreshdeskDOM := doc.First(".article-content-wrapper, .fw-content--single-article, .sol-breadcrumb, .folder-items, .folder-content") != nil
	if !hostHit && !hasExplicitFreshdeskDOM && !scriptMarkerHit {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	fdSelectors := []string{
		".article-content-wrapper",
		".fw-content--single-article",
		".article-body",
		"article.kb-article",
	}
	if hostHit || doc.First(".fw-content--single-article, .sol-breadcrumb") != nil {
		fdSelectors = append(fdSelectors, "article")
	}
	var bodyNode *HTMLNode
	var bodyIsBareFallback bool
	for _, sel := range fdSelectors {
		if cand := doc.First(sel); cand != nil && strings.TrimSpace(cand.Text()) != "" {
			bodyNode = cand
			bodyIsBareFallback = (sel == "article")
			break
		}
	}

	if bodyNode != nil {
		if isHelpCenterErrorBodyNode(bodyNode, bodyIsBareFallback) {
			return nil
		}
		skipTags := map[string]bool{"script": true, "style": true, "noscript": true}
		skipClasses := map[string]bool{
			"plans-table":            true,
			"css-article-navigation": true,
			"article-votes":          true,
			"print-icon":             true,
		}
		bodyHTML := serializeHTMLNodeExcluding(bodyNode, skipTags, skipClasses)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(
				doc.Text(".page-title"),
				doc.Text(".article-title"),
				doc.Text("h1"),
			),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		var breadcrumbs []string
		for _, bc := range doc.Select(".sol-breadcrumb a, a.sol-breadcrumb", 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		modDate := normalizeHelpCenterDate(doc.Text(".author-info"))
		author := SanitizeSchemaPlainField(doc.Text(".author"), 120)

		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if ogSite != "" {
			mdParts = append(mdParts, "- **Portal**: "+escapeDeclMarkdownBrackets(ogSite))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if modDate != "" {
			mdParts = append(mdParts, "- **Updated**: "+modDate)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Author:        author,
			PublishedTime: modDate,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// Folder / category listing branch
	var allLinks []*HTMLNode
	for _, sel := range []string{
		".folder-items a",
		".folder-content a",
		`a[href*="/solutions/articles/"]`,
	} {
		hits := doc.Select(sel, 200)
		if len(hits) > 0 {
			allLinks = hits
			break
		}
	}
	if len(allLinks) == 0 {
		return nil
	}
	var rows [][]string
	var recs []map[string]any
	var links []string
	seenURLs := make(map[string]bool)
	totalItems := 0
	truncated := false
	for _, a := range allLinks {
		href, okH := a.Attr("href")
		if !okH {
			continue
		}
		absURL := b52ResolveHelpCenterHref(href, ctx.baseURL)
		if absURL == "" || (!strings.Contains(absURL, "/solutions/articles/") && !strings.Contains(absURL, "/solutions/folders/")) {
			continue
		}
		if seenURLs[absURL] {
			continue
		}
		seenURLs[absURL] = true
		artTitle := SanitizeSchemaPlainField(a.Text(), 180)
		if artTitle == "" {
			continue
		}
		totalItems++
		if len(recs) >= wave2bHelpCenterMaxRecords {
			truncated = true
			continue
		}
		rows = append(rows, []string{escapeDeclMarkdownBrackets(artTitle), absURL})
		recs = append(recs, map[string]any{
			"type":  "article",
			"title": artTitle,
			"url":   absURL,
		})
		links = append(links, absURL)
	}
	if len(recs) == 0 {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".page-title"), doc.Text("h1")),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalItems),
		Returned:    wave2aIntPtr(len(recs)),
	}
	if truncated {
		res.Truncated = wave2aBoolPtr(true)
	}
	return res
}

// #44 intercom-help
func b52RenderIntercomBlocksMD(blocks []any, baseURL string, htmlToMD func(frag, base string) (string, []string), depth int, count *int) (string, []string) {
	if depth > wave2bHelpCenterMaxDepth || len(blocks) == 0 || *count >= wave2bHelpCenterMaxBlocks {
		return "", nil
	}
	var parts []string
	var links []string
	for _, rawBlk := range blocks {
		if *count >= wave2bHelpCenterMaxBlocks {
			break
		}
		blk, ok := rawBlk.(map[string]any)
		if !ok || blk == nil {
			continue
		}
		*count++
		bType := strings.ToLower(strings.TrimSpace(jsonScalarToString(blk["type"])))
		rawText := jsonScalarToString(blk["text"])
		switch bType {
		case "heading", "subheading":
			txt, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD)
			links = append(links, lks...)
			clean := SanitizeSchemaPlainField(txt, 240)
			if clean != "" {
				if bType == "subheading" {
					parts = append(parts, "### "+escapeDeclMarkdownBrackets(clean))
				} else {
					parts = append(parts, "## "+escapeDeclMarkdownBrackets(clean))
				}
			}
		case "unorderednestedlist", "orderednestedlist", "list":
			if items, okItems := blk["items"].([]any); okItems && len(items) > 0 {
				var listLines []string
				for idx, rawItem := range items {
					if *count >= wave2bHelpCenterMaxBlocks {
						break
					}
					itemObj, okIO := rawItem.(map[string]any)
					if !okIO {
						continue
					}
					if subBlocks, okSB := itemObj["content"].([]any); okSB && len(subBlocks) > 0 {
						itemMD, lks := b52RenderIntercomBlocksMD(subBlocks, baseURL, htmlToMD, depth+1, count)
						links = append(links, lks...)
						itemLine := strings.TrimSpace(strings.ReplaceAll(itemMD, "\n\n", " "))
						if itemLine != "" {
							prefix := "- "
							if bType == "orderednestedlist" {
								prefix = strconv.Itoa(idx+1) + ". "
							}
							listLines = append(listLines, prefix+itemLine)
						}
					}
				}
				if len(listLines) > 0 {
					parts = append(parts, strings.Join(listLines, "\n"))
					continue
				}
			}
			if md, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD); md != "" {
				links = append(links, lks...)
				parts = append(parts, md)
			}
		case "code":
			codeTxt := sanitizeWave2bCodeBlockText(rawText, 16000)
			if codeTxt != "" {
				parts = append(parts, "```\n"+codeTxt+"\n```")
			}
		case "callout", "quote":
			md, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD)
			links = append(links, lks...)
			if md != "" {
				parts = append(parts, "> "+strings.ReplaceAll(md, "\n", "\n> "))
			}
		case "image":
			if imgURL := SanitizeSchemaHTTPSURL(blk["url"], baseURL); imgURL != "" {
				links = append(links, imgURL)
			}
		default:
			if rawText != "" {
				md, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD)
				links = append(links, lks...)
				if md != "" {
					parts = append(parts, md)
				}
			}
			if subBlocks, okSB := blk["content"].([]any); okSB && len(subBlocks) > 0 {
				subMD, lks := b52RenderIntercomBlocksMD(subBlocks, baseURL, htmlToMD, depth+1, count)
				links = append(links, lks...)
				if subMD != "" {
					parts = append(parts, subMD)
				}
			}
		}
	}
	return strings.Join(parts, "\n\n"), links
}

func b52RunIntercomHelpHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	hasNextData := strings.Contains(slice, "__NEXT_DATA__")
	hostHit := strings.HasSuffix(ctx.host, ".intercom.help")
	rawDomCandidate := strings.Contains(slice, "DocsArticle_") ||
		strings.Contains(slice, "DocsCollection_") ||
		strings.Contains(slice, `id="docs-main"`)
	nextDataMarker := hasNextData && (strings.Contains(slice, `"articleContent"`) || strings.Contains(slice, `"helpCenterSite"`) || strings.Contains(slice, `"articleSummaries"`))
	if !hostHit && !rawDomCandidate && !nextDataMarker {
		return nil
	}
	var stripped string
	getStripped := func() string {
		if stripped == "" {
			stripped = stripScriptsStylesNoscriptDeclHTML(slice)
		}
		return stripped
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		s := getStripped()
		domMarkerHit = strings.Contains(s, "DocsArticle_") ||
			strings.Contains(s, "DocsCollection_") ||
			strings.Contains(s, `id="docs-main"`)
	}
	if !hostHit && !domMarkerHit && !nextDataMarker {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	// Check visible stripped HTML (not __NEXT_DATA__ intl dictionary) for Intercom 404 copy.
	lowerVisible := asciiLowerExtractString(getStripped())
	if strings.Contains(lowerVisible, "that page doesn") && strings.Contains(lowerVisible, "uh oh") {
		return nil
	}

	var doc *HTMLDoc
	getDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(getStripped(), wave2bHelpCenterMaxHTMLBytes)
		}
		return doc
	}
	ogTitle := ""
	ogSite := ""
	pageTitle := extractTitleLinearQuick(slice)
	if waveCommonIsNegativeTitle(pageTitle, &wave2bHelpCenterNegShellOpts.Title) || isHelpCenterExactErrorHeading(pageTitle) {
		return nil
	}

	// Primary: __NEXT_DATA__ hydration
	if nextJSON := extractNextDataJSONDeclHTML(ctx.rawHTML); nextJSON != "" {
		if parsed, ok := decodeJSONWithNumbers([]byte(nextJSON)); ok {
			if rootObj, okObj := parsed.(map[string]any); okObj {
				if pp, okPP := getByDotPath(rootObj, "props.pageProps").(map[string]any); okPP {
					var breadcrumbs []string
					if bcArr, okBC := pp["breadcrumbs"].([]any); okBC {
						for _, rawBC := range bcArr {
							if bcObj, okBCO := rawBC.(map[string]any); okBCO {
								if nm := wave2aPlain(bcObj["name"], 100); nm != "" {
									breadcrumbs = append(breadcrumbs, nm)
								}
							}
						}
					}
					if ac, okAC := pp["articleContent"].(map[string]any); okAC && ac != nil {
						title := extractHelpCenterTitleFallback(
							wave2aPlain(ac["title"], 280),
							ogTitle,
							ogSite,
							pageTitle,
							ctx.baseURL,
						)
						desc := wave2aPlain(ac["description"], 360)
						updated := normalizeHelpCenterDate(firstNonEmptyWave2a(
							jsonScalarToString(ac["lastUpdatedDate"]),
							jsonScalarToString(ac["lastUpdated"]),
						))
						var author string
						if authObj, okAuth := ac["author"].(map[string]any); okAuth {
							author = wave2aPlain(authObj["name"], 120)
						}
						var bodyMD string
						var links []string
						if blocks, okBlocks := ac["blocks"].([]any); okBlocks && len(blocks) > 0 {
							cnt := 0
							bodyMD, links = b52RenderIntercomBlocksMD(blocks, ctx.baseURL, ctx.htmlToMD, 0, &cnt)
						}
						if strings.TrimSpace(bodyMD) == "" {
							bodyMD = wave2aPlain(ac["markdown"], 32000)
						}
						if strings.TrimSpace(bodyMD) == "" && desc != "" {
							bodyMD = desc
						}
						if strings.TrimSpace(bodyMD) != "" {
							var mdParts []string
							if title != "" {
								mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
							}
							if desc != "" && desc != bodyMD {
								mdParts = append(mdParts, "> "+escapeDeclMarkdownBrackets(desc))
							}
							if len(breadcrumbs) > 0 {
								mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
							}
							if author != "" {
								mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
							}
							if updated != "" {
								mdParts = append(mdParts, "- **Updated**: "+updated)
							}
							mdParts = append(mdParts, bodyMD)
							return &DeclarativePostFetchResult{
								ExtractorID:   extractorID,
								Title:         title,
								Description:   desc,
								Author:        author,
								PublishedTime: updated,
								Markdown:      strings.Join(mdParts, "\n\n"),
								Links:         links,
							}
						}
					}

					if col, okCol := pp["collection"].(map[string]any); okCol && col != nil {
						title := extractHelpCenterTitleFallback(
							firstNonEmptyWave2a(wave2aPlain(col["name"], 280), wave2aPlain(col["title"], 280)),
							ogTitle,
							ogSite,
							pageTitle,
							ctx.baseURL,
						)
						desc := wave2aPlain(col["description"], 360)
						rawArts, _ := col["articleSummaries"].([]any)
						if len(rawArts) == 0 {
							rawArts, _ = col["articles"].([]any)
						}
						var rows [][]string
						var recs []map[string]any
						var links []string
						truncated := false
						totalCount := 0
						for _, ra := range rawArts {
							ao, okAO := ra.(map[string]any)
							if !okAO {
								continue
							}
							atitle := wave2aPlain(ao["title"], 180)
							if atitle == "" {
								continue
							}
							totalCount++
							if len(recs) >= wave2bHelpCenterMaxRecords {
								truncated = true
								continue
							}
							aurl := b52ResolveHelpCenterHref(jsonScalarToString(ao["url"]), ctx.baseURL)
							asum := wave2aPlain(ao["summary"], 220)
							aupd := normalizeHelpCenterDate(jsonScalarToString(ao["lastUpdatedDate"]))
							rec := map[string]any{"type": "article", "title": atitle}
							if aurl != "" {
								rec["url"] = aurl
								links = append(links, aurl)
							}
							if asum != "" {
								rec["summary"] = asum
							}
							if aupd != "" {
								rec["updatedAt"] = aupd
							}
							recs = append(recs, rec)
							rows = append(rows, []string{escapeDeclMarkdownBrackets(atitle), firstNonEmptyWave2a(aurl, "-")})
						}
						if len(recs) > 0 {
							var mdParts []string
							if title != "" {
								mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
							}
							if desc != "" {
								mdParts = append(mdParts, escapeDeclMarkdownBrackets(desc))
							}
							mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
							res := &DeclarativePostFetchResult{
								ExtractorID: extractorID,
								Title:       title,
								Description: desc,
								Markdown:    strings.Join(mdParts, "\n\n"),
								Links:       links,
								Records:     recs,
								Total:       wave2aIntPtr(totalCount),
								Returned:    wave2aIntPtr(len(recs)),
							}
							if truncated {
								res.Truncated = wave2aBoolPtr(true)
							}
							return res
						}
					}
				}
			}
		}
	}

	doc = getDoc()
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	hasExplicitIntercomDOM := doc.First(`[class*="DocsArticle_"], [class*="DocsCollection_"], #docs-main`) != nil
	ogTitle = SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite = SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle = extractHelpCenterDocTitle(doc)
	if !hostHit && !hasExplicitIntercomDOM && len(extractHelpCenterJSONLDArticles(ctx.rawHTML, "TechArticle")) == 0 {
		return nil
	}
	if hasNextData && doc.First("article") == nil && !hasExplicitIntercomDOM && len(extractHelpCenterJSONLDArticles(ctx.rawHTML, "Article", "TechArticle")) == 0 {
		return nil
	}

	// Fallback: JSON-LD Article / TechArticle or DOM <article>
	lds := extractHelpCenterJSONLDArticles(ctx.rawHTML, "Article", "TechArticle")
	var ldHeadline, ldDesc, ldAuthor, ldDate string
	if len(lds) > 0 {
		ld := lds[0]
		ldHeadline = wave2aPlain(ld["headline"], 280)
		if ldHeadline == "" {
			ldHeadline = wave2aPlain(ld["name"], 280)
		}
		ldDesc = wave2aPlain(ld["description"], 360)
		ldAuthor = extractJSONLDAuthorName(ld["author"])
		ldDate = normalizeHelpCenterDate(firstNonEmptyWave2a(
			jsonScalarToString(ld["dateModified"]),
			jsonScalarToString(ld["datePublished"]),
		))
	}
	var bodyHTML string
	for _, sel := range []string{"article", "#docs-main .article", "#docs-main"} {
		if n := doc.First(sel); n != nil && strings.TrimSpace(n.Text()) != "" {
			if isHelpCenterErrorBodyNode(n, true) {
				return nil
			}
			bodyHTML = serializeHTMLNodeExcluding(n, map[string]bool{"script": true, "style": true, "nav": true, "h1": true}, nil)
			break
		}
	}
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" && ldDesc == "" {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text("h1"), ldHeadline),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	if ldAuthor != "" {
		mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(ldAuthor))
	}
	if ldDate != "" {
		mdParts = append(mdParts, "- **Updated**: "+ldDate)
	}
	if bodyMD != "" {
		mdParts = append(mdParts, bodyMD)
	} else if ldDesc != "" {
		mdParts = append(mdParts, escapeDeclMarkdownBrackets(ldDesc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   ldDesc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
	}
}

// #45 helpscout-docs
func b52RunHelpScoutDocsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 180_000 {
		slice = slice[:180_000]
	}
	hostHit := strings.HasSuffix(ctx.host, ".helpscoutdocs.com")
	rawDomCandidate := strings.Contains(slice, `id="fullArticle"`) ||
		strings.Contains(slice, `id='fullArticle'`) ||
		strings.Contains(slice, "helpscoutdocs") ||
		strings.Contains(slice, "articleList")
	beaconHit := strings.Contains(slice, "beacon-v2.helpscout.net")
	if !hostHit && !rawDomCandidate && !beaconHit {
		return nil
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		domMarkerHit = strings.Contains(stripped, `id="fullArticle"`) ||
			strings.Contains(stripped, `id='fullArticle'`) ||
			strings.Contains(stripped, "helpscoutdocs") ||
			(strings.Contains(stripped, "articleList") && (strings.Contains(stripped, `id="main-content"`) || strings.Contains(stripped, "helpscout")))
	}
	if !hostHit && !domMarkerHit && !beaconHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe180K()
	if strings.Contains(lowerSlice, `id="errorcontainer"`) ||
		strings.Contains(lowerSlice, "<h1>page not found</h1>") ||
		strings.Contains(lowerSlice, "<h1>not found</h1>") ||
		strings.Contains(lowerSlice, "- not found</title>") {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if doc.First("#errorContainer") != nil || hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	if art := doc.First("#fullArticle"); art != nil {
		if isHelpCenterErrorBodyNode(art, false) {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(art.Text("h1.title"), art.Text("h1"), doc.Text("h1")),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		updated := normalizeHelpCenterDate(firstNonEmptyWave2a(
			art.AttrOf("time.lu", "datetime"),
			art.Text("time.lu"),
			doc.AttrOf("time.lu", "datetime"),
		))
		breadcrumbs := b52ExtractBreadcrumbTrailFromLD(ctx.rawHTML)
		skipTags := map[string]bool{"script": true, "style": true, "noscript": true}
		skipClasses := map[string]bool{"printArticle": true, "articleRatings": true, "title": true}
		bodyHTML := serializeHTMLNodeExcluding(art, skipTags, skipClasses)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// Collection list branch
	if listItems := doc.Select("ul.articleList li a", 200); len(listItems) > 0 {
		var rows [][]string
		var recs []map[string]any
		var links []string
		totalItems := 0
		truncated := false
		for _, a := range listItems {
			href, okH := a.Attr("href")
			if !okH {
				continue
			}
			absURL := b52ResolveHelpCenterHref(href, ctx.baseURL)
			atitle := SanitizeSchemaPlainField(a.Text(), 180)
			if absURL == "" || atitle == "" {
				continue
			}
			totalItems++
			if len(recs) >= wave2bHelpCenterMaxRecords {
				truncated = true
				continue
			}
			rows = append(rows, []string{escapeDeclMarkdownBrackets(atitle), absURL})
			recs = append(recs, map[string]any{"type": "article", "title": atitle, "url": absURL})
			links = append(links, absURL)
		}
		if len(recs) > 0 {
			title := extractHelpCenterTitleFallback(
				firstNonEmptyWave2a(doc.Text("#main-content h1"), doc.Text("h1")),
				ogTitle,
				ogSite,
				pageTitle,
				ctx.baseURL,
			)
			var mdParts []string
			if title != "" {
				mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
			}
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
			res := &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Markdown:    strings.Join(mdParts, "\n\n"),
				Links:       links,
				Records:     recs,
				Total:       wave2aIntPtr(totalItems),
				Returned:    wave2aIntPtr(len(recs)),
			}
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
			return res
		}
	}

	// Generic host fallback when host is explicitly *.helpscoutdocs.com
	if hostHit {
		if art := doc.First("article"); art != nil {
			if isHelpCenterErrorBodyNode(art, true) {
				return nil
			}
			bodyHTML := serializeHTMLNodeExcluding(art, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
			bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
			if strings.TrimSpace(bodyMD) != "" {
				title := extractHelpCenterTitleFallback(doc.Text("h1"), ogTitle, ogSite, pageTitle, ctx.baseURL)
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + bodyMD,
					Links:       links,
				}
			}
		}
	}
	return nil
}

// #46 kb-platform-pack (Document360, Helpjuice, KnowledgeOwl)
func b52RunKBPlatformPackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 200_000 {
		slice = slice[:200_000]
	}

	rawD360 := strings.Contains(slice, "data-d360-site-theme") ||
		strings.Contains(slice, "d360-article") ||
		strings.Contains(slice, "editor360-published-content") ||
		strings.Contains(slice, "editor360-preview-content")
	rawHelpjuice := strings.Contains(slice, "helpjuice-article-body-content") ||
		strings.Contains(slice, "helpjuice-editor-content") ||
		((strings.Contains(slice, "static.helpjuice.com") || strings.Contains(slice, "assets.helpjuice.com")) && strings.Contains(slice, "article-title"))
	rawKnowledgeOwl := strings.Contains(slice, "hg-site") ||
		strings.Contains(slice, "ko-documentation-categories") ||
		strings.Contains(slice, "hg-article-body") ||
		strings.Contains(slice, "faq-nav-content")

	if !rawD360 && !rawHelpjuice && !rawKnowledgeOwl {
		return nil
	}

	stripped := stripScriptsStylesNoscriptDeclHTML(slice)
	isD360 := rawD360 && (strings.Contains(stripped, "data-d360-site-theme") ||
		strings.Contains(stripped, "d360-article") ||
		strings.Contains(stripped, "editor360-published-content") ||
		strings.Contains(stripped, "editor360-preview-content"))
	isHelpjuice := rawHelpjuice && (strings.Contains(stripped, "helpjuice-article-body-content") ||
		strings.Contains(stripped, "helpjuice-editor-content") ||
		((strings.Contains(slice, "static.helpjuice.com") || strings.Contains(slice, "assets.helpjuice.com")) && strings.Contains(stripped, "article-title")))
	isKnowledgeOwl := rawKnowledgeOwl && (strings.Contains(stripped, "hg-site") ||
		strings.Contains(stripped, "ko-documentation-categories") ||
		strings.Contains(stripped, "hg-article-body") ||
		strings.Contains(stripped, "faq-nav-content"))

	if !isD360 && !isHelpjuice && !isKnowledgeOwl {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := b52LowerProbe200K(ctx)

	// Platform-specific 404 & login-wall guards (Rule 3)
	if strings.Contains(lowerSlice, "oops! page not found") ||
		strings.Contains(lowerSlice, "<title>helpjuice login</title>") ||
		strings.Contains(lowerSlice, "helpjuice – 404") ||
		strings.Contains(lowerSlice, "helpjuice - 404") ||
		strings.Contains(lowerSlice, "4o’4!") ||
		strings.Contains(lowerSlice, "4o'4!") ||
		strings.Contains(lowerSlice, "article not found | knowledgeowl") ||
		(strings.Contains(lowerSlice, "welcome back!") && strings.Contains(lowerSlice, "helpjuice")) {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	if isD360 {
		var bodyNode *HTMLNode
		for _, sel := range []string{"article.editor360-preview-content", "d360-article#articleContent", "#articleContent"} {
			if n := doc.First(sel); n != nil && strings.TrimSpace(n.Text()) != "" {
				bodyNode = n
				break
			}
		}
		if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, false) {
			return nil
		}
		skipTags := map[string]bool{
			"script":                    true,
			"style":                     true,
			"noscript":                  true,
			"d360-social-sharing":       true,
			"d360-article-more-options": true,
			"d360-feedback-question":    true,
		}
		skipClasses := map[string]bool{"non-visibility-content": true, "article-title": true}
		bodyHTML := serializeHTMLNodeExcluding(bodyNode, skipTags, skipClasses)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(doc.Text("h1.article-title"), doc.Text("h1")),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		var breadcrumbs []string
		for _, bc := range doc.Select(`.breadcrumb-nav a`, 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		var updated string
		if infoTxt := doc.Text(".article-info-top"); infoTxt != "" {
			if m := b52ReWave2bHCD360Date.FindStringSubmatch(infoTxt); len(m) >= 2 {
				updated = normalizeHelpCenterDate(m[1])
			}
		}
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	if isHelpjuice {
		var bodyNode *HTMLNode
		for _, sel := range []string{".helpjuice-article-body-content", ".helpjuice-editor-content"} {
			if n := doc.First(sel); n != nil && strings.TrimSpace(n.Text()) != "" {
				bodyNode = n
				break
			}
		}
		if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, false) {
			return nil
		}
		bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true}, nil)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		// Never grab generic h1 on Helpjuice because hidden modal h1.intro.center exists on the page
		title := extractHelpCenterTitleFallback(
			doc.Text("h1.article-title"),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		desc := SanitizeSchemaPlainField(doc.Text("p.article-description"), 360)
		var breadcrumbs []string
		for _, bc := range doc.Select("ul.breadcrumbs a", 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		var updated string
		for _, candidate := range []string{doc.Text("a.last_updated"), doc.Text(".author")} {
			if m := b52ReWave2bHCHelpjuiceWhen.FindStringSubmatch(candidate); len(m) >= 2 {
				if d := normalizeHelpCenterDate(m[1]); d != "" {
					updated = d
					break
				}
			}
		}
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if desc != "" {
			mdParts = append(mdParts, "> "+escapeDeclMarkdownBrackets(desc))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Description:   desc,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// KnowledgeOwl branch
	if artBody := doc.First(".hg-article-body"); artBody != nil && strings.TrimSpace(artBody.Text()) != "" {
		if isHelpCenterErrorBodyNode(artBody, false) {
			return nil
		}
		bodyHTML := serializeHTMLNodeExcluding(artBody, map[string]bool{"script": true, "style": true}, nil)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(doc.Text("h1.hg-article-title"), doc.Text("h1")),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		var breadcrumbs []string
		for _, bc := range doc.Select("ul.hg-breadcrumbs a", 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		updated := normalizeHelpCenterDate(doc.Text(".metadata"))
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// KnowledgeOwl category listing branch
	if catLinks := doc.Select(".faq-nav-content .article-block a", 200); len(catLinks) > 0 {
		var rows [][]string
		var recs []map[string]any
		var links []string
		totalItems := 0
		truncated := false
		for _, a := range catLinks {
			href, okH := a.Attr("href")
			if !okH {
				continue
			}
			absURL := b52ResolveHelpCenterHref(href, ctx.baseURL)
			atitle := SanitizeSchemaPlainField(a.Text(), 180)
			if absURL == "" || atitle == "" {
				continue
			}
			totalItems++
			if len(recs) >= wave2bHelpCenterMaxRecords {
				truncated = true
				continue
			}
			rows = append(rows, []string{escapeDeclMarkdownBrackets(atitle), absURL})
			recs = append(recs, map[string]any{"type": "article", "title": atitle, "url": absURL})
			links = append(links, absURL)
		}
		if len(recs) > 0 {
			title := extractHelpCenterTitleFallback(
				firstNonEmptyWave2a(doc.Text("h1.faq-header"), doc.Text("h1")),
				ogTitle,
				ogSite,
				pageTitle,
				ctx.baseURL,
			)
			desc := SanitizeSchemaPlainField(doc.Text(".faq-top-description"), 360)
			var mdParts []string
			if title != "" {
				mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
			}
			if desc != "" {
				mdParts = append(mdParts, escapeDeclMarkdownBrackets(desc))
			}
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
			res := &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Description: desc,
				Markdown:    strings.Join(mdParts, "\n\n"),
				Links:       links,
				Records:     recs,
				Total:       wave2aIntPtr(totalItems),
				Returned:    wave2aIntPtr(len(recs)),
			}
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
			return res
		}
	}
	return nil
}

// #47 servicenow-kb
func b52RunServiceNowKBHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	lowerBase := strings.ToLower(ctx.baseURL)
	lowerPath := strings.ToLower(ctx.path)
	isSNHost := strings.HasSuffix(ctx.host, ".service-now.com")
	isSupportSNKB := ctx.host == "support.servicenow.com" &&
		(strings.HasPrefix(lowerPath, "/kb") || strings.Contains(lowerBase, "kb_view.do") || strings.Contains(lowerBase, "sysparm_article="))
	urlHit := strings.Contains(lowerBase, "kb_article_view") ||
		strings.Contains(lowerBase, "kb_article") ||
		strings.Contains(lowerBase, "kb_view.do") ||
		strings.Contains(lowerBase, "sysparm_article=") ||
		isSupportSNKB
	rawDomCandidate := strings.Contains(slice, `ng-app="sn.$sp"`) ||
		strings.Contains(slice, "hi-kb-article-content") ||
		strings.Contains(slice, "kb-article-content") ||
		strings.Contains(slice, `id="kb_article"`) ||
		strings.Contains(slice, `class="kb_article"`)
	techArticleOnSNHost := (isSNHost || isSupportSNKB) && strings.Contains(slice, `"TechArticle"`)
	if !urlHit && !rawDomCandidate && !techArticleOnSNHost {
		return nil
	}
	domMarkerHit := false
	snAppHit := false
	if rawDomCandidate {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		snAppHit = strings.Contains(stripped, `ng-app="sn.$sp"`)
		domMarkerHit = snAppHit ||
			strings.Contains(stripped, "hi-kb-article-content") ||
			strings.Contains(stripped, "kb-article-content") ||
			strings.Contains(stripped, `id="kb_article"`) ||
			strings.Contains(stripped, `class="kb_article"`)
	}
	markerHit := urlHit || domMarkerHit || techArticleOnSNHost
	if !markerHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe512K()
	if strings.Contains(lowerSlice, "the article you are looking for") ||
		strings.Contains(lowerSlice, "article not found") ||
		strings.Contains(lowerSlice, "record not found") ||
		strings.Contains(lowerSlice, "external_logout_complete") {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	// 1. Primary: TechArticle JSON-LD (or Article JSON-LD when SN KB URL/DOM markers are present)
	ldTypes := []string{"TechArticle"}
	if urlHit || domMarkerHit {
		ldTypes = append(ldTypes, "Article")
	}
	lds := extractHelpCenterJSONLDArticles(ctx.rawHTML, ldTypes...)
	for _, ld := range lds {
		articleBodyRaw := jsonScalarToString(ld["articleBody"])
		if strings.TrimSpace(articleBodyRaw) == "" {
			continue
		}
		bodyMD, links := wave2aHTMLToMD(articleBodyRaw, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			continue
		}
		headline := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 280), wave2aPlain(ld["name"], 280))
		title := extractHelpCenterTitleFallback(headline, ogTitle, ogSite, pageTitle, ctx.baseURL)
		desc := wave2aPlain(ld["description"], 360)
		author := extractJSONLDAuthorName(ld["author"])
		pubDate := normalizeHelpCenterDate(firstNonEmptyWave2a(
			jsonScalarToString(ld["dateModified"]),
			jsonScalarToString(ld["datePublished"]),
		))
		keywords := b52NormalizeHelpCenterKeywords(ld["keywords"])
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if author != "" {
			mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			mdParts = append(mdParts, "- **Updated**: "+pubDate)
		}
		if len(keywords) > 0 {
			mdParts = append(mdParts, "- **Keywords**: "+escapeDeclMarkdownBrackets(strings.Join(keywords, ", ")))
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Description:   desc,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// Reject generic "Knowledge Article View - Now Support Portal" soft-404 when no TechArticle JSON-LD exists
	if strings.HasPrefix(strings.ToLower(pageTitle), "knowledge article view") {
		return nil
	}

	// 2. Fallback: Classic / rendered ServiceNow KB DOM
	snSelectors := []string{".kb-article-content", "#kb_article", ".kb_article", "article.kb-article"}
	if urlHit || snAppHit {
		snSelectors = append(snSelectors, "article")
	}
	var bodyNode *HTMLNode
	for _, sel := range snSelectors {
		if cand := doc.First(sel); cand != nil {
			txt := strings.TrimSpace(cand.Text())
			lowTxt := strings.ToLower(txt)
			if txt != "" && lowTxt != "loading..." && lowTxt != "loading" && !strings.Contains(lowTxt, "not found") {
				if isHelpCenterErrorBodyNode(cand, sel == "article") {
					return nil
				}
				bodyNode = cand
				break
			}
		}
	}
	if bodyNode == nil {
		return nil
	}
	bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" || strings.EqualFold(strings.TrimSpace(bodyMD), "loading...") {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".kb-article-title"), doc.Text("h1")),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	mdParts = append(mdParts, bodyMD)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
	}
}

// b52SalesforceHelpArticleBodyHTML rebuilds the full help.salesforce.com Knowledge article body (Description,
// Resolution, Additional Resources, ...) from the rendered <c-hc-knowledge-article> component: each
// `.article-headers` label becomes an <h2> and each `.article-content` section is kept in document order.
// Returns "" when the component (or any section content) is absent, e.g. on the unhydrated static shell.
func b52SalesforceHelpArticleBodyHTML(doc *HTMLDoc) string {
	if doc == nil {
		return ""
	}
	host := doc.First("c-hc-knowledge-article")
	if host == nil {
		return ""
	}
	skip := map[string]bool{"script": true, "style": true, "noscript": true}
	var sb strings.Builder
	sections := 0
	for _, part := range host.Select(".article-headers, .article-content", 40) {
		if strings.Contains(" "+part.AttrOrEmpty("class")+" ", " article-headers ") {
			if label := SanitizeSchemaPlainField(part.Text(), 120); label != "" {
				sb.WriteString("<h2>" + html.EscapeString(label) + "</h2>")
			}
			continue
		}
		if inner := serializeHTMLNodeExcluding(part, skip, nil); strings.TrimSpace(inner) != "" {
			sb.WriteString("<div>" + inner + "</div>")
			sections++
		}
	}
	if sections == 0 {
		return ""
	}
	return sb.String()
}

// #48 salesforce-knowledge
func b52RunSalesforceKnowledgeHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 200_000 {
		slice = slice[:200_000]
	}

	hostHit := strings.HasSuffix(ctx.host, ".force.com") ||
		strings.HasSuffix(ctx.host, ".my.site.com") ||
		ctx.host == "help.salesforce.com" ||
		ctx.host == "help.mulesoft.com"
	rawDomCandidate := strings.Contains(slice, "forceCommunity") ||
		strings.Contains(slice, "lightning-formatted-rich-text") ||
		strings.Contains(slice, "forceKnowledge") ||
		strings.Contains(slice, "selfServiceArticleLayout")
	siteforceTech := strings.Contains(slice, "siteforce:communityApp") && strings.Contains(slice, `"TechArticle"`)
	if !hostHit && !rawDomCandidate && !siteforceTech {
		return nil
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		domMarkerHit = strings.Contains(stripped, "forceCommunity") ||
			strings.Contains(stripped, "lightning-formatted-rich-text") ||
			strings.Contains(stripped, "forceKnowledge") ||
			strings.Contains(stripped, "selfServiceArticleLayout")
	}
	if !hostHit && !domMarkerHit && !siteforceTech {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := b52LowerProbe200K(ctx)

	// Reject JS/meta /s/login redirects and unhydrated Aura error shells; allow hydrated KB pages with a header /s/login nav link
	hasLoginRef := strings.Contains(lowerSlice, "/s/login") || strings.Contains(lowerSlice, "ec=302")
	hasRedirectShell := strings.Contains(lowerSlice, "window.location") ||
		strings.Contains(lowerSlice, "location.replace") ||
		strings.Contains(lowerSlice, "location.href") ||
		strings.Contains(lowerSlice, `http-equiv="refresh"`) ||
		strings.Contains(lowerSlice, `http-equiv='refresh'`)
	if (hasLoginRef && hasRedirectShell) ||
		(strings.Contains(lowerSlice, "sorry to interrupt") && strings.Contains(lowerSlice, "css error")) {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	// 1. TechArticle / Article JSON-LD (never match WebSite JSON-LD alone; if /s/login link is present, require TechArticle or Knowledge DOM)
	sfLDTypes := []string{"TechArticle"}
	if !hasLoginRef {
		sfLDTypes = append(sfLDTypes, "Article")
	}
	// help.salesforce.com renders the article inside the open shadow root of <c-hc-knowledge-article>
	// (flattened by the renderer); its TechArticle JSON-LD carries only a ~160-char truncated `description`.
	helpBodyHTML := b52SalesforceHelpArticleBodyHTML(doc)
	lds := extractHelpCenterJSONLDArticles(ctx.rawHTML, sfLDTypes...)
	for _, ld := range lds {
		rawBody := jsonScalarToString(ld["articleBody"])
		if strings.TrimSpace(rawBody) == "" {
			rawBody = helpBodyHTML
		}
		if strings.TrimSpace(rawBody) == "" {
			rawBody = jsonScalarToString(ld["description"])
		}
		if strings.TrimSpace(rawBody) == "" {
			continue
		}
		bodyMD, links := wave2aHTMLToMD(rawBody, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			continue
		}
		headline := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 280), wave2aPlain(ld["name"], 280))
		title := extractHelpCenterTitleFallback(headline, ogTitle, ogSite, pageTitle, ctx.baseURL)
		author := extractJSONLDAuthorName(ld["author"])
		pubDate := normalizeHelpCenterDate(firstNonEmptyWave2a(
			jsonScalarToString(ld["dateModified"]),
			jsonScalarToString(ld["datePublished"]),
		))
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if author != "" {
			mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			mdParts = append(mdParts, "- **Updated**: "+pubDate)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// 2. Hydrated Knowledge DOM
	sfSelectors := []string{
		".forceCommunityRichText",
		".uiOutputRichText",
		"lightning-formatted-rich-text",
		".selfServiceArticleLayout .article-content",
		".article-content",
		"article.kb-article",
	}
	if !hasLoginRef {
		sfSelectors = append(sfSelectors, "article")
	}
	var bodyNode *HTMLNode
	for _, sel := range sfSelectors {
		if cand := doc.First(sel); cand != nil {
			txt := strings.TrimSpace(cand.Text())
			lowTxt := strings.ToLower(txt)
			if txt != "" &&
				!strings.Contains(lowTxt, "sorry to interrupt") &&
				!strings.Contains(lowTxt, "css error") &&
				lowTxt != "loading" &&
				lowTxt != "loading..." {
				if isHelpCenterErrorBodyNode(cand, sel == "article") {
					return nil
				}
				bodyNode = cand
				break
			}
		}
	}
	if bodyNode == nil && helpBodyHTML == "" {
		return nil
	}
	bodyHTML := helpBodyHTML
	if bodyHTML == "" {
		bodyHTML = serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	}
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".article-head h1"), doc.Text("h1")),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	mdParts = append(mdParts, bodyMD)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
	}
}

// #49 confluence-public (JSON + SSR HTML)
func b52RunConfluencePublicHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	lowerPath := strings.ToLower(ctx.path)
	hostHit := strings.HasSuffix(ctx.host, ".atlassian.net") && strings.Contains(lowerPath, "/wiki/")
	rawDomCandidate := strings.Contains(slice, "ajs-site-title") ||
		strings.Contains(slice, "confluence-base-url") ||
		strings.Contains(slice, "ak-renderer-document") ||
		strings.Contains(slice, "contentLayout2") ||
		strings.Contains(slice, "wiki-content")
	if !hostHit && !rawDomCandidate {
		return nil
	}
	var stripped string
	getStripped := func() string {
		if stripped == "" {
			// Strip large inline <style>/<script>/<noscript> so 2MB Atlassian SSR pages keep their article body.
			stripped = stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
		}
		return stripped
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		s := getStripped()
		domMarkerHit = strings.Contains(s, "ajs-site-title") ||
			strings.Contains(s, "confluence-base-url") ||
			strings.Contains(s, "ak-renderer-document") ||
			strings.Contains(s, "contentLayout2") ||
			strings.Contains(s, "wiki-content")
	}
	if !hostHit && !domMarkerHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe512K()
	if strings.Contains(lowerSlice, `id="login-form"`) ||
		strings.Contains(lowerSlice, "log in to atlassian") {
		return nil
	}

	doc := ParseHTMLDoc(getStripped(), wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	hasConfluenceBody := false
	for _, sel := range []string{".ak-renderer-document", ".wiki-content"} {
		if cand := doc.First(sel); cand != nil {
			if !isHelpCenterErrorBodyNode(cand, false) {
				hasConfluenceBody = true
				break
			}
		}
	}
	if !hasConfluenceBody && (strings.Contains(lowerSlice, "you don't have permission") || strings.Contains(lowerSlice, "not permitted")) {
		lowerStripped := asciiLowerExtractString(getStripped())
		if strings.Contains(lowerStripped, "you don't have permission") || strings.Contains(lowerStripped, "not permitted") {
			return nil
		}
	}
	pageMetaTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-page-title"]`, "content"), 280)
	if waveCommonIsNegativeTitle(pageMetaTitle, &wave2bHelpCenterNegShellOpts.Title) || isHelpCenterExactErrorHeading(pageMetaTitle) {
		return nil
	}
	siteMetaTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-site-title"]`, "content"), 160)
	spaceName := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-space-name"]`, "content"), 140)
	spaceKey := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-space-key"]`, "content"), 64)
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	pageTitle := extractHelpCenterDocTitle(doc)

	confSelectors := []string{".ak-renderer-document", ".wiki-content"}
	if hostHit || doc.First(`meta[name="ajs-site-title"], meta[name="confluence-base-url"], .contentLayout2`) != nil {
		confSelectors = append(confSelectors, "#main-content", "article", "main")
	} else {
		// On non-Atlassian hosts without Confluence meta/layout markers, never fall back to bare #main-content/article/main.
		if !hasConfluenceBody {
			return nil
		}
	}
	var bodyNode *HTMLNode
	for _, sel := range confSelectors {
		if cand := doc.First(sel); cand != nil && strings.TrimSpace(cand.Text()) != "" {
			bodyNode = cand
			break
		}
	}
	if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, !hasConfluenceBody) {
		return nil
	}
	bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(pageMetaTitle, doc.Text("h1#title-text"), doc.Text("h1")),
		ogTitle,
		siteMetaTitle,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	if spaceName != "" || spaceKey != "" {
		spLabel := spaceName
		if spaceKey != "" && spaceName != "" {
			spLabel = spaceName + " (" + spaceKey + ")"
		} else if spLabel == "" {
			spLabel = spaceKey
		}
		mdParts = append(mdParts, "- **Space**: "+escapeDeclMarkdownBrackets(spLabel))
	}
	mdParts = append(mdParts, bodyMD)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
	}
}

func b52RunHubSpotCMSHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 512*1024 {
		probe = probe[:512*1024]
	}
	if !strings.Contains(probe, `content="HubSpot"`) &&
		!strings.Contains(probe, `content='HubSpot'`) &&
		!strings.Contains(probe, "hsVars") &&
		!strings.Contains(probe, "hs_cos_wrapper") &&
		!strings.Contains(probe, "hubspotusercontent") {
		return nil
	}
	if ctx.getCommunityNeg() {
		return nil
	}

	// Reject HubSpot 404s where hsVars has `page_id: 0` alongside empty `<title>` or 404 markers
	headProbe := probe
	if len(headProbe) > 65536 {
		headProbe = headProbe[:65536]
	}
	rawTitle := extractTitleLinearQuick(headProbe)
	if strings.Contains(probe, "page_id") && reWave2bHubSpotZeroPageID.MatchString(probe) && (strings.TrimSpace(rawTitle) == "" || waveCommonIsNegativeTitle(rawTitle, &wave2bHelpCenterNegShellOpts.Title)) {
		return nil
	}

	ldArticles := extractHelpCenterJSONLDArticles(ctx.rawHTML, "Article", "BlogPosting", "WebPage")
	var ldAuthor, ldDate, ldDesc string
	for _, ld := range ldArticles {
		ldAuthor = firstNonEmptyWave2a(ldAuthor, extractJSONLDAuthorName(ld["author"]))
		ldDate = firstNonEmptyWave2a(ldDate, normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(ld["dateModified"]), jsonScalarToString(ld["datePublished"]))))
		ldDesc = firstNonEmptyWave2a(ldDesc, SanitizeSchemaPlainField(jsonScalarToString(ld["description"]), 400))
	}

	stripped := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(stripped, wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" {
		return nil
	}

	var bodyEl *HTMLNode
	for _, sel := range []string{"#hs_cos_wrapper_post_body", ".hs-blog-post", "article", "main", ".hs_cos_wrapper_type_rich_text"} {
		if cand := doc.First(sel); cand != nil && !isHelpCenterErrorBodyNode(cand, sel == "main") {
			bodyEl = cand
			break
		}
	}
	if bodyEl == nil {
		return nil
	}
	bHTML := serializeHTMLNodeExcluding(bodyEl, map[string]bool{"script": true, "style": true, "nav": true, "aside": true, "footer": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bHTML, ctx.baseURL, ctx.htmlToMD)
	bodyMD = strings.TrimSpace(bodyMD)
	if bodyMD == "" {
		return nil
	}

	if ldDesc == "" {
		ldDesc = SanitizeSchemaPlainField(doc.AttrOf(`meta[name="description"]`, "content"), 400)
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	if ldAuthor != "" {
		bullets = append(bullets, "- **Author**: "+escapeMarkdownBracketsOnlyGo(ldAuthor))
	}
	if ldDate != "" {
		bullets = append(bullets, "- **Published**: "+ldDate)
	}
	if len(bullets) > 0 {
		mdParts = append(mdParts, strings.Join(bullets, "\n"))
	}
	mdParts = append(mdParts, bodyMD)

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   ldDesc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
	}
}

func b52Wave3SchemaHasCommercePlatformMarkers(rawHTML string) bool {
	return wave3SchemaContainsAnyFold(rawHTML,
		"shopify.shop",
		"myshopify.com",
		"cdn.shopify.com",
		"woocommerce-",
		"squarespace",
		"wixstatic",
	)
}

func b52Wave3SchemaFindMatchingType(ent map[string]any, allowed map[string]bool) string {
	for _, t := range normalizeSchemaTypesSchemaGo(ent["@type"]) {
		if allowed[strings.ToLower(t)] {
			return t
		}
	}
	return ""
}

func b52Wave3SchemaJoinStrings(v any, maxItems, maxItemLen int) string {
	switch x := v.(type) {
	case string, json.Number, float64, int, int64:
		return wave3SchemaPlain(x, maxItemLen)
	case []any:
		var parts []string
		seen := make(map[string]bool)
		for _, el := range x {
			if len(parts) >= maxItems {
				break
			}
			var s string
			switch em := el.(type) {
			case map[string]any:
				s = wave3SchemaPlain(firstNonNilSchemaGo(em["name"], em["text"], em["value"]), maxItemLen)
			default:
				s = wave3SchemaPlain(el, maxItemLen)
			}
			if s != "" && !seen[s] {
				seen[s] = true
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		return wave3SchemaPlain(firstNonNilSchemaGo(x["name"], x["text"], x["value"]), maxItemLen)
	}
	return ""
}

func b52Wave3SchemaExtractRating(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	val := wave3SchemaPlain(m["ratingValue"], 24)
	if val == "" {
		return ""
	}
	best := wave3SchemaPlain(m["bestRating"], 16)
	cnt := wave3SchemaPlain(firstNonNilSchemaGo(m["ratingCount"], m["reviewCount"]), 24)
	out := val
	if best != "" {
		out += " / " + best
	} else {
		out += " / 5"
	}
	if cnt != "" {
		out += " (" + cnt + " reviews)"
	}
	return out
}

// b52Wave3SchemaDedupeBullets keeps the first `- **Label**: value` bullet per label (case-insensitive) so a structured
// field never renders twice; non-labelled bullets dedupe on their exact text.
func b52Wave3SchemaDedupeBullets(bullets []string) []string {
	out := make([]string, 0, len(bullets))
	seen := make(map[string]bool, len(bullets))
	for _, b := range bullets {
		key := strings.TrimSpace(b)
		if rest, ok := strings.CutPrefix(key, "- **"); ok {
			if end := strings.Index(rest, "**"); end > 0 {
				key = "label:" + strings.ToLower(strings.TrimSpace(rest[:end]))
			}
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, b)
	}
	return out
}

// wave3SchemaSoftwareAppBodyMaxRunes bounds the page main body appended under a SoftwareApplication card.
const b52Wave3SchemaSoftwareAppBodyMaxRunes = 20_000

// b52Wave3SchemaMainBodyMarkdown returns the page's own main-content Markdown (universal extractors skipped, so this
// never re-enters the adapter sweep) with a leading H1 equal to title removed, since the card already renders it.
func b52Wave3SchemaMainBodyMarkdown(rawHTML, baseURL, title string) string {
	ext := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	body := strings.TrimSpace(ext.Markdown)
	if first, rest, ok := strings.Cut(body, "\n"); ok || strings.HasPrefix(body, "# ") {
		if h := strings.TrimSpace(strings.TrimPrefix(first, "# ")); strings.HasPrefix(first, "# ") && strings.EqualFold(h, strings.TrimSpace(title)) {
			body = strings.TrimSpace(rest)
		}
	}
	return sliceRunesMax(body, b52Wave3SchemaSoftwareAppBodyMaxRunes)
}

var b52Wave3SchemaSoftwareTypes = map[string]bool{
	"softwareapplication": true,
	"webapplication":      true,
	"mobileapplication":   true,
}

const b52Wave3SchemaSoftwareAppArticleMinWords = 200

var b52Wave3SchemaNonProseDropTags = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"svg":      true,
	"iframe":   true,
	"object":   true,
	"embed":    true,
	"nav":      true,
	"aside":    true,
	"header":   true,
	"footer":   true,
	"form":     true,
}

func b52Wave3SchemaNormalizeHostPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	host = strings.TrimPrefix(host, "www.")
	port := u.Port()
	if port != "" && !((strings.EqualFold(u.Scheme, "https") && port == "443") || (strings.EqualFold(u.Scheme, "http") && port == "80")) {
		return host + ":" + port
	}
	return host
}

func b52Wave3SchemaSamePageURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if b52Wave3SchemaNormalizeHostPort(a) != b52Wave3SchemaNormalizeHostPort(b) {
		return false
	}
	pathA := strings.TrimRight(a.Path, "/")
	pathB := strings.TrimRight(b.Path, "/")
	return pathA == pathB && a.RawQuery == b.RawQuery
}

func b52Wave3SchemaExtractCanonicalURL(rawHTML string, base *url.URL) *url.URL {
	if base == nil {
		return nil
	}
	pos := 0
	for i := 0; i < 64 && pos < len(rawHTML); i++ {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "link", nil, pos)
		if !ok {
			break
		}
		pos = open.openEnd
		rel, _ := getAttrValueLinearDeclHTML(open.attrStr, "rel")
		if !strings.EqualFold(strings.TrimSpace(rel), "canonical") {
			continue
		}
		href, okH := getAttrValueLinearDeclHTML(open.attrStr, "href")
		if !okH {
			continue
		}
		ref, err := url.Parse(strings.TrimSpace(href))
		if err != nil {
			continue
		}
		resolved := base.ResolveReference(ref)
		if resolved.Host != "" && (strings.EqualFold(resolved.Scheme, "https") || strings.EqualFold(resolved.Scheme, "http")) {
			resolved.Fragment = ""
			resolved.RawFragment = ""
			return resolved
		}
	}
	return nil
}

func b52Wave3SchemaBalancedElementInners(rawHTML, tagLower string, maxItems int) []string {
	var out []string
	var noDbl, noSgl bool
	pos := 0
	n := len(rawHTML)
	for pos < n && len(out) < maxItems {
		openTag, ok := scanNextHTMLTagQuoteAwareGo(rawHTML, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if openTag.tagLower != tagLower || openTag.isClosing {
			pos = openTag.end
			continue
		}
		if openTag.selfClosing {
			pos = openTag.end
			continue
		}
		bodyStart := openTag.end
		depth := 1
		scanPos := bodyStart
		closed := false
		for scanPos < n {
			innerTag, okInner := scanNextHTMLTagQuoteAwareGo(rawHTML, scanPos, &noDbl, &noSgl)
			if !okInner {
				break
			}
			if innerTag.tagLower == tagLower {
				if innerTag.isClosing {
					depth--
					if depth == 0 {
						out = append(out, rawHTML[bodyStart:innerTag.start])
						pos = innerTag.end
						closed = true
						break
					}
				} else if !innerTag.selfClosing {
					depth++
				}
			}
			scanPos = innerTag.end
		}
		if !closed {
			out = append(out, rawHTML[bodyStart:])
			break
		}
	}
	return out
}

func b52Wave3SchemaMainOrArticleWords(rawHTML string) int {
	maxWords := 0
	for _, tag := range []struct {
		name  string
		limit int
	}{
		{"article", 8},
		{"main", 4},
	} {
		for _, frag := range b52Wave3SchemaBalancedElementInners(rawHTML, tag.name, tag.limit) {
			cleaned := stripHTMLDropTagsDeclHTML(frag, b52Wave3SchemaNonProseDropTags)
			words := countWordsSchemaGo(html.UnescapeString(waveCommonStripHTMLTags(stripHtmlCommentsLinearGo(cleaned, false), true)))
			if words > maxWords {
				maxWords = words
				if maxWords >= b52Wave3SchemaSoftwareAppArticleMinWords {
					return maxWords
				}
			}
		}
	}
	return maxWords
}

// b52Wave3SchemaIsSiteWideSoftwareAppOnArticle reports whether app describes the site (or another URL)
// rather than this page while the page itself is a deep content article with substantial prose.
func b52Wave3SchemaIsSiteWideSoftwareAppOnArticle(app map[string]any, rawHTML string, pageU, canonU *url.URL, cachedMainWords *int) bool {
	if pageU == nil || pageU.Host == "" || strings.Trim(pageU.Path, "/") == "" {
		return false
	}
	targetRaw := strings.TrimSpace(jsonScalarToString(app["url"]))
	if targetRaw == "" {
		idRaw := strings.TrimSpace(jsonScalarToString(app["@id"]))
		if idRaw != "" && !strings.HasPrefix(idRaw, "#") {
			targetRaw = idRaw
		}
	}
	if targetRaw == "" {
		return false
	}
	refU, err := url.Parse(targetRaw)
	if err != nil {
		return false
	}
	appU := pageU.ResolveReference(refU)
	if appU.Host == "" || (!strings.EqualFold(appU.Scheme, "https") && !strings.EqualFold(appU.Scheme, "http")) {
		return false
	}
	appU.Fragment = ""
	appU.RawFragment = ""

	if b52Wave3SchemaSamePageURL(appU, pageU) || (canonU != nil && b52Wave3SchemaSamePageURL(appU, canonU)) {
		return false
	}

	// JSON-LD url/@id resolves either to the site root on the same registrable host or to a URL other than this page.
	if *cachedMainWords < 0 {
		*cachedMainWords = b52Wave3SchemaMainOrArticleWords(rawHTML)
	}
	return *cachedMainWords >= b52Wave3SchemaSoftwareAppArticleMinWords
}

func b52Wave3SchemaExtractSoftwareApp(g *wave3SchemaGraph, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if b52Wave3SchemaHasCommercePlatformMarkers(rawHTML) || g.hasAnyType("product", "productgroup") {
		return nil
	}
	var pageU, canonU *url.URL
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && parsed.Host != "" {
		pageU = parsed
		if strings.Trim(pageU.Path, "/") != "" {
			canonU = b52Wave3SchemaExtractCanonicalURL(rawHTML, pageU)
		}
	}
	cachedMainWords := -1

	var app map[string]any
	var appType string
	for _, ent := range g.entities {
		if mt := b52Wave3SchemaFindMatchingType(ent, b52Wave3SchemaSoftwareTypes); mt != "" {
			if b52Wave3SchemaIsSiteWideSoftwareAppOnArticle(ent, rawHTML, pageU, canonU, &cachedMainWords) {
				continue
			}
			app = ent
			appType = mt
			break
		}
	}
	if app == nil {
		return nil
	}

	name := wave3SchemaPlain(firstNonNilSchemaGo(app["name"], app["headline"]), 220)
	if name == "" {
		return nil
	}
	version := wave3SchemaPlain(firstNonNilSchemaGo(app["softwareVersion"], app["version"]), 64)
	osList := b52Wave3SchemaJoinStrings(app["operatingSystem"], 8, 64)
	category := b52Wave3SchemaJoinStrings(app["applicationCategory"], 4, 80)
	subCategory := wave3SchemaPlain(app["applicationSubCategory"], 80)
	author := g.extractActorName(firstNonNilSchemaGo(app["author"], app["publisher"], app["creator"]))
	offer := g.extractOffer(app["offers"], baseURL)
	rating := b52Wave3SchemaExtractRating(app["aggregateRating"])
	downloadURL := SanitizeSchemaHTTPSURL(firstNonNilSchemaGo(app["downloadUrl"], app["installUrl"]), baseURL)
	appURL := SanitizeSchemaHTTPSURL(app["url"], baseURL)
	desc := wave3SchemaPlain(app["description"], 1200)

	bullets := []string{"- **Schema Type**: " + appType}
	if version != "" {
		bullets = append(bullets, "- **Version**: `"+version+"`")
	}
	if osList != "" {
		bullets = append(bullets, "- **Operating System**: "+escapeDeclMarkdownBrackets(osList))
	}
	if category != "" {
		catText := category
		if subCategory != "" && subCategory != category {
			catText += " (" + subCategory + ")"
		}
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(catText))
	}
	if offer.PriceText != "" {
		bullets = append(bullets, "- **Price**: "+offer.PriceText)
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+rating)
	}
	if author != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(author))
	}
	if downloadURL != "" {
		bullets = append(bullets, "- **Download URL**: "+downloadURL)
	}

	// Keep the page's own main body alongside the structured card (#6: the edgefetch.dev homepage collapsed to a
	// 55-word card). The JSON-LD description is dropped when the body already carries it.
	body := b52Wave3SchemaMainBodyMarkdown(rawHTML, baseURL, name)
	var sections []string
	if desc != "" && !strings.Contains(body, desc) {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
	if body != "" {
		sections = append(sections, body)
	}
	bullets = b52Wave3SchemaDedupeBullets(bullets)
	var links []string
	seenLink := make(map[string]bool)
	for _, cand := range []string{downloadURL, appURL, offer.URL} {
		if cand != "" && !seenLink[cand] {
			seenLink[cand] = true
			links = append(links, cand)
		}
	}

	rec := map[string]any{
		"kind":       "SoftwareApplication",
		"schemaType": appType,
		"name":       name,
	}
	if version != "" {
		rec["version"] = version
	}
	if osList != "" {
		rec["operatingSystem"] = osList
	}
	if category != "" {
		rec["applicationCategory"] = category
	}
	if offer.PriceText != "" {
		rec["price"] = offer.PriceText
	}
	if author != "" {
		rec["author"] = author
	}
	if downloadURL != "" {
		rec["downloadUrl"] = downloadURL
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Author:      author,
		Markdown:    wave3SchemaRenderMarkdown(name, bullets, sections),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

var b52WaveCommonRxPriceNum = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|CHF|JPY|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)

func waveCommonExtractPriceNum(s string) string {
	if m := b52WaveCommonRxPriceNum.FindStringSubmatch(s); len(m) >= 2 {
		return m[1]
	}
	return ""
}

func b52LowerProbe200K(ctx *htmlExtractContextDeclHTML) string {
	s := ctx.getLowerProbe512K()
	return s[:min(len(s), 200_000)]
}
