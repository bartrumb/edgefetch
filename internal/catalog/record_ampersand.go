package catalog

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// decodeRecordAmpersands returns r with the `&amp;` that SanitizeCommerceField writes for Markdown turned back into `&`.
// Slices are copied only when a value changes; the stored record and its snapshot hash stay as they are.
func decodeRecordAmpersands(r CatalogRecord) CatalogRecord {
	ptr := func(p *string) *string {
		if p == nil || !strings.Contains(*p, "&amp;") {
			return p
		}
		v := dsl.DecodeRecordAmpersand(*p)
		return &v
	}
	list := func(in []string) []string {
		for i, s := range in {
			if strings.Contains(s, "&amp;") {
				out := append([]string(nil), in...)
				for j := i; j < len(out); j++ {
					out[j] = dsl.DecodeRecordAmpersand(out[j])
				}
				return out
			}
		}
		return in
	}
	r.Title = dsl.DecodeRecordAmpersand(r.Title)
	r.Vendor, r.ProductType, r.DescriptionText = ptr(r.Vendor), ptr(r.ProductType), ptr(r.DescriptionText)
	r.Tags = list(r.Tags)
	if len(r.Options) > 0 {
		opts := append([]CatalogOption(nil), r.Options...)
		for i := range opts {
			opts[i].Name = dsl.DecodeRecordAmpersand(opts[i].Name)
			opts[i].Values = list(opts[i].Values)
		}
		r.Options = opts
	}
	if len(r.Variants) > 0 {
		vars := append([]CatalogVariantRecord(nil), r.Variants...)
		for i := range vars {
			vars[i].SKU, vars[i].Title = ptr(vars[i].SKU), ptr(vars[i].Title)
			vars[i].Options = list(vars[i].Options)
		}
		r.Variants = vars
	}
	return r
}
