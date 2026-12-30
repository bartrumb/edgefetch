package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func TestStdioScrapeAndReadArtifactMarkdownPagingClosesFencesAndTracksOffsets(t *testing.T) {
	codeLines := strings.Repeat("fmt.Println(\"héllo — world\")\n", 12)
	htmlDoc := "<html><head><title>Fence Doc</title></head><body><main><article><h1>Fence Doc</h1><pre><code>" +
		codeLines +
		"</code></pre><p>Tail paragraph after code block.</p></article></main></body></html>"

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/robots.txt":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    r,
			}, nil
		case "/fence":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader(htmlDoc)),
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
	store := newLocalArtifactStore(localArtifactMaxBytes)

	resp := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 1, "scrape",
		json.RawMessage(`{"url":"https://docs.example.test/fence","maxChars":120}`),
		http.Header{}, c, exp, deps, silent, store,
	)
	isErr, text := extractStdioResult(t, resp)
	if isErr {
		t.Fatalf("scrape failed: %s", text)
	}
	var scraped map[string]any
	if err := json.Unmarshal([]byte(text), &scraped); err != nil {
		t.Fatalf("unmarshal scrape: %v", err)
	}
	if scraped["truncated"] != true {
		t.Fatalf("expected truncated=true, got %+v", scraped)
	}
	md1, _ := scraped["markdown"].(string)
	if strings.Count(md1, "```")%2 != 0 {
		t.Fatalf("expected balanced code fences on truncated scrape page, got:\n%s", md1)
	}
	artID, _ := scraped["markdownArtifactId"].(string)
	nextOffF, ok := scraped["nextOffset"].(float64)
	if artID == "" || !ok || nextOffF <= 0 {
		t.Fatalf("expected markdownArtifactId and positive nextOffset, got id=%q next=%v", artID, scraped["nextOffset"])
	}
	// nextOffset must reflect source byte offset, not fence-augmented len(md1) when they differ.
	ent, found := store.get(artID)
	if !found {
		t.Fatalf("artifact %q missing from store", artID)
	}
	if int(nextOffF) >= len(ent.content) {
		t.Fatalf("nextOffset=%d should be < total=%d", int(nextOffF), len(ent.content))
	}

	// Page through read_artifact in markdown mode and ensure every slice has balanced fences and reaches the tail.
	var sawTail bool
	off := int(nextOffF)
	for step := 0; step < 20; step++ {
		args, _ := json.Marshal(map[string]any{"artifactId": artID, "offset": off, "limit": 120})
		pgResp := executeMCPStdioToolCallWithArtifacts(context.Background(), step+2, "read_artifact", args, http.Header{}, c, exp, deps, silent, store)
		pgErr, pgText := extractStdioResult(t, pgResp)
		if pgErr {
			t.Fatalf("read_artifact step %d failed: %s", step, pgText)
		}
		var pg map[string]any
		if err := json.Unmarshal([]byte(pgText), &pg); err != nil {
			t.Fatalf("unmarshal read_artifact: %v", err)
		}
		sliceText, _ := pg["text"].(string)
		if strings.Count(sliceText, "```")%2 != 0 {
			t.Fatalf("step %d: unbalanced code fences in read_artifact markdown slice:\n%s", step, sliceText)
		}
		if strings.Contains(sliceText, "Tail paragraph after code block.") {
			sawTail = true
		}
		if pg["hasMore"] != true {
			break
		}
		nextF, ok := pg["nextOffset"].(float64)
		if !ok || int(nextF) <= off {
			t.Fatalf("step %d: non-advancing nextOffset=%v from off=%d", step, pg["nextOffset"], off)
		}
		off = int(nextF)
	}
	if !sawTail {
		t.Fatal("expected read_artifact pagination to reach trailing paragraph")
	}
}

