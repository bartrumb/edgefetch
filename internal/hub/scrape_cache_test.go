package hub

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// Yelp's terms allow its data to be kept for a day, whatever age the caller accepts.
func TestCacheAgeFollowsTheSitesTerms(t *testing.T) {
	var asked int64
	h := NewRouteHandler(RouteDeps{
		LookupScrapeCache: func(_ context.Context, _, _ string, maxAgeMs int64, _ string) (ScrapeCacheLookup, error) {
			asked = maxAgeMs
			return ScrapeCacheLookup{}, nil
		},
	})
	const day, week = int64(86_400_000), int64(7 * 86_400_000)
	for site, want := range map[string]int64{
		"https://api.yelp.com/v3/businesses/search?location=Austin": day,
		"https://docs.example.com/guide":                            week,
	} {
		maxAge := week
		h.ExecuteScrape(context.Background(), ScrapeRequest{URL: site, MaxAgeMs: &maxAge}, http.Header{}, "owner")
		if asked != want {
			t.Errorf("%s: looked for an answer up to %d ms old, want %d", site, asked, want)
		}
	}
}

// The Cloudflare hub asks for a kept answer first, so that one costs no request to an API with a key.
func TestOnlyCachedNeverAsksTheSite(t *testing.T) {
	kept := map[string]any(nil)
	h := NewRouteHandler(RouteDeps{
		LookupScrapeCache: func(context.Context, string, string, int64, string) (ScrapeCacheLookup, error) {
			return ScrapeCacheLookup{Hit: kept != nil, Payload: kept}, nil
		},
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			t.Errorf("asked for %s", call.Requests[0].URL)
			return crawl.FetchReply{}, "", http.StatusOK, nil
		},
	})
	maxAge := int64(60_000)
	ctx := WithRelayCaller(t.Context(), RelayCaller{UserID: "owner", OnlyCached: true})
	scrape := func() (map[string]any, int) {
		out, _, status := h.ExecuteScrape(ctx, ScrapeRequest{URL: "https://docs.example.com/guide", MaxAgeMs: &maxAge}, http.Header{}, "owner")
		return out, status
	}
	if out, status := scrape(); status != http.StatusNotFound || out["error"] != "not_cached" {
		t.Errorf("nothing kept: %d %v", status, out)
	}
	kept = map[string]any{"ok": true, "url": "https://docs.example.com/guide", "markdown": "# Guide"}
	if out, status := scrape(); status != http.StatusOK || out["cached"] != true || out["markdown"] != "# Guide" {
		t.Errorf("a kept answer: %d %v", status, out)
	}
}

func TestConditionalRevalidationSetsOriginStatus304(t *testing.T) {
	kept := map[string]any{
		"ok":          true,
		"url":         "https://docs.example.com/guide",
		"markdown":    "# Guide",
		"_originEtag": `"v1-etag"`,
	}
	var sentIfNoneMatch string
	h := NewRouteHandler(RouteDeps{
		LookupScrapeCache: func(_ context.Context, _, _ string, maxAgeMs int64, _ string) (ScrapeCacheLookup, error) {
			return ScrapeCacheLookup{Hit: true, Payload: kept, ETag: `"v1-etag"`}, nil
		},
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			sentIfNoneMatch = call.Requests[0].IfNoneMatch
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:      call.Requests[0].ID,
					URL:     call.Requests[0].URL,
					Status:  http.StatusNotModified,
					Outcome: classify.OutcomeOK,
				}},
			}, "agent:site-1", http.StatusOK, nil
		},
	})
	maxAge := int64(0)
	out, via, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://docs.example.com/guide", MaxAgeMs: &maxAge}, http.Header{}, "owner")
	if sentIfNoneMatch != `"v1-etag"` {
		t.Fatalf("expected If-None-Match to be forwarded, got %q", sentIfNoneMatch)
	}
	if status != http.StatusOK || via != "cache:r2-d1" {
		t.Fatalf("unexpected status/via: %d %q %v", status, via, out)
	}
	if out["ok"] != true || out["cached"] != true || out["revalidated"] != true || out["originStatus"] != http.StatusNotModified {
		t.Fatalf("expected cached=true, revalidated=true, originStatus=304, got %+v", out)
	}
	if _, leaked := out["_originEtag"]; leaked {
		t.Fatalf("_originEtag must not leak in revalidated response: %+v", out)
	}
}

