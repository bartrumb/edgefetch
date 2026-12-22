package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
)

func TestScrapeProvenanceFreshnessHTMLDedupeAndMediaJSONLD(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	const (
		guideURL = "https://docs.example.com/guide/"
		guideMD  = "https://docs.example.com/guide/index.md"
		staleURL = "https://docs.example.com/stale-guide/"
		staleMD  = "https://docs.example.com/stale-guide/index.md"
		talksURL = "https://docs.example.com/talks/"
	)

	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case guideURL:
			return crawl.Result{
				URL: guideURL, FinalURL: guideURL, Status: 200, Outcome: classify.OutcomeOK,
				ContentType:  "text/html; charset=utf-8",
				ETag:         `W/"html-1"`,
				LastModified: "Mon, 01 Jan 2026 00:00:00 GMT",
				ResponseHeaders: map[string]string{
					"etag":            `W/"html-1"`,
					"last-modified":   "Mon, 01 Jan 2026 00:00:00 GMT",
					"cache-control":   "public, max-age=300",
					"cf-cache-status": "HIT",
					"age":             "42",
				},
				Body:     `<!doctype html><html><head><title>Guide</title></head><body><main><h1>Guide</h1><p>Origin HTML content.</p></main></body></html>`,
				Markdown: "# Guide\n\nCompanion markdown body from index.md.",
				Llms: &extract.LlmsDiscovery{
					Found:                 true,
					CompanionMdURL:        guideMD,
					UsedCompanionMd:       true,
					CompanionContentType:  "text/markdown; charset=utf-8",
					CompanionETag:         `W/"md-9"`,
					CompanionLastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
					CompanionSHA256:       "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				},
			}
		case staleURL:
			return crawl.Result{
				URL: staleURL, FinalURL: staleURL, Status: 200, Outcome: classify.OutcomeOK,
				ContentType:  "text/html; charset=utf-8",
				ETag:         `W/"html-fresh"`,
				LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				ResponseHeaders: map[string]string{
					"etag":            `W/"html-fresh"`,
					"last-modified":   "Wed, 22 Apr 2026 12:00:00 GMT",
					"cache-control":   "public, max-age=300",
					"cf-cache-status": "HIT",
					"age":             "42",
				},
				Body: `<!doctype html><html><head><title>Guide</title></head><body><main><h1>Guide</h1><p>Fresh live HTML body with April update.</p></main></body></html>`,
				Llms: &extract.LlmsDiscovery{
					Found:                 true,
					CompanionMdURL:        staleMD,
					UsedCompanionMd:       false,
					CompanionStale:        true,
					CompanionLastModified: "Mon, 01 Jan 2026 00:00:00 GMT",
					CompanionSHA256:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				},
			}
		case talksURL:
			return crawl.Result{
				URL: talksURL, FinalURL: talksURL, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8",
				Body: `<!doctype html><html><head><title>Talks</title>
					<script type="application/ld+json">{"@context":"https://schema.org","@type":"VideoObject","name":"Embedded Talk","url":"https://www.youtube.com/watch?v=demo1","datePublished":"2023-06-25","publisher":{"@type":"Organization","name":"External Venue"}}</script>
				</head><body><main><h1>Talks</h1><p>Overview of engineering talks and architecture reviews.</p></main></body></html>`,
			}
		default:
			return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: `<html><body><main><h1>Default</h1></main></body></html>`}
		}
	}

	// 1. Fresh companion Markdown surfaces explicit top-level provenance and actual markdown contentType + hashes.
	outComp, _, stComp := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: guideURL}, http.Header{}, "owner")
	if stComp != 200 || outComp["sourceUsed"] != "companion_markdown" || outComp["sourceUrl"] != guideMD {
		t.Fatalf("companion provenance missing: status=%d sourceUsed=%v sourceUrl=%v", stComp, outComp["sourceUsed"], outComp["sourceUrl"])
	}
	if ct := strField(outComp["contentType"]); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("companion contentType = %q, want text/markdown*", ct)
	}
	if strField(outComp["companionSha256"]) == "" || strField(outComp["originSha256"]) == "" || outComp["companionSha256"] == outComp["originSha256"] {
		t.Fatalf("companion/origin hashes missing or equal: comp=%v orig=%v", outComp["companionSha256"], outComp["originSha256"])
	}
	compMeta, _ := outComp["metadata"].(map[string]any)
	if compMeta["originContentType"] != "text/html; charset=utf-8" || compMeta["etag"] != `W/"md-9"` || compMeta["originEtag"] != `W/"html-1"` {
		t.Fatalf("companion metadata mismatch: %+v", compMeta)
	}

	// 2. Stale companion Markdown falls back to live origin_html with freshness metadata & warning.
	outStale, _, stStale := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: staleURL}, http.Header{}, "owner")
	if stStale != 200 || outStale["sourceUsed"] != "origin_html" || outStale["sourceUrl"] != staleURL {
		t.Fatalf("stale fallback provenance mismatch: status=%d sourceUsed=%v sourceUrl=%v", stStale, outStale["sourceUsed"], outStale["sourceUrl"])
	}
	if !strings.Contains(strField(outStale["markdown"]), "April update") {
		t.Fatalf("stale fallback did not return live HTML markdown: %q", strField(outStale["markdown"]))
	}
	staleMeta, _ := outStale["metadata"].(map[string]any)
	if staleMeta["etag"] != `W/"html-fresh"` || staleMeta["lastModified"] != "Wed, 22 Apr 2026 12:00:00 GMT" ||
		staleMeta["cacheControl"] != "public, max-age=300" || staleMeta["upstreamCacheStatus"] != "HIT" || staleMeta["age"] != "42" {
		t.Fatalf("freshness headers missing in scrape.metadata: %+v", staleMeta)
	}
	warnJSON, _ := json.Marshal(outStale["warnings"])
	if !strings.Contains(string(warnJSON), "older than origin HTML") {
		t.Fatalf("expected stale companion warning, got %s", string(warnJSON))
	}

	// 3. formats: ["html"] returns only html (not rawHtml); ["html", "rawHtml"] deduplicates identical payloads.
	onlyMainFalse := false
	outHTMLOnly, _, _ := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: staleURL, Formats: []any{"html"}, OnlyMainContent: &onlyMainFalse, NoCache: true,
	}, http.Header{}, "owner")
	if strField(outHTMLOnly["html"]) == "" {
		t.Fatalf("expected html field when formats=[html]: %+v", outHTMLOnly)
	}
	if _, hasRaw := outHTMLOnly["rawHtml"]; hasRaw {
		t.Fatalf("formats=[html] must not include duplicate rawHtml")
	}
	outBothHTML, _, _ := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: staleURL, Formats: []any{"html", "rawHtml"}, OnlyMainContent: &onlyMainFalse, NoCache: true,
	}, http.Header{}, "owner")
	if strField(outBothHTML["html"]) == "" || outBothHTML["rawHtmlSameAsHtml"] != true {
		t.Fatalf("identical html+rawHtml should set rawHtmlSameAsHtml=true: %+v", outBothHTML)
	}
	if _, hasRaw := outBothHTML["rawHtml"]; hasRaw {
		t.Fatalf("identical html+rawHtml should omit duplicate rawHtml payload")
	}

	// 4. Embedded VideoObject does not leak publishedTime or siteName into scrape.metadata.
	outTalks, _, stTalks := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: talksURL}, http.Header{}, "owner")
	if stTalks != 200 {
		t.Fatalf("talks scrape failed: %d %+v", stTalks, outTalks)
	}
	talksMeta, _ := outTalks["metadata"].(map[string]any)
	if strField(talksMeta["publishedTime"]) != "" || strField(talksMeta["siteName"]) != "" {
		t.Fatalf("embedded VideoObject leaked into scrape.metadata: %+v", talksMeta)
	}
	if !strings.Contains(strField(outTalks["markdown"]), "architecture reviews") {
		t.Fatalf("talks page prose lost: %q", strField(outTalks["markdown"]))
	}
}

