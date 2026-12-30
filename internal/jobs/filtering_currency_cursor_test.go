package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParsePayFromTextNonUSDDollarAndContextDisambiguation(t *testing.T) {
	// Unsupported foreign "$" prefixes and nearby foreign currency codes must be skipped, not treated as USD.
	for _, tc := range []string{
		"Base salary: MX$100,000 - $150,000 per year",
		"Base salary: R$120,000 - $180,000 per year",
		"Base salary: S$100,000 - $150,000 per year",
		"Base salary: HK$600,000 - $900,000 per year",
		"Base salary: NZ$120,000 - $150,000 per year",
		"Base salary: NT$1,000,000 - $1,500,000 per year",
		"Base salary: MX$100,000 - MX$150,000 per year",
		"Base salary: R$120,000 - R$180,000 per year",
		"Base salary: SGD $120,000 - $160,000 per year",
		"Base salary: $120,000 - $160,000 MXN per year",
	} {
		if got := ParsePayFromText(tc); got != nil {
			t.Errorf("ParsePayFromText(%q) = %+v, want nil", tc, got)
		}
	}

	// Skipping a foreign "$" range should still allow parsing a later valid range in the same text.
	mixed := ParsePayFromText("Mexico range: MX$100,000 - $150,000. US range: $140,000 - $180,000 USD.")
	if mixed == nil || mixed.Currency != "USD" || *mixed.Min != 140_000 || *mixed.Max != 180_000 {
		t.Fatalf("expected fallback to valid USD range after MX$, got %+v", mixed)
	}

	// C$/CA$ -> CAD, A$/AU$ -> AUD, US$ -> explicit USD (must not be mistaken for S$).
	for _, tc := range []struct {
		text        string
		wantCur     string
		wantMin     float64
		wantMax     float64
		wantAssumed bool
	}{
		{"Base salary: C$140,000 - $180,000 per year", "CAD", 140_000, 180_000, false},
		{"Base salary: CA$140,000 - CA$180,000 per year", "CAD", 140_000, 180_000, false},
		{"Base salary: A$120,000 - $160,000 per year", "AUD", 120_000, 160_000, false},
		{"Base salary: AU$120,000 - AU$160,000 per year", "AUD", 120_000, 160_000, false},
		{"Base salary: US$150,000 - US$190,000 per year", "USD", 150_000, 190_000, false},
		{"Base salary (CAD): $140,000 - $180,000", "CAD", 140_000, 180_000, false},
		{"Base salary (AUD): $120,000 - $160,000", "AUD", 120_000, 160_000, false},
		{"Base salary (USD / CAD): $140,000 - $180,000", "USD", 140_000, 180_000, false},
		{"Base salary: $140,000 - $180,000", "USD", 140_000, 180_000, true},
	} {
		got := ParsePayFromText(tc.text)
		if got == nil {
			t.Fatalf("ParsePayFromText(%q) = nil, want %s", tc.text, tc.wantCur)
		}
		if got.Currency != tc.wantCur || *got.Min != tc.wantMin || *got.Max != tc.wantMax || got.currencyAssumed != tc.wantAssumed {
			t.Errorf("ParsePayFromText(%q) = {cur:%q min:%v max:%v assumed:%v}, want {cur:%q min:%v max:%v assumed:%v}",
				tc.text, got.Currency, *got.Min, *got.Max, got.currencyAssumed, tc.wantCur, tc.wantMin, tc.wantMax, tc.wantAssumed)
		}
	}
}

