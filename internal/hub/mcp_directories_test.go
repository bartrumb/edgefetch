package hub

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func textResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestMCPRegistryReportsDirectoriesThatFail(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.env["GLAMA_API_KEY"] = " test-key "
	var mu sync.Mutex
	authorization := map[string]string{}
	rte.handler.pubCli = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		authorization[r.URL.Hostname()] = r.Header.Get("Authorization")
		mu.Unlock()
		switch r.URL.Hostname() {
		case "registry.modelcontextprotocol.io":
			return textResponse(r, http.StatusOK, `{"servers":[{"server":{"name":"io.example/docs","description":"Docs",
				"remotes":[{"type":"sse","url":"https://mcp.example.com/sse"},{"type":"sse","url":"https://hub.edgefetch.test/mcp"}]}}]}`), nil
		case "glama.ai":
			return textResponse(r, http.StatusForbidden, ""), nil
		case "registry.smithery.ai":
			return textResponse(r, http.StatusOK, strings.Repeat(" ", maxMCPDirectoryBytes+1)), nil
		case "api.pulsemcp.com":
			return textResponse(r, http.StatusNotFound, ""), nil
		}
		return textResponse(r, http.StatusOK, `<html><body><a href="/servers/pulse-docs">Pulse docs</a></body></html>`), nil
	})}

	rte.handler.deps.DispatchFetch = func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		if !call.Options.RobotsEnabled() {
			t.Errorf("PulseMCP HTML fallback must enforce robots.txt")
		}
		return crawl.FetchReply{Results: []crawl.Result{{
			ID:      call.Requests[0].ID,
			URL:     call.Requests[0].URL,
			Outcome: classify.OutcomeOK,
			Status:  http.StatusOK,
			Body:    `<html><body><a href="/servers/pulse-docs">Pulse docs</a></body></html>`,
		}}}, "local", http.StatusOK, nil
	}

	rec, body := doJSONReq(t, rte.handler, "GET", "/v1/mcp/registry?q=docs", nil, nil, nil)
	if rec.Code != http.StatusOK || body["count"] != 2.0 || body["partial"] != true {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	status := body["sourceStatus"].(map[string]any)
	if status["officialRegistry"] != "ok" || status["glama"] != "error" || status["smithery"] != "error" || status["pulsemcp"] != "ok" {
		t.Errorf("got %v", status)
	}
	warnings := rec.Body.String()
	for _, want := range []string{"HTTP 403 (GLAMA_API_KEY was rejected", "the reply exceeds 2097152 bytes"} {
		if !strings.Contains(warnings, want) {
			t.Errorf("want a warning about %q, got %v", want, body["warnings"])
		}
	}
	if strings.Contains(rec.Body.String(), "hub.edgefetch.test") {
		t.Error("the hub must not offer itself as a server")
	}
	for host, value := range authorization {
		if want := map[bool]string{true: "Bearer test-key"}[host == "glama.ai"]; value != want {
			t.Errorf("%s was sent Authorization %q, want %q", host, value, want)
		}
	}
}
