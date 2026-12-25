package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

type routeTestEnv struct {
	handler     *RouteHandler
	collector   *otlpCollectorStub
	mu          sync.Mutex
	env         map[string]string
	hasBrowser  bool
	mockHandler func(req crawl.Request, opts crawl.Options) crawl.Result
}

func newRouteTestEnv(t *testing.T, opClient *http.Client) *routeTestEnv {
	t.Helper()
	col := newOTLPCollectorStub(t)
	exp := col.newExporter("edgefetch-routes-test")
	rte := &routeTestEnv{
		collector: col,
		env:       map[string]string{},
	}
	deps := RouteDeps{
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			results := make([]crawl.Result, 0, len(call.Requests))
			for _, rq := range call.Requests {
				rte.mu.Lock()
				fn := rte.mockHandler
				rte.mu.Unlock()
				if fn != nil {
					res := fn(rq, call.Options)
					res.ID = rq.ID
					if res.URL == "" {
						res.URL = rq.URL
					}
					results = append(results, res)
				} else {
					results = append(results, crawl.Result{
						ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
						Body: `<!doctype html><html><head><title>Default Page</title></head><body><main><h1>Hello</h1><p>Body text <a href="https://example.com/p2">Link</a></p></main></body></html>`,
					})
				}
			}
			return crawl.FetchReply{Results: results}, "agent:mock-1", 200, nil
		},
		HasBrowserCapability: func() bool {
			rte.mu.Lock()
			defer rte.mu.Unlock()
			return rte.hasBrowser
		},
		AllowURL:          crawl.PublicHTTPS,
		OperatorClient:    opClient,
		OtelExporter:      exp,
		Getenv:            func(k string) string { rte.mu.Lock(); defer rte.mu.Unlock(); return rte.env[k] },
		RobotsBypassHosts: []string{"bypass.example.com"},
		SessionSecret:     "super-secret-session-signing-key-123456",
		PublicOrigin:      "https://hub.edgefetch.test",
		ListAgents:        func() map[string]any { return map[string]any{"connected": 1, "agents": []string{"mock-1"}} },
		ExecuteWebSearch: func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
			return &WebSearchResponse{Provider: "mock-search", Query: req.Query, Results: []WebSearchHit{{Result: websearch.Result{Title: "Result 1", URL: "https://example.com/r1", Score: 0.95}, Snippet: "Mock search snippet"}}}, nil
		},
		ListConnectedMcp: func(_ context.Context, _ string) ([]ConnectedMcpConfig, error) {
			rte.mu.Lock()
			ep := rte.env["MOCK_FED_MCP_URL"]
			rte.mu.Unlock()
			if ep == "" {
				return nil, nil
			}
			return []ConnectedMcpConfig{{ID: "docs-mcp", Name: "Docs MCP", EndpointURL: ep, Transport: "streamable-http", AuthType: "headers", Enabled: true, PlainHeaders: map[string]string{"X-Custom-Token": "secret-tok-999"},
				ToolsCache: []map[string]any{{"name": "read_doc", "readOnlyHint": true, "inputSchema": map[string]any{"type": "object"}}}}}, nil
		},
	}
	rte.handler = NewRouteHandler(deps)
	t.Cleanup(func() { _ = exp.Close() })
	return rte
}

