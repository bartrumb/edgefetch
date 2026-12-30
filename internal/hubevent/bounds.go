package hubevent

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
)

const (
	maxNameBytes         = 64
	maxSummaryBytes      = 320
	maxNestedBytes       = 512 // of a list or an object, which is kept as its JSON text
	maxDetailsBytes      = 4096
	maxMcpPrincipalRunes = 120
	maxMcpUserAgentRunes = 120
	maxMcpMethodRunes    = 80
)

// BoundMcpActivity defaults empty userAgent to "unknown" and bounds principal, userAgent, and method lengths.
func BoundMcpActivity(principal, userAgent, method string) (cleanPrincipal, cleanUA, cleanMethod string) {
	if userAgent == "" {
		userAgent = "unknown"
	}
	return cutRunes(principal, maxMcpPrincipalRunes), cutRunes(userAgent, maxMcpUserAgentRunes), cutRunes(method, maxMcpMethodRunes)
}

func cutRunes(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	n := 0
	for i := range s {
		if n == maxLen {
			return s[:i]
		}
		n++
	}
	return s
}

// Bounded returns the entry as the log keeps it: with simple values only, and no longer than a row may be. Of details that
// are too long, the longest text is shortened first, so that the rest can still be read.
func (e Event) Bounded() Event {
	e.Name, e.Summary = cut(e.Name, maxNameBytes), cut(e.Summary, maxSummaryBytes)
	details := make(map[string]any, len(e.Details))
	for key, value := range e.Details {
		switch v := value.(type) {
		case nil, string, bool, int, int64:
			details[key] = value
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				details[key] = vString(v)
			} else {
				details[key] = v
			}
		default:
			text, err := json.Marshal(value) // only for the dashboard to show
			if err != nil {
				details[key] = "[unmarshalable]"
			} else {
				details[key] = cut(string(text), maxNestedBytes)
			}
		}
	}
	for size(details) > maxDetailsBytes {
		longest, hasLongest := "", false
		for _, key := range slices.Sorted(maps.Keys(details)) {
			if !hasLongest || size(details[key]) > size(details[longest]) {
				longest, hasLongest = key, true
			}
		}
		if text, ok := details[longest].(string); ok && len(text) > maxNameBytes {
			details[longest] = cut(text, len(text)/2)
		} else {
			delete(details, longest)
		}
	}
	e.Details = details
	return e
}

func vString(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	default:
		return "-Inf"
	}
}

func size(value any) int {
	text, err := json.Marshal(value)
	if err != nil {
		return maxDetailsBytes + 1
	}
	return len(text)
}
