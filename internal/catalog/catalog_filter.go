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
	matches := f.matcher()
	for _, rec := range records {
		page.TotalProducts++
		rec = decodeRecordAmpersands(rec)
		if !matches(rec) {
			continue
		}
		page.MatchedProducts++
		if page.MatchedProducts <= page.Offset || page.Returned >= page.Limit {
			continue
		}
		page.Returned++
		if run.Platform == "shopify" && run.Currency != "" {
			rec.Variants = slices.Clone(rec.Variants) // the stored run stays as it is
			rec = ApplyShopifyCurrencyBackfill([]CatalogRecord{rec}, run.Currency)[0]
		}
		if lean {
			page.Records = append(page.Records, ProjectLeanCatalogRecord(rec))
		} else {
			page.Records = append(page.Records, rec)
		}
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

// matcher returns the test that a product must pass. Text matches when it contains what was asked for, in any case.
func (f CatalogRecordFilter) matcher() func(CatalogRecord) bool {
	vendors, types, tags := lowered(f.Vendors), lowered(f.ProductTypes), lowered(f.Tags)
	query := strings.ToLower(strings.TrimSpace(f.Query))
	return func(r CatalogRecord) bool {
		return containsAny(vendors, deref(r.Vendor)) && containsAny(types, deref(r.ProductType)) && containsAny(tags, r.Tags...) &&
			(!f.AvailableOnly || slices.ContainsFunc(r.Variants, isAvailable)) &&
			((f.MinPrice == nil && f.MaxPrice == nil) || slices.ContainsFunc(r.Variants, f.isPriced)) &&
			(query == "" || strings.Contains(searchText(r), query))
	}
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

func searchText(r CatalogRecord) string {
	words := append([]string{r.Title, r.Handle, deref(r.Vendor), deref(r.ProductType)}, r.Tags...)
	for _, v := range r.Variants {
		words = append(words, deref(v.SKU), deref(v.Title))
	}
	return strings.ToLower(strings.Join(words, " "))
}
