package agent

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

func testJob(id, nonce, renderMode string, urls ...string) controlMessage {
	msg := controlMessage{Type: "dispatch", JobID: id, JobNonce: nonce}
	for i, u := range urls {
		msg.Call.Requests = append(msg.Call.Requests, crawl.Request{ID: fmt.Sprint(i + 1), URL: u, Kind: classify.KindPage, RenderMode: renderMode})
	}
	return msg
}

func TestJobShapeAdmission(t *testing.T) {
	shape := func(mode string, urls ...string) JobShape {
		return ShapeOf(testJob("j", "n", mode, urls...).Call, true)
	}
	plainA, plainB, plainC := shape("off", "https://a.test/1"), shape("", "https://b.test/1"), shape("off", "https://c.test/1")
	renderA, renderB, autoC := shape("always", "https://a.test/r"), shape("always", "https://b.test/r"), shape("auto", "https://c.test/r")

	if ShapeOf(testJob("j", "n", "always", "https://a.test/").Call, false).MayRender {
		t.Fatal("a node without a browser never renders")
	}
	if !ShapeOf(crawl.FetchCall{Requests: []crawl.Request{{URL: "https://a.test/", Kind: classify.KindRender}}}, true).MayRender {
		t.Fatal("kind render must count as a render")
	}
	for _, tc := range []struct {
		name    string
		job     JobShape
		running []JobShape
		maxJobs int
		want    bool
	}{
		{"idle serial node", renderA, nil, 1, true},
		{"busy serial node", plainB, []JobShape{plainA}, 1, false},
		{"free slot", plainB, []JobShape{renderA}, 2, true},
		{"full node", plainC, []JobShape{plainA, plainB}, 2, false},
		{"same site", plainA, []JobShape{renderA}, 4, false},
		{"same site, other spelling", shape("", "https://WWW.A.test./2"), []JobShape{plainA}, 4, false},
		{"batch that touches a running site", shape("", "https://z.test/", "https://a.test/2"), []JobShape{plainA}, 4, false},
		{"second render would take the last slot", renderB, []JobShape{renderA}, 2, false},
		{"second render with a slot to spare", renderB, []JobShape{renderA}, 3, true},
		{"auto counts as a render", autoC, []JobShape{renderA, renderB}, 3, false},
		{"plain job next to renders", plainC, []JobShape{renderA, renderB}, 3, true},
	} {
		if got := tc.job.CanJoin(tc.running, tc.maxJobs); got != tc.want {
			t.Errorf("%s: CanJoin = %v, want %v", tc.name, got, tc.want)
		}
	}

	session := func(url string) JobShape {
		return ShapeOf(crawl.FetchCall{Requests: []crawl.Request{{URL: url, Interact: &crawl.InteractSpec{SessionID: "efsess_1"}}}}, true)
	}
	if session("https://b.test/").CanJoin([]JobShape{session("https://a.test/")}, 4) {
		t.Fatal("two turns of one browser session must not overlap")
	}
}

// start takes the next startable job without blocking.
func (q *dispatchQueue) start() *dispatchJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.takeLocked()
}

func startedIDs(q *dispatchQueue) (ids []string, jobs []*dispatchJob) {
	for job := q.start(); job != nil; job = q.start() {
		ids, jobs = append(ids, job.msg.JobID), append(jobs, job)
	}
	return ids, jobs
}