func TestStdioFetchBatchAllRefusedAndUnknownToolAndApplyChanges(t *testing.T) {
	allow := func(u *url.URL) error {
		if u.Scheme != "https" || u.Hostname() == "127.0.0.1" {
			return errBlockedForTest
		}
		return nil
	}
	silent := slog.New(slog.NewJSONHandler(io.Discard, nil))
	c := crawl.NewCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("refused URL should not be fetched: %s", r.URL)
		return nil, nil
	}), allow, "edgefetch-test/1.0", silent)
	defer func() { _ = c.Close() }()
	deps := cliDeps{allow: allow, getenv: func(string) string { return "" }}
	exp := otel.NewExporterFromEnv(func(string) string { return "" }, "test", "test", nil)

	// 100%-refused fetch_batch must set isError=true and uniform failed JSON envelope.
	respBatch := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 10, "fetch_batch",
		json.RawMessage(`{"urls":["http://127.0.0.1/a","http://127.0.0.1/b"]}`),
		http.Header{}, c, exp, deps, silent, nil,
	)
	isErr, text := extractStdioResult(t, respBatch)
	if !isErr {
		t.Fatalf("expected isError=true for 100%%-refused fetch_batch, got false: %s", text)
	}
	var batchBody map[string]any
	if err := json.Unmarshal([]byte(text), &batchBody); err != nil {
		t.Fatalf("expected JSON body for refused fetch_batch, got %q: %v", text, err)
	}
	if batchBody["ok"] != false || batchBody["error"] != "all_fetches_refused" || batchBody["retryable"] != false {
		t.Fatalf("unexpected refused batch envelope: %+v", batchBody)
	}

	// Unknown tool must return JSON-RPC -32602 with available tool names hint.
	respUnknown := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 11, "not_a_tool",
		json.RawMessage(`{}`),
		http.Header{}, c, exp, deps, silent, nil,
	)
	errObj, ok := respUnknown["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected JSON-RPC error object, got %+v", respUnknown)
	}
	if errObj["code"] != -32602 {
		t.Fatalf("expected JSON-RPC code -32602 for unknown tool, got %v", errObj["code"])
	}
	if msg, _ := errObj["message"].(string); !strings.Contains(msg, "not_a_tool") || !strings.Contains(msg, "scrape") || !strings.Contains(msg, "fetch_batch") {
		t.Fatalf("expected unknown tool hint naming available tools, got %q", msg)
	}

	// applyStdioFetchChanges handles float64 nextOffset, UTF-8 boundaries, and sets truncation flags.
	if got := truncateUTF8Bytes("hello", 0); got != "" {
		t.Fatalf("truncateUTF8Bytes(hello, 0) = %q, want empty string", got)
	}
	resMap := map[string]any{
		"body": "abcédef",
		"nextCall": map[string]any{
			"tool":      "read_artifact",
			"arguments": map[string]any{"artifactId": "a1", "offset": 4},
		},
	}
	applyStdioFetchChanges(resMap, map[string]any{"nextOffset": float64(4)}, 0)
	if resMap["body"] != "abc" || resMap["nextOffset"] != 3 {
		t.Fatalf("expected UTF-8 aligned cut at 3 bytes, got body=%q nextOffset=%v", resMap["body"], resMap["nextOffset"])
	}
	if resMap["truncated"] != true || resMap["bodyPreviewTruncated"] != true || resMap["hasMore"] != true {
		t.Fatalf("expected truncation flags set on cut body, got %+v", resMap)
	}
	ncArgs := resMap["nextCall"].(map[string]any)["arguments"].(map[string]any)
	if ncArgs["offset"] != 3 {
		t.Fatalf("expected nextCall offset updated to 3, got %v", ncArgs["offset"])
	}
}