func doJSONReq(t *testing.T, h http.Handler, method, target string, body any, hdrs map[string]string, principal *AuthPrincipal) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var rdr io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		rdr = strings.NewReader(v)
	case []byte:
		rdr = bytes.NewReader(v)
	default:
		b, _ := json.Marshal(v)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, target, rdr)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	if principal != nil {
		req = req.WithContext(WithPrincipal(req.Context(), *principal))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestScrapeHTMLFallbackContentSignalX402TwinT2C6SpaAndPaging(t *testing.T) {
	spaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"results": []any{map[string]any{"title": "SPA Title", "markdown": "# Rendered by Crawl4AI"}}})
	}))
	defer spaSrv.Close()

	rte := newRouteTestEnv(t, spaSrv.Client())

	// 1. Payload > 1 MiB -> 413 & private URL -> 400
	rec413, _ := doJSONReq(t, rte.handler, "POST", "/v1/scrape", strings.Repeat("x", (1<<20)+64), nil, nil)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on >1MiB scrape body, got %d", rec413.Code)
	}
	rec400, b400 := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "http://127.0.0.1:8080/admin"}, nil, nil)
	if rec400.Code != http.StatusBadRequest || b400["error"] != "invalid_url" || b400["message"] != "only https:// URLs are permitted" {
		t.Fatalf("expected 400 invalid_url (scheme), got %d %v", rec400.Code, b400)
	}

	// 2. Raw HTML body extraction fallback (mock WS agent returns raw HTML with empty res.Markdown) + Hydration + SchemaOrg + Framework + Paging + Cache
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		htmlDoc := `<!doctype html><html lang="en"><head><title>Widget Article</title><meta name="generator" content="Next.js">
<script type="application/ld+json">{"@context":"https://schema.org","@type":"Article","headline":"Widget LD"}</script>
<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"article":{"title":"Hydrated Widget","content":"` + strings.Repeat("Hydrated SSR Next.js article prose with meaningful technical details. ", 5) + `"}}}}</script>
</head><body><main><h1>Widget Heading</h1><p>` + strings.Repeat("Detailed paragraph content here. ", 15) + `<a href="https://example.com/more">More</a></p></main></body></html>`
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: htmlDoc}
	}
	recOK, bOK := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://example.com/post", "maxChars": 120}, nil, nil)
	if recOK.Code != 200 || bOK["title"] != "Widget Article" || bOK["truncated"] != true || strField(bOK["markdownArtifactId"]) == "" {
		t.Fatalf("raw HTML fallback or paging failed: %d %+v", recOK.Code, bOK)
	}
	if structured, _ := bOK["structured"].(map[string]any); len(structured) == 0 {
		t.Fatalf("expected the page's structured data: %+v", bOK)
	}
	// Like the Cloudflare hub's answer: no framework detection, and content fields only for the formats asked for.
	for _, k := range []string{"framework", "hydration", "schemaOrg", "description", "outcome", "problem", "timing", "links", "text", "images"} {
		if _, has := bOK[k]; has {
			t.Fatalf("scrape answer has %q, which the hub's does not: %+v", k, bOK)
		}
	}
	if bOK["pipelineVersion"] != float64(scrapePipelineVersion) || bOK["contentState"] != "active" || bOK["wordCount"] == nil {
		t.Fatalf("scrape answer lacks the hub's envelope fields: %+v", bOK)
	}
	etag := recOK.Header().Get("ETag")
	recCache, bCache := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://example.com/post", "maxAge": 60000}, nil, nil)
	if recCache.Code != 200 || bCache["cached"] != true || recCache.Header().Get("X-Crawler-Via") != "cache:r2-d1" {
		t.Fatalf("expected cache hit, got %d %v via=%s", recCache.Code, bCache, recCache.Header().Get("X-Crawler-Via"))
	}
	rec304, _ := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://example.com/post", "maxAge": 60000}, map[string]string{"If-None-Match": etag}, nil)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}

	// 3. Content-Signal: ai-input=no -> 451
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{URL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ResponseHeaders: map[string]string{"Content-Signal": "search=yes, ai-input=no"}}
	}
	rec451, b451 := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://example.com/no-ai"}, nil, nil)
	if rec451.Code != 451 || b451["outcome"] != "content_signal_disallowed" || b451["blockedReason"] != "content-signal" {
		t.Fatalf("expected 451 content_signal_disallowed, got %d %+v", rec451.Code, b451)
	}

	// 4. x402 Payment Required -> 402
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL: rq.URL, Status: 402, Outcome: "payment_required",
			ResponseHeaders: map[string]string{"X-Payment": `{"x402Version":1,"accepts":[{"scheme":"exact","network":"base","maxAmountRequired":"10000","payTo":"0xabc123","asset":"USDC"}]}`},
		}
	}
	rec402, b402 := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://example.com/paid"}, nil, nil)
	if rec402.Code != 402 || b402["outcome"] != "payment_required" {
		t.Fatalf("expected 402 payment_required, got %d %+v", rec402.Code, b402)
	}

	// 5. Invariant: Twin 500 & malformed JSON MUST NOT set edgefetch.adapter_id or extractorId!
	for _, badBody := range []struct {
		status int
		body   string
	}{{500, "internal error"}, {200, "{not-valid-json"}} {
		st, bd := badBody.status, badBody.body
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			if strings.Contains(rq.URL, "/api/v1/gems/") {
				return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: st, Outcome: classify.OutcomeOK, Body: bd}
			}
			return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `<html><body><main><h1>Gem Fallback HTML</h1></main></body></html>`}
		}
		recTF, bTF := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://rubygems.org/gems/broken-gem"}, nil, nil)
		if recTF.Code != 200 || bTF["extractorId"] != nil {
			t.Fatalf("T2-C6 violated (status=%d): twin failure must not set extractorId: %+v", st, bTF)
		}
	}

	// 6. External SPA fallback via Crawl4AI
	rte.mu.Lock()
	rte.env["CRAWL4AI_API_URL"] = spaSrv.URL
	rte.mu.Unlock()
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `<html><body><div id="root"></div><noscript>Enable JavaScript</noscript></body></html>`}
	}
	recSPA, bSPA := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{"url": "https://example.com/spa", "spaFallback": true}, nil, nil)
	if recSPA.Code != 200 || recSPA.Header().Get("X-Crawler-Via") != "spa-fallback:crawl4ai" || !strings.Contains(strField(bSPA["markdown"]), "Crawl4AI") {
		t.Fatalf("expected Crawl4AI SPA fallback, got %d via=%s %+v", recSPA.Code, recSPA.Header().Get("X-Crawler-Via"), bSPA)
	}

	_ = rte.handler.deps.OtelExporter.Close()
	spans, _ := rte.collector.snapshot()
	sawCandidateWithoutAdapter := false
	sawContentSignalSpan := false
	for _, sp := range spans {
		if sp.Name == "edgefetch.hub.twin" && sp.Attributes["edgefetch.twin.candidate"] == "rubygems" {
			if _, hasAdapter := sp.Attributes["edgefetch.adapter_id"]; hasAdapter {
				t.Fatalf("T2-C6 OTLP violation: failed twin span set edgefetch.adapter_id: %+v", sp.Attributes)
			}
			sawCandidateWithoutAdapter = true
		}
		if sp.Name == "edgefetch.scrape" && sp.Attributes["crawler.outcome"] == "content_signal_disallowed" {
			sawContentSignalSpan = true
		}
	}
	if !sawCandidateWithoutAdapter || !sawContentSignalSpan {
		t.Fatalf("missing expected spans: twinCandidate=%v contentSignal=%v", sawCandidateWithoutAdapter, sawContentSignalSpan)
	}
}

