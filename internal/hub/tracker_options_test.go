package hub

import (
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// A page read with its trackers on is another page: neither answer may stand in for the other.
func TestCacheSeparatesPagesReadWithTrackers(t *testing.T) {
	open := ScrapeRequest{BlockTrackers: crawl.Bool(false), MaxAge: 60_000}
	for name, order := range map[string][2]ScrapeRequest{
		"trackers first":          {open, {MaxAge: 60_000}},
		"blocked first":           {{MaxAge: 60_000}, open},
		"blocked first, redacted": {{MaxAge: 60_000}, {BlockTrackers: crawl.Bool(false), RedactPII: true, MaxAge: 60_000}},
	} {
		h, calls := scrapeOptionsHandler(t, optionsTestPage())
		scrapeOK(t, h, order[0])
		if out := scrapeOK(t, h, order[1]); out["cached"] == true {
			t.Errorf("%s: answered from the cache after %d reads", name, len(*calls))
		}
	}
}

func TestExtractSendsTheTrackerOptionToTheNode(t *testing.T) {
	h, calls := scrapeOptionsHandler(t, optionsTestPage())
	_, _, status := h.ExecuteExtract(t.Context(), map[string]any{"urls": []any{optionsTestURL}, "renderMode": "always", "blockTrackers": false}, http.Header{}, "owner")
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	for _, batch := range *calls {
		for _, r := range batch {
			if r.BlockTrackers == nil || *r.BlockTrackers {
				t.Errorf("read with trackers blocked: %+v", r)
			}
		}
	}
}
