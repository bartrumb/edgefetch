package crawl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/coder/websocket"
)

func TestBrowserRobotsBypassRespectsOptionsAndAllowlist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /private/\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	allowAll := func(*url.URL) error { return nil }
	c := NewCrawler(srv.Client().Transport, allowAll, "EdgeFetch-Test/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.SetRobotsBypassHosts([]string{u.Hostname()})

	privateURL := srv.URL + "/private/secret"
	// Default context (robots enabled) must still enforce robots.txt even on an allowlisted host.
	if err := c.renderer.CheckRobots(context.Background(), privateURL); err == nil {
		t.Fatal("expected CheckRobots to enforce robots.txt when robotsEnabled is default true")
	}
	// Context carrying robotsEnabled=false on an allowlisted host must permit the owner-authorized bypass.
	if err := c.renderer.CheckRobots(withRobotsEnabled(context.Background(), false), privateURL); err != nil {
		t.Fatalf("expected CheckRobots bypass on allowlisted host when robotsEnabled=false, got %v", err)
	}
	// Without the host in the allowlist, robotsEnabled=false must still fail closed.
	c.SetRobotsBypassHosts(nil)
	if err := c.renderer.CheckRobots(withRobotsEnabled(context.Background(), false), privateURL); err == nil {
		t.Fatal("expected CheckRobots to enforce robots.txt when host is not allowlisted")
	}
	// Per-job bypass hosts on context also work when robotsEnabled=false.
	jobCtx := WithJobRobotsBypassHosts(withRobotsEnabled(context.Background(), false), []string{u.Hostname()})
	if err := c.renderer.CheckRobots(jobCtx, privateURL); err != nil {
		t.Fatalf("expected CheckRobots bypass via WithJobRobotsBypassHosts when robotsEnabled=false, got %v", err)
	}

	// End-to-end check through runBrowserStep with mock CDP server verifying RespectRobots=false reaches CheckRobots.
	cdpSrv := newCrawlMockCDPServer(t, privateURL, `<html><body><p>Private Rendered Content</p></body></html>`, nil)
	defer cdpSrv.Close()
	origCheck := c.renderer.CheckRobots
	remote := browser.NewRemoteRenderer("ws"+strings.TrimPrefix(cdpSrv.URL, "http"), allowAll, "EdgeFetch-Test/1.0")
	remote.CheckRobots = origCheck
	c.SetRenderer(remote)
	defer c.Close()

	c.SetRobotsBypassHosts([]string{u.Hostname()})
	res := c.Run(context.Background(), []Request{{
		ID:   "render-bypass",
		URL:  privateURL,
		Kind: classify.KindRender,
	}}, Options{RespectRobots: Bool(false), PauseMs: 1, IncludeBody: true})
	if len(res) != 1 || res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected browser render to succeed with owner-authorized robots bypass, got %+v", res)
	}
}

