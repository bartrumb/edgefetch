package hub

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestPreFetchTwinsCarryRobotsPageURLAndStopOnPageRefusal(t *testing.T) {
	t.Run("ResolvePreFetchTwin sets RobotsPageURL and stops without fallback on robots_page refusal", func(t *testing.T) {
		var seen []crawl.Request
		fetch := func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
			req := call.Requests[0]
			seen = append(seen, req)
			return crawl.FetchReply{Results: []crawl.Result{{
				ID:           req.ID,
				URL:          req.URL,
				Outcome:      classify.OutcomeError,
				BlockedPhase: "robots_page",
				Problem:      "disallowed by /robots.txt: /ekansa/Open-Context-Data",
			}}}, "fake", nil
		}
		pageURL := "https://github.com/ekansa/Open-Context-Data"
		doc, ok := ResolvePreFetchTwin(context.Background(), pageURL, nil, fetch, nil)
		if ok || doc == nil {
			t.Fatalf("expected refusal doc with ok=false, got doc=%+v ok=%v", doc, ok)
		}
		if len(seen) != 1 {
			t.Fatalf("expected exactly 1 call (no fallback retry on robots_page), got %d: %+v", len(seen), seen)
		}
		if seen[0].RobotsPageURL != pageURL {
			t.Fatalf("expected RobotsPageURL=%q, got %q", pageURL, seen[0].RobotsPageURL)
		}
	})

	t.Run("gitHubAnswer blob and commit set RobotsPageURL and return final refusal with zero page fetches", func(t *testing.T) {
		cases := []string{
			"https://github.com/org/private-repo/blob/main/README.md",
			"https://github.com/org/private-repo/commit/1234567890abcdef",
		}
		for _, pageURL := range cases {
			var seen []crawl.Request
			h := NewRouteHandler(RouteDeps{
				AllowURL: func(*url.URL) error { return nil },
				DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
					seen = append(seen, call.Requests[0])
					return crawl.FetchReply{Results: []crawl.Result{{
						ID:            call.Requests[0].ID,
						URL:           call.Requests[0].URL,
						Outcome:       classify.OutcomeError,
						BlockedReason: "robots",
						BlockedPhase:  "robots_page",
						Problem:       "robots.txt disallowed " + pageURL,
					}}}, "fake", http.StatusOK, nil
				},
			})
			ans := h.executeScrapeAnswer(context.Background(), ScrapeRequest{URL: pageURL}, nil, "owner")
			if ans == nil || ans.status != http.StatusUnprocessableEntity || ans.body["ok"] != false {
				t.Fatalf("expected immediate 422 refusal on robots_page for %s, got %+v", pageURL, ans)
			}
			if len(seen) != 1 || seen[0].RobotsPageURL != pageURL {
				t.Fatalf("for %s expected exactly 1 twin request (zero page fallback fetches) with RobotsPageURL=%q, got %+v", pageURL, pageURL, seen)
			}
			if seen[0].URL == pageURL {
				t.Fatalf("expected zero direct page fetches for %s, got %+v", pageURL, seen)
			}
		}
	})

	t.Run("atsAnswer returns final refusal on robots_page and falls back to HTML on API-host-only robots refusal", func(t *testing.T) {
		pageURL := "https://boards.greenhouse.io/acme/jobs/12345"
		var seen []crawl.Request
		h := NewRouteHandler(RouteDeps{
			AllowURL: func(*url.URL) error { return nil },
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				seen = append(seen, call.Requests[0])
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:            call.Requests[0].ID,
					URL:           call.Requests[0].URL,
					Outcome:       classify.OutcomeError,
					BlockedReason: "robots",
					BlockedPhase:  "robots_page",
					Problem:       "robots.txt disallowed /acme/jobs/12345",
				}}}, "fake", http.StatusOK, nil
			},
		})
		ans := h.executeScrapeAnswer(context.Background(), ScrapeRequest{URL: pageURL}, nil, "owner")
		if ans == nil || ans.status != http.StatusUnprocessableEntity || ans.body["ok"] != false {
			t.Fatalf("expected final 422 refusal from atsAnswer on robots_page, got %+v", ans)
		}
		if len(seen) != 1 || seen[0].RobotsPageURL != pageURL {
			t.Fatalf("expected exactly 1 ATS request (zero page requests) with RobotsPageURL=%q, got %+v", pageURL, seen)
		}
		if !strings.Contains(seen[0].URL, "greenhouse.io") {
			t.Fatalf("unexpected ATS URL: %q", seen[0].URL)
		}

		// API-host-only robots.txt refusal (boards-api.greenhouse.io != boards.greenhouse.io and not robots_page)
		// must return nil from atsAnswer so the HTML page can still be read rather than returning goneATSAnswer.
		hAPIOnly := NewRouteHandler(RouteDeps{
			AllowURL: func(*url.URL) error { return nil },
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:            call.Requests[0].ID,
					URL:           call.Requests[0].URL,
					Status:        http.StatusNotFound,
					Outcome:       classify.OutcomeError,
					BlockedReason: "robots",
					Problem:       "robots.txt disallowed /v1/boards/acme/jobs/12345",
				}}}, "fake", http.StatusOK, nil
			},
		})
		if apiOnlyAns := hAPIOnly.atsAnswer(context.Background(), scrapeRun{u: pageURL, respectRobots: true, opts: scrapeOptions{onlyMain: true}, req: ScrapeRequest{}}); apiOnlyAns != nil {
			t.Fatalf("expected nil fallback on API-host-only robots refusal, got %+v", apiOnlyAns)
		}
	})

	t.Run("twinAnswer treats robots_page on adapter with fallbackFetchUrl as final refusal", func(t *testing.T) {
		pageURL := "https://www.npmjs.com/package/react"
		var seen []crawl.Request
		h := NewRouteHandler(RouteDeps{
			AllowURL: func(*url.URL) error { return nil },
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				req := call.Requests[0]
				seen = append(seen, req)
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:           req.ID,
					URL:          req.URL,
					Outcome:      classify.OutcomeError,
					BlockedPhase: "robots_page",
					Problem:      "disallowed by /robots.txt: /package/react",
				}}}, "fake", http.StatusOK, nil
			},
		})
		ans := h.twinAnswer(context.Background(), scrapeRun{u: pageURL, respectRobots: true, opts: scrapeOptions{onlyMain: true}, failed: &failedSource{}})
		if ans == nil {
			t.Fatal("expected final refusal scrapeAnswer from twinAnswer on robots_page, got nil")
		}
		if ans.status != http.StatusUnprocessableEntity || ans.body["ok"] != false {
			t.Fatalf("expected 422 ok=false refusal, got status=%d body=%+v", ans.status, ans.body)
		}
		if len(seen) != 1 {
			t.Fatalf("expected exactly 1 fetch (no fallbackFetchUrl retry on robots_page), got %d: %+v", len(seen), seen)
		}
	})
}
