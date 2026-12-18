package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// browserCheckPage is the proof-of-work page the classifier tests use.
var browserCheckPage = func() string {
	b, err := os.ReadFile("../classify/testdata/browser_check_meb_verify.html")
	if err != nil {
		panic(err)
	}
	return string(b)
}()

// A node older than the hub can return the challenge page as ok. The scrape answers with the challenge and neither the
// configured rendering service nor a second fetch is asked for the page.
func TestExecuteScrapeNeverRendersAChallengeFromAnOlderNode(t *testing.T) {
	spaCalls := 0
	spa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		spaCalls++
		_, _ = w.Write([]byte(`{"results":[{"markdown":"# Solved"}],"result":{"markdown":"# Solved"}}`))
	}))
	defer spa.Close()
	page, fetches := browserCheckPage, 0
	h := NewRouteHandler(RouteDeps{
		OperatorClient: spa.Client(),
		Getenv: func(k string) string {
			if k == "CRAWL4AI_API_URL" {
				return spa.URL
			}
			return ""
		},
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			fetches++
			return crawl.FetchReply{Results: []crawl.Result{{
				ID: call.Requests[0].ID, URL: call.Requests[0].URL, Kind: classify.KindScrape, Status: 200, Outcome: classify.OutcomeOK,
				ContentType: "text/html; charset=utf-8", Body: page,
			}}}, "agent:old-node", http.StatusOK, nil
		},
	})

	out, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://plain.example.org/page", SpaFallback: true}, http.Header{}, "")
	if status != http.StatusForbidden || out["ok"] != false || out["outcome"] != "challenge" || out["waf"] == nil {
		t.Fatalf("status=%d out=%+v, want a challenge", status, out)
	}
	if spaCalls != 0 || fetches != 1 {
		t.Fatalf("a challenge was retried: spaCalls=%d fetches=%d", spaCalls, fetches)
	}

	// A thin client-rendered page is not a challenge and still reaches the rendering service.
	page = `<html><head><title>App</title></head><body><div id="root"></div><script type="module" src="/assets/app.js"></script></body></html>`
	_, _, _ = h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://plain.example.org/app", SpaFallback: true}, http.Header{}, "")
	if spaCalls != 1 {
		t.Fatalf("thin page: spaCalls=%d, want 1", spaCalls)
	}
}

func TestResolvePreFetchTwinStopsOnASameHostChallenge(t *testing.T) {
	var asked []string
	fetch := func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		asked = append(asked, call.Requests[0].URL)
		return crawl.FetchReply{Results: []crawl.Result{{Status: 200, Outcome: classify.OutcomeOK, Body: browserCheckPage, ContentType: "text/html"}}}, "agent:old-node", nil
	}
	// Wikipedia's summary endpoint is on the article's host, so its challenge ends the scrape.
	doc, ok := ResolvePreFetchTwin(context.Background(), "https://en.wikipedia.org/wiki/Go_(programming_language)", nil, fetch, nil)
	if ok || doc == nil || doc.Result.Outcome != classify.OutcomeChallenge {
		t.Fatalf("same host: doc=%+v ok=%v, want a final challenge", doc, ok)
	}
	// The npm registry is another host; its challenge says nothing about www.npmjs.com.
	if doc, ok = ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", nil, fetch, nil); ok || doc == nil || !doc.SourceFailed {
		t.Fatalf("other host: doc=%+v ok=%v, want a failure that is not final", doc, ok)
	}
	if len(asked) == 0 || !strings.Contains(asked[0], "en.wikipedia.org") {
		t.Fatalf("asked = %v", asked)
	}
}

func TestReplyMayMoveOnNeverFollowsAChallenge(t *testing.T) {
	res := func(outs ...classify.Outcome) crawl.FetchReply {
		rep := crawl.FetchReply{}
		for _, o := range outs {
			rep.Results = append(rep.Results, crawl.Result{Outcome: o})
		}
		return rep
	}
	for _, tc := range []struct {
		rep  crawl.FetchReply
		want bool
	}{
		{res(classify.OutcomeChallenge), false},
		{res(classify.OutcomeChallenge, classify.OutcomeNotTried), false},
		{res(classify.OutcomeRateLimited, classify.OutcomeChallenge), false},
		{res(classify.OutcomeStop), true},
		{res(classify.OutcomeRateLimited), true},
		{res(classify.OutcomeOK, classify.OutcomeNotTried), true},
		{res(classify.OutcomeOK), false},
	} {
		if got := replyMayMoveOn(tc.rep); got != tc.want {
			t.Errorf("replyMayMoveOn(%+v) = %v, want %v", tc.rep, got, tc.want)
		}
	}
}
