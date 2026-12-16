package crawl

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// One page that makes a parser panic must not end the process, and must not leave its host locked.
func TestPanicFailsOnlyItsRequest(t *testing.T) {
	var logged bytes.Buffer
	c := NewCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/bad" {
			panic("parser bug on https://h.test/bad?token=secret")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("fine")), Request: r}, nil
	}), func(*url.URL) error { return nil }, DefaultUserAgent, slog.New(slog.NewTextHandler(&logged, nil)))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res := c.Run(ctx, []Request{{ID: "bad", URL: "http://h.test/bad"}, {ID: "good", URL: "http://h.test/good"}}, Options{IncludeBody: true})
	if res[0].ID != "bad" || res[0].Outcome != classify.OutcomeError || !strings.HasPrefix(res[0].Problem, "internal_error") || strings.Contains(res[0].Problem, "secret") {
		t.Errorf("panicking request: %+v", res[0])
	}
	if res[1].Outcome != classify.OutcomeOK || res[1].Status != http.StatusOK {
		t.Errorf("the next request to the same host: %+v", res[1])
	}
	if out := logged.String(); !strings.Contains(out, "crawl_request_panic") || !strings.Contains(out, "request_panic_test.go") || strings.Contains(out, "secret") {
		t.Errorf("the log must name the place and hide the address: %s", out)
	}
}
