package jobs

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestJobsFiniteBoundsAndCutoffOverflow(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	if got := safeDaysCutoffMs(nowMs, math.MaxInt); got != math.MinInt64 {
		t.Fatalf("safeDaysCutoffMs(MaxInt) = %d, want MinInt64", got)
	}
	if got := safeDaysCutoffMs(nowMs, 1); got != nowMs-86_400_000 {
		t.Fatalf("safeDaysCutoffMs(1) = %d, want %d", got, nowMs-86_400_000)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0x1p63} {
		if got := wholeNumber(bad); got != nil {
			t.Errorf("wholeNumber(%v) = %v, want nil", bad, *got)
		}
	}
	if got := formatNumberCommas(math.NaN()); got != "0" {
		t.Errorf("formatNumberCommas(NaN) = %q, want 0", got)
	}
	if got := formatNumberCommas(math.Inf(1)); got != "0" {
		t.Errorf("formatNumberCommas(+Inf) = %q, want 0", got)
	}
	if got := formatNumberCommas(-0.1); got != "0" {
		t.Errorf("formatNumberCommas(-0.1) = %q, want 0", got)
	}
	if got := formatNumberCommas(-0x1p63); !strings.HasPrefix(got, "-9,223,372,036,854,775,808") {
		t.Errorf("formatNumberCommas(-2^63) = %q", got)
	}
	if got := formatNumberCommas(1e20); !strings.Contains(got, ",") {
		t.Errorf("formatNumberCommas(1e20) = %q, want comma-grouped digits", got)
	}
}

func TestFilterAndRankJobsOverflowSafe(t *testing.T) {
	days := 1e20
	posted := "2023-11-14T22:00:00.000Z"
	res := FilterAndRankJobs(FilterAndRankParams{
		NowMs:            1_700_000_000_000,
		PostedWithinDays: &days,
		Collected: []StructuredJobRecord{
			{Title: "Engineer", Company: "Acme", URL: "https://acme.example/jobs/1", PostedAt: &posted},
		},
	})
	if res.MatchedTotal != 1 || len(res.FinalJobs) != 1 {
		t.Fatalf("FilterAndRankJobs(PostedWithinDays=1e20) matched %d, want 1", res.MatchedTotal)
	}
	paged := FilterAndRankJobs(FilterAndRankParams{
		NowMs:  1_700_000_000_000,
		Offset: math.MaxInt - 5,
		Limit:  100,
		Collected: []StructuredJobRecord{
			{Title: "Engineer", Company: "Acme", URL: "https://acme.example/jobs/1", PostedAt: &posted},
		},
	})
	if len(paged.FinalJobs) != 0 {
		t.Fatalf("huge offset returned %d jobs, want 0", len(paged.FinalJobs))
	}
}

func TestSalaryPercentileNaNAndParsersOverflow(t *testing.T) {
	if got := SalaryPercentile([]float64{100, 200}, math.NaN()); got != 100 {
		t.Fatalf("SalaryPercentile(NaN) = %v, want 100", got)
	}
	spec := &ATSPreFetchSpec{ID: "lever-board", org: "acme", host: "jobs.lever.co"}
	res := spec.formatLeverBoard(`[{"id":"1","text":"Role","createdAt":1e30}]`)
	if res == nil || len(res.Jobs) != 1 || res.Jobs[0].PostedAt != nil {
		t.Fatalf("formatLeverBoard(1e30) = %+v, want nil PostedAt", res)
	}
	wSpec := &ATSPreFetchSpec{ID: "workable-job", org: "acme/co", jobID: "id 1"}
	wRes := wSpec.formatWorkableJob(`{"title":"Eng","salary":{"salary_from":-10,"salary_to":0}}`, "https://apply.workable.com/acme/j/1/", DefaultHTMLToMD)
	if wRes == nil || wRes.JobPosting == nil {
		t.Fatalf("formatWorkableJob returned nil: %+v", wRes)
	}
	if wRes.JobPosting.Pay != nil {
		t.Fatalf("formatWorkableJob kept invalid salary: %+v", wRes.JobPosting.Pay)
	}
	if !strings.Contains(wRes.JobPosting.ApplyURL, "acme%2Fco") || !strings.Contains(wRes.JobPosting.ApplyURL, "id%201") {
		t.Fatalf("ApplyURL not escaped: %q", wRes.JobPosting.ApplyURL)
	}
	if got := titleWords([]string{"école", "ai"}); got != "École AI" {
		t.Fatalf("titleWords(multibyte) = %q, want École AI", got)
	}
}

func TestMemoryBoardStoreEvictsByLatestRow(t *testing.T) {
	store := NewMemoryBoardStore()
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t0.Add(2 * time.Hour)

	store.SaveKnownBoards(ctx, "refreshed", []KnownBoard{{URL: "https://a.test"}, {URL: "https://b.test"}}, t0)
	// Refresh only index 0 (not the tail row).
	store.SaveKnownBoards(ctx, "refreshed", []KnownBoard{{URL: "https://a.test"}}, t2)
	for i := 0; i < memoryBoardMaxCompanies; i++ {
		store.SaveKnownBoards(ctx, fmt.Sprintf("co-%d", i), []KnownBoard{{URL: "https://x.test"}}, t1)
	}
	if got := store.KnownBoards(ctx, "refreshed", t0.Add(-time.Hour), 5); len(got) == 0 {
		t.Fatal("refreshed company was evicted based on stale tail row instead of latest row")
	}
}
