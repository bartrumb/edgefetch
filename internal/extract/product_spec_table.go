package extract

import "strings"

// specTableProduct reads a product page that has no structured data, from its table or list of specifications and the
// usual class names for price and stock. Articles, wikis, forums and job ads have such tables too, so it returns nil
// unless several signs of a product are there.
func specTableProduct(rawBody, finalURL, fallbackTitle, fallbackDescription string, jsonLD []map[string]any) map[string]any {
	if !mayHoldSpecs(rawBody) || isOtherKindOfPage(rawBody, jsonLD) {
		return nil
	}
	doc := ParseHTMLDoc(rawBody, maxHTMLScanBytesSliceGo)
	if doc == nil || doc.node == nil || doc.budget == nil || hasInfobox(doc) {
		return nil
	}
	var specs productSpecs
	if !specs.read(collectSpecPairs(doc)) {
		return nil
	}

	rawPrice := firstNonEmptySliceGo(specs.price, specs.listPrice)
	if rawPrice == "" {
		rawPrice = findPriceByClass(doc)
	}
	if rawPrice == "" {
		rawPrice = findPriceInText(doc)
	}
	price, hasPrice := parseNumericPriceSpanSliceGo(rawPrice)
	hasPrice = hasPrice && price > 0
	if specs.availability == "" {
		specs.availability = findAvailabilityByClass(doc)
	}

	heading := ""
	if h1 := doc.First("h1"); h1 != nil && !isInsideChromeAncestorsDOM(h1.node) {
		heading = h1.Text()
	}
	ogTitle := matchMetaContentSliceGo(rawBody, []string{"og:title"})
	title := SanitizePlainMetadataText(firstNonEmptySliceGo(heading, ogTitle, fallbackTitle), 400)
	if title == "" || !specs.describeProduct(hasPrice) {
		return nil
	}

	out := productFields{"title": title}
	out.setText("description", SanitizePlainMetadataText(firstNonEmptySliceGo(findProductDescription(doc), fallbackDescription), 1200))
	images := findProductImages(doc, finalURL)
	if len(images) == 0 {
		images = openGraphImages(rawBody, finalURL)
	}
	out.setImages(images)
	out["url"] = microdataProductURL(doc, finalURL)
	out.setText("brand", specs.brand)
	out.setText("sku", specs.sku)
	out.setText("mpn", specs.mpn)
	out.setText("gtin", specs.gtin)
	if hasPrice {
		out["price"] = price
		out.setText("currency", inferPriceCurrencySliceGo(rawPrice))
	}
	out.setText("availability", specs.availability)
	if len(specs.other) > 0 {
		out["specs"] = specs.other
	}
	return out
}

// mayHoldSpecs is a cheap check before the page is parsed.
func mayHoldSpecs(rawBody string) bool {
	return indexFoldASCIIExtract(rawBody, "<table") >= 0 ||
		indexFoldASCIIExtract(rawBody, "<dl") >= 0 ||
		indexFoldASCIIExtract(rawBody, "price") >= 0 ||
		reCurrencyPrefixedPriceHintGo.MatchString(rawBody)
}

// isOtherKindOfPage reports whether the page calls itself an article, a job ad or the like, or is a wiki, a manual or a
// forum.
func isOtherKindOfPage(rawBody string, jsonLD []map[string]any) bool {
	ogType := asciiLowerSliceGo(strings.TrimSpace(matchMetaContentSliceGo(rawBody, []string{"og:type"})))
	switch ogType {
	case "article", "newsarticle", "blogposting", "profile":
		return true
	}
	for _, prefix := range []string{"article.", "video.", "music."} {
		if strings.HasPrefix(ogType, prefix) {
			return true
		}
	}
	for _, obj := range jsonLD {
		types, isList := obj["@type"].([]any)
		if !isList {
			types = []any{obj["@type"]}
		}
		for _, t := range types {
			if reNonProductLdTypeSliceGo.MatchString(strings.TrimSpace(stringOr(t, ""))) {
				return true
			}
		}
	}
	for _, marker := range []string{
		"mw-parser-output", "mw-content-text", `content="mediawiki`, "markdown-body", "rst-content", "theme-doc-markdown", "message--post",
	} {
		if indexFoldASCIIExtract(rawBody, marker) >= 0 {
			return true
		}
	}
	return false
}