func TestLeverFullPagePartialAndVerifyOnBoardClosedRedirects(t *testing.T) {
	spec := ResolveATSPreFetchSpec("https://jobs.lever.co/bigco")
	if spec == nil {
		t.Fatal("expected Lever prefetch spec")
	}
	full := spec.Format(leverPageJSON(LeverBoardPageSize), "https://jobs.lever.co/bigco", nil)
	if full == nil {
		t.Fatal("expected formatted full Lever board")
	}
	if full.Total != nil {
		t.Fatalf("expected full-page Lever board Total=nil, got %d", *full.Total)
	}
	if full.Truncated == nil || !*full.Truncated {
		t.Fatalf("expected full-page Lever board Truncated=true, got %v", full.Truncated)
	}

	c := &call{}
	board := c.readOpenBoard("https://jobs.lever.co/bigco", "lever", &PageReply{
		OK: true, Status: 200, Truncated: *full.Truncated, Total: full.Total,
		ExtractorID: "lever-board", Jobs: full.Jobs, Links: full.Links,
	})
	if !board.partial {
		t.Fatal("expected full-page Lever board with Total=nil to be marked partial")
	}
	board.url = "https://jobs.lever.co/bigco"
	board.slug = "bigco"

	makeCall := func(reply map[string]any, status int) *call {
		return &call{
			ctx:    context.Background(),
			budget: time.Minute,
			cache:  NewPageCache(),
			opts: CallOptions{
				Scrape: func(_ context.Context, _ PageRequest) (int, map[string]any, error) {
					return status, reply, nil
				},
			},
			pages: pageFetcher{
				deadline:  time.Now().Add(time.Minute),
				busyHosts: map[string]bool{},
				misses:    map[string]*PageReply{},
			},
		}
	}

	check := postingCheck{
		url:      "https://jobs.lever.co/bigco/post-101",
		identity: ParseATSPostingIdentity("https://jobs.lever.co/bigco/post-101"),
	}

	// 1. Scheme downgrade on partial board must be marked closed, even when envelope status is 200.
	resDowngrade := makeCall(map[string]any{
		"ok": true, "status": 200.0, "blocked": map[string]any{"reason": "scheme_downgrade"},
	}, 200).verifyOnBoard(check, board)
	if resDowngrade.Status != PostingStatusClosed {
		t.Fatalf("scheme downgrade on partial board = %q, want %q", resDowngrade.Status, PostingStatusClosed)
	}

	// 1b. Non-200 scheme downgrade response on partial board must also be marked closed (not fetch_failed).
	resDowngradeErr := makeCall(map[string]any{
		"ok": false, "status": 400.0, "blockedReason": "scheme_downgrade",
	}, 400).verifyOnBoard(check, board)
	if resDowngradeErr.Status != PostingStatusClosed {
		t.Fatalf("400 scheme downgrade on partial board = %q, want %q", resDowngradeErr.Status, PostingStatusClosed)
	}

	// 2. 200 OK redirect to board root on partial board must be marked closed, not live.
	resRootRedirect := makeCall(map[string]any{
		"ok": true, "status": 200.0, "finalUrl": "https://jobs.lever.co/bigco",
	}, 200).verifyOnBoard(check, board)
	if resRootRedirect.Status != PostingStatusClosed {
		t.Fatalf("redirect to board root on partial board = %q, want %q", resRootRedirect.Status, PostingStatusClosed)
	}

	// 3. 200 OK HTTP envelope with inner page status=404 must be marked closed.
	resPage404 := makeCall(map[string]any{
		"ok": true, "status": 404.0, "finalUrl": check.url,
	}, 200).verifyOnBoard(check, board)
	if resPage404.Status != PostingStatusClosed {
		t.Fatalf("inner status=404 on partial board = %q, want %q", resPage404.Status, PostingStatusClosed)
	}

	// 4. Genuine 200 OK live posting past index 100 on partial Lever board must be marked live.
	resLive := makeCall(map[string]any{
		"ok": true, "status": 200.0, "finalUrl": check.url, "extractorId": "lever-job",
	}, 200).verifyOnBoard(check, board)
	if resLive.Status != PostingStatusLive {
		t.Fatalf("live posting past page 1 on partial Lever board = %q, want %q", resLive.Status, PostingStatusLive)
	}
}