func TestRobotsCacheReParsesOnUAMismatchAndRefetchesOnOriginMismatch(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			hitsA.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: BotAlpha\nDisallow: /alpha\n\nUser-agent: BotBeta\nDisallow: /beta\n"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srvA.Close()

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			hitsB.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /portb-only\n"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srvB.Close()

	allowAll := func(*url.URL) error { return nil }
	c := NewCrawler(srvA.Client().Transport, allowAll, "BotAlpha/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	hs := c.hostStateFor(hostOf(srvA.URL))

	// 1. BotAlpha fetches srvA /robots.txt once; disallowed on /alpha, allowed on /beta.
	r1 := c.checkRobotsDetailed(context.Background(), hs, srvA.URL+"/alpha", "BotAlpha/1.0")
	if r1.allowed || !r1.fetched {
		t.Fatalf("expected BotAlpha disallowed and fetched on /alpha, got %+v", r1)
	}
	r2 := c.checkRobotsDetailed(context.Background(), hs, srvA.URL+"/beta", "BotAlpha/1.0")
	if !r2.allowed || r2.fetched {
		t.Fatalf("expected BotAlpha allowed from cache on /beta, got %+v", r2)
	}

	// 2. BotBeta on the SAME origin re-parses cached RawBody without hitting origin again!
	r3 := c.checkRobotsDetailed(context.Background(), hs, srvA.URL+"/beta", "BotBeta/2.0 (+contact)")
	if r3.allowed || r3.fetched {
		t.Fatalf("expected BotBeta disallowed on /beta via cached RawBody re-parse, got %+v", r3)
	}
	r4 := c.checkRobotsDetailed(context.Background(), hs, srvA.URL+"/alpha", "BotBeta/2.0")
	if !r4.allowed || r4.fetched {
		t.Fatalf("expected BotBeta allowed on /alpha from cache, got %+v", r4)
	}
	if got := hitsA.Load(); got != 1 {
		t.Fatalf("expected srvA /robots.txt fetched exactly once across UA changes, got %d", got)
	}

	// 3. Different port on the same hostname (srvB) must be treated as a cache miss and fetch srvB /robots.txt.
	r5 := c.checkRobotsDetailed(context.Background(), hs, srvB.URL+"/portb-only", "BotAlpha/1.0")
	if r5.allowed || !r5.fetched {
		t.Fatalf("expected srvB /portb-only disallowed after fresh fetch, got %+v", r5)
	}
	if got := hitsB.Load(); got != 1 {
		t.Fatalf("expected srvB /robots.txt fetched once, got %d", got)
	}
	// srvA's cached entry must remain intact for srvA without refetching.
	r6 := c.checkRobotsDetailed(context.Background(), hs, srvA.URL+"/portb-only", "BotAlpha/1.0")
	if !r6.allowed || r6.fetched {
		t.Fatalf("expected srvA /portb-only allowed from srvA cache, got %+v", r6)
	}
	if got := hitsA.Load(); got != 1 {
		t.Fatalf("expected srvA /robots.txt still fetched only once, got %d", got)
	}
}

func TestLlmsCacheOriginIsolationSameHostAndTransientErrors(t *testing.T) {
	// Cross-host redirect target that must NEVER be fetched by /llms.txt probe.
	var offHostHits atomic.Int32
	offHostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offHostHits.Add(1)
		w.Header().Set("Content-Type", "text/markdown")
		_, _ = w.Write([]byte("# OffHost\n\n- [Doc](http://offhost.test/doc.md)\n"))
	}))
	defer offHostSrv.Close()

	// Mode controls srv1 /llms.txt response dynamically.
	var mode atomic.Int32 // 0=503, 1=200 valid, 2=redirect off-host, 3=404
	var srv1LlmsHits atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt":
			srv1LlmsHits.Add(1)
			switch mode.Load() {
			case 0:
				w.WriteHeader(http.StatusServiceUnavailable)
			case 1:
				w.Header().Set("Content-Type", "text/markdown")
				_, _ = w.Write([]byte("# Site One\n\n- [Guide](/guide.md): Guide\n"))
			case 2:
				// Redirect to a different hostname (localhost vs 127.0.0.1).
				u, _ := url.Parse(offHostSrv.URL)
				http.Redirect(w, r, "http://localhost:"+u.Port()+"/llms.txt", http.StatusFound)
			case 3:
				http.NotFound(w, r)
			}
		case "/.well-known/llms.txt":
			http.NotFound(w, r)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv1.Close()

	// Second origin on the same hostname (127.0.0.1) with a different port serving definitive 404.
	var srv2LlmsHits atomic.Int32
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt", "/.well-known/llms.txt":
			srv2LlmsHits.Add(1)
			http.NotFound(w, r)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv2.Close()

	allowAll := func(*url.URL) error { return nil }
	opts := Options{PauseMs: 1, RespectRobots: Bool(true)}.Normalize()
	c := NewCrawler(srv1.Client().Transport, allowAll, "EdgeFetch-Test/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }

	// 1. Transient 503 must NOT poison llmsCache with nil.
	mode.Store(0)
	if d := c.discoverHostLlms(context.Background(), srv1.URL+"/guide", opts); d == nil || d.Found {
		t.Fatalf("expected Found=false on 503, got %+v", d)
	}
	// 2. Cancelled context must NOT poison llmsCache with nil.
	mode.Store(1)
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if d := c.discoverHostLlms(cancelCtx, srv1.URL+"/guide", opts); d == nil || d.Found {
		t.Fatalf("expected Found=false on cancelled ctx, got %+v", d)
	}
	// 3. Active PenaltyDelay skipping the probe must NOT poison llmsCache with nil.
	hs := c.hostStateFor(hostOf(srv1.URL))
	hs.NoteRateLimit(c.Now(), time.Minute)
	if d := c.discoverHostLlms(context.Background(), srv1.URL+"/guide", opts); d == nil || d.Found {
		t.Fatalf("expected Found=false during PenaltyDelay, got %+v", d)
	}
	// Advance clock past penalty; next call MUST probe and succeed!
	futureNow := c.Now().Add(2 * time.Minute)
	c.Now = func() time.Time { return futureNow }

	// 4. Cross-host redirect must be blocked by SameHost and must NOT poison cache.
	mode.Store(2)
	if d := c.discoverHostLlms(context.Background(), srv1.URL+"/guide", opts); d == nil || d.Found {
		t.Fatalf("expected Found=false when /llms.txt redirects cross-host, got %+v", d)
	}
	if offHostHits.Load() != 0 {
		t.Fatalf("cross-host redirect target must not be fetched, got %d hits", offHostHits.Load())
	}

	// 5. RespectRobots=false must NOT populate llmsCache for subsequent RespectRobots=true callers.
	mode.Store(1)
	bypassOpts := Options{PauseMs: 1, RespectRobots: Bool(false)}.Normalize()
	if d := c.discoverHostLlms(context.Background(), srv1.URL+"/guide", bypassOpts); d == nil || !d.Found {
		t.Fatalf("expected Found=true under RespectRobots=false, got %+v", d)
	}
	hitsBefore := srv1LlmsHits.Load()
	// With RespectRobots=true, cache must still be empty so it probes fresh and caches under srv1 origin.
	if d := c.discoverHostLlms(context.Background(), srv1.URL+"/guide", opts); d == nil || !d.Found {
		t.Fatalf("expected Found=true under RespectRobots=true, got %+v", d)
	}
	if srv1LlmsHits.Load() != hitsBefore+1 {
		t.Fatalf("expected RespectRobots=false not to write llmsCache; hits before=%d after=%d", hitsBefore, srv1LlmsHits.Load())
	}

	// 6. Origin isolation: srv2 (same host 127.0.0.1, different port) must NOT see srv1's cached llms.txt,
	//    and srv2's definitive 404 on both paths IS cached so a second lookup does not re-hit srv2.
	if d := c.discoverHostLlms(context.Background(), srv2.URL+"/guide", opts); d == nil || d.Found {
		t.Fatalf("expected srv2 Found=false (origin isolated from srv1), got %+v", d)
	}
	hitsSrv2AfterFirst := srv2LlmsHits.Load()
	if hitsSrv2AfterFirst != 2 {
		t.Fatalf("expected 2 probes (/llms.txt and /.well-known/llms.txt) on srv2, got %d", hitsSrv2AfterFirst)
	}
	if d := c.discoverHostLlms(context.Background(), srv2.URL+"/guide", opts); d == nil || d.Found {
		t.Fatalf("expected srv2 Found=false from negative cache, got %+v", d)
	}
	if srv2LlmsHits.Load() != hitsSrv2AfterFirst {
		t.Fatalf("expected definitive 404 on srv2 to be cached; hits went from %d to %d", hitsSrv2AfterFirst, srv2LlmsHits.Load())
	}
}

