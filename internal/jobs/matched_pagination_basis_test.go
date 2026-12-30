package jobs

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestJobsMatchedPaginationPreservesDiscoveredBoardAndBoardOffsetStillPagesBoard(t *testing.T) {
	boardURL := "https://boards.greenhouse.io/synthcloud"
	careersURL := "https://synthcloud.com/careers"
	var jobsList []any
	for i := 1; i <= 6; i++ {
		jobsList = append(jobsList, map[string]any{
			"title":         fmt.Sprintf("Platform Engineer %d", i),
			"company":       "Synthcloud",
			"url":           fmt.Sprintf("%s/jobs/%d", boardURL, i),
			"applyUrl":      fmt.Sprintf("%s/jobs/%d", boardURL, i),
			"workplaceType": "remote",
			"locations":     []any{"Austin, TX", "Austin, TX, United States", "Austin, US"},
			"source":        "greenhouse",
			"snippet":       "Build systems.",
		})
	}
	var seenMu sync.Mutex
	var seenURLs []string
	scrape := func(_ context.Context, req PageRequest) (int, map[string]any, error) {
		seenMu.Lock()
		seenURLs = append(seenURLs, req.URL)
		seenMu.Unlock()
		switch req.URL {
		case careersURL:
			return 200, map[string]any{
				"ok": true, "status": 200.0, "outcome": "ok",
				"links": []any{boardURL},
			}, nil
		case boardURL, "https://job-boards.greenhouse.io/synthcloud":
			return 200, map[string]any{
				"ok": true, "status": 200.0, "outcome": "ok",
				"jobs": jobsList,
			}, nil
		case boardURL + "?offset=100", "https://job-boards.greenhouse.io/synthcloud?offset=100":
			return 200, map[string]any{
				"ok": true, "status": 200.0, "outcome": "ok",
				"jobs": jobsList[:2],
			}, nil
		default:
			return 404, map[string]any{"ok": false, "status": 404.0}, nil
		}
	}

	// Page 1: limit=3 returns first 3 matches with matchedTotal=6, nextCursor="match:3", boardSource="discovered".
	res1 := ExecuteCall(t.Context(), CallOptions{
		Scrape:  scrape,
		Cache:   NewPageCache(),
		Payload: map[string]any{"company": "Synthcloud", "query": "Engineer", "limit": 3},
	})
	if res1.Status != 200 {
		t.Fatalf("page 1 status=%d body=%#v", res1.Status, res1.Body)
	}
	if res1.Body["boardSource"] != "discovered" {
		t.Fatalf("page 1 boardSource=%v, want discovered", res1.Body["boardSource"])
	}
	if res1.Body["truncated"] != true || res1.Body["complete"] != false {
		t.Fatalf("page 1 truncated=%v complete=%v, want true/false; full=%#v", res1.Body["truncated"], res1.Body["complete"], res1.Body)
	}
	if res1.Body["matchedTotal"] != 6 || res1.Body["nextCursor"] != "match:3" {
		t.Fatalf("page 1 matchedTotal=%v nextCursor=%v, want 6 / match:3", res1.Body["matchedTotal"], res1.Body["nextCursor"])
	}
	page1Jobs, _ := res1.Body["jobs"].([]StructuredJobRecord)
	if len(page1Jobs) != 3 {
		t.Fatalf("page 1 jobs len=%d, want 3", len(page1Jobs))
	}
	// Deduplicated locations check on returned jobs.
	if len(page1Jobs[0].Locations) != 1 || page1Jobs[0].Locations[0] != "Austin, TX, United States" {
		t.Fatalf("expected deduplicated locations, got %v", page1Jobs[0].Locations)
	}

	// Page 2 via cursor="match:3" AND via offset=3 must both return disjoint jobs 4..6 and keep boardSource="discovered".
	for _, followPayload := range []map[string]any{
		{"company": "Synthcloud", "query": "Engineer", "limit": 3, "cursor": "match:3"},
		{"company": "Synthcloud", "query": "Engineer", "limit": 3, "offset": 3},
	} {
		res2 := ExecuteCall(t.Context(), CallOptions{
			Scrape:  scrape,
			Cache:   NewPageCache(),
			Payload: followPayload,
		})
		if res2.Body["boardSource"] != "discovered" {
			t.Fatalf("follow-up %v boardSource=%v, want discovered", followPayload, res2.Body["boardSource"])
		}
		if res2.Body["complete"] != true {
			t.Fatalf("follow-up %v complete=%v, want true", followPayload, res2.Body["complete"])
		}
		if _, hasNext := res2.Body["nextCursor"]; hasNext {
			t.Fatalf("follow-up %v should omit nextCursor on final page, got %v", followPayload, res2.Body["nextCursor"])
		}
		page2Jobs, _ := res2.Body["jobs"].([]StructuredJobRecord)
		if len(page2Jobs) != 3 || page2Jobs[0].Title != "Platform Engineer 4" || page2Jobs[2].Title != "Platform Engineer 6" {
			t.Fatalf("follow-up %v unexpected jobs: %+v", followPayload, page2Jobs)
		}
		if page2Jobs[0].URL == page1Jobs[0].URL {
			t.Fatalf("follow-up %v overlapped with page 1", followPayload)
		}
	}

	// Raw board pagination via boardOffset=100 or plain numeric cursor="100" still queries ?offset=100.
	for _, rawPayload := range []map[string]any{
		{"company": "Synthcloud", "boardOffset": 100},
		{"company": "Synthcloud", "cursor": "100"},
	} {
		seenMu.Lock()
		seenURLs = nil
		seenMu.Unlock()
		resRaw := ExecuteCall(t.Context(), CallOptions{
			Scrape:  scrape,
			Cache:   NewPageCache(),
			Payload: rawPayload,
		})
		if resRaw.Status != 200 || resRaw.Body["count"] != 2 {
			t.Fatalf("raw board pagination %v: status=%d count=%v", rawPayload, resRaw.Status, resRaw.Body["count"])
		}
		seenMu.Lock()
		gotURLs := append([]string(nil), seenURLs...)
		seenMu.Unlock()
		foundOffsetURL := false
		for _, u := range gotURLs {
			if strings.HasSuffix(u, "?offset=100") {
				foundOffsetURL = true
			}
		}
		if !foundOffsetURL {
			t.Fatalf("raw board pagination %v did not query ?offset=100; seen=%v", rawPayload, gotURLs)
		}
	}
}

