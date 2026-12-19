//go:build !wasip1

package rerank

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRerankCallsEndpointAndFallsBackOnErrors(t *testing.T) {
	var gotAuth, gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var req map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		gotModel, _ = req["model"].(string)
		_, _ = w.Write([]byte(`{"results":[{"index":1,"relevance_score":0.9},{"index":0,"relevance_score":0.2}]}`))
	}))
	defer srv.Close()
	client := srv.Client()
	client.Transport = rewriteTo(srv.URL)

	cands := []Candidate{{Title: "a", URL: "https://a.test/"}, {Title: "b", URL: "https://b.test/"}}
	req := Decide(Asked{Option: json.RawMessage(`"mongodb/rerank-2.5"`), HasKey: true, Query: "q", Candidates: cands}).Request
	order, _, err := Rerank(context.Background(), client, "key", req)
	if err != nil || order[0] != 1 || gotAuth != "Bearer key" || gotModel != "mongodb/rerank-2.5" {
		t.Fatalf("order=%v err=%v auth=%q model=%q", order, err, gotAuth, gotModel)
	}

	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer fail.Close()
	fc := fail.Client()
	fc.Transport = rewriteTo(fail.URL)
	if _, _, err := Rerank(context.Background(), fc, "key", req); err == nil || err.Error() != "http_502" {
		t.Fatal("a non-200 reply must be an error so the caller keeps the fused order")
	}
}

type rewriteTransport struct{ target string }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u := *r.URL
	tu, _ := http.NewRequest(r.Method, rt.target, nil)
	u.Scheme, u.Host = tu.URL.Scheme, tu.URL.Host
	r2 := r.Clone(r.Context())
	r2.URL = &u
	return http.DefaultTransport.RoundTrip(r2)
}

func rewriteTo(target string) http.RoundTripper { return rewriteTransport{target: target} }
