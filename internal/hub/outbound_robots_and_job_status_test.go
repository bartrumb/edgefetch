package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func TestOutboundRobotsFailClosedAndLineTerminators(t *testing.T) {
	t.Run("already expired caller ctx fails closed without caching allowAll", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		hits := 0
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				hits++
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /secret\n")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://expired.example/secret")
		expiredCtx, cancel := context.WithCancel(context.Background())
		cancel()

		err := h.checkOutboundRobots(expiredCtx, target, "EdgeFetch")
		if err == nil || !strings.Contains(err.Error(), "robots_unreachable") {
			t.Fatalf("expected robots_unreachable on expired ctx, got %v", err)
		}
		if hits != 0 {
			t.Fatalf("expected 0 outbound fetches on expired ctx, got %d", hits)
		}
		// Cache must not be poisoned: a live ctx must still fetch and enforce Disallow.
		err = h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "disallowed") {
			t.Fatalf("expected live ctx to fetch and enforce Disallow, got %v", err)
		}
		if hits != 1 {
			t.Fatalf("expected 1 fetch on live ctx, got %d", hits)
		}
	})

	t.Run("DNS NXDOMAIN fails closed and caches distressed state", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		hits := 0
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				hits++
				return nil, fmt.Errorf(`Get %q: dial tcp: lookup nonexistent.invalid on 127.0.0.11:53: no such host`, r.URL.String())
			}),
		}
		target, _ := url.Parse("https://nonexistent.invalid/page")
		if err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch"); err == nil || !strings.Contains(err.Error(), "robots_unreachable") {
			t.Fatalf("expected robots_unreachable on NXDOMAIN, got %v", err)
		}
		if err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch"); err == nil || !strings.Contains(err.Error(), "robots_unreachable") {
			t.Fatalf("expected cached robots_unreachable on NXDOMAIN retry, got %v", err)
		}
		if hits != 1 {
			t.Fatalf("expected 1 fetch (distressed entry cached), got %d", hits)
		}
	})

	t.Run("Do pre-header timeout with live caller ctx proceeds with 60s distress TTL", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		hits := 0
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				hits++
				return nil, context.DeadlineExceeded
			}),
		}
		target, _ := url.Parse("https://slow-robots.example/page")
		if err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch"); err != nil {
			t.Fatalf("expected pre-header timeout to proceed per robots parity contract, got %v", err)
		}
		key := outboundRobotsCacheKey(target, "EdgeFetch")
		ent, cached := h.getCachedOutboundRobots(key, time.Now())
		if !cached || !ent.allowAll {
			t.Fatalf("expected cached allowAll entry after pre-header timeout, got cached=%v entry=%+v", cached, ent)
		}
		if ttl := time.Until(ent.expiresAt); ttl <= 0 || ttl > outboundRobotsDistressTTL+time.Second {
			t.Fatalf("expected ~60s distress TTL, got %v", ttl)
		}
		if err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch"); err != nil {
			t.Fatalf("expected cached allowAll hit, got %v", err)
		}
		if hits != 1 {
			t.Fatalf("expected 1 fetch due to distress TTL cache, got %d", hits)
		}
	})

	t.Run("mid-flight caller cancel does not poison cache or look like tarpit", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		ctx, cancel := context.WithCancel(context.Background())
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				cancel()
				return nil, errors.New("aborted")
			}),
		}
		target, _ := url.Parse("https://cancel-mid.example/page")
		if err := h.checkOutboundRobots(ctx, target, "EdgeFetch"); err == nil || !strings.Contains(err.Error(), "robots_unreachable") {
			t.Fatalf("expected robots_unreachable on mid-flight cancel, got %v", err)
		}
		key := outboundRobotsCacheKey(target, "EdgeFetch")
		if _, cached := h.getCachedOutboundRobots(key, time.Now()); cached {
			t.Fatal("mid-flight caller cancel must not cache robots entry")
		}
	})

	t.Run("TrimToCompleteRobotsLines handles all Unicode line terminators", func(t *testing.T) {
		for _, tc := range []struct {
			name, in, want string
		}{
			{"LF", "a\nb\nc", "a\nb\n"},
			{"CR", "a\rb\rc", "a\rb\r"},
			{"NEL", "a\u0085b\u0085partial", "a\u0085b\u0085"},
			{"LS", "a\u2028b\u2028partial", "a\u2028b\u2028"},
			{"PS", "a\u2029b\u2029partial", "a\u2029b\u2029"},
			{"no terminator", "partial-only", ""},
			{"split multi-byte terminator", "a\nb\xe2\x80", "a\n"},
		} {
			if got := politeness.TrimToCompleteRobotsLines(tc.in); got != tc.want {
				t.Errorf("%s: TrimToCompleteRobotsLines(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
			}
		}
	})
}

