package crawljob

import (
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

const (
	defaultStatusPages = 25
	maxStatusPages     = 50
	// A crawl without news for this long has stopped. A step and its first retries take less.
	stalledAfterMs = 10 * 60_000
)

// Counts is how far a crawl got.
type Counts struct {
	Discovered int `json:"discovered"`
	Fetched    int `json:"fetched"`
	Failed     int `json:"failed"`
}

// Record is a crawl as a hub stores it.
type Record struct {
	ID           string `json:"id"`
	UserID       string `json:"userId"`
	RootURL      string `json:"rootUrl"`
	Status       string `json:"status"`
	Private      bool   `json:"private"`
	CollectionID string `json:"collectionId"`
	Limit        int    `json:"limit"`
	Counts       Counts `json:"counts"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
	FinishedAt   *int64 `json:"finishedAt"`
}

// Stored counts the pages that a crawl has stored, which can be ahead of its record.
type Stored struct {
	Fetched       int   `json:"fetched"`
	Failed        int   `json:"failed"`
	LastFetchedAt int64 `json:"lastFetchedAt"`
}

// EndStatus is the status of a crawl that ended before it read everything: what it did read is still a result.
func EndStatus(fetched int) string {
	if fetched > 0 {
		return "completed"
	}
	return "failed"
}

// Settle brings a record up to date with the stored pages, and ends a crawl that has read all it may or that stopped.
// It reports whether the crawl ended here, so that the hub writes it down.
func Settle(r Record, stored Stored, now int64) (Record, bool) {
	r.Counts.Fetched = max(r.Counts.Fetched, stored.Fetched)
	r.Counts.Failed = max(r.Counts.Failed, stored.Failed)
	done := r.Counts.Fetched + r.Counts.Failed
	r.Counts.Discovered = max(r.Counts.Discovered, done)
	r.UpdatedAt = max(r.UpdatedAt, stored.LastFetchedAt)
	if r.Limit < 1 {
		r.Limit = DefaultPages
	}
	if (r.Status != "queued" && r.Status != "running") || (done < r.Limit && now-r.UpdatedAt <= stalledAfterMs) {
		return r, false
	}
	r.Status, r.UpdatedAt = EndStatus(r.Counts.Fetched), now
	if r.FinishedAt == nil {
		at := now
		if stored.LastFetchedAt > 0 {
			at = stored.LastFetchedAt
		}
		r.FinishedAt = &at
	}
	return r, true
}

// PageRange reads which pages of a crawl a caller wants.
func PageRange(offset, limit int) (from, count int) {
	if limit == 0 {
		limit = defaultStatusPages
	}
	return max(0, offset), min(max(1, limit), maxStatusPages)
}

// StatusReply describes a crawl and the pages from offset on, out of those a hub has stored.
func StatusReply(r Record, offset, limit, stored int) map[string]any {
	out := map[string]any{
		"id": r.ID, "rootUrl": r.RootURL, "status": r.Status,
		"discoveredCount": r.Counts.Discovered, "fetchedCount": r.Counts.Fetched, "failedCount": r.Counts.Failed,
		"createdAt": r.CreatedAt, "updatedAt": r.UpdatedAt, "finishedAt": r.FinishedAt,
		"offset": offset, "limit": limit, "hasMore": false, "nextOffset": nil,
	}
	if offset >= 0 && limit >= 0 && offset < stored && limit < stored-offset {
		out["hasMore"], out["nextOffset"] = true, offset+limit
	}
	if r.CollectionID != "" {
		out["collectionId"] = tenant.CollectionName(r.CollectionID, r.UserID)
	}
	if r.Private {
		out["visibility"] = "private"
	}
	return out
}
