package jobs

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// firstPartyLink reports a board that was found on a page of the company itself.
func firstPartyLink(b *DiscoveredATSBoard) bool {
	return b.DiscoveredFrom != "" && !strings.HasPrefix(b.DiscoveredFrom, "slug-probe:") && !strings.HasPrefix(b.DiscoveredFrom, "search:")
}

func (c *call) rank() FilterAndRankResult {
	var tokens, prefixes stringSet
	if c.in.company != "" {
		tokens.add(c.in.company)
		tokens.add(companyTokens(c.in.company)...)
	}
	for _, d := range c.in.domains {
		tokens.add(d)
		if tenant := workdayTenant(d); tenant != "" {
			tokens.add(tenant)
		}
	}
	for _, b := range c.boards {
		if !firstPartyLink(b) || !usableBoard(b) {
			continue
		}
		if root := boardRootSlug(b.Slug); root != "" {
			tokens.add(root)
		}
		if b.BoardURL != "" {
			prefixes.add(cleanURLKey(b.BoardURL))
		}
	}
	prefixes.add(c.verifiedJobURLs.list...)
	return FilterAndRankJobs(FilterAndRankParams{
		Collected: c.collected, Query: c.in.query,
		// Pages the caller named are in scope whatever company they are for.
		HasCompanyOrDomainScope: c.in.company != "" || len(c.in.domains) > 0,
		AllowedCompanyTokens:    tokens.list, AllowedBoardPrefixes: prefixes.list, ExcludeList: c.in.exclude,
		WantRemote: c.in.remote, GeoLocationsFilter: c.in.places, MinBase: c.in.minBase, MinBaseMode: c.in.minBaseMode,
		Basis: c.in.basis, StrictPay: c.in.strictPay, IncludeHybrid: c.in.includeHybrid, PayUnverifiedURLs: c.payUnchecked.list,
		PostedWithinDays: c.in.postedWithinDays, Limit: c.in.limit, Offset: c.in.offset, NowMs: time.Now().UnixMilli(),
	})
}

// addLimitNotes explains what the call left out, and how to get the rest.
func (c *call) addLimitNotes() {
	if c.boardCut && c.nextCursor != "" && !c.noted("cursor:") {
		if n, err := strconv.Atoi(c.nextCursor); err == nil && n >= 0 && strconv.Itoa(n) == c.nextCursor {
			c.note(fmt.Sprintf("Board listing was cut short; pass `cursor: \"%s\"` (or `boardOffset: %d`) to fetch the next page.", c.nextCursor, n))
		} else {
			c.note(fmt.Sprintf("Board listing was cut short; pass `cursor: \"%s\"` to fetch the next page.", c.nextCursor))
		}
	}
	if c.remaining != nil {
		c.note(fmt.Sprintf("Checked %d candidate job board(s)/posting(s) in this call; %d more remain. "+
			"Pass `cursor` = `continueCursor` with the same query to check the next chunk (no new web search).", c.candidatesDone, c.remaining.size()))
	}
	if c.pages.noTime && !c.noted("Time budget") {
		advice := "Add `company` or `domains` to narrow the search."
		if c.in.scoped {
			advice = "Pass `cursor` (when present) or narrow `query` / `locations` to check the rest."
		}
		c.note(fmt.Sprintf("Time budget (%d s) reached before all candidate boards could be checked; results are partial. %s", c.budgetSeconds(), advice))
	} else if c.pages.noBudget && !c.noted("Scrape budget") {
		c.note(fmt.Sprintf("Scrape budget (%d) exhausted before all candidate boards could be checked.", MaxPagesPerCall))
	}
	if len(c.candidates.list) > 0 || len(c.collected) > 0 || len(c.in.domains) > 0 {
		return
	}
	switch {
	case !c.opts.SearchConfigured:
		c.note("No ATS search results returned: the job-board search backend is unavailable on this Hub.")
	case c.pages.noTime:
		c.note("No ATS job boards were found within the time budget. Add `company` or `domains` to narrow the search.")
	default:
		c.note("Try a broader or differently worded query, or add `company` or `domains` to check known boards directly.")
	}
}

func (c *call) boardList() []DiscoveredATSBoard {
	out := make([]DiscoveredATSBoard, len(c.boards))
	for i, b := range c.boards {
		out[i] = *b
	}
	return out
}

