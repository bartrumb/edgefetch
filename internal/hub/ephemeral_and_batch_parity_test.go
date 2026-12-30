package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

func TestFetchBatchRouteAliasAndRawBody(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><head><title>Page "+r.URL.Path+"</title></head><body><main><p>Body "+r.URL.Path+"</p></main></body></html>")
	}))
	defer origin.Close()

	hubURL := hubWithOrigin(t, origin, "fallback")
	reqBody, _ := json.Marshal(map[string]any{
		"urls": []string{"https://site.example/one", "https://site.example/two"},
	})
	req, _ := http.NewRequest(http.MethodPost, hubURL+"/fetch/batch", strings.NewReader(string(reqBody)))
	req.Header.Set("Authorization", "Bearer "+setOwnerTok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /fetch/batch failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /fetch/batch status=%d body=%v", resp.StatusCode, body)
	}
	results, _ := body["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("expected 2 results from POST /fetch/batch, got %d (%v)", len(results), body)
	}
}

func TestEphemeralPropagationAndJobsMixedURLs(t *testing.T) {
	t.Run("interactPageRequest preserves ephemeral", func(t *testing.T) {
		req := interactPageRequest(map[string]any{
			"url":       "https://example.com/app",
			"ephemeral": true,
		})
		if !req.Ephemeral {
			t.Fatalf("expected Ephemeral=true in interactPageRequest, got %+v", req)
		}
	})

	t.Run("jobs mixed valid and invalid URLs rejects unless ignoreInvalidURLs is true", func(t *testing.T) {
		rte := newRouteTestEnv(t, nil)
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			return crawl.Result{
				ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html",
				Body: `<html><head><title>Careers</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Staff Engineer","description":"Build systems","hiringOrganization":{"name":"Acme"}}</script></head><body><h1>Staff Engineer</h1></body></html>`,
			}
		}

		// Without ignoreInvalidURLs: mixed valid + invalid URLs must fail with 400 bad_url and list invalidURLs.
		outBad, stBad := rte.handler.ExecuteJobs(context.Background(), map[string]any{
			"urls": []any{"https://example.com/jobs/1", "http://127.0.0.1/private"},
		}, nil, "owner")
		if stBad != http.StatusBadRequest || strField(outBad["error"]) != "bad_url" {
			t.Fatalf("mixed URLs without ignoreInvalidURLs: status=%d body=%v", stBad, outBad)
		}
		if inv, _ := outBad["invalidURLs"].([]string); len(inv) != 1 || inv[0] != "http://127.0.0.1/private" {
			t.Fatalf("invalidURLs = %#v, want [http://127.0.0.1/private]", outBad["invalidURLs"])
		}

		// With ignoreInvalidURLs + ephemeral: succeeds on valid URL, attaches invalidURLs, and writes no job cache/artifacts.
		outOK, stOK := rte.handler.ExecuteJobs(context.Background(), map[string]any{
			"urls":              []any{"https://example.com/jobs/1", "http://127.0.0.1/private"},
			"ignoreInvalidURLs": true,
			"ephemeral":         true,
		}, nil, "owner")
		if stOK != http.StatusOK || outOK["ok"] != true {
			t.Fatalf("mixed URLs with ignoreInvalidURLs: status=%d body=%v", stOK, outOK)
		}
		if inv, _ := outOK["invalidURLs"].([]string); len(inv) != 1 {
			t.Fatalf("expected invalidURLs attached, got %#v", outOK["invalidURLs"])
		}
		rte.handler.mem.mu.RLock()
		nArtifacts := len(rte.handler.mem.artifacts)
		nCache := len(rte.handler.mem.scrapeCache)
		rte.handler.mem.mu.RUnlock()
		if nArtifacts != 0 || nCache != 0 {
			t.Fatalf("ephemeral jobs wrote state: artifacts=%d cache=%d", nArtifacts, nCache)
		}
	})

	t.Run("map ephemeral skips probe-miss caching", func(t *testing.T) {
		rte := newRouteTestEnv(t, nil)
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			return crawl.Result{ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
		_, _, st := rte.handler.ExecuteMap(context.Background(), map[string]any{
			"url":       "https://ephemeral-map-only.example",
			"ephemeral": true,
		}, nil)
		if st != http.StatusOK {
			t.Fatalf("map ephemeral status=%d", st)
		}
		if _, hit := mapProbeMisses.get("https://ephemeral-map-only.example/sitemap.xml", time.Now()); hit {
			t.Fatal("ephemeral map must not record probe-miss cache entry")
		}
	})

	t.Run("search ephemeral sets Private on web search request", func(t *testing.T) {
		rte := newRouteTestEnv(t, nil)
		var sawPrivate bool
		rte.handler.deps.ExecuteWebSearch = func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
			sawPrivate = req.Private
			return &WebSearchResponse{
				Provider: "test",
				Query:    req.Query,
				Results: []WebSearchHit{{
					Result:  websearch.Result{Title: "Example", URL: "https://example.com", Content: "Test"},
					Snippet: "Test",
				}},
			}, nil
		}
		out, st := rte.handler.ExecuteSearch(context.Background(), map[string]any{
			"query":     "edgefetch",
			"ephemeral": true,
		}, nil, "owner")
		if st != http.StatusOK || out["ok"] != true || !sawPrivate {
			t.Fatalf("search ephemeral: status=%d sawPrivate=%v body=%v", st, sawPrivate, out)
		}

		// Search called under historySuppressed(ctx) (e.g., private/ZDR/ephemeral agent run) must also set Private: true.
		sawPrivate = false
		out2, st2 := rte.handler.ExecuteSearch(withSuppressHistory(context.Background()), map[string]any{
			"query": "confidential agent query",
		}, nil, "owner")
		if st2 != http.StatusOK || out2["ok"] != true || !sawPrivate {
			t.Fatalf("search with suppressed history: status=%d sawPrivate=%v body=%v", st2, sawPrivate, out2)
		}
	})

	t.Run("ephemeral liveJob skips putJob on run and cancel", func(t *testing.T) {
		var putCount int
		h := NewRouteHandler(RouteDeps{
			PutAsyncJob: func(context.Context, AsyncJobRecord) error {
				putCount++
				return nil
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		job := &liveJob{
			rec:         AsyncJobRecord{Kind: "agent", ID: "agt_eph_cancel", OwnerID: "owner", Status: jobProcessing},
			cancel:      cancel,
			done:        make(chan struct{}),
			keepNothing: true,
		}
		h.jobs.mu.Lock()
		h.jobs.live["agent:agt_eph_cancel"] = job
		h.jobs.mu.Unlock()
		if !h.cancelJob(ctx, "agent", "agt_eph_cancel", "owner") {
			t.Fatal("expected cancelJob to return true for live ephemeral agent job")
		}
		if putCount != 0 {
			t.Fatalf("ephemeral liveJob must not persist via PutAsyncJob on cancel (got %d calls)", putCount)
		}
		if got, ok := h.storedJob(context.Background(), "agent", "agt_eph_cancel", "owner"); ok || got != nil {
			t.Fatalf("ephemeral liveJob must not exist in job store after cancel: %+v", got)
		}
	})
}

func TestCompanySECContactValidationAndUserAgent(t *testing.T) {
	const wikidataWithCIK = `{"entities":{"Q2":{"id":"Q2","labels":{"en":{"value":"Examplecorp"}},"claims":{` +
		`"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://examplecorp.com/"}}}],` +
		`"P5531":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"0001477333"}}}]}}}}`

	newCompanyHandler := func(t *testing.T, secReply string) (*RouteHandler, *fakeAPIs) {
		t.Helper()
		var calls [][]crawl.Request
		h := mapTestSite{
			"https://examplecorp.com/": {
				ContentType: "text/html",
				Body:        `<html><head><title>Examplecorp</title></head><body><main><h1>Examplecorp</h1><p>Examplecorp builds tools.</p></main></body></html>`,
			},
			"https://en.wikipedia.org/wiki/Examplecorp": {
				ContentType: "text/html",
				Body:        `<html><head><title>Examplecorp - Wikipedia</title><script>RLCONF={"wgWikibaseItemId":"Q2"};</script></head><body><h1>Examplecorp</h1></body></html>`,
			},
		}.handler(t, &calls)
		replies := map[string]string{
			"https://www.wikidata.org/wiki/Special:EntityData/Q2.json": wikidataWithCIK,
		}
		if secReply != "" {
			replies["https://data.sec.gov/submissions/CIK0001477333.json"] = secReply
		}
		apis := &fakeAPIs{replies: replies}
		attachCompanyAPIReplies(t, h, apis)
		h.pubCli = &http.Client{Transport: apis}
		return h, apis
	}

	t.Run("invalid or default SEC_CONTACT disables SEC EDGAR", func(t *testing.T) {
		for _, badContact := range []string{
			"",
			"not-an-email",
			"bot@edgefetch.dev",
			"BOT@EDGEFETCH.DEV",
			"you@example.com",
			"your-email@yourdomain.com",
			"ops@foo.invalid",
			"ops@sub.localhost",
			"ops@example.123",
			"ops@example.com\r\nX-Injected: 1",
		} {
			h, apis := newCompanyHandler(t, "")
			contact := badContact
			h.deps.Getenv = func(k string) string {
				if k == "SEC_CONTACT" {
					return contact
				}
				return ""
			}

			out, st := h.ExecuteCompany(context.Background(), map[string]any{
				"name":          "Examplecorp",
				"domain":        "examplecorp.com",
				"includeHiring": false,
				"ephemeral":     true,
			}, http.Header{}, "owner")
			if st != http.StatusOK || out["ok"] != true {
				t.Fatalf("contact=%q status=%d body=%v", badContact, st, out)
			}
			for _, r := range apis.asked {
				if strings.HasSuffix(r.URL.Hostname(), "sec.gov") {
					t.Fatalf("contact=%q must not call SEC EDGAR (saw %s)", badContact, r.URL)
				}
			}
			skipped, _ := out["skippedSources"].([]any)
			if len(skipped) == 0 {
				t.Fatalf("contact=%q expected sec_edgar in skippedSources, got %v", badContact, out["skippedSources"])
			}
			entry, _ := skipped[0].(map[string]any)
			if entry["source"] != "sec_edgar" || entry["reason"] != "sec_contact_not_configured" {
				t.Fatalf("contact=%q unexpected skippedSource: %#v", badContact, entry)
			}
		}
	})

	t.Run("valid SEC_CONTACT enables SEC EDGAR and includes contact in User-Agent", func(t *testing.T) {
		h, apis := newCompanyHandler(t, `{"cik":"0001477333","name":"Examplecorp","tickers":["EXMP"],"filings":{"recent":{"form":["10-K"],"filingDate":["2025-11-01"],"accessionNumber":["0001477333-25-000010"],"primaryDocument":["exmp.htm"]}}}`)
		h.deps.Getenv = func(k string) string {
			if k == "SEC_CONTACT" {
				return "research@acme-analytics.example"
			}
			return ""
		}

		out, st := h.ExecuteCompany(context.Background(), map[string]any{
			"name":          "Examplecorp",
			"domain":        "examplecorp.com",
			"includeHiring": false,
			"ephemeral":     true,
		}, http.Header{}, "owner")
		if st != http.StatusOK || out["ok"] != true {
			t.Fatalf("status=%d body=%v", st, out)
		}
		var sawSecUA string
		for _, r := range apis.asked {
			if strings.HasSuffix(r.URL.Hostname(), "sec.gov") {
				sawSecUA = r.Header.Get("User-Agent")
			}
		}
		if sawSecUA != "EdgeFetch (research@acme-analytics.example; sec-edgar-client)" {
			t.Fatalf("expected SEC User-Agent to include configured SEC_CONTACT, got %q", sawSecUA)
		}
		h.mem.mu.RLock()
		nArtifacts := len(h.mem.artifacts)
		nCache := len(h.mem.scrapeCache)
		h.mem.mu.RUnlock()
		if nArtifacts != 0 || nCache != 0 {
			t.Fatalf("ephemeral company stored state: artifacts=%d cache=%d", nArtifacts, nCache)
		}
	})
}

func TestBatchScrapeStatusCancelFormatInvalidURLsAndDurableCancel(t *testing.T) {
	t.Run("sync batch returns 200 with failed status when all items fail and includes invalidURLs", func(t *testing.T) {
		rte := newRouteTestEnv(t, nil)
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			return crawl.Result{
				ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 502, Outcome: classify.OutcomeError, Problem: "bad gateway",
			}
		}
		out, st := rte.handler.ExecuteBatchScrape(context.Background(), map[string]any{
			"urls":              []any{"https://down.example/a", "http://127.0.0.1/private"},
			"ignoreInvalidURLs": true,
			"sync":              true,
		}, nil, "owner", "https://hub.example")
		if st != http.StatusOK || out["ok"] != true || strField(out["status"]) != jobFailed || out["completed"] != 0 || out["failed"] != 2 {
			t.Fatalf("expected 200 ok=true status=failed completed=0 failed=2, got status=%d body=%v", st, out)
		}
		if inv, _ := out["invalidURLs"].([]string); len(inv) != 1 || inv[0] != "http://127.0.0.1/private" {
			t.Fatalf("invalidURLs = %#v, want [http://127.0.0.1/private]", out["invalidURLs"])
		}
	})

	t.Run("DELETE /v1/batch/scrape/:id formats cancel and preserves durable cancellation across restart", func(t *testing.T) {
		dataDir := t.TempDir()
		store1, err := hubstore.NewStore(dataDir, 1000)
		if err != nil {
			t.Fatal(err)
		}

		wireStore := func(h *RouteHandler, st *hubstore.Store) {
			h.deps.PutAsyncJob = func(_ context.Context, rec AsyncJobRecord) error {
				b, _ := json.Marshal(rec)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				st.PutJob(rec.Kind, rec.ID, firstNonEmpty(rec.OwnerID, "owner"), m)
				return nil
			}
			h.deps.GetAsyncJob = func(_ context.Context, kind, id, ownerID string) (*AsyncJobRecord, bool) {
				m, ok := st.GetJob(kind, id, firstNonEmpty(ownerID, "owner"))
				if !ok {
					return nil, false
				}
				b, _ := json.Marshal(m)
				var rec AsyncJobRecord
				if json.Unmarshal(b, &rec) != nil {
					return nil, false
				}
				return &rec, true
			}
			h.deps.CancelAsyncJob = func(_ context.Context, kind, id, ownerID string) bool {
				_, ok := st.DeleteOrCancelJob(kind, id, firstNonEmpty(ownerID, "owner"))
				return ok
			}
		}

		started := make(chan struct{})
		release := make(chan struct{})
		rte1 := newRouteTestEnv(t, nil)
		wireStore(rte1.handler, store1)
		rte1.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			return crawl.Result{ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: "<p>ok</p>"}
		}

		member := &AuthPrincipal{Authenticated: true, Role: "member", UserID: "gh_cancel", Scopes: []string{"crawl:fetch", "crawl:read"}}
		recStart, bodyStart := doJSONReq(t, rte1.handler, "POST", "/v1/batch/scrape", map[string]any{
			"urls": []string{"https://slow.example/1"},
		}, nil, member)
		if recStart.Code != http.StatusAccepted {
			t.Fatalf("start batch status=%d body=%v", recStart.Code, bodyStart)
		}
		batchID := strField(bodyStart["id"])
		<-started

		recCancel, bodyCancel := doJSONReq(t, rte1.handler, "DELETE", "/v1/batch/scrape/"+batchID, nil, nil, member)
		close(release)
		rte1.handler.jobs.wg.Wait()

		if recCancel.Code != http.StatusOK || bodyCancel["ok"] != true || strField(bodyCancel["status"]) != jobCancelled {
			t.Fatalf("cancel response status=%d body=%v", recCancel.Code, bodyCancel)
		}
		if cc := recCancel.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Fatalf("private batch cancel Cache-Control = %q, want private, no-store", cc)
		}

		// Simulate hub restart with a fresh Store and fresh RouteHandler reading the same DataDir.
		store2, err := hubstore.NewStore(dataDir, 1000)
		if err != nil {
			t.Fatal(err)
		}
		rte2 := newRouteTestEnv(t, nil)
		wireStore(rte2.handler, store2)
		recAfter, bodyAfter := doJSONReq(t, rte2.handler, "GET", "/v1/batch/scrape/"+batchID, nil, nil, member)
		if recAfter.Code != http.StatusOK || strField(bodyAfter["status"]) != jobCancelled {
			t.Fatalf("cancelled status did not persist across restart: status=%d body=%v", recAfter.Code, bodyAfter)
		}
	})
}

