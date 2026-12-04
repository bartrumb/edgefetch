package jobs

import "testing"

func TestPlanFallbackSearchIsOptIn(t *testing.T) {
	base := FallbackSearchPlanInput{Coverage: CoverageNone, Company: "Examplecorp", Query: "Platform Engineer"}
	if p := PlanFallbackSearch(base); p.Run {
		t.Fatalf("fallback search must be off by default, got %+v", p)
	}
	base.Enabled = true
	p := PlanFallbackSearch(base)
	if !p.Run || p.Query != "Examplecorp Platform Engineer careers" || p.Limit != FallbackSearchMaxLeads {
		t.Fatalf("opted-in coverage none: got %+v", p)
	}
	for _, cov := range []JobsCoverage{CoveragePartial, CoverageFull} {
		in := base
		in.Coverage = cov
		if PlanFallbackSearch(in).Run {
			t.Fatalf("coverage %s must not trigger the fallback", cov)
		}
	}
}

func TestPlanFallbackSearchUsesDomainWhenNoCompany(t *testing.T) {
	p := PlanFallbackSearch(FallbackSearchPlanInput{Enabled: true, Coverage: CoverageNone, Query: "  data   engineer ", Domains: []string{"https://www.example.com/careers"}})
	if !p.Run || p.Query != "example.com data engineer careers" {
		t.Fatalf("got %+v", p)
	}
	if PlanFallbackSearch(FallbackSearchPlanInput{Enabled: true, Coverage: CoverageNone}).Run {
		t.Fatal("no company, domain or query must not search")
	}
}

func TestBuildUnverifiedLeadsFlagsAndFilters(t *testing.T) {
	leads := BuildUnverifiedLeads([]FallbackSearchHit{
		{Title: "Careers at Examplecorp", URL: "https://careers.example.com/jobs#top", Snippet: "Open roles"},
		{Title: "dup", URL: "https://careers.example.com/jobs"},
		{Title: "insecure", URL: "http://careers.example.com/other"},
		{Title: "creds", URL: "https://user:pw@example.com/x"},
		{Title: "", URL: "https://jobs.example.org/role/1", Description: "  Role   description "},
		{Title: "bad", URL: "::not a url"},
	}, 0)
	if len(leads) != 2 {
		t.Fatalf("want 2 leads, got %d: %+v", len(leads), leads)
	}
	for _, l := range leads {
		if l.Verified || l.Source != "web_search" {
			t.Fatalf("every lead must be unverified web_search: %+v", l)
		}
	}
	if leads[0].URL != "https://careers.example.com/jobs" || leads[1].Title != "jobs.example.org" || leads[1].Snippet != "Role description" {
		t.Fatalf("unexpected leads: %+v", leads)
	}
	if got := BuildUnverifiedLeads(nil, 5); got == nil || len(got) != 0 {
		t.Fatalf("no hits must give an empty, non-nil slice, got %#v", got)
	}
}
