package compat

import "testing"

func TestRouteMetaJobRepliesAndFormatResponse(t *testing.T) {
	m := RouteMeta("POST", "/compat/tavily/search", false, "", nil, 1<<20)
	if !m.Matched || m.Span != "edgefetch.search" || m.Compat != "tavily" || !m.TakesKeyInBody || !m.ReadsBody || m.MaxBodyBytes != MaxUnauthBodyBytes {
		t.Fatalf("unexpected tavily meta: %+v", m)
	}
	m2 := RouteMeta("POST", "/v2/batch/scrape", true, "", []string{"crawl:fetch"}, 1<<20)
	if !m2.Matched || m2.Span != "edgefetch.batch_scrape" || m2.Compat != "firecrawl_v2" || m2.TakesKeyInBody || !m2.ReadsBody || m2.MaxBodyBytes != 1<<20 {
		t.Fatalf("unexpected firecrawl batch meta: %+v", m2)
	}
	if bad := RouteMeta("GET", "/v1/scrape", true, "", []string{"crawl:fetch"}, 1<<20); bad.Matched {
		t.Fatalf("non-compat path should not match: %+v", bad)
	}

	if nf := NotFoundReply("batch"); nf["error"] != "batch_not_found" {
		t.Fatalf("unexpected not found: %+v", nf)
	}
	st, body := CrawlStartReply("https://hub.example.com", "/v2/crawl/", "cr_1", &CrawlFinishSummary{
		Status: "failed", FetchedCount: 0, HTTPStatus: 503, Error: "no nodes",
	})
	if st != 503 || body["error"] != "crawl_failed" || body["url"] != "https://hub.example.com/v2/crawl/cr_1" {
		t.Fatalf("unexpected crawl failed reply: status=%d body=%+v", st, body)
	}
	stOK, bodyOK := CrawlStartReply("https://hub.example.com", "/v2/crawl/", "cr_2", nil)
	if stOK != 200 || bodyOK["id"] != "cr_2" {
		t.Fatalf("unexpected crawl ok reply: status=%d body=%+v", stOK, bodyOK)
	}

	bs := BatchStatusReply("completed", 2, 2, 1700000000000, nil, []any{"err1"}, "private")
	if bs["creditsUsed"] != 0 || bs["expiresAt"] != "2023-11-14T22:13:20.000Z" || bs["visibility"] != "private" || bs["errors"] == nil {
		t.Fatalf("unexpected batch status: %+v", bs)
	}

	shaped, hdrs := FormatResponse(Shape{Set: object{"success": true}, Keep: true}, object{"status": "ok"}, 0.5, 429, true, "")
	if shaped["success"] != true || shaped["visibility"] != "private" {
		t.Fatalf("unexpected shaped body: %+v", shaped)
	}
	if hdrs["cache-control"] != "private, no-store" || hdrs["retry-after"] != "2" {
		t.Fatalf("unexpected headers: %+v", hdrs)
	}
}
