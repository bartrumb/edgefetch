package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
)

func jobTestPage(title string, links ...string) crawl.Result {
	var b strings.Builder
	fmt.Fprintf(&b, "<html><head><title>%s</title></head><body><main><h1>%s</h1><p>%s</p>", title, title, strings.Repeat("Readable text about this page. ", 12))
	for _, l := range links {
		fmt.Fprintf(&b, `<p><a href="%s">Link to %s</a></p>`, l, l)
	}
	b.WriteString("</main></body></html>")
	return crawl.Result{ContentType: "text/html; charset=utf-8", Body: b.String()}
}

func waitForJob(t *testing.T, h *RouteHandler, kind, id, owner string) AsyncJobRecord {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		rec, ok := h.getJob(context.Background(), kind, id, owner)
		if !ok {
			t.Fatalf("%s job %s is gone", kind, id)
		}
		if !jobIsActive(rec.Status) {
			return *rec
		}
	}
	t.Fatalf("%s job %s never finished", kind, id)
	return AsyncJobRecord{}
}

func jobURLs(rec AsyncJobRecord) []string {
	var out []string
	for _, page := range rec.Data {
		out = append(out, strField(page["url"]))
	}
	return out
}

// blockingHandler answers no fetch until the fetch's context ends or release is closed.
func blockingHandler(t *testing.T) (h *RouteHandler, started chan struct{}, release func()) {
	t.Helper()
	started, free := make(chan struct{}, 64), make(chan struct{})
	h = NewRouteHandler(RouteDeps{
		AllowURL: crawl.PublicHTTPS,
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			started <- struct{}{}
			var rep crawl.FetchReply
			select {
			case <-ctx.Done():
				return rep, "agent:test", 0, ctx.Err()
			case <-free:
			}
			for _, rq := range call.Requests {
				rep.Results = append(rep.Results, crawl.Result{ID: rq.ID, URL: rq.URL, Status: 404, Outcome: classify.OutcomeSkip})
			}
			return rep, "agent:test", 200, nil
		},
	})
	release = sync.OnceFunc(func() { close(free) })
	t.Cleanup(func() { release(); h.Close() })
	return h, started, release
}

func TestBatchScrapeRunsAfterTheRequestEnds(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{"https://docs.example.com/a": jobTestPage("Page A"), "https://docs.example.com/b": jobTestPage("Page B")}.handler(t, &calls)
	t.Cleanup(h.Close)
	ctx, cancel := context.WithCancel(context.Background())
	out, st := h.ExecuteBatchScrape(ctx, map[string]any{"urls": []any{"https://docs.example.com/a", "https://docs.example.com/b", "https://docs.example.com/missing"}}, http.Header{}, "owner", "https://hub.example.com")
	cancel()
	id := strField(out["id"])
	if st != http.StatusAccepted || out["status"] != jobScraping || out["url"] != "https://hub.example.com/v1/batch/scrape/"+id || !strings.HasPrefix(id, "bch_") {
		t.Fatalf("start: %d %v", st, out)
	}
	rec := waitForJob(t, h, "batch", id, "owner")
	if rec.Status != jobCompleted || rec.Total != 3 || rec.Completed != 2 || rec.Failed != 1 || len(rec.Errors) != 1 {
		t.Fatalf("finished: %+v", rec)
	}
	if rec.Errors[0]["url"] != "https://docs.example.com/missing" {
		t.Fatalf("errors: %v", rec.Errors)
	}
}

func TestBatchScrapeSyncAnswersWithPages(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{"https://docs.example.com/a": jobTestPage("Page A")}.handler(t, &calls)
	out, st := h.ExecuteBatchScrape(context.Background(), map[string]any{"urls": []any{"https://docs.example.com/a"}, "sync": true}, http.Header{}, "owner", "")
	if data, _ := out["data"].([]map[string]any); st != http.StatusOK || out["status"] != jobCompleted || len(data) != 1 {
		t.Fatalf("sync: %d %v", st, out)
	}
}

