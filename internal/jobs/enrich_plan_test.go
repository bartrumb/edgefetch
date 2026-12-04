package jobs

import (
	"fmt"
	"strings"
	"testing"
)

func f64(v float64) *float64 { return &v }

// syntheticBoard builds n matching, pay-less postings for a synthetic company board.
func syntheticBoard(group, company string, n int, startID int) []DetailEnrichCandidate {
	out := make([]DetailEnrichCandidate, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, DetailEnrichCandidate{
			Group:         group,
			URL:           fmt.Sprintf("https://%s.example.test/job/%d", group, startID+i),
			Title:         fmt.Sprintf("Staff Platform Engineer %d", startID+i),
			Company:       company,
			PayMissing:    true,
			PassesFilters: true,
		})
	}
	return out
}

func TestPlanDetailEnrichment_MatchesBeforeNonMatches(t *testing.T) {
	// A SmartRecruiters board lists 8 postings that fail the location filter first, then 4 that pass.
	var cands []DetailEnrichCandidate
	for i := 0; i < 8; i++ {
		cands = append(cands, DetailEnrichCandidate{
			Group: "sr", Kind: DetailEnrichKindSmartRecruiters,
			URL:   fmt.Sprintf("https://jobs.smartrecruiters.example.test/acme/%d", i),
			Title: "Staff Platform Engineer", Company: "Acme Synthetic", PayMissing: true, PassesFilters: false,
		})
	}
	for i := 8; i < 12; i++ {
		cands = append(cands, DetailEnrichCandidate{
			Group: "sr", Kind: DetailEnrichKindSmartRecruiters,
			URL:   fmt.Sprintf("https://jobs.smartrecruiters.example.test/acme/%d", i),
			Title: "Staff Platform Engineer", Company: "Acme Synthetic", PayMissing: true, PassesFilters: true,
		})
	}
	// A title that does not match the query is never enriched.
	cands = append(cands, DetailEnrichCandidate{
		Group: "sr", Kind: DetailEnrichKindSmartRecruiters, URL: "https://jobs.smartrecruiters.example.test/acme/99",
		Title: "Office Coordinator", Company: "Acme Synthetic", PayMissing: true, PassesFilters: true,
	})
	plan := PlanDetailEnrichment(DetailEnrichPlanParams{Candidates: cands, Query: "Platform Engineer", Limit: 20, MinBaseSet: true})
	if len(plan.Enrich) != 8 {
		t.Fatalf("enrich = %d, want SmartRecruiters cap 8", len(plan.Enrich))
	}
	for i, idx := range plan.Enrich[:4] {
		if !cands[idx].PassesFilters {
			t.Fatalf("enrich[%d] = candidate %d fails filters; matching postings must be enriched first", i, idx)
		}
	}
	for _, idx := range plan.Enrich {
		if idx == 12 {
			t.Fatalf("non-matching title was enriched")
		}
	}
	if len(plan.Unverified) != 0 {
		t.Fatalf("unverified = %v, want none (all matching postings fit)", plan.Unverified)
	}
}

func TestPlanDetailEnrichment_GlobalAndBoardCaps(t *testing.T) {
	cands := append(syntheticBoard("boarda", "Board A Synthetic", 15, 100), syntheticBoard("boardb", "Board B Synthetic", 6, 200)...)
	plan := PlanDetailEnrichment(DetailEnrichPlanParams{Candidates: cands, Query: "Staff Platform Engineer", Limit: 20, MinBaseSet: true})
	if len(plan.Enrich) != DetailEnrichGlobalCap {
		t.Fatalf("enrich = %d, want global cap %d", len(plan.Enrich), DetailEnrichGlobalCap)
	}
	perGroup := map[string]int{}
	for _, idx := range plan.Enrich {
		perGroup[cands[idx].Group]++
	}
	if perGroup["boarda"] != 6 || perGroup["boardb"] != 4 {
		t.Fatalf("per-board enrich = %v, want boarda 6 and boardb 4", perGroup)
	}
	if len(plan.Unverified) != 11 {
		t.Fatalf("unverified = %d, want 11 matching postings past the limit", len(plan.Unverified))
	}
}

