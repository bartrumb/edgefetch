package extract

import "testing"

func TestListAdaptersNormalizesCategoryAndCountsCategories(t *testing.T) {
	all := ListAdapters("")
	if len(all) == 0 {
		t.Fatal("expected non-empty adapter list")
	}

	jobsLower := ListAdapters("jobs")
	jobsTrimmed := ListAdapters("  JOBS  ")
	if len(jobsLower) == 0 {
		t.Fatal("expected at least one jobs adapter")
	}
	if len(jobsTrimmed) != len(jobsLower) {
		t.Fatalf("ListAdapters(\"  JOBS  \") len = %d, want %d", len(jobsTrimmed), len(jobsLower))
	}

	counts := CountAdapterCategories(all)
	if counts["jobs"] != len(jobsLower) {
		t.Fatalf("CountAdapterCategories(all)[\"jobs\"] = %d, want %d", counts["jobs"], len(jobsLower))
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	if total != len(all) {
		t.Fatalf("sum of category counts = %d, want %d", total, len(all))
	}
}
