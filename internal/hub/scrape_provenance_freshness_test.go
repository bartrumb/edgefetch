package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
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

type rewriteHostRT struct {
	base *url.URL
	rt   http.RoundTripper
}

func (r rewriteHostRT) RoundTrip(req *http.Request) (*http.Response, error) {
	cp := req.Clone(req.Context())
	cp.URL.Scheme = r.base.Scheme
	cp.URL.Host = r.base.Host
	return r.rt.RoundTrip(cp)
}

func TestPR658ReviewV2FreshnessProvenanceAndMultiURLHardening(t *testing.T) {
	// 1. Live crawl.NewCrawler -> extractSafeResponseHeaders -> scrape.metadata (age + x-vercel-cache).
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fresh":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `W/"live-1"`)
			w.Header().Set("Last-Modified", "Wed, 22 Apr 2026 12:00:00 GMT")
			w.Header().Set("Cache-Control", "public, max-age=120")
			w.Header().Set("Age", "142")
			w.Header().Set("X-Vercel-Cache", "HIT")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Fresh</title></head><body><main><h1>Fresh</h1><p>Live freshness headers test page with enough words.</p></main></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	realCrawler := crawl.NewCrawler(rewriteHostRT{base: srvURL, rt: srv.Client().Transport}, func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0", discardLog)
	defer func() { _ = realCrawler.Close() }()

	rteLive := newRouteTestEnv(t, nil)
	rteLive.mockHandler = func(rq crawl.Request, opts crawl.Options) crawl.Result {
		opts.IncludeBody = true
		opts.PauseMs = 1
		opts.RespectRobots = crawl.Bool(false)
		res := realCrawler.Run(context.Background(), []crawl.Request{rq}, opts)
		return res[0]
	}
	outFresh, _, stFresh := rteLive.handler.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:             "https://cdn.example.com/fresh",
		DiscoverLlmsTxt: crawl.Bool(false),
	}, http.Header{}, "owner")
	if stFresh != 200 {
		t.Fatalf("live freshness scrape status=%d body=%+v", stFresh, outFresh)
	}
	freshMeta, _ := outFresh["metadata"].(map[string]any)
	if strField(freshMeta["age"]) != "142" || strField(freshMeta["upstreamCacheStatus"]) != "HIT" {
		t.Fatalf("live crawl stripped freshness headers: age=%v upstreamCacheStatus=%v meta=%+v", freshMeta["age"], freshMeta["upstreamCacheStatus"], freshMeta)
	}

	// 2. Provenance accuracy when readAlternate skips companion .md (renderMode=always),
	//    <link rel="alternate" type="text/markdown"> fresh + stale, CompanionStale hashes, and redactPii.
	const (
		renderURL  = "https://docs.example.com/render-case/"
		renderMD   = "https://docs.example.com/render-case/index.md"
		altFreshU  = "https://docs.example.com/posts/5551234567/guide"
		altFreshMD = "https://docs.example.com/posts/5551234567/guide.md"
		altStaleU  = "https://docs.example.com/alt-stale/guide"
		altStaleMD = "https://docs.example.com/alt-stale/guide.md"
		staleLlmU  = "https://docs.example.com/llms-stale/"
		staleLlmMD = "https://docs.example.com/llms-stale/index.md"
	)
	rte := newRouteTestEnv(t, nil)
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case renderURL:
			return crawl.Result{
				URL: renderURL, FinalURL: renderURL, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", Rendered: true,
				Body:     `<!doctype html><html><head><title>Rendered</title></head><body><main><h1>Rendered</h1><p>Browser rendered HTML body text.</p></main></body></html>`,
				Markdown: "# Rendered\n\nStale or skipped companion markdown.",
				Llms: &extract.LlmsDiscovery{
					Found: true, CompanionMdURL: renderMD, UsedCompanionMd: true,
					CompanionContentType: "text/markdown; charset=utf-8", CompanionSHA256: strings.Repeat("c", 64),
				},
			}
		case altFreshU:
			return crawl.Result{
				URL: altFreshU, FinalURL: altFreshU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", LastModified: "Mon, 01 Jan 2026 00:00:00 GMT",
				Body: `<!doctype html><html><head><title>Alt Guide</title><link rel="alternate" type="text/markdown" href="/posts/5551234567/guide.md"></head><body><main><h1>Alt Guide</h1><p>Origin HTML content.</p></main></body></html>`,
			}
		case altFreshMD:
			return crawl.Result{
				URL: altFreshMD, FinalURL: altFreshMD, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8", ETag: `W/"alt-md-1"`, LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				Body: "# Alt Guide\n\nClean alternate markdown document with enough length for selection.",
			}
		case altStaleU:
			return crawl.Result{
				URL: altStaleU, FinalURL: altStaleU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				Body: `<!doctype html><html><head><title>Stale Alt</title><link rel="alternate" type="text/markdown" href="/alt-stale/guide.md"></head><body><main><h1>Stale Alt</h1><p>Fresh live HTML paragraph that must win.</p></main></body></html>`,
			}
		case altStaleMD:
			return crawl.Result{
				URL: altStaleMD, FinalURL: altStaleMD, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8", LastModified: "Mon, 01 Jan 2026 00:00:00 GMT",
				Body: "# Stale Alt\n\nOutdated alternate markdown copy from January.",
			}
		case staleLlmU:
			return crawl.Result{
				URL: staleLlmU, FinalURL: staleLlmU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				Body: `<!doctype html><html><head><title>Stale LLMs</title></head><body><main><h1>Stale LLMs</h1><p>Live origin HTML wins over stale llms companion.</p></main></body></html>`,
				Llms: &extract.LlmsDiscovery{
					Found: true, CompanionMdURL: staleLlmMD, UsedCompanionMd: false, CompanionStale: true,
					CompanionLastModified: "Mon, 01 Jan 2026 00:00:00 GMT", CompanionSHA256: strings.Repeat("d", 64),
				},
			}
		default:
			return crawl.Result{
				URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8",
				Body:        `<html><body><main><h1>Item</h1><p>` + strings.Repeat("Engineering benchmark paragraph with real content. ", 60) + `</p></main></body></html>`,
			}
		}
	}

	// 2a: renderMode=always skips readAlternate -> sourceUsed must honestly be origin_html!
	outRender, _, stRender := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: renderURL, RenderMode: "always"}, http.Header{}, "owner")
	if stRender != 200 || outRender["sourceUsed"] != "origin_html" || outRender["sourceUrl"] != renderURL || !strings.Contains(strField(outRender["contentType"]), "text/html") {
		t.Fatalf("renderMode=always lied about provenance: status=%d sourceUsed=%v sourceUrl=%v ct=%v", stRender, outRender["sourceUsed"], outRender["sourceUrl"], outRender["contentType"])
	}

	// 2b: fresh <link rel="alternate" type="text/markdown"> + redactPii must not corrupt sourceUrl or hashes.
	outAltFresh, _, stAltFresh := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: altFreshU, RedactPII: true}, http.Header{}, "owner")
	if stAltFresh != 200 || outAltFresh["sourceUsed"] != "companion_markdown" || outAltFresh["sourceUrl"] != altFreshMD {
		t.Fatalf("fresh <link alternate> provenance/redaction mismatch: status=%d sourceUsed=%v sourceUrl=%v", stAltFresh, outAltFresh["sourceUsed"], outAltFresh["sourceUrl"])
	}
	altFreshMeta, _ := outAltFresh["metadata"].(map[string]any)
	if !strings.Contains(strField(outAltFresh["contentType"]), "text/markdown") || strField(altFreshMeta["originContentType"]) != "text/html; charset=utf-8" {
		t.Fatalf("fresh <link alternate> contentType/originContentType mismatch: ct=%v meta=%+v", outAltFresh["contentType"], altFreshMeta)
	}
	if len(strField(outAltFresh["originSha256"])) != 64 || len(strField(outAltFresh["companionSha256"])) != 64 {
		t.Fatalf("fresh <link alternate> hashes missing or corrupted by redactPii: origin=%q companion=%q", outAltFresh["originSha256"], outAltFresh["companionSha256"])
	}

	// 2c: stale <link rel="alternate" type="text/markdown"> keeps live HTML, warns, and exposes both hashes.
	outAltStale, _, stAltStale := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: altStaleU}, http.Header{}, "owner")
	if stAltStale != 200 || outAltStale["sourceUsed"] != "origin_html" || !strings.Contains(strField(outAltStale["markdown"]), "Fresh live HTML paragraph") {
		t.Fatalf("stale <link alternate> must keep live HTML: status=%d sourceUsed=%v md=%q", stAltStale, outAltStale["sourceUsed"], outAltStale["markdown"])
	}
	if len(strField(outAltStale["originSha256"])) != 64 || len(strField(outAltStale["companionSha256"])) != 64 {
		t.Fatalf("stale <link alternate> must expose originSha256 & companionSha256: origin=%q companion=%q", outAltStale["originSha256"], outAltStale["companionSha256"])
	}
	if !strings.Contains(strings.Join(stringSliceField(outAltStale["warnings"]), " "), "older than origin HTML") {
		t.Fatalf("stale <link alternate> missing warning: %+v", outAltStale["warnings"])
	}

	// 2d: CompanionStale from llms.txt also exposes originSha256 and companionSha256.
	outStaleLlm, _, stStaleLlm := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: staleLlmU}, http.Header{}, "owner")
	if stStaleLlm != 200 || outStaleLlm["sourceUsed"] != "origin_html" || len(strField(outStaleLlm["originSha256"])) != 64 || strField(outStaleLlm["companionSha256"]) != strings.Repeat("d", 64) {
		t.Fatalf("llms CompanionStale must expose originSha256 & companionSha256: status=%d origin=%q companion=%q", stStaleLlm, outStaleLlm["originSha256"], outStaleLlm["companionSha256"])
	}

	// 3. Multi-URL water-filling fairness (10 long pages, maxChars=5000 -> no item starved to 1 char),
	//    visibility:"private" on outer envelope, and If-None-Match stripped on sub-calls.
	tenURLs := make([]string, 10)
	for i := range tenURLs {
		tenURLs[i] = "https://docs.example.com/fair/" + string(rune('a'+i))
	}
	// Warm cache on first URL so it has an ETag for If-None-Match test.
	firstWarm, _, _ := rte.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: tenURLs[0]}, http.Header{}, "owner")
	warmETag := strField(firstWarm["_etag"])

	inmHdr := map[string]string{}
	if warmETag != "" {
		inmHdr["If-None-Match"] = warmETag
	}
	recFair, outFair := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"urls":       tenURLs,
		"maxChars":   5000,
		"visibility": "private",
	}, inmHdr, nil)
	if recFair.Code != 200 || outFair["visibility"] != "private" || outFair["succeeded"] != float64(10) {
		t.Fatalf("multi-URL private/fairness/INM failed: code=%d visibility=%v succeeded=%v body=%+v", recFair.Code, outFair["visibility"], outFair["succeeded"], outFair)
	}
	fairResults, _ := outFair["results"].([]any)
	for i, raw := range fairResults {
		item, _ := raw.(map[string]any)
		if item["ok"] != true || len(strField(item["markdown"])) < 300 {
			t.Fatalf("item %d starved or failed under water-filling (len=%d ok=%v)", i, len(strField(item["markdown"])), item["ok"])
		}
	}

	// 4. Pure-Go REST preflight parity: empty urls:[], url+urls:[], and multi-URL screenshot refusal.
	recBoth, outBoth := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"url":  "https://docs.example.com/a",
		"urls": []string{},
	}, nil, nil)
	if recBoth.Code != 400 || outBoth["error"] != "invalid_input" {
		t.Fatalf("url+urls:[] expected 400 invalid_input, got %d %+v", recBoth.Code, outBoth)
	}
	recEmpty, outEmpty := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{},
	}, nil, nil)
	if recEmpty.Code != 400 || outEmpty["error"] != "invalid_urls" {
		t.Fatalf("urls:[] expected 400 invalid_urls, got %d %+v", recEmpty.Code, outEmpty)
	}
	recShot, outShot := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"urls":    []string{"https://docs.example.com/a"},
		"formats": []string{"markdown", "screenshot"},
	}, nil, nil)
	if recShot.Code != 400 || outShot["error"] != "screenshot_not_supported_for_multi_url" {
		t.Fatalf("multi-URL screenshot expected 400 screenshot_not_supported_for_multi_url, got %d %+v", recShot.Code, outShot)
	}

	// 5. v3 parity: MCP multi-URL actions refusal, Pure-Go empty-element urls refusal,
	//    truncated adapter item must not re-inject unrequested "text", and stale llms+<link alternate> dedupe.
	actPlan := mcpserver.Open(mcpserver.Request{
		Caller: mcpserver.Caller{UserID: "owner", Role: "owner", Scopes: []string{"crawl:fetch"}},
		Hub:    mcpserver.Hub{Name: "test", Version: "2.9.4", Origin: "https://hub.example.com", Tools: []string{"scrape"}},
	}, []byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"scrape","arguments":{"urls":["https://docs.example.com/a"],"actions":[{"type":"wait"}]}}}`))
	actReplyJSON, _ := json.Marshal(actPlan.Steps[0].Answer)
	if len(actPlan.Steps) != 1 || actPlan.Steps[0].Answer == nil || !strings.Contains(string(actReplyJSON), "actions_not_supported_for_multi_url") {
		t.Fatalf("MCP multi-URL actions must refuse with actions_not_supported_for_multi_url, got %s", actReplyJSON)
	}
	recBlank, outBlank := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{"https://docs.example.com/a", "   "},
	}, nil, nil)
	if recBlank.Code != 400 || outBlank["error"] != "invalid_urls" {
		t.Fatalf("blank element in urls[] expected 400 invalid_urls, got %d %+v", recBlank.Code, outBlank)
	}

	// Truncated adapter/alternate item under default formats:["markdown"] must not re-inject unrequested "text".
	rteProj := newRouteTestEnv(t, nil)
	const (
		ocrU   = "https://docs.example.com/ocr-long"
		ocrAlt = "https://docs.example.com/ocr-long.md"
	)
	rteProj.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		if rq.URL == ocrAlt {
			return crawl.Result{
				URL: ocrAlt, FinalURL: ocrAlt, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8",
				Body:        "# Structured Adapter\n\n" + strings.Repeat("Structured adapter markdown line with concrete data. ", 120),
			}
		}
		return crawl.Result{
			URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
			ContentType: "text/html; charset=utf-8",
			Body:        `<!doctype html><html><head><title>OCR</title><link rel="alternate" type="text/markdown" href="/ocr-long.md"></head><body><main><h1>OCR</h1><p>Short HTML.</p></main></body></html>`,
		}
	}
	recProj, outProj := doJSONReq(t, rteProj.handler, "POST", "/v1/scrape", map[string]any{
		"urls":     []string{ocrU},
		"maxChars": 500,
	}, nil, nil)
	if recProj.Code != 200 {
		t.Fatalf("multi-URL adapter projection status=%d body=%+v", recProj.Code, outProj)
	}
	projItems, _ := outProj["results"].([]any)
	proj0, _ := projItems[0].(map[string]any)
	if _, hasText := proj0["text"]; hasText {
		t.Fatalf("truncated multi-URL adapter item re-injected unrequested text field: keys=%+v", proj0)
	}

	// Stale llms.txt companion + same <link rel="alternate"> must fetch alternate 0 times and warn once;
	// stale llms.txt + DIFFERENT fresh <link rel="alternate"> must serve companion_markdown without false HTML warning.
	const (
		dupStaleU  = "https://docs.example.com/dup-stale/"
		dupStaleMD = "https://docs.example.com/dup-stale/index.md"
		altWinU    = "https://docs.example.com/alt-win/"
		altWinOld  = "https://docs.example.com/alt-win/old.md"
		altWinNew  = "https://docs.example.com/alt-win/fresh.md"
	)
	dupAltFetches := 0
	rteDup := newRouteTestEnv(t, nil)
	rteDup.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case dupStaleU:
			return crawl.Result{
				URL: dupStaleU, FinalURL: dupStaleU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				Body: `<!doctype html><html><head><title>Dup</title><link rel="alternate" type="text/markdown" href="/dup-stale/index.md"></head><body><main><h1>Dup</h1><p>Live origin HTML body.</p></main></body></html>`,
				Llms: &extract.LlmsDiscovery{
					Found: true, CompanionMdURL: dupStaleMD, CompanionStale: true,
					CompanionLastModified: "Mon, 01 Jan 2026 00:00:00 GMT", CompanionSHA256: strings.Repeat("e", 64),
				},
			}
		case dupStaleMD:
			dupAltFetches++
			return crawl.Result{
				URL: dupStaleMD, FinalURL: dupStaleMD, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8", LastModified: "Mon, 01 Jan 2026 00:00:00 GMT",
				Body: "# Dup\n\nStale duplicate markdown copy.",
			}
		case altWinU:
			return crawl.Result{
				URL: altWinU, FinalURL: altWinU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				Body: `<!doctype html><html><head><title>AltWin</title><link rel="alternate" type="text/markdown" href="/alt-win/fresh.md"></head><body><main><h1>AltWin</h1><p>Origin HTML.</p></main></body></html>`,
				Llms: &extract.LlmsDiscovery{
					Found: true, CompanionMdURL: altWinOld, CompanionStale: true,
					CompanionLastModified: "Mon, 01 Jan 2026 00:00:00 GMT", CompanionSHA256: strings.Repeat("f", 64),
				},
			}
		case altWinNew:
			return crawl.Result{
				URL: altWinNew, FinalURL: altWinNew, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8", LastModified: "Thu, 23 Apr 2026 12:00:00 GMT",
				Body: "# AltWin\n\nFresh alternate markdown file with plenty of content for selection.",
			}
		default:
			return crawl.Result{URL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}
	outDup, _, stDup := rteDup.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: dupStaleU}, http.Header{}, "owner")
	if stDup != 200 || dupAltFetches != 0 || len(stringSliceField(outDup["warnings"])) != 1 {
		t.Fatalf("same stale llms+<link alternate> should fetch 0 times and warn once: st=%d fetches=%d warnings=%+v", stDup, dupAltFetches, outDup["warnings"])
	}
	outWin, _, stWin := rteDup.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: altWinU}, http.Header{}, "owner")
	if stWin != 200 || outWin["sourceUsed"] != "companion_markdown" || strings.Contains(strings.Join(stringSliceField(outWin["warnings"]), " "), "served live origin HTML instead") {
		t.Fatalf("fresh <link alternate> winning over stale llms must not warn 'served live origin HTML instead': st=%d sourceUsed=%v warnings=%+v", stWin, outWin["sourceUsed"], outWin["warnings"])
	}

	// 4. Multi-URL single format projection:
	//    (a) formats:["markdown","text"] with maxChars must decode HTML entities once (matching single-URL scrape),
	//    (b) formats:["changeTracking"] must omit text/markdown while ["changeTracking","text"] preserves text,
	//    (c) formats:["text"] (without "markdown") on an adapter item must still enforce maxChars and report inlineCharsUsed.
	const (
		entU  = "https://docs.example.com/entities-long"
		jsonU = "https://docs.example.com/records-change.json"
	)
	entMD := "# Entities\n\n```txt\n&amp;copy;\n```\n\n" +
		strings.Repeat("Padding text for budget truncation across multi-url scrape. ", 25)
	bigJSON := `{"items":[` + strings.Repeat(`{"name":"widget","detail":"structured payload item"},`, 40) + `{"name":"last","detail":"end"}]}`
	rteFmt := newRouteTestEnv(t, nil)
	rteFmt.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case entU:
			return crawl.Result{
				URL: entU, FinalURL: entU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8", Body: entMD, Markdown: entMD, Text: entMD,
			}
		case jsonU:
			return crawl.Result{
				URL: jsonU, FinalURL: jsonU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "application/json", Body: bigJSON,
			}
		default:
			return crawl.Result{URL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}
	recSingleEnt, outSingleEnt := doJSONReq(t, rteFmt.handler, "POST", "/v1/scrape", map[string]any{
		"url": entU, "formats": []string{"markdown", "text"}, "maxChars": 500, "noCache": true,
	}, nil, nil)
	recMultiEnt, outMultiEnt := doJSONReq(t, rteFmt.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{entU}, "formats": []string{"markdown", "text"}, "maxChars": 500, "noCache": true,
	}, nil, nil)
	if recSingleEnt.Code != 200 || recMultiEnt.Code != 200 {
		t.Fatalf("entity parity status single=%d multi=%d", recSingleEnt.Code, recMultiEnt.Code)
	}
	multiEntItems, _ := outMultiEnt["results"].([]any)
	multiEnt0, _ := multiEntItems[0].(map[string]any)
	multiEntText := strField(multiEnt0["text"])
	if utf16Len(multiEntText) == 0 || utf16Len(multiEntText) > 500 ||
		!strings.HasPrefix(strField(outSingleEnt["text"]), multiEntText) ||
		!strings.Contains(multiEntText, "&copy;") || strings.Contains(multiEntText, "©") {
		t.Fatalf("multi-URL formats:[markdown,text] bad projection/capping: len=%d single=%q multi=%q", utf16Len(multiEntText), strField(outSingleEnt["text"]), multiEntText)
	}

	recCTOnly, outCTOnly := doJSONReq(t, rteFmt.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{jsonU}, "formats": []string{"changeTracking", "json"}, "maxChars": 600, "noCache": true,
	}, nil, nil)
	if recCTOnly.Code != 200 {
		t.Fatalf("multi-URL changeTracking+json status=%d body=%+v", recCTOnly.Code, outCTOnly)
	}
	ctOnly0, _ := outCTOnly["results"].([]any)[0].(map[string]any)
	if ctOnly0["changeTracking"] == nil || ctOnly0["changes"] == nil || ctOnly0["text"] != nil || ctOnly0["markdown"] != nil || ctOnly0["jsonTruncated"] != true {
		t.Fatalf("multi-URL changeTracking+json mismatch: %+v", ctOnly0)
	}

	recCTText, outCTText := doJSONReq(t, rteFmt.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{jsonU}, "formats": []string{"changeTracking", "text", "json"}, "maxChars": 600, "noCache": true,
	}, nil, nil)
	if recCTText.Code != 200 {
		t.Fatalf("multi-URL changeTracking+text status=%d body=%+v", recCTText.Code, outCTText)
	}
	ctText0, _ := outCTText["results"].([]any)[0].(map[string]any)
	if ctText0["changeTracking"] == nil || strField(ctText0["text"]) == "" {
		t.Fatalf("multi-URL changeTracking+text dropped text: %+v", ctText0)
	}

	recTextOnly, outTextOnly := doJSONReq(t, rteProj.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{ocrU}, "formats": []string{"text"}, "maxChars": 500, "noCache": true,
	}, nil, nil)
	if recTextOnly.Code != 200 {
		t.Fatalf("multi-URL text-only adapter status=%d body=%+v", recTextOnly.Code, outTextOnly)
	}
	textOnly0, _ := outTextOnly["results"].([]any)[0].(map[string]any)
	textLen := len(strField(textOnly0["text"]))
	inlineUsed, _ := outTextOnly["inlineCharsUsed"].(float64)
	if textOnly0["markdown"] != nil || textOnly0["truncated"] != true || textLen == 0 || textLen > 500 || inlineUsed <= 0 || inlineUsed > 500 {
		t.Fatalf("multi-URL formats:[text] bypassed maxChars or inlineCharsUsed: textLen=%d inlineUsed=%v item=%+v", textLen, inlineUsed, textOnly0)
	}

	// 5. Companion Markdown must not inherit origin HTML cacheControl/upstreamCacheStatus/age.
	const (
		compCleanU   = "https://docs.example.com/comp-clean/"
		compCleanMD  = "https://docs.example.com/comp-clean/index.md"
		compAltHdrU  = "https://docs.example.com/comp-althdr/"
		compAltHdrMD = "https://docs.example.com/comp-althdr/index.md"
	)
	rteFresh := newRouteTestEnv(t, nil)
	rteFresh.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case compCleanU:
			return crawl.Result{
				URL: compCleanU, FinalURL: compCleanU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", ETag: `"orig-html-1"`, LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				ResponseHeaders: map[string]string{"cache-control": "public, max-age=60", "cf-cache-status": "HIT", "age": "42"},
				Body:            `<!doctype html><html><head><title>Clean</title></head><body><main><h1>Clean</h1><p>Origin HTML.</p></main></body></html>`,
				Markdown:        "# Clean Companion\n\nCompanion Markdown body served from llms.txt discovery with enough prose.",
				Llms: &extract.LlmsDiscovery{
					Found: true, UsedCompanionMd: true, CompanionMdURL: compCleanMD,
					CompanionContentType: "text/markdown; charset=utf-8", CompanionETag: `"comp-md-1"`,
					CompanionLastModified: "Thu, 23 Apr 2026 12:00:00 GMT", CompanionSHA256: strings.Repeat("a", 64),
				},
			}
		case compAltHdrU:
			return crawl.Result{
				URL: compAltHdrU, FinalURL: compAltHdrU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", ETag: `"orig-html-2"`, LastModified: "Wed, 22 Apr 2026 12:00:00 GMT",
				ResponseHeaders: map[string]string{"cache-control": "public, max-age=60", "cf-cache-status": "HIT", "age": "42"},
				Body:            `<!doctype html><html><head><title>AltHdr</title><link rel="alternate" type="text/markdown" href="/comp-althdr/index.md"></head><body><main><h1>AltHdr</h1><p>Origin HTML.</p></main></body></html>`,
			}
		case compAltHdrMD:
			return crawl.Result{
				URL: compAltHdrMD, FinalURL: compAltHdrMD, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8", ETag: `"alt-md-2"`, LastModified: "Thu, 23 Apr 2026 12:00:00 GMT",
				ResponseHeaders: map[string]string{"cache-control": "public, max-age=600", "x-cache": "MISS"},
				Body:            "# AltHdr Companion\n\nAlternate markdown body with its own freshness headers and plenty of content.",
			}
		default:
			return crawl.Result{URL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}
	outClean, _, stClean := rteFresh.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: compCleanU}, http.Header{}, "owner")
	metaClean, _ := outClean["metadata"].(map[string]any)
	if stClean != 200 || outClean["sourceUsed"] != "companion_markdown" || metaClean["cacheControl"] != nil || metaClean["upstreamCacheStatus"] != nil || metaClean["age"] != nil {
		t.Fatalf("llms companion leaked origin cache headers: st=%d meta=%+v", stClean, metaClean)
	}
	outAltHdr, _, stAltHdr := rteFresh.handler.ExecuteScrape(context.Background(), ScrapeRequest{URL: compAltHdrU}, http.Header{}, "owner")
	metaAltHdr, _ := outAltHdr["metadata"].(map[string]any)
	if stAltHdr != 200 || outAltHdr["sourceUsed"] != "companion_markdown" || metaAltHdr["cacheControl"] != "public, max-age=600" || metaAltHdr["upstreamCacheStatus"] != "MISS" || metaAltHdr["age"] != nil {
		t.Fatalf("alternate companion freshness headers mismatch: st=%d meta=%+v", stAltHdr, metaAltHdr)
	}

	// 6a. Multi-byte UTF-8 + formats:["markdown","records"] with maxChars must persist the real Japanese
	//     Markdown under markdownArtifactId (never dummy 'a' bytes) and slice item["markdown"] consistently.
	const jpU = "https://shop.example.com/jp"
	jpMarkdown := strings.Repeat("日本語テスト", 50) // 300 UTF-16 code units (<= 500), 900 UTF-8 bytes (> 500)
	jpRecords := make([]map[string]any, 0, 12)
	for i := 0; i < 12; i++ {
		jpRecords = append(jpRecords, map[string]any{"title": "商品" + strings.Repeat("説明", 6), "url": "https://shop.example.com/jp/item"})
	}
	rteJP := newRouteTestEnv(t, nil)
	rteJP.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
			ContentType: "text/html; charset=utf-8",
			Body:        `<!doctype html><html><head><title>JP</title></head><body><main><p>` + jpMarkdown + `</p></main></body></html>`,
			Markdown:    jpMarkdown,
			Records:     jpRecords,
		}
	}
	recJP, outJP := doJSONReq(t, rteJP.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{jpU}, "formats": []string{"markdown", "records"}, "maxChars": 500, "noCache": true,
	}, nil, nil)
	if recJP.Code != 200 {
		t.Fatalf("multi-URL jp markdown+records status=%d body=%+v", recJP.Code, outJP)
	}
	jp0, _ := outJP["results"].([]any)[0].(map[string]any)
	jpArtID := strField(jp0["markdownArtifactId"])
	if jp0["truncated"] != true || len(strField(jp0["markdown"])) > 250 || jpArtID == "" {
		t.Fatalf("multi-URL jp markdown+records did not slice markdown consistently: len=%d artID=%q item=%+v", len(strField(jp0["markdown"])), jpArtID, jp0)
	}
	recJPArt, outJPArt := doJSONReq(t, rteJP.handler, "GET", "/v1/artifacts/"+jpArtID, nil, nil, nil)
	artText := strField(outJPArt["content"])
	if recJPArt.Code != 200 || !strings.Contains(artText, "日本語テスト") || strings.Contains(artText, strings.Repeat("a", 50)) {
		t.Fatalf("stored jp markdownArtifactId corrupted: status=%d content=%q", recJPArt.Code, artText)
	}

	// 6b. Mixed plain HTML + companion/adapter batch under formats:["text"] must enforce maxChars on plain HTML
	//     and not starve trailing URLs to 1 char.
	const plainHTMLU = "https://docs.example.com/html-long"
	plainHTML := `<!doctype html><html><head><title>Plain HTML</title></head><body><main><h1>Plain HTML</h1><p>` +
		strings.Repeat("Plain HTML paragraph sentence with concrete details. ", 45) + `</p></main></body></html>`
	rteMixed := newRouteTestEnv(t, nil)
	rteMixed.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case plainHTMLU:
			return crawl.Result{
				URL: plainHTMLU, FinalURL: plainHTMLU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", Body: plainHTML,
			}
		case ocrU:
			return crawl.Result{
				URL: ocrU, FinalURL: ocrU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8",
				Body:        `<!doctype html><html><head><title>OCR</title><link rel="alternate" type="text/markdown" href="/ocr-long.md"></head><body><main><h1>OCR</h1><p>Short HTML.</p></main></body></html>`,
			}
		case ocrAlt:
			return crawl.Result{
				URL: ocrAlt, FinalURL: ocrAlt, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/markdown; charset=utf-8",
				Body:        "# Structured Adapter\n\n" + strings.Repeat("Structured adapter markdown line with concrete data. ", 45),
			}
		default:
			return crawl.Result{URL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}
	recMixed, outMixed := doJSONReq(t, rteMixed.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{plainHTMLU, ocrU}, "formats": []string{"text"}, "maxChars": 500, "noCache": true,
	}, nil, nil)
	if recMixed.Code != 200 {
		t.Fatalf("multi-URL mixed formats:[text] status=%d body=%+v", recMixed.Code, outMixed)
	}
	mixedUsed, _ := outMixed["inlineCharsUsed"].(float64)
	if mixedUsed <= 0 || mixedUsed > 500 {
		t.Fatalf("multi-URL mixed formats:[text] exceeded budget: inlineCharsUsed=%v", mixedUsed)
	}
	for idx, rawIt := range outMixed["results"].([]any) {
		it, _ := rawIt.(map[string]any)
		n := utf16Len(strField(it["text"]))
		if it["markdown"] != nil || it["truncated"] != true || n < 100 || n > 260 {
			t.Fatalf("multi-URL mixed formats:[text] item[%d] bad budget/starvation: utf16Len=%d item=%+v", idx, n, it)
		}
	}

	// 7a. When relayed StoreArtifact rejects oversized full markdown (>1500 B), cutMultiScrapeText must NOT
	//     persist the already-truncated markdown prefix as markdownArtifactId.
	relayCtx := WithRelayCaller(context.Background(), RelayCaller{
		StoreArtifact: func(markdown, _ string) string {
			if len(markdown) > 1500 {
				return ""
			}
			return "corrupted-truncated-prefix"
		},
	})
	relayURLs := []string{plainHTMLU}
	outRelay, _, stRelay := rteMixed.handler.ExecuteScrape(relayCtx, ScrapeRequest{
		URLs:     &relayURLs,
		Formats:  []any{"text"},
		MaxChars: 400,
		NoCache:  true,
	}, http.Header{}, "owner")
	if stRelay != 200 {
		t.Fatalf("relayed multi-URL formats:[text] status=%d body=%+v", stRelay, outRelay)
	}
	relayResults, _ := outRelay["results"].([]map[string]any)
	if len(relayResults) != 1 || relayResults[0]["markdownArtifactId"] != nil {
		t.Fatalf("cutMultiScrapeText persisted truncated markdown prefix when full artifact exceeded relay cap: %+v", relayResults)
	}

	// 7b. Surrogate-pair emoji right at itemCap-1 boundary must not push inlineCharsUsed past inlineCharsBudget.
	const (
		emojiU1 = "https://docs.example.com/emoji-1"
		emojiU2 = "https://docs.example.com/emoji-2"
	)
	emojiBody := strings.Repeat("x", 249) + "😀" + strings.Repeat("y", 100)
	rteEmoji := newRouteTestEnv(t, nil)
	rteEmoji.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
			ContentType: "text/plain; charset=utf-8", Body: emojiBody, Markdown: emojiBody, Text: emojiBody,
		}
	}
	recEmoji, outEmoji := doJSONReq(t, rteEmoji.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{emojiU1, emojiU2}, "formats": []string{"text"}, "maxChars": 500, "noCache": true,
	}, nil, nil)
	if recEmoji.Code != 200 {
		t.Fatalf("multi-URL surrogate-pair status=%d body=%+v", recEmoji.Code, outEmoji)
	}
	emojiUsed, _ := outEmoji["inlineCharsUsed"].(float64)
	if emojiUsed <= 0 || emojiUsed > 500 {
		t.Fatalf("surrogate-pair emoji exceeded inlineCharsBudget=500: inlineCharsUsed=%v results=%+v", emojiUsed, outEmoji["results"])
	}
	emojiItems := outEmoji["results"].([]any)
	n0 := utf16Len(strField(emojiItems[0].(map[string]any)["text"]))
	n1 := utf16Len(strField(emojiItems[1].(map[string]any)["text"]))
	if n0 > 250 || n0+n1 > 500 {
		t.Fatalf("surrogate-pair batch exceeded budget: n0=%d n1=%d total=%d", n0, n1, n0+n1)
	}

	// 8a. Large ArtifactSet item in multi-URL scrape must preserve totalChars (set.Bytes), artifactId,
	//     artifactSet, exact byte nextOffset into the stored set (even with < -> &lt; sanitization), and
	//     must NOT create a truncated markdownArtifactId or leak _rawStart.
	const (
		hugeJSONU  = "https://data.example.com/huge.json"
		shortPeerU = "https://data.example.com/short"
	)
	hugeSetID := "set:" + strings.Repeat("9", 64)
	rawBlock0 := strings.Repeat("{\"html\":\"<div>item</div>\",\"n\":1},\n", 600)
	rteSet := newRouteTestEnv(t, nil)
	rteSet.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case hugeJSONU:
			return crawl.Result{
				URL: hugeJSONU, FinalURL: hugeJSONU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "application/json", Body: rawBlock0, Truncated: true,
				ArtifactSet: &artifactset.Summary{
					ID: hugeSetID, ContentSHA256: strings.Repeat("8", 64),
					Bytes: 5_000_000, Chars: 5_000_000, Lines: 50_000, Blocks: 5,
				},
			}
		case shortPeerU:
			return crawl.Result{
				URL: shortPeerU, FinalURL: shortPeerU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/plain; charset=utf-8", Body: "Short peer document.", Markdown: "Short peer document.", Text: "Short peer document.",
			}
		default:
			return crawl.Result{URL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}
	recSet, outSet := doJSONReq(t, rteSet.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{hugeJSONU, shortPeerU}, "maxChars": 1000, "noCache": true,
	}, nil, nil)
	if recSet.Code != 200 {
		t.Fatalf("multi-URL artifactSet status=%d body=%+v", recSet.Code, outSet)
	}
	setItems, _ := outSet["results"].([]any)
	set0, _ := setItems[0].(map[string]any)
	nextOffF, _ := set0["nextOffset"].(float64)
	nextOff := int(nextOffF)
	if set0["artifactId"] != hugeSetID || set0["artifactSet"] == nil ||
		set0["markdownArtifactId"] != nil || set0["_rawStart"] != nil ||
		set0["totalChars"] != float64(5_000_000) ||
		nextOff <= 0 || nextOff > 1000 ||
		set0["remainingChars"] != float64(5_000_000-nextOff) ||
		strField(set0["markdown"]) != extract.SanitizeScrapedMarkdown(rawBlock0[:nextOff]) ||
		utf16Len(strField(set0["markdown"])) > 1000 ||
		outSet["inlineCharsUsed"].(float64) > 1000 {
		t.Fatalf("multi-URL artifactSet metadata/offset clobbered: nextOff=%d inlineUsed=%v item=%+v", nextOff, outSet["inlineCharsUsed"], set0)
	}

	// 8b. Leading surrogate-pair emoji with maxChars:1 under formats:["text"] must return "" (not bypass cap).
	const leadEmojiU = "https://docs.example.com/emoji-start"
	leadEmojiBody := "😀" + strings.Repeat("y", 50_000)
	rteLead := newRouteTestEnv(t, nil)
	rteLead.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
			ContentType: "text/plain; charset=utf-8", Body: leadEmojiBody, Markdown: leadEmojiBody, Text: leadEmojiBody,
		}
	}
	recLead, outLead := doJSONReq(t, rteLead.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{leadEmojiU}, "formats": []string{"text"}, "maxChars": 1, "noCache": true,
	}, nil, nil)
	if recLead.Code != 200 {
		t.Fatalf("multi-URL leading surrogate-pair status=%d body=%+v", recLead.Code, outLead)
	}
	lead0, _ := outLead["results"].([]any)[0].(map[string]any)
	if outLead["inlineCharsUsed"].(float64) != 0 || strField(lead0["text"]) != "" ||
		lead0["truncated"] != true || strField(lead0["markdownArtifactId"]) == "" {
		t.Fatalf("leading surrogate-pair bypassed maxChars=1: inlineUsed=%v textLen=%d item=%+v",
			outLead["inlineCharsUsed"], len(strField(lead0["text"])), lead0)
	}

	// 9a. Hostile '<' + trailing whitespace ArtifactSet must trim in O(log N) binary search, not O(N^2).
	// 9b. Dense '<a>' XML ArtifactSet must keep maximal sanitized prefix (~500 raw bytes) instead of overshooting to 0.
	const (
		hostileSetU  = "https://data.example.com/hostile-ws.txt"
		denseXMLSetU = "https://data.example.com/dense.xml"
	)
	hostileRaw := strings.Repeat("<", 6_000) + "a" + strings.Repeat(" ", 17_999)
	denseRaw := strings.Repeat("<a>", 1000)
	rteSetEdge := newRouteTestEnv(t, nil)
	rteSetEdge.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch rq.URL {
		case hostileSetU:
			return crawl.Result{
				URL: hostileSetU, FinalURL: hostileSetU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/plain; charset=utf-8", Body: hostileRaw, Truncated: true,
				ArtifactSet: &artifactset.Summary{
					ID: "set:" + strings.Repeat("7", 64), ContentSHA256: strings.Repeat("6", 64),
					Bytes: 2_000_000, Chars: 2_000_000, Lines: 10, Blocks: 2,
				},
			}
		case denseXMLSetU:
			return crawl.Result{
				URL: denseXMLSetU, FinalURL: denseXMLSetU, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "application/xml", Body: denseRaw, Truncated: true,
				ArtifactSet: &artifactset.Summary{
					ID: "set:" + strings.Repeat("5", 64), ContentSHA256: strings.Repeat("4", 64),
					Bytes: 2_000_000, Chars: 2_000_000, Lines: 10, Blocks: 2,
				},
			}
		default:
			return crawl.Result{URL: rq.URL, Status: 404, Outcome: classify.OutcomeNotFound}
		}
	}
	tStart := time.Now()
	recHostile, outHostile := doJSONReq(t, rteSetEdge.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{hostileSetU}, "maxChars": 24000, "noCache": true,
	}, nil, nil)
	hostileElapsed := time.Since(tStart)
	if recHostile.Code != 200 {
		t.Fatalf("hostile artifactSet status=%d body=%+v", recHostile.Code, outHostile)
	}
	if hostileElapsed > 200*time.Millisecond {
		t.Fatalf("trimMultiScrapeArtifactSet exhibited non-logarithmic scan on '<'+whitespace: elapsed=%v (want <= 200ms)", hostileElapsed)
	}
	hostile0, _ := outHostile["results"].([]any)[0].(map[string]any)
	if hostile0["nextOffset"] != float64(6000) || utf16Len(strField(hostile0["markdown"])) != 24000 {
		t.Fatalf("hostile artifactSet bad boundary: nextOffset=%v mdLen=%d", hostile0["nextOffset"], utf16Len(strField(hostile0["markdown"])))
	}

	recDense, outDense := doJSONReq(t, rteSetEdge.handler, "POST", "/v1/scrape", map[string]any{
		"urls": []string{denseXMLSetU}, "maxChars": 1000, "noCache": true,
	}, nil, nil)
	if recDense.Code != 200 {
		t.Fatalf("dense XML artifactSet status=%d body=%+v", recDense.Code, outDense)
	}
	dense0, _ := outDense["results"].([]any)[0].(map[string]any)
	denseOff := int(dense0["nextOffset"].(float64))
	denseMDLen := utf16Len(strField(dense0["markdown"]))
	if denseOff < 450 || denseOff > 500 || denseMDLen < 900 || denseMDLen > 1000 {
		t.Fatalf("dense XML artifactSet overshot instead of maximal prefix: nextOffset=%d mdLen=%d", denseOff, denseMDLen)
	}
}