func TestEphemeralSuppressesHistoryAndCollectionIngest(t *testing.T) {
	st, err := hubstore.NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("open hubstore: %v", err)
	}
	srv := &Server{
		cfg:        Config{},
		allow:      func(*url.URL) error { return nil },
		store:      st,
		agents:     make(map[string]*agentSession),
		cooldowns:  make(map[string]time.Time),
		affinities: make(map[string]affinityEntry),
		now:        time.Now,
	}
	// Trigger DispatchOrFallback with an ephemeral context and ensure no crawl events are written.
	_, _, _, _ = srv.DispatchOrFallback(withSuppressHistory(context.Background()), crawl.FetchCall{
		Requests: []crawl.Request{{ID: "1", URL: "https://private-ephemeral.example/", Kind: classify.KindScrape}},
	}, "agent", "", nil)
	if evs := st.ListPortalEvents(50, 50); len(evs) != 0 {
		t.Fatalf("expected 0 events with suppressed history, got %d: %+v", len(evs), evs)
	}

	ingested := 0
	h := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			if !historySuppressed(ctx) {
				t.Errorf("expected historySuppressed(ctx)=true during ephemeral extract")
			}
			return crawl.FetchReply{Results: []crawl.Result{{
				ID: call.Requests[0].ID, URL: call.Requests[0].URL, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html", Body: "<html><body><h1>Hello</h1><p>World content here.</p></body></html>",
			}}}, "fake", http.StatusOK, nil
		},
		IngestCollectionPage: func(_ context.Context, _ CollectionDocInput) (int, error) {
			ingested++
			return 1, nil
		},
	})
	_, _, status := h.ExecuteExtract(context.Background(), map[string]any{
		"urls": []any{"https://ephemeral.example/doc"}, "collectionId": "docs", "ephemeral": true,
	}, nil, "owner")
	if status != http.StatusOK {
		t.Fatalf("expected 200 from ephemeral extract, got %d", status)
	}
	if ingested != 0 {
		t.Fatalf("expected 0 collection ingests on ephemeral extract, got %d", ingested)
	}
}