func TestBatchScrapeRefusals(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	many := make([]any, 101)
	for i := range many {
		many[i] = fmt.Sprintf("https://docs.example.com/%d", i)
	}
	ok := []any{"https://docs.example.com/a"}
	for want, payload := range map[string]map[string]any{
		"missing_urls":                  {},
		"too_many_urls":                 {"urls": many},
		"invalid_url":                   {"urls": []any{"https://docs.example.com/a", "http://127.0.0.1/"}},
		"session_cookies_not_supported": {"urls": ok, "cookies": "a=b"},
		"robots_required":               {"urls": ok, "respectRobots": false},
	} {
		if out, st := h.ExecuteBatchScrape(context.Background(), payload, http.Header{}, "owner", ""); st != http.StatusBadRequest || out["error"] != want {
			t.Errorf("%s: %d %v", want, st, out)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("refused batches must not fetch: %v", calls)
	}
}

func TestCancelStopsARunningJob(t *testing.T) {
	h, started, _ := blockingHandler(t)
	out, _ := h.ExecuteBatchScrape(context.Background(), map[string]any{"urls": []any{"https://docs.example.com/a"}}, http.Header{}, "alice", "")
	id := strField(out["id"])
	<-started
	if h.cancelJob(context.Background(), "batch", id, "bob") {
		t.Fatal("another member cancelled the job")
	}
	if _, ok := h.getJob(context.Background(), "batch", id, "bob"); ok {
		t.Fatal("another member read the job")
	}
	if !h.cancelJob(context.Background(), "batch", id, "alice") {
		t.Fatal("the member could not cancel their own job")
	}
	h.jobs.wg.Wait()
	if rec, ok := h.storedJob(context.Background(), "batch", id, "alice"); !ok || rec.Status != jobCancelled || rec.Completed+rec.Failed != 0 {
		t.Fatalf("stored after cancel: %+v", rec)
	}
}

func TestJobOwnerIsolationLiveAndMemory(t *testing.T) {
	h, started, _ := blockingHandler(t)
	ctx := context.Background()

	// Live member job: owner and empty caller must not read or cancel it.
	out, st := h.ExecuteBatchScrape(ctx, map[string]any{"urls": []any{"https://docs.example.com/a"}}, http.Header{}, "alice", "")
	if st != http.StatusAccepted {
		t.Fatalf("start alice job: %d %v", st, out)
	}
	memberID := strField(out["id"])
	<-started
	for _, caller := range []string{"owner", "", "bob"} {
		if _, ok := h.getJob(ctx, "batch", memberID, caller); ok {
			t.Fatalf("caller %q read alice's live job", caller)
		}
		if h.cancelJob(ctx, "batch", memberID, caller) {
			t.Fatalf("caller %q cancelled alice's live job", caller)
		}
	}
	if !h.cancelJob(ctx, "batch", memberID, "alice") {
		t.Fatal("alice could not cancel her own live job")
	}
	h.jobs.wg.Wait()

	// Stored member job in memory mode: owner must not read or cancel it.
	for _, caller := range []string{"owner", "", "bob"} {
		if _, ok := h.storedJob(ctx, "batch", memberID, caller); ok {
			t.Fatalf("caller %q read alice's stored job", caller)
		}
		if h.cancelStoredJob(ctx, "batch", memberID, caller) {
			t.Fatalf("caller %q cancelled alice's stored job", caller)
		}
	}

	// Stored owner job with empty OwnerID in memory mode: members must not read or cancel it; owner can.
	h.putJob(ctx, AsyncJobRecord{Kind: "crawl", ID: "crw_owner_empty", OwnerID: "", Status: jobRunning, UpdatedAtMs: time.Now().UnixMilli()})
	if _, ok := h.storedJob(ctx, "crawl", "crw_owner_empty", "alice"); ok {
		t.Fatal("member read owner job with empty OwnerID")
	}
	if h.cancelStoredJob(ctx, "crawl", "crw_owner_empty", "alice") {
		t.Fatal("member cancelled owner job with empty OwnerID")
	}
	if _, ok := h.storedJob(ctx, "crawl", "crw_owner_empty", "owner"); !ok {
		t.Fatal("owner could not read owner job with empty OwnerID")
	}
	if !h.cancelStoredJob(ctx, "crawl", "crw_owner_empty", "owner") {
		t.Fatal("owner could not cancel owner job with empty OwnerID")
	}
}

func TestMemberJobLimit(t *testing.T) {
	h, _, _ := blockingHandler(t)
	start := func(owner string) int {
		_, st := h.ExecuteBatchScrape(context.Background(), map[string]any{"urls": []any{"https://docs.example.com/a"}}, http.Header{}, owner, "")
		return st
	}
	for range crawljob.MemberJobsAtOnce {
		if st := start("alice"); st != http.StatusAccepted {
			t.Fatalf("start: %d", st)
		}
	}
	if st := start("alice"); st != http.StatusTooManyRequests {
		t.Fatalf("one job too many: %d", st)
	}
	if st := start("bob"); st != http.StatusAccepted {
		t.Fatalf("another member is limited too: %d", st)
	}
}

func TestShutdownAndRestartEndJobs(t *testing.T) {
	h, started, _ := blockingHandler(t)
	out, _ := h.ExecuteCrawl(context.Background(), map[string]any{"url": "https://docs.example.com/", "sitemap": "skip"}, http.Header{}, "owner", "")
	<-started
	h.Close()
	if rec, ok := h.storedJob(context.Background(), "crawl", strField(out["id"]), "owner"); !ok || rec.Status != jobFailed {
		t.Fatalf("after shutdown: %+v", rec)
	}
	if _, st := h.ExecuteCrawl(context.Background(), map[string]any{"url": "https://docs.example.com/"}, http.Header{}, "owner", ""); st != http.StatusServiceUnavailable {
		t.Fatalf("a closed hub started a crawl: %d", st)
	}
	// A record still marked as running that no process works on was cut off by a restart.
	h.putJob(context.Background(), AsyncJobRecord{Kind: "crawl", ID: "crw_cut", OwnerID: "owner", Status: jobRunning, UpdatedAtMs: time.Now().UnixMilli()})
	if rec, _ := h.getJob(context.Background(), "crawl", "crw_cut", "owner"); rec.Status != jobFailed || len(rec.Errors) != 1 {
		t.Fatalf("interrupted job: %+v", rec)
	}
}

func TestCrawlFollowsItsRules(t *testing.T) {
	site := mapTestSite{
		"https://docs.example.com/guide":           jobTestPage("Guide", "/blog/post", "/guide/one?utm_source=x", "/guide/one#top", "/guide/private/x", "https://other.example.net/", "http://docs.example.com/guide/plain"),
		"https://docs.example.com/guide/one":       jobTestPage("One", "/guide/two"),
		"https://docs.example.com/guide/two":       jobTestPage("Two", "/guide/three"),
		"https://docs.example.com/guide/three":     jobTestPage("Three"),
		"https://docs.example.com/blog/post":       jobTestPage("Post"),
		"https://docs.example.com/guide/private/x": jobTestPage("Private"),
		"https://other.example.net/":               jobTestPage("Other"),
	}
	run := func(extra map[string]any) []string {
		t.Helper()
		var calls [][]crawl.Request
		payload := map[string]any{"url": "https://docs.example.com/guide", "sitemap": "skip", "sync": true}
		for k, v := range extra {
			payload[k] = v
		}
		h := site.handler(t, &calls)
		out, st := h.ExecuteCrawl(context.Background(), payload, http.Header{}, "owner", "")
		if st != http.StatusOK || out["status"] != jobCompleted {
			t.Fatalf("%v: %d %v", extra, st, out)
		}
		return jobURLs(waitForJob(t, h, "crawl", strField(out["id"]), "owner"))
	}
	root, one, two, post, private, other := "https://docs.example.com/guide", "https://docs.example.com/guide/one", "https://docs.example.com/guide/two", "https://docs.example.com/blog/post", "https://docs.example.com/guide/private/x", "https://other.example.net/"
	for _, tc := range []struct {
		name  string
		extra map[string]any
		want  []string
	}{
		{"pages below the start page first, then the rest, two links deep", nil, []string{root, one, private, post, two}},
		{"limit", map[string]any{"limit": float64(2)}, []string{root, one}},
		{"depth 0 reads one page", map[string]any{"maxDepth": float64(0)}, []string{root}},
		{"excludePaths", map[string]any{"excludePaths": []any{"/guide/private"}, "maxDepth": float64(1)}, []string{root, one, post}},
		{"stay below the start page", map[string]any{"crawlEntireDomain": false, "maxDepth": float64(1)}, []string{root, one, private}},
		{"external links", map[string]any{"allowExternalLinks": true, "maxDepth": float64(1)}, []string{root, one, private, post, other}},
	} {
		if got := run(tc.extra); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %v\nwant %v", tc.name, got, tc.want)
		}
	}
}

