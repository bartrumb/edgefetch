package extract

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// ExtractStructuredJSONFromPageWithDiagnostics fills the properties of a JSON Schema from a page without a language
// model: from its JSON-LD, its product data, its metadata and the structure of its Markdown. It also returns the names of
// the properties that it filled and of those that it could not. prompt is for callers with a model and is not used here.
func ExtractStructuredJSONFromPageWithDiagnostics(
	rawHTML string,
	doc ExtractedDocumentFull,
	schema map[string]any,
	prompt string,
) (result map[string]any, matchedFields []string, unfilledFields []string) {
	_ = prompt
	page := &schemaPage{rawHTML: rawHTML, doc: &doc}
	if rawHTML != "" {
		page.jsonLD = flattenJsonLdEntities(rawHTML)
	}
	if len(page.jsonLD) == 0 && len(doc.StructuredData) > 0 {
		page.jsonLD = doc.StructuredData
	}

	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		result, matchedFields = page.summary()
		return result, matchedFields, []string{}
	}

	page.prose = markdownOutsideFences(doc.Markdown)
	page.markdownStart = truncateUTF8Safe(doc.Markdown, 65536)
	result = make(map[string]any)
	matchedFields, unfilledFields = []string{}, []string{}
	for _, name := range sortedMapKeys(props) {
		propType := schemaPropPrimaryTypeFmt(props[name])
		if val, found := page.find(name, propType); found && val != nil {
			result[name] = convertToSchemaType(val, propType)
			matchedFields = append(matchedFields, name)
			continue
		}
		result[name] = nil
		if propType == "array" {
			result[name] = []any{}
		}
		unfilledFields = append(unfilledFields, name)
	}
	return result, matchedFields, unfilledFields
}

// schemaPage is the page that a schema is filled from.
type schemaPage struct {
	rawHTML       string
	doc           *ExtractedDocumentFull
	jsonLD        []map[string]any
	prose         string // the Markdown without its code blocks
	markdownStart string // the part of the Markdown that is searched for single values

	product       map[string]any
	productLoaded bool
}

// summary is the result for a schema that names no properties.
func (p *schemaPage) summary() (result map[string]any, matched []string) {
	result, matched = make(map[string]any), []string{}
	if p.doc.Title != "" {
		result["title"] = p.doc.Title
		matched = append(matched, "title")
	}
	if p.doc.Description != "" {
		result["description"] = p.doc.Description
		matched = append(matched, "description")
	}
	if len(p.jsonLD) > 0 {
		result["jsonLd"] = p.jsonLD
		matched = append(matched, "jsonLd")
	}
	return result, matched
}

func markdownOutsideFences(md string) string {
	if md == "" {
		return ""
	}
	var prose strings.Builder
	for i, part := range SplitMarkdownByCodeFences(md) {
		if i%2 == 0 { // the odd parts are the code blocks
			prose.WriteString(part)
		}
	}
	return prose.String()
}

// find looks a property up in the page, from the most reliable source to the least.
func (p *schemaPage) find(name, propType string) (val any, found bool) {
	lowerName := strings.ToLower(name)
	if !p.doc.PreferRecordAvailability || !isAvailabilityProp(lowerName) {
		if val := p.findInJSONLD(name, propType); val != nil {
			return val, true
		}
	}
	if val, found := lookupSchemaProductFieldFmt(lowerName, p.loadProduct); found {
		return val, true
	}
	return p.findInDocument(name, lowerName, propType)
}

func isAvailabilityProp(lowerName string) bool {
	switch lowerName {
	case "availability", "stockstatus", "instock", "available", "in_stock":
		return true
	}
	return false
}

// findInJSONLD returns the first JSON-LD value with the property's name in any letter case, or nil.
func (p *schemaPage) findInJSONLD(name, propType string) any {
	for _, obj := range p.jsonLD {
		for _, key := range sortedMapKeys(obj) {
			val := obj[key]
			if val == nil || !strings.EqualFold(key, name) {
				continue
			}
			entity, isObject := val.(map[string]any)
			if !isObject || propType != "string" {
				return val
			}
			if label := firstTextField(entity, "name", "url", "@id"); label != "" {
				return label
			}
		}
	}
	return nil
}

