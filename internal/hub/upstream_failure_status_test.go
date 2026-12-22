package hub

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestExecuteCompanyFailsWhenAllExternalSourcesFail(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	h.pubCli = &http.Client{Transport: &fakeAPIs{}}

	out, status := h.ExecuteCompany(
		context.Background(),
		map[string]any{"name": "GhostCorp", "domain": "ghostcorp.example.com", "includeHiring": false},
		http.Header{},
		"owner",
	)
	if status != http.StatusBadGateway || out["ok"] != false || out["error"] != "company_sources_unavailable" {
		t.Fatalf("want 502 ok=false company_sources_unavailable, got status=%d out=%+v", status, out)
	}
}

func TestExecuteCrawlSyncFailsWhenZeroPagesRead(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://down.example.com/": {Status: 503, Outcome: classify.OutcomeError, Problem: "upstream_503"},
	}.handler(t, &calls)

	out, status := h.ExecuteCrawl(
		context.Background(),
		map[string]any{"url": "https://down.example.com/", "sitemap": "skip", "sync": true, "limit": float64(1)},
		http.Header{},
		"owner",
		"",
	)
	if status != http.StatusBadGateway && status != http.StatusServiceUnavailable {
		t.Fatalf("sync failed crawl: want 502/503, got status=%d out=%+v", status, out)
	}
	if out["ok"] != false || out["error"] != "crawl_failed" || out["status"] != jobFailed {
		t.Fatalf("sync failed crawl body: want ok=false error=crawl_failed status=failed, got %+v", out)
	}

	mcpOut, mcpStatus := h.crawlForMCP(
		context.Background(),
		map[string]any{"url": "https://down.example.com/", "sitemap": "skip", "limit": float64(1)},
		http.Header{},
		"owner",
	)
	if mcpStatus != http.StatusBadGateway && mcpStatus != http.StatusServiceUnavailable {
		t.Fatalf("mcp fast-path failed crawl: want 502/503, got status=%d out=%+v", mcpStatus, mcpOut)
	}
	if mcpOut["ok"] != false || mcpOut["error"] != "crawl_failed" {
		t.Fatalf("mcp fast-path failed crawl body: want ok=false error=crawl_failed, got %+v", mcpOut)
	}
}

func TestExecuteCatalogSyncReturnsErrorStatusWhenZeroPagesRead(t *testing.T) {
	owner := AuthPrincipal{Kind: "owner_token", Role: "owner"}

	for name, tc := range map[string]struct {
		page       crawl.Result
		wantStatus int
	}{
		"challenge":  {crawl.Result{Status: 403, Outcome: classify.OutcomeChallenge}, http.StatusBadGateway},
		"http_500":   {crawl.Result{Status: 500, Outcome: classify.OutcomeError}, http.StatusBadGateway},
		"robots":     {crawl.Result{Status: 403, Outcome: "robots_disallowed", Problem: "robots.txt disallows this URL"}, http.StatusBadGateway},
		"rate_limit": {crawl.Result{Status: 429, Outcome: "rate_limited", RetryAfter: "290"}, http.StatusServiceUnavailable},
	} {
		var calls [][]crawl.Request
		h := mapTestSite{testPage1: tc.page}.handler(t, &calls)
		out, status := h.ExecuteCatalog(context.Background(), map[string]any{"url": testShop}, http.Header{}, owner)
		if status != tc.wantStatus || out["ok"] != false {
			t.Errorf("%s: got status=%d ok=%v out=%+v, want status=%d ok=false", name, status, out["ok"], out, tc.wantStatus)
		}
	}

	// Timeout before page 1 is read -> 503.
	var calls [][]crawl.Request
	hTimeout := mapTestSite{testPage1: {Body: testMug}}.handler(t, &calls)
	ctx, cancel := context.WithTimeout(context.Background(), catalogFinishTime)
	defer cancel()
	out, status := hTimeout.ExecuteCatalog(ctx, map[string]any{"url": testShop}, http.Header{}, owner)
	if status != http.StatusServiceUnavailable || out["ok"] != false || out["reason"] != "time_budget_exceeded" {
		t.Fatalf("timeout: got status=%d out=%+v, want 503 time_budget_exceeded", status, out)
	}

	// Relayed catalog handover (KeepCatalog != nil) preserves HTTP 200 for the Worker's keepAnswer envelope.
	var relayCalls [][]crawl.Request
	hRelay := mapTestSite{testPage1: {Status: 403, Outcome: classify.OutcomeChallenge}}.handler(t, &relayCalls)
	relayCtx := WithRelayCaller(context.Background(), RelayCaller{KeepCatalog: func(string, catalog.SnapshotHashBundle) {}})
	relayOut, relayStatus := hRelay.ExecuteCatalog(relayCtx, map[string]any{"url": testShop}, http.Header{}, owner)
	if relayStatus != http.StatusOK || relayOut["status"] != "challenged" {
		t.Fatalf("relayed catalog: got status=%d out=%+v, want 200 challenged summary", relayStatus, relayOut)
	}
}

