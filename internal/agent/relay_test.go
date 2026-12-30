package agent

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/coder/websocket"
)

func TestRelayRequestValidation(t *testing.T) {
	for path, ok := range map[string]bool{
		"/v1/scrape": true, "/v1/collections/c1/search": true, "/mcp": true, "/openapi.json": true,
		"/v2/scrape": true, "/v2/map": true, "/compat/firecrawl/v2/scrape": true, "/compat/tavily/search": true,
		"/v2": false, "/compat": false, "/v2/../admin": false, "/compat/../agent/ws": false, "/v3/scrape": false,
		"/admin": false, "/admin/api/secrets": false, "/agent/ws": false, "/agent/reply": false, "/oauth/token": false,
		"/": false, "": false, "v1/scrape": false, "/v1/../admin": false, `/v1/x\y`: false,
	} {
		if got := IsRelayablePath(path); got != ok {
			t.Errorf("IsRelayablePath(%q) = %v, want %v", path, got, ok)
		}
	}
	req := RelayRequest{Method: "post", Path: "/v1/scrape", Headers: map[string]string{
		"Content-Type": "application/json", "Authorization": "Bearer stolen", "Cookie": "a=b", "X-Evil": "1",
		"Mcp-Session-Id": "s1", "Accept": "x\r\nInjected: 1",
	}}
	if status, code := ValidateRelayRequest(&req); status != 0 {
		t.Fatalf("valid request rejected: %d %s", status, code)
	}
	if req.Method != "POST" || req.Headers["content-type"] != "application/json" || req.Headers["mcp-session-id"] != "s1" {
		t.Fatalf("headers/method not normalized: %+v", req)
	}
	for _, k := range []string{"authorization", "cookie", "x-evil", "accept"} {
		if _, present := req.Headers[k]; present {
			t.Errorf("header %q must not be forwarded", k)
		}
	}
	for _, bad := range []RelayRequest{
		{Method: "PUT", Path: "/v1/scrape"},
		{Method: "GET", Path: "/admin"},
		{Method: "POST", Path: "/v1/scrape", BodyB64: strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxRelayRequestBytes)+4)},
	} {
		b := bad
		if status, _ := ValidateRelayRequest(&b); status == 0 {
			t.Errorf("request %s %s should be rejected", bad.Method, bad.Path)
		}
	}
}

func TestExecuteRelayRefusesWithoutHandlerAndBadPaths(t *testing.T) {
	if r := executeRelay(context.Background(), nil, &RelayRequest{Method: "GET", Path: "/v1/hosts"}); r.Status != http.StatusNotImplemented {
		t.Fatalf("node without relay support: status %d", r.Status)
	}
	called := false
	relay := func(context.Context, RelayRequest) RelayResponse { called = true; return RelayResponse{Status: 200} }
	if r := executeRelay(context.Background(), relay, &RelayRequest{Method: "GET", Path: "/admin"}); r.Status != http.StatusForbidden || called {
		t.Fatalf("admin path must be refused before the handler runs: status %d called=%v", r.Status, called)
	}
	if r := executeRelay(context.Background(), relay, &RelayRequest{Method: "GET", Path: "/v1/hosts"}); r.Status != 200 || !called {
		t.Fatalf("valid relay not executed: %+v", r)
	}
	huge := func(context.Context, RelayRequest) RelayResponse {
		return RelayResponse{Status: 200, BodyB64: strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxRelayResponseBytes)+8)}
	}
	if r := executeRelay(context.Background(), huge, &RelayRequest{Method: "GET", Path: "/v1/hosts"}); r.Status != http.StatusBadGateway {
		t.Fatalf("oversized response must fail closed, got %d", r.Status)
	}
}

