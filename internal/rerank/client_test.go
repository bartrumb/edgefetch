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

func TestSend(t *testing.T) {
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
	status, body, failure := Send(context.Background(), client, "key", req)
	order, _, err := ReadReply(req.N, status, body)
	if failure != "" || err != nil || order[0] != 1 || gotAuth != "Bearer key" || gotModel != "mongodb/rerank-2.5" {
		t.Fatalf("order=%v err=%v auth=%q model=%q", order, err, gotAuth, gotModel)
	}

	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer fail.Close()
	fc := fail.Client()
	fc.Transport = rewriteTo(fail.URL)
	if status, _, failure := Send(context.Background(), fc, "key", req); status != http.StatusBadGateway || failure != "" {
		t.Fatalf("status %d, failure %q", status, failure)
	}
	fail.Close()
	if _, _, failure := Send(context.Background(), fc, "key", req); failure != "request_failed" {
		t.Fatalf("failure = %q", failure)
	}
	gone, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if _, _, failure := Send(gone, fc, "key", req); failure != "timeout" {
		t.Fatalf("failure = %q", failure)
	}

	// Redirect responses must not be followed so Authorization is never forwarded to another origin.
	followed := false
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed = true
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", sink.URL+"/leak")
		w.WriteHeader(http.StatusFound)
	}))
	defer redir.Close()
	rc := redir.Client()
	rc.Transport = rewriteTo(redir.URL)
	if status, _, failure := Send(context.Background(), rc, "key", req); status != http.StatusFound || failure != "" || followed {
		t.Fatalf("redirect must not be followed: status=%d failure=%q followed=%v", status, failure, followed)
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