func firstTextField(obj map[string]any, fields ...string) string {
	for _, field := range fields {
		if s, _ := obj[field].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// loadProduct returns the page's product data, completed from the site adapter's first record. It is read only once,
// because every property may ask for it.
func (p *schemaPage) loadProduct() map[string]any {
	if p.productLoaded {
		return p.product
	}
	p.productLoaded = true
	if p.rawHTML != "" {
		p.product = ExtractStructuredProduct(p.rawHTML, p.doc.CanonicalURL, p.doc.Title, p.doc.Description)
	}
	if len(p.doc.Records) == 0 || p.doc.Records[0] == nil {
		return p.product
	}
	if p.product == nil {
		p.product = make(map[string]any)
	}
	record := p.doc.Records[0]
	fillMissingText(p.product, "title", record, "title")
	fillMissingText(p.product, "brand", record, "vendor", "brand")
	fillMissingText(p.product, "currency", record, "currency")
	fillMissingText(p.product, "sku", record, "sku")
	fillMissingText(p.product, "mpn", record, "mpn")
	fillMissingText(p.product, "gtin", record, "gtin", "gtin13")
	fillMissingPrice(p.product, record)

	variants, _ := record["variants"].([]any)
	if len(variants) > 0 {
		if first, _ := variants[0].(map[string]any); first != nil {
			fillMissingPrice(p.product, first)
			fillMissingText(p.product, "currency", first, "currency")
			fillMissingText(p.product, "sku", first, "sku")
			fillMissingText(p.product, "gtin", first, "barcode")
		}
	}
	availability := availabilityOf(record)
	if availability == "" {
		availability = bestVariantAvailability(variants)
	}
	if availability != "" && (p.doc.PreferRecordAvailability || p.product["availability"] == nil) {
		p.product["availability"] = availability
	}
	return p.product
}

func fillMissingText(product map[string]any, name string, from map[string]any, fields ...string) {
	if product[name] == nil {
		if text := firstTextField(from, fields...); text != "" {
			product[name] = text
		}
	}
}

func fillMissingPrice(product, from map[string]any) {
	if product["price"] == nil && from["price"] != nil {
		product["price"] = from["price"]
	}
}

func availabilityOf(record map[string]any) string {
	if availability := normalizeRecordAvailabilityFmt(record["availability"]); availability != "" {
		return availability
	}
	return normalizeRecordAvailabilityFmt(record["available"])
}

// bestVariantAvailability returns the best availability of a product's variants: one that can be bought counts for all.
func bestVariantAvailability(variants []any) string {
	var found []string
	for _, v := range variants {
		if variant, _ := v.(map[string]any); variant != nil {
			if availability := availabilityOf(variant); availability != "" {
				found = append(found, availability)
			}
		}
	}
	if len(found) == 0 {
		return ""
	}
	for _, best := range []string{"InStock", "PreOrder", "BackOrder"} {
		if slices.Contains(found, best) {
			return best
		}
	}
	return found[0]
}

// findInDocument looks a property up in the page's metadata and then in the structure of its Markdown.
func (p *schemaPage) findInDocument(name, lowerName, propType string) (any, bool) {
	doc := p.doc
	text := func(s string) (any, bool) { return s, s != "" }
	switch lowerName {
	case "title", "name", "headline":
		if doc.Title != "" {
			return doc.Title, true
		}
		return text(extractPrimaryEntityNameForSchemaFmt(p.rawHTML, *doc, lowerName))
	}
	if reEntityPropNameFmt.MatchString(lowerName) {
		return text(extractPrimaryEntityNameForSchemaFmt(p.rawHTML, *doc, lowerName))
	}
	switch lowerName {
	case "description", "summary", "overview":
		if doc.Description != "" {
			return doc.Description, true
		}
		return text(firstProseParagraph(p.prose))
	case "url", "canonicalurl":
		return text(doc.CanonicalURL)
	case "author":
		return text(doc.Author)
	case "publishedtime", "datepublished":
		return text(doc.PublishedTime)
	case "modifiedtime", "datemodified":
		return text(doc.ModifiedTime)
	case "sitename":
		return text(doc.SiteName)
	case "language":
		return text(doc.Language)
	case "links":
		return doc.Links, len(doc.Links) > 0
	case "images":
		urls := make([]string, len(doc.Images))
		for i, img := range doc.Images {
			urls[i] = img.URL
		}
		return urls, len(urls) > 0
	}
	if propType == "array" && (p.prose != "" || p.rawHTML != "") {
		items := extractSchemaArrayFieldFmt(name, p.prose, p.rawHTML)
		return items, len(items) > 0
	}
	val, found := extractSchemaScalarHeuristicFmt(name, lowerName, propType, p.markdownStart, doc.Title)
	return val, found
}

// firstProseParagraph returns the first paragraph that is long enough to describe the page, as plain text.
func firstProseParagraph(md string) string {
	const minLen, maxLen = 30, 500
	for _, block := range strings.Split(md, "\n\n") {
		block = strings.TrimSpace(block)
		if len(block) >= minLen && !reProseBlockSkipFmt.MatchString(block) {
			return truncateProseUTF16WordEllipsis(strings.Join(strings.Fields(stripMarkdownLinksToLabelsLinearFmt(block)), " "), maxLen)
		}
	}
	return ""
}

// convertToSchemaType turns text into the number or the boolean that the schema asks for. A text with no number in it is
// returned as it is.
func convertToSchemaType(val any, propType string) any {
	text, isText := val.(string)
	if !isText {
		return val
	}
	switch propType {
	case "number", "integer":
		digits := strings.Map(func(r rune) rune {
			if (r >= '0' && r <= '9') || r == '.' || r == '-' {
				return r
			}
			return -1
		}, text)
		f, err := strconv.ParseFloat(digits, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return val
		}
		if propType == "integer" {
			if n, ok := safeFloatToInt64(f); ok {
				return n
			}
			return val
		}
		return f
	case "boolean":
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true", "yes", "1":
			return true
		}
		return false
	}
	return val
}