func (c *call) respond() CallResult {
	ranked := c.rank()
	for _, n := range ranked.Notes {
		if !slices.Contains(c.notes, n) {
			c.note(n)
		}
	}
	moreMatches := ranked.MatchedTotal > c.in.offset+len(ranked.FinalJobs)
	if moreMatches {
		nextOffset := c.in.offset + len(ranked.FinalJobs)
		nextMatchCursor := c.matchCursor(nextOffset)
		if c.in.boardOffset > 0 {
			c.note(fmt.Sprintf("Showing %d of %d matching posting(s); pass `cursor: \"%s\"` (or `boardOffset: %d, offset: %d`) for the next page.",
				len(ranked.FinalJobs), ranked.MatchedTotal, nextMatchCursor, c.in.boardOffset, nextOffset))
		} else {
			c.note(fmt.Sprintf("Showing %d of %d matching posting(s); pass `cursor: \"%s\"` (or `offset: %d`) for the next page.",
				len(ranked.FinalJobs), ranked.MatchedTotal, nextMatchCursor, nextOffset))
		}
	}
	c.addLimitNotes()

	boards, boardSource := c.boardList(), ""
	if c.in.scoped {
		boardSource = ClassifyBoardSource(boards, c.in.company != "" && !c.careersHit && len(c.candidates.list) > 0)
	}
	var statuses []ATSBoardStatus
	usable := 0
	for _, b := range boards {
		if b.BoardStatus != "" {
			statuses = append(statuses, b.BoardStatus)
		}
		if b.BoardStatus != BoardStatusNotFound && b.BoardURL != "" {
			usable++
		}
	}
	cov := AssessJobsCoverage(JobsCoverageInput{
		PostingsEvaluated: len(c.collected), CandidatesChecked: len(c.candidates.list), RemainingCandidates: c.remaining.size(),
		BoardStatuses: statuses, TimeBudgetExhausted: c.pages.noTime, BudgetExhausted: c.pages.noBudget, BoardTruncated: c.boardCut,
		SearchBackendUnavailable: c.search.attempts > 0 && c.search.failures == c.search.attempts, BoardSource: boardSource,
		AtsSearchExpected: c.search.ran && !c.directHit && !c.careersHit, SearchWebHits: c.search.hits, SourceFailures: c.sourceFailures,
	})
	if f := cov.Failure; f != nil {
		return CallResult{Status: 503, Mode: "search", Body: map[string]any{
			"ok": f.OK, "error": f.Error, "message": f.Message, "retryable": f.Retryable,
		}}
	}
	var reasons []string
	for _, r := range cov.Reasons {
		if !slices.Contains(c.notes, r) {
			reasons = append(reasons, r)
		}
	}
	c.notes = append(reasons, c.notes...)

	body := map[string]any{
		"ok": true, "query": c.in.query, "sourcesUsed": append([]string{}, c.sources.list...),
		"coverage": string(cov.Coverage), "complete": cov.Complete, "count": len(ranked.FinalJobs),
		"candidatesChecked": len(c.candidates.list), "postingsEvaluated": len(c.collected), "jobs": ranked.FinalJobs,
	}
	c.addSearchDetails(body, ranked, boards, boardSource)
	c.addFallbackLeads(body, cov.Coverage)
	if len(c.notes) > 0 {
		body["notes"] = c.notes
	}
	c.saveKnownBoards(c.in.company, c.learnedBoards)
	return CallResult{
		Status: 200, Body: body, Postings: c.collected, Mode: "search",
		BoardsDiscovered: usable, JobsReturned: len(ranked.FinalJobs), AdapterIDs: c.adapters.list,
	}
}