// The test site, like some servers, knows a page only by the address with the slash.
func TestCrawlReadsTheAddressThatASiteLinksTo(t *testing.T) {
	site := mapTestSite{
		"https://docs.example.com/guide/":     jobTestPage("Guide", "/guide", "/guide/one/", "/guide/one", "/guide/two"),
		"https://docs.example.com/guide/one/": jobTestPage("One", "/guide/two/"),
		"https://docs.example.com/guide/two":  jobTestPage("Two"),
	}
	for _, tc := range []struct {
		dedupe bool
		failed int
	}{{true, 0}, {false, 3}} {
		var calls [][]crawl.Request
		h := site.handler(t, &calls)
		out, st := h.ExecuteCrawl(context.Background(), map[string]any{"url": "https://docs.example.com/guide/", "sitemap": "skip", "sync": true, "deduplicateSimilarURLs": tc.dedupe}, http.Header{}, "owner", "")
		if st != http.StatusOK {
			t.Fatalf("%d %v", st, out)
		}
		rec := waitForJob(t, h, "crawl", strField(out["id"]), "owner")
		want := []string{"https://docs.example.com/guide/", "https://docs.example.com/guide/one/", "https://docs.example.com/guide/two"}
		if got := jobURLs(rec); !slices.Equal(got, want) || rec.Failed != tc.failed {
			t.Errorf("dedupe %v: read %v, failed %v", tc.dedupe, got, rec.Errors)
		}
	}
}

