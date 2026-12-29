package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

const (
	testShop  = "https://shop.example.com"
	testMug   = `{"products":[{"id":1,"title":"Mug","handle":"mug","variants":[{"id":11,"title":"Default","price":"9.00","available":true}]}]}`
	testPage1 = testShop + "/products.json?limit=250&page=1"
	testPage2 = testShop + "/products.json?limit=250&page=2"
	testEnd   = `{"products":[]}`
)

func runTestCatalog(t *testing.T, site mapTestSite, payload map[string]any) (map[string]any, *RouteHandler, []string) {
	t.Helper()
	var calls [][]crawl.Request
	h := site.handler(t, &calls)
	if payload["url"] == nil {
		payload["url"] = testShop
	}
	out, _ := h.ExecuteCatalog(context.Background(), payload, http.Header{}, AuthPrincipal{Kind: "owner_token", Role: "owner"})
	var asked []string
	for _, reqs := range calls {
		for _, r := range reqs {
			asked = append(asked, strings.TrimPrefix(r.URL, testShop))
		}
	}
	return out, h, asked
}

func TestCatalogFindsCurrencyAndAgentEndpoint(t *testing.T) {
	out, h, _ := runTestCatalog(t, mapTestSite{
		testPage1:                {Body: testMug},
		testPage2:                {Body: testEnd},
		testShop + "/cart.js":    {Body: `{"currency":"CAD"}`},
		testShop + "/robots.txt": {Body: "# Agents: /api/ucp/mcp\nUser-agent: *\nAllow: /\n"},
	}, map[string]any{})
	if out["status"] != "complete" || out["currency"] != "CAD" || out["ok"] != true {
		t.Fatalf("%v", out)
	}
	if ucp, _ := out["ucp"].(map[string]any); ucp["endpoint"] != testShop+"/api/ucp/mcp" {
		t.Errorf("ucp %v", out["ucp"])
	}
	got, _ := h.ExecuteCatalog(context.Background(), map[string]any{"catalogId": out["catalogId"], "fields": "lean"}, http.Header{}, AuthPrincipal{Kind: "owner_token", Role: "owner"})
	recs, _ := got["records"].([]any)
	if len(recs) != 1 || recs[0].(map[string]any)["currency"] != "CAD" {
		t.Errorf("records %v", got)
	}
	if got, _ := h.ExecuteCatalog(context.Background(), map[string]any{"catalogId": out["catalogId"]}, http.Header{}, AuthPrincipal{Kind: "owner_token", Role: "owner"}); got["products"] != 1.0 || got["records"] != nil {
		t.Errorf("status %v", got)
	}
}

func TestCatalogStopsWhenRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		page           crawl.Result
		status, reason string
		blocked        bool
	}{
		"robots":    {crawl.Result{Status: 403, Outcome: "robots_disallowed", Problem: "robots.txt disallows this URL"}, "partial", "robots_disallowed", true},
		"challenge": {crawl.Result{Status: 403, Outcome: classify.OutcomeChallenge}, "challenged", "challenge", true},
		"too large": {crawl.Result{Outcome: classify.OutcomeTooLarge, Status: 200}, "partial", "page_too_large", false},
		"error":     {crawl.Result{Status: 500, Outcome: classify.OutcomeError}, "partial", "http_500", false},
		"long wait": {crawl.Result{Status: 429, Outcome: "rate_limited", RetryAfter: "290"}, "partial", "sleep_budget_exceeded", false},
	} {
		out, _, asked := runTestCatalog(t, mapTestSite{testPage1: tc.page}, map[string]any{})
		if out["status"] != tc.status || out["reason"] != tc.reason || (out["blocked"] != nil) != tc.blocked || out["ok"] != false {
			t.Errorf("%s: %v", name, out)
		}
		if len(asked) != 1 {
			t.Errorf("%s: asked for %v", name, asked)
		}
	}
}

func TestCatalogWaitsThenTriesAgain(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	asked := 0
	h.deps.DispatchFetch = func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		res := crawl.Result{Status: 404, Outcome: classify.OutcomeSkip}
		switch call.Requests[0].URL {
		case testPage2:
			res = crawl.Result{Status: 200, Outcome: classify.OutcomeOK, Body: testEnd}
		case testPage1:
			if asked++; asked == 1 {
				res = crawl.Result{Status: 429, Outcome: "rate_limited", RetryAfter: "1"}
			} else {
				res = crawl.Result{Status: 200, Outcome: classify.OutcomeOK, Body: testMug}
			}
		}
		return crawl.FetchReply{Results: []crawl.Result{res}}, "", 200, nil
	}
	owner := AuthPrincipal{Kind: "owner_token", Role: "owner"}
	out, status := h.ExecuteCatalog(context.Background(), map[string]any{"url": testShop, "sync": false}, http.Header{}, owner)
	if status != http.StatusAccepted || out["status"] != "running" {
		t.Fatalf("%d %v", status, out)
	}
	seen := map[any]bool{}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		got, _ := h.ExecuteCatalog(context.Background(), map[string]any{"catalogId": out["catalogId"]}, http.Header{}, owner)
		if seen[got["status"]] = true; got["status"] == "complete" {
			break
		}
	}
	if !seen["cooling_down"] || !seen["complete"] || asked != 2 {
		t.Errorf("saw %v after %d requests", seen, asked)
	}
}