func TestMCPMultiURLScrapeSharedBudgetAndRobotsGuard(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	const (
		u1 = "https://docs.example.com/a"
		u2 = "https://docs.example.com/b"
		u3 = "https://docs.example.com/long"
	)
	longBody := strings.Repeat("Architecture review paragraph with concrete engineering measurements. ", 900)
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case u1:
			return crawl.Result{URL: u1, FinalURL: u1, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: `<html><body><main><h1>Page A</h1><p>Short page alpha.</p></main></body></html>`}
		case u2:
			return crawl.Result{URL: u2, FinalURL: u2, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: `<html><body><main><h1>Page B</h1><p>Short page beta.</p></main></body></html>`}
		case u3:
			return crawl.Result{URL: u3, FinalURL: u3, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: `<html><body><main><h1>Long Page</h1><p>` + longBody + `</p></main></body></html>`}
		default:
			return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}

	// MCP tools/call scrape with urls[] and shared 40,000-char inline budget.
	rec, reply := doJSONReq(t, rte.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 42, "method": "tools/call",
		"params": map[string]any{
			"name": "scrape",
			"arguments": map[string]any{
				"urls":     []string{u1, u2, u3},
				"maxChars": 40000,
			},
		},
	}, nil, nil)
	if rec.Code != 200 {
		t.Fatalf("MCP multi-URL scrape HTTP %d: %+v", rec.Code, reply)
	}
	resObj, _ := reply["result"].(map[string]any)
	if resObj["isError"] == true {
		t.Fatalf("MCP multi-URL scrape returned isError=true: %+v", resObj)
	}
	sc, _ := resObj["structuredContent"].(map[string]any)
	if sc == nil {
		// Fall back to parsing text content JSON when structuredContent is omitted.
		contentArr, _ := resObj["content"].([]any)
		if len(contentArr) > 0 {
			first, _ := contentArr[0].(map[string]any)
			_ = json.Unmarshal([]byte(strField(first["text"])), &sc)
		}
	}
	if sc["ok"] != true || sc["total"] != float64(3) || sc["succeeded"] != float64(3) {
		t.Fatalf("unexpected multi-URL scrape envelope: %+v", sc)
	}
	items, _ := sc["results"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 results, got %d", len(items))
	}
	r0, _ := items[0].(map[string]any)
	r1, _ := items[1].(map[string]any)
	r2, _ := items[2].(map[string]any)
	if r0["truncated"] == true || r1["truncated"] == true {
		t.Fatalf("short pages must not be truncated: r0=%v r1=%v", r0["truncated"], r1["truncated"])
	}
	if !strings.Contains(strField(r0["markdown"]), "Short page alpha") || !strings.Contains(strField(r1["markdown"]), "Short page beta") {
		t.Fatalf("short page markdown missing: r0=%q r1=%q", strField(r0["markdown"]), strField(r1["markdown"]))
	}
	if r2["truncated"] != true || strField(r2["markdownArtifactId"]) == "" || r2["nextOffset"] == nil {
		t.Fatalf("long page must spill over to markdownArtifactId + nextOffset: truncated=%v markdownArtifactId=%v nextOffset=%v", r2["truncated"], r2["markdownArtifactId"], r2["nextOffset"])
	}
	if len(strField(r0["markdown"]))+len(strField(r1["markdown"]))+len(strField(r2["markdown"])) > 40500 {
		t.Fatalf("shared inline markdown budget exceeded: total=%d", len(strField(r0["markdown"]))+len(strField(r1["markdown"]))+len(strField(r2["markdown"])))
	}

	// robots_bypass_hosts enforcement in internal/mcpserver must check EVERY URL in scrape.urls[].
	plan := mcpserver.Open(mcpserver.Request{
		Caller: mcpserver.Caller{UserID: "owner", Role: "owner", Scopes: []string{"crawl:fetch"}},
		Hub:    mcpserver.Hub{Name: "test", Version: "2.9.4", Origin: "https://hub.example.com", Tools: []string{"scrape"}},
	}, []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"scrape","arguments":{"urls":["https://allowed.example.com/a","https://forbidden.example.com/b"],"respectRobots":false}}}`))
	if len(plan.Steps) != 1 || plan.Steps[0].Call == nil {
		t.Fatalf("expected planned scrape call, got %+v", plan)
	}
	if ans := plan.Steps[0].Call.RefuseSites([]string{"allowed.example.com"}); ans == nil || !ans.Failed {
		t.Fatalf("expected robots bypass refusal when second URL in urls[] is not allowlisted, got %+v", ans)
	}
}