func TestTitleOnlyExcludeAndRemoteFalseFiltering(t *testing.T) {
	jobs := []StructuredJobRecord{
		{Title: "Software Engineer Intern", Company: "Acme", URL: "https://jobs.lever.co/acme/1", WorkplaceType: WorkplaceOnsite, Locations: []string{"Austin, TX"}},
		{Title: "Senior Software Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/2", WorkplaceType: WorkplaceRemote, Locations: []string{"Remote - US"}},
		{Title: "Staff Software Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/3", WorkplaceType: WorkplaceUnknown, Locations: []string{"Remote"}},
		{Title: "Principal Software Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/4", WorkplaceType: WorkplaceOnsite, Locations: []string{"New York, NY"}},
		{Title: "Systems Software Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/5", WorkplaceType: WorkplaceHybrid, Locations: []string{"Boston, MA"}},
	}

	exclude := []JobExcludeEntry{{Title: "intern"}}
	wantRemoteFalse := false

	// FilterAndRankJobs honors both title-only exclude and remote: false.
	ranked := FilterAndRankJobs(FilterAndRankParams{
		Collected:   jobs,
		ExcludeList: exclude,
		WantRemote:  &wantRemoteFalse,
		Limit:       20,
	})
	if len(ranked.FinalJobs) != 2 {
		t.Fatalf("expected 2 non-intern non-remote jobs, got %d: %+v", len(ranked.FinalJobs), ranked.FinalJobs)
	}
	gotURLs := []string{ranked.FinalJobs[0].URL, ranked.FinalJobs[1].URL}
	if gotURLs[0] != "https://jobs.lever.co/acme/4" || gotURLs[1] != "https://jobs.lever.co/acme/5" {
		t.Fatalf("unexpected surviving jobs: %v", gotURLs)
	}

	// call.passesFilters uses the same shared exclusion and remote: false rules.
	c := &call{
		in: callInput{
			exclude: exclude,
			remote:  &wantRemoteFalse,
		},
	}
	wantPass := []bool{false, false, false, true, true}
	for i, j := range jobs {
		if got := c.passesFilters(j); got != wantPass[i] {
			t.Errorf("passesFilters(%q, wp=%q, locs=%v) = %v, want %v", j.Title, j.WorkplaceType, j.Locations, got, wantPass[i])
		}
	}
}

