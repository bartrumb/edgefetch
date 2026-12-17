package hub

import (
	"context"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// An unknown Bosch error code: the endpoint's 404 is the answer, so the page (a menu without the code) is never fetched.
// A 404 without the manifest's notFoundText can mean that the endpoint moved, so the page is still read.
func TestTwinNotFoundAnswerIsFinal(t *testing.T) {
	const page = "https://help.bosch-ebike.com/en/help-center/error/FFFFFE"
	for _, tc := range []struct {
		name, body string
		final      bool
	}{
		{"unknown code", `{"internalcode":4040,"message":"Error Code not found","statusCode":404}`, true},
		{"endpoint gone", `{"message":"no route matched"}`, false},
	} {
		var asked []string
		fetch := func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			u := call.Requests[0].URL
			asked = append(asked, u)
			if u == page {
				return crawl.FetchReply{Results: []crawl.Result{{URL: u, FinalURL: u, Status: http.StatusOK, Outcome: classify.OutcomeOK,
					ContentType: "text/html", Body: "<html><head><title>Help</title></head><body><main><h1>Help</h1><p>Some help text for riders.</p></main></body></html>"}}}, "agent:n", http.StatusOK, nil
			}
			return crawl.FetchReply{Results: []crawl.Result{{URL: u, FinalURL: u, Status: http.StatusNotFound, Outcome: classify.OutcomeNotFound,
				ContentType: "application/json", Body: tc.body}}}, "agent:n", http.StatusOK, nil
		}
		h := NewRouteHandler(RouteDeps{DispatchFetch: fetch})
		out, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: page}, http.Header{}, "")
		pageAsked := false
		for _, u := range asked {
			pageAsked = pageAsked || u == page
		}
		if pageAsked == tc.final {
			t.Fatalf("%s: asked=%v", tc.name, asked)
		}
		if tc.final && (status != http.StatusUnprocessableEntity || out["ok"] != false || out["outcome"] != "not_found") {
			t.Fatalf("%s: status=%d out=%v", tc.name, status, out)
		}
	}
}

// NEOGOV answers an unknown agency with a short 200 error document instead of a 404. It is the same final answer: the
// careers page (which redirects to the site's home page) is never read and returned as if it were the agency's jobs.
func TestTwinNotFoundAnswerIn200ErrorDocument(t *testing.T) {
	const page = "https://www.schooljobs.com/careers/lausd"
	const errDoc = "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n<Error>Invalid agency or RSS feed not enabled, please specify a valid agency key.</Error>"
	var asked []string
	fetch := func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		u := call.Requests[0].URL
		asked = append(asked, u)
		if u == page {
			return crawl.FetchReply{Results: []crawl.Result{{URL: u, FinalURL: "https://www.governmentjobs.com/", Status: http.StatusOK, Outcome: classify.OutcomeOK,
				ContentType: "text/html", Body: "<html><head><title>GovernmentJobs</title></head><body><main><h1>Find Your Career</h1></main></body></html>"}}}, "agent:n", http.StatusOK, nil
		}
		return crawl.FetchReply{Results: []crawl.Result{{URL: u, FinalURL: u, Status: http.StatusOK, Outcome: classify.OutcomeOK,
			ContentType: "text/xml", Body: errDoc}}}, "agent:n", http.StatusOK, nil
	}
	h := NewRouteHandler(RouteDeps{DispatchFetch: fetch})
	out, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: page}, http.Header{}, "")
	for _, u := range asked {
		if u == page {
			t.Fatalf("the careers page must not be read: asked=%v", asked)
		}
	}
	if status != http.StatusUnprocessableEntity || out["ok"] != false || out["outcome"] != "not_found" {
		t.Fatalf("status=%d out=%v", status, out)
	}
}