func TestOrigin503WAFChallengeNotRetryableAndInternalFieldsStripped(t *testing.T) {
	t.Run("503 WAF challenge marks retryable false", func(t *testing.T) {
		body, status := originErrorResponse("https://waf.example/", crawl.Result{
			URL:     "https://waf.example/",
			Status:  http.StatusServiceUnavailable,
			Outcome: classify.OutcomeChallenge,
			WAF:     &classify.WAFMatch{Vendor: "cloudflare"},
		}, "<html><title>Just a moment...</title></html>", time.Now())
		if status != http.StatusServiceUnavailable && status != http.StatusForbidden {
			t.Fatalf("unexpected status=%d body=%v", status, body)
		}
		if retryable, ok := body["retryable"].(bool); !ok || retryable {
			t.Fatalf("expected retryable:false on 503 WAF challenge, got %v (body=%v)", body["retryable"], body)
		}
	})

	t.Run("stripInternalFields and ensureMCPEnvelope remove underscore keys across scrape, multi-scrape, and MCP", func(t *testing.T) {
		single := map[string]any{"ok": true, "_etag": "1", "_raw": "x", "_internalFlag": true, "markdown": "hello"}
		stripInternalFields(single)
		for _, k := range []string{"_etag", "_raw", "_internalFlag"} {
			if _, exists := single[k]; exists {
				t.Fatalf("internal key %q remained after stripInternalFields", k)
			}
		}

		reply := ensureMCPEnvelope(context.Background(), mcpToolReply{
			body: map[string]any{
				"ok":                true,
				"_raw":              "drop",
				"_internalMeta":     123,
				"_mcpImageData":     "iVBORw0KGgo=",
				"_mcpImageMimeType": "image/png",
				"results": []map[string]any{
					{"ok": true, "_rawStart": "drop", "_debug": true, "markdown": "ok"},
				},
			},
		}, time.Now())
		if _, exists := reply.body["_raw"]; exists {
			t.Fatal("_raw leaked in ensureMCPEnvelope")
		}
		if _, exists := reply.body["_internalMeta"]; exists {
			t.Fatal("_internalMeta leaked in ensureMCPEnvelope")
		}
		if reply.body["_mcpImageData"] != "iVBORw0KGgo=" || reply.body["_mcpImageMimeType"] != "image/png" {
			t.Fatalf("native MCP image fields must be kept until mcpserver.Finish consumes them: %v", reply.body)
		}
		items := reply.body["results"].([]map[string]any)
		if _, exists := items[0]["_rawStart"]; exists {
			t.Fatal("nested _rawStart leaked in ensureMCPEnvelope results")
		}
		if _, exists := items[0]["_debug"]; exists {
			t.Fatal("nested _debug leaked in ensureMCPEnvelope results")
		}

		// Also verify multi-scrape HTTP response contains zero underscore keys.
		rte := newRouteTestEnv(t, nil)
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			return crawl.Result{
				ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html",
				Body: "<html><head><title>T</title></head><body><main><p>Body</p></main></body></html>",
			}
		}
		rec, multiBody := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"urls": []string{"https://multi-a.example/", "https://multi-b.example/"},
		}, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("multi-scrape status=%d body=%v", rec.Code, multiBody)
		}
		rawBytes, _ := json.Marshal(multiBody)
		var decoded map[string]any
		_ = json.Unmarshal(rawBytes, &decoded)
		for k := range decoded {
			if strings.HasPrefix(k, "_") {
				t.Fatalf("multi-scrape outer key %q leaked", k)
			}
		}
		for _, item := range decoded["results"].([]any) {
			for k := range item.(map[string]any) {
				if strings.HasPrefix(k, "_") {
					t.Fatalf("multi-scrape item key %q leaked", k)
				}
			}
		}
	})
}