// hasInfobox finds the summary table of a Wikipedia article.
func hasInfobox(doc *HTMLDoc) bool {
	found := false
	walkSubtreeElementsDOM(doc.node, doc.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if el.name == "table" && hasClassTokenDOM(el.attribs["class"], "infobox") {
			found = true
			return walkStopDOM
		}
		return walkContinueDOM
	})
	return found
}

// selectOutsideChrome selects elements that are not in the navigation, header, footer or sidebar of the page.
func selectOutsideChrome(doc *HTMLDoc, selector string, limit int) []*HTMLNode {
	var kept []*HTMLNode
	for _, n := range doc.Select(selector, limit) {
		if !isInsideChromeAncestorsDOM(n.node) {
			kept = append(kept, n)
		}
	}
	return kept
}

type specPair struct{ key, value string }

func collectSpecPairs(doc *HTMLDoc) []specPair {
	var pairs []specPair
	for _, table := range selectOutsideChrome(doc, "table", 30) {
		pairs = append(pairs, specTablePairs(table.TableRows())...)
	}
	for _, dl := range selectOutsideChrome(doc, "dl", 30) {
		pairs = append(pairs, definitionListPairs(dl.node, doc.budget)...)
	}
	for _, li := range selectOutsideChrome(doc, "li", 60) {
		text := strings.TrimSpace(extractCleanNodeTextDOM(li.node, doc.budget))
		key, value, ok := strings.Cut(text, ":")
		if !ok || len(text) < 4 || len(text) > 200 || len(key) >= 80 {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if key != "" && value != "" && len(value) <= 160 {
			pairs = append(pairs, specPair{key, value})
		}
	}
	return pairs
}

// specTablePairs returns the rows with two cells, when the table is made of such rows.
func specTablePairs(rows [][]string) []specPair {
	var pairs []specPair
	wideRows := 0
	for _, row := range rows {
		if len(row) >= 3 {
			wideRows++
		} else if len(row) == 2 {
			key, value := strings.TrimSpace(row[0]), strings.TrimSpace(row[1])
			if key != "" && len(key) <= 80 && value != "" && len(value) <= 300 {
				pairs = append(pairs, specPair{key, value})
			}
		}
	}
	if len(pairs) < 2 || wideRows > len(pairs) {
		return nil
	}
	return pairs
}

func definitionListPairs(dl *domNodeDOM, budget *visitBudgetDOM) []specPair {
	var pairs []specPair
	term := ""
	walkSubtreeElementsDOM(dl, budget, func(el *domNodeDOM) walkDirectiveDOM {
		switch el.name {
		case "dt":
			term = strings.TrimSpace(extractCleanNodeTextDOM(el, budget))
			return walkSkipDOM
		case "dd":
			if term != "" {
				value := strings.TrimSpace(extractCleanNodeTextDOM(el, budget))
				if len(term) <= 80 && value != "" && len(value) <= 300 {
					pairs = append(pairs, specPair{term, value})
				}
				term = ""
			}
			return walkSkipDOM
		}
		return walkContinueDOM
	})
	return pairs
}

// productSpecs is what the pairs of a specification table say about a product.
type productSpecs struct {
	sku, mpn, model, gtin, brand, productType string
	price, listPrice, availability            string
	other                                     map[string]string // the remaining known pairs, by camelCase name

	known    int // how many pairs had a key that product pages use
	hardware int // how many of them only a technical product has
}

// read returns false when the table describes a job.
func (s *productSpecs) read(pairs []specPair) bool {
	s.other = make(map[string]string)
	for _, pair := range pairs {
		key, baseKey := normalizeSpecKeySliceGo(pair.key)
		if key == "" {
			continue
		}
		switch baseKey {
		case "salary", "compensation", "employment type", "job type", "qualifications", "apply now":
			return false
		}
		if value := SanitizePlainMetadataText(pair.value, 300); value != "" {
			s.add(key, baseKey, value)
		}
	}
	if s.mpn == "" {
		s.mpn = s.model
	}
	if s.sku == "" {
		s.sku = s.mpn
	}
	return true
}

func (s *productSpecs) add(key, baseKey, value string) {
	code := SanitizePlainMetadataText(value, 160)
	switch key {
	case "sku", "product code", "item code":
		s.setFirst(&s.sku, code)
	case "mpn", "part number", "part no", "part no.", "part #", "manufacturer part number",
		"article number", "article no", "article no.", "item number", "item no", "item #", "catalog number":
		s.setFirst(&s.mpn, code)
	case "code":
		if looksLikePartCodeSliceGo(value) {
			s.known++
			s.sku = firstNonEmptySliceGo(s.sku, code)
			s.mpn = firstNonEmptySliceGo(s.mpn, code)
		}
	case "model", "model number", "model no":
		s.known++
		s.hardware++
		s.model = firstNonEmptySliceGo(s.model, code)
		s.keep(baseKey, value)
	case "isbn-10":
		s.keep(baseKey, value)
	case "upc", "ean", "ean-13", "ean13", "gtin", "gtin-13", "gtin-12", "gtin-8", "gtin-14", "barcode", "isbn", "isbn-13":
		if gtin := plausibleGTINGo(value); gtin != "" {
			s.setFirst(&s.gtin, gtin)
		}
		s.keep(baseKey, value)
	case "price", "price (excl. tax)", "price (incl. tax)", "unit price", "sale price", "our price":
		s.setFirst(&s.price, value)
	case "list price", "msrp", "rrp", "retail price":
		s.setFirst(&s.listPrice, value)
	case "availability", "stock", "stock status", "in stock":
		s.setFirst(&s.availability, normalizeAvailabilitySliceGo(value))
	case "brand", "manufacturer", "vendor", "make", "publisher":
		s.setFirst(&s.brand, SanitizePlainMetadataText(value, 240))
	case "product type":
		s.known++
		s.productType = firstNonEmptySliceGo(s.productType, code)
		s.keep(baseKey, value)
	case "tax", "number of reviews":
		s.known++
		s.keep(baseKey, value)
	default:
		if isHardwareSpec(baseKey) {
			s.known++
			s.hardware++
			s.keep(baseKey, value)
		}
	}
}

// setFirst fills an empty dst. A later pair with the same meaning does not count as known.
func (s *productSpecs) setFirst(dst *string, value string) {
	if *dst == "" {
		*dst = value
		s.known++
	}
}

func (s *productSpecs) keep(baseKey, value string) {
	if name := toCamelSpecKeySliceGo(baseKey); name != "" {
		s.other[name] = value
	}
}

func isHardwareSpec(key string) bool {
	switch key {
	case "rated voltage", "voltage", "rated power", "power", "max torque", "torque",
		"efficiency", "weight", "dimensions", "operating temperature", "ip rating",
		"protection grade", "communication", "protocol", "wheel size", "gear ratio",
		"reduction ratio", "mounting", "cable length", "connector", "noise grade",
		"certifications", "battery", "capacity", "frame", "fork", "drivetrain", "brakes":
		return true
	}
	return false
}

// describeProduct reports whether the pairs are enough to call the page a product page.
func (s *productSpecs) describeProduct(hasPrice bool) bool {
	hasCode := s.sku != "" || s.gtin != "" || s.mpn != ""
	if hasPrice && (hasCode || s.brand != "" || s.availability != "" || s.productType != "") {
		return true
	}
	return ((hasPrice || hasCode) && s.known >= 2) || s.hardware >= 3
}

func findPriceByClass(doc *HTMLDoc) string {
	for _, selector := range []string{
		".price_color", ".product-price", ".product_price", ".woocommerce-Price-amount", "p.price", "span.price",
		"[data-price]", ".amount", ".money", ".cost",
	} {
		for _, hit := range selectOutsideChrome(doc, selector, 6) {
			text := strings.TrimSpace(hit.AttrOrEmpty("data-price"))
			if text == "" {
				text = strings.TrimSpace(hit.Text())
			}
			if len(text) <= 40 && isPositivePrice(text) {
				return text
			}
		}
	}
	return ""
}

func isPositivePrice(text string) bool {
	price, ok := parseNumericPriceSpanSliceGo(text)
	return ok && price > 0
}

// findPriceInText finds the first element whose whole text is an amount of money.
func findPriceInText(doc *HTMLDoc) string {
	price := ""
	walkSubtreeElementsDOM(doc.node, doc.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if isInsideChromeAncestorsDOM(el) {
			return walkSkipDOM
		}
		switch el.name {
		case "p", "span", "div", "strong", "b", "em", "li", "dd":
		default:
			return walkContinueDOM
		}
		for _, child := range el.children {
			if child.kind == nodeElementDOM {
				return walkContinueDOM
			}
		}
		text := strings.TrimSpace(extractCleanNodeTextDOM(el, doc.budget))
		if len(text) >= 2 && len(text) <= 32 && reStrictCurrencySpanSliceGo.MatchString(text) && isPositivePrice(text) {
			price = text
			return walkStopDOM
		}
		return walkContinueDOM
	})
	return price
}

