package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// The Cloudflare hub never requests a picture itself: it sends websearch.PhotoCall to a node. This runs that call as a
// node does, against a site and a hub on this machine.
func TestNodeFetchesAPictureForTheHubAndUploadsIt(t *testing.T) {
	png := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 40, 0, 0, 0, 30, 8, 2, 0, 0, 0}, bytes.Repeat([]byte{0, 0xff, 7}, 700)...)
	sum := sha256.Sum256(png)
	pngSHA := hex.EncodeToString(sum[:])

	var mu sync.Mutex
	var siteRequests []string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		siteRequests = append(siteRequests, r.URL.Path+" "+r.Header.Get("Accept"))
		mu.Unlock()
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = io.WriteString(w, "User-agent: *\nDisallow: /private/\n")
		case "/a.png":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write(png)
		case "/private/b.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	type upload struct {
		header http.Header
		body   []byte
	}
	var uploads []upload
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		uploads = append(uploads, upload{r.Header.Clone(), body})
		mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true,"stored":true}`)
	}))
	defer hub.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	allow := func(*url.URL) error { return nil }
	siteAddr := site.Listener.Addr().String()
	crawler := crawl.NewCrawler(&http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, siteAddr)
	}}, allow, crawl.DefaultUserAgent, log)
	crawler.Sleep = func(context.Context, time.Duration) error { return nil }
	defer func() { _ = crawler.Close() }()

	run := func(ask websearch.PhotoAsk) (crawl.Result, websearch.PhotoReply) {
		t.Helper()
		raw, err := json.Marshal(websearch.PhotoCall(ask))
		if err != nil {
			t.Fatal(err)
		}
		var call crawl.FetchCall
		if err := json.Unmarshal(raw, &call); err != nil {
			t.Fatal(err)
		}
		if code, problem, ok := crawl.ValidateCallWithBypassHosts(crawler, call, allow, nil); !ok {
			t.Fatalf("the node refuses the hub's photo call: %s: %s", code, problem)
		}
		sink := newR2ArtifactSink(context.Background(), hub.Client(), Config{HubURL: hub.URL, AgentToken: "tok", SiteID: "s1", UserAgent: "UA"},
			"job", "nonce", "stored", websearch.PhotoMaxBytes, 5*time.Second, log)
		reply := crawl.ExecuteCallWithTrace(context.Background(), crawler, call, nil, log, sink)
		if len(reply.Results) != 1 {
			t.Fatalf("got %d results", len(reply.Results))
		}
		wire, _ := json.Marshal(reply.Results[0])
		var read websearch.PhotoNodeResult
		if err := json.Unmarshal(wire, &read); err != nil {
			t.Fatal(err)
		}
		return reply.Results[0], websearch.ReadPhotoReply(read)
	}

	res, got := run(websearch.PhotoAsk{URL: "http://cdn.test/a.png", MaxSeconds: 8})
	if want := (websearch.PhotoReply{State: "stored", ContentSHA256: pngSHA, ContentBytes: len(png), ContentType: "image/png", ETag: `"v1"`}); got != want {
		t.Fatalf("got %+v (problem %q), want %+v", got, res.Problem, want)
	}
	if res.Body != "" {
		t.Error("the picture's bytes are in the reply to the hub")
	}
	if len(uploads) != 1 {
		t.Fatalf("got %d uploads, want 1", len(uploads))
	}
	up := uploads[0]
	gz, err := gzip.NewReader(bytes.NewReader(up.body))
	if err != nil {
		t.Fatal(err)
	}
	unpacked, _ := io.ReadAll(gz)
	if !bytes.Equal(unpacked, png) {
		t.Error("the hub did not get the picture's bytes")
	}
	// What the hub's upload route checks the bytes against before it keeps them.
	for name, want := range map[string]string{
		"X-Content-Sha256": pngSHA, "X-Content-Bytes": strconv.Itoa(len(png)), "X-Request-Id": websearch.PhotoRequestID,
		"X-Artifact-Retention": "stored", "X-Job-Id": "job", "X-Job-Nonce": "nonce",
	} {
		if got := up.header.Get(name); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}

	if _, got := run(websearch.PhotoAsk{URL: "http://cdn.test/a.png", ETag: `"v1"`, MaxSeconds: 8}); got.State != "not_modified" {
		t.Errorf("unchanged picture: got %+v", got)
	}
	if _, got := run(websearch.PhotoAsk{URL: "http://cdn.test/private/b.png", MaxSeconds: 8}); got != (websearch.PhotoReply{State: "skip", Reason: "robots_disallowed"}) {
		t.Errorf("picture that robots.txt disallows: got %+v", got)
	}
	if len(uploads) != 1 {
		t.Errorf("got %d uploads after an unchanged and a disallowed picture, want still 1", len(uploads))
	}
	mu.Lock()
	defer mu.Unlock()
	for _, r := range siteRequests {
		if r == "/private/b.png "+websearch.PhotoAccept {
			t.Error("the node requested a picture that robots.txt disallows")
		}
	}
}
