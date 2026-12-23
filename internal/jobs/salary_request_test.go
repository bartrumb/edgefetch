package jobs

import (
	"strings"
	"testing"
)

func TestReadSalaryRequest(t *testing.T) {
	const now = int64(1_800_000_000_000)
	for _, tc := range []struct {
		name  string
		days  any
		wants int
	}{
		{"default", nil, 180}, {"number", 30.0, 30}, {"text", "30", 30}, {"zero", 0.0, 180}, {"negative", -5.0, 180},
		{"part of a day", 0.5, 1}, {"too many", 9999.0, 730}, {"not a number", "soon", 180},
	} {
		r, refusal := ReadSalaryRequest(map[string]any{"title": "Senior Software Engineer", "maxAgeDays": tc.days}, now)
		if refusal != nil || r.Query.MaxAgeDays != tc.wants || r.SinceMs != now-int64(tc.wants)*dayMs {
			t.Errorf("%s: %+v, %v; want %d days", tc.name, r, refusal, tc.wants)
		}
	}
	r, _ := ReadSalaryRequest(map[string]any{
		"title": " Senior Software Engineer ", "company": strings.Repeat("é", 130), "currency": "usdx", "refresh": "yes",
	}, now)
	if r.Title != "Senior Software Engineer" || len([]rune(r.Company)) != 120 || r.Query.Currency != "USD" || r.Refresh || r.Query.Seniority != "senior" {
		t.Errorf("got %+v", r)
	}
	if r, _ := ReadSalaryRequest(map[string]any{"title": "Senior Software Engineer", "seniority": "staff"}, now); r.Query.Seniority != "staff" {
		t.Errorf("seniority = %q", r.Query.Seniority)
	}
	for title, want := range map[string]string{"": "missing_title", "!!!": "unrecognized_title"} {
		if _, refusal := ReadSalaryRequest(map[string]any{"title": title}, now); refusal == nil || refusal.Code != want {
			t.Errorf("%q: refusal %+v, want %s", title, refusal, want)
		}
	}
}

func TestSalaryAnswerAsksForASearchOnce(t *testing.T) {
	r := &SalaryRequest{Query: SalaryQuery{TitleFamily: "software engineer"}}
	if _, search := r.Answer(nil, false); !search {
		t.Error("too few stored ranges must start a jobs search")
	}
	if a, search := r.Answer(nil, true); search || !a.Refreshed || !a.OK {
		t.Errorf("after the search: %+v, search again %v", a, search)
	}
}

func TestSalaryAnswerExposesParsedDecisionsAndNullStatsWhenEmpty(t *testing.T) {
	const now = int64(1_800_000_000_000)
	req, refusal := ReadSalaryRequest(map[string]any{"title": "Chief Mushroom Officer"}, now)
	if refusal != nil {
		t.Fatalf("unexpected refusal: %+v", refusal)
	}
	ans, needs := req.Answer(nil, true)
	if needs {
		t.Fatalf("should not request another search when already refreshed")
	}
	if ans.Matched != 0 || ans.Midpoint != nil || ans.Min != nil || ans.Max != nil || ans.Basis != "" {
		t.Fatalf("empty salary answer must null out percentile blocks and omit basis: %+v", ans)
	}
	if ans.Parsed.RawTitle != "Chief Mushroom Officer" ||
		ans.Parsed.TitleFamily != "mushroom officer" ||
		ans.Parsed.Seniority != "executive" ||
		ans.Parsed.SenioritySource != "title" ||
		ans.Parsed.RefreshedBecause != "thin" {
		t.Fatalf("unexpected parsed metadata: %+v", ans.Parsed)
	}

	reqExplicit, _ := ReadSalaryRequest(map[string]any{"title": "Chief Mushroom Officer", "seniority": "director", "refresh": true}, now)
	ansExplicit, _ := reqExplicit.Answer(nil, true)
	if ansExplicit.Parsed.SenioritySource != "explicit" || ansExplicit.Parsed.RefreshedBecause != "requested" {
		t.Fatalf("expected explicit seniority and requested refresh reason, got %+v", ansExplicit.Parsed)
	}
}
