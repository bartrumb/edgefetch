package hubstore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	maxSalaryObservations     = 5000
	maxSalaryObservationsRead = 2000
)

// SalaryLog keeps the employer-posted pay ranges that jobs searches returned, one per posting URL.
type SalaryLog struct {
	mu   sync.Mutex
	path string
	byID map[string]jobs.SalaryObservation
}

// NewSalaryLog opens the log under dataDir, or keeps it in memory when dataDir is empty. An unreadable file starts an
// empty log: the ranges are collected again by the next searches.
func NewSalaryLog(dataDir string) *SalaryLog {
	l := &SalaryLog{byID: map[string]jobs.SalaryObservation{}}
	if dataDir == "" {
		return l
	}
	l.path = filepath.Join(dataDir, "state", "salaries.json")
	raw, err := os.ReadFile(l.path)
	if err != nil {
		return l
	}
	var saved map[string]jobs.SalaryObservation
	if json.Unmarshal(raw, &saved) == nil && saved != nil {
		l.byID = saved
	}
	return l
}

// Record adds or refreshes observations and drops the oldest ones above the cap.
func (l *SalaryLog) Record(observations []jobs.SalaryObservation) error {
	if len(observations) == 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, o := range observations {
		l.byID[o.URL] = o
	}
	if len(l.byID) > maxSalaryObservations {
		for _, o := range newestFirst(l.byID)[maxSalaryObservations:] {
			delete(l.byID, o.URL)
		}
	}
	if l.path == "" {
		return nil
	}
	raw, err := json.Marshal(l.byID)
	if err != nil {
		return err
	}
	return atomicWriteFile(l.path, raw)
}

// Read returns the newest observations of one title family seen at or after sinceMs.
func (l *SalaryLog) Read(titleFamily string, sinceMs int64) []jobs.SalaryObservation {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []jobs.SalaryObservation{}
	for _, o := range newestFirst(l.byID) {
		if o.TitleFamily == titleFamily && o.SeenAt >= sinceMs && len(out) < maxSalaryObservationsRead {
			out = append(out, o)
		}
	}
	return out
}

func newestFirst(byID map[string]jobs.SalaryObservation) []jobs.SalaryObservation {
	out := make([]jobs.SalaryObservation, 0, len(byID))
	for _, o := range byID {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SeenAt != out[j].SeenAt {
			return out[i].SeenAt > out[j].SeenAt
		}
		return out[i].URL < out[j].URL
	})
	return out
}
