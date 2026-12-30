package hubstore

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// providerHealth is the default in-memory search health shared when no DataDir/SearchState is configured.
var providerHealth websearch.Health

type providerDay struct {
	Calls int     `json:"calls"`
	USD   float64 `json:"usd"`
}

// ProviderHealthRecord captures persisted search provider success/failure telemetry.
type ProviderHealthRecord struct {
	Provider      string `json:"provider"`
	SuccessCount  int    `json:"successCount"`
	FailureCount  int    `json:"failureCount"`
	LastError     string `json:"lastError,omitempty"`
	LastSuccessAt int64  `json:"lastSuccessAt,omitempty"`
	LastFailureAt int64  `json:"lastFailureAt,omitempty"`
	UpdatedAt     int64  `json:"updatedAt"`
}

type persistedSearchHealthState struct {
	Spend     map[string]map[string]providerDay `json:"spend,omitempty"`
	Providers map[string]ProviderHealthRecord   `json:"providers,omitempty"`
}

// SearchState holds search provider circuit health, per-provider telemetry, and daily spend.
// When created with a non-empty DataDir, spend and provider health persist under `<DataDir>/state/search_health.json`.
type SearchState struct {
	health    *websearch.Health
	mu        sync.Mutex
	dataDir   string
	statePath string
	days      map[string]map[string]providerDay
	providers map[string]ProviderHealthRecord
}

var (
	defaultSearchState = &SearchState{
		health:    &providerHealth,
		days:      map[string]map[string]providerDay{},
		providers: map[string]ProviderHealthRecord{},
	}
	searchStatesByDirMu sync.Mutex
	searchStatesByDir   = map[string]*SearchState{}
)

// NewSearchState initializes a SearchState backed by `<dataDir>/state/search_health.json` when dataDir != "",
// or pure in-memory when dataDir == "".
func NewSearchState(dataDir string) *SearchState {
	st := &SearchState{
		health:    &websearch.Health{},
		days:      map[string]map[string]providerDay{},
		providers: map[string]ProviderHealthRecord{},
	}
	if trimmed := strings.TrimSpace(dataDir); trimmed != "" {
		clean := filepath.Clean(trimmed)
		st.dataDir = clean
		st.statePath = filepath.Join(clean, "state", "search_health.json")
		st.loadLocked()
	}
	return st
}

func searchStateForDir(dataDir string) *SearchState {
	clean := filepath.Clean(strings.TrimSpace(dataDir))
	searchStatesByDirMu.Lock()
	defer searchStatesByDirMu.Unlock()
	if st, ok := searchStatesByDir[clean]; ok {
		return st
	}
	st := NewSearchState(clean)
	searchStatesByDir[clean] = st
	return st
}

func (s *SearchState) loadLocked() {
	if s.statePath == "" {
		return
	}
	raw, err := os.ReadFile(s.statePath)
	if err != nil || len(raw) == 0 {
		return
	}
	var loaded persistedSearchHealthState
	if json.Unmarshal(raw, &loaded) != nil {
		return
	}
	if loaded.Spend != nil {
		s.days = loaded.Spend
	}
	if loaded.Providers != nil {
		s.providers = loaded.Providers
	}
}