func findAvailabilityByClass(doc *HTMLDoc) string {
	for _, selector := range []string{".instock", ".out-of-stock", ".availability", ".stock-status"} {
		for _, hit := range selectOutsideChrome(doc, selector, 4) {
			text := strings.TrimSpace(hit.Text())
			if len(text) > 80 {
				continue
			}
			switch availability := normalizeAvailabilitySliceGo(text); availability {
			case "InStock", "OutOfStock", "PreOrder", "BackOrder":
				return availability
			}
		}
	}
	return ""
}

func findProductDescription(doc *HTMLDoc) string {
	for _, selector := range []string{"#product_description + p", ".product_description", ".product-description"} {
		if n := doc.First(selector); n != nil && !isInsideChromeAncestorsDOM(n.node) {
			if text := strings.TrimSpace(n.Text()); text != "" {
				return text
			}
		}
	}
	return ""
}

func findProductImages(doc *HTMLDoc, finalURL string) []string {
	const maxImages = 5
	for _, selector := range []string{
		"#product_gallery img", ".product_page img", ".product-gallery img", ".item.active img", "main img", "article img",
	} {
		var images []string
		for _, img := range selectOutsideChrome(doc, selector, 8) {
			src := firstNonEmptySliceGo(img.AttrOrEmpty("src"), img.AttrOrEmpty("data-src"))
			isPixel := img.AttrOrEmpty("width") == "1" || img.AttrOrEmpty("height") == "1"
			if src == "" || isPixel || reSkipProductImageNameSliceGo.MatchString(src) {
				continue
			}
			if images = appendUniqueImageSliceGo(images, src, finalURL); len(images) >= maxImages {
				break
			}
		}
		if len(images) > 0 {
			return images
		}
	}
	return nil
}

// microdataProductURL returns the address that a product scope gives for itself, or finalURL.
func microdataProductURL(doc *HTMLDoc, finalURL string) string {
	root := findMicrodataProduct(doc)
	if root == nil {
		return finalURL
	}
	productURL := finalURL
	collectScopedMicrodataProps(root, doc.budget, func(prop string, el *domNodeDOM, isScope bool) {
		if !isScope && prop == "url" && productURL == finalURL {
			if value := microdataPropValueSliceGo(el, prop, doc.budget); value != "" {
				productURL = resolveStructuredProductURLSliceGo(value, finalURL)
			}
		}
	})
	return productURL
}
