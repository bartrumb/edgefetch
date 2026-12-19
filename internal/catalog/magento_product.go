package catalog

import (
	"net/url"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// ExtractMagento2ProductHTML extracts Magento 2 `text/x-magento-init` swatch/configurable JSON,
// `#product-attribute-specs-table`, and JSON-LD into normalized `CatalogRecord` + GFM tables.
func ExtractMagento2ProductHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if extractorID == "" {
		extractorID = "shopware-magento"
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	if !IsMagento2HTMLOrHeaders(rawHTML, nil) {
		return nil
	}
	doc := extract.ParseHTMLDoc(rawHTML, 2*1024*1024)
	jsonLD := firstJSONLDProductCommerce(rawHTML)
	config := extractMagentoInitSwatchConfig(rawHTML)
	specs := extractSpecTableRowsBySelector(doc, "#product-attribute-specs-table, table.additional-attributes")

	title := SanitizeCommerceField(jsonLD["name"], 400)
	if title == "" {
		title = SanitizeCommerceField(doc.Text("h1.page-title span, h1.page-title, h1"), 400)
	}
	if title == "" {
		return nil
	}

	base := magentoBaseVariant(doc, jsonLD)
	options := make([]CatalogOption, 0)
	variants := make([]CatalogVariantRecord, 0)
	if config != nil {
		c := newMagentoConfig(config, base, u)
		base, options, variants = c.base, c.options, c.variants()
	}
	if len(variants) == 0 && (base.Price != nil || base.SKU != nil || len(specs) > 0) {
		base.VariantID = firstNonEmptyCommerce(jsonScalarToStringCommerce(jsonLD["sku"]), "1")
		variants = append(variants, base)
	}
	if len(variants) == 0 {
		return nil
	}

	description := SanitizeCommerceField(StripTagsInlineCommerce(jsonScalarToStringCommerce(jsonLD["description"])), 1200)
	handle := strings.Trim(u.Path, "/")
	return &PostFetchSiteResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceUTF16Safe(description, 260),
		Markdown:    magentoProductMarkdown(title, description, variants, specs),
		Links:       []string{u.String()},
		Records: []CatalogRecord{{
			Platform:        "magento2",
			Origin:          strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host),
			ProductID:       magentoProductID(rawHTML, base.SKU, handle),
			Handle:          handle,
			URL:             u.String(),
			Title:           title,
			Tags:            []string{},
			DescriptionText: strPtrAlways(description),
			Options:         options,
			Variants:        variants,
		}},
	}
}

func magentoProductID(rawHTML string, sku *string, handle string) string {
	if m := reMagentoProductID.FindStringSubmatch(rawHTML); len(m) == 2 && m[1] != "" {
		return m[1]
	}
	if sku != nil {
		return *sku
	}
	return handle
}

// magentoBaseVariant reads what the page states about the product as a whole.
func magentoBaseVariant(doc *extract.HTMLDoc, jsonLD map[string]any) CatalogVariantRecord {
	base := CatalogVariantRecord{Options: []string{}}
	base.SKU = sanitizeCommerceSKU(jsonLD["sku"])
	if base.SKU == nil {
		base.SKU = sanitizeCommerceSKU(doc.Text(".product.attribute.sku .value, [itemprop='sku']"))
	}
	if offers := extractJSONLDOffersList(jsonLD); len(offers) > 0 {
		base.Price, base.Currency, base.Available = parseJSONLDPriceOffer(offers[0])
	}
	if base.Price == nil {
		price, currency := parseCommercePriceAndCurrency(doc.Text(".product-info-price .price-wrapper .price, .product-info-price .price"))
		base.Price = price
		if base.Currency == nil {
			base.Currency = currency
		}
	}
	return base
}

func magentoProductMarkdown(title, description string, variants []CatalogVariantRecord, specs [][]string) string {
	const maxRows = 60
	rows := make([][]string, 0, min(len(variants), maxRows))
	for _, v := range variants[:min(len(variants), maxRows)] {
		name := title
		if v.Title != nil && *v.Title != "" {
			name = *v.Title
		}
		rows = append(rows, []string{name, formatCommerceSKUDisplay(v.SKU, false), formatGenericMoneyDisplay(v.Price, v.Currency)})
	}
	sections := []string{"# " + title, "## Variants & Pricing\n\n" + FormatGFMTable([]string{"Variant", "SKU", "Price"}, rows)}
	if len(specs) > 0 {
		sections = append(sections, "## Specifications\n\n"+FormatGFMTable([]string{"Attribute", "Value"}, specs))
	}
	if description != "" {
		sections = append(sections, "## Description\n\n"+description)
	}
	return strings.Join(sections, "\n\n")
}

// magentoConfig is the jsonConfig of a configurable product: its options, and the child product of each combination.
type magentoConfig struct {
	json map[string]any
	page *url.URL
	base CatalogVariantRecord // what a child has when the configuration does not say otherwise

	options      []CatalogOption
	attributeIDs []string
	valueLabels  map[string]map[string]string // by attribute id, then value id
	childLabels  map[string][]string          // by child id, from the product lists of the values
	children     map[string]bool
}

