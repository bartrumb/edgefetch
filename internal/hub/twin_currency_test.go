package hub

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// The Go hub formats a Shopify product twin in the currency the node reported for that response, and pins the market
// the page URL asked for, as the Worker hub does.
func TestResolvePreFetchTwinShopifyResponseCurrency(t *testing.T) {
	const body = `{"product":{"id":1,"title":"Board","handle":"board","vendor":"V","product_type":"T","variants":[{"id":11,"title":"Default Title","price":"1764.00","available":true}]}}`
	var sent string
	fetch := func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		sent = call.Requests[0].URL
		return crawl.FetchReply{Results: []crawl.Result{{
			URL: sent, FinalURL: sent, Status: 200, Outcome: classify.OutcomeOK, Body: body,
			ResponseHeaders: map[string]string{crawl.CartCurrencyHeader: "CAD", "content-type": "application/json"},
		}}}, "fake", nil
	}
	allow := func(*url.URL) error { return nil }
	doc, ok := ResolvePreFetchTwin(context.Background(), "https://shop.example.com/products/board.json?country=ca", allow, fetch, nil)
	if !ok || doc == nil {
		t.Fatalf("twin not served: %+v", doc)
	}
	if sent != "https://shop.example.com/products/board.json?country=CA" {
		t.Fatalf("fetched %q", sent)
	}
	if !strings.Contains(doc.Markdown, "CAD 1764.00") || strings.Contains(doc.Markdown, "$1764.00") {
		t.Fatalf("markdown not priced in CAD:\n%s", doc.Markdown)
	}
}
