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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func ashbyFeed(n int) string {
	var sb strings.Builder
	sb.WriteString(`{"apiVersion":"1","jobs":[`)
	for i := range n {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"id":"job-%d","title":"Engineer %d","location":"Remote","isRemote":true,"jobUrl":"https://jobs.ashbyhq.com/acme/job-%d","descriptionPlain":%q}`, i, i, i, strings.Repeat("Build things. ", 100))
	}
	sb.WriteString(`],"organizationName":"Acme"}`)
	return sb.String()
}

func feedCrawler(t *testing.T, status int, body string) *Crawler {
	t.Helper()
	return feedCrawlerWith(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func feedCrawlerWith(t *testing.T, serve http.HandlerFunc) *Crawler {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		serve(w, r)
	}))
	t.Cleanup(srv.Close)
	tlsCfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.InsecureSkipVerify = true
	c := NewCrawler(&http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

const ashbyFeedURL = "https://api.ashbyhq.com/posting-api/job-board/acme?includeCompensation=true"

func runFeed(c *Crawler, spec *SiteDocSpec, feedURL string) Result {
	return c.Run(context.Background(), []Request{{ID: "f", URL: feedURL, Kind: classify.KindJSON, Accept: "application/json", SiteDoc: spec}},
		Options{PauseMs: 1, MaxBytes: 64 << 10, IncludeBody: true})[0]
}

func TestSiteDocFinishesFeedOverByteCap(t *testing.T) {
	const n = 2400
	feed := ashbyFeed(n)
	c := feedCrawler(t, http.StatusOK, feed)
	res := runFeed(c, &SiteDocSpec{PageURL: "https://jobs.ashbyhq.com/acme", Source: "ats"}, ashbyFeedURL)
	if res.Outcome != classify.OutcomeOK || res.Truncated || res.SiteDocAdapter != "ashby-board" || res.Bytes != len(feed) || res.Body != "" || !res.BodyOmitted {
		t.Fatalf("outcome=%s truncated=%v adapter=%q bytes=%d problem=%q", res.Outcome, res.Truncated, res.SiteDocAdapter, res.Bytes, res.Problem)
	}
	var doc jobs.ATSFormattedResult
	if err := json.Unmarshal(res.SiteDoc, &doc); err != nil || doc.Total == nil || *doc.Total != n || len(doc.Jobs) != n || doc.Jobs[n-1].Title != fmt.Sprintf("Engineer %d", n-1) {
		t.Fatalf("incomplete board: err=%v jobs=%d", err, len(doc.Jobs))
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "edgefetch-feed-*")); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestSiteDocLeavesOtherBodiesAlone(t *testing.T) {
	big := ashbyFeed(400)
	board := &SiteDocSpec{PageURL: "https://jobs.ashbyhq.com/acme", Source: "ats"}
	for name, tc := range map[string]struct {
		status  int
		body    string
		spec    *SiteDocSpec
		url     string
		maxFeed string
		want    classify.Outcome
	}{
		"no request for a document":  {200, big, nil, ashbyFeedURL, "", classify.OutcomeTooLarge},
		"small body is returned raw": {200, ashbyFeed(2), board, ashbyFeedURL, "", classify.OutcomeOK},
		"feed from another host":     {200, big, board, "https://evil.example.com/feed", "", classify.OutcomeTooLarge},
		"over the disk cap":          {200, big, board, ashbyFeedURL, "100000", classify.OutcomeTooLarge},
		"cut-off feed":               {200, big[:len(big)-40], board, ashbyFeedURL, "", classify.OutcomeTooLarge},
		"error status":               {500, big, board, ashbyFeedURL, "", classify.OutcomeError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("EDGEFETCH_MAX_FEED_BYTES", tc.maxFeed)
			res := runFeed(feedCrawler(t, tc.status, tc.body), tc.spec, tc.url)
			if res.Outcome != tc.want || len(res.SiteDoc) != 0 {
				t.Fatalf("outcome=%s problem=%q siteDoc=%d bytes", res.Outcome, res.Problem, len(res.SiteDoc))
			}
		})
	}
}

func TestSiteDocFormatsDeclarativeFeed(t *testing.T) {
	pad := strings.Repeat("x", 300)
	var sb strings.Builder
	sb.WriteString(`{"package":{"name":"acme/big","description":"Big package","repository":"https://github.com/acme/big","versions":{`)
	for i := range 2000 {
		fmt.Fprintf(&sb, `"dev-%d":{"name":"%s","license":["MIT"]},`, i, pad)
	}
	sb.WriteString(`"v9.1.0":{"license":["MIT"]}}}}`)
	res := runFeed(feedCrawler(t, 200, sb.String()), &SiteDocSpec{PageURL: "https://packagist.org/packages/acme/big"}, "https://packagist.org/packages/acme/big.json")
	if res.Outcome != classify.OutcomeOK || res.SiteDocAdapter != "packagist" || !strings.Contains(string(res.SiteDoc), "v9.1.0") {
		t.Fatalf("outcome=%s adapter=%q problem=%q doc=%.300s", res.Outcome, res.SiteDocAdapter, res.Problem, res.SiteDoc)
	}
}

// A site feed that does not answer within the request timeout is reported as a timeout. The timer cancels a context
// with a longer deadline, which Go reports as "context canceled"; the hub must see a timeout so it does not send the
// same slow request to a second node.
func TestSiteDocRequestTimeoutIsReportedAsTimeout(t *testing.T) {
	for _, stall := range []string{"headers", "body"} {
		t.Run(stall, func(t *testing.T) {
			c := feedCrawlerWith(t, func(w http.ResponseWriter, r *http.Request) {
				if stall == "body" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"hits":`))
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
			})
			res := c.Run(context.Background(), []Request{{ID: "twin-x", URL: ashbyFeedURL, Kind: classify.KindJSON, Accept: "application/json",
				StoreLarge: true, SiteDoc: &SiteDocSpec{PageURL: "https://jobs.ashbyhq.com/acme", Source: "ats"}}},
				Options{PauseMs: 1, MaxBytes: 64 << 10, IncludeBody: true, TimeoutMs: 300})[0]
			if res.Outcome != classify.OutcomeError || !strings.Contains(res.Problem, "context deadline exceeded") || strings.Contains(res.Problem, "canceled") {
				t.Fatalf("outcome=%s problem=%q, want a timeout", res.Outcome, res.Problem)
			}
		})
	}
}