func TestCompanionMarkdownConditionalRevalidationAndStaleInvalidate(t *testing.T) {
	var mdVersion atomic.Int32
	mdVersion.Store(1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/obs/":
			if r.Header.Get("If-None-Match") == `W/"html-1"` {
				w.Header().Set("ETag", `W/"html-1"`)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `W/"html-1"`)
			// Include embedded __NEXT_DATA__ JSON so page.scripts != nil, ensuring originETag is preserved for companion_markdown.
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Observability</title><link rel="alternate" type="text/markdown" href="/obs/index.md"></head><body><main><h1>Observability HTML</h1><p>Live HTML version of the observability page with enough text to render cleanly.</p></main><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"title":"Observability","body":"Hydrated fallback"}}}</script></body></html>`))
		case "/obs/index.md":
			ver := mdVersion.Load()
			etag := `W/"md-1"`
			body := "# Observability v1\n\nCompanion Markdown body version one for revalidation testing."
			if ver == 2 {
				etag = `W/"md-2"`
				body = "# Observability v2\n\nCompanion Markdown body version two after upstream edit."
			}
			if r.Header.Get("If-None-Match") == etag {
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("ETag", etag)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := crawl.NewCrawler(srv.Client().Transport, func(*url.URL) error { return nil }, "EdgeFetchTest/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			opts := call.Options
			opts.PauseMs = 1
			opts.PauseJitterMs = 0
			return crawl.FetchReply{Results: c.Run(ctx, call.Requests, opts)}, "agent:node-1", http.StatusOK, nil
		},
	})

	maxAge0 := int64(0)
	preferTrue := true
	pageURL := srv.URL + "/obs/"

	// 1. Cold companion-Markdown scrape caches both _originEtag and companion etag.
	out1, via1, st1 := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:                  pageURL,
		PreferOriginMarkdown: &preferTrue,
		MaxAgeMs:             &maxAge0,
	}, http.Header{}, "owner")
	if st1 != http.StatusOK || via1 != "agent:node-1" || out1["cached"] != false || out1["sourceUsed"] != "companion_markdown" {
		t.Fatalf("cold companion scrape unexpected: status=%d via=%q out=%+v", st1, via1, out1)
	}
	if out1["etag"] != `W/"md-1"` {
		t.Fatalf("expected companion etag W/\"md-1\", got %v", out1["etag"])
	}

	// 2. Sequential warm maxAgeMs:0 call validates both HTML (304) and companion .md (304).
	out2, via2, st2 := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:                  pageURL,
		PreferOriginMarkdown: &preferTrue,
		MaxAgeMs:             &maxAge0,
	}, http.Header{}, "owner")
	if st2 != http.StatusOK || via2 != "cache:r2-d1" || out2["cached"] != true || out2["revalidated"] != true || out2["originStatus"] != http.StatusNotModified {
		t.Fatalf("expected companion 304 revalidation, got status=%d via=%q out=%+v", st2, via2, out2)
	}
	if out2["sourceUsed"] != "companion_markdown" || out2["etag"] != `W/"md-1"` {
		t.Fatalf("revalidated companion lost provenance/etag: %+v", out2)
	}
	if meta2, _ := out2["metadata"].(map[string]any); meta2["originEtag"] != `W/"html-1"` {
		t.Fatalf("expected metadata.originEtag preserved on 304, got %+v", meta2)
	}
	if _, leaked := out2["_originEtag"]; leaked {
		t.Fatalf("_originEtag must not leak on companion 304: %+v", out2)
	}

	// 3. Companion .md changes while HTML stays 304 -> re-fetches unconditionally and serves updated Markdown + new ETag.
	mdVersion.Store(2)
	out3, via3, st3 := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:                  pageURL,
		PreferOriginMarkdown: &preferTrue,
		MaxAgeMs:             &maxAge0,
	}, http.Header{}, "owner")
	if st3 != http.StatusOK || via3 != "agent:node-1" || out3["cached"] != false || out3["originStatus"] != http.StatusOK {
		t.Fatalf("expected fresh fetch when companion changed, got status=%d via=%q out=%+v", st3, via3, out3)
	}
	if out3["etag"] != `W/"md-2"` || !strings.Contains(strField(out3["markdown"]), "Observability v2") {
		t.Fatalf("expected updated companion v2 body & etag, got etag=%v md=%q", out3["etag"], strField(out3["markdown"]))
	}

	// 4. Subsequent maxAgeMs:0 call 304-revalidates cleanly against the new v2 companion ETag.
	out4, via4, st4 := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:                  pageURL,
		PreferOriginMarkdown: &preferTrue,
		MaxAgeMs:             &maxAge0,
	}, http.Header{}, "owner")
	if st4 != http.StatusOK || via4 != "cache:r2-d1" || out4["cached"] != true || out4["revalidated"] != true || out4["originStatus"] != http.StatusNotModified || out4["etag"] != `W/"md-2"` {
		t.Fatalf("expected 304 revalidation against v2 companion etag, got status=%d via=%q out=%+v", st4, via4, out4)
	}

	// 5. Explicit discoverLlmsTxt:false must not serve a cached companion_markdown entry (even with matching If-None-Match),
	//    must cache under its own isolated key (with numeric durationMs on repeat), and MUST NOT overwrite the primary companion_markdown cache!
	discoverFalse := false
	maxAgeWarm := int64(60_000)
	hdrWithETag := http.Header{"If-None-Match": []string{`W/"md-2"`}}
	out5, _, st5 := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:             pageURL,
		DiscoverLlmsTxt: &discoverFalse,
		MaxAgeMs:        &maxAgeWarm,
	}, hdrWithETag, "owner")
	if st5 != http.StatusOK || out5["sourceUsed"] == "companion_markdown" || !strings.Contains(strField(out5["markdown"]), "Observability HTML") {
		t.Fatalf("discoverLlmsTxt:false with If-None-Match must bypass cached companion_markdown and serve HTML, got status=%d out=%+v", st5, out5)
	}
	if _, ok := out5["durationMs"].(int64); !ok {
		t.Fatalf("expected numeric durationMs on live discoverLlmsTxt:false scrape, got %+v", out5)
	}

	// 5b. Repeat discoverLlmsTxt:false inside maxAgeMs hits the isolated noLlms cache with numeric durationMs and no internal field leaks.
	out5b, via5b, st5b := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:             pageURL,
		DiscoverLlmsTxt: &discoverFalse,
		MaxAgeMs:        &maxAgeWarm,
	}, http.Header{}, "owner")
	if st5b != http.StatusOK || via5b != "cache:r2-d1" || out5b["cached"] != true || out5b["sourceUsed"] != "origin_html" {
		t.Fatalf("repeat discoverLlmsTxt:false expected isolated cache hit, got status=%d via=%q out=%+v", st5b, via5b, out5b)
	}
	if dur, ok := out5b["durationMs"].(int64); !ok || dur < 0 {
		t.Fatalf("maxAgeMs>0 cache hit must include numeric durationMs >= 0, got %+v", out5b)
	}
	if _, leaked := out5b["_llmsProbed"]; leaked {
		t.Fatalf("_llmsProbed must not leak on cache hit: %+v", out5b)
	}

	// 5c. Subsequent normal companion scrape MUST still hit the intact companion_markdown primary cache via 304 (not poisoned by 5/5b!).
	out5c, via5c, st5c := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL:                  pageURL,
		PreferOriginMarkdown: &preferTrue,
		MaxAgeMs:             &maxAge0,
	}, http.Header{}, "owner")
	if st5c != http.StatusOK || via5c != "cache:r2-d1" || out5c["cached"] != true || out5c["revalidated"] != true || out5c["originStatus"] != http.StatusNotModified || out5c["sourceUsed"] != "companion_markdown" || out5c["etag"] != `W/"md-2"` {
		t.Fatalf("discoverLlmsTxt:false must not overwrite primary companion_markdown cache: status=%d via=%q out=%+v", st5c, via5c, out5c)
	}
	if _, leaked := out5c["_llmsProbed"]; leaked {
		t.Fatalf("_llmsProbed must not leak on companion 304: %+v", out5c)
	}

	// 5d. Reverse cold order: running discoverLlmsTxt:false FIRST on a fresh handler must not poison a subsequent normal companion scrape.
	hCold := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			opts := call.Options
			opts.PauseMs = 1
			opts.PauseJitterMs = 0
			return crawl.FetchReply{Results: c.Run(ctx, call.Requests, opts)}, "agent:node-cold", http.StatusOK, nil
		},
	})
	outColdHTML, _, stColdHTML := hCold.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, DiscoverLlmsTxt: &discoverFalse, MaxAgeMs: &maxAgeWarm,
	}, http.Header{}, "owner")
	if stColdHTML != http.StatusOK || outColdHTML["sourceUsed"] != "origin_html" {
		t.Fatalf("cold discoverLlmsTxt:false expected origin_html, got status=%d out=%+v", stColdHTML, outColdHTML)
	}
	outColdComp, viaColdComp, stColdComp := hCold.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, PreferOriginMarkdown: &preferTrue, MaxAgeMs: &maxAge0,
	}, http.Header{}, "owner")
	if stColdComp != http.StatusOK || viaColdComp != "agent:node-cold" || outColdComp["cached"] != false || outColdComp["sourceUsed"] != "companion_markdown" {
		t.Fatalf("normal scrape after cold discoverLlmsTxt:false must discover companion_markdown, got status=%d via=%q out=%+v", stColdComp, viaColdComp, outColdComp)
	}

	// 5e. Pre-existing unprobed origin_html cache entry (no _llmsProbed) self-heals on companion-enabled scrape (both maxAgeMs>0 and maxAgeMs==0).
	hHeal := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			opts := call.Options
			opts.PauseMs = 1
			opts.PauseJitterMs = 0
			return crawl.FetchReply{Results: c.Run(ctx, call.Requests, opts)}, "agent:node-heal", http.StatusOK, nil
		},
	})
	primaryKey := (ScrapeRequest{URL: pageURL, PreferOriginMarkdown: &preferTrue}).cacheURL(pageURL, (ScrapeRequest{URL: pageURL, PreferOriginMarkdown: &preferTrue}).options())
	seedUnprobed := func(target *RouteHandler) {
		target.mem.mu.Lock()
		target.mem.scrapeCache["owner|"+primaryKey] = ScrapeCacheEntry{
			URL: primaryKey, OwnerID: "owner", Visibility: "public", ETag: `"legacy-html"`, StoredAtMs: time.Now().UnixMilli(),
			Payload: map[string]any{
				"ok": true, "url": pageURL, "sourceUsed": "origin_html", "_originEtag": `W/"html-1"`, "markdown": "stale poisoned html",
			},
		}
		target.mem.mu.Unlock()
	}
	seedUnprobed(hHeal)
	outHealWarm, viaHealWarm, stHealWarm := hHeal.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, PreferOriginMarkdown: &preferTrue, MaxAgeMs: &maxAgeWarm,
	}, http.Header{}, "owner")
	if stHealWarm != http.StatusOK || viaHealWarm != "agent:node-heal" || outHealWarm["cached"] != false || outHealWarm["sourceUsed"] != "companion_markdown" {
		t.Fatalf("unprobed legacy origin_html cache entry must self-heal on maxAgeMs>0 too, got status=%d via=%q out=%+v", stHealWarm, viaHealWarm, outHealWarm)
	}
	seedUnprobed(hHeal)
	outHeal, viaHeal, stHeal := hHeal.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, PreferOriginMarkdown: &preferTrue, MaxAgeMs: &maxAge0,
	}, http.Header{}, "owner")
	if stHeal != http.StatusOK || viaHeal != "agent:node-heal" || outHeal["cached"] != false || outHeal["sourceUsed"] != "companion_markdown" {
		t.Fatalf("unprobed legacy origin_html cache entry must self-heal to companion_markdown, got status=%d via=%q out=%+v", stHeal, viaHeal, outHeal)
	}
	outHeal304, viaHeal304, stHeal304 := hHeal.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, PreferOriginMarkdown: &preferTrue, MaxAgeMs: &maxAge0,
	}, http.Header{}, "owner")
	if stHeal304 != http.StatusOK || viaHeal304 != "cache:r2-d1" || outHeal304["cached"] != true || outHeal304["revalidated"] != true || outHeal304["originStatus"] != http.StatusNotModified || outHeal304["sourceUsed"] != "companion_markdown" {
		t.Fatalf("healed companion_markdown entry must 304-revalidate cleanly, got status=%d via=%q out=%+v", stHeal304, viaHeal304, outHeal304)
	}

	// 5f. Non-companion HTML page: noLlmsCacheURL takes precedence over stale primaryKey after origin updates v1 -> v2.
	var htmlVer atomic.Int32
	htmlVer.Store(1)
	htmlSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/plain":
			etag, body := `W/"plain-v1"`, `<html><head><title>Plain v1</title></head><body><main><p>Plain HTML body version one.</p></main></body></html>`
			if htmlVer.Load() == 2 {
				etag, body = `W/"plain-v2"`, `<html><head><title>Plain v2</title></head><body><main><p>Plain HTML body version two updated.</p></main></body></html>`
			}
			if r.Header.Get("If-None-Match") == etag {
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", etag)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer htmlSrv.Close()
	cPlain := crawl.NewCrawler(htmlSrv.Client().Transport, func(*url.URL) error { return nil }, "EdgeFetchTest/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	hPlain := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			opts := call.Options
			opts.PauseMs = 1
			opts.PauseJitterMs = 0
			return crawl.FetchReply{Results: cPlain.Run(ctx, call.Requests, opts)}, "agent:plain", http.StatusOK, nil
		},
	})
	plainURL := htmlSrv.URL + "/plain"
	if _, _, st := hPlain.ExecuteScrape(context.Background(), ScrapeRequest{URL: plainURL, MaxAgeMs: &maxAge0}, http.Header{}, "owner"); st != http.StatusOK {
		t.Fatalf("plain v1 scrape failed: %d", st)
	}
	htmlVer.Store(2)
	// discoverLlmsTxt:false sees v2 and stores it under noLlmsCacheURL (primaryKey still holds v1).
	outNoLlmsV2, _, stNoLlmsV2 := hPlain.ExecuteScrape(context.Background(), ScrapeRequest{URL: plainURL, DiscoverLlmsTxt: &discoverFalse, MaxAgeMs: &maxAge0}, http.Header{}, "owner")
	if stNoLlmsV2 != http.StatusOK || !strings.Contains(strField(outNoLlmsV2["markdown"]), "version two updated") {
		t.Fatalf("expected v2 body on discoverLlmsTxt:false refresh, got status=%d out=%+v", stNoLlmsV2, outNoLlmsV2)
	}
	// Subsequent discoverLlmsTxt:false inside maxAgeMs MUST serve fresh v2 (not stale v1 from primaryKey).
	outNoLlmsWarm, viaNoLlmsWarm, stNoLlmsWarm := hPlain.ExecuteScrape(context.Background(), ScrapeRequest{URL: plainURL, DiscoverLlmsTxt: &discoverFalse, MaxAgeMs: &maxAgeWarm}, http.Header{}, "owner")
	if stNoLlmsWarm != http.StatusOK || viaNoLlmsWarm != "cache:r2-d1" || !strings.Contains(strField(outNoLlmsWarm["markdown"]), "version two updated") {
		t.Fatalf("discoverLlmsTxt:false maxAgeMs>0 must read v2 from noLlmsCacheURL, not stale v1 from primaryKey: status=%d via=%q out=%+v", stNoLlmsWarm, viaNoLlmsWarm, outNoLlmsWarm)
	}
	// Subsequent discoverLlmsTxt:false with maxAgeMs:0 MUST 304-revalidate against v2 in noLlmsCacheURL (not loop on v1).
	outNoLlms304, viaNoLlms304, stNoLlms304 := hPlain.ExecuteScrape(context.Background(), ScrapeRequest{URL: plainURL, DiscoverLlmsTxt: &discoverFalse, MaxAgeMs: &maxAge0}, http.Header{}, "owner")
	if stNoLlms304 != http.StatusOK || viaNoLlms304 != "cache:r2-d1" || outNoLlms304["cached"] != true || outNoLlms304["revalidated"] != true || outNoLlms304["originStatus"] != http.StatusNotModified || !strings.Contains(strField(outNoLlms304["markdown"]), "version two updated") {
		t.Fatalf("discoverLlmsTxt:false maxAgeMs:0 must 304-revalidate v2 from noLlmsCacheURL: status=%d via=%q out=%+v", stNoLlms304, viaNoLlms304, outNoLlms304)
	}

	// 6. Rolling-deploy older node simulation: if a node returns 304 without CompanionVerified=true, the hub fails closed and re-fetches unconditionally.
	var legacyCalls atomic.Int32
	hLegacy := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			n := legacyCalls.Add(1)
			if n == 2 {
				// Simulate an older node that ignores CompanionURL and returns 304 without CompanionVerified.
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: call.Requests[0].ID, URL: call.Requests[0].URL, FinalURL: call.Requests[0].URL,
					Status: http.StatusNotModified, Outcome: classify.OutcomeOK,
				}}}, "agent:older-node", http.StatusOK, nil
			}
			opts := call.Options
			opts.PauseMs = 1
			opts.PauseJitterMs = 0
			return crawl.FetchReply{Results: c.Run(ctx, call.Requests, opts)}, "agent:older-node", http.StatusOK, nil
		},
	})
	if _, _, st := hLegacy.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, PreferOriginMarkdown: &preferTrue, MaxAgeMs: &maxAge0,
	}, http.Header{}, "owner"); st != http.StatusOK {
		t.Fatalf("legacy cold scrape failed: %d", st)
	}
	outLegacy, viaLegacy, stLegacy := hLegacy.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: pageURL, PreferOriginMarkdown: &preferTrue, MaxAgeMs: &maxAge0,
	}, http.Header{}, "owner")
	if stLegacy != http.StatusOK || viaLegacy != "agent:older-node" || outLegacy["cached"] != false || legacyCalls.Load() != 3 {
		t.Fatalf("older node omitting CompanionVerified must fail closed and trigger unconditional re-fetch: calls=%d status=%d via=%q out=%+v", legacyCalls.Load(), stLegacy, viaLegacy, outLegacy)
	}
}