func TestCancelledAgentRunCannotBeOverwrittenAndDeleteReturnsRealStatus(t *testing.T) {
	t.Run("hubstore PutJob refuses overwriting cancelled and DeleteOrCancelJob updates payload status", func(t *testing.T) {
		st, err := hubstore.NewStore(t.TempDir(), 0)
		if err != nil {
			t.Fatalf("open hubstore: %v", err)
		}
		st.PutJob("agent", "agt_1", "alice", map[string]any{
			"status":  "processing",
			"payload": map[string]any{"id": "agt_1", "status": "processing"},
		})
		cancelled, ok := st.DeleteOrCancelJob("agent", "agt_1", "alice")
		if !ok || cancelled["status"] != "cancelled" {
			t.Fatalf("expected cancelled job, got ok=%v data=%+v", ok, cancelled)
		}
		if payload, _ := cancelled["payload"].(map[string]any); payload["status"] != "cancelled" {
			t.Fatalf("expected nested payload.status=cancelled, got %+v", cancelled["payload"])
		}
		st.PutJob("agent", "agt_1", "alice", map[string]any{
			"status":  "completed",
			"payload": map[string]any{"id": "agt_1", "status": "completed"},
		})
		got, ok := st.GetJob("agent", "agt_1", "alice")
		if !ok || got["status"] != "cancelled" {
			t.Fatalf("PutJob overwrote terminal cancelled status: %+v", got)
		}
	})

	t.Run("in-memory putJob refuses overwrite, agentRun reconciles status, DELETE handles 404 and completed", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.putJob(context.Background(), AsyncJobRecord{
			Kind: "agent", ID: "agt_mem", OwnerID: "owner", Status: jobProcessing,
			UpdatedAtMs: time.Now().UnixMilli(),
			Payload:     map[string]any{"id": "agt_mem", "status": string(agentloop.StatusProcessing)},
		})
		if !h.cancelJob(context.Background(), "agent", "agt_mem", "owner") {
			t.Fatal("expected cancelJob to succeed")
		}
		h.putJob(context.Background(), AsyncJobRecord{
			Kind: "agent", ID: "agt_mem", OwnerID: "owner", Status: jobCompleted,
			UpdatedAtMs: time.Now().UnixMilli(),
			Payload:     map[string]any{"id": "agt_mem", "status": string(agentloop.StatusCompleted)},
		})
		rec, ok := h.agentRun(context.Background(), "agt_mem", "owner")
		if !ok || rec.Status != agentloop.StatusCancelled {
			t.Fatalf("expected reconciled cancelled status, got ok=%v rec=%+v", ok, rec)
		}

		// DELETE on missing agent returns 404 with {ok:false, error:...}.
		p := AuthPrincipal{Authenticated: true, IsOwner: true, Kind: "owner", UserID: "owner", Scopes: []string{"*"}}
		w, body := doJSONReq(t, h, http.MethodDelete, "/v1/agent/agt_missing", nil, nil, &p)
		if w.Code != http.StatusNotFound || body["ok"] != false || body["error"] == nil {
			t.Fatalf("expected 404 {ok:false,error:...}, got %d %+v", w.Code, body)
		}

		// DELETE on completed agent reports real status ("completed"), not "cancelled".
		h.putJob(context.Background(), AsyncJobRecord{
			Kind: "agent", ID: "agt_done", OwnerID: "owner", Status: jobCompleted,
			UpdatedAtMs: time.Now().UnixMilli(),
			Payload:     map[string]any{"id": "agt_done", "status": string(agentloop.StatusCompleted)},
		})
		w, body = doJSONReq(t, h, http.MethodDelete, "/v1/agent/agt_done", nil, nil, &p)
		if w.Code != http.StatusOK || body["ok"] != true || body["status"] != jobCompleted {
			t.Fatalf("expected 200 {ok:true,status:completed}, got %d %+v", w.Code, body)
		}
	})
}

