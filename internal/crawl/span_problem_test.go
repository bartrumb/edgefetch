package crawl

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// TestFetchSpanCarriesOutcomeAndSanitizedProblem pins that each `edgefetch.go.fetch.<kind>` span carries the
// classifier problem as `crawler.problem` next to `crawler.outcome`, so `stop`/`challenge`/`rate_limited` results are
// diagnosable from traces, and that a node feed 429 is exported as `rate_limited` (never `error`).
func TestFetchSpanCarriesOutcomeAndSanitizedProblem(t *testing.T) {
	var (
		mu        sync.Mutex
		rawBodies []string
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		rawBodies = append(rawBodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Host {
		case "feed429.test":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"errors":"Too Many Requests"}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html><body>forbidden</body></html>"))
		}
	}))
	c.SetOtelExporter(otel.NewExporterFromEnv(func(k string) string {
		if k == "OTEL_EXPORTER_OTLP_ENDPOINT" {
			return collector.URL
		}
		return ""
	}, "edgefetch-span-problem-test", "2.7.0", collector.Client().Transport))

	hdr := http.Header{}
	hdr.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rep := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		MaxSeconds: 20,
		Options:    Options{PauseMs: 1, RespectRobots: Bool(true)},
		Requests: []Request{
			{ID: "feed", URL: "http://feed429.test/products.json?limit=250&page=3", Kind: classify.KindFeed},
			{ID: "page", URL: "http://stop403.test/item?session=SECRET_Q", Kind: classify.KindPage},
		},
	}, hdr, slog.New(slog.NewJSONHandler(io.Discard, nil)), nil)
	if len(rep.Results) != 2 || rep.Results[0].Outcome != classify.OutcomeRateLimited || rep.Results[1].Outcome != classify.OutcomeStop {
		t.Fatalf("expected [rate_limited, stop], got %+v", rep.Results)
	}
	_ = c.Close()

	mu.Lock()
	combined := strings.Join(rawBodies, "\n")
	mu.Unlock()
	if strings.Contains(combined, "SECRET_Q") {
		t.Fatal("SECURITY: query string leaked into OTLP output")
	}

	type attr struct {
		Key   string         `json:"key"`
		Value map[string]any `json:"value"`
	}
	type span struct {
		Name       string `json:"name"`
		Attributes []attr `json:"attributes"`
	}
	got := map[string]map[string]any{}
	for _, body := range strings.Split(combined, "\n") {
		var p struct {
			ResourceSpans []struct {
				ScopeSpans []struct {
					Spans []span `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		_ = json.Unmarshal([]byte(body), &p)
		for _, rs := range p.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				for _, sp := range ss.Spans {
					if !strings.HasPrefix(sp.Name, "edgefetch.go.fetch.") {
						continue
					}
					m := map[string]any{}
					for _, a := range sp.Attributes {
						m[a.Key] = a.Value["stringValue"]
					}
					got[sp.Name] = m
				}
			}
		}
	}
	feed, ok := got["edgefetch.go.fetch.feed"]
	if !ok {
		t.Fatalf("missing edgefetch.go.fetch.feed span; got %v", got)
	}
	if feed["crawler.outcome"] != "rate_limited" || feed[otel.SpanProblemAttr] != "HTTP 429" {
		t.Fatalf("feed span: want crawler.outcome=rate_limited crawler.problem=%q, got %v", "HTTP 429", feed)
	}
	page, ok := got["edgefetch.go.fetch.page"]
	if !ok {
		t.Fatalf("missing edgefetch.go.fetch.page span; got %v", got)
	}
	if page["crawler.outcome"] != "stop" || page[otel.SpanProblemAttr] != "HTTP 403" {
		t.Fatalf("page span: want crawler.outcome=stop crawler.problem=%q, got %v", "HTTP 403", page)
	}
}
