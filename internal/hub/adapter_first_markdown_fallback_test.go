package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

const hubTestBBBURL = "https://www.bbb.org/us/md/linthicum-heights/profile/property-management/american-community-management-inc-0011-10073"

const hubTestBBBHTML = `<!doctype html><html><head>
<title>American Community Management, Inc. | BBB Business Profile | Better Business Bureau</title>
<link rel="alternate" type="text/markdown" href="/us/md/linthicum-heights/profile/property-management/american-community-management-inc-0011-10073.md">
<script type="application/ld+json">{"@context":"https://schema.org","@type":"LocalBusiness","name":"American Community Management, Inc.","telephone":"(410) 555-0199","address":{"@type":"PostalAddress","streetAddress":"800 N Hammonds Ferry Rd","addressLocality":"Linthicum Heights","addressRegion":"MD","postalCode":"21090"}}</script>
</head><body><main>
<h1>American Community Management, Inc.</h1>
<div data-testid="bbb-rating">A+</div>
<p>BBB Accredited Business since 1995. Years in Business: 31.</p>
</main></body></html>`

func TestHubSiteAdapterBeatsCompanionAlternateAndHandlesOlderNodeOriginMarkdown(t *testing.T) {
	t.Run("site adapter output is not displaced by companion markdown alternate", func(t *testing.T) {
		var dispatchCount atomic.Int32
		rh := NewRouteHandler(RouteDeps{
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				dispatchCount.Add(1)
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:                   call.Requests[0].ID,
					URL:                  hubTestBBBURL,
					FinalURL:             hubTestBBBURL,
					Status:               200,
					Outcome:              classify.OutcomeOK,
					ContentType:          "text/html; charset=utf-8",
					Body:                 hubTestBBBHTML,
					BodyEncoding:         "utf-8",
					HTMLAdapterAttempted: true,
				}}}, "agent:modern", 200, nil
			},
		})
		body, _ := json.Marshal(map[string]any{"url": hubTestBBBURL, "maxAgeMs": 0})
		req := httptest.NewRequest(http.MethodPost, "/v1/scrape", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		rh.HandleScrape(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if dispatchCount.Load() != 1 {
			t.Fatalf("expected 1 dispatch (no companion .md fetch when site adapter succeeded), got %d", dispatchCount.Load())
		}
		if out["extractorId"] != "bbb" {
			t.Fatalf("expected extractorId=bbb, got %v", out["extractorId"])
		}
		if out["sourceUsed"] != "origin_html" {
			t.Fatalf("expected sourceUsed=origin_html, got %v", out["sourceUsed"])
		}
	})

	t.Run("older node returning origin-markdown triggers one HTML fetch and upgrades to bbb adapter", func(t *testing.T) {
		var calls []crawl.Request
		rh := NewRouteHandler(RouteDeps{
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				req := call.Requests[0]
				calls = append(calls, req)
				if req.Accept == classify.DefaultHTMLFirstAccept {
					return crawl.FetchReply{Results: []crawl.Result{{
						ID:           req.ID,
						URL:          hubTestBBBURL,
						FinalURL:     hubTestBBBURL,
						Status:       200,
						Outcome:      classify.OutcomeOK,
						ContentType:  "text/html; charset=utf-8",
						Body:         hubTestBBBHTML,
						BodyEncoding: "utf-8",
					}}}, "agent:legacy-2919", 200, nil
				}
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:            req.ID,
					URL:           hubTestBBBURL,
					FinalURL:      hubTestBBBURL,
					Status:        200,
					Outcome:       classify.OutcomeOK,
					ContentType:   "text/markdown; charset=utf-8",
					ContentSource: "origin-markdown",
					Markdown:      "## Cookies on BBB.org\n\nWe use cookies.",
					Body:          "## Cookies on BBB.org\n\nWe use cookies.",
					BodyEncoding:  "utf-8",
				}}}, "agent:legacy-2919", 200, nil
			},
		})
		body, _ := json.Marshal(map[string]any{"url": hubTestBBBURL, "maxAgeMs": 0})
		req := httptest.NewRequest(http.MethodPost, "/v1/scrape", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		rh.HandleScrape(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(calls) != 2 {
			t.Fatalf("expected 2 dispatches (legacy origin-markdown + HTML retry), got %d", len(calls))
		}
		if out["extractorId"] != "bbb" || out["sourceUsed"] != "origin_html" {
			t.Fatalf("expected bbb + origin_html, got extractorId=%v sourceUsed=%v", out["extractorId"], out["sourceUsed"])
		}
		if strings.Contains(strField(out["markdown"]), "Cookies on BBB.org") {
			t.Fatalf("expected BBB business record, got cookie banner: %v", out["markdown"])
		}
	})

	t.Run("upgraded node with HTMLAdapterAttempted=true does not trigger redundant HTML retry", func(t *testing.T) {
		var dispatchCount atomic.Int32
		rh := NewRouteHandler(RouteDeps{
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				dispatchCount.Add(1)
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:                   call.Requests[0].ID,
					URL:                  hubTestBBBURL,
					FinalURL:             hubTestBBBURL,
					Status:               200,
					Outcome:              classify.OutcomeOK,
					ContentType:          "text/markdown; charset=utf-8",
					ContentSource:        "origin-markdown",
					HTMLAdapterAttempted: true,
					Markdown:             "# Site Fallback Markdown\n\nClean fallback after adapter returned empty.",
					Body:                 "# Site Fallback Markdown\n\nClean fallback after adapter returned empty.",
					BodyEncoding:         "utf-8",
				}}}, "agent:modern", 200, nil
			},
		})
		body, _ := json.Marshal(map[string]any{"url": hubTestBBBURL, "maxAgeMs": 0})
		req := httptest.NewRequest(http.MethodPost, "/v1/scrape", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		rh.HandleScrape(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if dispatchCount.Load() != 1 {
			t.Fatalf("expected exactly 1 dispatch when HTMLAdapterAttempted=true, got %d", dispatchCount.Load())
		}
		if out["sourceUsed"] != "negotiated_markdown" {
			t.Fatalf("expected sourceUsed=negotiated_markdown, got %v", out["sourceUsed"])
		}
	})
}