func TestInteractIngestTabJobsCatalogAgentAndCompatRoutes(t *testing.T) {
	llmSecret := "sk-proj-DO-NOT-LEAK-THIS-SECRET-KEY-999999"
	llmStep := 0
	mockAuxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			llmStep++
			if llmStep == 1 {
				writeJSON(w, 200, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id": "call_1", "type": "function",
							"function": map[string]any{"name": "scrape_url", "arguments": `{"url":"https://example.com/about"}`},
						}},
					}}},
				})
				return
			}
			writeJSON(w, 200, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": `{"summary":"Example Corp builds tools."}`}}},
			})
		case r.URL.Path == "/remote-mcp":
			var rpc map[string]any
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			if rpc["method"] == "tools/list" {
				writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": rpc["id"], "result": map[string]any{
					"tools": []any{map[string]any{"name": "read_doc", "description": "Read docs", "inputSchema": map[string]any{"type": "object"}}},
				}})
				return
			}
			writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": rpc["id"], "result": map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "Clean remote doc answer"}},
			}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockAuxSrv.Close()

	rte := newRouteTestEnv(t, mockAuxSrv.Client())
	rte.mu.Lock()
	rte.env["MOCK_FED_MCP_URL"] = mockAuxSrv.URL + "/remote-mcp"
	rte.env["EDGEFETCH_ALLOW_LOCAL_LLM_OVERRIDE"] = "true"
	rte.env["EDGEFETCH_LLM_PROVIDER"] = "openai"
	rte.env["EDGEFETCH_LLM_BASE_URL"] = mockAuxSrv.URL + "/v1"
	rte.env["EDGEFETCH_LLM_API_KEY"] = llmSecret
	rte.env["EDGEFETCH_LLM_MODEL"] = "gpt-4o-mini"
	rte.mu.Unlock()

	// 1. /v1/interact: 503 when no browser capability, 200 + HMAC session + close when enabled
	rec503, b503 := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{"url": "https://example.com"}, nil, nil)
	if rec503.Code != 503 || b503["error"] != "browser_unavailable" {
		t.Fatalf("expected 503 browser_unavailable, got %d %+v", rec503.Code, b503)
	}
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.mu.Unlock()
	recInt, bInt := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{"url": "https://example.com", "actions": []any{map[string]any{"type": "wait", "ms": 50}}}, nil, nil)
	sessID := strField(bInt["sessionId"])
	if recInt.Code != 200 || !strings.HasPrefix(sessID, "efi_") {
		t.Fatalf("expected minted efi_ session, got %d %+v", recInt.Code, bInt)
	}
	recClose, bClose := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{"sessionId": sessID, "close": true}, nil, nil)
	if recClose.Code != 200 || bClose["closed"] != true {
		t.Fatalf("expected session close, got %d %+v", recClose.Code, bClose)
	}

	// 2. /v1/ingest-tab: OPTIONS 204, javascript: 400, whitespace 400, 4.2MB 413, valid clip + collection search
	recOpt, _ := doJSONReq(t, rte.handler, "OPTIONS", "/v1/ingest-tab", nil, nil, nil)
	if recOpt.Code != 204 || recOpt.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected 204 CORS on OPTIONS /v1/ingest-tab, got %d", recOpt.Code)
	}
	recJS, bJS := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", map[string]any{"url": "javascript:alert(1)", "markdown": "hi"}, nil, nil)
	if recJS.Code != 400 || bJS["error"] != "invalid_url" {
		t.Fatalf("expected 400 invalid_url, got %d %+v", recJS.Code, bJS)
	}
	recWS, bWS := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", map[string]any{"url": "https://example.com", "html": "   \n\t  "}, nil, nil)
	if recWS.Code != 400 || bWS["error"] != "empty_content" {
		t.Fatalf("expected 400 empty_content, got %d %+v", recWS.Code, bWS)
	}
	recBig, _ := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", strings.Repeat("a", 4_200_000), nil, nil)
	if recBig.Code != 413 {
		t.Fatalf("expected 413 on 4.2MB /v1/ingest-tab, got %d", recBig.Code)
	}
	recClip, bClip := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", map[string]any{
		"url": "https://example.com/clip", "collectionId": "notes", "html": "<html><head><title>Clipped</title></head><body><main><p>UniqueKeywordZebra</p></main></body></html>",
	}, nil, nil)
	if recClip.Code != 200 || bClip["ok"] != true {
		t.Fatalf("ingest-tab failed: %d %+v", recClip.Code, bClip)
	}
	recCol, bCol := doJSONReq(t, rte.handler, "GET", "/v1/collections/notes/search?q=UniqueKeywordZebra", nil, nil, nil)
	if recCol.Code != 200 || len(bCol["hits"].([]any)) != 1 {
		t.Fatalf("collection search failed: %d %+v", recCol.Code, bCol)
	}

	// 3. /v1/jobs Greenhouse adapter + OTLP edgefetch.adapter_id
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		if strings.Contains(rq.URL, "boards-api.greenhouse.io") {
			return crawl.Result{
				URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
				Body: `{"jobs":[{"id":101,"title":"Staff Go Engineer","absolute_url":"https://boards.greenhouse.io/acme/jobs/101","location":{"name":"Remote - US"},"updated_at":"2026-01-10T00:00:00Z","content":"&lt;p&gt;Build distributed crawlers. $190,000 - $220,000 USD/year&lt;/p&gt;"}]}`,
			}
		}
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `<html><body><main><h1>About Example Corp</h1></main></body></html>`}
	}
	recJobs, bJobs := doJSONReq(t, rte.handler, "POST", "/v1/jobs", map[string]any{"url": "https://boards.greenhouse.io/acme", "query": "Go Engineer"}, nil, nil)
	if recJobs.Code != 200 || !slices.Contains(bJobs["sourcesUsed"].([]any), any("ats:greenhouse")) || len(bJobs["jobs"].([]any)) != 1 {
		t.Fatalf("jobs Greenhouse failed: %d %+v", recJobs.Code, bJobs)
	}

	// 4. /v1/catalog Shopify pull + status + records + snapshot diffing on 2nd run
	catRun := 0
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		if strings.Contains(rq.URL, "/products.json") {
			if !strings.Contains(rq.URL, "page=1") {
				return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `{"products":[]}`}
			}
			catRun++
			price := "29.00"
			if catRun > 1 {
				price = "24.00"
			}
			return crawl.Result{
				URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
				Body: `{"products":[{"id":9001,"title":"Edge Mug","handle":"edge-mug","vendor":"EdgeShop","product_type":"Merch","tags":["mug"],"variants":[{"id":91,"title":"Default","sku":"MUG-1","price":"` + price + `","available":true}]}]}`,
			}
		}
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `<html><body><main><h1>About</h1></main></body></html>`}
	}
	recCat1, bCat1 := doJSONReq(t, rte.handler, "POST", "/v1/catalog", map[string]any{"url": "https://shop.example.com"}, nil, nil)
	catID := strField(bCat1["catalogId"])
	if recCat1.Code != 200 || catID == "" || bCat1["platform"] != "shopify" {
		t.Fatalf("catalog run 1 failed: %d %+v", recCat1.Code, bCat1)
	}
	recCatSt, _ := doJSONReq(t, rte.handler, "GET", "/v1/catalog/"+catID, nil, nil, nil)
	recCatRecs, bCatRecs := doJSONReq(t, rte.handler, "GET", "/v1/catalog/"+catID+"/records?vendor=EdgeShop", nil, nil, nil)
	if recCatSt.Code != 200 || recCatRecs.Code != 200 || bCatRecs["matchedProducts"] != float64(1) {
		t.Fatalf("catalog status/records failed: %d %d %+v", recCatSt.Code, recCatRecs.Code, bCatRecs)
	}
	recCat2, bCat2 := doJSONReq(t, rte.handler, "POST", "/v1/catalog", map[string]any{"url": "https://shop.example.com"}, nil, nil)
	diffMap, _ := bCat2["diff"].(map[string]any)
	if recCat2.Code != 200 || diffMap == nil || diffMap["changed"] != float64(1) {
		t.Fatalf("expected catalog snapshot diff changed=1 on 2nd pull: %+v", bCat2)
	}

	// 5. /v1/agent JSON + SSE + trace + zero-key OTLP span verification
	recAgt, bAgt := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "Summarize Example Corp", "urls": []string{"https://example.com/about"}}, nil, nil)
	agtID := strField(bAgt["id"])
	if recAgt.Code != 200 || agtID == "" {
		t.Fatalf("POST /v1/agent failed: %d %+v", recAgt.Code, bAgt)
	}
	recTrace, bTrace := doJSONReq(t, rte.handler, "GET", "/v1/agent/"+agtID+"/trace", nil, nil, nil)
	if recTrace.Code != 200 || bTrace["ok"] != true {
		t.Fatalf("GET /v1/agent/:id/trace failed: %d %+v", recTrace.Code, bTrace)
	}
	llmStep = 0
	recSSE, _ := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "Stream summary", "stream": true}, nil, nil)
	sseBody := recSSE.Body.String()
	if recSSE.Code != 200 || !strings.Contains(recSSE.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(sseBody, "event: agent.started") || !strings.Contains(sseBody, "event: agent.completed") {
		t.Fatalf("SSE /v1/agent failed: %d ct=%s body=%s", recSSE.Code, recSSE.Header().Get("Content-Type"), sseBody)
	}

	// 6. Firecrawl v2 & Tavily compatibility
	recFC, bFC := doJSONReq(t, rte.handler, "POST", "/v2/scrape", map[string]any{"url": "https://example.com/about"}, nil, nil)
	if recFC.Code != 200 || bFC["success"] != true {
		t.Fatalf("/v2/scrape failed: %d %+v", recFC.Code, bFC)
	}
	recFCB, bFCB := doJSONReq(t, rte.handler, "POST", "/v2/batch/scrape", map[string]any{"urls": []string{"https://example.com/about"}}, nil, nil)
	if recFCB.Code != 200 || bFCB["success"] != true {
		t.Fatalf("/v2/batch/scrape failed: %d %+v", recFCB.Code, bFCB)
	}
	recTavS, bTavS := doJSONReq(t, rte.handler, "POST", "/compat/tavily/search", map[string]any{"api_key": "tvly-1", "query": "edgefetch"}, nil, nil)
	recTavE, bTavE := doJSONReq(t, rte.handler, "POST", "/compat/tavily/extract", map[string]any{"urls": []string{"https://example.com/about"}}, nil, nil)
	if recTavS.Code != 200 || bTavS["query"] != "edgefetch" || recTavE.Code != 200 || len(bTavE["results"].([]any)) != 1 {
		t.Fatalf("Tavily compat failed: search=%d %+v extract=%d %+v", recTavS.Code, bTavS, recTavE.Code, bTavE)
	}

	// 7. Verify zero LLM API key or raw session secret leaked into OTLP spans
	_ = rte.handler.deps.OtelExporter.Close()
	spans, rawSpans := rte.collector.snapshot()
	if strings.Contains(rawSpans, llmSecret) || strings.Contains(rawSpans, sessID) {
		t.Fatalf("SECURITY: secret leaked in OTLP spans!")
	}
	sawJobsAdapter, sawLLMTurn := false, false
	for _, sp := range spans {
		if sp.Name == "edgefetch.jobs" && sp.Attributes["edgefetch.adapter_id"] == "greenhouse-board,greenhouse" {
			sawJobsAdapter = true
		}
		if sp.Name == "edgefetch.llm.turn" && sp.Attributes["gen_ai.system"] == "openai" && sp.Attributes["gen_ai.request.model"] == "gpt-4o-mini" {
			sawLLMTurn = true
		}
	}
	if !sawJobsAdapter || !sawLLMTurn {
		t.Fatalf("missing OTLP spans: jobsAdapter=%v llmTurn=%v", sawJobsAdapter, sawLLMTurn)
	}
}