// Another hub runs a crawl in steps. Each step goes on from the state of the one before it, on any node.
func TestCrawlInSteps(t *testing.T) {
	site := mapTestSite{
		"https://docs.example.com/guide":     jobTestPage("Guide", "/guide/one", "/guide/two", "/guide/gone"),
		"https://docs.example.com/guide/one": jobTestPage("One", "/guide/three"),
		"https://docs.example.com/guide/two": jobTestPage("Two"),
	}
	payload := map[string]any{"url": "https://docs.example.com/guide", "sitemap": "skip", "limit": float64(4), "delay": 1.0}
	var read, failed []string
	var state json.RawMessage
	steps := 0
	for done := false; !done; steps++ {
		if steps > 10 {
			t.Fatal("the crawl never ends")
		}
		var calls [][]crawl.Request
		h := site.handler(t, &calls)
		ctx := WithRelayCaller(context.Background(), RelayCaller{CrawlStep: &CrawlStep{State: state, Seconds: 1}})
		out, st := h.ExecuteCrawl(ctx, payload, http.Header{}, "owner", "")
		if st != http.StatusOK {
			t.Fatalf("step %d: %d %v", steps, st, out)
		}
		for _, page := range out["data"].([]map[string]any) {
			read = append(read, strField(page["url"]))
		}
		for _, page := range out["errors"].([]map[string]any) {
			failed = append(failed, strField(page["url"]))
		}
		state, _ = json.Marshal(out["state"])
		done = out["done"] == true
	}
	want := []string{"https://docs.example.com/guide", "https://docs.example.com/guide/one", "https://docs.example.com/guide/two"}
	if !slices.Equal(read, want) || !slices.Equal(failed, []string{"https://docs.example.com/guide/gone"}) || steps < 2 {
		t.Fatalf("%d steps read %v, failed %v", steps, read, failed)
	}
}

func TestCrawlRobotsExemptionStaysOnItsHost(t *testing.T) {
	var mu sync.Mutex
	respected := map[string]bool{}
	site := mapTestSite{"https://mine.example.com/": jobTestPage("Mine", "https://other.example.net/"), "https://other.example.net/": jobTestPage("Other")}
	var calls [][]crawl.Request
	h := site.handler(t, &calls)
	dispatch := h.deps.DispatchFetch
	h.deps.DispatchFetch = func(ctx context.Context, call crawl.FetchCall, target, siteName string, hdr http.Header) (crawl.FetchReply, string, int, error) {
		mu.Lock()
		for _, rq := range call.Requests {
			respected[rq.URL] = call.Options.RespectRobots == nil || *call.Options.RespectRobots
		}
		mu.Unlock()
		return dispatch(ctx, call, target, siteName, hdr)
	}
	h.deps.RobotsBypassHosts = []string{"mine.example.com"}
	out, st := h.ExecuteCrawl(context.Background(), map[string]any{"url": "https://mine.example.com/", "respectRobots": false, "allowExternalLinks": true, "sitemap": "skip", "sync": true}, http.Header{}, "owner", "")
	if st != http.StatusOK || len(respected) != 2 {
		t.Fatalf("crawl: %d %v, fetched %v", st, out, respected)
	}
	if respected["https://mine.example.com/"] || !respected["https://other.example.net/"] {
		t.Fatalf("robots.txt respected per page: %v", respected)
	}
}