// TestFilterAndRank_StrictPayExcludesUnknownPayAndSaysHowMany: under strictPay a posting whose pay is unknown is
// never returned, whether its detail page was checked and lists no pay or it was past the detail-enrichment limit.
// The v2.8.45 live test (strictPay, minBase 150000) returned 5 jobs that were all payUnknown/payVerified:false. A
// count 0 is not silent, though: the result counts the dropped postings and Notes says how many were excluded.
func TestFilterAndRank_StrictPayExcludesUnknownPayAndSaysHowMany(t *testing.T) {
	cands := append(syntheticBoard("boarda", "Board A Synthetic", 15, 100), syntheticBoard("boardb", "Board B Synthetic", 6, 200)...)
	plan := PlanDetailEnrichment(DetailEnrichPlanParams{Candidates: cands, Query: "Staff Platform Engineer", Limit: 50, MinBaseSet: true})

	collected := make([]StructuredJobRecord, 0, len(cands))
	for _, c := range cands {
		collected = append(collected, StructuredJobRecord{
			Title: c.Title, Company: c.Company, URL: c.URL, ApplyURL: c.URL,
			WorkplaceType: WorkplaceRemote, Locations: []string{"Remote - US"}, Source: "workday",
		})
	}
	// The enriched postings were checked and genuinely list no pay; strictPay excludes those.
	res := FilterAndRankJobs(FilterAndRankParams{
		Collected:         collected,
		Query:             "Staff Platform Engineer",
		MinBase:           f64(180_000),
		StrictPay:         true,
		PayUnverifiedURLs: plan.Unverified,
		Limit:             50,
	})
	if len(res.FinalJobs) != 0 || res.MatchedTotal != 0 {
		t.Fatalf("strictPay returned %d jobs (matched %d), want 0: every posting's pay is unknown", len(res.FinalJobs), res.MatchedTotal)
	}
	if res.PayUnknownExcludedCount != len(cands) {
		t.Fatalf("PayUnknownExcludedCount = %d, want %d (all matching postings)", res.PayUnknownExcludedCount, len(cands))
	}
	if res.PayUnverifiedCount != 11 {
		t.Fatalf("PayUnverifiedCount = %d, want the 11 excluded postings past the enrichment limit", res.PayUnverifiedCount)
	}
	if res.PayUnknownCount == nil || *res.PayUnknownCount != 0 {
		t.Fatalf("PayUnknownCount = %v, want 0 returned pay-unknown postings", res.PayUnknownCount)
	}
	note := strings.Join(res.Notes, " ")
	if !strings.Contains(note, fmt.Sprintf("excluded %d matching posting(s)", len(cands))) || !strings.Contains(note, "11 of them") {
		t.Fatalf("notes %q must say how many postings strictPay excluded and how many were past the enrichment limit", res.Notes)
	}

	// A verified posting with qualifying pay is the only one returned, unflagged.
	collected[0].Pay = &NormalizedPay{Min: f64(190_000), Max: f64(230_000), Currency: "USD", Basis: PayBasisBase, Period: "year"}
	res = FilterAndRankJobs(FilterAndRankParams{
		Collected: collected, Query: "Staff Platform Engineer", MinBase: f64(180_000), StrictPay: true,
		PayUnverifiedURLs: plan.Unverified, Limit: 50,
	})
	if len(res.FinalJobs) != 1 || res.FinalJobs[0].URL != collected[0].URL || res.FinalJobs[0].PayUnknown || res.FinalJobs[0].PayVerified != nil {
		t.Fatalf("want only the verified posting, unflagged; got %d jobs: %+v", len(res.FinalJobs), res.FinalJobs)
	}
	if res.PayUnknownExcludedCount != len(cands)-1 {
		t.Fatalf("PayUnknownExcludedCount = %d, want %d", res.PayUnknownExcludedCount, len(cands)-1)
	}

	// Without strictPay, pay-unknown postings are still returned flagged payUnknown and no exclusion note is made.
	res = FilterAndRankJobs(FilterAndRankParams{
		Collected: collected, Query: "Staff Platform Engineer", MinBase: f64(180_000), PayUnverifiedURLs: plan.Unverified, Limit: 50,
	})
	if len(res.FinalJobs) != len(cands) || res.PayUnknownExcludedCount != 0 || len(res.Notes) != 0 {
		t.Fatalf("non-strict: got %d jobs, excluded %d, notes %v; want %d, 0, none", len(res.FinalJobs), res.PayUnknownExcludedCount, res.Notes, len(cands))
	}
}

// Live v2.8.45 shape: postings that are payUnknown (no pay listed) plus non-USD pay are all excluded under strictPay.
func TestFilterAndRank_StrictPayExcludesNonUSDAndMissingPay(t *testing.T) {
	collected := []StructuredJobRecord{
		{Title: "Senior Engineer", Company: "SynthGrid", URL: "https://boards.example-ats.test/synthgrid/jobs/1"},
		{Title: "Staff Engineer", Company: "SynthGrid", URL: "https://boards.example-ats.test/synthgrid/jobs/2",
			Pay: &NormalizedPay{Min: f64(170_000), Max: f64(200_000), Currency: "EUR", Basis: PayBasisBase, Period: "year"}},
		{Title: "Principal Engineer", Company: "SynthGrid", URL: "https://boards.example-ats.test/synthgrid/jobs/3",
			Pay: &NormalizedPay{Min: f64(160_000), Max: f64(210_000), Currency: "USD", Basis: PayBasisBase, Period: "year"}},
	}
	res := FilterAndRankJobs(FilterAndRankParams{
		Collected: collected, Query: "Engineer", MinBase: f64(150_000), StrictPay: true, Limit: 20,
	})
	if len(res.FinalJobs) != 1 || res.FinalJobs[0].URL != collected[2].URL {
		t.Fatalf("want only the USD-verified posting, got %+v", res.FinalJobs)
	}
	for _, j := range res.FinalJobs {
		if j.PayUnknown || (j.PayVerified != nil && !*j.PayVerified) {
			t.Fatalf("strictPay returned a pay-unknown posting: %+v", j)
		}
	}
	if res.PayUnknownExcludedCount != 2 || res.PayUnverifiedCount != 0 {
		t.Fatalf("excluded = %d, unverified = %d; want 2, 0", res.PayUnknownExcludedCount, res.PayUnverifiedCount)
	}
	if !strings.Contains(strings.Join(res.Notes, " "), "excluded 2 matching posting(s)") {
		t.Fatalf("notes %q must say 2 postings were excluded", res.Notes)
	}
}
