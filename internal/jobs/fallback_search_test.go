package jobs

import "testing"

func buildUnverifiedLeadsForCompany(hits []FallbackSearchHit, limit int, company string, domains []string) []UnverifiedLead {
	return BuildUnverifiedLeadsReport(hits, limit, company, domains).Leads
}

func TestPlanFallbackSearchIsOptIn(t *testing.T) {
	base := FallbackSearchPlanInput{Coverage: CoverageNone, Company: "Examplecorp", Query: "Platform Engineer"}
	if p := PlanFallbackSearch(base); p.Run {
		t.Fatalf("fallback search must be off by default, got %+v", p)
	}
	base.Enabled = true
	p := PlanFallbackSearch(base)
	if !p.Run || p.Query != `"Examplecorp" Platform Engineer careers` || p.Limit != FallbackSearchMaxLeads {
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
	if !p.Run || p.Query != `"example.com" data engineer careers` {
		t.Fatalf("got %+v", p)
	}
	if PlanFallbackSearch(FallbackSearchPlanInput{Enabled: true, Coverage: CoverageNone}).Run {
		t.Fatal("no company, domain or query must not search")
	}
}

func TestBuildUnverifiedLeadsFlagsAndFilters(t *testing.T) {
	leads := buildUnverifiedLeadsForCompany([]FallbackSearchHit{
		{Title: "Careers at Examplecorp", URL: "https://careers.example.com/jobs#top", Snippet: "Open roles"},
		{Title: "dup", URL: "https://careers.example.com/jobs"},
		{Title: "insecure", URL: "http://careers.example.com/other"},
		{Title: "creds", URL: "https://user:pw@example.com/x"},
		{Title: "", URL: "https://jobs.example.org/role/1", Description: "  Role   description "},
		{Title: "bad", URL: "::not a url"},
	}, 0, "", nil)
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
	if got := buildUnverifiedLeadsForCompany(nil, 5, "", nil); got == nil || len(got) != 0 {
		t.Fatalf("no hits must give an empty, non-nil slice, got %#v", got)
	}
}

func TestBuildUnverifiedLeadsUnwrapsRedirectsAndDropsOffCompanyNoise(t *testing.T) {
	hits := []FallbackSearchHit{
		// Opaque google.com/goto wrapper without destination URL -> must drop.
		{Title: "Google Goto", URL: "https://www.google.com/goto?id=abc123", Snippet: "NotARealCompanyXYZ123"},
		// Valid google.com/goto?url= wrapper to real company careers page -> unwrap and keep.
		{Title: "NotARealCompanyXYZ123 Careers", URL: "https://www.google.com/goto?url=https%3A%2F%2Fnotarealcompanyxyz123.example%2Fcareers", Snippet: "Join our engineering team"},
		// Valid google.com/url?q= wrapper to private IP -> must drop (SSRF guard).
		{Title: "NotARealCompanyXYZ123 Internal", URL: "https://www.google.com/url?q=https%3A%2F%2F127.0.0.1%2Fcareers"},
		// Generic off-company engineering career directories -> must drop.
		{Title: "Engineering Jobs in Columbus, OH", URL: "https://www.indeed.com/q-engineering-l-columbus-oh-jobs.html", Snippet: "Find engineering careers near you"},
		{Title: "NSPE Job Board", URL: "https://www.nspe.org/resources/career-center", Snippet: "Professional engineers careers"},
		{Title: "O*NET OnLine Engineering", URL: "https://www.onetonline.org/find/career?c=15", Snippet: "Occupational engineering overview"},
	}
	leads := buildUnverifiedLeadsForCompany(hits, 10, "NotARealCompanyXYZ123", nil)
	if len(leads) != 1 || leads[0].URL != "https://notarealcompanyxyz123.example/careers" || leads[0].Verified {
		t.Fatalf("expected only unwrapped company lead, got %+v", leads)
	}
	// When all hits are opaque wrappers or generic directories, result is empty non-nil slice.
	noiseOnly := buildUnverifiedLeadsForCompany(hits[3:], 10, "NotARealCompanyXYZ123", nil)
	if noiseOnly == nil || len(noiseOnly) != 0 {
		t.Fatalf("expected empty non-nil leads for off-company noise, got %#v", noiseOnly)
	}
}

func TestBuildUnverifiedLeadsPreservesSearchCompanyCareersAndWorkdaySubdomains(t *testing.T) {
	hits := []FallbackSearchHit{
		{Title: "Google Careers", URL: "https://www.google.com/about/careers/applications/jobs/results", Snippet: "Explore engineering roles at Google"},
		{Title: "Google Careers Portal", URL: "https://careers.google.com/jobs/", Snippet: "Open roles at Google"},
		{Title: "Google Workday Board", URL: "https://google.wd1.myworkdayjobs.com/en-US/careers", Snippet: "Google careers"},
		{Title: "Google SERP", URL: "https://www.google.com/search?q=google+careers", Snippet: "Google careers"},
		{Title: "Google Opaque Goto", URL: "https://www.google.com/goto?id=xyz", Snippet: "Google careers"},
	}
	leads := buildUnverifiedLeadsForCompany(hits, 10, "Google", nil)
	if len(leads) != 3 {
		t.Fatalf("expected 3 legitimate Google career URLs preserved (SERP & opaque goto dropped), got %d: %+v", len(leads), leads)
	}
	ddg := buildUnverifiedLeadsForCompany([]FallbackSearchHit{
		{Title: "DuckDuckGo Hiring", URL: "https://duckduckgo.com/hiring", Snippet: "Open positions at DuckDuckGo"},
		{Title: "DDG SERP", URL: "https://duckduckgo.com/?q=duckduckgo+hiring", Snippet: "DuckDuckGo hiring"},
	}, 10, "DuckDuckGo", nil)
	if len(ddg) != 1 || ddg[0].URL != "https://duckduckgo.com/hiring" {
		t.Fatalf("expected duckduckgo.com/hiring preserved and SERP dropped, got %+v", ddg)
	}
}

func TestBuildUnverifiedLeadsReportTracksDropReasonsAndStrictCompanyToken(t *testing.T) {
	hits := []FallbackSearchHit{
		{Title: "Google Redirect", URL: "https://www.google.com/goto?id=abc", Snippet: "NotARealCompanyXYZ123"},
		{Title: "Private IP Redirect", URL: "https://www.google.com/url?q=https%3A%2F%2F127.0.0.1%2Fcareers", Snippet: "NotARealCompanyXYZ123"},
		{Title: "Insecure", URL: "http://notarealcompanyxyz123.example/careers", Snippet: "NotARealCompanyXYZ123"},
		{Title: "Generic Directory", URL: "https://careers.example.com/jobs", Snippet: "Engineering roles"},
		{Title: "Valid 1", URL: "https://notarealcompanyxyz123.example/jobs#top", Snippet: "NotARealCompanyXYZ123 careers"},
		{Title: "Valid Dup", URL: "https://notarealcompanyxyz123.example/jobs", Snippet: "NotARealCompanyXYZ123 careers"},
	}
	rep := BuildUnverifiedLeadsReport(hits, 10, "NotARealCompanyXYZ123", nil)
	if len(rep.Leads) != 1 || rep.Leads[0].URL != "https://notarealcompanyxyz123.example/jobs" {
		t.Fatalf("expected 1 kept lead, got %+v", rep.Leads)
	}
	if rep.Dropped != 5 {
		t.Fatalf("expected 5 dropped leads, got %d (%+v)", rep.Dropped, rep.DroppedReasons)
	}
	for reason, want := range map[string]int{
		"redirect_url":          1,
		"non_public_host":       1,
		"non_https_or_invalid":  1,
		"company_token_missing": 1,
		"duplicate":             1,
	} {
		if rep.DroppedReasons[reason] != want {
			t.Errorf("drop reason %q = %d, want %d (all=%+v)", reason, rep.DroppedReasons[reason], want, rep.DroppedReasons)
		}
	}
	// Substring trap regression: example.com must NOT match "Examplecorp".
	trap := BuildUnverifiedLeadsReport([]FallbackSearchHit{
		{Title: "Hit 0", URL: "https://careers.example.com/jobs", Snippet: "Open roles"},
	}, 10, "Examplecorp", nil)
	if len(trap.Leads) != 0 || trap.Dropped != 1 || trap.DroppedReasons["company_token_missing"] != 1 {
		t.Fatalf("expected example.com dropped for Examplecorp, got %+v", trap)
	}
}