func TestCatalogStopsAtItsDeadline(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{testPage1: {Body: testMug}}.handler(t, &calls)
	ctx, cancel := context.WithTimeout(context.Background(), catalogFinishTime)
	defer cancel()
	out, status := h.ExecuteCatalog(ctx, map[string]any{"url": testShop}, http.Header{}, AuthPrincipal{Kind: "owner_token", Role: "owner"})
	if status != http.StatusServiceUnavailable || out["status"] != "partial" || out["reason"] != "time_budget_exceeded" || out["truncated"] != true {
		t.Errorf("%d %v", status, out)
	}
}

func TestRelayedCatalogIsHandedOver(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{testPage1: {Body: testMug}, testPage2: {Body: testEnd}}.handler(t, &calls)
	var products string
	var hashes catalog.SnapshotHashBundle
	ctx := WithRelayCaller(context.Background(), RelayCaller{KeepCatalog: func(p string, b catalog.SnapshotHashBundle) { products, hashes = p, b }})
	owner := AuthPrincipal{Kind: "owner_token", Role: "owner"}
	out, _ := h.ExecuteCatalog(ctx, map[string]any{"url": testShop, "sync": false}, http.Header{}, owner)
	if out["status"] != "complete" || strings.Count(products, "\n") != 1 || len(hashes.Products) != 1 || len(hashes.Variants) != 1 {
		t.Errorf("%v %q %v", out, products, hashes)
	}
	if _, status := h.catalogStatus(strField(out["catalogId"]), owner); status != http.StatusNotFound {
		t.Errorf("the node kept a run of the other hub: %d", status)
	}
}

func TestCatalogReportsRateLimitedWhenCooldownExceedsDeadline(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		testPage1: {Status: 429, Outcome: "rate_limited", RetryAfter: "60"},
	}.handler(t, &calls)
	ctx, cancel := context.WithTimeout(context.Background(), catalogFinishTime+5*time.Second)
	defer cancel()
	out, _ := h.ExecuteCatalog(ctx, map[string]any{"url": testShop}, http.Header{}, AuthPrincipal{Kind: "owner_token", Role: "owner"})
	if out["status"] != "partial" || out["reason"] != "rate_limited" || out["truncated"] != true || out["ok"] != false {
		t.Fatalf("expected partial rate_limited when cooldown exceeds deadline, got %v", out)
	}
}

func TestCatalogPartialRunDoesNotTriggerShrinkWarning(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	owner := AuthPrincipal{Kind: "owner_token", Role: "owner"}

	// Seed a prior completed run with 50 products.
	seedRecords := make([]catalog.CatalogRecord, 50)
	for i := range seedRecords {
		seedRecords[i] = catalog.CatalogRecord{Platform: "shopify", Origin: testShop, ProductID: "p", Title: "Item"}
	}
	seedHashes := catalog.BuildSnapshotHashBundle(seedRecords)
	h.catSt.remember(storedCatalogRun{
		UserID: owner.EffectiveOwnerID(),
		Summary: catalog.CatalogStatusSummary{
			OK:       true,
			Status:   catalog.StatusComplete,
			Platform: "shopify",
			Origin:   testShop,
			Products: 50,
		},
		Hashes:  &seedHashes,
		Records: seedRecords,
	})

	// A partial/aborted run (HTTP 500 on page 2 after 1 product on page 1) must NOT set warning="shrink".
	h.deps.DispatchFetch = func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		res := crawl.Result{Status: 404, Outcome: classify.OutcomeSkip}
		switch call.Requests[0].URL {
		case testPage1:
			res = crawl.Result{Status: 200, Outcome: classify.OutcomeOK, Body: testMug}
		case testPage2:
			res = crawl.Result{Status: 500, Outcome: classify.OutcomeError}
		}
		return crawl.FetchReply{Results: []crawl.Result{res}}, "", 200, nil
	}
	partialOut, _ := h.ExecuteCatalog(context.Background(), map[string]any{"url": testShop}, http.Header{}, owner)
	if partialOut["status"] != "partial" {
		t.Fatalf("expected partial status, got %v", partialOut)
	}
	if partialOut["warning"] != nil || partialOut["previousProducts"] != nil {
		t.Fatalf("partial catalog run must not trigger shrink warning, got %v", partialOut)
	}

	// A completed run that genuinely shrinks from 50 -> 1 product MUST still set warning="shrink".
	h.deps.DispatchFetch = func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		res := crawl.Result{Status: 404, Outcome: classify.OutcomeSkip}
		switch call.Requests[0].URL {
		case testPage1:
			res = crawl.Result{Status: 200, Outcome: classify.OutcomeOK, Body: testMug}
		case testPage2:
			res = crawl.Result{Status: 200, Outcome: classify.OutcomeOK, Body: testEnd}
		}
		return crawl.FetchReply{Results: []crawl.Result{res}}, "", 200, nil
	}
	completeOut, _ := h.ExecuteCatalog(context.Background(), map[string]any{"url": testShop}, http.Header{}, owner)
	if completeOut["status"] != "complete" || completeOut["warning"] != "shrink" || completeOut["previousProducts"] != float64(50) {
		t.Fatalf("completed shrunken catalog run must emit warning=shrink and previousProducts=50, got %v", completeOut)
	}
}
