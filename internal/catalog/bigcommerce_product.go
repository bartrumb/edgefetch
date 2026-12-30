package catalog

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// bigCommercePage holds the sources of product data in a Stencil page.
type bigCommercePage struct {
	url           *url.URL
	rawURL        string
	rawHTML       string
	origin        string
	extractorID   string
	doc           *extract.HTMLDoc
	bcData        map[string]any
	jsonLD        map[string]any
	microdata     map[string]any
	microdataNode *extract.HTMLNode

	specs         [][]string
	sku, upc, mpn string // from the specifications
}

func newBigCommercePage(u *url.URL, rawURL, rawHTML, extractorID string) *bigCommercePage {
	p := &bigCommercePage{
		url:         u,
		rawURL:      rawURL,
		rawHTML:     rawHTML,
		origin:      strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host),
		extractorID: extractorID,
		doc:         extract.ParseHTMLDoc(rawHTML, 2*1024*1024),
		bcData:      extractBigCommerceBCData(rawHTML),
		jsonLD:      firstJSONLDProductCommerce(rawHTML),
		microdata:   extract.ExtractMicrodataProduct(rawHTML, rawURL, "", ""),
	}
	p.microdataNode = p.doc.First(`[itemscope][itemtype*="schema.org/Product" i]`)
	p.readSpecs()
	return p
}

// readSpecs reads the `<dl class="productView-info">` lists.
func (p *bigCommercePage) readSpecs() {
	for _, list := range p.doc.Select("dl.productView-info, .productView-info", 4) {
		names, values := list.Select("dt", 40), list.Select("dd", 40)
		for i := range min(len(names), len(values)) {
			name := SanitizeCommerceField(strings.TrimRight(strings.TrimSpace(names[i].Text()), ":"), 120)
			value := SanitizeCommerceField(strings.TrimSpace(values[i].Text()), 240)
			if name == "" || value == "" {
				continue
			}
			p.specs = append(p.specs, []string{name, value})
			switch strings.ToLower(name) {
			case "sku":
				p.sku = firstNonEmptyCommerce(p.sku, value)
			case "upc":
				p.upc = firstNonEmptyCommerce(p.upc, value)
			case "mpn":
				p.mpn = firstNonEmptyCommerce(p.mpn, value)
			}
		}
	}
}

func (p *bigCommercePage) title() string {
	if title := SanitizeCommerceField(p.doc.Text("h1.productView-title"), 400); title != "" {
		return title
	}
	if title := SanitizeCommerceField(p.jsonLD["name"], 400); title != "" {
		return title
	}
	if title := SanitizeCommerceField(p.microdata["title"], 400); title != "" {
		return title
	}
	return SanitizeCommerceField(p.microdataNode.Text(`[itemprop="name"]`), 400)
}

func (p *bigCommercePage) brand() string {
	if brand := SanitizeCommerceField(p.doc.Text(".productView-brand a, .productView-brand"), 200); brand != "" {
		return brand
	}
	named := p.jsonLD["brand"]
	if object, ok := named.(map[string]any); ok {
		named = object["name"]
	}
	if brand := SanitizeCommerceField(named, 200); brand != "" {
		return brand
	}
	if brand := SanitizeCommerceField(p.microdata["brand"], 200); brand != "" {
		return brand
	}
	return SanitizeCommerceField(p.microdataNode.Text(`[itemprop="brand"] [itemprop="name"], [itemprop="brand"]`), 200)
}

// isProductView tells a product page from a category page, whose cards can carry product microdata too.
func (p *bigCommercePage) isProductView() bool {
	hasGrid := p.doc.First(bigCommerceCards) != nil
	return p.doc.First("form[data-cart-item-add]") != nil ||
		p.doc.First(".productView") != nil ||
		p.jsonLD != nil ||
		p.bcData["product_attributes"] != nil ||
		!hasGrid && (p.microdata != nil || p.microdataNode != nil)
}

// bigCommerceOffer is the one variant that the page shows, with its pictures.
type bigCommerceOffer struct {
	CatalogVariantRecord
	images []string
}

