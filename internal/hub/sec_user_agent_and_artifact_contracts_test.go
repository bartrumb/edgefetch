package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestSECUserAgentAndArtifactContracts(t *testing.T) {
	// 1. SEC EDGAR User-Agent must not contain parenthesized (+https://...) URL while preserving contact,
	//    and non-SEC companyAPI calls must use the standard EdgeFetch User-Agent through DispatchFetch (robots.txt enforced).
	var gotSECUa, gotOtherUA string
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    req,
			}, nil
		}
		if strings.HasSuffix(req.URL.Hostname(), "sec.gov") {
			gotSECUa = req.Header.Get("User-Agent")
		} else {
			gotOtherUA = req.Header.Get("User-Agent")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Request:    req,
		}, nil
	})
	crawler := crawl.NewCrawler(rt, func(*url.URL) error { return nil }, crawl.DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	crawler.Sleep = func(context.Context, time.Duration) error { return nil }
	h := NewRouteHandler(RouteDeps{
		AllowURL:             func(*url.URL) error { return nil },
		HasBrowserCapability: func() bool { return true },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.ExecuteCallWithTrace(ctx, crawler, call, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil), "local", http.StatusOK, nil
		},
		Getenv: func(k string) string {
			if k == "SEC_CONTACT" {
				return "bot@edgefetch.dev"
			}
			return ""
		},
	})
	if body := h.companyAPI(context.Background(), "https://data.sec.gov/submissions/CIK0001477333.json", ""); body == "" {
		t.Fatalf("expected SEC companyAPI response")
	}
	if gotSECUa != extract.AllowlistedUserAgentProfiles["sec-edgar"] || strings.Contains(gotSECUa, "(+https://") {
		t.Fatalf("unexpected SEC EDGAR User-Agent: %q", gotSECUa)
	}
	if body := h.companyAPI(context.Background(), "https://data.sec.gov/submissions/CIK0001477333.json", "ops@example.com"); body == "" {
		t.Fatalf("expected SEC companyAPI response with operator contact")
	}
	if gotSECUa != "EdgeFetch (ops@example.com; sec-edgar-client)" {
		t.Fatalf("unexpected SEC EDGAR operator User-Agent: %q", gotSECUa)
	}
	if body := h.companyAPI(context.Background(), "https://api.github.com/orgs/cloudflare", ""); body == "" {
		t.Fatalf("expected GitHub companyAPI response")
	}
	if gotOtherUA != extract.DefaultPolicyUserAgent || strings.Contains(gotOtherUA, "EdgeFetch-Company-Profile") {
		t.Fatalf("unexpected non-SEC User-Agent: %q, want %q", gotOtherUA, extract.DefaultPolicyUserAgent)
	}

	// 2. summarizeHiring filters workplace mode labels like "Hybrid" / "Remote" out of hiring.locations.
	sum := summarizeHiring(map[string]any{
		"jobs": []jobs.StructuredJobRecord{
			{Title: "SWE", Source: "greenhouse", URL: "https://boards.greenhouse.io/acme/jobs/1", Locations: []string{"Hybrid", "San Francisco, CA", "Remote", "Austin, TX"}},
		},
	})
	if sum == nil || len(sum.Locations) != 2 || sum.Locations[0] != "Austin, TX" || sum.Locations[1] != "San Francisco, CA" {
		t.Fatalf("expected Hybrid/Remote stripped from hiring.locations, got %+v", sum)
	}

	// 3. Interact dead/closed session returns 404 session_not_found instead of 400 invalid_url,
	//    and an action error with keepSession:true keeps the session alive.
	ctx := context.Background()
	hInt := NewRouteHandler(RouteDeps{
		HasBrowserCapability: func() bool { return true },
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:        call.Requests[0].ID,
					URL:       call.Requests[0].URL,
					Status:    200,
					Outcome:   classify.OutcomeError,
					Problem:   "interact action 0 (click): selector_not_found",
					SessionID: "backend-live-1",
					ActionResults: []browser.ActionResult{{
						Index:   0,
						Type:    "click",
						Status:  "error",
						Warning: "selector_not_found",
					}},
				}},
			}, "agent:node-1", http.StatusOK, nil
		},
	})
	outErr, _, stErr := hInt.ExecuteInteract(ctx, map[string]any{
		"url":         "https://example.com/",
		"keepSession": true,
		"actions":     []any{map[string]any{"type": "click", "selector": "#missing"}},
	}, http.Header{}, "owner")
	if stErr == http.StatusOK || outErr["closed"] != false || strField(outErr["sessionId"]) == "" {
		t.Fatalf("expected action error with keepSession:true to keep session open, got status=%d body=%+v", stErr, outErr)
	}
	if _, hasActions := outErr["actions"]; !hasActions {
		t.Fatalf("expected failed action telemetry in actions[], got %+v", outErr)
	}

	// Closed/unknown sessionId with no URL returns 404 session_not_found.
	deadSID, _ := hInt.verifyOrMintInteractSession("", interactPrincipalKey(ctx, "owner"))
	out404, _, st404 := hInt.ExecuteInteract(ctx, map[string]any{"sessionId": deadSID}, http.Header{}, "owner")
	if st404 != http.StatusNotFound || out404["error"] != "session_not_found" || out404["closed"] != true {
		t.Fatalf("expected 404 session_not_found for dead session, got status=%d body=%+v", st404, out404)
	}

	// 4. scrape discoverLlmsTxt:false strips llms on cache hit, and maxChars caps html/rawHtml.
	llmsCalls := 0
	hScrape := NewRouteHandler(RouteDeps{
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			llmsCalls++
			if call.Requests[0].IfNoneMatch != "" {
				return crawl.FetchReply{Results: []crawl.Result{{ID: "scrape-1", URL: call.Requests[0].URL, Status: http.StatusNotModified, Outcome: classify.OutcomeOK}}}, "agent:node-1", http.StatusOK, nil
			}
			html := "<html><head><title>Doc</title></head><body><main><p>" + strings.Repeat("hello world ", 200) + "</p></main></body></html>"
			return crawl.FetchReply{Results: []crawl.Result{{
				ID:          "scrape-1",
				URL:         call.Requests[0].URL,
				FinalURL:    call.Requests[0].URL,
				Status:      200,
				Outcome:     classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8",
				ETag:        `"v1"`,
				Body:        html,
				Llms:        &extract.LlmsDiscovery{Found: true, LlmsTxtURL: "https://docs.example.com/llms.txt"},
			}}}, "agent:node-1", http.StatusOK, nil
		},
	})
	first, _, st1 := hScrape.ExecuteScrape(ctx, ScrapeRequest{URL: "https://docs.example.com/p", Formats: []any{"html"}}, http.Header{}, "owner")
	if st1 != http.StatusOK || first["llms"] == nil || first["originStatus"] != 200 || first["etag"] != `"v1"` {
		t.Fatalf("unexpected first scrape: status=%d body=%+v", st1, first)
	}
	// Second scrape omits maxAgeMs (defaults to conditional revalidation -> 304) and passes discoverLlmsTxt:false + maxChars:200 + formats:["html"].
	fFalse := false
	second, _, st2 := hScrape.ExecuteScrape(ctx, ScrapeRequest{
		URL: "https://docs.example.com/p", DiscoverLlmsTxt: &fFalse, MaxChars: 200, Formats: []any{"html"},
	}, http.Header{}, "owner")
	if st2 != http.StatusOK || second["cached"] != true || second["revalidated"] != true || second["originStatus"] != 304 {
		t.Fatalf("expected 304 conditional revalidation when maxAgeMs omitted, got status=%d body=%+v", st2, second)
	}
	if _, hasLlms := second["llms"]; hasLlms {
		t.Fatalf("discoverLlmsTxt:false must strip llms on cached/revalidated hit, got %+v", second["llms"])
	}
	if second["htmlTruncated"] != true || len(strField(second["html"])) > 200 {
		t.Fatalf("expected html capped to maxChars=200, got len=%d body=%+v", len(strField(second["html"])), second)
	}

	// 5. MCP read_artifact on a stored PNG returns a native MCP {type:"image"} content block.
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02,
	}
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)
	artID := h.persistArtifact(ctx, pngB64, "owner", "public")
	reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_artifact","arguments":{"artifactId":"` + artID + `","format":"image"}}}`
	httpReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(reqBody))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("MCP-Protocol-Version", "2025-11-25")
	rec := httptest.NewRecorder()
	h.HandleMCP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("MCP read_artifact image status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rpcResp struct {
		Result struct {
			Content []map[string]any `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("unmarshal MCP reply: %v", err)
	}
	if len(rpcResp.Result.Content) < 2 || rpcResp.Result.Content[1]["type"] != "image" || rpcResp.Result.Content[1]["mimeType"] != "image/png" || rpcResp.Result.Content[1]["data"] != pngB64 {
		t.Fatalf("expected native MCP image block in content[1], got %+v", rpcResp.Result.Content)
	}
	if strings.Contains(strField(rpcResp.Result.Content[0]["text"]), "_mcpImageData") {
		t.Fatalf("internal _mcpImageData must not leak into JSON text block: %s", rpcResp.Result.Content[0]["text"])
	}

	// 6. Larger-than-40KB PNG must be reassembled in full (never truncated), and >4 MiB auto-image falls back cleanly.
	bigPNG := make([]byte, 64*1024)
	copy(bigPNG, pngBytes)
	bigPNGB64 := base64.StdEncoding.EncodeToString(bigPNG)
	bigArtID := h.persistArtifact(ctx, bigPNGB64, "owner", "public")
	bigReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_artifact","arguments":{"artifactId":"`+bigArtID+`"}}}`))
	bigReq.Header.Set("Content-Type", "application/json")
	bigReq.Header.Set("MCP-Protocol-Version", "2025-11-25")
	bigRec := httptest.NewRecorder()
	h.HandleMCP(bigRec, bigReq)
	var bigResp struct {
		Result struct {
			Content []map[string]any `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bigRec.Body.Bytes(), &bigResp); err != nil {
		t.Fatalf("unmarshal big image MCP reply: %v", err)
	}
	if len(bigResp.Result.Content) < 2 || bigResp.Result.Content[1]["type"] != "image" || bigResp.Result.Content[1]["data"] != bigPNGB64 {
		t.Fatalf("expected full %d-char base64 image block without truncation, got content=%d", len(bigPNGB64), len(bigResp.Result.Content))
	}

	hugePNG := make([]byte, 4*1024*1024+1024)
	copy(hugePNG, pngBytes)
	hugeArtID := h.persistArtifact(ctx, base64.StdEncoding.EncodeToString(hugePNG), "owner", "public")
	hugeReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_artifact","arguments":{"artifactId":"`+hugeArtID+`"}}}`))
	hugeReq.Header.Set("Content-Type", "application/json")
	hugeReq.Header.Set("MCP-Protocol-Version", "2025-11-25")
	hugeRec := httptest.NewRecorder()
	h.HandleMCP(hugeRec, hugeReq)
	var hugeResp struct {
		Result struct {
			Content []map[string]any `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(hugeRec.Body.Bytes(), &hugeResp); err != nil {
		t.Fatalf("unmarshal huge image MCP reply: %v", err)
	}
	if len(hugeResp.Result.Content) != 1 || hugeResp.Result.Content[0]["type"] != "text" {
		t.Fatalf("expected >4 MiB auto image read to fall back to text page, got %+v", hugeResp.Result.Content)
	}
}
