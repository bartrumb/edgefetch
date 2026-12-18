package extract

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxProductImages     = 20
	maxProductVariants   = 30
	maxRecordNestedDepth = 16
)

var (
	reRecordURLValue  = regexp.MustCompile(`^(?i:https?)://\S+$`)
	reSchemaOrgPrefix = regexp.MustCompile(`^(?i:https?://schema\.org/)`)
	rePlainDecimal    = regexp.MustCompile(`^\d+(?:\.\d+)?$`)
	productRecordKeys = []string{"sku", "gtin", "gtin13", "mpn", "price", "availability", "available", "priceCurrency", "currency", "vendor", "brand"}
)

// ProductRecordContext is what the page itself says about the product a record describes.
type ProductRecordContext struct {
	FinalURL, Title, Description string
	// PreferRecordAvailability is set when the record is newer than the page, such as a live store API reply.
	PreferRecordAvailability bool
}

// ProductFromPageAndRecord reads the product of a page and fills the fields it does not name from the page's first
// record. It returns nil when neither describes a product.
func ProductFromPageAndRecord(rawBody string, records []map[string]any, page ProductRecordContext) map[string]any {
	product := ExtractStructuredProduct(rawBody, page.FinalURL, page.Title, page.Description)
	if len(records) > 0 && records[0] != nil {
		product = fillProductFromRecord(product, records[0], page)
	}
	if len(product) == 0 {
		return nil
	}
	return product
}

func fillProductFromRecord(product, record map[string]any, page ProductRecordContext) map[string]any {
	if product == nil && !describesProduct(record) {
		return nil
	}
	variants := recordObjects(record["variants"])
	first := map[string]any{}
	if len(variants) > 0 {
		first = variants[0]
	}
	out := make(map[string]any, len(product)+8)
	for k, v := range product {
		out[k] = v
	}
	fill := func(key string, values ...any) {
		if firstText(out[key]) == "" {
			if text := firstText(values...); text != "" {
				out[key] = text
			}
		}
	}
	if firstText(out["url"]) == "" {
		out["url"] = page.FinalURL
		if u := SanitizeSchemaHTTPSURL(record["url"], page.FinalURL); u != "" {
			out["url"] = u
		}
	}
	fill("title", record["title"], record["name"], page.Title)
	fill("description", record["descriptionText"], record["description"], page.Description)
	fill("brand", record["brand"], record["vendor"], record["manufacturer"])
	fill("sku", record["sku"], first["sku"])
	fill("mpn", record["mpn"])
	fill("gtin", record["gtin"], record["gtin13"], record["upc"], record["ean"], first["barcode"])
	if out["price"] == nil || out["price"] == "" {
		if price := recordPrice(firstValue(record["price"], first["price"])); price != nil {
			out["price"] = price
		}
	}
	fill("currency", record["currency"], record["priceCurrency"], first["currency"])

	fromRecord := recordAvailability(firstValue(record["availability"], record["available"]))
	if fromRecord == "" {
		fromRecord = variantsAvailability(variants)
	}
	onPage := recordAvailability(out["availability"])
	switch {
	case fromRecord != "" && (page.PreferRecordAvailability || onPage == ""):
		out["availability"] = fromRecord
	case onPage != "":
		out["availability"] = onPage
	}
	if !hasItems(out["images"]) {
		if images := recordImages(record, first, page.FinalURL); len(images) > 0 {
			out["images"] = images
		}
	}
	if !hasItems(out["variants"]) && len(variants) > 0 {
		out["variants"] = productVariants(variants)
	}
	return out
}

func describesProduct(record map[string]any) bool {
	if firstText(record["platform"]) != "" || hasItems(record["variants"]) {
		return true
	}
	for _, k := range productRecordKeys {
		if v := record[k]; v != nil && v != "" {
			return true
		}
	}
	return false
}

