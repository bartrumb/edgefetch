package jobs

import (
	"sort"
	"strings"
)

// Detail-enrichment limits for one jobs search call. Board listings often omit pay, so the hub fetches
// individual posting pages to fill it in, but only for a bounded number of postings.
const (
	// DetailEnrichGlobalCap is the most posting-detail fetches one jobs call makes across all boards.
	DetailEnrichGlobalCap = 10
	// detailEnrichSmartRecruitersCap is the per-board cap for SmartRecruiters boards.
	detailEnrichSmartRecruitersCap = 8
	// detailEnrichBoardCap is the per-board cap for Workday and lite Greenhouse boards (6 when minBase is set).
	detailEnrichBoardCap        = 5
	detailEnrichBoardCapMinBase = 6
)

// DetailEnrichKindSmartRecruiters marks candidates from a SmartRecruiters board listing.
const DetailEnrichKindSmartRecruiters = "smartrecruiters"

// DetailEnrichCandidate is one posting from a board listing that could be enriched from its detail page.
type DetailEnrichCandidate struct {
	// Group identifies the board the posting came from; per-board caps apply per group.
	Group string `json:"group"`
	// Kind is "smartrecruiters" or empty (Workday / lite Greenhouse detail lookups).
	Kind    string `json:"kind,omitempty"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Company string `json:"company"`
	Snippet string `json:"snippet,omitempty"`
	// PayMissing is true when the listing row has no pay.
	PayMissing bool `json:"payMissing"`
	// PassesFilters is true when the listing row already passes the caller's exclude / remote / location / age filters.
	PassesFilters bool `json:"passesFilters"`
}

// DetailEnrichPlanParams configures PlanDetailEnrichment.
type DetailEnrichPlanParams struct {
	Candidates []DetailEnrichCandidate `json:"candidates"`
	Query      string                  `json:"query"`
	Limit      int                     `json:"limit"`
	MinBaseSet bool                    `json:"minBaseSet"`
}

// DetailEnrichPlan lists which candidates to enrich and which matching postings stay unverified.
type DetailEnrichPlan struct {
	// Enrich holds candidate indices to fetch detail pages for, in priority order.
	Enrich []int `json:"enrich"`
	// Unverified holds lowercased URLs of matching, pay-less postings that did not fit in the limit.
	// Under strictPay, FilterAndRankJobs excludes them and reports how many in PayUnverifiedCount and its notes.
	Unverified []string `json:"unverified"`
}

func detailEnrichGroupCap(kind string, limit int, minBaseSet bool) int {
	capN := detailEnrichBoardCap
	if minBaseSet {
		capN = detailEnrichBoardCapMinBase
	}
	if kind == DetailEnrichKindSmartRecruiters {
		capN = detailEnrichSmartRecruitersCap
	}
	if limit > 0 && limit < capN {
		capN = limit
	}
	return capN
}

// PayVerifyKey normalizes a posting URL for the unverified-pay set.
func PayVerifyKey(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

// PlanDetailEnrichment spends the detail-enrichment limit on matching postings first. Postings that
// already pass every pre-enrichment filter are enriched before ones that do not, ranked by query
// relevance (phrase, then all tokens). Postings whose title and snippet do not match the query are
// never enriched. Matching, pay-less postings that do not fit are returned in Unverified so the
// ranking step can return them as payVerified:false rather than silently excluding them.
func PlanDetailEnrichment(params DetailEnrichPlanParams) DetailEnrichPlan {
	type ranked struct {
		idx  int
		tier int
		rel  int
	}
	seen := make(map[string]bool)
	items := make([]ranked, 0, len(params.Candidates))
	for i, c := range params.Candidates {
		rel := 2
		if params.Query != "" {
			switch MatchesJobQueryRelevance(c.Title, c.Snippet, params.Query) {
			case "phrase":
				rel = 0
			case "all_tokens":
				rel = 1
			default:
				continue
			}
		}
		dk := c.Group + "\x00" + CanonicalJobKey(c.Company, c.Title)
		if c.Kind != DetailEnrichKindSmartRecruiters {
			if seen[dk] {
				continue
			}
			seen[dk] = true
		}
		tier := 0
		if !c.PassesFilters {
			tier = 1
		}
		items = append(items, ranked{idx: i, tier: tier, rel: rel})
	}
	sort.SliceStable(items, func(a, b int) bool {
		if items[a].tier != items[b].tier {
			return items[a].tier < items[b].tier
		}
		return items[a].rel < items[b].rel
	})

	plan := DetailEnrichPlan{Enrich: []int{}, Unverified: []string{}}
	groupUsed := make(map[string]int)
	for _, it := range items {
		c := params.Candidates[it.idx]
		if len(plan.Enrich) < DetailEnrichGlobalCap && groupUsed[c.Group] < detailEnrichGroupCap(c.Kind, params.Limit, params.MinBaseSet) {
			groupUsed[c.Group]++
			plan.Enrich = append(plan.Enrich, it.idx)
			continue
		}
		if c.PassesFilters && c.PayMissing {
			plan.Unverified = append(plan.Unverified, PayVerifyKey(c.URL))
		}
	}
	return plan
}