func TestJobsStrictPayBasisFilterAndSiblingDedupDoesNotDropLaterUSDSibling(t *testing.T) {
	items := []StructuredJobRecord{
		// Same title/company as item 2, but EUR — must NOT block item 2 or leak Dublin into item 2's locations.
		{
			Title: "Senior Backend Engineer", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/1",
			Locations: []string{"Dublin, IE"},
			Pay:       &NormalizedPay{Min: ptrF64(140000), Max: ptrF64(160000), Currency: "EUR", Period: PayPeriodYear, Basis: PayBasisBase},
		},
		// Valid USD base sibling with same CanonicalJobKey.
		{
			Title: "Senior Backend Engineer", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/2",
			Locations: []string{"Austin, TX", "Austin, TX, United States"},
			Pay:       &NormalizedPay{Min: ptrF64(190000), Max: ptrF64(230000), Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase},
		},
		// Valid USD total-comp posting (excluded when basis="base", included when basis="all").
		{
			Title: "Staff Backend Engineer", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/3",
			Locations: []string{"San Francisco, CA"},
			Pay:       &NormalizedPay{Min: ptrF64(250000), Max: ptrF64(300000), Currency: "USD", Period: PayPeriodYear, Basis: PayBasisTotal},
		},
		// Unknown pay posting (excluded under strictPay).
		{
			Title: "Principal Backend Engineer", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/4",
			Locations: []string{"New York, NY"},
		},
		// Distinct EUR-only role (counted in PayCurrencyExcludedCount).
		{
			Title: "Lead Backend Engineer", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/5",
			Locations: []string{"Berlin, DE"},
			Pay:       &NormalizedPay{Min: ptrF64(150000), Max: ptrF64(180000), Currency: "EUR", Period: PayPeriodYear, Basis: PayBasisBase},
		},
	}

	resBase := FilterAndRankJobs(FilterAndRankParams{
		Collected: items,
		Query:     "Backend Engineer",
		MinBase:   ptrF64(180000),
		StrictPay: true,
		Basis:     "base",
		Limit:     20,
	})
	if len(resBase.FinalJobs) != 1 || resBase.FinalJobs[0].URL != "https://boards.greenhouse.io/acme/jobs/2" {
		t.Fatalf("expected only USD base sibling kept, got %+v", resBase.FinalJobs)
	}
	if len(resBase.FinalJobs[0].Locations) != 1 || resBase.FinalJobs[0].Locations[0] != "Austin, TX, United States" {
		t.Fatalf("EUR sibling must not leak Dublin into USD sibling locations, got %v", resBase.FinalJobs[0].Locations)
	}
	if resBase.PayUnknownExcludedCount != 3 || resBase.PayCurrencyExcludedCount != 1 || resBase.PayBasisExcludedCount != 1 {
		t.Fatalf("unexpected strictPay counts: unknown=%d currency=%d basis=%d",
			resBase.PayUnknownExcludedCount, resBase.PayCurrencyExcludedCount, resBase.PayBasisExcludedCount)
	}

	resAll := FilterAndRankJobs(FilterAndRankParams{
		Collected: items,
		Query:     "Backend Engineer",
		MinBase:   ptrF64(180000),
		StrictPay: true,
		Basis:     "all",
		Limit:     20,
	})
	if len(resAll.FinalJobs) != 2 || resAll.PayBasisExcludedCount != 0 {
		t.Fatalf("basis=all should include total-comp USD posting, got len=%d basisExcluded=%d", len(resAll.FinalJobs), resAll.PayBasisExcludedCount)
	}
}

