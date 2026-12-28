package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestShopifyHostCacheTTLAndEviction(t *testing.T) {
	c := &shopifyHostCache{
		entries: make(map[string]learnedShopifyHostEntry),
		max:     2,
		ttl:     time.Hour,
	}
	base := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	c.remember("www.shop-a.example", base)
	if pref, ok := c.preferredHost("shop-a.example", base.Add(30*time.Minute)); !ok || pref != "www.shop-a.example" {
		t.Fatalf("preferredHost(shop-a)=%q,%v want www.shop-a.example,true", pref, ok)
	}
	if _, ok := c.preferredHost("shop-a.example", base.Add(time.Hour)); ok {
		t.Fatal("expected expired host entry to be evicted")
	}

	c.remember("shop-b.example", base)
	c.remember("shop-c.example", base.Add(time.Minute))
	c.remember("shop-d.example", base.Add(2*time.Minute))
	if _, ok := c.preferredHost("shop-b.example", base.Add(3*time.Minute)); ok {
		t.Fatal("expected oldest entry shop-b.example to be evicted at capacity")
	}
	if _, ok := c.preferredHost("shop-d.example", base.Add(3*time.Minute)); !ok {
		t.Fatal("expected newest entry shop-d.example to remain cached")
	}

	// Shared-hosting and *.myshopify.com hosts are ignored.
	c.remember("acme.myshopify.com", base)
	c.remember("shop.github.io", base)
	if _, ok := c.preferredHost("acme.myshopify.com", base); ok {
		t.Fatal("myshopify.com subdomain must not be stored in custom-domain cache")
	}
	if _, ok := c.preferredHost("shop.github.io", base); ok {
		t.Fatal("shared-hosting suffix must not be stored in custom-domain cache")
	}
}

func TestLearnedCustomDomainShopifyTwinSkipsHTMLAndStopsOn429(t *testing.T) {
	var seen []string
	rateLimitNext := false

	const (
		coldHTML = `<!doctype html><html><head><title>First Jacket — Custom Shop</title></head><body><h1>First Jacket</h1><p>Warm wool coat.</p></body></html>`
		firstJS  = `{"id":101,"title":"First Jacket","handle":"first","vendor":"Custom Shop","type":"Coats","price":19900,"available":true,"variants":[{"id":1011,"title":"M","sku":"CS-101-M","price":19900,"available":true}],"description":"<p>Warm wool coat.</p>"}`
		secondJS = `{"id":202,"title":"Second Parka","handle":"second","vendor":"Custom Shop","type":"Coats","price":24900,"compare_at_price":29900,"available":true,"variants":[{"id":2021,"title":"L","sku":"CS-202-L","price":24900,"compare_at_price":29900,"available":true},{"id":2022,"title":"XL","sku":"CS-202-XL","price":24900,"available":false}],"description":"<p>Insulated winter parka.</p>"}`
	)

	h := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			req := call.Requests[0]
			seen = append(seen, req.URL)
			if rateLimitNext {
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: req.ID, URL: req.URL, FinalURL: req.URL, Kind: req.Kind,
					Status: http.StatusTooManyRequests, Outcome: classify.OutcomeRateLimited,
					Problem: "HTTP 429 Too Many Requests", RetryAfter: "60",
				}}}, "agent:warm-node", http.StatusOK, nil
			}
			switch req.URL {
			case "https://www.customshop.example/products/first":
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: req.ID, URL: req.URL, FinalURL: "https://customshop.example/products/first",
					Kind: req.Kind, Status: http.StatusOK, Outcome: classify.OutcomeOK,
					ContentType:     "text/html; charset=utf-8",
					ResponseHeaders: map[string]string{"X-ShopId": "987654321"},
					Body:            coldHTML,
				}}}, "agent:warm-node", http.StatusOK, nil
			case "https://customshop.example/products/first.json":
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: req.ID, URL: req.URL, FinalURL: req.URL, Kind: req.Kind,
					Status: http.StatusNotFound, Outcome: classify.OutcomeError,
				}}}, "agent:warm-node", http.StatusOK, nil
			case "https://customshop.example/products/first.js":
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: req.ID, URL: req.URL, FinalURL: req.URL, Kind: req.Kind,
					Status: http.StatusOK, Outcome: classify.OutcomeOK,
					ContentType: "application/json", Body: firstJS,
				}}}, "agent:warm-node", http.StatusOK, nil
			case "https://customshop.example/products/second.js":
				if req.MinIntervalMs != 2000 {
					t.Errorf("learned Shopify twin MinIntervalMs=%d, want 2000", req.MinIntervalMs)
				}
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: req.ID, URL: req.URL, FinalURL: req.URL, Kind: req.Kind,
					Status: http.StatusOK, Outcome: classify.OutcomeOK,
					ContentType: "application/json", Body: secondJS,
				}}}, "agent:warm-node", http.StatusOK, nil
			default:
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: req.ID, URL: req.URL, FinalURL: req.URL, Kind: req.Kind,
					Status: http.StatusNotFound, Outcome: classify.OutcomeError,
				}}}, "agent:warm-node", http.StatusOK, nil
			}
		},
	})

	// 1. Cold scrape learns customshop.example -> preferredHost="customshop.example" from X-ShopId header.
	out1, _, status1 := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://www.customshop.example/products/first"}, http.Header{}, "")
	if status1 != http.StatusOK || out1["ok"] != true {
		t.Fatalf("cold scrape failed: status=%d out=%+v", status1, out1)
	}
	if pref, ok := h.learnedShopifyPreferredHost("https://www.customshop.example/products/second"); !ok || pref != "customshop.example" {
		t.Fatalf("expected learned preferredHost=customshop.example, got %q,%v", pref, ok)
	}

	// 2. Warm scrape on www. resolves directly to https://customshop.example/products/second.js in 1 single request.
	seen = nil
	out2, _, status2 := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://www.customshop.example/products/second"}, http.Header{}, "")
	if status2 != http.StatusOK || out2["ok"] != true {
		t.Fatalf("warm scrape failed: status=%d out=%+v", status2, out2)
	}
	if len(seen) != 1 || seen[0] != "https://customshop.example/products/second.js" {
		t.Fatalf("expected exactly 1 learned twin request (zero HTML/md/llms probes), got %v", seen)
	}
	if out2["sourceUsed"] != "adapter_twin" || out2["extractorId"] != "shopify" {
		t.Fatalf("expected adapter_twin/shopify, got sourceUsed=%v extractorId=%v", out2["sourceUsed"], out2["extractorId"])
	}
	md2 := fmt.Sprint(out2["markdown"])
	if !strings.Contains(md2, "CS-202-L") || !strings.Contains(md2, "$249.00") || !strings.Contains(md2, "Out of Stock") {
		t.Fatalf("warm twin markdown missing expected product details: %s", md2)
	}

	// 3. Warm scrape receiving HTTP 429 stops immediately without trying .json fallback or HTML.
	seen = nil
	rateLimitNext = true
	out3, _, status3 := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://www.customshop.example/products/third"}, http.Header{}, "")
	if status3 != http.StatusTooManyRequests || out3["ok"] != false || out3["outcome"] != string(classify.OutcomeRateLimited) {
		t.Fatalf("expected final 429 rate_limited without fallback, got status=%d out=%+v", status3, out3)
	}
	if len(seen) != 1 || seen[0] != "https://customshop.example/products/third.js" {
		t.Fatalf("429 must stop after 1 request (no .json or HTML retry), got %v", seen)
	}
}