func TestStreamingPDFHonorsPerRequestMaxBytes(t *testing.T) {
	t.Setenv("EDGEFETCH_MAX_PDF_BYTES", "")
	var pdfBuf bytes.Buffer
	pdfBuf.WriteString("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	pdfBuf.Write(bytes.Repeat([]byte("% padding line for streaming pdf cap test\n"), 250)) // >10 KiB
	pdfBuf.WriteString("%%EOF\n")
	pdfBytes := pdfBuf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(pdfBytes)))
		_, _ = w.Write(pdfBytes)
	}))
	defer srv.Close()

	allowAll := func(*url.URL) error { return nil }
	c := NewCrawler(srv.Client().Transport, allowAll, "EdgeFetch-Test/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }

	res := c.Run(context.Background(), []Request{{
		ID:       "pdf-capped",
		URL:      srv.URL + "/manual.pdf",
		Kind:     classify.KindPDF,
		MaxBytes: 2048,
	}}, Options{PauseMs: 1, RespectRobots: Bool(true)})
	if len(res) != 1 {
		t.Fatalf("expected 1 result, got %d", len(res))
	}
	if !res[0].Truncated || res[0].Outcome != classify.OutcomeTooLarge {
		t.Fatalf("expected per-request MaxBytes=2048 to cap streaming PDF as too_large/truncated, got %+v", res[0])
	}
}