func ptrF64(v float64) *float64 { return &v }

func TestJobsMoreMatchesPrecedesBoardCutAndBoardOffsetStaysSeparate(t *testing.T) {
	boardURL := "https://boards.greenhouse.io/synthcut"
	careersURL := "https://synthcut.com/careers"
	var jobsList []any
	for i := 1; i <= 5; i++ {
		jobsList = append(jobsList, map[string]any{
			"title":         fmt.Sprintf("Backend Engineer %d", i),
			"company":       "Synthcut",
			"url":           fmt.Sprintf("%s/jobs/%d", boardURL, i),
			"applyUrl":      fmt.Sprintf("%s/jobs/%d", boardURL, i),
			"workplaceType": "remote",
			"locations":     []any{"Remote"},
			"source":        "greenhouse",
			"snippet":       "Build APIs.",
		})
	}
	scrape := func(_ context.Context, req PageRequest) (int, map[string]any, error) {
		switch req.URL {
		case careersURL:
			return 200, map[string]any{"ok": true, "status": 200.0, "outcome": "ok", "links": []any{boardURL}}, nil
		case boardURL + "?offset=10", "https://job-boards.greenhouse.io/synthcut?offset=10":
			return 200, map[string]any{
				"ok": true, "status": 200.0, "outcome": "ok",
				"jobs": jobsList, "total": 50.0, "truncated": true, "nextCursor": "15",
			}, nil
		default:
			return 404, map[string]any{"ok": false, "status": 404.0}, nil
		}
	}
	res := ExecuteCall(t.Context(), CallOptions{
		Scrape:  scrape,
		Cache:   NewPageCache(),
		Payload: map[string]any{"company": "Synthcut", "query": "Engineer", "limit": 2, "boardOffset": 10},
	})
	if res.Status != 200 {
		t.Fatalf("status=%d body=%#v", res.Status, res.Body)
	}
	if res.Body["matchedTotal"] != 5 || res.Body["nextCursor"] != "board:10:match:2" {
		t.Fatalf("expected composite board+match cursor: matchedTotal=%v nextCursor=%v", res.Body["matchedTotal"], res.Body["nextCursor"])
	}
	if res.Body["truncated"] != true || res.Body["complete"] != false {
		t.Fatalf("expected truncated=true complete=false, got %v / %v", res.Body["truncated"], res.Body["complete"])
	}
	if res.Body["boardOffset"] != 10 {
		t.Fatalf("expected boardOffset=10, got %v", res.Body["boardOffset"])
	}
	if _, hasOffset := res.Body["offset"]; hasOffset {
		t.Fatalf("boardOffset must not overwrite offset, got offset=%v", res.Body["offset"])
	}

	// Following the composite cursor preserves boardOffset=10 and advances match offset to 2 without skipping or duplicating.
	res2 := ExecuteCall(t.Context(), CallOptions{
		Scrape:  scrape,
		Cache:   NewPageCache(),
		Payload: map[string]any{"company": "Synthcut", "query": "Engineer", "limit": 2, "cursor": "board:10:match:2"},
	})
	if res2.Status != 200 || res2.Body["boardOffset"] != 10 || res2.Body["offset"] != 2 || res2.Body["nextCursor"] != "board:10:match:4" {
		t.Fatalf("composite page 2 unexpected: status=%d body=%#v", res2.Status, res2.Body)
	}
	jobs2, _ := res2.Body["jobs"].([]StructuredJobRecord)
	if len(jobs2) != 2 || jobs2[0].Title != "Backend Engineer 3" || jobs2[1].Title != "Backend Engineer 4" {
		t.Fatalf("composite page 2 jobs = %+v", jobs2)
	}
	// Final page within board slice advances to raw board cursor "15".
	res3 := ExecuteCall(t.Context(), CallOptions{
		Scrape:  scrape,
		Cache:   NewPageCache(),
		Payload: map[string]any{"company": "Synthcut", "query": "Engineer", "limit": 2, "cursor": "board:10:match:4"},
	})
	if res3.Status != 200 || res3.Body["nextCursor"] != "15" {
		t.Fatalf("composite page 3 expected raw board nextCursor=15, got status=%d body=%#v", res3.Status, res3.Body)
	}
}