func TestCrawlWebhookIsSigned(t *testing.T) {
	var mu sync.Mutex
	var events []string
	var calls [][]crawl.Request
	h := mapTestSite{"https://docs.example.com/": jobTestPage("Home")}.handler(t, &calls)
	h.pubCli = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write([]byte(r.Header.Get("X-EdgeFetch-Timestamp") + "." + string(body)))
		if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); r.Header.Get("X-EdgeFetch-Signature") != want {
			t.Errorf("signature %q, want %q", r.Header.Get("X-EdgeFetch-Signature"), want)
		}
		mu.Lock()
		events = append(events, r.Header.Get("X-EdgeFetch-Event"))
		mu.Unlock()
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: r}, nil
	})}
	payload := map[string]any{"url": "https://docs.example.com/", "sitemap": "skip", "sync": true, "webhook": map[string]any{"url": "https://hooks.example.com/in", "secret": "test-secret"}}
	if out, st := h.ExecuteCrawl(context.Background(), payload, http.Header{}, "owner", ""); st != http.StatusOK {
		t.Fatalf("crawl: %d %v", st, out)
	}
	if want := []string{"crawl.started", "crawl.page", "crawl.completed"}; !slices.Equal(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
	payload["webhook"] = map[string]any{"url": "https://127.0.0.1/in"}
	if out, st := h.ExecuteCrawl(context.Background(), payload, http.Header{}, "owner", ""); st != http.StatusBadRequest || out["error"] != "invalid_webhook_url" {
		t.Fatalf("private webhook address: %d %v", st, out)
	}
}

// What a crawl read before it was stopped is still a result.
func TestStoppedCrawlKeepsItsPages(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{"https://docs.example.com/": jobTestPage("Home", "/next")}.handler(t, &calls)
	var mu sync.Mutex
	var events []string
	h.pubCli = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		events = append(events, r.Header.Get("X-EdgeFetch-Event"))
		mu.Unlock()
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: r}, nil
	})}
	dispatch, stuck := h.deps.DispatchFetch, make(chan struct{}, 4)
	h.deps.DispatchFetch = func(ctx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (crawl.FetchReply, string, int, error) {
		if strings.HasSuffix(call.Requests[0].URL, "/next") {
			stuck <- struct{}{}
			<-ctx.Done()
			return crawl.FetchReply{}, "", 0, ctx.Err()
		}
		return dispatch(ctx, call, target, site, hdr)
	}
	out, _ := h.ExecuteCrawl(context.Background(), map[string]any{
		"url": "https://docs.example.com/", "sitemap": "skip", "webhook": map[string]any{"url": "https://hooks.example.com/in", "events": []any{"completed", "failed"}},
	}, http.Header{}, "alice", "")
	<-stuck
	h.Close()
	rec, ok := h.storedJob(context.Background(), "crawl", strField(out["id"]), "alice")
	if !ok || rec.Status != jobCompleted || rec.Completed != 1 || !slices.Equal(events, []string{"crawl.completed"}) {
		t.Fatalf("stopped crawl: %+v, events %v", rec, events)
	}
	if reply := asyncJobReply(*rec, 0, 0); reply["visibility"] != "private" || reply["finishedAt"] == nil || reply["hasMore"] != false {
		t.Fatalf("a member's crawl: %v", reply)
	}
}

func TestCrawlRefusesCollectionsOfOthers(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	for name, status := range map[string]int{"private:alice:docs": 403, "u:alice:docs": 403, "two words": 400} {
		out, st := h.ExecuteCrawl(context.Background(), map[string]any{"url": "https://docs.example.com/", "collectionId": name}, http.Header{}, "owner", "")
		if st != status || len(calls) != 0 {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
}

func TestSmallMCPCrawlAnswersWithPages(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{"https://docs.example.com/": jobTestPage("Home")}.handler(t, &calls)
	t.Cleanup(h.Close)
	out, st := h.crawlForMCP(context.Background(), map[string]any{"url": "https://docs.example.com/", "limit": float64(2), "maxDepth": float64(1), "sitemap": "skip"}, http.Header{}, "owner")
	if data, _ := out["data"].([]map[string]any); st != http.StatusOK || len(data) != 1 || out["status"] != jobCompleted {
		t.Fatalf("small crawl: %d %v", st, out)
	}
	if out["limit"] != 2 || out["maxDepth"] != 1 {
		t.Fatalf("small crawl must echo configured limit=2 and maxDepth=1, got limit=%v maxDepth=%v", out["limit"], out["maxDepth"])
	}
	out, st = h.crawlForMCP(context.Background(), map[string]any{"url": "https://docs.example.com/", "limit": float64(2), "sitemap": "skip", "async": true}, http.Header{}, "owner")
	if st != http.StatusAccepted || out["status"] != jobQueued || strField(out["crawlId"]) == "" {
		t.Fatalf("async crawl: %d %v", st, out)
	}
}
