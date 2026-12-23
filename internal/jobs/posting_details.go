package jobs

import (
	"slices"
	"strings"
)

// readPostingDetails opens the pages of matching postings whose board left something out. PlanDetailEnrichment picks
// them; postings past its limit are remembered as not checked for pay.
func (c *call) readPostingDetails() {
	if len(c.details) == 0 {
		return
	}
	params := DetailEnrichPlanParams{Query: c.in.query, Limit: c.in.limit, MinBaseSet: c.in.minBase != nil}
	for _, d := range c.details {
		params.Candidates = append(params.Candidates, DetailEnrichCandidate{
			Group: d.board, Kind: d.kind, URL: d.posting.URL, Title: d.posting.Title, Company: d.posting.Company,
			Snippet: d.posting.Snippet, PayMissing: d.posting.Pay == nil, PassesFilters: c.passesFilters(d.posting),
		})
	}
	plan := PlanDetailEnrichment(params)
	c.payUnchecked.add(plan.Unverified...)
	var urls []string
	for _, i := range plan.Enrich {
		urls = append(urls, c.details[i].posting.URL)
	}
	if c.pages.noBudget {
		for _, u := range urls {
			c.markPayUnchecked(u)
		}
		return
	}
	for group := range slices.Chunk(urls, MaxPagesAtOnce) {
		replies := make([]*PageReply, len(group))
		c.turn.all(len(group), func(i int) { replies[i] = c.page(c.plainPage(group[i], "markdown")) })
		for i, u := range group {
			c.applyDetails(u, replies[i])
		}
	}
}

func (c *call) collectedAt(url string) int {
	return slices.IndexFunc(c.collected, func(r StructuredJobRecord) bool { return strings.EqualFold(r.URL, url) })
}

func (c *call) markPayUnchecked(url string) {
	if i := c.collectedAt(url); i >= 0 && c.collected[i].Pay == nil {
		c.payUnchecked.add(strings.ToLower(c.collected[i].URL))
	}
}

func (c *call) applyDetails(url string, r *PageReply) {
	if r.ContentState == "closed_posting" || (r.Status == 200 && r.ContentState == "soft_404") {
		if i := c.collectedAt(url); i >= 0 {
			c.collected = slices.Delete(c.collected, i, i+1)
		}
		return
	}
	// A maintenance page says nothing about the posting, so the board's row stays as it is.
	if r.ContentState == "temporarily_unavailable" || !r.good() {
		c.markPayUnchecked(url)
		return
	}
	i := c.collectedAt(url)
	if i < 0 {
		return
	}
	row, jp := &c.collected[i], postingOn(url, r)
	if jp == nil {
		jp = &StructuredJobPosting{}
	}
	row.Title = firstNonEmpty(jp.Title, row.Title)
	row.Company = firstNonEmpty(jp.HiringOrganization, row.Company)
	row.EmploymentType = firstNonEmpty(jp.EmploymentType, row.EmploymentType)
	row.ApplyURL = firstNonEmpty(jp.ApplyURL, row.ApplyURL)
	if len(jp.JobLocation) > 0 {
		row.Locations = jp.JobLocation
	}
	if jp.WorkplaceType != "" && jp.WorkplaceType != WorkplaceUnknown {
		row.WorkplaceType = jp.WorkplaceType
	}
	if jp.Pay != nil {
		row.Pay = jp.Pay
	} else if row.Pay == nil {
		row.Pay = payFromText(r.Markdown)
	}
	if jp.DatePosted != "" {
		row.PostedAt, row.PostedLabel = strPtr(jp.DatePosted), ""
	}
	if row.Snippet == "" {
		row.Snippet = trimSnippetUTF16(r.Markdown, 240)
	}
}
