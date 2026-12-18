package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/socks5/socks5test"
)

const egressTestPass = "egress-s3cr3t-77"

func TestSplitProxyFlag(t *testing.T) {
	t.Parallel()
	in := []string{"scrape", "--proxy=socks5://a:1080", "https://example.com", "--proxy= socks5h://b:1080 "}
	out, val := splitProxyFlag(in)
	if val != "socks5h://b:1080" {
		t.Fatalf("last --proxy= must win, got %q", val)
	}
	if strings.Join(out, " ") != "scrape https://example.com" {
		t.Fatalf("--proxy= args must be stripped, got %q", out)
	}
	if in[1] != "--proxy=socks5://a:1080" {
		t.Fatal("input slice must not be modified")
	}
	plain := []string{"scrape", "https://example.com"}
	if got, v := splitProxyFlag(plain); v != "" || len(got) != 2 {
		t.Fatalf("no flag: got %q %q", got, v)
	}
}

func TestResolveEgressProxy(t *testing.T) {
	t.Parallel()
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == proxyEnvVar {
				return v
			}
			return ""
		}
	}
	if p, err := resolveEgressProxy("", env("")); p != nil || err != nil {
		t.Fatalf("unset: got %v %v", p, err)
	}
	p, err := resolveEgressProxy("", env("socks5h://u:"+egressTestPass+"@proxy.lan:1080"))
	if err != nil || p.String() != "socks5h://***:***@proxy.lan:1080" {
		t.Fatalf("env proxy: got %v %v", p, err)
	}
	if p, err = resolveEgressProxy("socks5://flag.lan:1081", env("socks5h://env.lan:1080")); err != nil || p.String() != "socks5://flag.lan:1081" {
		t.Fatalf("flag must win over env: got %v %v", p, err)
	}
	_, err = resolveEgressProxy("", env("http://u:"+egressTestPass+"@proxy.lan:8080"))
	if err == nil || !strings.Contains(err.Error(), proxyEnvVar) {
		t.Fatalf("bad env proxy: want error naming %s, got %v", proxyEnvVar, err)
	}
	if strings.Contains(err.Error(), egressTestPass) {
		t.Fatalf("SECURITY: config error leaks the password: %v", err)
	}
	if got := egressProxyLabel(p); strings.Contains(got, egressTestPass) || got == "direct" {
		t.Fatalf("label = %q", got)
	}
	if egressProxyLabel(nil) != "direct" {
		t.Fatal("nil proxy label must be direct")
	}
}

// TestCrawlerThroughSOCKS5KeepsPolitenessRules runs a real crawl through an in-process SOCKS5 proxy and checks that
// robots.txt, the page and a 429 Retry-After all flow through the tunnel and are handled exactly as on a direct dial.
func TestCrawlerThroughSOCKS5KeepsPolitenessRules(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		hits = map[string]int{}
	)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = io.WriteString(w, "User-agent: *\nDisallow: /private\n")
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<html><head><title>proxied</title></head><body><p>hello through socks</p></body></html>")
		case "/limited":
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()
	originURL, _ := url.Parse(origin.URL)
	originPort, _ := strconv.Atoi(originURL.Port())

	proxySrv := &socks5test.Server{User: "edge", Pass: egressTestPass}
	proxySrv.Start(t)
	p, err := resolveEgressProxy("socks5://edge:"+egressTestPass+"@"+proxySrv.Addr(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// --allow-private is what lets a loopback test origin through; the proxy dialer applies that same policy.
	allow, tr := resolveCrawlPolicy(true, 30*time.Second, 2)
	applyEgressProxy(tr, p, true, nil)
	quiet := slog.New(slog.NewJSONHandler(io.Discard, nil))
	c := crawl.NewCrawler(tr, allow, crawl.DefaultUserAgent, quiet)
	defer func() { _ = c.Close() }()
	attachBrowserEgress(c, p)

	noLlms := false
	run := func(path string) crawl.Result {
		rep := crawl.ExecuteCall(context.Background(), c, crawl.FetchCall{
			MaxSeconds: 20,
			Options:    crawl.Options{Concurrency: 1, PauseMs: 1, RespectRobots: crawl.Bool(true), DiscoverLlms: &noLlms},
			Requests:   []crawl.Request{{ID: path, URL: origin.URL + path, Kind: classify.KindScrape, RenderMode: "off"}},
		}, quiet)
		if len(rep.Results) != 1 {
			t.Fatalf("%s: want 1 result, got %d", path, len(rep.Results))
		}
		return rep.Results[0]
	}

	if res := run("/page"); res.Outcome != classify.OutcomeOK || res.Status != http.StatusOK {
		t.Fatalf("/page through proxy: %+v", res)
	}
	if res := run("/private"); res.Outcome == classify.OutcomeOK || !strings.Contains(res.Problem+res.BlockedReason, "robots") {
		t.Fatalf("/private must be blocked by robots.txt through the proxy: %+v", res)
	}
	res := run("/limited")
	if res.Outcome != classify.OutcomeRateLimited || res.RetryAfterMs <= 0 {
		t.Fatalf("/limited must surface 429 Retry-After through the proxy: %+v", res)
	}

	mu.Lock()
	defer mu.Unlock()
	if hits["/robots.txt"] < 1 || hits["/page"] != 1 || hits["/private"] != 0 {
		t.Fatalf("origin hits = %v", hits)
	}
	reqs := proxySrv.Requests()
	if len(reqs) == 0 {
		t.Fatal("no request went through the proxy")
	}
	for _, r := range reqs {
		if r.Domain || r.Host != "127.0.0.1" || r.Port != originPort {
			t.Fatalf("unexpected CONNECT %+v (want the checked origin IP)", r)
		}
	}
}

// TestStrictEgressProxyRejectsPrivateTargets checks that the default public-only policy still applies through the
// proxy: a loopback origin is refused before any byte reaches the (loopback) proxy.
func TestStrictEgressProxyRejectsPrivateTargets(t *testing.T) {
	t.Parallel()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("SECURITY: private origin was reached through the proxy")
	}))
	defer origin.Close()
	proxySrv := &socks5test.Server{}
	proxySrv.Start(t)
	p, err := resolveEgressProxy("socks5h://"+proxySrv.Addr(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := newCrawlTransport(30*time.Second, 2)
	applyEgressProxy(tr, p, false, nil)
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	for _, target := range []string{origin.URL + "/", "http://localhost:" + strings.TrimPrefix(origin.URL, "http://127.0.0.1:") + "/"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		resp, err := client.Do(req)
		cancel()
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("SECURITY: %s was fetched through the strict proxy", target)
		}
		if !errors.Is(err, politeness.ErrNonPublicPeer) && !strings.Contains(err.Error(), "local-only hostname") {
			t.Fatalf("%s: want an SSRF refusal, got %v", target, err)
		}
	}
	if proxySrv.Accepts() != 0 {
		t.Fatalf("SECURITY: rejected targets reached the proxy: %+v", proxySrv.Requests())
	}
}