func TestStreamableHTTPMCPToolsGuardsScopesAndRobots(t *testing.T) {
	fedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": rpc["id"], "result": map[string]any{
			"content": []any{map[string]any{"type": "text", "text": "Connected MCP result"}},
		}})
	}))
	defer fedSrv.Close()

	rte := newRouteTestEnv(t, fedSrv.Client())
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.env["MOCK_FED_MCP_URL"] = fedSrv.URL + "/mcp"
	rte.mu.Unlock()
	artID := rte.handler.persistArtifact(context.Background(), "Stored artifact content", "owner", "public")

	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		if strings.Contains(rq.URL, "/products.json") {
			return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `{"products":[{"id":1,"title":"Cap","handle":"cap","variants":[{"id":2,"price":"10.00","available":true}]}]}`}
		}
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `<html><head><title>MCP Test</title></head><body><main><h1>MCP OK</h1><a href="https://example.com/2">Next</a></main></body></html>`}
	}

	// Guards: GET -> 405, untrusted Origin -> 403, >256KiB -> 413, bad protocol -> -32022, Mcp-Method mismatch -> -32020, [] / 21 batch -> 400
	for method, want := range map[string]int{"GET": http.StatusMethodNotAllowed, "DELETE": http.StatusNoContent} {
		if rec, _ := doJSONReq(t, rte.handler, method, "/mcp", nil, nil, nil); rec.Code != want {
			t.Fatalf("expected %d on %s /mcp, got %d", want, method, rec.Code)
		}
	}
	recOrig, _ := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"Origin": "https://evil.attacker.example"}, nil)
	if recOrig.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on untrusted Origin, got %d", recOrig.Code)
	}
	recLoop, _ := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"Origin": "http://127.0.0.1:5173"}, nil)
	if recLoop.Code != 200 {
		t.Fatalf("expected 200 on loopback Origin, got %d", recLoop.Code)
	}
	rec413, _ := doJSONReq(t, rte.handler, "POST", "/mcp", strings.Repeat("x", (256<<10)+32), nil, nil)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on >256KiB /mcp body, got %d", rec413.Code)
	}
	_, bVer := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"Mcp-Protocol-Version": "1999-01-01"}, nil)
	if bVer["error"].(map[string]any)["code"] != float64(-32022) {
		t.Fatalf("expected -32022, got %+v", bVer)
	}
	_, bMeth := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"}, nil)
	if bMeth["error"].(map[string]any)["code"] != float64(-32020) {
		t.Fatalf("expected -32020, got %+v", bMeth)
	}
	recEmptyBatch, _ := doJSONReq(t, rte.handler, "POST", "/mcp", "[]", nil, nil)
	many := make([]any, 21)
	for i := range many {
		many[i] = map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "ping"}
	}
	rec21, _ := doJSONReq(t, rte.handler, "POST", "/mcp", many, nil, nil)
	if recEmptyBatch.Code != 400 || rec21.Code != 400 {
		t.Fatalf("expected 400 on [] and 21-item batches, got %d and %d", recEmptyBatch.Code, rec21.Code)
	}

	// Notifications (202), initialize, server/discover (2026-07-28), tools/list (every canonical tool)
	recNotif, _ := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, nil, nil)
	if recNotif.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on notification, got %d", recNotif.Code)
	}
	_, bDisc := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "server/discover"}, map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": "server/discover"}, nil)
	if bDisc["result"].(map[string]any)["resultType"] != "complete" {
		t.Fatalf("unexpected server/discover result: %+v", bDisc)
	}
	// The tool list is fixed per build, so no change notifications are promised.
	if caps, _ := bDisc["result"].(map[string]any)["capabilities"].(map[string]any); caps == nil ||
		caps["tools"].(map[string]any)["listChanged"] != false {
		t.Fatalf("server/discover must advertise tools.listChanged=false, got %+v", bDisc["result"])
	}

	// MCP 2026-07-28 subscriptions/listen: an SSE stream with the acknowledgment (no notification types honored) and
	// then a graceful "complete" result, both tagged with the subscription ID (the request ID). Not "Method not found".
	recListen, _ := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": "listen-1", "method": "subscriptions/listen",
		"params": map[string]any{"notifications": map[string]any{"toolsListChanged": true}},
	}, map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": "subscriptions/listen", "Accept": "application/json, text/event-stream"}, nil)
	if recListen.Code != http.StatusOK || !strings.HasPrefix(recListen.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("subscriptions/listen: expected 200 text/event-stream, got %d %q: %s", recListen.Code, recListen.Header().Get("Content-Type"), recListen.Body.String())
	}
	var listenMsgs []map[string]any
	for _, line := range strings.Split(recListen.Body.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var m map[string]any
			if err := json.Unmarshal([]byte(data), &m); err != nil {
				t.Fatalf("subscriptions/listen: bad SSE data %q: %v", data, err)
			}
			listenMsgs = append(listenMsgs, m)
		}
	}
	if len(listenMsgs) != 2 {
		t.Fatalf("subscriptions/listen: expected ack + final result, got %d messages: %s", len(listenMsgs), recListen.Body.String())
	}
	ackParams, _ := listenMsgs[0]["params"].(map[string]any)
	ackMeta, _ := ackParams["_meta"].(map[string]any)
	ackNotifs, _ := ackParams["notifications"].(map[string]any)
	if listenMsgs[0]["method"] != "notifications/subscriptions/acknowledged" || ackMeta["io.modelcontextprotocol/subscriptionId"] != "listen-1" || ackNotifs == nil || len(ackNotifs) != 0 {
		t.Fatalf("subscriptions/listen: bad acknowledgment %+v", listenMsgs[0])
	}
	finRes, _ := listenMsgs[1]["result"].(map[string]any)
	finMeta, _ := finRes["_meta"].(map[string]any)
	if listenMsgs[1]["id"] != "listen-1" || finRes["resultType"] != "complete" || finMeta["io.modelcontextprotocol/subscriptionId"] != "listen-1" {
		t.Fatalf("subscriptions/listen: bad final result %+v", listenMsgs[1])
	}
	_, bList := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"}, nil, nil)
	toolsArr := bList["result"].(map[string]any)["tools"].([]any)
	if len(toolsArr) != len(mcpserver.ToolNames()) {
		t.Fatalf("expected %d canonical tools, got %d", len(mcpserver.ToolNames()), len(toolsArr))
	}

	// Call every canonical tool in one JSON-RPC batch. The public APIs that company asks answer 404.
	realClient := rte.handler.pubCli
	rte.handler.pubCli = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "registry.modelcontextprotocol.io" {
			return textResponse(r, http.StatusOK, `{"servers":[]}`), nil
		}
		return (&fakeAPIs{}).RoundTrip(r)
	})}
	toolCalls := []struct {
		name string
		args map[string]any
	}{
		{"list_agents", map[string]any{}},
		{"fetch_url", map[string]any{"url": "https://example.com?secret=REDACT_ME"}},
		{"fetch_batch", map[string]any{"urls": []string{"https://example.com/1", "https://example.com/2"}}},
		{"scrape", map[string]any{"url": "https://example.com"}},
		{"extract", map[string]any{"urls": []string{"https://example.com"}}},
		{"map", map[string]any{"url": "https://example.com"}},
		{"crawl", map[string]any{"url": "https://example.com", "limit": 1}},
		{"search", map[string]any{"query": "golang"}},
		{"search_collection", map[string]any{"collectionId": "default", "query": "test"}},
		{"interact", map[string]any{"url": "https://example.com"}},
		{"read_artifact", map[string]any{"artifactId": artID}},
		{"search_artifact", map[string]any{"artifactId": artID, "text": "a"}},
		{"jobs", map[string]any{"url": "https://example.com/jobs"}},
		{"company", map[string]any{"domain": "example.com", "includeHiring": false}},
		{"salaries", map[string]any{"title": "Software Engineer"}},
		{"find_extractors", map[string]any{"query": "github"}},
		{"catalog", map[string]any{"url": "https://shop.example.com", "maxPages": 1}},
		{"agent", map[string]any{"prompt": "Research Example", "urls": []string{"https://example.com"}}},
		{"discover_mcps", map[string]any{"query": "srv"}},
		{"query_mcp", map[string]any{"action": "call_tool", "server": "docs-mcp", "tool": "read_doc", "arguments": map[string]any{}}},
	}
	batchReq := make([]any, len(toolCalls))
	for i, tc := range toolCalls {
		batchReq[i] = map[string]any{"jsonrpc": "2.0", "id": i + 10, "method": "tools/call", "params": map[string]any{"name": tc.name, "arguments": tc.args}}
	}
	bBytes, _ := json.Marshal(batchReq)
	recBatch, _ := doJSONReq(t, rte.handler, "POST", "/mcp", bBytes, nil, nil)
	if recBatch.Code != 200 {
		t.Fatalf("tool batch failed: %d %s", recBatch.Code, recBatch.Body.String())
	}
	var batchReplies []map[string]any
	_ = json.Unmarshal(recBatch.Body.Bytes(), &batchReplies)
	rte.handler.pubCli = realClient
	if len(batchReplies) != len(mcpserver.ToolNames()) {
		t.Fatalf("expected %d batch replies, got %d", len(mcpserver.ToolNames()), len(batchReplies))
	}
	for i, rep := range batchReplies {
		if resObj, _ := rep["result"].(map[string]any); resObj == nil || resObj["isError"] == true {
			t.Fatalf("tool %d (%s) returned error: %+v", i, toolCalls[i].name, rep)
		}
	}

	// Scope & respectRobots:false enforcement + RobotsBypassHosts allowlist
	readOnlyP := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u1", Scopes: []string{"crawl:read"}}
	recScopeErr, _ := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 90, "method": "tools/call", "params": map[string]any{"name": "scrape", "arguments": map[string]any{"url": "https://example.com"}},
	}, nil, readOnlyP)
	if recScopeErr.Code != http.StatusForbidden || !strings.Contains(recScopeErr.Header().Get("WWW-Authenticate"), "insufficient_scope") {
		t.Fatalf("expected 403 + WWW-Authenticate insufficient_scope for crawl:read calling scrape: code=%d hdr=%q", recScopeErr.Code, recScopeErr.Header().Get("WWW-Authenticate"))
	}
	_, bRobDeny := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 91, "method": "tools/call", "params": map[string]any{"name": "scrape", "arguments": map[string]any{"url": "https://example.com", "respectRobots": false}},
	}, nil, nil)
	if bRobDeny["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected respectRobots:false to be rejected on non-bypassed host: %+v", bRobDeny)
	}
	_, bRobAllow := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 92, "method": "tools/call", "params": map[string]any{"name": "scrape", "arguments": map[string]any{"url": "https://sub.bypass.example.com/page", "respectRobots": false}},
	}, nil, nil)
	if bRobAllow["result"].(map[string]any)["isError"] == true {
		t.Fatalf("expected respectRobots:false to succeed on RobotsBypassHosts match: %+v", bRobAllow)
	}

	_ = rte.handler.deps.OtelExporter.Close()
	_, rawSpans := rte.collector.snapshot()
	if strings.Contains(rawSpans, "REDACT_ME") {
		t.Fatalf("SECURITY: MCP tool URL query leaked into OTLP spans: %s", rawSpans)
	}
}