func TestDedupPromotesDuplicateWithValidComparablePay(t *testing.T) {
	p180, p220 := 180_000.0, 220_000.0
	pCADMin, pCADMax := 200_000.0, 240_000.0
	pHrMin, pHrMax := 100.0, 120.0
	minBase := 150_000.0

	// Case 1: PayUnknown -> valid USD base pay, preserving all prior locations.
	resUnknown := FilterAndRankJobs(FilterAndRankParams{
		MinBase: &minBase,
		Collected: []StructuredJobRecord{
			{Title: "Senior Backend Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/1", Locations: []string{"Austin, TX"}, Pay: nil},
			{Title: "Senior Backend Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/2", Locations: []string{"Denver, CO"}, Pay: nil},
			{Title: "Senior Backend Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/3", Locations: []string{"San Francisco, CA"}, Pay: &NormalizedPay{Min: &p180, Max: &p220, Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase}},
		},
	})
	if len(resUnknown.FinalJobs) != 1 {
		t.Fatalf("expected 1 deduped job, got %d", len(resUnknown.FinalJobs))
	}
	got := resUnknown.FinalJobs[0]
	if got.URL != "https://jobs.lever.co/acme/3" || got.PayUnknown || got.Pay == nil || *got.Pay.Min != 180_000 {
		t.Fatalf("expected paid duplicate promoted, got %+v", got)
	}
	locs := strings.Join(got.Locations, "|")
	for _, city := range []string{"San Francisco, CA", "Austin, TX", "Denver, CO"} {
		if !strings.Contains(locs, city) {
			t.Errorf("missing merged location %q in %v", city, got.Locations)
		}
	}

	// Case 2: PayCurrencyMismatch (CAD) -> valid USD base pay.
	resCurrency := FilterAndRankJobs(FilterAndRankParams{
		MinBase: &minBase,
		Collected: []StructuredJobRecord{
			{Title: "Staff Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/ca", Locations: []string{"Toronto, ON"}, Pay: &NormalizedPay{Min: &pCADMin, Max: &pCADMax, Currency: "CAD", Period: PayPeriodYear, Basis: PayBasisBase}},
			{Title: "Staff Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/us", Locations: []string{"Seattle, WA"}, Pay: &NormalizedPay{Min: &p180, Max: &p220, Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase}},
		},
	})
	if len(resCurrency.FinalJobs) != 1 || resCurrency.FinalJobs[0].PayCurrencyMismatch || resCurrency.FinalJobs[0].URL != "https://jobs.lever.co/acme/us" {
		t.Fatalf("expected USD duplicate to replace CAD mismatch, got %+v", resCurrency.FinalJobs)
	}
	if len(resCurrency.FinalJobs[0].Locations) != 2 {
		t.Fatalf("expected both Toronto and Seattle locations preserved, got %v", resCurrency.FinalJobs[0].Locations)
	}

	// Case 3: PayBasisMismatch (hourly) -> annual USD base pay.
	resBasis := FilterAndRankJobs(FilterAndRankParams{
		MinBase: &minBase,
		Collected: []StructuredJobRecord{
			{Title: "Platform Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/hr", Locations: []string{"Chicago, IL"}, Pay: &NormalizedPay{Min: &pHrMin, Max: &pHrMax, Currency: "USD", Period: PayPeriodHour, Basis: PayBasisBase}},
			{Title: "Platform Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/yr", Locations: []string{"Boston, MA"}, Pay: &NormalizedPay{Min: &p180, Max: &p220, Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase}},
		},
	})
	if len(resBasis.FinalJobs) != 1 || resBasis.FinalJobs[0].PayBasisMismatch || resBasis.FinalJobs[0].URL != "https://jobs.lever.co/acme/yr" {
		t.Fatalf("expected annual base duplicate to replace hourly mismatch, got %+v", resBasis.FinalJobs)
	}
	if len(resBasis.FinalJobs[0].Locations) != 2 {
		t.Fatalf("expected both Chicago and Boston locations preserved, got %v", resBasis.FinalJobs[0].Locations)
	}

	// Case 4: No MinBase filter, Pay == nil -> Pay != nil.
	resNoMin := FilterAndRankJobs(FilterAndRankParams{
		Collected: []StructuredJobRecord{
			{Title: "Data Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/d1", Locations: []string{"Miami, FL"}, Pay: nil},
			{Title: "Data Engineer", Company: "Acme", URL: "https://jobs.lever.co/acme/d2", Locations: []string{"Atlanta, GA"}, Pay: &NormalizedPay{Min: &p180, Max: &p220, Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase}},
		},
	})
	if len(resNoMin.FinalJobs) != 1 || resNoMin.FinalJobs[0].Pay == nil || len(resNoMin.FinalJobs[0].Locations) != 2 {
		t.Fatalf("expected paid duplicate promoted without MinBase, got %+v", resNoMin.FinalJobs)
	}
}