func TestJobsBasisOnlyStrictPayEmitsExcludedCountsAndPartial(t *testing.T) {
	items := []StructuredJobRecord{
		{
			Title: "Account Executive", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/10",
			Locations: []string{"Remote"},
			Pay:       &NormalizedPay{Min: ptrF64(100000), Max: ptrF64(120000), Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase},
		},
		{
			Title: "Enterprise Account Executive", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/11",
			Locations: []string{"Remote"},
			Pay:       &NormalizedPay{Min: ptrF64(220000), Max: ptrF64(260000), Currency: "USD", Period: PayPeriodYear, Basis: PayBasisOTE},
		},
		{
			Title: "Senior Account Executive", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/12",
			Locations: []string{"Remote"},
		},
	}
	res := FilterAndRankJobs(FilterAndRankParams{
		Collected: items, Query: "Account Executive", Basis: "base", StrictPay: true, Limit: 10,
	})
	if len(res.FinalJobs) != 1 || res.PayUnknownExcludedCount != 2 || res.PayBasisExcludedCount != 1 {
		t.Fatalf("basis-only strictPay counts wrong: kept=%d unknown=%d basis=%d", len(res.FinalJobs), res.PayUnknownExcludedCount, res.PayBasisExcludedCount)
	}

	boardURL := "https://boards.greenhouse.io/synthbasis"
	careersURL := "https://synthbasis.com/careers"
	callRes := ExecuteCall(t.Context(), CallOptions{
		Cache: NewPageCache(),
		Scrape: func(_ context.Context, req PageRequest) (int, map[string]any, error) {
			switch req.URL {
			case careersURL:
				return 200, map[string]any{"ok": true, "status": 200.0, "outcome": "ok", "links": []any{boardURL}}, nil
			case boardURL, "https://job-boards.greenhouse.io/synthbasis":
				return 200, map[string]any{
					"ok": true, "status": 200.0, "outcome": "ok",
					"jobs": []any{
						map[string]any{"title": "Account Executive", "company": "Synthbasis", "url": boardURL + "/jobs/1", "locations": []any{"Remote"}, "source": "greenhouse",
							"pay": map[string]any{"min": 100000, "max": 120000, "currency": "USD", "period": "year", "basis": "base"}},
						map[string]any{"title": "Enterprise AE", "company": "Synthbasis", "url": boardURL + "/jobs/2", "locations": []any{"Remote"}, "source": "greenhouse",
							"pay": map[string]any{"min": 220000, "max": 260000, "currency": "USD", "period": "year", "basis": "ote"}},
					},
				}, nil
			default:
				return 404, map[string]any{"ok": false, "status": 404.0}, nil
			}
		},
		Payload: map[string]any{"company": "Synthbasis", "basis": "base", "strictPay": true},
	})
	if callRes.Body["strictPay"] != true || callRes.Body["payUnknownExcludedCount"] != 1 || callRes.Body["payBasisExcludedCount"] != 1 {
		t.Fatalf("expected basis-only strictPay counts in response body, got %#v", callRes.Body)
	}

	// strictPay with omitted basis or basis="all" still excludes postings without published compensation.
	for _, basis := range []string{"", "all"} {
		resStrict := FilterAndRankJobs(FilterAndRankParams{
			Collected: items, Query: "Account Executive", Basis: basis, StrictPay: true, Limit: 10,
		})
		if len(resStrict.FinalJobs) != 2 || resStrict.PayUnknownExcludedCount != 1 {
			t.Fatalf("basis=%q strictPay=true: kept=%d excluded=%d, want 2/1", basis, len(resStrict.FinalJobs), resStrict.PayUnknownExcludedCount)
		}
	}

	// minBase compared against hourly pay sets payBasisMismatch=true.
	hourlyItems := []StructuredJobRecord{
		{
			Title: "Site Reliability Engineer", Company: "Acme", URL: "https://boards.greenhouse.io/acme/jobs/20",
			Locations: []string{"Remote"},
			Pay:       &NormalizedPay{Min: ptrF64(90), Max: ptrF64(110), Currency: "USD", Period: PayPeriodHour, Basis: PayBasisBase},
		},
	}
	resHourly := FilterAndRankJobs(FilterAndRankParams{
		Collected: hourlyItems, Query: "Site Reliability Engineer", MinBase: ptrF64(150000), Limit: 10,
	})
	if len(resHourly.FinalJobs) != 1 || !resHourly.FinalJobs[0].PayBasisMismatch {
		t.Fatalf("hourly pay compared against annual minBase should set payBasisMismatch=true, got %+v", resHourly.FinalJobs)
	}
}