// addSearchDetails adds the fields that only some answers have.
func (c *call) addSearchDetails(body map[string]any, ranked FilterAndRankResult, boards []DiscoveredATSBoard, boardSource string) {
	if c.in.company != "" {
		body["company"] = c.in.company
	}
	if len(c.in.domains) > 0 {
		body["domains"] = c.in.domains
	}
	if len(c.in.domains) > 0 || len(boards) > 0 {
		body["discoveredBoards"] = boards
	}
	if boardSource != "" {
		body["boardSource"] = boardSource
	}
	if c.in.offset > 0 {
		body["offset"] = c.in.offset
	}
	if c.in.boardOffset > 0 {
		body["boardOffset"] = c.in.boardOffset
	}
	if c.in.basis != "" {
		body["basis"] = c.in.basis
	}
	if c.in.minBase != nil {
		body["minBaseMode"], body["strictPay"], body["payUnknownCount"] = c.in.minBaseMode, c.in.strictPay, 0
		if ranked.PayUnknownCount != nil {
			body["payUnknownCount"] = *ranked.PayUnknownCount
		}
	} else if c.in.strictPay {
		body["strictPay"] = true
	}
	if c.in.strictPay {
		body["payUnknownExcludedCount"] = ranked.PayUnknownExcludedCount
		if ranked.PayUnverifiedCount > 0 {
			body["payUnverifiedCount"] = ranked.PayUnverifiedCount
			body["payEnrichmentIncomplete"] = true
			body["complete"] = false
			if body["coverage"] == string(CoverageFull) {
				body["coverage"] = string(CoveragePartial)
			}
		}
		if ranked.PayCurrencyExcludedCount > 0 {
			body["payCurrencyExcludedCount"] = ranked.PayCurrencyExcludedCount
		}
		if ranked.PayBasisExcludedCount > 0 {
			body["payBasisExcludedCount"] = ranked.PayBasisExcludedCount
		}
	}
	moreMatches := ranked.MatchedTotal > c.in.offset+len(ranked.FinalJobs)
	if c.boardCut || moreMatches {
		body["truncated"] = true
	}
	if moreMatches {
		body["complete"] = false
		body["matchedTotal"] = ranked.MatchedTotal
		body["nextCursor"] = c.matchCursor(c.in.offset + len(ranked.FinalJobs))
	} else if c.nextCursor != "" {
		body["nextCursor"] = c.nextCursor
	}
	if c.pages.noBudget {
		body["budgetExhausted"] = true
	}
	if c.pages.noTime {
		body["timeBudgetExhausted"] = true
	}
	if c.remaining != nil {
		body["continueCursor"], body["remainingCandidates"] = c.remaining.encode(), c.remaining.size()
	}
}

func (c *call) matchCursor(nextMatchOffset int) string {
	if c.in.boardOffset > 0 {
		return "board:" + strconv.Itoa(c.in.boardOffset) + ":match:" + strconv.Itoa(nextMatchOffset)
	}
	return "match:" + strconv.Itoa(nextMatchOffset)
}

// addFallbackLeads runs the web search a caller may ask for when no posting could be read. Its hits are leads beside
// the jobs, never jobs. A search that fails is a warning.
func (c *call) addFallbackLeads(body map[string]any, coverage JobsCoverage) {
	warnings := c.sourceWarnings
	if c.in.fallbackSearch {
		body["fallbackSearch"] = true
	}
	plan := PlanFallbackSearch(FallbackSearchPlanInput{
		Enabled: c.in.fallbackSearch, Coverage: coverage, Company: c.in.company, Query: c.in.query, Domains: c.in.domains,
	})
	if plan.Run {
		body["fallbackRan"] = true
		leads := []UnverifiedLead{}
		if r := c.webSearch(WebSearchRequest{Query: plan.Query, MaxResults: plan.Limit}); r.backendDown() {
			if !slices.Contains(warnings, FallbackSearchWarningBackendUnavailable) {
				warnings = append(warnings, FallbackSearchWarningBackendUnavailable)
			}
		} else {
			rep := BuildUnverifiedLeadsReport(r.Hits, plan.Limit, c.in.company, c.in.domains)
			leads = rep.Leads
			if rep.Dropped > 0 {
				body["leadsDropped"] = rep.Dropped
				body["leadsDroppedReasons"] = rep.DroppedReasons
			}
		}
		body["unverifiedLeads"] = leads
	}
	if coverage == CoverageNone {
		hasLeads := false
		if leads, ok := body["unverifiedLeads"].([]UnverifiedLead); ok && len(leads) > 0 {
			hasLeads = true
		}
		if !hasLeads {
			fallbackAlreadyRan := c.in.fallbackSearch || body["fallbackRan"] == true || body["fallbackSearch"] == true
			if fallbackAlreadyRan {
				if dropped, ok := body["leadsDropped"].(int); ok && dropped > 0 {
					body["suggestion"] = fmt.Sprintf(`No ATS board postings could be read (coverage="none"), and fallback web search found no verified company leads (%d off-topic or redirect hit(s) dropped); pass boardUrl / urls / domains if you know the company's job board.`, dropped)
				} else {
					body["suggestion"] = `No ATS board postings or matching web-search career leads were found (coverage="none"); pass boardUrl / urls / domains if you know the company's job board.`
				}
			} else {
				body["suggestion"] = `No ATS board postings could be read (coverage="none"); retry with fallbackSearch:true for web-search career leads, or pass boardUrl / urls / domains if you know the company's job board.`
			}
		}
	}
	if len(warnings) > 0 {
		body["warnings"] = warnings
	}
}