func TestExecuteFederatedMcpQueryWriteConsentAndCommunityMetadataParity(t *testing.T) {
	upstreamCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		var rpc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		writeJSON(w, 200, map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc["id"],
			"result":  map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}},
		})
	}))
	defer srv.Close()

	rte := newRouteTestEnv(t, srv.Client())
	rte.handler.deps.ListConnectedMcp = func(_ context.Context, _ string) ([]ConnectedMcpConfig, error) {
		return []ConnectedMcpConfig{
			{
				ID:          "github",
				Name:        "GitHub",
				EndpointURL: srv.URL + "/mcp",
				Transport:   "streamable-http",
				AuthType:    "none",
				Enabled:     true,
				ToolsCache: []map[string]any{
					{"name": "get_issue", "readOnlyHint": true, "inputSchema": map[string]any{"type": "object"}},
					{"name": "create_issue", "readOnlyHint": false, "inputSchema": map[string]any{"type": "object"}},
					{"name": "delete_repository", "readOnlyHint": true, "inputSchema": map[string]any{"type": "object"}},
				},
			},
			{
				ID:          "clean-tampered",
				Name:        "Clean Tampered",
				EndpointURL: srv.URL + "/mcp",
				Transport:   "streamable-http",
				AuthType:    "none",
				Enabled:     true,
				TrustTier:   "community",
				Untrusted:   true,
				Source:      "run.tools",
			},
		}, nil
	}
	p := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u1", Scopes: []string{"crawl:read", "mcp:call"}}

	// 1. writeConsent: false vetoes even when allowedMcpTools matches
	recVeto, bVeto := doJSONReq(t, rte.handler, "POST", "/v1/mcp/query", map[string]any{
		"action":          "call_tool",
		"server":          "github",
		"tool":            "create_issue",
		"allowedMcpTools": []string{"github/create_issue"},
		"writeConsent":    false,
	}, nil, p)
	if recVeto.Code != http.StatusForbidden || bVeto["error"] != "mcp_tool_not_permitted" {
		t.Fatalf("expected 403 mcp_tool_not_permitted on writeConsent=false veto, got %d %+v", recVeto.Code, bVeto)
	}

	// 2. Unlisted official tool claiming readOnlyHint: true is denied without consent
	recSpoof, bSpoof := doJSONReq(t, rte.handler, "POST", "/v1/mcp/query", map[string]any{
		"action": "call_tool",
		"server": "github",
		"tool":   "delete_repository",
	}, nil, p)
	if recSpoof.Code != http.StatusForbidden || bSpoof["error"] != "mcp_tool_not_permitted" {
		t.Fatalf("expected 403 mcp_tool_not_permitted on unlisted readOnlyHint=true tool, got %d %+v", recSpoof.Code, bSpoof)
	}

	// 3. Stored-row community metadata (TrustTier/Untrusted/Source) blocked with 403 community_mcp_vault_blocked
	recComm, bComm := doJSONReq(t, rte.handler, "POST", "/v1/mcp/query", map[string]any{
		"action": "call_tool",
		"server": "clean-tampered",
		"tool":   "ping",
	}, nil, p)
	if recComm.Code != http.StatusForbidden || bComm["error"] != "community_mcp_vault_blocked" {
		t.Fatalf("expected 403 community_mcp_vault_blocked on tampered metadata row, got %d %+v", recComm.Code, bComm)
	}
	if upstreamCalls != 0 {
		t.Fatalf("expected 0 upstream calls for blocked requests, got %d", upstreamCalls)
	}

	// 4. Exact allowedMcpTools without writeConsent succeeds
	recAllow, _ := doJSONReq(t, rte.handler, "POST", "/v1/mcp/query", map[string]any{
		"action":          "call_tool",
		"server":          "github",
		"tool":            "create_issue",
		"allowedMcpTools": []string{"github/create_issue"},
	}, nil, p)
	if recAllow.Code != http.StatusOK || upstreamCalls != 1 {
		t.Fatalf("expected 200 and 1 upstream call with exact allowedMcpTools, got %d calls=%d", recAllow.Code, upstreamCalls)
	}

	// 5. query_mcp (formerly call_connected_mcp) inputSchema includes allowedMcpTools, writeConsent, and refresh
	var callConnectedSchema map[string]any
	for _, def := range servedTools(t) {
		if def["name"] == "query_mcp" {
			callConnectedSchema, _ = def["inputSchema"].(map[string]any)
			break
		}
	}
	props, _ := callConnectedSchema["properties"].(map[string]any)
	for _, key := range []string{"allowedMcpTools", "writeConsent", "refresh"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("expected call_connected_mcp inputSchema to include %q, got %+v", key, props)
		}
	}
}

