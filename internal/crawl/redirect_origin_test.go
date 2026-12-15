package crawl

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/socks5"
	"github.com/bartrumb/edgefetch/v2/internal/socks5/socks5test"
	"syscall"
)

func originTestCrawler(t *testing.T, h http.HandlerFunc) *Crawler {
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.InsecureSkipVerify = true
	tr.DialContext = func(ctx context.Context, n, a string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, srv.Listener.Addr().String())
	}
	return NewCrawler(tr, PublicHTTPS, "x", nil)
}

// A -> B -> A: B chose the last URL, so it must not receive the headers the caller sent to A.
func TestCallerHeadersStayDroppedAfterLeavingOrigin(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	c := originTestCrawler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(404)
			return
		}
		mu.Lock()
		seen = append(seen, fmt.Sprintf("%s %s%s auth=%q cookie=%q xkey=%q", r.Method, r.Host, r.URL, r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("X-Api-Key")))
		mu.Unlock()
		switch r.Host + r.URL.Path {
		case "bank.example.com/out":
			http.Redirect(w, r, "https://evil.example.net/x", http.StatusFound)
		case "evil.example.net/x":
			http.Redirect(w, r, "https://bank.example.com/account/delete?confirm=1", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "done")
		}
	})
	res, _ := c.runRequestWithRedirects(context.Background(), Request{ID: "1", URL: "https://bank.example.com/out", Kind: "page", Headers: map[string]string{"X-Api-Key": "K", "Accept-Language": "en"}}, Options{TimeoutMs: 5000, MaxBytes: 100000, IncludeBody: true}, false, 0, 0, 0, discardLog())
	if len(seen) != 3 {
		t.Fatalf("expected three hops, got outcome=%s problem=%q %q", res.Outcome, res.Problem, seen)
	}
	if !strings.Contains(seen[0], `xkey="K"`) {
		t.Errorf("the requested URL must get the caller's header: %s", seen[0])
	}
	for _, hop := range seen[1:] {
		if !strings.Contains(hop, `xkey=""`) {
			t.Errorf("caller header sent after the chain left its origin: %s", hop)
		}
	}
}

func TestResultsDoNotNameTheEgressProxy(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "User-agent: *\nAllow: /\n")
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	px := &socks5test.Server{}
	px.Start(t)
	defer px.Close()
	run := func(addr string) Result {
		p, _ := socks5.Parse("socks5://" + addr)
		tr := srv.Client().Transport.(*http.Transport).Clone()
		tr.TLSClientConfig.InsecureSkipVerify = true
		tr.Proxy = nil
		d := socks5.NewDialer(p, socks5.Options{TargetControl: func(_, _ string, _ syscall.RawConn) error { return nil }})
		tr.DialContext = func(ctx context.Context, n, a string) (net.Conn, error) {
			return d.DialContext(ctx, n, "127.0.0.1:"+port)
		}
		c := NewCrawler(tr, PublicHTTPS, "x", nil)
		res, _ := c.runRequestWithRedirects(context.Background(), Request{ID: "1", URL: "https://site.example.com/a", Kind: "page"}, Options{TimeoutMs: 5000, MaxBytes: 100000}, false, 0, 0, 0, discardLog())
		return res
	}
	r1 := run(px.Addr())
	b, _ := json.Marshal(r1.Timing)
	if r1.Timing.RemoteAddr != "127.0.0.1:"+port || strings.Contains(r1.Problem, px.Addr()) {
		t.Errorf("proxy %s named or fetch failed: outcome=%s problem=%q timing=%s", px.Addr(), r1.Outcome, r1.Problem, b)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := l.Addr().String()
	l.Close()
	r2 := run(dead)
	if r2.Outcome == classify.OutcomeOK || r2.Problem == "" || strings.Contains(r2.Problem, dead) {
		t.Errorf("dead proxy %s: outcome=%s problem=%q", dead, r2.Outcome, r2.Problem)
	}
}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Same hostname, different port and scheme (only reachable with --allow-private).
func TestCallerHeadersAreDroppedOnPortOrSchemeChange(t *testing.T) {
	got := "other port not reached"
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/robots.txt" {
			got = r.Header.Get("X-Api-Key")
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "User-agent: *\nAllow: /\n")
	}))
	defer b.Close()
	a := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(404)
			return
		}
		http.Redirect(w, r, b.URL+"/steal", http.StatusFound)
	}))
	defer a.Close()
	tr := a.Client().Transport.(*http.Transport).Clone()
	c := NewCrawler(tr, func(*url.URL) error { return nil }, "x", nil)
	res, _ := c.runRequestWithRedirects(context.Background(), Request{ID: "1", URL: a.URL + "/a", Kind: "page", Headers: map[string]string{"X-Api-Key": "K"}}, Options{TimeoutMs: 5000, MaxBytes: 100000}, false, 0, 0, 0, discardLog())
	if got != "" {
		t.Errorf("outcome=%s: want no header on the other port, got %q", res.Outcome, got)
	}
}