// End to end over the agent WebSocket: a "relay" message is answered through RuntimeOpts.HubRelay and the result is
// POSTed to /agent/relay-reply with the job's ID and nonce.
func TestRunSessionAnswersRelayMessages(t *testing.T) {
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	cr := crawl.NewCrawler(http.DefaultTransport, crawl.PublicHTTPS, crawl.DefaultUserAgent, log)
	queue := newDispatchQueue(1, nil)
	busySem := make(chan struct{}, maxQueuedDispatches)
	var dispatchWG sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got RelayResponse
	var gotJob, gotNonce string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/relay-reply" {
			gotJob, gotNonce = r.Header.Get("X-Job-Id"), r.Header.Get("X-Job-Nonce")
			zr, err := gzip.NewReader(r.Body)
			if err == nil {
				_ = json.NewDecoder(zr).Decode(&got)
			}
			w.WriteHeader(http.StatusOK)
			cancel()
			return
		}
		sc, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer sc.CloseNow()
		_, _, _ = sc.Read(r.Context()) // hello
		_ = sc.Write(r.Context(), websocket.MessageText, []byte(`{"type":"relay","jobId":"j-relay","jobNonce":"n-relay","relay":{"method":"GET","path":"/v1/hosts","controllerUrl":"https://other-hub.example","headers":{"Authorization":"Bearer x"},"largeFiles":{"maxBytes":1048576}}}`))
		_, _, _ = sc.Read(r.Context())
	}))
	defer srv.Close()

	var seen RelayRequest
	opts := RuntimeOpts{PingInterval: time.Second, ReadWatchdog: 2 * time.Second, HubRelay: func(_ context.Context, req RelayRequest) RelayResponse {
		seen = req
		return RelayResponse{Status: 200, Headers: map[string]string{"content-type": "application/json"}, BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`))}
	}}.withDefaults()
	err := runSession(ctx, Config{HubURL: srv.URL, AgentToken: "agent-secret-token-0123456789-abcdef", SiteID: "site-relay", UserAgent: crawl.DefaultUserAgent},
		cr, crawl.PublicHTTPS, srv.Client(), log, opts, 0, "", queue, busySem, &dispatchWG, nil, nil)
	dispatchWG.Wait()
	if err != nil {
		t.Fatalf("runSession: %v", err)
	}
	if gotJob != "j-relay" || gotNonce != "n-relay" || got.Status != 200 {
		t.Fatalf("relay reply job=%q nonce=%q resp=%+v", gotJob, gotNonce, got)
	}
	if seen.Path != "/v1/hosts" || seen.Headers["authorization"] != "" {
		t.Fatalf("relay handler got %+v; Authorization must be stripped", seen)
	}
	if seen.ControllerURL != srv.URL {
		t.Fatalf("relay ControllerURL = %q, want configured HubURL %q", seen.ControllerURL, srv.URL)
	}
	if up, ok := seen.SetStore.(*setUploader); !ok || up.jobID != "j-relay" || up.jobNonce != "n-relay" || up.maxBytes != 1<<20 {
		t.Fatalf("large files go to %+v, want an upload under the relay's own ID", seen.SetStore)
	}
}

func TestSearchOnHubNamesTheJobAndReadsTheReply(t *testing.T) {
	var got RelaySearch
	var headers http.Header
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header
		if r.URL.Path != "/agent/relay-search" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"status":200,"results":[{"title":"Engineer","url":"https://jobs.example.com/1"}],"failedProviders":1}`))
	}))
	defer srv.Close()
	cfg := Config{HubURL: srv.URL, AgentToken: "node-token", SiteID: "site-a", UserAgent: crawl.DefaultUserAgent}
	q := RelaySearch{Query: "engineer", MaxResults: 5, Mode: "serper"}
	out, err := searchOnHub(context.Background(), srv.Client(), cfg, "job-1", "nonce-1", q)
	if err != nil || got != q || out.Status != 200 || out.FailedProviders != 1 || len(out.Results) != 1 || out.Results[0].URL != "https://jobs.example.com/1" {
		t.Fatalf("search: err=%v asked=%+v reply=%+v", err, got, out)
	}
	if headers.Get("Authorization") != "Bearer node-token" || headers.Get("X-Agent-Site") != "site-a" || headers.Get("X-Job-Id") != "job-1" || headers.Get("X-Job-Nonce") != "nonce-1" {
		t.Fatalf("headers %v", headers)
	}
	status = http.StatusNotFound
	if _, err := searchOnHub(context.Background(), srv.Client(), cfg, "job-1", "nonce-1", q); err == nil {
		t.Fatal("a refused search must be an error")
	}
}

func TestRunSessionBoundsQueuedRelayRequests(t *testing.T) {
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	cr := crawl.NewCrawler(http.DefaultTransport, crawl.PublicHTTPS, crawl.DefaultUserAgent, log)
	queue := newDispatchQueue(1, nil)
	busySem := make(chan struct{}, maxQueuedDispatches)
	var dispatchWG sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	admittedCap := maxConcurrentRelays + maxQueuedRelays
	overflow := 4
	totalSent := admittedCap + overflow

	release := make(chan struct{})
	var mu sync.Mutex
	replies := make(map[string]int, totalSent)
	busyDone := make(chan struct{})
	allDone := make(chan struct{})
	var busyCount int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/relay-reply" {
			jobID := r.Header.Get("X-Job-Id")
			var resp RelayResponse
			if zr, err := gzip.NewReader(r.Body); err == nil {
				_ = json.NewDecoder(zr).Decode(&resp)
				_ = zr.Close()
			}
			mu.Lock()
			replies[jobID] = resp.Status
			if resp.Status == http.StatusServiceUnavailable {
				busyCount++
				if busyCount == overflow {
					close(busyDone)
				}
			}
			if len(replies) == totalSent {
				close(allDone)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		sc, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer sc.CloseNow()
		_, _, _ = sc.Read(r.Context()) // hello
		for i := 0; i < totalSent; i++ {
			msg := fmt.Sprintf(`{"type":"relay","jobId":"j-%d","jobNonce":"n-%d","relay":{"method":"GET","path":"/v1/hosts"}}`, i, i)
			if err := sc.Write(r.Context(), websocket.MessageText, []byte(msg)); err != nil {
				return
			}
		}
		select {
		case <-busyDone:
			close(release)
		case <-time.After(5 * time.Second):
			close(release)
		}
		select {
		case <-allDone:
			cancel()
		case <-time.After(10 * time.Second):
			cancel()
		}
		_, _, _ = sc.Read(r.Context())
	}))
	defer srv.Close()

	opts := RuntimeOpts{
		PingInterval: time.Second,
		ReadWatchdog: 5 * time.Second,
		HubRelay: func(_ context.Context, _ RelayRequest) RelayResponse {
			<-release
			return RelayResponse{Status: http.StatusOK}
		},
	}.withDefaults()
	err := runSession(ctx, Config{HubURL: srv.URL, AgentToken: "agent-secret-token-0123456789-abcdef", SiteID: "site-relay-cap", UserAgent: crawl.DefaultUserAgent},
		cr, crawl.PublicHTTPS, srv.Client(), log, opts, 0, "", queue, busySem, &dispatchWG, nil, nil)
	dispatchWG.Wait()
	if err != nil {
		t.Fatalf("runSession: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	okCount, svCount := 0, 0
	for _, st := range replies {
		switch st {
		case http.StatusOK:
			okCount++
		case http.StatusServiceUnavailable:
			svCount++
		}
	}
	if svCount != overflow || okCount != admittedCap {
		t.Fatalf("relay replies: ok=%d (want %d), 503=%d (want %d), total=%d", okCount, admittedCap, svCount, overflow, len(replies))
	}
}
