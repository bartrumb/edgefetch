package jobs

import (
	"fmt"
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

// TestFilterAndRank_StrictPayKeepsUnverifiedMatches is the R5 regression: 11 matching postings past the
// detail-enrichment limit used to be excluded under strictPay, so the call answered count 0.
func TestFilterAndRank_StrictPayKeepsUnverifiedMatches(t *testing.T) {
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
	if len(res.FinalJobs) != 11 {
		t.Fatalf("strictPay returned %d jobs, want the 11 unverified matches (not 0)", len(res.FinalJobs))
	}
	if res.PayUnverifiedCount != 11 {
		t.Fatalf("PayUnverifiedCount = %d, want 11", res.PayUnverifiedCount)
	}
	for _, j := range res.FinalJobs {
		if j.PayVerified == nil || *j.PayVerified {
			t.Fatalf("%s: payVerified = %v, want false", j.URL, j.PayVerified)
		}
	}
	for i, ri := range res.FinalIndices {
		if ri.PayVerified == nil || *ri.PayVerified {
			t.Fatalf("finalIndices[%d].payVerified = %v, want false", i, ri.PayVerified)
		}
	}

	// Verified postings with qualifying pay rank ahead and carry no payVerified flag.
	collected[0].Pay = &NormalizedPay{Min: f64(190_000), Max: f64(230_000), Currency: "USD", Basis: PayBasisBase, Period: "year"}
	res = FilterAndRankJobs(FilterAndRankParams{
		Collected: collected, Query: "Staff Platform Engineer", MinBase: f64(180_000), StrictPay: true,
		PayUnverifiedURLs: plan.Unverified, Limit: 50,
	})
	if len(res.FinalJobs) != 12 || res.FinalJobs[0].URL != collected[0].URL || res.FinalJobs[0].PayVerified != nil {
		t.Fatalf("want 12 jobs with the verified posting first and unflagged; got %d, first %+v", len(res.FinalJobs), res.FinalJobs[0])
	}

	// Without the unverified set (old behaviour), strictPay still excludes pay-less postings.
	res = FilterAndRankJobs(FilterAndRankParams{
		Collected: collected[1:], Query: "Staff Platform Engineer", MinBase: f64(180_000), StrictPay: true, Limit: 50,
	})
	if len(res.FinalJobs) != 0 || res.PayUnverifiedCount != 0 {
		t.Fatalf("checked postings with no pay must stay excluded under strictPay; got %d", len(res.FinalJobs))
	}
}
