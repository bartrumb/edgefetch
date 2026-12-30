package company

import (
	"encoding/json"
	"math"
	"testing"
)

func TestFiniteBoundsHelpers(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0x1p63, -0x1p63 - 2048} {
		if _, ok := finiteInt64(bad); ok {
			t.Errorf("finiteInt64(%v) unexpectedly succeeded", bad)
		}
		if _, ok := finiteInt(bad); ok {
			t.Errorf("finiteInt(%v) unexpectedly succeeded", bad)
		}
	}
	for _, good := range []float64{-0x1p63, -42, 0, 42, math.Nextafter(0x1p63, 0)} {
		if _, ok := finiteInt64(good); !ok {
			t.Errorf("finiteInt64(%v) unexpectedly failed", good)
		}
	}
}

func TestLatestAnnualRevenueRejectsFloatMaxInt64Overflow(t *testing.T) {
	// float64(math.MaxInt64) rounds up to 2^63, which overflows int64 to MinInt64 if cast directly.
	facts := &secCompanyFacts{
		CIK: json.RawMessage(`"0000320193"`),
		Facts: map[string]map[string]json.RawMessage{
			"us-gaap": {
				"Revenues": json.RawMessage(`{"units":{"USD":[
					{"start":"2024-01-01","end":"2024-12-31","val":9223372036854775808,"form":"10-K","filed":"2025-02-01","fy":2024},
					{"start":"2023-01-01","end":"2023-12-31","val":1000000000,"form":"10-K","filed":"2024-02-01","fy":2023}
				]}}`),
			},
		},
	}
	rev := latestAnnualRevenue(facts)
	if rev == nil || rev.Value != 1000000000 || rev.FiscalYear != 2023 {
		t.Fatalf("latestAnnualRevenue = %+v, want 2023 / 1000000000", rev)
	}
}

func TestJSONLDEmployeesAndAnyStringsBounds(t *testing.T) {
	for _, v := range []any{math.NaN(), math.Inf(1), math.Inf(-1), 0.5, float64(1e8)} {
		if got := jsonldEmployees(v); got != 0 {
			t.Errorf("jsonldEmployees(%v) = %d, want 0", v, got)
		}
	}
	if got := anyStrings([]any{"a", "b", "c", "d"}, 2); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("anyStrings = %v, want [a b]", got)
	}
}

func TestMergeWebsiteSkipsInvalidPublicHost(t *testing.T) {
	var s1, s2 wdSnak
	s1.Snaktype = "value"
	s1.Datavalue.Type = "string"
	s1.Datavalue.Value = json.RawMessage(`"https://127.0.0.1/admin"`)
	s2.Snaktype = "value"
	s2.Datavalue.Type = "string"
	s2.Datavalue.Value = json.RawMessage(`"https://acme.example.com/"`)
	ent := &wdEntity{
		Claims: map[string][]wdClaim{
			"P856": {
				{Rank: "preferred", Mainsnak: s1},
				{Rank: "normal", Mainsnak: s2},
			},
		},
	}
	m := &merger{p: &Profile{FieldSources: map[string]string{}}, ent: ent}
	m.mergeWebsite()
	if m.p.Website != "https://acme.example.com/" || m.p.Domain != "acme.example.com" {
		t.Fatalf("got website=%q domain=%q, want acme.example.com", m.p.Website, m.p.Domain)
	}
}