func (s *SearchState) saveLocked(now time.Time) {
	if s.statePath == "" {
		return
	}
	cutoff := now.UTC().AddDate(0, 0, -400).Format("2006-01-02")
	for day := range s.days {
		if day < cutoff {
			delete(s.days, day)
		}
	}
	if err := os.MkdirAll(filepath.Dir(s.statePath), 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(persistedSearchHealthState{
		Spend:     s.days,
		Providers: s.providers,
	})
	if err != nil {
		return
	}
	_ = atomicWriteFile(s.statePath, raw)
}

// Health returns the live circuit/pacing health tracker for this state.
func (s *SearchState) Health() *websearch.Health {
	if s == nil || s.health == nil {
		return &providerHealth
	}
	return s.health
}

// AddSpend records provider calls and USD cost for the UTC day of now and persists when DataDir is set.
func (s *SearchState) AddSpend(calls []websearch.ProviderSpend, now time.Time) {
	if s == nil || len(calls) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	day := now.UTC().Format("2006-01-02")
	if s.days[day] == nil {
		s.days[day] = map[string]providerDay{}
	}
	for _, c := range calls {
		d := s.days[day][c.Provider]
		s.days[day][c.Provider] = providerDay{Calls: d.Calls + 1, USD: d.USD + c.CostUSD}
	}
	s.saveLocked(now)
}

// RecordReply records provider success/failure outcomes from a completed search reply and persists when DataDir is set.
func (s *SearchState) RecordReply(reply *websearch.SearchReply, now time.Time) {
	if s == nil || reply == nil {
		return
	}
	failed := map[string]string{}
	if errs, ok := reply.Body["providerErrors"].([]websearch.ProviderError); ok {
		for _, pe := range errs {
			if p := strings.TrimSpace(pe.Provider); p != "" {
				failed[p] = strings.TrimSpace(pe.Error)
			}
		}
	}
	if len(reply.Sources) == 0 && len(failed) == 0 {
		return
	}
	nowMs := now.UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, src := range reply.Sources {
		p := strings.TrimSpace(src)
		if p == "" || p == "collections" {
			continue
		}
		if _, isFailed := failed[p]; isFailed {
			continue
		}
		rec := s.providers[p]
		rec.Provider = p
		rec.SuccessCount++
		rec.LastSuccessAt = nowMs
		rec.UpdatedAt = nowMs
		s.providers[p] = rec
	}
	for p, errMsg := range failed {
		rec := s.providers[p]
		rec.Provider = p
		rec.FailureCount++
		rec.LastError = errMsg
		rec.LastFailureAt = nowMs
		rec.UpdatedAt = nowMs
		s.providers[p] = rec
	}
	s.saveLocked(now)
}

// MonthSpend returns this calendar month's spend by provider.
func (s *SearchState) MonthSpend(now time.Time) map[string]float64 {
	if s == nil {
		return map[string]float64{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	month := now.UTC().Format("2006-01")
	out := map[string]float64{}
	for day, providers := range s.days {
		if strings.HasPrefix(day, month) {
			for id, d := range providers {
				out[id] += d.USD
			}
		}
	}
	return out
}

// ProviderHealth returns a copy of persisted per-provider search health counters.
func (s *SearchState) ProviderHealth() map[string]ProviderHealthRecord {
	if s == nil {
		return map[string]ProviderHealthRecord{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.providers)
}

// SearchSpendDay is one day's spend for one provider.
type SearchSpendDay struct {
	Day      string  `json:"day"`
	Provider string  `json:"provider"`
	Calls    int     `json:"calls"`
	CostUSD  float64 `json:"costUsd"`
}

// Spend returns spend per provider per day for the last `days` days, newest first.
func (s *SearchState) Spend(days int, now time.Time) []SearchSpendDay {
	if s == nil {
		return []SearchSpendDay{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.UTC().AddDate(0, 0, -max(1, days)+1).Format("2006-01-02")
	out := []SearchSpendDay{}
	for day, byProv := range s.days {
		if day < cutoff {
			continue
		}
		for p, d := range byProv {
			out = append(out, SearchSpendDay{Day: day, Provider: p, Calls: d.Calls, CostUSD: d.USD})
		}
	}
	slices.SortFunc(out, func(a, b SearchSpendDay) int {
		return cmp.Or(cmp.Compare(b.Day, a.Day), cmp.Compare(a.Provider, b.Provider))
	})
	return out
}

// SearchSpend returns spend per provider per day for the last `days` days from the default process state, newest first.
func SearchSpend(days int, now time.Time) []SearchSpendDay {
	return defaultSearchState.Spend(days, now)
}
