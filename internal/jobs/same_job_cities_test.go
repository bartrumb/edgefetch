package jobs

import (
	"slices"
	"testing"
)

func sameJobInTwoCities() []StructuredJobRecord {
	return []StructuredJobRecord{
		{Title: "Data Engineer", Company: "Example Co", URL: "https://jobs.example.test/1", Locations: []string{"Chicago, IL"}},
		{Title: "Data Engineer", Company: "Example Co", URL: "https://jobs.example.test/2", Locations: []string{"Austin, TX"}},
		{Title: "Data Engineer", Company: "Example Co", URL: "https://jobs.example.test/3", Locations: []string{"chicago, il"}},
	}
}

func TestSameJobInTwoCitiesNamesBoth(t *testing.T) {
	collected := sameJobInTwoCities()
	res := FilterAndRankJobs(FilterAndRankParams{Collected: collected, Query: "Data Engineer", Limit: 10})
	if len(res.FinalJobs) != 1 || res.MatchedTotal != 1 {
		t.Fatalf("got %d jobs of %d, want one", len(res.FinalJobs), res.MatchedTotal)
	}
	if got := res.FinalJobs[0].Locations; !slices.Equal(got, []string{"Chicago, IL", "Austin, TX"}) {
		t.Fatalf("locations = %q", got)
	}
	if len(collected[0].Locations) != 1 {
		t.Fatalf("the caller's posting was changed: %q", collected[0].Locations)
	}
}

func TestSameJobKeepsOnlyCitiesThatPassTheFilters(t *testing.T) {
	res := FilterAndRankJobs(FilterAndRankParams{
		Collected: sameJobInTwoCities(), Query: "Data Engineer", GeoLocationsFilter: []string{"austin"}, Limit: 10,
	})
	if len(res.FinalJobs) != 1 || res.FinalJobs[0].URL != "https://jobs.example.test/2" ||
		!slices.Equal(res.FinalJobs[0].Locations, []string{"Austin, TX"}) {
		t.Fatalf("got %+v", res.FinalJobs)
	}
}