func TestDispatchQueueStartsJobsInOrderWithinItsLimits(t *testing.T) {
	enqueue := func(q *dispatchQueue, msgs ...controlMessage) {
		t.Helper()
		for _, m := range msgs {
			if !q.enqueue(m) {
				t.Fatalf("enqueue %s refused", m.JobID)
			}
		}
	}
	jobs := []controlMessage{
		testJob("render-a", "n", "always", "https://a.test/"),
		testJob("plain-a", "n", "off", "https://a.test/2"),
		testJob("render-b", "n", "always", "https://b.test/"),
		testJob("render-c", "n", "always", "https://c.test/"),
		testJob("plain-c", "n", "off", "https://c.test/2"),
		testJob("plain-d", "n", "off", "https://d.test/"),
		testJob("plain-e", "n", "off", "https://e.test/"),
	}

	// One slot: strictly first in, first out.
	serial := newDispatchQueue(1, nil)
	enqueue(serial, jobs...)
	for _, want := range jobs {
		got := serial.start()
		if got == nil || got.msg.JobID != want.JobID || serial.start() != nil {
			t.Fatalf("serial node must run %s alone, got %+v", want.JobID, got)
		}
		serial.done(got)
	}

	// Three slots: two renders at most, one job per site, and plain-c must not overtake render-c.
	q := newDispatchQueue(3, func() bool { return true })
	enqueue(q, jobs...)
	ids, running := startedIDs(q)
	if want := []string{"render-a", "render-b", "plain-d"}; !slices.Equal(ids, want) {
		t.Fatalf("started %v, want %v", ids, want)
	}
	q.done(running[0])
	if ids, _ = startedIDs(q); !slices.Equal(ids, []string{"plain-a"}) {
		t.Fatalf("after render-a, started %v, want the job that waited longest", ids)
	}
	q.done(running[1])
	if ids, _ = startedIDs(q); !slices.Equal(ids, []string{"render-c"}) {
		t.Fatalf("after render-b, started %v, want render-c", ids)
	}

	// The announced capacity is capped.
	if got := newDispatchQueue(99, nil).maxJobs; got != fleet.MaxJobsCeiling {
		t.Fatalf("maxJobs = %d, want %d", got, fleet.MaxJobsCeiling)
	}
}

func TestDispatchQueueSharesBatchWorkersBetweenJobs(t *testing.T) {
	batch := func(id string, concurrency, n int) controlMessage {
		urls := make([]string, n)
		for i := range urls {
			urls[i] = fmt.Sprintf("https://%s-%d.test/", id, i)
		}
		msg := testJob(id, "n", "off", urls...)
		msg.Call.Options.Concurrency = concurrency
		return msg
	}
	q := newDispatchQueue(3, nil)
	for _, m := range []controlMessage{batch("a", 3, 9), batch("b", 0, 9), batch("c", 4, 9)} {
		q.enqueue(m)
	}
	_, jobs := startedIDs(q)
	var got []int
	for _, j := range jobs {
		got = append(got, j.msg.Call.Options.Concurrency)
	}
	if !slices.Equal(got, []int{3, 2, 1}) {
		t.Fatalf("batch concurrency %v, want [3 2 1]: at most %d extra workers on the whole node", got, crawl.MaxConcurrency-1)
	}
	for _, j := range jobs {
		q.done(j)
	}
	q.enqueue(batch("d", 0, 9))
	if j := q.start(); j.msg.Call.Options.Concurrency != crawl.MaxConcurrency {
		t.Fatalf("a batch alone gets every worker, got %d", j.msg.Call.Options.Concurrency)
	}
}

func TestDispatchQueueSupersedeWhileRunning(t *testing.T) {
	q := newDispatchQueue(3, nil)
	q.enqueue(testJob("j", "old", "off", "https://a.test/"))
	old := q.start()
	oldCtx, cancelOld := context.WithCancel(context.Background())
	defer cancelOld()
	if !q.registerInflight("j", "old", cancelOld) {
		t.Fatal("the current nonce must register")
	}

	// The newer nonce cancels the running job and waits for it, even when it goes to another site.
	q.enqueue(testJob("j", "new", "off", "https://b.test/"))
	if oldCtx.Err() == nil {
		t.Fatal("the superseded job must be cancelled")
	}
	if q.start() != nil {
		t.Fatal("the new job must wait until the cancelled one ended")
	}
	if !q.finishInflight("j", "old") {
		t.Fatal("the old reply must be suppressed")
	}
	q.done(old)
	if next := q.start(); next == nil || next.msg.JobNonce != "new" {
		t.Fatalf("expected the new nonce to start, got %+v", next)
	}

	// A late finish of the old nonce must leave the new one registered and cancellable.
	newCtx, cancelNew := context.WithCancel(context.Background())
	defer cancelNew()
	if !q.registerInflight("j", "new", cancelNew) {
		t.Fatal("the new nonce must register")
	}
	q.finishInflight("j", "old")
	q.enqueue(testJob("j", "newest", "off", "https://b.test/"))
	if newCtx.Err() == nil {
		t.Fatal("finishing an old nonce removed the cancel function of the newer one")
	}
}