func TestBatchTotalBudgetAccountsForJavascriptReturns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	bigVal := strings.Repeat("x", 40_000)
	cdpSrv := newCrawlMockCDPServer(t, srv.URL+"/page", "<html><body>ok</body></html>", map[string]any{
		"type":  "string",
		"value": bigVal,
	})
	defer cdpSrv.Close()

	allowAll := func(*url.URL) error { return nil }
	c := NewCrawler(srv.Client().Transport, allowAll, "EdgeFetch-Test/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	remote := browser.NewRemoteRenderer("ws"+strings.TrimPrefix(cdpSrv.URL, "http"), allowAll, "EdgeFetch-Test/1.0")
	c.SetRenderer(remote)
	defer c.Close()

	res := c.Run(context.Background(), []Request{
		{
			ID:   "js-1",
			URL:  srv.URL + "/page",
			Kind: classify.KindRender,
			Interact: &InteractSpec{
				Actions: []browser.InteractAction{{Type: "executeJavascript", Script: "big()"}},
			},
		},
		{
			ID:   "js-2",
			URL:  srv.URL + "/page",
			Kind: classify.KindRender,
			Interact: &InteractSpec{
				Actions: []browser.InteractAction{{Type: "executeJavascript", Script: "big()"}},
			},
		},
	}, Options{
		PauseMs:       1,
		IncludeBody:   false,
		MaxTotalBytes: 64 << 10, // Fits one ~40 KiB JS return, but NOT two (~80 KiB).
		RespectRobots: Bool(true),
	})
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if len(res[0].JavascriptReturns) != 1 {
		t.Fatalf("expected first request to keep JavascriptReturns within budget, got %+v", res[0])
	}
	if len(res[1].JavascriptReturns) != 0 || !res[1].Truncated || !strings.Contains(res[1].Problem, "batch total body budget") {
		t.Fatalf("expected second request JavascriptReturns omitted once batch budget exceeded, got %+v", res[1])
	}
}

func newCrawlMockCDPServer(t *testing.T, pageURL, html string, jsEvalResult map[string]any) *httptest.Server {
	t.Helper()
	var targetCounter atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var writeMu sync.Mutex
		send := func(v any) {
			b, _ := json.Marshal(v)
			writeMu.Lock()
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			writeMu.Unlock()
		}
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			switch req.Method {
			case "Browser.getVersion":
				send(map[string]any{"id": req.ID, "result": map[string]any{"product": "HeadlessChrome/135.0"}})
			case "Target.createBrowserContext":
				n := targetCounter.Add(1)
				send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": fmt.Sprintf("ctx-%d", n)}})
			case "Target.createTarget":
				n := targetCounter.Add(1)
				send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": fmt.Sprintf("tgt-%d", n)}})
			case "Target.attachToTarget":
				n := targetCounter.Add(1)
				send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": fmt.Sprintf("sid-%d", n)}})
			case "Page.createIsolatedWorld":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"executionContextId": 42}})
			case "Page.getFrameTree":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
					"frameTree": map[string]any{"frame": map[string]any{"id": "main-f", "loaderId": "l1", "url": pageURL}},
				}})
			case "Page.navigate":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"frameId": "main-f", "loaderId": "l2"}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Network.responseReceived", "params": map[string]any{
					"requestId": "req-doc", "frameId": "main-f", "loaderId": "l2", "type": "Document",
					"response": map[string]any{"url": pageURL, "status": 200, "headers": map[string]string{"content-type": "text/html"}},
				}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Page.frameNavigated", "params": map[string]any{
					"frame": map[string]any{"id": "main-f", "loaderId": "l2", "url": pageURL},
				}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Page.loadEventFired", "params": map[string]any{}})
			case "Runtime.evaluate":
				var ep struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(req.Params, &ep)
				switch {
				case strings.Contains(ep.Expression, "document.documentElement"):
					resVal, _ := json.Marshal(map[string]any{"html": html, "url": pageURL})
					send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
						"result": map[string]any{"type": "string", "value": string(resVal)},
					}})
				case jsEvalResult != nil && strings.Contains(ep.Expression, "big()"):
					send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
						"result": jsEvalResult,
					}})
				default:
					send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
						"result": map[string]any{"type": "string", "value": "complete"},
					}})
				}
			default:
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
			}
		}
	}))
}
