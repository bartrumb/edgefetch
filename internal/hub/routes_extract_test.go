package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestExtractReturnsRankedPassagesLikeTheHub(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	pages := map[string]string{
		"https://ex.com/pricing": `<html><head><title>Pricing</title></head><body><main><h1>Pricing</h1><p>Plans start at ten dollars a month.</p><h2>Refunds</h2><p>Refunds within thirty days.</p></main></body></html>`,
		"https://ex.com/about":   `<html><head><title>About</title></head><body><main><h1>About</h1><p>We make widgets.</p></main></body></html>`,
	}
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		if body, ok := pages[rq.URL]; ok {
			return crawl.Result{FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: body}
		}
		return crawl.Result{FinalURL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound, Problem: "HTTP 404"}
	}

	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/extract", map[string]any{
		"urls": []string{"https://ex.com/pricing", "https://ex.com/about", "https://ex.com/gone"}, "query": "refund days", "chunksPerSource": 1,
	}, nil, nil)
	if rec.Code != http.StatusOK || body["ok"] != true || body["query"] != "refund days" {
		t.Fatalf("extract: %d %v", rec.Code, body)
	}
	results := body["results"].([]any)
	failed := body["failedResults"].([]any)
	if len(results) != 2 || len(failed) != 1 {
		t.Fatalf("want 2 results and 1 failure, got %d and %d: %v", len(results), len(failed), body)
	}
	pricing := results[0].(map[string]any)
	chunks := pricing["chunks"].([]any)
	if len(chunks) != 1 || !strings.Contains(chunks[0].(map[string]any)["text"].(string), "Refunds within thirty days") {
		t.Fatalf("best passage should be the refunds section: %v", pricing)
	}
	// Terms match whole tokens with no stemming, like the hub: "days" matches, "refund" does not match "Refunds".
	if pricing["matchedQueryTerms"] != float64(1) || pricing["score"].(float64) <= 0 || pricing["title"] != "Pricing" {
		t.Errorf("pricing result fields: %v", pricing)
	}
	about := results[1].(map[string]any)
	if about["noRelevantMatch"] != true || about["matchedQueryTerms"] != float64(0) || len(about["chunks"].([]any)) != 0 {
		t.Errorf("a page with no query terms reports noRelevantMatch: %v", about)
	}
	if f := failed[0].(map[string]any); f["url"] != "https://ex.com/gone" || f["status"] != float64(404) {
		t.Errorf("failed page: %v", f)
	}

	// Without a query: the first passages, each scored 1.
	_, noQuery := doJSONReq(t, rte.handler, "POST", "/v1/extract", map[string]any{"urls": []string{"https://ex.com/pricing"}}, nil, nil)
	first := noQuery["results"].([]any)[0].(map[string]any)
	if _, has := noQuery["query"]; has || first["chunks"].([]any)[0].(map[string]any)["score"] != float64(1) {
		t.Errorf("no-query extract: %v", noQuery)
	}

	// 1..20 URLs.
	tooMany := make([]string, 21)
	for i := range tooMany {
		tooMany[i] = "https://ex.com/pricing"
	}
	rec400, b400 := doJSONReq(t, rte.handler, "POST", "/v1/extract", map[string]any{"urls": tooMany}, nil, nil)
	if rec400.Code != http.StatusBadRequest || b400["error"] != "invalid_urls" {
		t.Errorf("21 URLs: %d %v", rec400.Code, b400)
	}
}
