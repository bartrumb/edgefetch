package hub

import (
	"slices"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// A page that was cut off must not read as an empty last page, because the catalog would then look complete.
func TestCatalogStopsAtACutPage(t *testing.T) {
	for name, page := range map[string]crawl.Result{
		"left out": {Status: 200, Outcome: "ok", BodyOmitted: true},
		"cut":      {Status: 200, Outcome: "ok", Body: `{"products":[`, Truncated: true},
	} {
		out, _, asked := runTestCatalog(t, mapTestSite{testPage1: {Body: testMug}, testPage2: page}, map[string]any{"maxPages": 5.0})
		if out["status"] != "partial" || out["reason"] != "page_too_large" || out["truncated"] != true || out["ok"] != false || out["products"] != 1.0 {
			t.Errorf("%s: %v", name, out)
		}
		if n := slices.Index(asked, "/products.json?limit=250&page=3"); n >= 0 {
			t.Errorf("%s: read on after the cut page: %v", name, asked)
		}
	}
}

// A bot wall sent with status 200 ends the run. The other shop software is not tried on the same site.
func TestCatalogStopsAtABotWall(t *testing.T) {
	for name, page := range map[string]crawl.Result{
		"Kasada": {
			Status: 200, Outcome: "ok", ResponseHeaders: map[string]string{"Content-Type": "text/html", "X-Kpsdk-Ct": "02abc"},
			Body: `<!doctype html><html><body><script src="/149e9513/ips.js"></script></body></html>`,
		},
		"Imperva": {
			Status: 200, Outcome: "ok", ResponseHeaders: map[string]string{"Content-Type": "text/html"},
			Body: `<!doctype html><html><body><iframe src="/_Incapsula_Resource?SWJIYLWA=1"></iframe></body></html>`,
		},
	} {
		out, _, asked := runTestCatalog(t, mapTestSite{testPage1: page}, map[string]any{})
		if out["status"] != "challenged" || out["platform"] != "shopify" || len(asked) != 1 {
			t.Errorf("%s: %v after %v", name, out, asked)
		}
	}
}
