package jobs

import (
	"fmt"
	"sort"
	"strings"
)

// JobsCoverage states how much of the requested job-board scope a jobs search actually looked at.
type JobsCoverage string

const (
	// CoverageNone means no postings were evaluated, or only those of an unverified guessed board (see
	// GuessedBoardMinPostings): a zero count says nothing about open roles.
	CoverageNone JobsCoverage = "none"
	// CoveragePartial means some boards or candidates were checked but others were skipped, failed, or cut short.
	CoveragePartial JobsCoverage = "partial"
	// CoverageFull means every candidate board was read to the end.
	CoverageFull JobsCoverage = "full"
)

// JobsCoverageInput is what a jobs search knows about its own reach when it builds the response.
type JobsCoverageInput struct {
	PostingsEvaluated   int              `json:"postingsEvaluated"`
	CandidatesChecked   int              `json:"candidatesChecked"`
	RemainingCandidates int              `json:"remainingCandidates"`
	BoardStatuses       []ATSBoardStatus `json:"boardStatuses"`
	TimeBudgetExhausted bool             `json:"timeBudgetExhausted"`
	BudgetExhausted     bool             `json:"budgetExhausted"`
	BoardTruncated      bool             `json:"boardTruncated"`
	// SearchBackendUnavailable is set when every job-board web search the call needed failed or had no provider.
	SearchBackendUnavailable bool `json:"searchBackendUnavailable"`
	// BoardSource is the scoped search's `boardSource` (ClassifyBoardSource): "discovered", "guess", or "".
	BoardSource string `json:"boardSource,omitempty"`
	// BoardVerified is set when a guessed board's slug was confirmed against the company's own domain.
	BoardVerified bool `json:"boardVerified,omitempty"`
	// AtsSearchExpected is set when the call was meant to find company job boards through web search (a query search,
	// not a continuation). Postings from public feeds or Built In alone then cannot make the result `full`.
	AtsSearchExpected bool `json:"atsSearchExpected,omitempty"`
	// SearchWebHits is how many web results the job-board search returned before they were filtered to job-board hosts.
	SearchWebHits int `json:"searchWebHits,omitempty"`
	// SourceFailures names sources the call tried and could not read (for example "builtin:robots",
	// "public_feed:himalayas:error"). Each one is reported and keeps the result from being `full`.
	SourceFailures []string `json:"sourceFailures,omitempty"`
}

// atsDiscoveryReason explains a query search that found no company job boards, so `count: 0` is not read as "no
// such jobs". It says whether the web search returned nothing at all or only results outside supported job boards.
func atsDiscoveryReason(webHits int) string {
	if webHits <= 0 {
		return "Job-board discovery found 0 company boards: the web search returned no results for this query, so no company job board was searched."
	}
	return fmt.Sprintf("Job-board discovery found 0 company boards: the web search returned %d result(s), none on a supported job board, so no company job board was searched.", webHits)
}

// GuessedBoardMinPostings is how many postings an unverified guessed board must yield before its result can count
// toward coverage. A slug guess (boards.greenhouse.io/<name>) that hits a tiny board often belongs to an unrelated
// company with the same slug, so a count of 0 from it says nothing about the company that was asked for.
const GuessedBoardMinPostings = 5

// SearchBackendUnavailableError is the error code for a jobs search that needed web search and had none.
const SearchBackendUnavailableError = "search_backend_unavailable"

// JobsErrorBody is a client-facing jobs error. Its text never names Hub configuration or environment variables.
type JobsErrorBody struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

// JobsCoverageResult carries the coverage verdict, the top-level `complete` flag, and client-facing reasons.
type JobsCoverageResult struct {
	Coverage JobsCoverage `json:"coverage"`
	Complete bool         `json:"complete"`
	Reasons  []string     `json:"reasons"`
	// Error, when set, replaces the whole response: nothing was checked because the search backend was down.
	Failure *JobsErrorBody `json:"failure,omitempty"`
}

func isFailedBoardStatus(st ATSBoardStatus) bool {
	switch st {
	case BoardStatusNotFound, BoardStatusWrongSlug, BoardStatusBlockedOrDown, BoardStatusChallenged, BoardStatusBudgetExhausted:
		return true
	}
	return false
}

