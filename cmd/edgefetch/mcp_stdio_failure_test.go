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
	"testing"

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
	resp := executeMCPStdioToolCall(
		context.Background(), 1, "map",
		json.RawMessage(`{"url":"https://unreachable.example.com"}`),
		http.Header{}, c, otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil), deps, silent,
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
	resp := executeMCPStdioToolCall(
		context.Background(), 2, "doctor",
		json.RawMessage(`{}`),
		http.Header{}, c, otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil), deps, silent,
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

	respOne := executeMCPStdioToolCall(
		context.Background(), 3, "fetch_url",
		json.RawMessage(`{"url":"https://down.example.com/a"}`),
		http.Header{}, c, exp, deps, silent,
	)
	if isErr, text := extractStdioResult(t, respOne); !isErr {
		t.Fatalf("fetch_url: expected isError=true when fetch fails, got isError=false body=%s", text)
	}

	respBatch := executeMCPStdioToolCall(
		context.Background(), 4, "fetch_batch",
		json.RawMessage(`{"urls":["https://down.example.com/a","https://down.example.com/b"]}`),
		http.Header{}, c, exp, deps, silent,
	)
	if isErr, text := extractStdioResult(t, respBatch); !isErr {
		t.Fatalf("fetch_batch: expected isError=true when all fetches fail, got isError=false body=%s", text)
	}
}