func TestDispatchQueueDrainsAfterClose(t *testing.T) {
	q := newDispatchQueue(2, nil)
	q.enqueue(testJob("a1", "n", "off", "https://a.test/1"))
	q.enqueue(testJob("a2", "n", "off", "https://a.test/2"))
	q.close()
	if q.enqueue(testJob("late", "n", "off", "https://b.test/")) {
		t.Fatal("a closed queue must refuse jobs")
	}
	var mu sync.Mutex
	var ran []string
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job, ok := q.next(); ok; job, ok = q.next() {
				mu.Lock()
				ran = append(ran, job.msg.JobID)
				mu.Unlock()
				q.done(job)
			}
		}()
	}
	wg.Wait()
	if !slices.Equal(ran, []string{"a1", "a2"}) {
		t.Fatalf("drained %v, want both waiting jobs in order", ran)
	}
}

func TestMaxJobsConfig(t *testing.T) {
	for limit, want := range map[int64]int{48 << 20: 1, 200 << 20: 1, 256 << 20: 2, 384 << 20: 3, 1 << 40: 3} {
		if got := defaultMaxJobsFor(limit); got != want {
			t.Errorf("default for a %d MiB heap limit = %d, want %d", limit>>20, got, want)
		}
	}
	opts := filepath.Join(t.TempDir(), "options.json")
	load := func(body, env string) (Config, error) {
		t.Helper()
		if err := os.WriteFile(opts, []byte(`{"hub_url":"https://hub.example.com","agent_token":"`+strings.Repeat("t", 32)+`","site_id":"s1"`+body+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfigFrom(opts, func(k string) string {
			if k == "EDGEFETCH_MAX_JOBS" {
				return env
			}
			return ""
		})
	}
	for _, tc := range []struct {
		body, env string
		want      int
	}{
		{`,"max_jobs":1`, "", 1},
		{`,"max_jobs":2`, "", 2},
		{`,"max_jobs":2`, "4", 4},
		{`,"max_jobs":50`, "", fleet.MaxJobsCeiling},
		{``, "", Config{}.maxJobs()},
	} {
		cfg, err := load(tc.body, tc.env)
		if err != nil || cfg.MaxJobs != tc.want {
			t.Errorf("options %q env %q: MaxJobs=%d err=%v, want %d", tc.body, tc.env, cfg.MaxJobs, err, tc.want)
		}
	}
	if _, err := load("", "many"); err == nil {
		t.Error("a capacity that is not a number must be refused")
	}
}

// parallelNode runs one node against a fake hub and a fake origin that serves every host.
type parallelNode struct {
	t       *testing.T
	conn    *websocket.Conn
	header  http.Header
	hello   map[string]any
	replies chan string // job IDs, in upload order
	stop    context.CancelFunc
	done    chan error
}

func startParallelNode(t *testing.T, maxJobs int, origin http.HandlerFunc) *parallelNode {
	t.Helper()
	originSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("content-type", "text/html")
		origin(w, r)
	}))
	t.Cleanup(originSrv.Close)
	addr := originSrv.Listener.Addr().String()
	tr := &http.Transport{
		TLSClientConfig: originSrv.Client().Transport.(*http.Transport).TLSClientConfig,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(tr, crawl.PublicHTTPS, crawl.DefaultUserAgent, log)
	t.Cleanup(func() { _ = crawler.Close() })

	n := &parallelNode{t: t, replies: make(chan string, 64), done: make(chan error, 1)}
	connected := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/agent/ws", func(w http.ResponseWriter, r *http.Request) {
		sc, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer sc.CloseNow()
		_, data, err := sc.Read(r.Context())
		if err != nil {
			return
		}
		_ = json.Unmarshal(data, &n.hello)
		n.conn, n.header = sc, r.Header.Clone()
		close(connected)
		for {
			if _, _, err := sc.Read(r.Context()); err != nil {
				return
			}
		}
	})
	mux.HandleFunc("/agent/reply", func(w http.ResponseWriter, r *http.Request) {
		var rep crawl.FetchReply
		gz, err := gzip.NewReader(r.Body)
		if err == nil {
			err = json.NewDecoder(gz).Decode(&rep)
		}
		if err != nil || len(rep.Results) == 0 || rep.Results[0].Outcome != classify.OutcomeOK {
			t.Errorf("job %s: err=%v summary=%+v", r.Header.Get("X-Job-Id"), err, rep.Summary)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
		n.replies <- r.Header.Get("X-Job-Id")
	})
	hub := httptest.NewServer(mux)
	t.Cleanup(hub.Close)

	ctx, cancel := context.WithCancel(context.Background())
	n.stop = cancel
	finished := make(chan struct{})
	t.Cleanup(func() { cancel(); <-finished })
	go func() {
		defer close(finished)
		n.done <- Run(ctx, Config{
			HubURL: hub.URL, AgentToken: "agent-secret-token-0123456789-abcdef", SiteID: "site-par",
			UserAgent: crawl.DefaultUserAgent, MaxJobs: maxJobs,
		}, crawler, crawl.PublicHTTPS, http.DefaultTransport, log, RuntimeOpts{ShutdownDrain: 30 * time.Second})
	}()
	select {
	case <-connected:
	case <-time.After(20 * time.Second):
		t.Fatal("the node never connected")
	}
	return n
}

