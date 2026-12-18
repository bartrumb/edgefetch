package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// The node that the Cloudflare hub's tests run against (hub/test/helpers/test-node.mjs). It answers as a connected node
// does, with this package's own code, but every request to a site goes to the test instead, which plays the internet.
//
// hub/scripts/run-tests.mjs builds this package with `go test -c` and runs this one test with EDGEFETCH_TEST_NODE=1. It
// prints the address it listens on, and stops when its standard input closes.

// testNodeJob is what a test sends. Jobs with the same Key share one node, with its caches.
type testNodeJob struct {
	Key string `json:"key"`
	// Network answers requests to sites.
	Network   string `json:"network"`
	UserAgent string `json:"userAgent"`
	// Waits keeps the pauses between requests, for a test that measures them.
	Waits bool `json:"waits,omitempty"`

	Relay *agent.RelayRequest `json:"relay,omitempty"`

	Call              *crawl.FetchCall  `json:"call,omitempty"`
	RobotsBypassHosts []string          `json:"robotsBypassHosts,omitempty"`
	Trace             map[string]string `json:"trace,omitempty"`
}

// testNetwork sends each request to the test. The request is described in a header, and so is the response.
type testNetwork struct{ url string }

type testNetworkMessage struct {
	Method  string      `json:"method,omitempty"`
	URL     string      `json:"url,omitempty"`
	Status  int         `json:"status,omitempty"`
	Headers http.Header `json:"headers,omitempty"`
	Error   string      `json:"error,omitempty"`
	NoDNS   bool        `json:"noDNS,omitempty"`
}

const testNetworkHeader = "X-Test-Message"

func (n testNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
	}
	msg, err := json.Marshal(testNetworkMessage{Method: r.Method, URL: r.URL.String(), Headers: r.Header})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(testNetworkHeader, base64.StdEncoding.EncodeToString(msg))
	req.Header.Set("Accept-Encoding", "identity")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(res.Header.Get(testNetworkHeader))
	var got testNetworkMessage
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	switch {
	case err != nil:
		err = fmt.Errorf("the test sent no response: %w", err)
	case got.NoDNS:
		err = &net.DNSError{Err: "no such host", Name: r.URL.Hostname(), IsNotFound: true}
	case got.Error != "":
		err = errors.New(got.Error)
	default:
		return &http.Response{
			StatusCode: got.Status, Status: fmt.Sprintf("%d %s", got.Status, http.StatusText(got.Status)),
			Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: got.Headers, Body: res.Body, ContentLength: -1, Request: r,
		}, nil
	}
	_ = res.Body.Close()
	return nil, err
}

type testNode struct {
	crawler *crawl.Crawler
	relay   agent.HubRelayFunc
}

// testNodes holds the nodes of the tests that run now, and closes the oldest when there are many.
type testNodes struct {
	mu    sync.Mutex
	byKey map[string]*testNode
	order []string
}

const maxTestNodes = 64

func (n *testNodes) get(job testNodeJob, log *slog.Logger) *testNode {
	n.mu.Lock()
	defer n.mu.Unlock()
	if node, ok := n.byKey[job.Key]; ok {
		return node
	}
	if len(n.order) >= maxTestNodes {
		_ = n.byKey[n.order[0]].crawler.Close()
		delete(n.byKey, n.order[0])
		n.order = n.order[1:]
	}
	ua := job.UserAgent
	if ua == "" {
		ua = crawl.DefaultUserAgent
	}
	crawler := crawl.NewCrawler(testNetwork{url: job.Network}, crawl.PublicHTTPS, ua, log)
	crawler.SetRenderer(nil) // the answers must not depend on a browser on this machine
	if !job.Waits {
		crawler.Sleep = func(context.Context, time.Duration) error { return nil }
	}
	node := &testNode{crawler: crawler, relay: newLocalHubRelay(crawler, crawl.PublicHTTPS, log)}
	n.byKey[job.Key], n.order = node, append(n.order, job.Key)
	return node
}

// answer runs one job as internal/agent does when the hub sends it.
func (n *testNode) answer(ctx context.Context, job testNodeJob, log *slog.Logger) any {
	if job.Relay != nil {
		if status, code := agent.ValidateRelayRequest(job.Relay); status != 0 {
			return relayJSONError(status, code)
		}
		if job.Relay.Search != "" {
			job.Relay.SearchHub = func(ctx context.Context, q agent.RelaySearch) (agent.RelaySearchReply, error) {
				return askTestHub(ctx, job.Network+"/search", q)
			}
		}
		return n.relay(ctx, *job.Relay)
	}
	hosts := mcpfed.SanitizeDispatchedRobotsBypassHosts(job.RobotsBypassHosts, false)
	if len(hosts) > 0 {
		ctx = crawl.WithJobRobotsBypassHosts(ctx, hosts)
	}
	if code, problem, ok := crawl.ValidateCallWithBypassHosts(n.crawler, *job.Call, crawl.PublicHTTPS, hosts); !ok {
		results := make([]crawl.Result, len(job.Call.Requests))
		for i, r := range job.Call.Requests {
			results[i] = crawl.Result{ID: r.ID, URL: r.URL, Kind: r.Kind, Outcome: classify.OutcomeError, Problem: code + ": " + problem}
		}
		return crawl.FetchReply{Results: results, Summary: crawl.Summarize(results)}
	}
	hdr := http.Header{}
	for k, v := range job.Trace {
		hdr.Set(k, v)
	}
	return crawl.ExecuteCallWithTrace(ctx, n.crawler, *job.Call, hdr, log, nil)
}

func askTestHub(ctx context.Context, url string, q agent.RelaySearch) (agent.RelaySearchReply, error) {
	var reply agent.RelaySearchReply
	body, err := json.Marshal(q)
	if err != nil {
		return reply, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return reply, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return reply, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("search: HTTP %d", res.StatusCode)
	}
	return reply, json.NewDecoder(res.Body).Decode(&reply)
}

func TestServeNodeForHubTests(t *testing.T) {
	if os.Getenv("EDGEFETCH_TEST_NODE") != "1" {
		t.Skip("started by hub/scripts/run-tests.mjs")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("EDGEFETCH_TEST_NODE_LOG") == "1" {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	nodes := &testNodes{byKey: map[string]*testNode{}}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var job testNodeJob
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil || job.Key == "" || job.Network == "" || (job.Relay == nil) == (job.Call == nil) {
			http.Error(w, "bad job", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(nodes.get(job, log).answer(r.Context(), job, log))
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("test node: http://%s\n", ln.Addr())
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}
