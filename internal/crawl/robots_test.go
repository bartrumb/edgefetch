package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func TestCheckRobotsSkipsPreFetchForExplicitRobotsPath(t *testing.T) {
	var hits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		// Even when /robots.txt returns 503, fetching /robots.txt directly must NOT fail on a robots pre-check.
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("temporarily unavailable"))
	}))

	results := c.Run(context.Background(), []Request{
		{ID: "r1", URL: "http://busy.test/robots.txt", Kind: classify.KindText, Accept: "text/plain"},
	}, Options{IncludeBody: true, RespectRobots: Bool(true)})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	res := results[0]
	if res.Status != http.StatusServiceUnavailable {
		t.Fatalf("expected direct 503 response on /robots.txt, got status=%d outcome=%s problem=%q", res.Status, res.Outcome, res.Problem)
	}
	if strings.Contains(res.Problem, "robots_unreachable") {
		t.Fatalf("explicit /robots.txt fetch must not fail with robots_unreachable pre-check: %q", res.Problem)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly 1 HTTP request for /robots.txt (no pre-check fetch), got %d", hits.Load())
	}
}

func TestFetchRobotsRedirectLoopFailsClosed(t *testing.T) {
	var hits atomic.Int32
	tr := robotsRoundTripper(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		loc := "https://loop-chain.example/r2"
		if r.URL.Path == "/r2" {
			loc = "https://loop-chain.example/robots.txt"
		}
		resp := &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{loc}},
			Request:    r,
			Body:       io.NopCloser(strings.NewReader("")),
		}
		return resp, nil
	})
	c := NewCrawler(tr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	ent, pause := c.fetchRobots(context.Background(), &url.URL{Scheme: "https", Host: "loop-chain.example"})
	if ent == nil || !ent.Distressed || ent.Reason != "robots_unreachable: robots.txt redirect loop" {
		t.Fatalf("expected distressed redirect loop entry, got %+v", ent)
	}
	if pause != politeness.DefaultThrottlePause {
		t.Fatalf("expected pause=%v, got %v", politeness.DefaultThrottlePause, pause)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected loop detected after 2 hops, got %d requests", hits.Load())
	}
}

func TestFetchRobotsRejectsCrossHostDowngradeEvenWhenAllowNilAndUserinfoOnSameHost(t *testing.T) {
	t.Run("cross-host HTTPS to HTTP rejected when allow is nil", func(t *testing.T) {
		var cleartextCalls atomic.Int32
		tr := robotsRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" {
				cleartextCalls.Add(1)
			}
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"http://cdn.example.net/robots.txt"}},
				Request:    r,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})
		// allow == nil mirrors --allow-private mode.
		c := NewCrawler(tr, nil, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
		ent, _ := c.fetchRobots(context.Background(), &url.URL{Scheme: "https", Host: "origin.example"})
		if ent == nil || !ent.Distressed || !strings.Contains(ent.Reason, "HTTPS-to-HTTP redirect downgrade") {
			t.Fatalf("expected cross-host HTTPS->HTTP downgrade refusal with allow==nil, got %+v", ent)
		}
		if cleartextCalls.Load() != 0 {
			t.Fatalf("crawler must never follow HTTPS->HTTP robots redirect in cleartext (saw %d http calls)", cleartextCalls.Load())
		}
	})

	t.Run("same-host HTTPS to HTTP with embedded credentials is not upgraded", func(t *testing.T) {
		cur, _ := url.Parse("https://creds.example/robots.txt")
		next, _ := url.Parse("http://user:pass@creds.example/alt-robots.txt")
		if up := sameHostHTTPSUpgrade(cur, next); up != nil {
			t.Fatalf("sameHostHTTPSUpgrade must reject embedded credentials, got %s", up)
		}

		tr := robotsRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusMovedPermanently,
				Header:     http.Header{"Location": []string{"http://user:pass@creds.example/alt-robots.txt"}},
				Request:    r,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})
		c := NewCrawler(tr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
		ent, _ := c.fetchRobots(context.Background(), &url.URL{Scheme: "https", Host: "creds.example"})
		if ent == nil || !ent.Distressed || !strings.Contains(ent.Reason, "disallowed redirect target") {
			t.Fatalf("expected disallowed redirect target for credentialed redirect, got %+v", ent)
		}
	})
}
