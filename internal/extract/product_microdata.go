package extract

// ExtractMicrodataProduct reads the first schema.org product that the page marks with itemscope, itemtype and itemprop
// attributes. It returns nil when there is none.
func ExtractMicrodataProduct(rawBody, finalURL, fallbackTitle, fallbackDescription string) map[string]any {
	for _, needle := range []string{"itemscope", "itemtype", "schema.org"} {
		if indexFoldASCIIExtract(rawBody, needle) < 0 {
			return nil
		}
	}
	doc := ParseHTMLDoc(rawBody, maxHTMLScanBytesSliceGo)
	if doc == nil || doc.node == nil || doc.budget == nil {
		return nil
	}
	root := findMicrodataProduct(doc)
	if root == nil {
		return nil
	}
	m := &microdataProduct{finalURL: finalURL, budget: doc.budget, props: make(map[string]string)}
	collectScopedMicrodataProps(root, doc.budget, m.onProp)
	if len(m.images) == 0 {
		m.images = openGraphImages(rawBody, finalURL)
	}
	return m.fields(fallbackTitle, fallbackDescription)
}

func findMicrodataProduct(doc *HTMLDoc) *domNodeDOM {
	var root *domNodeDOM
	walkSubtreeElementsDOM(doc.node, doc.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if hasAttribDOM(el, "itemscope") && hasItemTypeTokenSliceGo(el, reMicrodataProductTypeSliceGo) {
			root = el
			return walkStopDOM
		}
		return walkContinueDOM
	})
	return root
}

// microdataProduct collects what a product scope says.
type microdataProduct struct {
	finalURL string
	budget   *visitBudgetDOM
	props    map[string]string // the first value of each property that is not an item itself
	offers   []map[string]any
	images   []string
}

func (m *microdataProduct) onProp(prop string, el *domNodeDOM, isScope bool) {
	if isScope {
		m.onScope(prop, el)
		return
	}
	value := microdataPropValueSliceGo(el, prop, m.budget)
	switch prop {
	case "image":
		m.addImage(value)
	case "manufacturer":
		m.setFirst("brand", value)
	default:
		m.setFirst(prop, value)
	}
}

func (m *microdataProduct) setFirst(prop, value string) {
	if m.props[prop] == "" {
		m.props[prop] = value
	}
}

func (m *microdataProduct) addImage(src string) {
	m.images = appendUniqueImageSliceGo(m.images, src, m.finalURL)
}

// onScope reads a property that is an item itself, such as the offer of a product.
func (m *microdataProduct) onScope(prop string, el *domNodeDOM) {
	switch prop {
	case "brand", "manufacturer":
		if m.props["brand"] == "" {
			m.props["brand"] = firstNonEmptySliceGo(m.scopeName(el), extractCleanNodeTextDOM(el, m.budget))
		}
	case "offers", "offer":
		if len(m.offers) < maxProductVariants && isScopeOfType(el, reMicrodataOfferTypeSliceGo) {
			if offer := parseMicrodataOfferScope(el, m.budget); len(offer) > 0 {
				m.offers = append(m.offers, offer)
			}
		}
	case "aggregaterating":
		if isScopeOfType(el, reMicrodataRatingTypeSliceGo) {
			m.readRating(el)
		}
	case "image":
		if isScopeOfType(el, reMicrodataImageTypeSliceGo) {
			m.readImage(el)
		}
	}
}

// isScopeOfType accepts a scope without a type too.
func isScopeOfType(el *domNodeDOM, re *lazyRegexp) bool {
	return hasItemTypeTokenSliceGo(el, re) || !hasAttribDOM(el, "itemtype")
}

func (m *microdataProduct) scopeName(el *domNodeDOM) string {
	name := ""
	collectScopedMicrodataProps(el, m.budget, func(prop string, el *domNodeDOM, isScope bool) {
		if !isScope && prop == "name" && name == "" {
			name = microdataPropValueSliceGo(el, prop, m.budget)
		}
	})
	return name
}