func TestInteractClosePropagatesBackendError(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	h.deps.HasBrowserCapability = func() bool { return true }
	h.deps.DispatchFetch = func(_ context.Context, _ crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		return crawl.FetchReply{}, "hub", http.StatusServiceUnavailable, errors.New("no_agents")
	}

	ctx := context.Background()
	sessionID, ok := h.verifyOrMintInteractSession("", interactPrincipalKey(ctx, "owner"))
	if !ok {
		t.Fatal("failed to mint interact session")
	}
	h.mem.mu.Lock()
	h.mem.interactSessions[sessionID] = interactSessionEntry{
		url:              "https://example.com/",
		siteID:           "node-1",
		backendSessionID: "backend-sess-1",
		expiresAt:        time.Now().Add(time.Minute),
	}
	h.mem.mu.Unlock()

	out, _, status := h.ExecuteInteract(
		ctx,
		map[string]any{"sessionId": sessionID, "close": true},
		http.Header{},
		"owner",
	)
	if status != http.StatusServiceUnavailable || out["ok"] != false || out["closed"] != false {
		t.Fatalf("active session close on 503: got status=%d out=%+v, want 503 ok=false closed=false", status, out)
	}

	// Retrying close while backend is still down must still fail (session entry was not deleted on 503).
	retryOut, _, retryStatus := h.ExecuteInteract(
		ctx,
		map[string]any{"sessionId": sessionID, "close": true},
		http.Header{},
		"owner",
	)
	if retryStatus != http.StatusServiceUnavailable || retryOut["ok"] != false || retryOut["closed"] != false {
		t.Fatalf("retry active session close on 503: got status=%d out=%+v, want 503 ok=false closed=false", retryStatus, retryOut)
	}

	// Unknown or already-closed session stays idempotent 200 ok=true closed=true.
	unknownID, _ := h.verifyOrMintInteractSession("", interactPrincipalKey(ctx, "owner"))
	idemOut, _, idemStatus := h.ExecuteInteract(
		ctx,
		map[string]any{"sessionId": unknownID, "close": true},
		http.Header{},
		"owner",
	)
	if idemStatus != http.StatusOK || idemOut["ok"] != true || idemOut["closed"] != true {
		t.Fatalf("unknown session close: got status=%d out=%+v, want 200 ok=true closed=true", idemStatus, idemOut)
	}
}

func TestExecuteSearchPropagatesProviderFailureStatusAndErrors(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	h.deps.ExecuteWebSearch = func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
		return &WebSearchResponse{
			Provider:        "search",
			Query:           req.Query,
			Status:          http.StatusBadGateway,
			FailedProviders: 1,
			Details: map[string]any{
				"ok":             false,
				"error":          "search_providers_failed",
				"retryable":      false,
				"providerErrors": []map[string]any{{"provider": "serper", "error": "upstream_error"}},
			},
		}, nil
	}

	out, status := h.ExecuteSearch(context.Background(), map[string]any{"query": "all fail"}, http.Header{}, "owner")
	if status != http.StatusBadGateway || out["ok"] != false || out["error"] != "search_providers_failed" {
		t.Fatalf("ExecuteSearch provider failure: status=%d out=%+v, want 502 ok=false search_providers_failed", status, out)
	}
	if errs, _ := out["providerErrors"].([]map[string]any); len(errs) != 1 {
		t.Fatalf("ExecuteSearch providerErrors = %+v, want 1 preserved error", out["providerErrors"])
	}

	jobReply, err := h.searchForJobs(context.Background(), jobs.WebSearchRequest{Query: "all fail", MaxResults: 5}, "owner")
	if err != nil {
		t.Fatalf("searchForJobs unexpected err: %v", err)
	}
	if jobReply.Status != http.StatusBadGateway || !jobReply.Failed || jobReply.ProviderErrors != 1 {
		t.Fatalf("searchForJobs = %+v, want status=502 failed=true providerErrors=1", jobReply)
	}
}