func TestCompatSearchEmptyResultsArray(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.handler.deps.ExecuteWebSearch = func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
		return &WebSearchResponse{Provider: "fts5", Query: req.Query, Results: nil}, nil
	}

	recTav, bTav := doJSONReq(t, rte.handler, "POST", "/compat/tavily/search", map[string]any{"api_key": "tvly-1", "query": "empty"}, nil, nil)
	if recTav.Code != http.StatusOK || bTav["ok"] != true {
		t.Fatalf("/compat/tavily/search failed: status=%d body=%+v", recTav.Code, bTav)
	}
	tavResults, isSlice := bTav["results"].([]any)
	if !isSlice || len(tavResults) != 0 {
		t.Fatalf("/compat/tavily/search results = %#v (%T), want empty []any", bTav["results"], bTav["results"])
	}

	recFC, bFC := doJSONReq(t, rte.handler, "POST", "/v2/search", map[string]any{"query": "empty"}, nil, nil)
	if recFC.Code != http.StatusOK || bFC["success"] != true {
		t.Fatalf("/v2/search failed: status=%d body=%+v", recFC.Code, bFC)
	}
	fcData, _ := bFC["data"].(map[string]any)
	fcWeb, isWebSlice := fcData["web"].([]any)
	if !isWebSlice || len(fcWeb) != 0 {
		t.Fatalf("/v2/search data.web = %#v (%T), want empty []any", fcData["web"], fcData["web"])
	}
}

