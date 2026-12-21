package classify

import (
	"iter"
	"strconv"
)

// Summary counts how the requests of a call went.
type Summary struct {
	Total     int            `json:"total"`
	ByOutcome map[string]int `json:"byOutcome"`
	ByStatus  map[string]int `json:"byStatus"`
}

// Summarize counts results, each given as its outcome and its status. One without an outcome is an error.
func Summarize(results iter.Seq2[Outcome, int]) Summary {
	s := Summary{ByOutcome: map[string]int{}, ByStatus: map[string]int{}}
	for outcome, status := range results {
		if outcome == "" {
			outcome = OutcomeError
		}
		s.Total++
		s.ByOutcome[string(outcome)]++
		s.ByStatus[strconv.Itoa(status)]++
	}
	return s
}
