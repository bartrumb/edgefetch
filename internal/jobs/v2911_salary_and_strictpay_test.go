package jobs

import "testing"

func TestV2911EngineerSpecialtyNormalizationAndCounts(t *testing.T) {
	cases := []struct {
		title      string
		wantFamily string
		wantSen    string
	}{
		{"Sr. Engineer, Design Quality Assurance", "qa engineer", "senior"},
		{"Senior Engineer, Mechanical", "mechanical engineer", "senior"},
		{"Senior Engineer, AI Engineering", "machine learning engineer", "senior"},
		{"Senior Engineer, Austin", "software engineer", "senior"},
	}
	for _, tc := range cases {
		fam, sen := NormalizeTitleFamily(tc.title)
		if fam != tc.wantFamily || sen != tc.wantSen {
			t.Errorf("NormalizeTitleFamily(%q) = (%q, %q), want (%q, %q)", tc.title, fam, sen, tc.wantFamily, tc.wantSen)
		}
	}

	rep := AggregateSalaries([]SalaryObservation{
		{
			URL: "https://boards.greenhouse.io/acme/jobs/1", TitleRaw: "Senior Software Engineer",
			TitleFamily: "software engineer", Seniority: "senior", CompanyKey: "acme", Company: "Acme",
			LocationBucket: "san-francisco", Country: "US", Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase,
			Min: 180000, Max: 220000, MinAnnual: 180000, MaxAnnual: 220000, Source: "greenhouse", SeenAt: 1700000000000,
		},
		{
			URL: "https://boards.greenhouse.io/acme/jobs/2", TitleRaw: "Senior Software Engineer",
			TitleFamily: "software engineer", Seniority: "senior", CompanyKey: "acme", Company: "Acme",
			LocationBucket: "new-york", Country: "US", Currency: "USD", Period: PayPeriodYear, Basis: PayBasisBase,
			Min: 180000, Max: 220000, MinAnnual: 180000, MaxAnnual: 220000, Source: "greenhouse", SeenAt: 1700000000000,
		},
	}, SalaryQuery{TitleFamily: "software engineer", NowMs: 1700000001000})
	if rep.Counts == nil || rep.Counts.RawObservations != 2 || rep.Counts.UniqueURLs != 2 || rep.Counts.DedupedPostings != 2 || rep.Counts.MatchedClusters != 1 {
		t.Fatalf("unexpected SalaryReport.Counts: %+v", rep.Counts)
	}
}