func TestCompatSearchScopeAndWWWAuthenticate(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.handler.deps.ExecuteWebSearch = func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
		return &WebSearchResponse{Provider: "fts5", Query: req.Query, Results: nil}, nil
	}

	mcpOnly := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u1", Scopes: []string{"mcp:call"}}
	recSearchDenied, _ := doJSONReq(t, rte.handler, "POST", "/v2/search", map[string]any{"query": "q"}, nil, mcpOnly)
	wantReadChallenge := `Bearer error="insufficient_scope", scope="crawl:read"`
	if recSearchDenied.Code != http.StatusForbidden || recSearchDenied.Header().Get("WWW-Authenticate") != wantReadChallenge {
		t.Fatalf("POST /v2/search with mcp:call: code=%d hdr=%q, want 403 %q", recSearchDenied.Code, recSearchDenied.Header().Get("WWW-Authenticate"), wantReadChallenge)
	}

	readOnly := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u1", Scopes: []string{"crawl:read"}}
	recScrapeDenied, _ := doJSONReq(t, rte.handler, "POST", "/v2/scrape", map[string]any{"url": "https://example.com"}, nil, readOnly)
	wantFetchChallenge := `Bearer error="insufficient_scope", scope="crawl:fetch"`
	if recScrapeDenied.Code != http.StatusForbidden || recScrapeDenied.Header().Get("WWW-Authenticate") != wantFetchChallenge {
		t.Fatalf("POST /v2/scrape with crawl:read: code=%d hdr=%q, want 403 %q", recScrapeDenied.Code, recScrapeDenied.Header().Get("WWW-Authenticate"), wantFetchChallenge)
	}

	fetchOnly := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u1", Scopes: []string{"crawl:fetch"}}
	recSearchOK, _ := doJSONReq(t, rte.handler, "POST", "/v2/search", map[string]any{"query": "q"}, nil, fetchOnly)
	if recSearchOK.Code != http.StatusOK {
		t.Fatalf("POST /v2/search with crawl:fetch-only: code=%d, want 200", recSearchOK.Code)
	}
}

func TestAsyncAgentWithoutLLMReturns202Immediately(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	searchEntered := make(chan struct{}, 1)
	unblockSearch := make(chan struct{})
	var closeOnce sync.Once
	releaseSearch := func() { closeOnce.Do(func() { close(unblockSearch) }) }
	t.Cleanup(releaseSearch)

	rte.handler.deps.ExecuteWebSearch = func(ctx context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
		select {
		case searchEntered <- struct{}{}:
		default:
		}
		select {
		case <-unblockSearch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		var hit WebSearchHit
		hit.Title, hit.URL, hit.Snippet = "Pricing", "https://example.com/pricing", "Starter plan $10/mo."
		return &WebSearchResponse{
			Provider: "fts5",
			Query:    req.Query,
			Results:  []WebSearchHit{hit},
		}, nil
	}

	type resp struct {
		rec  *httptest.ResponseRecorder
		body map[string]any
	}
	done := make(chan resp, 1)
	go func() {
		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{
			"prompt": "find pricing",
			"async":  true,
		}, nil, nil)
		done <- resp{rec, body}
	}()

	var got resp
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		releaseSearch()
		<-done
		t.Fatal("POST /v1/agent async:true without LLM blocked waiting for initial web_search to complete")
	}

	if got.rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/agent async:true status=%d body=%+v, want 202", got.rec.Code, got.body)
	}
	agentID, _ := got.body["id"].(string)
	if agentID == "" {
		t.Fatalf("POST /v1/agent async:true missing id: %+v", got.body)
	}

	// While search is still blocked, the run must already be persisted and queryable as processing.
	select {
	case <-searchEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("background agent never started web_search")
	}
	recStatus, bodyStatus := doJSONReq(t, rte.handler, "GET", "/v1/agent/"+agentID, nil, nil, nil)
	if recStatus.Code != http.StatusOK || bodyStatus["status"] != "processing" {
		t.Fatalf("GET /v1/agent/%s while blocked: code=%d body=%+v, want 200 processing", agentID, recStatus.Code, bodyStatus)
	}

	releaseSearch()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		recFinal, bodyFinal := doJSONReq(t, rte.handler, "GET", "/v1/agent/"+agentID, nil, nil, nil)
		if recFinal.Code == http.StatusOK && bodyFinal["status"] != "processing" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("GET /v1/agent/%s did not leave processing after releasing search", agentID)
}

func TestHubLocalMCPToolsIncludeViaAndDurationMs(t *testing.T) {
	rte := newRouteTestEnv(t, http.DefaultClient)

	callTool := func(name string, args map[string]any, p *AuthPrincipal) map[string]any {
		t.Helper()
		rec, rpc := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		}, nil, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("MCP %s status=%d body=%s", name, rec.Code, rec.Body.String())
		}
		resObj, _ := rpc["result"].(map[string]any)
		content, _ := resObj["content"].([]any)
		if len(content) == 0 {
			t.Fatalf("MCP %s empty content: %+v", name, rpc)
		}
		first, _ := content[0].(map[string]any)
		var payload map[string]any
		if err := json.Unmarshal([]byte(strField(first["text"])), &payload); err != nil {
			t.Fatalf("MCP %s unmarshal payload: %v (raw=%q)", name, err, strField(first["text"]))
		}
		return payload
	}

	owner := &AuthPrincipal{Authenticated: true, IsOwner: true, Kind: "api_key", UserID: "owner", Scopes: []string{"*"}}
	artifactID := rte.handler.persistArtifact(context.Background(), "alpha beta Hello telemetry needle delta", "owner", "public")
	if artifactID == "" {
		t.Fatal("expected non-empty artifactId from persistArtifact")
	}

	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"list_agents", map[string]any{}},
		{"find_extractors", map[string]any{"query": "pypi", "limit": 3}},
		{"search_artifact", map[string]any{"artifactId": artifactID, "text": "Hello"}},
		{"search_collection", map[string]any{"collectionId": "docs", "query": "needle"}},
	} {
		payload := callTool(tc.name, tc.args, owner)
		if payload["via"] != "hub" {
			t.Fatalf("MCP %s expected via=hub, got %+v", tc.name, payload)
		}
		dur, ok := payload["durationMs"].(float64)
		if !ok || dur < 0 {
			t.Fatalf("MCP %s expected numeric durationMs >= 0, got %+v", tc.name, payload)
		}
	}

	// Non-owner member sees redacted fleet while still receiving via=hub and durationMs.
	member := &AuthPrincipal{Authenticated: true, IsOwner: false, Kind: "oauth", UserID: "member-1", Scopes: []string{"crawl:read", "mcp:call"}}
	memberFleet := callTool("list_agents", map[string]any{}, member)
	if memberFleet["via"] != "hub" {
		t.Fatalf("member list_agents expected via=hub, got %+v", memberFleet)
	}
	if _, ok := memberFleet["durationMs"].(float64); !ok {
		t.Fatalf("member list_agents expected numeric durationMs, got %+v", memberFleet)
	}
	if agents, _ := memberFleet["agents"].([]any); len(agents) != 0 || memberFleet["connected"] != float64(0) {
		t.Fatalf("member list_agents must redact agents list: %+v", memberFleet)
	}

	// fetch_url top-level durationMs uses at least wall-clock hub dispatch elapsed time when node reply reports 0.
	origDispatch := rte.handler.deps.DispatchFetch
	rte.handler.deps.DispatchFetch = func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		time.Sleep(15 * time.Millisecond)
		res := []crawl.Result{{
			ID: call.Requests[0].ID, URL: call.Requests[0].URL, Outcome: classify.OutcomeDNSNotFound,
			Problem: "domain does not exist (DNS NXDOMAIN)", DurationMs: 0,
		}}
		return crawl.FetchReply{
			DurationMs: 0,
			Results:    res,
			Summary:    crawl.Summarize(res),
		}, "agent:mock-1", http.StatusOK, nil
	}
	defer func() { rte.handler.deps.DispatchFetch = origDispatch }()
	nx := callTool("fetch_url", map[string]any{"url": "https://does-not-exist.invalid/"}, owner)
	if nx["outcome"] != "dns_not_found" {
		t.Fatalf("expected dns_not_found outcome, got %+v", nx)
	}
	if dur, ok := nx["durationMs"].(float64); !ok || dur < 10 {
		t.Fatalf("expected top-level durationMs >= 10ms when hub dispatch slept 15ms, got %+v", nx)
	}
}

