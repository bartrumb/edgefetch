package jobs

import (
	"strings"
	"testing"
)

func TestAssessJobsCoverage_FailedBoardIsNone(t *testing.T) {
	for _, st := range []ATSBoardStatus{BoardStatusNotFound, BoardStatusWrongSlug, BoardStatusBlockedOrDown} {
		got := AssessJobsCoverage(JobsCoverageInput{
			CandidatesChecked: 1,
			BoardStatuses:     []ATSBoardStatus{st},
		})
		if got.Coverage != CoverageNone {
			t.Fatalf("status %q: coverage = %q, want none", st, got.Coverage)
		}
		if got.Complete {
			t.Fatalf("status %q: complete = true, want false", st)
		}
		if len(got.Reasons) == 0 || !strings.Contains(strings.Join(got.Reasons, " "), string(st)) {
			t.Fatalf("status %q: reasons %v must name the board status", st, got.Reasons)
		}
	}
}

func TestAssessJobsCoverage_ZeroPostingsEvaluatedIsNone(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{CandidatesChecked: 3, PostingsEvaluated: 0})
	if got.Coverage != CoverageNone || got.Complete {
		t.Fatalf("got %+v, want coverage none and complete false", got)
	}
	if len(got.Reasons) == 0 {
		t.Fatal("coverage none must carry a reason")
	}
}

func TestAssessJobsCoverage_OKBoardIsFull(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{
		CandidatesChecked: 1,
		PostingsEvaluated: 11,
		BoardStatuses:     []ATSBoardStatus{BoardStatusOK},
	})
	if got.Coverage != CoverageFull || !got.Complete {
		t.Fatalf("got %+v, want coverage full and complete true", got)
	}
	if len(got.Reasons) != 0 {
		t.Fatalf("full coverage should not add reasons, got %v", got.Reasons)
	}
}

func TestAssessJobsCoverage_PartialCases(t *testing.T) {
	cases := map[string]JobsCoverageInput{
		"remaining candidates": {PostingsEvaluated: 40, CandidatesChecked: 6, RemainingCandidates: 22},
		"time budget":          {PostingsEvaluated: 40, CandidatesChecked: 6, TimeBudgetExhausted: true},
		"scrape budget":        {PostingsEvaluated: 40, CandidatesChecked: 6, BudgetExhausted: true},
		"board truncated":      {PostingsEvaluated: 100, CandidatesChecked: 1, BoardTruncated: true},
		"one of two boards failed": {
			PostingsEvaluated: 12,
			CandidatesChecked: 2,
			BoardStatuses:     []ATSBoardStatus{BoardStatusOK, BoardStatusBlockedOrDown},
		},
	}
	for name, in := range cases {
		got := AssessJobsCoverage(in)
		if got.Coverage != CoveragePartial {
			t.Errorf("%s: coverage = %q, want partial", name, got.Coverage)
		}
		if got.Complete {
			t.Errorf("%s: complete = true, want false", name)
		}
		if len(got.Reasons) == 0 {
			t.Errorf("%s: partial coverage must carry a reason", name)
		}
	}
}

func TestAssessJobsCoverage_RemainingWithZeroPostingsStaysNone(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{CandidatesChecked: 6, RemainingCandidates: 22})
	if got.Coverage != CoverageNone || got.Complete {
		t.Fatalf("got %+v, want none/false", got)
	}
	if !strings.Contains(strings.Join(got.Reasons, " "), "22") {
		t.Fatalf("reasons %v should report the remaining candidates", got.Reasons)
	}
}

func TestAssessJobsCoverage_SearchBackendUnavailable(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{SearchBackendUnavailable: true})
	if got.Failure == nil {
		t.Fatalf("no candidates and no search backend must be an error, got %+v", got)
	}
	if got.Failure.OK || got.Failure.Error != "search_backend_unavailable" || !got.Failure.Retryable {
		t.Fatalf("error body = %+v, want ok:false error:search_backend_unavailable retryable:true", got.Failure)
	}
	for _, s := range append([]string{got.Failure.Message}, got.Reasons...) {
		up := strings.ToUpper(s)
		if strings.Contains(up, "SERPER") || strings.Contains(up, "SEARXNG") || strings.Contains(up, "_API_KEY") {
			t.Fatalf("client-facing text must not name env vars: %q", s)
		}
	}

	partial := AssessJobsCoverage(JobsCoverageInput{SearchBackendUnavailable: true, PostingsEvaluated: 5, CandidatesChecked: 2})
	if partial.Failure != nil || partial.Coverage != CoveragePartial || partial.Complete {
		t.Fatalf("postings from other sources with search down must be partial, got %+v", partial)
	}
}

// A board found only by slug guessing (boardSource "guess") that yielded a single posting may belong to another
// company with the same slug, so its count 0 must never read as full coverage.
func TestAssessJobsCoverage_GuessedBoardSinglePostingIsNotFull(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{
		CandidatesChecked: 1,
		PostingsEvaluated: 1,
		BoardStatuses:     []ATSBoardStatus{BoardStatusOK},
		BoardSource:       BoardSourceGuess,
	})
	if got.Coverage != CoverageNone || got.Complete {
		t.Fatalf("got %+v, want coverage none / complete false for an unverified guessed board", got)
	}
	if !strings.Contains(strings.Join(got.Reasons, " "), "guessed") {
		t.Fatalf("reasons %v must say the board was guessed", got.Reasons)
	}
}