func (n *parallelNode) dispatch(id string, urls ...string) {
	n.t.Helper()
	msg := testJob(id, "nonce-"+id, "", urls...)
	raw, _ := json.Marshal(map[string]any{"type": "dispatch", "jobId": id, "jobNonce": msg.JobNonce, "call": msg.Call})
	if err := n.conn.Write(context.Background(), websocket.MessageText, raw); err != nil {
		n.t.Fatal(err)
	}
}

func (n *parallelNode) nextReply() string {
	n.t.Helper()
	select {
	case id := <-n.replies:
		return id
	case <-time.After(20 * time.Second):
		n.t.Fatal("no job finished")
		return ""
	}
}

// waitUntil receives from ch, or fails the test when nothing arrives.
func waitUntil[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting: %s", what)
	}
}

func TestSlowJobDoesNotBlockQuickJobForAnotherSite(t *testing.T) {
	release, slowStarted := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	var mu sync.Mutex
	hits := map[string]int{}
	n := startParallelNode(t, 3, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.Host]++
		first := hits[r.Host] == 1
		mu.Unlock()
		if strings.HasPrefix(r.Host, "slow.") && first {
			close(slowStarted)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		_, _ = w.Write([]byte("<p>ok</p>"))
	})
	if n.header.Get("X-Agent-Max-Jobs") != "3" || n.hello["maxJobs"] != float64(3) {
		t.Fatalf("the node must announce its capacity, header=%q hello=%v", n.header.Get("X-Agent-Max-Jobs"), n.hello["maxJobs"])
	}

	n.dispatch("slow", "https://slow.example.com/1")
	waitUntil(t, slowStarted, "slow job at the origin")
	n.dispatch("same-site", "https://slow.example.com/2")
	n.dispatch("quick", "https://quick.example.com/")
	if got := n.nextReply(); got != "quick" {
		t.Fatalf("first reply came from %q, want the quick job", got)
	}
	mu.Lock()
	slowHits := hits["slow.example.com"]
	mu.Unlock()
	if slowHits != 1 {
		t.Fatalf("the second job for the slow site started next to the first (%d requests)", slowHits)
	}
	free()
	if a, b := n.nextReply(), n.nextReply(); a != "slow" || b != "same-site" {
		t.Fatalf("replies %q, %q, want slow, same-site", a, b)
	}
}

func TestShutdownDrainsEveryRunningJob(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{}, 2)
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	n := startParallelNode(t, 2, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = w.Write([]byte("<p>ok</p>"))
	})
	n.dispatch("a", "https://a.example.com/")
	n.dispatch("b", "https://b.example.com/")
	waitUntil(t, started, "first job at the origin")
	waitUntil(t, started, "second job at the origin")
	n.stop()
	free()
	waitUntil(t, n.done, "node to stop")
	got := []string{n.nextReply(), n.nextReply()}
	slices.Sort(got)
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("replies after shutdown: %v", got)
	}
}

// Several batches overlap here, so the race detector sees the crawler state they share.
func TestOverlappingBatchJobs(t *testing.T) {
	n := startParallelNode(t, 4, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("body ", 2000)))
	})
	const jobs = 8
	for i := range jobs {
		urls := []string{"https://shared.example.com/"}
		if i%2 == 0 {
			urls = []string{fmt.Sprintf("https://x%d.example.com/", i), fmt.Sprintf("https://y%d.example.com/", i), fmt.Sprintf("https://z%d.example.com/", i)}
		}
		n.dispatch(fmt.Sprint("job-", i), urls...)
	}
	seen := map[string]bool{}
	for range jobs {
		seen[n.nextReply()] = true
	}
	if len(seen) != jobs {
		t.Fatalf("got replies for %v", seen)
	}
}