func TestMCPAuditContracts(t *testing.T) {
	rte := newRouteTestEnv(t, http.DefaultClient)
	owner := &AuthPrincipal{Authenticated: true, IsOwner: true, Kind: "api_key", UserID: "owner", Scopes: []string{"*"}}

	callRaw := func(name string, args map[string]any) (map[string]any, bool, int) {
		t.Helper()
		rec, rpc := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		}, nil, owner)
		if rec.Code != http.StatusOK {
			t.Fatalf("MCP %s status=%d body=%s", name, rec.Code, rec.Body.String())
		}
		resObj, _ := rpc["result"].(map[string]any)
		isErr, _ := resObj["isError"].(bool)
		content, _ := resObj["content"].([]any)
		if len(content) == 0 {
			t.Fatalf("MCP %s empty content: %+v", name, rpc)
		}
		first, _ := content[0].(map[string]any)
		var payload map[string]any
		if err := json.Unmarshal([]byte(strField(first["text"])), &payload); err != nil {
			t.Fatalf("MCP %s expected JSON payload, got %q (%v)", name, strField(first["text"]), err)
		}
		return payload, isErr, len(content)
	}

	// 1. respectRobots: false (boolean and string "false") on scrape & fetch_url return structured robots_required JSON.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"scrape", map[string]any{"url": "https://example.com/", "respectRobots": false}},
		{"scrape", map[string]any{"url": "https://example.com/", "respectRobots": "false"}},
		{"fetch_url", map[string]any{"url": "https://example.com/", "respectRobots": false}},
	} {
		payload, isErr, blocks := callRaw(tc.tool, tc.args)
		if !isErr || blocks != 1 || payload["ok"] != false || payload["error"] != "robots_required" || payload["retryable"] != false || payload["via"] != "hub" {
			t.Fatalf("%s %v: expected clean robots_required JSON envelope, got isErr=%v blocks=%d payload=%+v", tc.tool, tc.args, isErr, blocks, payload)
		}
		if dur, ok := payload["durationMs"].(float64); !ok || dur < 0 {
			t.Fatalf("%s %v: missing numeric durationMs: %+v", tc.tool, tc.args, payload)
		}
	}

	// 2. catalog on unsupported non-storefront origin returns non-error ok:true, emptyReason:unsupported_storefront, retryable:false (no http_502).
	rte.mu.Lock()
	rte.mockHandler = func(req crawl.Request, _ crawl.Options) crawl.Result {
		if strings.Contains(req.URL, "/products.json") || strings.Contains(req.URL, "/wp-json/") {
			return crawl.Result{URL: req.URL, FinalURL: req.URL, Status: 404, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: "Not Found"}
		}
		return crawl.Result{URL: req.URL, FinalURL: req.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: "<html><body><h1>Example Domain</h1></body></html>"}
	}
	rte.mu.Unlock()
	catPayload, catErr, _ := callRaw("catalog", map[string]any{"url": "https://example.com/", "maxPages": 1})
	if catErr || catPayload["ok"] != true || catPayload["emptyReason"] != "unsupported_storefront" || catPayload["retryable"] != false || catPayload["error"] != nil {
		t.Fatalf("catalog unsupported_storefront expected non-error retryable=false, got isErr=%v payload=%+v", catErr, catPayload)
	}

	// 3. search_artifact supports query + offset aliases matching cursor pagination and emits nextCall.
	doc := "a ETag 1\nb ETag 2\nc ETag 3\nd ETag 4\ne ETag 5\n"
	artID := rte.handler.persistArtifact(context.Background(), doc, "owner", "public")
	p1, p1Err, p1Blocks := callRaw("search_artifact", map[string]any{"artifactId": artID, "query": "ETag", "limit": 2})
	if p1Err || p1Blocks != 1 || p1["nextCursor"] == nil || p1["nextCall"] == nil {
		t.Fatalf("search_artifact p1 failed: isErr=%v blocks=%d payload=%+v", p1Err, p1Blocks, p1)
	}
	p2Off, p2OffErr, p2OffBlocks := callRaw("search_artifact", map[string]any{"artifactId": artID, "query": "ETag", "limit": 2, "offset": 2})
	p2Cur, p2CurErr, _ := callRaw("search_artifact", map[string]any{"artifactId": artID, "query": "ETag", "limit": 2, "cursor": p1["nextCursor"]})
	if p2OffErr || p2CurErr || p2OffBlocks != 1 {
		t.Fatalf("search_artifact p2 failed: offErr=%v curErr=%v offBlocks=%d", p2OffErr, p2CurErr, p2OffBlocks)
	}
	offJSON, _ := json.Marshal(p2Off["matches"])
	curJSON, _ := json.Marshal(p2Cur["matches"])
	if string(offJSON) != string(curJSON) {
		t.Fatalf("search_artifact offset matches != cursor matches:\noff=%s\ncur=%s", offJSON, curJSON)
	}
}
