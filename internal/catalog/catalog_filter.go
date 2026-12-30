package catalog

import (
	"slices"
	"strconv"
	"strings"
)

// CatalogRecordFilter chooses products of a stored run, and the page of them to show.
type CatalogRecordFilter struct {
	Offset        int      `json:"offset,omitempty"`
	Cursor        string   `json:"cursor,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	Vendors       []string `json:"vendors,omitempty"`
	ProductTypes  []string `json:"productTypes,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	AvailableOnly bool     `json:"availableOnly,omitempty"`
	MinPrice      *float64 `json:"minPrice,omitempty"`
	MaxPrice      *float64 `json:"maxPrice,omitempty"`
	Query         string   `json:"query,omitempty"`
	QueryFields   []string `json:"queryFields,omitempty"`
	// Fields is "lean" for a short form of each product. Empty means the form that the run was asked for.
	Fields string `json:"fields,omitempty"`
}

// RecordsPage is the part of a run's products that a caller asked to see.
type RecordsPage struct {
	TotalProducts   int   `json:"totalProducts"`
	MatchedProducts int   `json:"matchedProducts"`
	Offset          int   `json:"offset"`
	Limit           int   `json:"limit"`
	Returned        int   `json:"returned"`
	HasMore         bool  `json:"hasMore"`
	Records         []any `json:"records"`
}

// PageOf filters the products of a run. A run too large to read at once can be given in pieces, in order: before is then
// the page of the pieces so far, and the counts go on from there. Records holds only products of this piece.
func (f CatalogRecordFilter) PageOf(records []CatalogRecord, run CatalogStatusSummary, before *RecordsPage) RecordsPage {
	page := RecordsPage{Offset: f.offset(), Limit: f.limit()}
	if before != nil {
		page = *before
	}
	page.Records = []any{}
	lean := f.Fields == "lean" || (f.Fields == "" && run.Fields == "lean")
	query := strings.ToLower(strings.TrimSpace(f.Query))
	allowedFields := normalizedQueryFields(f.QueryFields)
	matchesNonQuery := f.nonQueryMatcher()

	project := func(rec CatalogRecord) any {
		if run.Platform == "shopify" && run.Currency != "" {
			rec.Variants = slices.Clone(rec.Variants) // the stored run stays as it is
			rec = ApplyShopifyCurrencyBackfill([]CatalogRecord{rec}, run.Currency)[0]
		}
		if lean {
			return ProjectLeanCatalogRecord(rec)
		}
		return rec
	}

	// Single-pass ranking when query is active and all records are evaluated together (before == nil):
	// rank primary visible field matches (title, handle, sku, productType, vendor) ahead of tag/variantTitle-only matches.
	if query != "" && before == nil {
		var primary, secondary []CatalogRecord
		for _, rec := range records {
			page.TotalProducts++
			rec = decodeRecordAmpersands(rec)
			if !matchesNonQuery(rec) {
				continue
			}
			hits := matchedQueryFields(rec, query, allowedFields)
			if len(hits) == 0 {
				continue
			}
			rec.MatchedIn = hits
			if hasPrimaryQueryMatch(hits) {
				primary = append(primary, rec)
			} else {
				secondary = append(secondary, rec)
			}
		}
		ranked := append(primary, secondary...)
		page.MatchedProducts = len(ranked)
		for idx := page.Offset; idx < len(ranked) && page.Returned < page.Limit; idx++ {
			page.Returned++
			page.Records = append(page.Records, project(ranked[idx]))
		}
		page.HasMore = page.Offset+page.Returned < page.MatchedProducts
		return page
	}

	for _, rec := range records {
		page.TotalProducts++
		rec = decodeRecordAmpersands(rec)
		if !matchesNonQuery(rec) {
			continue
		}
		if query != "" {
			hits := matchedQueryFields(rec, query, allowedFields)
			if len(hits) == 0 {
				continue
			}
			rec.MatchedIn = hits
		}
		page.MatchedProducts++
		if page.MatchedProducts <= page.Offset || page.Returned >= page.Limit {
			continue
		}
		page.Returned++
		page.Records = append(page.Records, project(rec))
	}
	page.HasMore = page.Offset+page.Returned < page.MatchedProducts
	return page
}

