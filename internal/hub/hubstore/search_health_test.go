package hubstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

func TestSearchStatePersistsAcrossReload(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 5, 10, 14, 0, 0, 0, time.UTC)

	st := NewSearchState(dir)
	st.AddSpend([]websearch.ProviderSpend{
		{Provider: "brave", CostUSD: 0.005},
		{Provider: "tavily", CostUSD: 0.01},
	}, now)
	st.RecordReply(&websearch.SearchReply{
		Sources: []string{"brave"},
		Body: map[string]any{
			"providerErrors": []websearch.ProviderError{
				{Provider: "tavily", Error: "429 rate limited"},
			},
		},
	}, now)

	statePath := filepath.Join(dir, "state", "search_health.json")
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected persisted search health file at %s: %v", statePath, err)
	}

	reloaded := NewSearchState(dir)
	days := reloaded.Spend(30, now)
	if len(days) != 2 {
		t.Fatalf("reloaded Spend rows = %d, want 2 (%+v)", len(days), days)
	}
	month := reloaded.MonthSpend(now)
	if month["brave"] < 0.0049 || month["brave"] > 0.0051 {
		t.Fatalf("reloaded brave month spend = %v, want 0.005", month["brave"])
	}
	if month["tavily"] < 0.0099 || month["tavily"] > 0.0101 {
		t.Fatalf("reloaded tavily month spend = %v, want 0.01", month["tavily"])
	}

	health := reloaded.ProviderHealth()
	if health["brave"].SuccessCount != 1 || health["brave"].FailureCount != 0 {
		t.Fatalf("unexpected reloaded brave health: %+v", health["brave"])
	}
	if health["tavily"].FailureCount != 1 || health["tavily"].LastError != "429 rate limited" {
		t.Fatalf("unexpected reloaded tavily health: %+v", health["tavily"])
	}
}