// AssessJobsCoverage decides whether a jobs result is `none`, `partial`, or `full`.
//
// A search that evaluated zero postings, or whose only boards were not_found / wrong_slug / challenged / blocked_or_down, has
// coverage `none`: its `count: 0` must not be read as "this company has no matching roles". The same holds for a
// search whose board came only from a slug guess (BoardSource "guess") that is unverified and yielded fewer than
// GuessedBoardMinPostings postings. `complete` is true only
// for `full` coverage, so callers can stop searching only when nothing was skipped.
func AssessJobsCoverage(in JobsCoverageInput) JobsCoverageResult {
	failed := map[ATSBoardStatus]int{}
	for _, st := range in.BoardStatuses {
		if isFailedBoardStatus(st) {
			failed[st]++
		}
	}
	var reasons []string
	if len(failed) > 0 {
		keys := make([]string, 0, len(failed))
		for st := range failed {
			keys = append(keys, string(st))
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%d %s", failed[ATSBoardStatus(k)], k))
		}
		reasons = append(reasons, fmt.Sprintf("Job board(s) could not be read (%s).", strings.Join(parts, ", ")))
	}
	if failed[BoardStatusChallenged] > 0 {
		reasons = append(reasons, "A job board answered with a bot challenge, so it was not read and not retried; its roles may still be open on the company's site.")
	}
	if in.RemainingCandidates > 0 {
		reasons = append(reasons, fmt.Sprintf("%d candidate board(s)/posting(s) were not checked yet; pass `continueCursor` to check them.", in.RemainingCandidates))
	}
	if in.TimeBudgetExhausted {
		reasons = append(reasons, "The time budget ran out before every candidate board was checked.")
	} else if in.BudgetExhausted {
		reasons = append(reasons, "The scrape budget ran out before every candidate board was checked.")
	}
	if in.SearchBackendUnavailable {
		reasons = append(reasons, "The job-board search backend was unavailable, so boards found only through web search were not checked.")
	}
	if in.BoardTruncated {
		reasons = append(reasons, "A job board listing was cut short; pass `nextCursor` to read the rest.")
	}
	if len(in.SourceFailures) > 0 {
		failures := append([]string(nil), in.SourceFailures...)
		sort.Strings(failures)
		reasons = append(reasons, fmt.Sprintf("Some sources could not be read (%s).", strings.Join(failures, ", ")))
	}
	if in.AtsSearchExpected && !in.SearchBackendUnavailable && in.CandidatesChecked <= 0 && len(in.BoardStatuses) == 0 {
		reasons = append(reasons, atsDiscoveryReason(in.SearchWebHits))
	}

	if in.SearchBackendUnavailable && in.PostingsEvaluated <= 0 && in.CandidatesChecked <= 0 {
		return JobsCoverageResult{
			Coverage: CoverageNone,
			Complete: false,
			Reasons:  reasons,
			Failure: &JobsErrorBody{
				OK:        false,
				Error:     SearchBackendUnavailableError,
				Message:   "The job-board search backend is unavailable right now, so no boards could be checked. Retry later, or pass `company` or `domains` to check known boards directly.",
				Retryable: true,
			},
		}
	}
	if in.PostingsEvaluated <= 0 {
		lead := "Coverage none: no job postings were evaluated, so count 0 does not mean there are no matching roles."
		if in.CandidatesChecked <= 0 && len(in.BoardStatuses) == 0 {
			lead = "Coverage none: no job board was found or checked, so count 0 does not mean there are no matching roles."
		}
		return JobsCoverageResult{Coverage: CoverageNone, Complete: false, Reasons: append([]string{lead}, reasons...)}
	}
	if in.BoardSource == BoardSourceGuess && !in.BoardVerified && in.PostingsEvaluated < GuessedBoardMinPostings {
		lead := fmt.Sprintf("Coverage none: the only job board was guessed from the company name and yielded %d posting(s); it could not be confirmed as this company's board, so count 0 does not mean there are no matching roles. Pass `domains` with the company's website to check its own careers page.", in.PostingsEvaluated)
		return JobsCoverageResult{Coverage: CoverageNone, Complete: false, Reasons: append([]string{lead}, reasons...)}
	}
	if len(reasons) > 0 {
		return JobsCoverageResult{
			Coverage: CoveragePartial,
			Complete: false,
			Reasons:  append([]string{"Coverage partial: results cover only part of the requested scope."}, reasons...),
		}
	}
	return JobsCoverageResult{Coverage: CoverageFull, Complete: true, Reasons: []string{}}
}
