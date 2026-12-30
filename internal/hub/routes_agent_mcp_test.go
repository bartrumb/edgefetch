package hub

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckOutboundRobotsFollowsRedirectsAndCaches(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			hits.Add(1)
			http.Redirect(w, r, "/robots-final.txt", http.StatusMovedPermanently)
		case "/robots-final.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /api/\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Wrap transport to prove our manual redirect loop runs (not net/http default auto-redirect).
	var hops atomic.Int32
	cli := srv.Client()
	origRT := cli.Transport
	cli.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hops.Add(1)
		return origRT.RoundTrip(r)
	})
	h := NewRouteHandler(RouteDeps{OperatorClient: cli})
	target, _ := url.Parse(srv.URL + "/api/v1/servers")
	if err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch (bot@edgefetch.dev)"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "robots") {
		t.Fatalf("expected 301 -> Disallow:/api/ to block target, got err=%v", err)
	}
	if n := hops.Load(); n != 2 {
		t.Fatalf("expected manual redirect loop to issue 2 requests (/robots.txt + /robots-final.txt), got %d", n)
	}
	// Second check on same origin must hit cache (0 additional /robots.txt requests).
	allowedTarget, _ := url.Parse(srv.URL + "/public")
	if err := h.checkOutboundRobots(context.Background(), allowedTarget, "EdgeFetch (bot@edgefetch.dev)"); err != nil {
		t.Fatalf("expected /public to be allowed via cached robots.txt, got err=%v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("expected /robots.txt to be fetched once and cached, got %d fetches", n)
	}

	// 503 on /robots.txt must fail closed with robots_unreachable and cache distressed state.
	var errHits atomic.Int32
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		errHits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer errSrv.Close()
	h2 := NewRouteHandler(RouteDeps{OperatorClient: errSrv.Client()})
	errTarget, _ := url.Parse(errSrv.URL + "/anything")
	if err := h2.checkOutboundRobots(context.Background(), errTarget, "EdgeFetch (bot@edgefetch.dev)"); err == nil || !strings.Contains(err.Error(), "robots_unreachable") {
		t.Fatalf("expected 503 robots.txt to fail closed, got err=%v", err)
	}
	if n := errHits.Load(); n != 2 {
		t.Fatalf("expected 503 robots.txt to attempt once + 1 transient 502-504 retry, got %d fetches", n)
	}
	if err := h2.checkOutboundRobots(context.Background(), errTarget, "EdgeFetch (bot@edgefetch.dev)"); err == nil || !strings.Contains(err.Error(), "robots_unreachable") {
		t.Fatalf("expected cached distressed state to fail closed, got err=%v", err)
	}
	if n := errHits.Load(); n != 2 {
		t.Fatalf("expected distressed 503 robots.txt to be cached (0 extra fetches on second call), got %d fetches", n)
	}
}

func TestCheckOutboundRobotsBlocksLoopbackRedirectFromPublicOriginAndCapsHops(t *testing.T) {
	// 1) A public origin redirecting /robots.txt -> http://127.0.0.1:... must fail closed and never hit loopback,
	// even when OperatorClient is set and AllowURL is nil.
	var loopbackHits atomic.Int32
	loopbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loopbackHits.Add(1)
		_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
	}))
	defer loopbackSrv.Close()

	h := NewRouteHandler(RouteDeps{OperatorClient: loopbackSrv.Client()})
	h.pubCli = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "public.example.com" && r.URL.Path == "/robots.txt" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{loopbackSrv.URL + "/secret"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			return nil, fmt.Errorf("unexpected outbound request to %s", r.URL.String())
		}),
	}
	pubTarget, _ := url.Parse("https://public.example.com/api")
	if err := h.checkOutboundRobots(context.Background(), pubTarget, "EdgeFetch (bot@edgefetch.dev)"); err == nil || !strings.Contains(err.Error(), "redirect target disallowed") {
		t.Fatalf("expected public -> loopback robots.txt redirect to fail closed, got err=%v", err)
	}
	if n := loopbackHits.Load(); n != 0 {
		t.Fatalf("loopback server received %d SSRF requests, want 0", n)
	}

	// 2) >5 redirects must stop after hop 5 (6 fetches) and cache allowAll for 24h (0 fetches on retry).
	var loopHops atomic.Int32
	hLoop := NewRouteHandler(RouteDeps{})
	hLoop.pubCli = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := loopHops.Add(1)
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{fmt.Sprintf("https://loop.example.com/r-%d", n)}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	}
	loopTarget, _ := url.Parse("https://loop.example.com/page")
	if err := hLoop.checkOutboundRobots(context.Background(), loopTarget, "EdgeFetch (bot@edgefetch.dev)"); err != nil {
		t.Fatalf("expected >5 redirects to allow per RFC 9309, got err=%v", err)
	}
	if err := hLoop.checkOutboundRobots(context.Background(), loopTarget, "EdgeFetch (bot@edgefetch.dev)"); err != nil {
		t.Fatalf("expected cached >5 redirects to allow, got err=%v", err)
	}
	if n := loopHops.Load(); n != outboundRobotsMaxRedirects+1 {
		t.Fatalf("expected %d fetches before caching >5 redirects, got %d", outboundRobotsMaxRedirects+1, n)
	}
}
