package hubstore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

func TestExecuteWebSearchServesRepeatsFromThePerProviderCache(t *testing.T) {
	resetSearchCacheForTests()
	var calls atomic.Int32
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example.com/","title":"A","content":"a"},{"url":"https://b.example.com/","title":"B","content":"b"},{"url":"https://c.example.com/","title":"C","content":"c"}]}`)
	}))
	defer searx.Close()
	cfg := SearchConfig{SearxngURL: searx.URL}
	run := func(q string) map[string]any {
		t.Helper()
		out, err := ExecuteWebSearch(context.Background(), cfg, SearchParams{Query: q, Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		return out.Body
	}
	first := run("What is a cache?")
	second := run("  what is a CACHE ")
	if calls.Load() != 1 {
		t.Fatalf("the repeat (same normalized query) must come from the cache; provider called %d times", calls.Load())
	}
	if first["class"] != websearch.ClassReference {
		t.Fatalf("class = %v", first["class"])
	}
	tr := second["trace"].([]websearch.TraceStep)
	if tr[0].Code != "hit" || !tr[1].Cached || tr[1].CostUSD != 0 {
		t.Fatalf("trace = %+v", tr)
	}
	if out, _ := ExecuteWebSearch(context.Background(), cfg, SearchParams{Payload: []byte(`{"query":"what is a cache","noCache":true}`)}); out.Body["trace"].([]websearch.TraceStep)[0].Code != "bypass" || calls.Load() != 2 {
		t.Fatalf("noCache bypasses the cache: %v", out.Body["trace"])
	}
	private, err := ExecuteWebSearch(context.Background(), cfg, SearchParams{Query: "what is a cache", Private: true})
	if err != nil || private.Body["trace"].([]websearch.TraceStep)[0].Code != "bypass" || calls.Load() != 3 {
		t.Fatalf("a private search must not read the shared cache: %v %v", private.Body["trace"], err)
	}
	if _, err := ExecuteWebSearch(context.Background(), cfg, SearchParams{Query: "what does a member ask?", Private: true}); err != nil {
		t.Fatal(err)
	}
	if out := run("what does a member ask?"); out["trace"].([]websearch.TraceStep)[0].Code != "miss" {
		t.Fatalf("a private search must not fill the shared cache: %v", out["trace"])
	}
}
