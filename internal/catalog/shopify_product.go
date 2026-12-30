package catalog

import (
	"math"
	"strings"
)

// shopifyProduct reads one product object of the storefront JSON.
type shopifyProduct struct {
	json        map[string]any
	opts        ShopifyNormalizeOptions
	maxImages   int
	maxVariants int
	inCents     bool // the Ajax API gives prices in cents
	currency    *string

	images         []string
	imageByID      map[string]string
	imageByVariant map[string]string
}

// NormalizeShopifyProductRecord normalizes a raw Shopify product JSON object into a neutral CatalogRecord.
func NormalizeShopifyProductRecord(rawProd map[string]any, originStr string, opts *ShopifyNormalizeOptions) *CatalogRecord {
	title := SanitizeCommerceField(rawProd["title"], 400)
	if title == "" {
		return nil
	}
	p := newShopifyProduct(rawProd, opts)
	p.readImages()

	origin := cleanOriginString(originStr)
	pageURL := origin
	handle, _ := rawProd["handle"].(string)
	if handle = strings.TrimSpace(handle); handle != "" {
		pageURL = origin + "/products/" + EncodeURIComponent(handle)
	}
	rec := &CatalogRecord{
		Platform:    "shopify",
		Origin:      origin,
		ProductID:   jsonScalarToStringCommerce(rawProd["id"]),
		Handle:      handle,
		URL:         pageURL,
		Title:       title,
		Vendor:      strPtrOrNil(SanitizeCommerceField(rawProd["vendor"], 200)),
		ProductType: strPtrOrNil(SanitizeCommerceField(p.firstString("product_type", "type"), 200)),
		Tags:        p.tags(),
		PublishedAt: SanitizeCommerceTimestamp(rawProd["published_at"], 96),
		UpdatedAt:   SanitizeCommerceTimestamp(rawProd["updated_at"], 96),
		Options:     p.options(),
		Variants:    p.variants(),
	}
	if p.opts.Fields != "lean" {
		rec.DescriptionText = strPtrAlways(StripTagsInlineCommerce(p.firstString("body_html", "description")))
		rec.Images = &p.images
	}
	return rec
}

func newShopifyProduct(rawProd map[string]any, opts *ShopifyNormalizeOptions) *shopifyProduct {
	p := &shopifyProduct{
		json:           rawProd,
		images:         make([]string, 0),
		imageByID:      make(map[string]string),
		imageByVariant: make(map[string]string),
	}
	if opts != nil {
		p.opts = *opts
	}
	p.maxImages = clampProductBound(p.opts.MaxImages, DefaultMaxImagesPerProduct)
	p.maxVariants = clampProductBound(p.opts.MaxVariants, DefaultMaxVariantsPerProduct)
	p.currency = isoCurrency(p.opts.Currency)
	if p.opts.IsAjaxJS != nil {
		p.inCents = *p.opts.IsAjaxJS
	} else {
		p.inCents = hasAjaxPrices(rawProd)
	}
	return p
}

// hasAjaxPrices recognises the Ajax API by its numeric prices: products.json gives them as strings.
func hasAjaxPrices(rawProd map[string]any) bool {
	if isRawJSONNumberCommerce(rawProd["price"]) {
		return true
	}
	variants, _ := rawProd["variants"].([]any)
	if len(variants) == 0 {
		return false
	}
	first, _ := variants[0].(map[string]any)
	return isRawJSONNumberCommerce(first["price"])
}

func (p *shopifyProduct) firstString(keys ...string) string {
	for _, key := range keys {
		if s, _ := p.json[key].(string); s != "" {
			return s
		}
	}
	return ""
}

func (p *shopifyProduct) tags() []string {
	tags := make([]string, 0)
	add := func(raw string) {
		if tag := SanitizeCommerceField(raw, 120); tag != "" {
			tags = append(tags, tag)
		}
	}
	switch raw := p.json["tags"].(type) {
	case []any:
		for _, tag := range raw {
			add(jsonScalarToStringCommerce(tag))
		}
	case string:
		for tag := range strings.SplitSeq(raw, ",") {
			add(tag)
		}
	}
	return tags
}

// shopifyImageURL accepts an address or an image object.
func shopifyImageURL(raw any) string {
	if object, ok := raw.(map[string]any); ok {
		raw = object["src"]
		if raw == nil {
			raw = object["url"]
		}
	}
	return NormalizePublicCommerceImageURL(raw)
}

func (p *shopifyProduct) readImages() {
	rawImages, _ := p.json["images"].([]any)
	seen := make(map[string]bool)
	for _, raw := range rawImages {
		image := shopifyImageURL(raw)
		if image == "" {
			continue
		}
		if !seen[image] && len(p.images) < p.maxImages {
			seen[image] = true
			p.images = append(p.images, image)
		}
		// The limits are above the number of pictures shown, because variants refer to pictures further down the list.
		object, _ := raw.(map[string]any)
		if id := jsonScalarToStringCommerce(object["id"]); id != "" && len(p.imageByID) < p.maxImages*4 {
			p.imageByID[id] = image
		}
		variantIDs, _ := object["variant_ids"].([]any)
		for _, rawID := range variantIDs {
			if id := jsonScalarToStringCommerce(rawID); id != "" && len(p.imageByVariant) < p.maxVariants*4 {
				p.imageByVariant[id] = image
			}
		}
		if len(p.images) >= p.maxImages && len(p.imageByID) >= p.maxImages*4 {
			break
		}
	}
}

