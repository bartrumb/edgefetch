package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestLocalHubRelayServesAPIThroughInProcessGoHub(t *testing.T) {
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(http.DefaultTransport, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, allow, log)

	res := relay(context.Background(), agent.RelayRequest{Method: "GET", Path: "/openapi.json", Headers: map[string]string{"accept": "application/json"}})
	body, _ := base64.StdEncoding.DecodeString(res.BodyB64)
	if res.Status != http.StatusOK || !strings.Contains(string(body), `"openapi"`) {
		t.Fatalf("GET /openapi.json via relay: status %d body %.200s", res.Status, body)
	}

	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	res = relay(context.Background(), agent.RelayRequest{
		Method:  "POST",
		Path:    "/mcp",
		Headers: map[string]string{"content-type": "application/json", "accept": "application/json, text/event-stream"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(rpc)),
	})
	body, _ = base64.StdEncoding.DecodeString(res.BodyB64)
	if res.Status != http.StatusOK {
		t.Fatalf("MCP tools/list via relay: status %d body %.300s", res.Status, body)
	}
	text := string(body)
	if i := strings.Index(text, "{"); i > 0 { // tolerate an SSE "data:" frame
		text = text[i:]
	}
	text = strings.TrimSpace(strings.SplitN(text, "\n\n", 2)[0])
	var out struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Result.Tools) == 0 {
		t.Fatalf("MCP tools/list via relay returned no tools (err=%v): %.300s", err, body)
	}
	if res.Headers["set-cookie"] != "" || res.Headers["www-authenticate"] != "" {
		t.Fatalf("response headers not filtered: %v", res.Headers)
	}
}
