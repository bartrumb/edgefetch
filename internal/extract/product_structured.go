package extract

import (
	"fmt"
	"strings"
)

// ExtractStructuredProduct reads the product of a shop page from what the page states about itself, the most exact
// source first: JSON-LD, Microdata, OpenGraph tags, a table of specifications, and last the title of a page whose
// address holds a barcode. It returns nil when the page is not about one product.
func ExtractStructuredProduct(rawBody, finalURL, fallbackTitle, fallbackDescription string) map[string]any {
	if rawBody == "" {
		return nil
	}
	jsonLD := extractJsonLdObjectsSliceGo(rawBody, 100)
	if product := findProductJSONLD(jsonLD); product != nil {
		return jsonLDProduct(product, finalURL, fallbackTitle, fallbackDescription)
	}
	if product := ExtractMicrodataProduct(rawBody, finalURL, fallbackTitle, fallbackDescription); product != nil {
		return product
	}
	if product := openGraphProduct(rawBody, finalURL, fallbackTitle, fallbackDescription); product != nil {
		return product
	}
	if product := specTableProduct(rawBody, finalURL, fallbackTitle, fallbackDescription, jsonLD); product != nil {
		return product
	}
	return barcodePageProduct(rawBody, finalURL, fallbackTitle, fallbackDescription)
}

// productFields is a product record under construction.
type productFields map[string]any

func (f productFields) setText(name, value string) {
	if value != "" {
		f[name] = value
	}
}

func (f productFields) setImages(images []string) {
	if len(images) > 0 {
		f["images"] = images
	}
}

func findProductJSONLD(objects []map[string]any) map[string]any {
	for _, obj := range objects {
		switch types := obj["@type"].(type) {
		case string:
			if reProductTypeNameSliceGo.MatchString(types) {
				return obj
			}
		case []any:
			for _, t := range types {
				if reProductTypeNameSliceGo.MatchString(fmt.Sprint(t)) {
					return obj
				}
			}
		}
	}
	return nil
}

func jsonLDProduct(ld map[string]any, finalURL, fallbackTitle, fallbackDescription string) map[string]any {
	offers := jsonLDOffers(ld["offers"])
	var offer map[string]any // the main one; reading from nil is fine
	if len(offers) > 0 {
		offer = offers[0]
	}
	rawPrice := offerPrice(offer)
	currency := strings.TrimSpace(stringOr(offer["priceCurrency"], ""))
	if currency == "" {
		currency = inferPriceCurrencySliceGo(stringOr(rawPrice, ""))
	}
	brand := stringOr(ld["brand"], "")
	if b, ok := ld["brand"].(map[string]any); ok {
		brand = stringOr(b["name"], "")
	}
	sku := stringOr(ld["sku"], "")
	if strings.TrimSpace(sku) == "" {
		sku = stringOr(offer["sku"], "") // Shopify gives the SKU only with the offer
	}

	out := productFields{"url": jsonLDProductURL(ld["url"], finalURL)}
	out.setText("title", SanitizePlainMetadataText(stringOr(ld["name"], fallbackTitle), 400))
	out.setText("description", SanitizePlainMetadataText(stringOr(ld["description"], fallbackDescription), 1200))
	out.setText("brand", SanitizePlainMetadataText(brand, 240))
	out.setText("sku", SanitizePlainMetadataText(sku, 160))
	out.setText("mpn", SanitizePlainMetadataText(stringOr(ld["mpn"], ""), 160))
	out.setText("gtin", jsonLDGTIN(ld))
	if price, ok := parsePriceValueSliceGo(rawPrice); ok {
		out["price"] = price
	}
	out.setText("currency", currency)
	out.setText("availability", normalizeAvailabilitySliceGo(stringOr(offer["availability"], "")))
	out.setImages(jsonLDImages(ld["image"], finalURL))
	if rating, ok := ld["aggregateRating"].(map[string]any); ok {
		if v := rating["ratingValue"]; v != nil {
			out["rating"] = jsNumberOrRawSliceGo(v)
		}
		if v := rating["reviewCount"]; v != nil {
			out["reviewCount"] = jsNumberOrRawSliceGo(v)
		}
	}
	if len(offers) > 1 {
		offers = offers[:min(len(offers), maxProductVariants)]
		variants := make([]map[string]any, 0, len(offers))
		for _, o := range offers {
			variants = append(variants, productVariant(o, stringOr(o["priceCurrency"], "")))
		}
		out["variants"] = variants
	}
	return out
}

// stringOr returns v when it is a string, also an empty one, and fallback otherwise.
func stringOr(v any, fallback string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}

func jsonLDOffers(v any) []map[string]any {
	switch v := v.(type) {
	case map[string]any:
		return []map[string]any{v}
	case []any:
		var offers []map[string]any
		for _, item := range v {
			if offer, ok := item.(map[string]any); ok {
				offers = append(offers, offer)
			}
		}
		return offers
	}
	return nil
}

func offerPrice(offer map[string]any) any {
	if offer["price"] != nil {
		return offer["price"]
	}
	return offer["lowPrice"]
}

