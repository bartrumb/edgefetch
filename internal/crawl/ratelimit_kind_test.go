package crawl

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// TestNodeFeedAndJSON429ReportRateLimited reproduces the production-trace bug where a worker node fetching a Shopify
// `/products.json` feed (`kind: feed` or `kind: json`) got a plain HTTP 429 and reported `outcome: "error"`. The node
// must report `rate_limited` (with Retry-After carried through) and leave the remaining same-host URLs `not_tried`.
func TestNodeFeedAndJSON429ReportRateLimited(t *testing.T) {
	var hits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "120") // > 30s: no inline retry, the node reports the 429 straight away
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errors":"Too Many Requests"}`))
	}))

	for _, kind := range []classify.Kind{classify.KindFeed, classify.KindJSON} {
		hits.Store(0)
		host := "store-" + string(kind) + ".test"
		res := c.Run(context.Background(), []Request{
			{ID: "a", URL: "http://" + host + "/products.json?limit=250&page=1", Kind: kind},
			{ID: "b", URL: "http://" + host + "/products.json?limit=250&page=2", Kind: kind},
		}, Options{PauseMs: 1})
		if len(res) != 2 {
			t.Fatalf("%s: expected 2 results, got %d", kind, len(res))
		}
		if res[0].Status != http.StatusTooManyRequests || res[0].Outcome != classify.OutcomeRateLimited {
			t.Fatalf("%s: expected 429 -> rate_limited, got status=%d outcome=%q problem=%q", kind, res[0].Status, res[0].Outcome, res[0].Problem)
		}
		if res[0].RetryAfterMs != 120_000 {
			t.Fatalf("%s: expected RetryAfterMs=120000, got %d", kind, res[0].RetryAfterMs)
		}
		if res[1].Outcome != classify.OutcomeNotTried || hits.Load() != 1 {
			t.Fatalf("%s: expected rate_limited to halt the host (hits=%d, second=%+v)", kind, hits.Load(), res[1])
		}
	}
}
