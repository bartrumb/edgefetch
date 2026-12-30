package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func TestResolveDisableInteractJS(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if resolveDisableInteractJS(nil, nil) {
		t.Fatal("expected false for nil getenv and nil args")
	}
	if !resolveDisableInteractJS(env(map[string]string{"EDGEFETCH_DISABLE_INTERACT_JS": "1"}), nil) {
		t.Fatal("expected true for EDGEFETCH_DISABLE_INTERACT_JS=1")
	}
	if !resolveDisableInteractJS(env(map[string]string{"CRAWLER_DISABLE_INTERACT_JS": "true"}), nil) {
		t.Fatal("expected true for CRAWLER_DISABLE_INTERACT_JS=true")
	}
	if !resolveDisableInteractJS(env(nil), []string{"--disable-interact-js"}) {
		t.Fatal("expected true for --disable-interact-js")
	}
	if resolveDisableInteractJS(env(map[string]string{"EDGEFETCH_DISABLE_INTERACT_JS": "0", "CRAWLER_DISABLE_INTERACT_JS": "false"}), nil) {
		t.Fatal("expected false for explicit falsey env vars")
	}
}

func TestStdioFetchURLBatchReadArtifactAndMapParity(t *testing.T) {
	bigText := strings.Repeat("0123456789abcdef", 320) // 5120 bytes (> 3 KiB)
	var disallowedHits atomic.Int32
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hdr := http.Header{}
		switch r.URL.Host + r.URL.Path {
		case "docs.example.test/robots.txt":
			hdr.Set("Content-Type", "text/plain; charset=utf-8")
			return &http.Response{
				StatusCode: 200, Header: hdr, Request: r,
				Body: io.NopCloser(strings.NewReader(
					"User-agent: *\nDisallow: /private/\nAllow: /\n" +
						"Sitemap: https://evil.example.org/foreign.xml\n" +
						"Sitemap: https://docs.example.test/good-sitemap.xml # inline comment\n",
				)),
			}, nil
		case "docs.example.test/good-sitemap.xml":
			hdr.Set("Content-Type", "application/xml")
			return &http.Response{
				StatusCode: 200, Header: hdr, Request: r,
				Body: io.NopCloser(strings.NewReader(
					`<urlset><url><loc>https://docs.example.test/same-host</loc></url>` +
						`<url><loc>https://sub.docs.example.test/sub-host</loc></url>` +
						`<url><loc>https://external.example.org/outside</loc></url></urlset>`,
				)),
			}, nil
		case "docs.example.test/llms.txt":
			hdr.Set("Content-Type", "text/plain; charset=utf-8")
			return &http.Response{StatusCode: 404, Header: hdr, Request: r, Body: io.NopCloser(strings.NewReader("missing"))}, nil
		case "docs.example.test/sitemap.xml":
			hdr.Set("Content-Type", "application/xml")
			return &http.Response{StatusCode: 404, Header: hdr, Request: r, Body: io.NopCloser(strings.NewReader("missing"))}, nil
		case "docs.example.test/":
			hdr.Set("Content-Type", "text/html; charset=utf-8")
			return &http.Response{
				StatusCode: 200, Header: hdr, Request: r,
				Body: io.NopCloser(strings.NewReader(`<html><body><a href="https://docs.example.test/doc">doc</a><a href="https://external.example.org/link">ext</a></body></html>`)),
			}, nil
		case "docs.example.test/data.json":
			hdr.Set("Content-Type", "application/json")
			hdr.Set("ETag", `"etag-123"`)
			return &http.Response{
				StatusCode: 200, Header: hdr, Request: r,
				Body: io.NopCloser(strings.NewReader(`{"hello":"world"}`)),
			}, nil
		case "docs.example.test/big.txt":
			hdr.Set("Content-Type", "text/plain; charset=utf-8")
			return &http.Response{
				StatusCode: 200, Header: hdr, Request: r,
				Body: io.NopCloser(strings.NewReader(bigText)),
			}, nil
		case "docs.example.test/private/secret.txt":
			disallowedHits.Add(1)
			hdr.Set("Content-Type", "text/plain; charset=utf-8")
			return &http.Response{
				StatusCode: 200, Header: hdr, Request: r,
				Body: io.NopCloser(strings.NewReader("secret")),
			}, nil
		default:
			hdr.Set("Content-Type", "text/plain")
			return &http.Response{StatusCode: 404, Header: hdr, Request: r, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
	})

	allow := func(u *url.URL) error {
		if u.Scheme != "https" || u.Hostname() == "127.0.0.1" {
			return errBlockedForTest
		}
		return nil
	}
	silent := slog.New(slog.NewJSONHandler(io.Discard, nil))
	c := crawl.NewCrawler(rt, allow, "edgefetch-test/1.0", silent)
	defer func() { _ = c.Close() }()

	deps := cliDeps{allow: allow, getenv: func(string) string { return "" }}
	exp := otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil)
	store := newLocalArtifactStore(localArtifactMaxBytes)

	// 1. fetch_url auto-detects JSON kind, returns etag/outcome/via/durationMs.
	respJSON := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 1, "fetch_url",
		json.RawMessage(`{"url":"https://docs.example.test/data.json"}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, txt := extractStdioResult(t, respJSON)
	if isErr {
		t.Fatalf("fetch_url json failed: %s", txt)
	}
	var gotJSON map[string]any
	if err := json.Unmarshal([]byte(txt), &gotJSON); err != nil {
		t.Fatalf("decode fetch_url json: %v (%s)", err, txt)
	}
	if gotJSON["via"] != "local" || gotJSON["etag"] != `"etag-123"` {
		t.Fatalf("expected via=local and etag, got %+v", gotJSON)
	}
	if _, ok := gotJSON["durationMs"].(float64); !ok {
		t.Fatalf("expected numeric durationMs, got %+v", gotJSON)
	}
	results := gotJSON["results"].([]any)
	first := results[0].(map[string]any)
	if first["kind"] != "json" || first["outcome"] != "ok" {
		t.Fatalf("expected auto-detected kind=json outcome=ok, got %+v", first)
	}

	// 2. fetch_url error returns JSON {error, retryable}.
	respBad := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 2, "fetch_url",
		json.RawMessage(`{"url":"http://127.0.0.1/nope"}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, txt = extractStdioResult(t, respBad)
	if !isErr {
		t.Fatalf("expected isError=true for blocked URL, got %s", txt)
	}
	var badObj map[string]any
	if err := json.Unmarshal([]byte(txt), &badObj); err != nil {
		t.Fatalf("expected JSON error object, got %q (%v)", txt, err)
	}
	if badObj["error"] == nil || badObj["retryable"] != false {
		t.Fatalf("expected {error, retryable:false}, got %+v", badObj)
	}

	// 3. fetch_batch isolates per-item invalid URLs and respects maxChars/allowLarge (> 3 KiB cap).
	respBatch := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 3, "fetch_batch",
		json.RawMessage(`{"urls":["http://127.0.0.1/bad","https://docs.example.test/big.txt"],"includeBody":true,"maxChars":6000}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, txt = extractStdioResult(t, respBatch)
	if isErr {
		t.Fatalf("fetch_batch should isolate bad URL and succeed on valid URL, got error: %s", txt)
	}
	var batchObj map[string]any
	if err := json.Unmarshal([]byte(txt), &batchObj); err != nil {
		t.Fatalf("decode batch reply: %v (%s)", err, txt)
	}
	bResults := batchObj["results"].([]any)
	if len(bResults) != 2 {
		t.Fatalf("expected 2 batch results, got %d", len(bResults))
	}
	badItem := bResults[0].(map[string]any)
	goodItem := bResults[1].(map[string]any)
	if badItem["outcome"] != "blocked" {
		t.Fatalf("expected isolated blocked item at index 0, got %+v", badItem)
	}
	if goodItem["outcome"] != "ok" || len(goodItem["body"].(string)) != len(bigText) {
		t.Fatalf("expected full 5120-byte body without 3 KiB cap, got outcome=%v len=%d", goodItem["outcome"], len(goodItem["body"].(string)))
	}

	// 4. fetch_url refuses respectRobots:false by default with robots_required, and allows it only when host is in bypass allowlist.
	respRobots := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 4, "fetch_url",
		json.RawMessage(`{"url":"https://docs.example.test/private/secret.txt","respectRobots":false}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	if isErr, txt = extractStdioResult(t, respRobots); !isErr || disallowedHits.Load() != 0 || !strings.Contains(txt, `"robots_required"`) {
		t.Fatalf("expected respectRobots=false without allowlist to fail with robots_required, isErr=%v hits=%d body=%s", isErr, disallowedHits.Load(), txt)
	}
	c.SetRobotsBypassHosts([]string{"docs.example.test"})
	respRobotsAllowed := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 4, "fetch_url",
		json.RawMessage(`{"url":"https://docs.example.test/private/secret.txt","respectRobots":false}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	c.SetRobotsBypassHosts(nil)
	if isErr, txt = extractStdioResult(t, respRobotsAllowed); isErr || disallowedHits.Load() != 1 {
		t.Fatalf("expected respectRobots=false with host allowlist to fetch disallowed path, isErr=%v hits=%d body=%s", isErr, disallowedHits.Load(), txt)
	}

	// 5. read_artifact returns formatFallback=raw_no_derived_markdown, via, and durationMs.
	rawID := store.put("raw payload", false)
	respRead := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 5, "read_artifact",
		json.RawMessage(`{"artifactId":"`+rawID+`","format":"markdown"}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, txt = extractStdioResult(t, respRead)
	if isErr {
		t.Fatalf("read_artifact failed: %s", txt)
	}
	var readObj map[string]any
	if err := json.Unmarshal([]byte(txt), &readObj); err != nil {
		t.Fatalf("decode read_artifact: %v", err)
	}
	if readObj["format"] != "raw" || readObj["formatFallback"] != "raw_no_derived_markdown" || readObj["via"] != "local" {
		t.Fatalf("unexpected read_artifact metadata: %+v", readObj)
	}
	if _, ok := readObj["durationMs"].(float64); !ok {
		t.Fatalf("expected numeric durationMs in read_artifact, got %+v", readObj)
	}

	// 6. map strips # comments in robots.txt Sitemap, validates each Sitemap individually, and filters external links by default.
	respMap := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 6, "map",
		json.RawMessage(`{"url":"https://docs.example.test/"}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, txt = extractStdioResult(t, respMap)
	if isErr {
		t.Fatalf("map failed: %s", txt)
	}
	if !strings.Contains(txt, "https://docs.example.test/same-host") || !strings.Contains(txt, "https://sub.docs.example.test/sub-host") {
		t.Fatalf("expected map to include same-host and subdomain sitemap entries after comment stripping, got: %s", txt)
	}
	if strings.Contains(txt, "external.example.org") {
		t.Fatalf("expected map to exclude external links by default, got: %s", txt)
	}
	respMapExt := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 7, "map",
		json.RawMessage(`{"url":"https://docs.example.test/","includeExternal":true}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, txtExt := extractStdioResult(t, respMapExt)
	if isErr || !strings.Contains(txtExt, "https://external.example.org/outside") {
		t.Fatalf("expected includeExternal=true to keep external links, isErr=%v body=%s", isErr, txtExt)
	}
}

var errBlockedForTest = errString("blocked by test policy")

type errString string

func (e errString) Error() string { return string(e) }
