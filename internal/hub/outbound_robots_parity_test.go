package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type partialTimeoutReader struct {
	data []byte
	pos  int
}

func (r *partialTimeoutReader) Read(p []byte) (int, error) {
	if r.pos < len(r.data) {
		n := copy(p, r.data[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, context.DeadlineExceeded
}

func TestOutboundRobotsWaitChannelCancelWrapsUnreachable(t *testing.T) {
	h := NewRouteHandler(RouteDeps{})
	started := make(chan struct{})
	release := make(chan struct{})
	h.pubCli = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			close(started)
			<-release
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    r,
			}, nil
		}),
	}
	target, _ := url.Parse("https://inflight.example/page")
	doneFirst := make(chan error, 1)
	go func() {
		doneFirst <- h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
	}()
	<-started

	waiterCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	err := h.checkOutboundRobots(waiterCtx, target, "EdgeFetch")
	close(release)
	if firstErr := <-doneFirst; firstErr != nil {
		t.Fatalf("leader fetch failed: %v", firstErr)
	}
	if err == nil || !strings.Contains(err.Error(), "robots_unreachable") || !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter cancel error = %v, want robots_unreachable wrapping context.Canceled", err)
	}
}

func TestOutboundRobotsRedirectLoopAndSchemeDowngrade(t *testing.T) {
	t.Run("redirect loop fails closed", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				next := "https://loop.example/robots-b.txt"
				if r.URL.Path == "/robots-b.txt" {
					next = "https://loop.example/robots.txt"
				}
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{next}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://loop.example/page")
		err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(err.Error(), "robots_unreachable: robots.txt redirect loop") {
			t.Fatalf("expected redirect loop error, got %v", err)
		}
	})

	t.Run("same-host https to http upgrade succeeds when upgraded target serves rules", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		var seen []string
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				seen = append(seen, r.URL.String())
				if r.URL.Path == "/robots.txt" {
					return &http.Response{
						StatusCode: http.StatusMovedPermanently,
						Header:     http.Header{"Location": []string{"http://upgrade.example/alt-robots.txt"}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    r,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /private\n")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://upgrade.example/private")
		err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "disallowed") {
			t.Fatalf("expected Disallow enforcement after HTTPS upgrade, got %v", err)
		}
		if len(seen) != 2 || seen[1] != "https://upgrade.example/alt-robots.txt" {
			t.Fatalf("expected upgraded HTTPS fetch, saw %v", seen)
		}
	})

	t.Run("same-host https to http pointing back to visited url fails closed as downgrade", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusMovedPermanently,
					Header:     http.Header{"Location": []string{"http://downgrade-self.example/robots.txt"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://downgrade-self.example/page")
		err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(err.Error(), "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP") {
			t.Fatalf("expected HTTPS downgrade error, got %v", err)
		}
	})

	t.Run("cross-host https to http downgrade fails closed", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"http://other.example/robots.txt"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://cross.example/page")
		err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(err.Error(), "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP") {
			t.Fatalf("expected cross-host HTTPS downgrade error, got %v", err)
		}
	})
}

func TestOutboundRobotsRedirectDNSAndBodyTarpit(t *testing.T) {
	t.Run("hop greater than zero DNS NXDOMAIN does not fail closed as origin NXDOMAIN", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Hostname() == "origin-ok.example" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": []string{"https://missing-cdn.invalid/robots.txt"}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    r,
					}, nil
				}
				return nil, fmt.Errorf(`Get %q: dial tcp: lookup missing-cdn.invalid on 127.0.0.11:53: no such host`, r.URL.String())
			}),
		}
		target, _ := url.Parse("https://origin-ok.example/page")
		if err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch"); err != nil {
			t.Fatalf("expected hop>0 redirect NXDOMAIN to proceed with distress TTL, got %v", err)
		}
	})

	t.Run("tarpitted body trims trailing incomplete line and enforces complete rules", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(&partialTimeoutReader{
						data: []byte("User-agent: *\u2028Disallow: /secret\u2029Disallow: /partial"),
					}),
					Request: r,
				}, nil
			}),
		}
		secretURL, _ := url.Parse("https://tarpit-body.example/secret")
		if err := h.checkOutboundRobots(context.Background(), secretURL, "EdgeFetch"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "disallowed") {
			t.Fatalf("expected /secret to be disallowed from complete line, got %v", err)
		}
		partialURL, _ := url.Parse("https://tarpit-body.example/partial")
		if err := h.checkOutboundRobots(context.Background(), partialURL, "EdgeFetch"); err != nil {
			t.Fatalf("expected trailing incomplete /partial line to be trimmed, got %v", err)
		}
	})
}

func TestOutboundRobotsPort80DowngradeUserinfoAndTransientRetry(t *testing.T) {
	t.Run("cross-host HTTPS to HTTP explicit port 80 classifies as scheme downgrade", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"http://cdn.example.net:80/robots.txt"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://origin-port80.example/page")
		err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(err.Error(), "redirect downgraded HTTPS to HTTP") {
			t.Fatalf("expected scheme downgrade classification for :80 redirect, got %v", err)
		}
	})

	t.Run("redirect with embedded credentials is rejected on same-host upgrade and loopback", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		h.pubCli = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusMovedPermanently,
					Header:     http.Header{"Location": []string{"http://user:pass@cred-host.example/alt-robots.txt"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		}
		target, _ := url.Parse("https://cred-host.example/page")
		err := h.checkOutboundRobots(context.Background(), target, "EdgeFetch")
		if err == nil || !strings.Contains(err.Error(), "redirect target disallowed") {
			t.Fatalf("expected redirect target disallowed for credentialed same-host redirect, got %v", err)
		}

		loopbackCred, _ := url.Parse("http://user:pass@127.0.0.1:8080/robots.txt")
		if err := h.validateOutboundRobotsRedirect(loopbackCred, true); err == nil {
			t.Fatal("validateOutboundRobotsRedirect must reject embedded credentials even on loopback")
		}
	})

	t.Run("transient 502/503/504 retries once after 250ms and succeeds on second attempt", func(t *testing.T) {
		for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
			h := NewRouteHandler(RouteDeps{})
			var attempts atomic.Int32
			h.pubCli = &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if attempts.Add(1) == 1 {
						return &http.Response{
							StatusCode: status,
							Body:       io.NopCloser(strings.NewReader("temporary error")),
							Request:    r,
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /blocked\n")),
						Request:    r,
					}, nil
				}),
			}
			host := fmt.Sprintf("retry-%d.example", status)
			allowedTarget, _ := url.Parse("https://" + host + "/ok")
			if err := h.checkOutboundRobots(context.Background(), allowedTarget, "EdgeFetch"); err != nil {
				t.Fatalf("status %d: expected retry to succeed, got %v", status, err)
			}
			if attempts.Load() != 2 {
				t.Fatalf("status %d: expected 2 attempts, got %d", status, attempts.Load())
			}
			blockedTarget, _ := url.Parse("https://" + host + "/blocked")
			if err := h.checkOutboundRobots(context.Background(), blockedTarget, "EdgeFetch"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "disallowed") {
				t.Fatalf("status %d: expected cached disallow after retry, got %v", status, err)
			}
		}
	})
}