func isoCurrency(raw any) *string {
	code, _ := raw.(string)
	code = strings.ToUpper(strings.TrimSpace(code))
	if !reISOCurrency3.MatchString(code) {
		return nil
	}
	return &code
}

func nonNegativeAmount(raw any) *float64 {
	if amount, ok := jsonNumberToFloatCommerce(raw); ok && amount >= 0 {
		return &amount
	}
	return nil
}

// offer fills each field from the best source that has it: the store's own data, JSON-LD, microdata, then the page.
func (p *bigCommercePage) offer() *bigCommerceOffer {
	o := &bigCommerceOffer{images: make([]string, 0)}
	o.Options = []string{}
	if attributes, ok := p.bcData["product_attributes"].(map[string]any); ok {
		o.readAttributes(attributes, p.url)
	}
	for _, sku := range []any{p.jsonLD["sku"], p.microdata["sku"], p.sku} {
		if o.SKU == nil {
			o.SKU = sanitizeCommerceSKU(sku)
		}
	}
	if o.Barcode == nil {
		o.Barcode = sanitizeCommerceSKU(firstNonEmptyCommerce(p.upc, p.mpn))
	}
	if o.Barcode == nil {
		o.Barcode = sanitizeCommerceSKU(firstNonEmptyCommerce(jsonScalarToStringCommerce(p.microdata["gtin"]), jsonScalarToStringCommerce(p.microdata["mpn"])))
	}
	if offers := extractJSONLDOffersList(p.jsonLD); len(offers) > 0 && (o.Price == nil || o.Available == nil) {
		o.fill(parseJSONLDPriceOffer(offers[0]))
	}
	if p.microdata != nil {
		o.readMicrodata(p.microdata, p.url)
	}
	if o.Price == nil {
		price, currency := parseCommercePriceAndCurrency(p.doc.Text(".productView-price .price--withoutTax, .productView-price .price"))
		o.fill(price, currency, nil)
	}
	if len(o.images) > 0 {
		image := o.images[0]
		o.Image = &image
	}
	return o
}

// fill sets only the fields that are still unknown.
func (o *bigCommerceOffer) fill(price *float64, currency *string, available *bool) {
	if o.Price == nil {
		o.Price = price
	}
	if o.Currency == nil {
		o.Currency = currency
	}
	if o.Available == nil {
		o.Available = available
	}
}

func (o *bigCommerceOffer) addImage(raw string, page *url.URL) {
	if image := resolveSafeSameOriginOrPublicHTTPS(raw, page); image != "" {
		o.images = append(o.images, image)
	}
}

// readAttributes reads the `product_attributes` object of BCData.
func (o *bigCommerceOffer) readAttributes(attributes map[string]any, page *url.URL) {
	o.SKU = sanitizeCommerceSKU(attributes["sku"])
	o.Barcode = sanitizeCommerceSKU(firstNonEmptyCommerce(jsonScalarToStringCommerce(attributes["upc"]), jsonScalarToStringCommerce(attributes["mpn"])))
	if inStock, ok := attributes["instock"].(bool); ok {
		o.Available = &inStock
	} else if purchasable, ok := attributes["purchasable"].(bool); ok {
		o.Available = &purchasable
	}
	if stock, ok := jsonNumberToFloatCommerce(attributes["stock"]); ok {
		if quantity, okQ := finiteInt(stock); okQ {
			o.InventoryQuantity = &quantity
		}
	}
	if prices, ok := attributes["price"].(map[string]any); ok {
		price, _ := prices["without_tax"].(map[string]any)
		if price == nil {
			price, _ = prices["with_tax"].(map[string]any)
		}
		o.Price = nonNegativeAmount(price["value"])
		o.Currency = isoCurrency(price["currency"])
		retail, _ := prices["rrp_without_tax"].(map[string]any)
		if amount, ok := jsonNumberToFloatCommerce(retail["value"]); ok && o.Price != nil && amount > *o.Price {
			o.CompareAt = &amount
		}
	}
	image, _ := attributes["image"].(map[string]any)
	if template, ok := image["data"].(string); ok {
		o.addImage(strings.ReplaceAll(template, "{:size}", "1280x1280"), page)
	}
}