func TestMaySeeFleetFailClosed(t *testing.T) {
	cases := []struct {
		name string
		p    AuthPrincipal
		want bool
	}{
		{"zero value", AuthPrincipal{}, false},
		{"unauthenticated owner role", AuthPrincipal{Role: "owner"}, false},
		{"unauthenticated IsOwner", AuthPrincipal{IsOwner: true}, false},
		{"authenticated member", AuthPrincipal{Authenticated: true, Role: "member", UserID: "gh_1"}, false},
		{"authenticated owner with UserID empty", AuthPrincipal{Authenticated: true, Role: "member"}, false},
		{"authenticated role owner", AuthPrincipal{Authenticated: true, Role: "owner", UserID: "gh_1"}, true},
		{"authenticated IsOwner", AuthPrincipal{Authenticated: true, IsOwner: true, UserID: "owner"}, true},
	}
	for _, tc := range cases {
		if got := tc.p.MaySeeFleet(); got != tc.want {
			t.Errorf("%s: MaySeeFleet() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBinaryImageArtifactsAndAutoCapAndValidation(t *testing.T) {
	// 1x1 PNG plus padding to test size caps and validation.
	pngHeader, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	validB64 := base64.StdEncoding.EncodeToString(pngHeader)

	var persisted string
	h := NewRouteHandler(RouteDeps{
		PersistRawArtifact: func(_ context.Context, raw, _, _ string) (string, error) {
			persisted = raw
			return "raw_img_1", nil
		},
	})
	plan := fetchtool.Plan{IncludeBody: false, InlineChars: 100}
	ids := h.storeHiddenText(context.Background(), "owner", plan, []crawl.Result{{
		Outcome: classify.OutcomeOK, BodyEncoding: "base64", Body: validB64, ContentType: "image/png",
	}})
	if ids[0] != "raw_img_1" || persisted != validB64 {
		t.Fatalf("expected base64 body persisted via PersistRawArtifact, got ids=%+v len=%d", ids, len(persisted))
	}

	// Corrupt base64 body with valid PNG header must fail full validation.
	corruptRaw := append(append([]byte(nil), pngHeader...), make([]byte, 32)...)
	corruptB64 := base64.StdEncoding.EncodeToString(corruptRaw)
	corruptB64 = corruptB64[:len(corruptB64)-8] + "!!!!" + corruptB64[len(corruptB64)-4:]
	if _, ok := decodedImageLen(corruptB64); ok {
		t.Fatal("decodedImageLen accepted corrupt base64 payload")
	}

	// Both auto mode (format=="") and explicit format:"image" allow up to 4 MiB; >4 MiB is not inlined.
	hMem := NewRouteHandler(RouteDeps{})
	midPNG := append(append([]byte(nil), pngHeader...), bytes.Repeat([]byte{0x42}, 2*1024*1024+1024)...)
	midB64 := base64.StdEncoding.EncodeToString(midPNG)
	midArtID := hMem.persistRawArtifact(context.Background(), midB64, "owner", "public")
	owner := AuthPrincipal{Authenticated: true, IsOwner: true, Kind: "owner", UserID: "owner", Scopes: []string{"*"}}

	autoMidRep := hMem.artifactForMCP(context.Background(), "read_artifact", map[string]any{"blobSha256": midArtID}, owner)
	if autoMidRep.outcome.Status != http.StatusOK || autoMidRep.body["_mcpImageData"] != midB64 {
		t.Fatalf("expected auto read_artifact to inline <=4 MiB image as _mcpImageData, got status=%d hasData=%v", autoMidRep.outcome.Status, autoMidRep.body["_mcpImageData"] != nil)
	}
	imgMidRep := hMem.artifactForMCP(context.Background(), "read_artifact", map[string]any{"blobSha256": midArtID, "format": "image"}, owner)
	if imgMidRep.outcome.Status != http.StatusOK || imgMidRep.body["_mcpImageData"] != midB64 {
		t.Fatalf("expected explicit format=image to return <=4 MiB image, got status=%d hasData=%v", imgMidRep.outcome.Status, imgMidRep.body["_mcpImageData"] != nil)
	}

	oversizedPNG := append(append([]byte(nil), pngHeader...), bytes.Repeat([]byte{0x42}, 4*1024*1024+1024)...)
	oversizedB64 := base64.StdEncoding.EncodeToString(oversizedPNG)
	oversizedArtID := hMem.persistRawArtifact(context.Background(), oversizedB64, "owner", "public")
	autoOversizedRep := hMem.artifactForMCP(context.Background(), "read_artifact", map[string]any{"blobSha256": oversizedArtID}, owner)
	if autoOversizedRep.body["_mcpImageData"] != nil {
		t.Fatal("expected auto read_artifact NOT to inline >4 MiB image as _mcpImageData")
	}
}

func TestSSRFBlockedMetadataPreservedOnScrapeAndCrawl(t *testing.T) {
	h := NewRouteHandler(RouteDeps{
		AllowURL: crawl.PublicHTTPS,
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.FetchReply{Results: []crawl.Result{{
				ID: call.Requests[0].ID, URL: call.Requests[0].URL, Outcome: classify.OutcomeBlockedSSRF,
				BlockedPhase: "redirect", BlockedAddressClass: "link_local", Problem: "blocked_ssrf",
			}}}, "fake", http.StatusOK, nil
		},
	})
	ans := h.executeScrapeAnswer(context.Background(), ScrapeRequest{URL: "https://127.0.0.1/secret"}, nil, "owner")
	blocked, _ := ans.body["blocked"].(map[string]any)
	if blocked["phase"] != "target" || blocked["addressClass"] != "loopback" {
		t.Fatalf("expected target/loopback blocked metadata on scrape, got %+v", ans.body)
	}
	_, crawlBody, _ := h.readCrawlOptions(context.Background(), map[string]any{"url": "https://169.254.169.254/latest/meta-data/"}, "owner", "crw_1")
	cBlocked, _ := crawlBody["blocked"].(map[string]any)
	if cBlocked["phase"] != "target" || cBlocked["addressClass"] != "link_local" {
		t.Fatalf("expected target/link_local blocked metadata on crawl, got %+v", crawlBody)
	}
	// crawlRun.read preserves page["blocked"] in rec.Errors.
	job := &liveJob{rec: AsyncJobRecord{Kind: "crawl", Status: jobRunning}}
	u, _ := url.Parse("https://example.com/")
	run := &crawlRun{
		h: h, job: job, opts: crawlOptions{Options: crawljob.Options{Limit: 1}, root: u},
		seen: map[string]bool{"https://example.com/": true}, queue: []queuedPage{{URL: "https://example.com/"}},
	}
	run.read(context.Background(), func() bool { return true }, nil, "owner")
	snap := job.snapshot()
	if len(snap.Errors) != 1 || snap.Errors[0]["blocked"] == nil {
		t.Fatalf("expected crawlRun to preserve page[blocked], got %+v", snap.Errors)
	}
}

func TestSpaFallbackTrueIncludedInCacheKeyAndAffinityStripsWWW(t *testing.T) {
	reqDefault := ScrapeRequest{URL: "https://spa.example/"}
	reqTrue := ScrapeRequest{URL: "https://spa.example/", SpaFallback: true}
	if reqDefault.cacheURL(reqDefault.URL, reqDefault.options()) == reqTrue.cacheURL(reqTrue.URL, reqTrue.options()) {
		t.Fatal("expected spaFallback:true to produce a distinct cache key from omitted spaFallback")
	}

	if got := nodecall.CanonicalStickyHost("www.example.com"); got != "example.com" {
		t.Fatalf("CanonicalStickyHost(www.example.com) = %q, want example.com", got)
	}
	if got := nodecall.CanonicalStickyHost("www.com"); got != "www.com" {
		t.Fatalf("CanonicalStickyHost(www.com) = %q, want www.com (no remaining dot)", got)
	}
	s := &Server{
		affinities: map[string]affinityEntry{
			"shop.example": {siteID: "node-a", expiresAt: time.Now().Add(time.Minute)},
		},
		now: time.Now,
	}
	s.unpinHosts("node-a", []nodecall.Request{{Host: "www.shop.example"}}, []int{0})
	if len(s.affinities) != 0 {
		t.Fatalf("expected unpinHosts(www.shop.example) to clear apex pin, got %+v", s.affinities)
	}
}

func TestMultiScrapeHTMLCapCatalogQueryParamsAndOptionForwarding(t *testing.T) {
	t.Run("multi-scrape cuts HTML fields when maxChars is explicit without markdown", func(t *testing.T) {
		longHTML := "<main>" + strings.Repeat("a", 500) + "</main>"
		h := NewRouteHandler(RouteDeps{
			AllowURL: func(*url.URL) error { return nil },
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: call.Requests[0].ID, URL: call.Requests[0].URL, Status: 200, Outcome: classify.OutcomeOK,
					ContentType: "text/html", Body: longHTML,
				}}}, "fake", http.StatusOK, nil
			},
		})
		urls := []string{"https://htmlonly.example/"}
		ans := h.executeMultiScrapeAnswer(context.Background(), ScrapeRequest{URLs: &urls, Formats: []any{"html"}, MaxChars: 120}, nil, "owner")
		results, _ := ans.body["results"].([]map[string]any)
		if len(results) != 1 || results[0]["htmlTruncated"] != true {
			t.Fatalf("expected htmlTruncated=true in multi-scrape html-only mode, got %+v", ans.body)
		}
		if len(strField(results[0]["html"])) > 120 {
			t.Fatalf("expected html trimmed to <=120 chars, got %d", len(strField(results[0]["html"])))
		}
	})

	t.Run("capLlmsLinksForMaxChars handles LlmsDiscovery, []LlmsLink, and []any", func(t *testing.T) {
		links := make([]extract.LlmsLink, 8)
		anyLinks := make([]any, 8)
		for i := range links {
			links[i] = extract.LlmsLink{Title: fmt.Sprintf("L%d", i), URL: fmt.Sprintf("https://e.example/%d", i)}
			anyLinks[i] = map[string]any{"title": links[i].Title, "url": links[i].URL}
		}
		out1 := map[string]any{"llms": &extract.LlmsDiscovery{Found: true, RelatedLinks: links}}
		capLlmsLinksForMaxChars(out1, 1500)
		if got := len(out1["llms"].(*extract.LlmsDiscovery).RelatedLinks); got != 5 {
			t.Fatalf("LlmsDiscovery cap = %d, want 5", got)
		}
		out2 := map[string]any{"llms": map[string]any{"relatedLinks": links}}
		capLlmsLinksForMaxChars(out2, 1500)
		if got := len(out2["llms"].(map[string]any)["relatedLinks"].([]extract.LlmsLink)); got != 5 {
			t.Fatalf("[]LlmsLink cap = %d, want 5", got)
		}
		out3 := map[string]any{"llmsTxt": map[string]any{"relatedLinks": anyLinks}}
		capLlmsLinksForMaxChars(out3, 1500)
		if got := len(out3["llmsTxt"].(map[string]any)["relatedLinks"].([]any)); got != 5 {
			t.Fatalf("[]any cap = %d, want 5", got)
		}
	})

	t.Run("HandleCatalogRecords parses extended query params", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		p := AuthPrincipal{Authenticated: true, IsOwner: true, Kind: "owner", UserID: "owner", Scopes: []string{"*"}}
		availTrue, availFalse := true, false
		price25, price100 := 25.0, 100.0
		catID := "cat_test_123456"
		h.catSt.remember(storedCatalogRun{
			UserID:  "owner",
			Summary: catalog.CatalogStatusSummary{CatalogID: catID, Status: "completed", Platform: "shopify", Origin: "https://shop.example"},
			Records: []catalog.CatalogRecord{
				{Title: "Blue Mug", Tags: []string{"kitchen"}, Variants: []catalog.CatalogVariantRecord{{Price: &price25, Available: &availTrue}}},
				{Title: "Red Sofa", Tags: []string{"furniture"}, Variants: []catalog.CatalogVariantRecord{{Price: &price100, Available: &availFalse}}},
				{Title: "Green Mug", Tags: []string{"kitchen"}, Variants: []catalog.CatalogVariantRecord{{Price: &price25, Available: &availTrue}}},
			},
			Bytes: 256,
		})
		req := httptest.NewRequest(http.MethodGet, "/v1/catalog/"+catID+"/records?tag=kitchen&inStockOnly=true&minPrice=10&maxPrice=50&query=mug&queryFields=title&cursor=1", nil)
		req = req.WithContext(WithPrincipal(req.Context(), p))
		rec := httptest.NewRecorder()
		h.HandleCatalogRecords(rec, req, catID)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if rec.Code != http.StatusOK || out["matchedProducts"] != float64(2) || out["returned"] != float64(1) {
			t.Fatalf("unexpected catalog records reply: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("extractPageRequest forwards target, site, and shared fetch options", func(t *testing.T) {
		req := extractPageRequest(map[string]any{
			"target": "agent", "site": "site-1", "onlyMainContent": false, "waitForMs": 500, "discoverLlmsTxt": false,
		})
		if req.Target != "agent" || req.Site != "site-1" || req.OnlyMainContent == nil || *req.OnlyMainContent || req.WaitForMs != 500 || req.DiscoverLlmsTxt == nil || *req.DiscoverLlmsTxt {
			t.Fatalf("extractPageRequest dropped options: %+v", req)
		}
	})

	t.Run("resolveMcpSecret preserves 503 vault_master_key_unconfigured", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{VaultMasterKey: ""})
		_, fail := h.resolveMcpSecret(ConnectedMcpConfig{
			ID: "s1", EndpointURL: "https://mcp.example/rpc", SealedAuth: "v1.bad.bad.bad",
		}, "owner", "https://mcp.example")
		if fail == nil || fail.Status != 503 || fail.Error != "vault_master_key_unconfigured" {
			t.Fatalf("expected 503 vault_master_key_unconfigured, got %+v", fail)
		}
	})

	t.Run("ExecuteCompany and ExecuteSalaries honor includeMarkdown:false", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{
			AllowURL: func(*url.URL) error { return nil },
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				if strings.Contains(call.Requests[0].URL, "example.com") {
					return crawl.FetchReply{Results: []crawl.Result{{
						ID: call.Requests[0].ID, URL: call.Requests[0].URL, Status: 200, Outcome: classify.OutcomeOK,
						ContentType: "text/html", Body: "<html><head><title>Acme</title><meta name='description' content='Acme widgets'></head><body><h1>Acme</h1></body></html>",
					}}}, "fake", http.StatusOK, nil
				}
				return crawl.FetchReply{Results: []crawl.Result{{ID: call.Requests[0].ID, URL: call.Requests[0].URL, Status: 404, Outcome: classify.OutcomeNotFound}}}, "fake", http.StatusOK, nil
			},
		})
		comp, st := h.ExecuteCompany(context.Background(), map[string]any{"domain": "example.com", "includeMarkdown": false}, nil, "owner")
		if st != http.StatusOK {
			t.Fatalf("ExecuteCompany failed: %d %+v", st, comp)
		}
		if _, hasMD := comp["markdown"]; hasMD {
			t.Fatalf("expected markdown omitted when includeMarkdown:false, got %+v", comp)
		}
		nowMs := time.Now().UnixMilli()
		family, _ := jobs.MatchTitleQuery("Software Engineer")
		_ = h.salaries.Record([]jobs.SalaryObservation{
			{URL: "https://jobs.example/1", TitleRaw: "Software Engineer", TitleFamily: family, Min: 100000, Max: 150000, MinAnnual: 100000, MaxAnnual: 150000, Currency: "USD", Period: jobs.PayPeriodYear, Basis: jobs.PayBasisBase, SeenAt: nowMs, Source: "greenhouse"},
			{URL: "https://jobs.example/2", TitleRaw: "Software Engineer", TitleFamily: family, Min: 110000, Max: 160000, MinAnnual: 110000, MaxAnnual: 160000, Currency: "USD", Period: jobs.PayPeriodYear, Basis: jobs.PayBasisBase, SeenAt: nowMs, Source: "greenhouse"},
			{URL: "https://jobs.example/3", TitleRaw: "Software Engineer", TitleFamily: family, Min: 120000, Max: 170000, MinAnnual: 120000, MaxAnnual: 170000, Currency: "USD", Period: jobs.PayPeriodYear, Basis: jobs.PayBasisBase, SeenAt: nowMs, Source: "greenhouse"},
			{URL: "https://jobs.example/4", TitleRaw: "Software Engineer", TitleFamily: family, Min: 130000, Max: 180000, MinAnnual: 130000, MaxAnnual: 180000, Currency: "USD", Period: jobs.PayPeriodYear, Basis: jobs.PayBasisBase, SeenAt: nowMs, Source: "greenhouse"},
			{URL: "https://jobs.example/5", TitleRaw: "Software Engineer", TitleFamily: family, Min: 140000, Max: 190000, MinAnnual: 140000, MaxAnnual: 190000, Currency: "USD", Period: jobs.PayPeriodYear, Basis: jobs.PayBasisBase, SeenAt: nowMs, Source: "greenhouse"},
		})
		sal, st := h.ExecuteSalaries(context.Background(), map[string]any{"title": "Software Engineer", "includeMarkdown": false}, nil, "owner")
		if st != http.StatusOK {
			t.Fatalf("ExecuteSalaries failed: %d %+v", st, sal)
		}
		if _, hasMD := sal["markdown"]; hasMD {
			t.Fatalf("expected salaries markdown omitted when includeMarkdown:false, got %+v", sal)
		}
	})

	t.Run("jsonObjectOf enforces MaxChunkJSONBytes cap", func(t *testing.T) {
		doc := &docformat.Doc{Kind: docformat.KindJSON}
		oversized := `{"k":"` + strings.Repeat("a", jobs.MaxChunkJSONBytes) + `"}`
		if got := jsonObjectOf(doc, oversized); got != nil {
			t.Fatalf("expected nil for oversized JSON object, got %d keys", len(got))
		}
		if got := jsonObjectOf(doc, `{"ok":true}`); got == nil || got["ok"] != true {
			t.Fatalf("expected parsed small JSON object, got %+v", got)
		}
	})
}