func TestAssessJobsCoverage_GuessedBoardVerification(t *testing.T) {
	// Enough postings to trust the guessed board: it may be full.
	got := AssessJobsCoverage(JobsCoverageInput{
		CandidatesChecked: 1, PostingsEvaluated: GuessedBoardMinPostings,
		BoardStatuses: []ATSBoardStatus{BoardStatusOK}, BoardSource: BoardSourceGuess,
	})
	if got.Coverage != CoverageFull || !got.Complete {
		t.Fatalf("guessed board with %d postings: got %+v, want full", GuessedBoardMinPostings, got)
	}
	// Slug confirmed against the company's domain: a small board may be full.
	got = AssessJobsCoverage(JobsCoverageInput{
		CandidatesChecked: 1, PostingsEvaluated: 1,
		BoardStatuses: []ATSBoardStatus{BoardStatusOK}, BoardSource: BoardSourceGuess, BoardVerified: true,
	})
	if got.Coverage != CoverageFull {
		t.Fatalf("verified guessed board: got %+v, want full", got)
	}
	// A discovered (first-party linked) board is unaffected by the threshold.
	got = AssessJobsCoverage(JobsCoverageInput{
		CandidatesChecked: 1, PostingsEvaluated: 1,
		BoardStatuses: []ATSBoardStatus{BoardStatusOK}, BoardSource: BoardSourceDiscovered,
	})
	if got.Coverage != CoverageFull {
		t.Fatalf("discovered board: got %+v, want full", got)
	}
	// Below the threshold an unverified guessed board is none even when it would otherwise be partial.
	got = AssessJobsCoverage(JobsCoverageInput{
		CandidatesChecked: 2, PostingsEvaluated: 2, RemainingCandidates: 3, BoardSource: BoardSourceGuess,
	})
	if got.Coverage != CoverageNone || got.Complete {
		t.Fatalf("small guessed board with remaining candidates: got %+v, want none", got)
	}
}

func TestAssessJobsCoverageNamesBotChallenge(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{CandidatesChecked: 1, BoardStatuses: []ATSBoardStatus{BoardStatusChallenged}})
	if got.Coverage != CoverageNone || got.Complete {
		t.Fatalf("coverage = %q complete = %v, want none/false", got.Coverage, got.Complete)
	}
	if joined := strings.Join(got.Reasons, "\n"); !strings.Contains(joined, "1 challenged") || !strings.Contains(joined, "bot challenge") {
		t.Fatalf("reasons do not name the challenge: %q", joined)
	}
}

// Field report 2026-12-15: a query search that only read public feeds returned `coverage: "full"`.
func TestAssessJobsCoverage_FeedsOnlyWithoutBoardDiscoveryIsPartial(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{PostingsEvaluated: 120, AtsSearchExpected: true, SearchWebHits: 7})
	if got.Coverage != CoveragePartial || got.Complete {
		t.Fatalf("got %+v, want partial and not complete", got)
	}
	joined := strings.Join(got.Reasons, " ")
	if !strings.Contains(joined, "found 0 company boards") || !strings.Contains(joined, "7 result(s)") {
		t.Fatalf("reasons %v must say discovery found no boards out of 7 web results", got.Reasons)
	}
}

func TestAssessJobsCoverage_NoneSaysWhySearchFoundNothing(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{AtsSearchExpected: true})
	if got.Coverage != CoverageNone {
		t.Fatalf("coverage = %q, want none", got.Coverage)
	}
	if !strings.Contains(strings.Join(got.Reasons, " "), "returned no results") {
		t.Fatalf("reasons %v must say the web search returned nothing", got.Reasons)
	}
}

func TestAssessJobsCoverage_SourceFailureIsReportedAndNotFull(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{
		PostingsEvaluated: 40,
		CandidatesChecked: 2,
		BoardStatuses:     []ATSBoardStatus{BoardStatusOK, BoardStatusOK},
		SourceFailures:    []string{"builtin:robots"},
	})
	if got.Coverage != CoveragePartial || got.Complete {
		t.Fatalf("got %+v, want partial", got)
	}
	if !strings.Contains(strings.Join(got.Reasons, " "), "builtin:robots") {
		t.Fatalf("reasons %v must name the failed source", got.Reasons)
	}
}

func TestAssessJobsCoverage_CompanyScopeWithBoardsIsUnaffected(t *testing.T) {
	got := AssessJobsCoverage(JobsCoverageInput{
		PostingsEvaluated: 30,
		CandidatesChecked: 1,
		BoardStatuses:     []ATSBoardStatus{BoardStatusOK},
		AtsSearchExpected: true,
	})
	if got.Coverage != CoverageFull || !got.Complete {
		t.Fatalf("got %+v, want full", got)
	}
}