func (o *bigCommerceOffer) readMicrodata(microdata map[string]any, page *url.URL) {
	var available *bool
	switch state, _ := microdata["availability"].(string); state {
	case "InStock", "PreOrder", "BackOrder", "OnlineOnly", "LimitedAvailability", "InStoreOnly":
		available = new(bool)
		*available = true
	case "OutOfStock", "Discontinued", "SoldOut":
		available = new(bool)
	}
	o.fill(nonNegativeAmount(microdata["price"]), isoCurrency(microdata["currency"]), available)
	if len(o.images) == 0 {
		images, _ := microdata["images"].([]string)
		for _, image := range images {
			o.addImage(image, page)
		}
	}
}

func (p *bigCommercePage) description() string {
	raw, ok := extract.ExtractFirstRawElementOrBoundedHTML(p.rawHTML,
		extract.RawElementSelector{ID: "tab-description"},
		extract.RawElementSelector{Class: "productview-description"},
	)
	text := ""
	if ok && strings.TrimSpace(raw) != "" {
		text = strings.TrimSpace(stripNonPublicMarkdownImages(ConvertCommerceHTMLFragmentToMD(raw, p.rawURL)))
	} else if stated, ok := p.jsonLD["description"].(string); ok {
		text = SanitizeCommerceField(StripTagsInlineCommerce(stated), 1200)
	}
	if text == "" {
		text = SanitizeCommerceField(StripTagsInlineCommerce(jsonScalarToStringCommerce(p.microdata["description"])), 1200)
	}
	return text
}

func (p *bigCommercePage) product(title string) *PostFetchSiteResult {
	brand := p.brand()
	offer := p.offer()
	options := bigCommerceOptions(p.doc.First("form[data-cart-item-add]"))
	handle := strings.Trim(p.url.Path, "/")

	offer.VariantID = strings.TrimSpace(p.doc.First(`form[data-cart-item-add] input[name="product_id"]`).AttrOrEmpty("value"))
	if offer.VariantID == "" && offer.SKU != nil {
		offer.VariantID = *offer.SKU
	}
	if offer.VariantID == "" {
		offer.VariantID = handle
	}
	description := p.description()

	return &PostFetchSiteResult{
		ExtractorID: p.extractorID,
		Title:       title,
		Author:      brand,
		Description: sliceUTF16Safe(description, 260),
		Markdown:    p.productMarkdown(title, brand, description, offer, options),
		Links:       []string{p.url.String()},
		Records: []CatalogRecord{{
			Platform:        "bigcommerce",
			Origin:          p.origin,
			ProductID:       offer.VariantID,
			Handle:          handle,
			URL:             p.url.String(),
			Title:           title,
			Vendor:          strPtrOrNil(brand),
			Tags:            []string{},
			DescriptionText: strPtrAlways(description),
			Images:          &offer.images,
			Options:         options,
			Variants:        []CatalogVariantRecord{offer.CatalogVariantRecord},
		}},
	}
}

func (p *bigCommercePage) productMarkdown(title, brand, description string, offer *bigCommerceOffer, options []CatalogOption) string {
	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if offer.SKU != nil {
		bullets = append(bullets, "- **SKU**: "+formatCommerceSKUDisplay(offer.SKU, true))
	}
	if offer.Price != nil {
		bullets = append(bullets, "- **Price**: "+formatGenericMoneyDisplay(offer.Price, offer.Currency))
	}
	if offer.Available != nil {
		state := "Out of Stock"
		if *offer.Available {
			state = "In Stock"
		}
		bullets = append(bullets, "- **Availability**: "+state)
	}
	for _, option := range options {
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", option.Name, strings.Join(option.Values, ", ")))
	}

	sections := []string{"# " + title}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if len(p.specs) > 0 {
		sections = append(sections, "## Specifications\n\n"+FormatGFMTable([]string{"Attribute", "Value"}, p.specs))
	}
	if description != "" {
		sections = append(sections, "## Product Details\n\n"+description)
	}
	return strings.Join(sections, "\n\n")
}
