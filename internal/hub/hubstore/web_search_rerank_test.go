package hubstore

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openRouterRoundTripper answers openrouter.ai rerank calls with reply and forwards everything else unchanged.
type openRouterRoundTripper struct {
	reply  func(model string) (int, string)
	called int
}

func (rt *openRouterRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "openrouter.ai" {
		return http.DefaultTransport.RoundTrip(r)
	}
	rt.called++
	var body struct {
		Model string `json:"model"`
	}
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &body)
	status, text := rt.reply(body.Model)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(text)), Header: http.Header{}, Request: r}, nil
}

func TestExecuteWebSearchRerankReordersFusedHeadAndFallsBack(t *testing.T) {
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example.com/","title":"Overview","content":"general"},{"url":"https://b.example.com/","title":"Related","content":"nearby"},{"url":"https://c.example.com/","title":"Exact answer","content":"the precise answer"}]}`)
	}))
	defer searx.Close()
	run := func(rt *openRouterRoundTripper, model string) map[string]any {
		out, err := ExecuteWebSearch(context.Background(), SearchConfig{
			SearxngURL: searx.URL, OperatorClient: &http.Client{Transport: rt, Timeout: 5 * time.Second},
			OpenRouterAPIKey: "or-k", RerankModel: model,
		}, SearchParams{Query: "precise answer", Limit: 3, Sources: []string{"web"}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := func(out map[string]any) string { return out["results"].([]map[string]any)[0]["url"].(string) }

	good := &openRouterRoundTripper{reply: func(string) (int, string) {
		return 200, `{"results":[{"index":2,"relevance_score":0.97},{"index":0,"relevance_score":0.2},{"index":1,"relevance_score":0.1}]}`
	}}
	out := run(good, "cohere/rerank-5-fast")
	if first(out) != "https://c.example.com/" || good.called != 1 || out["rerank"].(map[string]any)["applied"] != true {
		t.Fatalf("expected the reranker's pick on top: %+v", out)
	}

	bad := &openRouterRoundTripper{reply: func(string) (int, string) { return 502, "upstream" }}
	out = run(bad, "cohere/rerank-5-fast")
	if first(out) != "https://a.example.com/" || out["rerank"].(map[string]any)["applied"] != false {
		t.Fatalf("a rerank failure must keep the fused order: %+v", out)
	}

	off := &openRouterRoundTripper{reply: func(string) (int, string) { return 200, "{}" }}
	out = run(off, "")
	if off.called != 0 || out["rerank"] != nil || first(out) != "https://a.example.com/" {
		t.Fatalf("no model configured must not rerank: %+v", out)
	}
}
