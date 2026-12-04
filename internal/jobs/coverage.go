package jobs

import (
	"fmt"
	"sort"
	"strings"
)

// JobsCoverage states how much of the requested job-board scope a jobs search actually looked at.
type JobsCoverage string

const (
	// CoverageNone means no postings were evaluated: a zero count says nothing about open roles.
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
}

// JobsCoverageResult carries the coverage verdict, the top-level `complete` flag, and client-facing reasons.
type JobsCoverageResult struct {
	Coverage JobsCoverage `json:"coverage"`
	Complete bool         `json:"complete"`
	Reasons  []string     `json:"reasons"`
}

func isFailedBoardStatus(st ATSBoardStatus) bool {
	switch st {
	case BoardStatusNotFound, BoardStatusWrongSlug, BoardStatusBlockedOrDown, BoardStatusBudgetExhausted:
		return true
	}
	return false
}

// AssessJobsCoverage decides whether a jobs result is `none`, `partial`, or `full`.
//
// A search that evaluated zero postings, or whose only boards were not_found / wrong_slug / blocked_or_down, has
// coverage `none`: its `count: 0` must not be read as "this company has no matching roles". `complete` is true only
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
	if in.RemainingCandidates > 0 {
		reasons = append(reasons, fmt.Sprintf("%d candidate board(s)/posting(s) were not checked yet; pass `continueCursor` to check them.", in.RemainingCandidates))
	}
	if in.TimeBudgetExhausted {
		reasons = append(reasons, "The time budget ran out before every candidate board was checked.")
	} else if in.BudgetExhausted {
		reasons = append(reasons, "The scrape budget ran out before every candidate board was checked.")
	}
	if in.BoardTruncated {
		reasons = append(reasons, "A job board listing was cut short; pass `nextCursor` to read the rest.")
	}

	if in.PostingsEvaluated <= 0 {
		lead := "Coverage none: no job postings were evaluated, so count 0 does not mean there are no matching roles."
		if in.CandidatesChecked <= 0 && len(in.BoardStatuses) == 0 {
			lead = "Coverage none: no job board was found or checked, so count 0 does not mean there are no matching roles."
		}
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