// productVariant turns one offer of a product with several offers into a variant.
func productVariant(offer map[string]any, currency string) productFields {
	variant := productFields{}
	variant.setText("name", SanitizePlainMetadataText(stringOr(offer["name"], ""), 240))
	variant.setText("sku", SanitizePlainMetadataText(stringOr(offer["sku"], ""), 160))
	if price := offerPrice(offer); price != nil {
		if parsed, ok := parseVariantPriceValueSliceGo(price); ok {
			variant["price"] = parsed
		}
	}
	variant.setText("currency", currency)
	variant.setText("availability", normalizeAvailabilitySliceGo(stringOr(offer["availability"], "")))
	return variant
}

func jsonLDProductURL(v any, finalURL string) string {
	if obj, ok := v.(map[string]any); ok {
		v = obj["url"]
		if id, ok := obj["@id"].(string); ok {
			v = id
		}
	}
	if s, ok := v.(string); ok {
		return resolveStructuredProductURLSliceGo(s, finalURL)
	}
	return finalURL
}

func jsonLDGTIN(ld map[string]any) string {
	for _, key := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
		if v := ld[key]; v != nil {
			if gtin := NormalizeStrictGTIN(SanitizePlainMetadataText(jsonScalarToString(v), 64)); gtin != "" {
				return gtin
			}
		}
	}
	return ""
}

func jsonLDImages(v any, finalURL string) []string {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	var images []string
	for _, item := range list {
		if obj, ok := item.(map[string]any); ok {
			item = obj["url"]
		}
		if image := normalizePublicProductImageURLSliceGo(stringOr(item, ""), finalURL); image != "" {
			images = append(images, image)
		}
	}
	return images
}

// openGraphProduct reads the <meta> tags that shops write for social networks.
func openGraphProduct(rawBody, finalURL, fallbackTitle, fallbackDescription string) map[string]any {
	meta := func(names ...string) string { return matchMetaContentSliceGo(rawBody, names) }
	price := meta("product:price:amount", "og:price:amount", "price")
	brand := SanitizePlainMetadataText(meta("product:brand", "og:brand", "brand"), 240)
	availability := normalizeAvailabilitySliceGo(meta("product:availability", "og:availability", "availability"))
	if price == "" && brand == "" && availability == "" {
		return nil
	}
	currency := meta("product:price:currency", "og:price:currency", "priceCurrency")
	if currency == "" {
		currency = inferPriceCurrencySliceGo(price)
	}
	title := meta("og:title")
	if title == "" {
		title = fallbackTitle
	}

	out := productFields{"url": resolveStructuredProductURLSliceGo(meta("og:url"), finalURL)}
	out.setText("title", SanitizePlainMetadataText(title, 400))
	out.setText("description", SanitizePlainMetadataText(fallbackDescription, 1200))
	out.setText("brand", brand)
	if price != "" {
		if parsed, ok := parsePriceValueSliceGo(price); ok {
			out["price"] = parsed
		}
	}
	out.setText("currency", currency)
	out.setText("availability", availability)
	out.setImages(openGraphImages(rawBody, finalURL))
	return out
}

// openGraphImages returns the og:image of the page, or nil.
func openGraphImages(rawBody, finalURL string) []string {
	return appendUniqueImageSliceGo(nil, matchMetaContentSliceGo(rawBody, []string{"og:image"}), finalURL)
}

// barcodePageProduct reads pages about packaged goods, such as Open Food Facts, that state only a title and have the
// barcode in their address.
func barcodePageProduct(rawBody, finalURL, fallbackTitle, fallbackDescription string) map[string]any {
	ogType := asciiLowerSliceGo(matchMetaContentSliceGo(rawBody, []string{"og:type"}))
	barcodePath := reBarcodeProductPathSliceGo.FindStringSubmatch(finalURL)
	if ogType != "product" && ogType != "og:product" && !strings.Contains(ogType, "food") && len(barcodePath) < 2 {
		return nil
	}
	title := matchMetaContentSliceGo(rawBody, []string{"og:title", "twitter:title"})
	if title == "" {
		title = extractFirstHeadingTextLinearSliceGo(rawBody, "h1")
	}
	if title == "" {
		title = fallbackTitle
	}
	title = SanitizePlainMetadataText(title, 400)
	if title == "" {
		return nil
	}
	out := productFields{"title": title, "url": finalURL}
	out.setText("description", SanitizePlainMetadataText(fallbackDescription, 1200))
	out.setText("brand", brandAfterDash(title))
	if len(barcodePath) >= 2 {
		out.setText("gtin", NormalizeStrictGTIN(barcodePath[1]))
	}
	out.setImages(openGraphImages(rawBody, finalURL))
	return out
}

// brandAfterDash returns "Brand" from "Product – Brand".
func brandAfterDash(title string) string {
	_, brand, ok := strings.Cut(title, "–")
	if !ok {
		_, brand, _ = strings.Cut(title, " - ")
	}
	return strings.TrimSpace(brand)
}
