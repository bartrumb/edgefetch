package adaptercompile

import (
	"fmt"
	"strings"
)

// maxHintDistance is how many letters a key or value may be off by to be suggested.
const maxHintDistance = 3

// didYouMean returns ` (did you mean "x"?)` for the candidate closest to got, or "".
func didYouMean(got string, candidates []string) string {
	if best := closest(got, candidates); best != "" {
		return fmt.Sprintf(" (did you mean %q?)", best)
	}
	return ""
}

func closest(got string, candidates []string) string {
	lower := strings.ToLower(got)
	if lower == "" {
		return ""
	}
	joined := strings.NewReplacer("_", "", "-", "")
	best, bestScore := "", maxHintDistance+1
	for _, c := range candidates {
		lc := strings.ToLower(c)
		switch {
		case c == got:
			continue
		case lc == lower:
			return c
		}
		score := 1
		if joined.Replace(lc) != joined.Replace(lower) {
			score = editDistance(lower, lc)
		}
		if score < bestScore || (score == bestScore && best != "" && c < best) {
			best, bestScore = c, score
		}
	}
	return best
}

// editDistance is the Levenshtein distance of two short strings.
func editDistance(a, b string) int {
	if len(a) > 128 || len(b) > 128 {
		return maxHintDistance + 1
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr := make([]int, len(b)+1)
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev = curr
	}
	return prev[len(b)]
}
