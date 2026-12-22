package hostgaps

import "testing"

func TestRead(t *testing.T) {
	const now = int64(100 * dayMs)
	for _, tc := range []struct {
		days, limit, unadapted any
		want                   Asked
	}{
		{nil, nil, nil, Asked{Days: 7, SinceMs: 93 * dayMs, Limit: 25, MostRows: 25}},
		{"0", "1000", "1", Asked{Days: 1, SinceMs: 99 * dayMs, Limit: 100, OnlyUnadapted: true, MostRows: 250}},
		{"400", "x", "no", Asked{Days: 90, SinceMs: 10 * dayMs, Limit: 25, MostRows: 25}},
	} {
		if got := Read(tc.days, tc.limit, tc.unadapted, now); got != tc.want {
			t.Errorf("Read(%v, %v, %v) = %+v, want %+v", tc.days, tc.limit, tc.unadapted, got, tc.want)
		}
	}
}

func TestList(t *testing.T) {
	hosts := []Host{
		{Host: "fine.example", TotalFetches: 10},
		{Host: "failed-once.example", TotalFetches: 10, NonOKCount: 1},
		{Host: "failing.example", TotalFetches: 10, NonOKCount: 4},
		{Host: "jobs.ashbyhq.com", TotalFetches: 40, BrowserFallbacks: 2, BrowserMsTotal: 16_000},
		{Host: "Portal.Example.", TotalFetches: 18, BrowserFallbacks: 15, BrowserMsTotal: 142_000, AvgDurationMs: 8100.4},
		{Host: "<script>.example", BrowserFallbacks: 9, BrowserMsTotal: 1e9},
		{Host: "localhost", BrowserFallbacks: 9, BrowserMsTotal: 1e9},
	}
	got := List(hosts, Asked{Limit: 10})
	if len(got) != 3 || got[0].Host != "portal.example" || got[1].Host != "jobs.ashbyhq.com" || got[2].Host != "failing.example" {
		t.Fatalf("got %+v", got)
	}
	if g := got[0]; g.BrowserSharePct != 83.3 || g.AvgDurationMs != 8100 || g.HasAdapter || g.ProposeCommand != "edgefetch adapter-where https://portal.example" {
		t.Errorf("got %+v", g)
	}
	if g := got[1]; !g.HasAdapter || g.MatchedAdapterID != "ashby" || g.ProposeCommand != "" {
		t.Errorf("got %+v", g)
	}
	if got := List(hosts, Asked{Limit: 1, OnlyUnadapted: true}); len(got) != 1 || got[0].Host != "portal.example" {
		t.Errorf("unadapted: %+v", got)
	}
}
