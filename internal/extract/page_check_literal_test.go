package extract

import "testing"

// The page checks name literal hosts and paths. An unescaped dot matched other text and kept the check off the linear
// literal scan, so every page of every site paid for a full regex pass.
func TestHelpCenterPageCheckDotsAreLiteral(t *testing.T) {
	page := func(marker string) string {
		return `<html><head><title>Trail Jacket</title><script src="/` + marker + `/app.js"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail Jacket","sku":"TJ-100","offers":{"@type":"Offer","price":"89.00","priceCurrency":"USD"}}</script></head><body><main><h1>Trail Jacket</h1><p>A light jacket for wet days.</p></main></body></html>`
	}
	const u = "https://store.example.com/p/TJ-100.html"
	if got := ApplyAdapterDSLV2HTML("sfcc-demandware", page("demandware.static"), u); got == nil {
		t.Error("a page with demandware.static is no longer read")
	}
	for _, marker := range []string{"demandwareXstatic", "dwXac"} {
		if got := ApplyAdapterDSLV2HTML("sfcc-demandware", page(marker), u); got != nil {
			t.Errorf("%q passes the page check:\n%s", marker, got.Markdown)
		}
	}
}