// shopifyOptionValues leaves out the placeholder that Shopify stores for a product without options.
func shopifyOptionValues(raw []any) []string {
	values := make([]string, 0)
	for _, el := range raw {
		if value := SanitizeCommerceField(jsonScalarToStringCommerce(el), 120); value != "" && !strings.EqualFold(value, "default title") {
			values = append(values, value)
		}
	}
	return values
}

func (p *shopifyProduct) options() []CatalogOption {
	options := make([]CatalogOption, 0)
	rawOptions, _ := p.json["options"].([]any)
	for _, raw := range rawOptions {
		object, _ := raw.(map[string]any)
		if object != nil {
			raw = object["name"]
		}
		rawValues, _ := object["values"].([]any)
		name, values := SanitizeCommerceField(raw, 120), shopifyOptionValues(rawValues)
		if name != "" && (len(values) > 0 || !strings.EqualFold(name, "title")) {
			options = append(options, CatalogOption{Name: name, Values: values})
		}
	}
	return options
}

func (p *shopifyProduct) variants() []CatalogVariantRecord {
	variants := make([]CatalogVariantRecord, 0)
	rawVariants, _ := p.json["variants"].([]any)
	for _, raw := range rawVariants[:min(len(rawVariants), p.maxVariants)] {
		if object, ok := raw.(map[string]any); ok {
			variants = append(variants, p.variant(object))
		}
	}
	return variants
}

// mergeShopifyVariant completes a variant with the Ajax data for the same id. The variant's own values win.
// Price fields are excluded here because Ajax prices are always in cents and must be parsed with inCents=true.
func mergeShopifyVariant(own, ajax map[string]any) map[string]any {
	if ajax == nil {
		return own
	}
	merged := make(map[string]any, len(ajax)+len(own))
	for k, v := range ajax {
		if k == "price" || k == "compare_at_price" {
			continue
		}
		merged[k] = v
	}
	for k, v := range own {
		if v != nil {
			merged[k] = v
		}
	}
	return merged
}

func (p *shopifyProduct) variant(own map[string]any) CatalogVariantRecord {
	id := jsonScalarToStringCommerce(own["id"])
	var ajax map[string]any
	if id != "" {
		ajax = p.opts.AjaxVariantsByID[id]
	}
	raw := mergeShopifyVariant(own, ajax)
	v := CatalogVariantRecord{
		VariantID:         id,
		SKU:               sanitizeCommerceSKU(raw["sku"]),
		Barcode:           sanitizeCommerceSKU(raw["barcode"]),
		Title:             cleanVariantTitle(raw["title"]),
		Options:           shopifyVariantOptions(raw),
		InventoryQuantity: convertNumber(raw["inventory_quantity"], math.Trunc),
		Grams:             convertNumber(raw["grams"], math.Round),
		Image:             strPtrOrNil(p.variantImage(id, raw)),
	}
	if price, ok := parseShopifyMoney(own["price"], p.inCents); ok {
		v.Price = price
	} else if ajax != nil {
		v.Price, _ = parseShopifyMoney(ajax["price"], true)
	}
	if compareAt, ok := parseShopifyMoney(own["compare_at_price"], p.inCents); ok {
		if compareAt != nil && *compareAt > 0 {
			v.CompareAt = compareAt
		}
	} else if ajax != nil {
		if compareAt, ok := parseShopifyMoney(ajax["compare_at_price"], true); ok && compareAt != nil && *compareAt > 0 {
			v.CompareAt = compareAt
		}
	}
	if p.currency != nil {
		currency := *p.currency
		v.Currency = &currency
	}
	if available, ok := raw["available"].(bool); ok {
		v.Available = &available
	} else if available, ok := ajax["available"].(bool); ok {
		v.Available = &available
	}
	if policy, _ := raw["inventory_policy"].(string); policy == "continue" || policy == "deny" {
		v.InventoryPolicy = &policy
	}
	return v
}

func shopifyVariantOptions(raw map[string]any) []string {
	if options, ok := raw["options"].([]any); ok {
		return shopifyOptionValues(options)
	}
	var options []any
	for _, key := range []string{"option1", "option2", "option3"} {
		if text, ok := raw[key].(string); ok {
			options = append(options, text)
		}
	}
	return shopifyOptionValues(options)
}

// convertNumber leaves out numbers given as text.
func convertNumber(raw any, toWhole func(float64) float64) *int {
	number, ok := jsonNumberToFloatCommerce(raw)
	if !ok {
		return nil
	}
	whole, ok := finiteInt(toWhole(number))
	if !ok {
		return nil
	}
	return &whole
}

// variantImage prefers the variant's own picture, then the one it names, then one that names the variant.
func (p *shopifyProduct) variantImage(id string, raw map[string]any) string {
	if image := shopifyImageURL(raw["featured_image"]); image != "" {
		return image
	}
	if imageID := jsonScalarToStringCommerce(raw["image_id"]); imageID != "" && p.imageByID[imageID] != "" {
		return p.imageByID[imageID]
	}
	return p.imageByVariant[id]
}
