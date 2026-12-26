package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func allowAllTestURLs(*url.URL) error { return nil }

func stdioTestCrawler(rt http.RoundTripper) (*crawl.Crawler, *slog.Logger) {
	silent := slog.New(slog.NewJSONHandler(io.Discard, nil))
	c := crawl.NewCrawler(rt, allowAllTestURLs, "edgefetch-test/1.0", silent)
	return c, silent
}

func extractStdioResult(t *testing.T, resp map[string]any) (bool, string) {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result in %+v", resp)
	}
	isErr, _ := res["isError"].(bool)
	content, _ := res["content"].([]map[string]any)
	if len(content) == 0 {
		t.Fatalf("missing content in %+v", res)
	}
	text, _ := content[0]["text"].(string)
	return isErr, text
}

func TestStdioMapReturnsErrorWhenAllSourcesFail(t *testing.T) {
	c, silent := stdioTestCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	}))
	defer func() { _ = c.Close() }()

	deps := cliDeps{allow: allowAllTestURLs}
	resp := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 1, "map",
		json.RawMessage(`{"url":"https://unreachable.example.com"}`),
		http.Header{}, c, otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil), deps, silent, nil,
	)
	isErr, text := extractStdioResult(t, resp)
	if !isErr {
		t.Fatalf("expected isError=true when all map sources fail, got isError=false body=%s", text)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatalf("parse map reply: %v (%s)", err, text)
	}
	if body["ok"] != false || body["error"] != "map_failed" {
		t.Fatalf("want ok=false error=map_failed, got %+v", body)
	}
}

func TestStdioDoctorReturnsIsErrorOnNonZeroExit(t *testing.T) {
	c, silent := stdioTestCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("unused")
	}))
	defer func() { _ = c.Close() }()

	haPath := filepath.Join(t.TempDir(), "options.json")
	if err := os.WriteFile(haPath, []byte(`{"mode":"hub","caller_key":"short"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := cliDeps{
		haPath: haPath,
		getenv: func(string) string { return "" },
		allow:  allowAllTestURLs,
	}
	resp := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 2, "doctor",
		json.RawMessage(`{}`),
		http.Header{}, c, otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil), deps, silent, nil,
	)
	isErr, text := extractStdioResult(t, resp)
	if !isErr {
		t.Fatalf("expected isError=true when doctor fails, got isError=false body=%s", text)
	}
}

func TestStdioFetchURLAndBatchReturnIsErrorWhenAllFetchesFail(t *testing.T) {
	c, silent := stdioTestCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	}))
	defer func() { _ = c.Close() }()

	deps := cliDeps{allow: allowAllTestURLs}
	exp := otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil)

	respOne := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 3, "fetch_url",
		json.RawMessage(`{"url":"https://down.example.com/a"}`),
		http.Header{}, c, exp, deps, silent, nil,
	)
	if isErr, text := extractStdioResult(t, respOne); !isErr {
		t.Fatalf("fetch_url: expected isError=true when fetch fails, got isError=false body=%s", text)
	}

	respBatch := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 4, "fetch_batch",
		json.RawMessage(`{"urls":["https://down.example.com/a","https://down.example.com/b"]}`),
		http.Header{}, c, exp, deps, silent, nil,
	)
	if isErr, text := extractStdioResult(t, respBatch); !isErr {
		t.Fatalf("fetch_batch: expected isError=true when all fetches fail, got isError=false body=%s", text)
	}
}

func TestStdioFetchBatchPlainTextAndStandaloneFeedFormatting(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/robots.txt":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    r,
			}, nil
		case "/llms.txt":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader("# EdgeFetch\n")),
				Request:    r,
			}, nil
		case "/feed.xml":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/rss+xml; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader(`<?xml version="1.0"?><rss version="2.0"><channel><title>RFC Feed</title><item><title>RFC 9110</title><link>https://example.com/rfc9110</link></item></channel></rss>`)),
				Request:    r,
			}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
	})
	c, silent := stdioTestCrawler(rt)
	defer func() { _ = c.Close() }()
	deps := cliDeps{allow: allowAllTestURLs, getenv: func(string) string { return "" }}
	exp := otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil)

	respBatch := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 5, "fetch_batch",
		json.RawMessage(`{"urls":["https://docs.example.com/robots.txt","https://docs.example.com/llms.txt"],"includeBody":true}`),
		http.Header{}, c, exp, deps, silent, nil,
	)
	if isErr, text := extractStdioResult(t, respBatch); isErr {
		t.Fatalf("fetch_batch plain text failed unexpectedly: %s", text)
	}

	res := crawl.Result{
		URL:         "https://docs.example.com/feed.xml",
		FinalURL:    "https://docs.example.com/feed.xml",
		Status:      http.StatusOK,
		Outcome:     classify.OutcomeOK,
		ContentType: "application/rss+xml; charset=utf-8",
		Body:        `<?xml version="1.0"?><rss version="2.0"><channel><title>RFC Feed</title><item><title>RFC 9110</title><link>https://example.com/rfc9110</link></item></channel></rss>`,
	}
	formatStandaloneDataDoc(&res)
	if !strings.Contains(res.Markdown, "RFC 9110") {
		t.Fatalf("expected formatStandaloneDataDoc to render RSS markdown containing RFC 9110, got %q", res.Markdown)
	}
}