func productVariants(variants []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, min(len(variants), maxProductVariants))
	for _, v := range variants[:min(len(variants), maxProductVariants)] {
		item := map[string]any{}
		for key, text := range map[string]string{
			"name": firstText(v["title"], v["name"]), "sku": firstText(v["sku"]),
			"currency":     firstText(v["currency"], v["priceCurrency"]),
			"availability": recordAvailability(firstValue(v["availability"], v["available"])),
		} {
			if text != "" {
				item[key] = text
			}
		}
		if price := recordPrice(v["price"]); price != nil {
			item["price"] = price
		}
		out = append(out, item)
	}
	return out
}

// variantsAvailability is the best availability of the variants: one that can be bought makes the product available.
func variantsAvailability(variants []map[string]any) string {
	best := ""
	rank := map[string]int{"InStock": 3, "PreOrder": 2, "BackOrder": 1}
	for _, v := range variants {
		a := recordAvailability(firstValue(v["availability"], v["available"]))
		if a != "" && (best == "" || rank[a] > rank[best]) {
			best = a
		}
	}
	return best
}

// recordAvailability returns the schema.org availability name for a value, or the value itself when it is unknown.
func recordAvailability(v any) string {
	text, isText := v.(string)
	if !isText {
		return normalizeRecordAvailabilityFmtGo(v)
	}
	text = reSchemaOrgPrefix.ReplaceAllString(strings.TrimSpace(text), "")
	if known := normalizeRecordAvailabilityFmtGo(text); known != "" {
		return known
	}
	return text
}

func recordPrice(v any) any {
	if text, ok := v.(string); ok {
		text = strings.TrimSpace(text)
		if rePlainDecimal.MatchString(text) {
			if n, err := strconv.ParseFloat(text, 64); err == nil && n > 0 {
				return n
			}
		}
		if text == "" {
			return nil
		}
		return text
	}
	if n, ok := jsonValueToFloat(v); ok && n > 0 && !math.IsInf(n, 0) && !math.IsNaN(n) {
		return v
	}
	return nil
}

func recordImages(record, firstVariant map[string]any, baseURL string) []string {
	candidates, _ := record["images"].([]any)
	if list, ok := record["images"].([]string); ok {
		for _, s := range list {
			candidates = append(candidates, s)
		}
	}
	candidates = append(append([]any(nil), candidates...), record["image"], firstVariant["image"])
	var out []string
	seen := map[string]bool{}
	for _, c := range candidates {
		if obj, ok := c.(map[string]any); ok {
			c = firstValue(obj["url"], obj["src"])
		}
		if u := SanitizeSchemaHTTPSURL(c, baseURL); u != "" && !seen[u] && len(out) < maxProductImages {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

func recordObjects(v any) []map[string]any {
	if list, ok := v.([]map[string]any); ok {
		return list
	}
	items, _ := v.([]any)
	var out []map[string]any
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && m != nil {
			out = append(out, m)
		}
	}
	return out
}

func hasItems(v any) bool {
	switch list := v.(type) {
	case []any:
		return len(list) > 0
	case []string:
		return len(list) > 0
	case []map[string]any:
		return len(list) > 0
	}
	return false
}

func firstText(values ...any) string {
	for _, v := range values {
		if s, ok := v.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	return ""
}

func firstValue(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

// EncodeRecordURLs escapes, in every web address inside v, the characters that can break out of a Markdown link.
// v itself is not changed.
func EncodeRecordURLs(v any) any { return encodeRecordURLs(v, 0) }

func encodeRecordURLs(v any, depth int) any {
	if depth > maxRecordNestedDepth {
		return v
	}
	switch x := v.(type) {
	case string:
		if trimmed := strings.TrimSpace(x); reRecordURLValue.MatchString(trimmed) {
			return PercentEncodeUnsafeRecordURLChars(trimmed)
		}
	case []string:
		out := make([]string, len(x))
		for i, s := range x {
			out[i], _ = encodeRecordURLs(s, depth+1).(string)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = encodeRecordURLs(item, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = encodeRecordURLs(item, depth+1)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i, item := range x {
			out[i], _ = encodeRecordURLs(item, depth+1).(map[string]any)
		}
		return out
	}
	return v
}
