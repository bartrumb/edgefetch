package hub

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestExtractReadsHostsTogetherAndAHostInOrder(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	var mu sync.Mutex
	open, most := map[string]int{}, 0
	h.deps.DispatchFetch = func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		u := call.Requests[0].URL
		host := hostOfURL(u)
		mu.Lock()
		if open[host]++; open[host] > 1 {
			t.Errorf("two pages of %s at once", host)
		}
		most = max(most, len(open))
		mu.Unlock()
		defer func() {
			mu.Lock()
			if open[host]--; open[host] == 0 {
				delete(open, host)
			}
			mu.Unlock()
		}()
		wait := 50 * time.Millisecond
		if host == "slow.example.com" {
			wait = time.Minute
		}
		res := crawl.Result{URL: u, FinalURL: u, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: "<html><body><main><h1>Widgets</h1><p>All about blue widgets and how to look after them.</p></main></body></html>"}
		if crawl.SleepCtx(ctx, wait) != nil {
			res = crawl.Result{URL: u, Outcome: classify.OutcomeError, Problem: ctx.Err().Error()}
		}
		return crawl.FetchReply{Results: []crawl.Result{res}}, "agent:test", 200, nil
	}
	started := time.Now()
	out, _, status := h.ExecuteExtract(context.Background(), map[string]any{
		"urls":  []any{"https://slow.example.com/", "https://a.example.com/1", "https://a.example.com/2", "https://a.example.com/3", "https://b.example.com/"},
		"query": "widgets", "renderMode": "off", "budgetMs": 2000, "maxPerHost": 2,
	}, http.Header{}, "owner")
	if status != http.StatusOK || time.Since(started) > 20*time.Second {
		t.Fatalf("%d after %s: %v", status, time.Since(started), out)
	}
	var read []string
	for _, r := range out["results"].([]map[string]any) {
		read = append(read, strField(r["url"]))
	}
	if len(read) != 3 || read[0] != "https://a.example.com/1" || read[1] != "https://a.example.com/2" || read[2] != "https://b.example.com/" {
		t.Errorf("read %v", read)
	}
	failed := out["failedResults"].([]map[string]any)
	if len(failed) != 2 || failed[0]["error"] != "not_fetched" || failed[1]["error"] != "host_fetch_cap" {
		t.Errorf("failed %v", failed)
	}
	if most < 2 {
		t.Error("the hosts were read one after another")
	}
}