func newMagentoConfig(config map[string]any, base CatalogVariantRecord, page *url.URL) *magentoConfig {
	c := &magentoConfig{
		json:        config,
		page:        page,
		base:        base,
		options:     make([]CatalogOption, 0),
		valueLabels: make(map[string]map[string]string),
		childLabels: make(map[string][]string),
		children:    make(map[string]bool),
	}
	c.completeBase()
	attributes, _ := config["attributes"].(map[string]any)
	c.attributeIDs = sortedKeys(attributes)
	for _, id := range c.attributeIDs {
		if attribute, ok := attributes[id].(map[string]any); ok {
			c.readAttribute(id, attribute)
		}
	}
	return c
}

// completeBase takes the currency from the price format, and the price of the product before a choice is made.
func (c *magentoConfig) completeBase() {
	if c.base.Currency == nil {
		format := jsonScalarToStringCommerce(c.json["currencyFormat"])
		if format == "" {
			priceFormat, _ := c.json["priceFormat"].(map[string]any)
			format = jsonScalarToStringCommerce(priceFormat["pattern"])
		}
		if format != "" {
			_, c.base.Currency = parseCommercePriceAndCurrency(format)
		}
	}
	if c.base.Price == nil {
		prices, _ := c.json["prices"].(map[string]any)
		final, _ := prices["finalPrice"].(map[string]any)
		c.base.Price = nonNegativeAmount(final["amount"])
	}
}

func (c *magentoConfig) readAttribute(id string, attribute map[string]any) {
	labels := make(map[string]string)
	c.valueLabels[id] = labels
	names := make([]string, 0)
	labelled := make(map[string]bool) // children that have a value of this attribute
	entries, _ := attribute["options"].([]any)
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		valueID := jsonScalarToStringCommerce(entry["id"])
		label := SanitizeCommerceField(jsonScalarToStringCommerce(entry["label"]), 120)
		if valueID != "" && label != "" {
			labels[valueID] = label
			names = append(names, label)
		}
		products, _ := entry["products"].([]any)
		for _, product := range products {
			child := strings.TrimSpace(jsonScalarToStringCommerce(product))
			if child == "" {
				continue
			}
			c.children[child] = true
			if label != "" && !labelled[child] {
				labelled[child] = true
				c.childLabels[child] = append(c.childLabels[child], label)
			}
		}
	}
	name := SanitizeCommerceField(firstNonEmptyCommerce(jsonScalarToStringCommerce(attribute["label"]), jsonScalarToStringCommerce(attribute["code"])), 120)
	if name != "" && len(names) > 0 {
		c.options = append(c.options, CatalogOption{Name: name, Values: names})
	}
}

// variants lists the children of the index, or without one those that the option values, SKUs or prices name.
func (c *magentoConfig) variants() []CatalogVariantRecord {
	variants := make([]CatalogVariantRecord, 0)
	if index, ok := c.json["index"].(map[string]any); ok && len(index) > 0 {
		for _, child := range firstVariants(sortedKeys(index)) {
			combination, _ := index[child].(map[string]any)
			labels := make([]string, 0, len(c.attributeIDs))
			for _, id := range c.attributeIDs {
				if label := c.valueLabels[id][jsonScalarToStringCommerce(combination[id])]; label != "" {
					labels = append(labels, label)
				}
			}
			variants = append(variants, c.variant(child, labels))
		}
		return variants
	}
	children := c.children
	if len(children) == 0 {
		for _, key := range []string{"sku", "optionPrices"} {
			byChild, _ := c.json[key].(map[string]any)
			for child := range byChild {
				if child != "" {
					children[child] = true
				}
			}
		}
	}
	for _, child := range firstVariants(sortedKeys(children)) {
		variants = append(variants, c.variant(child, c.childLabels[child]))
	}
	return variants
}

func firstVariants(ids []string) []string {
	return ids[:min(len(ids), DefaultMaxVariantsPerProduct)]
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (c *magentoConfig) variant(child string, labels []string) CatalogVariantRecord {
	v := c.base
	v.VariantID = child
	if len(labels) > 0 {
		v.Options = labels
		title := strings.Join(labels, " / ")
		v.Title = &title
	}
	skus, _ := c.json["sku"].(map[string]any)
	if sku := sanitizeCommerceSKU(skus[child]); sku != nil {
		v.SKU = sku
	}
	allPrices, _ := c.json["optionPrices"].(map[string]any)
	prices, _ := allPrices[child].(map[string]any)
	final, _ := prices["finalPrice"].(map[string]any)
	if price := nonNegativeAmount(final["amount"]); price != nil {
		v.Price = price
	}
	old, _ := prices["oldPrice"].(map[string]any)
	if amount, ok := jsonNumberToFloatCommerce(old["amount"]); ok && v.Price != nil && amount > *v.Price {
		v.CompareAt = &amount
	}
	v.Image = c.image(child)
	return v
}

func (c *magentoConfig) image(child string) *string {
	byChild, _ := c.json["images"].(map[string]any)
	images, _ := byChild[child].([]any)
	if len(images) == 0 {
		return nil
	}
	first, _ := images[0].(map[string]any)
	return strPtrOrNil(resolveSafeSameOriginOrPublicHTTPS(
		firstNonEmptyCommerce(jsonScalarToStringCommerce(first["full"]), jsonScalarToStringCommerce(first["img"])), c.page))
}