func TestNewServerInheritsFallbackCrawlerSleep(t *testing.T) {
	silent := slog.New(slog.NewTextHandler(io.Discard, nil))
	allowAll := func(*url.URL) error { return nil }

	t.Run("inherits overridden FallbackCrawler.Sleep for in-budget waits and still blocks over-budget with 429", func(t *testing.T) {
		var hits atomic.Int32
		local := crawl.NewCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/robots.txt") {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			hits.Add(1)
			hdr := make(http.Header)
			hdr.Set("Content-Type", "text/html")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader("<html><body><h1>Pace</h1></body></html>")),
				Request:    r,
			}, nil
		}), allowAll, crawl.DefaultUserAgent, silent)
		var slept atomic.Int64
		local.Sleep = func(_ context.Context, d time.Duration) error {
			slept.Add(int64(d))
			return nil
		}

		s := NewServer(Config{FallbackCrawler: local, Allow: allowAll, Logger: silent})
		defer s.Close()

		// 1. In-budget hostWait invokes inherited local.Sleep and completes promptly.
		s.mu.Lock()
		s.hostWaits["pace.example.com"] = time.Now().Add(2 * time.Second)
		s.mu.Unlock()
		started := time.Now()
		reply, via, status, err := s.DispatchOrFallback(context.Background(), crawl.FetchCall{
			MaxSeconds: 30,
			Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
			Requests:   []crawl.Request{{ID: "0", URL: "https://pace.example.com/ok", Kind: classify.KindPage}},
		}, "auto", "", nil)
		elapsed := time.Since(started)
		if err != nil || status != http.StatusOK || via != "local-hub" || len(reply.Results) != 1 || reply.Results[0].Outcome != classify.OutcomeOK {
			t.Fatalf("in-budget fallback failed: status=%d via=%q err=%v reply=%+v", status, via, err, reply)
		}
		if time.Duration(slept.Load()) < time.Second {
			t.Fatalf("expected inherited Sleep >= 1s, got %v", time.Duration(slept.Load()))
		}
		if elapsed >= 500*time.Millisecond {
			t.Fatalf("expected fast completion using no-op inherited Sleep, took %v", elapsed)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 origin hit, got %d", hits.Load())
		}

		// 2. Over-budget hostWait still refuses with 429 Retry-After without hitting origin.
		s.mu.Lock()
		s.hostWaits["pace.example.com"] = time.Now().Add(120 * time.Second)
		delete(s.hostPaceOnly, "pace.example.com")
		s.mu.Unlock()
		_, _, status, err = s.DispatchOrFallback(context.Background(), crawl.FetchCall{
			MaxSeconds: 5,
			Requests:   []crawl.Request{{ID: "0", URL: "https://pace.example.com/blocked", Kind: classify.KindPage}},
		}, "auto", "", nil)
		if status != http.StatusTooManyRequests || retryAfterSeconds(err) < 110 || hits.Load() != 1 {
			t.Fatalf("over-budget fallback: status=%d retryAfter=%d hits=%d err=%v", status, retryAfterSeconds(err), hits.Load(), err)
		}
	})

	t.Run("default FallbackCrawler.Sleep remains real context-aware sleep", func(t *testing.T) {
		local := crawl.NewCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Errorf("unexpected origin hit: %s", r.URL)
			return nil, errors.New("unexpected")
		}), allowAll, crawl.DefaultUserAgent, silent)
		s := NewServer(Config{FallbackCrawler: local, Allow: allowAll, Logger: silent})
		defer s.Close()

		s.mu.Lock()
		s.hostWaits["ctx.example.com"] = time.Now().Add(5 * time.Second)
		s.mu.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		started := time.Now()
		_, _, status, _ := s.DispatchOrFallback(ctx, crawl.FetchCall{
			MaxSeconds: 30,
			Requests:   []crawl.Request{{ID: "0", URL: "https://ctx.example.com/cancel", Kind: classify.KindPage}},
		}, "auto", "", nil)
		elapsed := time.Since(started)
		if status == http.StatusOK {
			t.Fatalf("expected non-200 status after context cancellation, got %d", status)
		}
		if elapsed >= 2*time.Second {
			t.Fatalf("expected prompt cancellation return, took %v", elapsed)
		}
	})
}