func (f CatalogRecordFilter) offset() int {
	if f.Offset <= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(f.Cursor)); err == nil {
			return max(n, 0)
		}
	}
	return max(f.Offset, 0)
}

func (f CatalogRecordFilter) limit() int {
	if f.Limit <= 0 {
		return 50
	}
	return min(f.Limit, 250)
}

// nonQueryMatcher returns the non-query predicates that a product must pass.
func (f CatalogRecordFilter) nonQueryMatcher() func(CatalogRecord) bool {
	vendors, types, tags := lowered(f.Vendors), lowered(f.ProductTypes), lowered(f.Tags)
	hasPrice := f.MinPrice != nil || f.MaxPrice != nil
	return func(r CatalogRecord) bool {
		if !containsAny(vendors, deref(r.Vendor)) || !containsAny(types, deref(r.ProductType)) || !containsAny(tags, r.Tags...) {
			return false
		}
		if f.AvailableOnly || hasPrice {
			return slices.ContainsFunc(r.Variants, func(v CatalogVariantRecord) bool {
				return (!f.AvailableOnly || isAvailable(v)) && (!hasPrice || f.isPriced(v))
			})
		}
		return true
	}
}

func normalizedQueryFields(fields []string) map[string]bool {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]bool, len(fields))
	hasNonEmpty := false
	for _, raw := range fields {
		for _, f := range strings.Split(raw, ",") {
			tok := strings.ToLower(strings.TrimSpace(f))
			if tok == "" {
				continue
			}
			hasNonEmpty = true
			switch tok {
			case "title":
				out["title"] = true
			case "handle":
				out["handle"] = true
			case "sku":
				out["sku"] = true
			case "producttype", "product_type", "type":
				out["productType"] = true
			case "vendor":
				out["vendor"] = true
			case "varianttitle", "variant_title", "variant":
				out["variantTitle"] = true
			case "tags", "tag":
				out["tags"] = true
			}
		}
	}
	if !hasNonEmpty {
		return nil
	}
	return out
}

func matchedQueryFields(r CatalogRecord, query string, allowed map[string]bool) []string {
	want := func(name string) bool { return allowed == nil || allowed[name] }
	var hits []string
	if want("title") && strings.Contains(strings.ToLower(r.Title), query) {
		hits = append(hits, "title")
	}
	if want("handle") && strings.Contains(strings.ToLower(r.Handle), query) {
		hits = append(hits, "handle")
	}
	if want("sku") && slices.ContainsFunc(r.Variants, func(v CatalogVariantRecord) bool {
		return strings.Contains(strings.ToLower(deref(v.SKU)), query)
	}) {
		hits = append(hits, "sku")
	}
	if want("productType") && strings.Contains(strings.ToLower(deref(r.ProductType)), query) {
		hits = append(hits, "productType")
	}
	if want("vendor") && strings.Contains(strings.ToLower(deref(r.Vendor)), query) {
		hits = append(hits, "vendor")
	}
	if want("variantTitle") && slices.ContainsFunc(r.Variants, func(v CatalogVariantRecord) bool {
		return strings.Contains(strings.ToLower(deref(v.Title)), query)
	}) {
		hits = append(hits, "variantTitle")
	}
	if want("tags") && slices.ContainsFunc(r.Tags, func(t string) bool {
		return strings.Contains(strings.ToLower(t), query)
	}) {
		hits = append(hits, "tags")
	}
	return hits
}

func hasPrimaryQueryMatch(hits []string) bool {
	for _, h := range hits {
		switch h {
		case "title", "handle", "sku", "productType", "vendor":
			return true
		}
	}
	return false
}

func lowered(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// containsAny reports whether one of the texts contains one of the wanted words. No wanted words means no condition.
func containsAny(wanted []string, texts ...string) bool {
	return len(wanted) == 0 || slices.ContainsFunc(texts, func(text string) bool {
		text = strings.ToLower(text)
		return slices.ContainsFunc(wanted, func(w string) bool { return strings.Contains(text, w) })
	})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func isAvailable(v CatalogVariantRecord) bool { return v.Available != nil && *v.Available }

func (f CatalogRecordFilter) isPriced(v CatalogVariantRecord) bool {
	return v.Price != nil && (f.MinPrice == nil || *v.Price >= *f.MinPrice) && (f.MaxPrice == nil || *v.Price <= *f.MaxPrice)
}
