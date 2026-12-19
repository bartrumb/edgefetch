package hubstore

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// providerHealth is shared by all searches of this hub.
var providerHealth websearch.Health

// searchSpend counts what the searches of this process cost, by day ("2006-01-02") and provider. It restarts at zero
// with the process.
type searchSpend struct {
	mu   sync.Mutex
	days map[string]map[string]providerDay
}

type providerDay struct {
	calls int
	usd   float64
}

var spend = &searchSpend{days: map[string]map[string]providerDay{}}

func (s *searchSpend) add(calls []websearch.ProviderSpend, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	day := now.UTC().Format("2006-01-02")
	if s.days[day] == nil {
		s.days[day] = map[string]providerDay{}
	}
	for _, c := range calls {
		d := s.days[day][c.Provider]
		s.days[day][c.Provider] = providerDay{d.calls + 1, d.usd + c.CostUSD}
	}
}

// month is this calendar month's spend by provider.
func (s *searchSpend) month(now time.Time) map[string]float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	month := now.UTC().Format("2006-01")
	out := map[string]float64{}
	for day, providers := range s.days {
		if strings.HasPrefix(day, month) {
			for id, d := range providers {
				out[id] += d.usd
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
	spend.mu.Lock()
	defer spend.mu.Unlock()
	cutoff := now.UTC().AddDate(0, 0, -max(1, days)+1).Format("2006-01-02")
	out := []SearchSpendDay{}
	for day, byProv := range spend.days {
		if day < cutoff {
			continue
		}
		for p, d := range byProv {
			out = append(out, SearchSpendDay{Day: day, Provider: p, Calls: d.calls, CostUSD: d.usd})
		}
	}
	slices.SortFunc(out, func(a, b SearchSpendDay) int {
		return cmp.Or(cmp.Compare(b.Day, a.Day), cmp.Compare(a.Provider, b.Provider))
	})
	return out
}
