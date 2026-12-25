package hubstore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/rerank"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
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

func hasRerank(out map[string]any) bool { _, ok := out["rerank"]; return ok }

func TestExecuteWebSearchRerankReordersFusedHeadAndFallsBack(t *testing.T) {
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example.com/","title":"Overview","content":"general"},{"url":"https://b.example.com/","title":"Related","content":"nearby"},{"url":"https://c.example.com/","title":"Exact answer","content":"the precise answer"}]}`)
	}))
	defer searx.Close()
	run := func(rt *openRouterRoundTripper, model string, option ...string) map[string]any {
		var opt json.RawMessage
		if len(option) > 0 {
			opt = json.RawMessage(option[0])
		}
		out, err := ExecuteWebSearch(context.Background(), SearchConfig{
			SearxngURL: searx.URL, OperatorClient: &http.Client{Transport: rt, Timeout: 5 * time.Second},
			OpenRouterAPIKey: "or-k", RerankModel: model,
		}, SearchParams{Query: "precise answer", Limit: 3, Sources: []string{"web"}, Rerank: opt})
		if err != nil {
			t.Fatal(err)
		}
		return out.Body
	}
	first := func(out map[string]any) string { return out["results"].([]websearch.Result)[0].URL }

	good := &openRouterRoundTripper{reply: func(string) (int, string) {
		return 200, `{"results":[{"index":2,"relevance_score":0.97},{"index":0,"relevance_score":0.2},{"index":1,"relevance_score":0.1}]}`
	}}
	out := run(good, "cohere/rerank-5-fast")
	if first(out) != "https://c.example.com/" || good.called != 1 || out["rerank"].(*rerank.Info).Applied != true {
		t.Fatalf("expected the reranker's pick on top: %+v", out)
	}

	bad := &openRouterRoundTripper{reply: func(string) (int, string) { return 502, "upstream" }}
	badRes, badErr := ExecuteWebSearch(context.Background(), SearchConfig{
		SearxngURL: searx.URL, OperatorClient: &http.Client{Transport: bad, Timeout: 5 * time.Second},
		OpenRouterAPIKey: "or-k", RerankModel: "cohere/rerank-5-fast",
	}, SearchParams{Query: "precise answer fallback", Limit: 3, Sources: []string{"web"}})
	if badErr != nil {
		t.Fatal(badErr)
	}
	out = badRes.Body
	if first(out) != "https://a.example.com/" || out["rerank"].(*rerank.Info).Applied != false {
		t.Fatalf("a rerank failure must keep the fused order: %+v", out)
	}

	off := &openRouterRoundTripper{reply: func(string) (int, string) { return 200, "{}" }}
	out = run(off, "")
	if off.called != 0 || hasRerank(out) || first(out) != "https://a.example.com/" {
		t.Fatalf("no model configured must not rerank: %+v", out)
	}

	// Per-request option: the string "false" (as some MCP clients send it) overrides the operator default, and a
	// named model reranks even when the operator set none.
	optOut := &openRouterRoundTripper{reply: good.reply}
	out = run(optOut, "cohere/rerank-5-fast", `"false"`)
	if optOut.called != 0 || hasRerank(out) {
		t.Fatalf(`rerank "false" must skip the call: %+v`, out)
	}
	optIn := &openRouterRoundTripper{reply: good.reply}
	out = run(optIn, "", `"mongodb/rerank-2.5"`)
	if optIn.called != 1 || first(out) != "https://c.example.com/" || out["rerank"].(*rerank.Info).Model != "mongodb/rerank-2.5" {
		t.Fatalf("a named per-request model must rerank: %+v", out)
	}
}

func TestExecuteWebSearchPreservesProviderFailureReply(t *testing.T) {
	t.Cleanup(func() { providerHealth = websearch.Health{} })

	failingSearx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream error", http.StatusInternalServerError)
	}))
	defer failingSearx.Close()

	reply, err := ExecuteWebSearch(context.Background(), SearchConfig{
		SearxngURL:     failingSearx.URL,
		OperatorClient: &http.Client{Timeout: 5 * time.Second},
	}, SearchParams{Query: "provider failure", Limit: 3, Sources: []string{"web"}})
	if err != nil {
		t.Fatalf("configured provider failure must return reply, not error: %v", err)
	}
	if reply.Status != http.StatusBadGateway || reply.Body["ok"] != false || reply.Body["error"] != "search_providers_failed" {
		t.Fatalf("reply = status %d body %+v, want 502 ok=false search_providers_failed", reply.Status, reply.Body)
	}
	if errs, _ := reply.Body["providerErrors"].([]websearch.ProviderError); len(errs) == 0 {
		t.Fatalf("expected providerErrors preserved in %+v", reply.Body)
	}

	if _, err := ExecuteWebSearch(context.Background(), SearchConfig{}, SearchParams{Query: "unconfigured", Limit: 3}); !errors.Is(err, ErrSearchNotConfigured) {
		t.Fatalf("unconfigured search err = %v, want ErrSearchNotConfigured", err)
	}
}

func TestAskProviderWithSecretDoesNotFollowRedirects(t *testing.T) {
	followed := false
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed = true
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()

	var seenKey string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenKey = r.Header.Get("X-API-KEY")
		w.Header().Set("Location", sink.URL+"/target")
		w.WriteHeader(http.StatusFound)
	}))
	defer provider.Close()

	cfg := SearchConfig{SerperAPIKey: "serper-test-key"}
	out := cfg.askProvider(context.Background(), provider.Client(), &websearch.ProviderCall{
		Provider:     "serper",
		Method:       http.MethodPost,
		URL:          provider.URL,
		SecretEnv:    "SERPER_API_KEY",
		SecretHeader: "X-API-KEY",
		TimeoutMs:    5000,
	})
	if out.Status != http.StatusFound || followed || seenKey != "serper-test-key" {
		t.Fatalf("expected 302 without redirect follow: status=%d followed=%v seenKey=%q", out.Status, followed, seenKey)
	}
}
