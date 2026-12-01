package hubstore

import (
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// searchHealth is this process's provider circuits and search spend (the self-hosted hub has one process, so memory is
// the whole picture; spend restarts at zero after a restart).
type searchHealth struct {
	mu       sync.Mutex
	breakers map[string]websearch.BreakerState
	// spend is USD by day ("2006-01-02") then provider.
	spend map[string]map[string]float64
	calls map[string]map[string]int
}

var health = &searchHealth{
	breakers: map[string]websearch.BreakerState{},
	spend:    map[string]map[string]float64{},
	calls:    map[string]map[string]int{},
}

func (h *searchHealth) snapshot() map[string]websearch.BreakerState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return maps.Clone(h.breakers)
}

func (h *searchHealth) store(states map[string]websearch.BreakerState) {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.Copy(h.breakers, states)
}

// record updates a provider's circuit and spend after a call, returning the circuit label.
func (h *searchHealth) record(c websearch.CallRecord, now time.Time) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	failed := c.Code != "" || websearch.SoftFailure(c)
	next := websearch.BreakerRecord(h.breakers[c.Provider], failed, now.UnixMilli())
	h.breakers[c.Provider] = next
	day := now.UTC().Format("2006-01-02")
	if h.spend[day] == nil {
		h.spend[day], h.calls[day] = map[string]float64{}, map[string]int{}
	}
	h.spend[day][c.Provider] += c.CostUSD
	h.calls[day][c.Provider]++
	return websearch.BreakerLabel(next, now.UnixMilli())
}

// monthSpent is this calendar month's spend by provider.
func (h *searchHealth) monthSpent(now time.Time) map[string]float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	prefix := now.UTC().Format("2006-01")
	out := map[string]float64{}
	for day, byProv := range h.spend {
		if len(day) >= 7 && day[:7] == prefix {
			for p, v := range byProv {
				out[p] += v
			}
		}
	}
	return out
}

// SearchSpendDay is one day's spend for one provider.
type SearchSpendDay struct {
	Day      string  `json:"day"`
	Provider string  `json:"provider"`
	Calls    int     `json:"calls"`
	CostUSD  float64 `json:"costUsd"`
}

// SearchSpend returns spend per provider per day for the last `days` days, newest first.
func SearchSpend(days int, now time.Time) []SearchSpendDay {
	health.mu.Lock()
	defer health.mu.Unlock()
	cutoff := now.UTC().AddDate(0, 0, -max(1, days)+1).Format("2006-01-02")
	out := []SearchSpendDay{}
	for day, byProv := range health.spend {
		if day < cutoff {
			continue
		}
		for p, v := range byProv {
			out = append(out, SearchSpendDay{Day: day, Provider: p, Calls: health.calls[day][p], CostUSD: v})
		}
	}
	slices.SortFunc(out, func(a, b SearchSpendDay) int {
		if a.Day != b.Day {
			if a.Day > b.Day {
				return -1
			}
			return 1
		}
		if a.Provider < b.Provider {
			return -1
		}
		return 1
	})
	return out
}