func TestBoardCursorAdvancesByRawItemsAndStopsOnEmptySalvage(t *testing.T) {
	// 1. Greenhouse: skipped blank-title records must not stall cursor or falsely mark truncated.
	ghRaw := `{"jobs":[
		{"id":1,"title":"Engineer A","absolute_url":"https://boards.greenhouse.io/acme/jobs/1"},
		{"id":2,"title":"   ","absolute_url":"https://boards.greenhouse.io/acme/jobs/2"},
		{"id":3,"title":"Engineer B","absolute_url":"https://boards.greenhouse.io/acme/jobs/3"}
	],"meta":{"total":3}}`
	ghSpec := &ATSPreFetchSpec{ID: "greenhouse-board", org: "acme", host: "boards.greenhouse.io"}
	ghRes := ghSpec.formatGreenhouseBoard(ghRaw)
	if ghRes == nil || len(ghRes.Jobs) != 2 || (ghRes.Truncated != nil && *ghRes.Truncated) || ghRes.NextCursor != "" {
		t.Fatalf("expected Greenhouse board with 1 blank title not truncated and empty cursor, got %+v", ghRes)
	}

	// 2. Lever server-paged full page with blank titles advances NextCursor by raw items consumed (100), not len(records).
	items := make([]map[string]any, 0, LeverBoardPageSize)
	for i := range LeverBoardPageSize {
		title := fmt.Sprintf("Role %d", i)
		if i < 3 {
			title = "   "
		}
		items = append(items, map[string]any{
			"id":        fmt.Sprintf("id-%d", i),
			"text":      title,
			"hostedUrl": fmt.Sprintf("https://jobs.lever.co/bigco/id-%d", i),
		})
	}
	leverFullBytes, _ := json.Marshal(items)
	leverSpec := ResolveATSPreFetchSpec("https://jobs.lever.co/bigco?offset=100")
	leverFull := leverSpec.Format(string(leverFullBytes), "https://jobs.lever.co/bigco?offset=100", nil)
	if leverFull == nil || len(leverFull.Jobs) != LeverBoardPageSize-3 || leverFull.NextCursor != "200" {
		t.Fatalf("expected Lever full page with 3 blank titles to advance cursor to 200, got returned=%d cursor=%q", len(leverFull.Jobs), leverFull.NextCursor)
	}

	// 3. Lever server-paged short page with a blank title must NOT falsely truncate.
	leverShortBytes, _ := json.Marshal(items[:5])
	leverShort := leverSpec.Format(string(leverShortBytes), "https://jobs.lever.co/bigco?offset=100", nil)
	if leverShort == nil || (leverShort.Truncated != nil && *leverShort.Truncated) || leverShort.NextCursor != "" {
		t.Fatalf("expected Lever short page with blank titles not truncated, got truncated=%v cursor=%q", leverShort.Truncated, leverShort.NextCursor)
	}

	// 4. Lever client-paged with a blank title must NOT falsely truncate.
	leverClientSpec := &ATSPreFetchSpec{ID: "lever-board", org: "bigco", host: "jobs.lever.co", serverPaged: false}
	leverClient := leverClientSpec.formatLeverBoard(string(leverShortBytes))
	if leverClient == nil || (leverClient.Truncated != nil && *leverClient.Truncated) || leverClient.NextCursor != "" {
		t.Fatalf("expected Lever client-paged board with blank titles not truncated, got truncated=%v cursor=%q", leverClient.Truncated, leverClient.NextCursor)
	}

	// 5. Ashby salvage mode past salvaged count (returned == 0) must not emit a repeating NextCursor.
	truncatedAshby := `{"organizationName":"Acme","jobs":[{"id":"a1","title":"Role 1","jobUrl":"https://jobs.ashbyhq.com/acme/a1"},{"id":"a2","title":"Role 2"`
	ashbySpec := &ATSPreFetchSpec{ID: "ashby-board", org: "acme", host: "jobs.ashbyhq.com", reqOffset: 5}
	ashbyRes := ashbySpec.formatAshby(truncatedAshby, "https://jobs.ashbyhq.com/acme", nil)
	if ashbyRes == nil {
		t.Fatal("expected salvaged Ashby result")
	}
	if len(ashbyRes.Jobs) != 0 || ashbyRes.NextCursor != "" {
		t.Fatalf("expected Ashby salvage with returned=0 to emit empty NextCursor, got returned=%d cursor=%q", len(ashbyRes.Jobs), ashbyRes.NextCursor)
	}
}

func TestAddLimitNotesBoardOffsetOnlyForNonNegativeIntegerCursor(t *testing.T) {
	runNote := func(cursor string) string {
		c := &call{
			boardCut:   true,
			nextCursor: cursor,
			candidates: stringSet{list: []string{"https://jobs.lever.co/acme"}},
		}
		c.addLimitNotes()
		return strings.Join(c.notes, "\n")
	}

	if note := runNote("100"); !strings.Contains(note, "(or `boardOffset: 100`)") {
		t.Errorf("expected boardOffset hint for numeric cursor 100, got %q", note)
	}
	if note := runNote("0"); !strings.Contains(note, "(or `boardOffset: 0`)") {
		t.Errorf("expected boardOffset hint for numeric cursor 0, got %q", note)
	}
	for _, nonInt := range []string{"icims:2", "match:20", "-5", "abc"} {
		note := runNote(nonInt)
		if strings.Contains(note, "boardOffset:") {
			t.Errorf("cursor %q must not emit boardOffset hint, got %q", nonInt, note)
		}
		if !strings.Contains(note, fmt.Sprintf("cursor: %q", nonInt)) {
			t.Errorf("cursor %q should still mention cursor hint, got %q", nonInt, note)
		}
	}
}
