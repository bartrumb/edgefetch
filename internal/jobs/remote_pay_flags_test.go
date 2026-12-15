package jobs

import "testing"

// Field report 2026-12-15, with the live Ashby feed checked: Temporal's SF-located roles are explicitly
// workplaceType "Remote" (their description says remote in the US or Canada) and must stay; hybrid postings that list
// "Remote" among their locations must not pass `remote: true` unless the caller opts in.
func TestRemoteBasisFor(t *testing.T) {
	cases := []struct {
		name          string
		job           StructuredJobRecord
		includeHybrid bool
		want          string
	}{
		{"ats remote with office city", StructuredJobRecord{WorkplaceType: WorkplaceRemote, Locations: []string{"San Francisco, California"}}, false, "workplace_type"},
		{"hybrid listing remote", StructuredJobRecord{WorkplaceType: WorkplaceHybrid, Locations: []string{"San Francisco, CA", "Remote"}}, false, ""},
		{"hybrid listing remote, opted in", StructuredJobRecord{WorkplaceType: WorkplaceHybrid, Locations: []string{"Remote"}}, true, "hybrid"},
		{"hybrid without remote location, opted in", StructuredJobRecord{WorkplaceType: WorkplaceHybrid, Locations: []string{"New York"}}, true, ""},
		{"onsite listing remote", StructuredJobRecord{WorkplaceType: WorkplaceOnsite, Locations: []string{"Remote"}}, true, ""},
		{"unknown type, remote location", StructuredJobRecord{WorkplaceType: WorkplaceUnknown, Locations: []string{"Remote - US"}}, false, "location_text"},
		{"no type, remote location", StructuredJobRecord{Locations: []string{"United States (Remote)"}}, false, "location_text"},
		{"unknown type, office only", StructuredJobRecord{WorkplaceType: WorkplaceUnknown, Locations: []string{"Austin, TX"}}, false, ""},
	}
	for _, c := range cases {
		if got := RemoteBasisFor(c.job, c.includeHybrid); got != c.want {
			t.Errorf("%s: RemoteBasisFor = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestFilterAndRankJobs_RemoteBasisAndCurrencyFlags(t *testing.T) {
	yes := true
	minBase := 240000.0
	usdBase := &NormalizedPay{Min: f64(250000), Max: f64(300000), Currency: "USD", Period: "year", Basis: PayBasisBase}
	cad := &NormalizedPay{Min: f64(250000), Max: f64(320000), Currency: "CAD", Period: "year", Basis: PayBasisBase}
	collected := []StructuredJobRecord{
		{Title: "Forward Deployed Engineer", Company: "A", URL: "https://jobs.ashbyhq.com/a/1", WorkplaceType: WorkplaceRemote, Locations: []string{"San Francisco, California"}, Pay: usdBase},
		{Title: "Forward Deployed Engineer", Company: "B", URL: "https://jobs.ashbyhq.com/b/2", WorkplaceType: WorkplaceHybrid, Locations: []string{"San Francisco", "Remote"}, Pay: usdBase},
		{Title: "Forward Deployed Engineer", Company: "C", URL: "https://jobs.ashbyhq.com/c/3", WorkplaceType: WorkplaceRemote, Locations: []string{"Toronto"}, Pay: cad},
		{Title: "Forward Deployed Engineer", Company: "D", URL: "https://jobs.ashbyhq.com/d/4", WorkplaceType: WorkplaceRemote, Locations: []string{"Remote"}},
	}
	out := FilterAndRankJobs(FilterAndRankParams{
		Collected: collected, Query: "Forward Deployed Engineer", WantRemote: &yes,
		MinBase: &minBase, MinBaseMode: "overlap", Limit: 10, NowMs: 1,
	})
	got := map[string]RankedJobIndex{}
	for _, ri := range out.FinalIndices {
		got[collected[ri.Index].Company] = ri
	}
	if _, ok := got["B"]; ok {
		t.Fatal("a hybrid posting passed remote: true without includeHybrid")
	}
	if ri := got["A"]; ri.RemoteBasis != "workplace_type" || ri.PayUnknown || ri.PayCurrencyMismatch {
		t.Fatalf("A = %+v, want remoteBasis workplace_type and known pay", ri)
	}
	if ri, ok := got["C"]; !ok || !ri.PayCurrencyMismatch || ri.PayUnknown {
		t.Fatalf("C (CAD pay) = %+v ok=%v, want payCurrencyMismatch true and payUnknown false", ri, ok)
	}
	if ri, ok := got["D"]; !ok || !ri.PayUnknown || ri.PayCurrencyMismatch {
		t.Fatalf("D (no pay) = %+v ok=%v, want payUnknown true", ri, ok)
	}
}