func (m *microdataProduct) readRating(el *domNodeDOM) {
	collectScopedMicrodataProps(el, m.budget, func(prop string, el *domNodeDOM, isScope bool) {
		if isScope {
			return
		}
		value := microdataPropValueSliceGo(el, prop, m.budget)
		switch prop {
		case "ratingvalue", "reviewcount", "ratingcount":
			m.setFirst(prop, value)
		}
	})
}

func (m *microdataProduct) readImage(el *domNodeDOM) {
	collectScopedMicrodataProps(el, m.budget, func(prop string, el *domNodeDOM, isScope bool) {
		if !isScope && (prop == "url" || prop == "contenturl") {
			m.addImage(microdataPropValueSliceGo(el, "image", m.budget))
		}
	})
}

// fields returns the product record, or nil when the scope says no more than a name.
func (m *microdataProduct) fields(fallbackTitle, fallbackDescription string) map[string]any {
	props := m.props
	var offer map[string]any // the main one; reading from nil is fine
	if len(m.offers) > 0 {
		offer = m.offers[0]
	}
	rawPrice, currency := m.priceAndCurrency(offer)
	availability := normalizeAvailabilitySliceGo(stringOr(offer["availability"], ""))
	if availability == "" {
		availability = normalizeAvailabilitySliceGo(props["availability"])
	}
	mpn := SanitizePlainMetadataText(firstNonEmptySliceGo(props["mpn"], stringOr(offer["mpn"], "")), 160)
	sku := firstNonEmptySliceGo(props["sku"], stringOr(offer["sku"], ""), mpn, props["productid"])

	out := productFields{}
	out.setText("brand", SanitizePlainMetadataText(props["brand"], 240))
	out.setText("sku", SanitizePlainMetadataText(sku, 160))
	out.setText("mpn", mpn)
	out.setText("gtin", firstPlausibleGTINGo(props["gtin13"], props["gtin14"], props["gtin12"], props["gtin8"], props["gtin"], props["ean"], props["upc"]))
	if price, ok := parsePriceValueSliceGo(rawPrice); ok {
		out["price"] = price
	}
	out.setText("availability", availability)
	out.setImages(m.images)

	title := SanitizePlainMetadataText(firstNonEmptySliceGo(props["name"], fallbackTitle), 400)
	if title == "" || (len(out) == 0 && len(m.offers) == 0) {
		return nil
	}
	out["title"] = title
	out["url"] = resolveStructuredProductURLSliceGo(props["url"], m.finalURL)
	out.setText("description", SanitizePlainMetadataText(firstNonEmptySliceGo(props["description"], fallbackDescription), 1200))
	if currency != "" {
		out["currency"] = SanitizePlainMetadataText(currency, 16)
	}
	if rating := props["ratingvalue"]; rating != "" {
		out["rating"] = jsNumberOrRawSliceGo(rating)
	}
	if count := firstNonEmptySliceGo(props["reviewcount"], props["ratingcount"]); count != "" {
		out["reviewCount"] = jsNumberOrRawSliceGo(count)
	}
	if len(m.offers) > 1 {
		out["variants"] = m.variants()
	}
	return out
}

// priceAndCurrency prefers the main offer to a price that stands outside of any offer.
func (m *microdataProduct) priceAndCurrency(offer map[string]any) (rawPrice any, currency string) {
	rawPrice = offerPrice(offer)
	for _, prop := range []string{"price", "lowprice"} {
		if rawPrice == nil && m.props[prop] != "" {
			rawPrice = m.props[prop]
		}
	}
	currency = firstNonEmptySliceGo(stringOr(offer["priceCurrency"], ""), m.props["pricecurrency"])
	if currency == "" {
		currency = inferPriceCurrencySliceGo(stringOr(rawPrice, ""))
	}
	return rawPrice, currency
}

func (m *microdataProduct) variants() []map[string]any {
	variants := make([]map[string]any, 0, len(m.offers))
	for _, offer := range m.offers {
		variant := productVariant(offer, offerPrice(offer), "")
		if currency := stringOr(offer["priceCurrency"], ""); currency != "" {
			variant["currency"] = SanitizePlainMetadataText(currency, 16)
		}
		variants = append(variants, variant)
	}
	return variants
}