func TestStandaloneAdapterUnavailableAndOfficialAPITooLarge(t *testing.T) {
	// applyStandaloneAdapterUnavailable marks empty fallback pages as adapter_unavailable.
	res := crawl.Result{
		URL:     "https://crates.io/crates/itoa",
		Status:  http.StatusOK,
		Outcome: classify.OutcomeOK,
	}
	applyStandaloneAdapterUnavailable(&res, &hub.PreFetchTwinDoc{
		AdapterID:    "crates-io",
		SourceFailed: true,
		Result:       crawl.Result{Outcome: classify.OutcomeError, Status: http.StatusServiceUnavailable},
	})
	if res.Outcome != classify.Outcome("adapter_unavailable") || res.ExtractorID != "crates-io" || !strings.Contains(res.Problem, "adapter_unavailable") {
		t.Fatalf("expected adapter_unavailable on empty fallback page, got %+v", res)
	}

	// Non-empty fallback page must NOT be overwritten with adapter_unavailable.
	resWithText := crawl.Result{
		URL:      "https://crates.io/crates/itoa",
		Status:   http.StatusOK,
		Outcome:  classify.OutcomeOK,
		Markdown: "# itoa\nFast integer conversion",
	}
	applyStandaloneAdapterUnavailable(&resWithText, &hub.PreFetchTwinDoc{
		AdapterID:    "crates-io",
		SourceFailed: true,
		Result:       crawl.Result{Outcome: classify.OutcomeError},
	})
	if resWithText.Outcome != classify.OutcomeOK {
		t.Fatalf("expected non-empty fallback to stay OutcomeOK, got %+v", resWithText)
	}

	// officialAPIResults records OutcomeTooLarge when Truncated=true.
	got := officialAPIResults([]agent.RelayOfficialAPI{
		{URL: "https://api.example.com/big", Status: http.StatusOK, Body: `{"a":1`, Truncated: true},
		{URL: "https://api.example.com/ok", Status: http.StatusOK, Body: `{"a":1}`, Truncated: false},
	})
	if got["https://api.example.com/big"].Outcome != classify.OutcomeTooLarge {
		t.Fatalf("expected OutcomeTooLarge for truncated official API reply, got %s", got["https://api.example.com/big"].Outcome)
	}
	if got["https://api.example.com/ok"].Outcome != classify.OutcomeOK {
		t.Fatalf("expected OutcomeOK for untruncated official API reply, got %s", got["https://api.example.com/ok"].Outcome)
	}
}

func TestFailureHintRobotsUnreachableAndDoctorPreferredMissingAndSpacedFlags(t *testing.T) {
	// 429 robots_unreachable surfaces rate-limit suggestion while preserving plain wording.
	hint429 := failureHint(crawl.Result{
		URL:     "https://shop.example.com/products/widget",
		Outcome: classify.OutcomeStop,
		Problem: "robots_unreachable: /robots.txt returned HTTP 429 (disallow assumed per RFC 9309)",
	}, false)
	if !strings.Contains(hint429, "could not be read") || !strings.Contains(hint429, "rate-limited (429)") {
		t.Fatalf("expected 429 robots_unreachable suggestion, got %q", hint429)
	}

	// runDoctor reports PreferredMissing even when no browser at all is installed.
	tmpDir := t.TempDir()
	t.Setenv("PATH", tmpDir)
	t.Setenv("EDGEFETCH_CHROME_BIN", "")
	t.Setenv("EDGEFETCH_BROWSER", "brave")
	var docOut, docErr bytes.Buffer
	rc := runDoctor([]string{"--json"}, &docOut, &docErr, cliDeps{getenv: func(string) string { return "" }})
	if rc != 0 {
		t.Fatalf("runDoctor failed: rc=%d stderr=%s", rc, docErr.String())
	}
	if !strings.Contains(docOut.String(), "chosen browser brave is not installed") {
		t.Fatalf("expected runDoctor to report PreferredMissing when no browser installed, got:\n%s", docOut.String())
	}

	// Space-separated --flag value works in runInstallMCPWithDeps and runInstallService.
	var mcpOut, mcpErr bytes.Buffer
	rc = runInstallMCPWithDeps([]string{"--agent", "cursor", "--exe", "/opt/edgefetch", "--dry-run"}, strings.NewReader(""), &mcpOut, &mcpErr, cliDeps{getenv: func(string) string { return "" }})
	if rc != 0 || !strings.Contains(mcpOut.String(), "/opt/edgefetch") || !strings.Contains(mcpOut.String(), "Cursor") {
		t.Fatalf("runInstallMCPWithDeps space-separated flags failed: rc=%d out=%q err=%q", rc, mcpOut.String(), mcpErr.String())
	}
	var svcOut, svcErr bytes.Buffer
	rc = runInstallService([]string{"--os", "linux", "--port", "9876", "--exe", "/opt/edgefetch", "--dry-run"}, &svcOut, &svcErr)
	if rc != 0 || !strings.Contains(svcOut.String(), "--port=9876") || !strings.Contains(svcOut.String(), "/opt/edgefetch") {
		t.Fatalf("runInstallService space-separated flags failed: rc=%d out=%q err=%q", rc, svcOut.String(), svcErr.String())
	}
}
