package crawljob

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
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
	MaxDepth     *int   `json:"maxDepth,omitempty"`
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
// "limit" echoes the crawl's configured max-pages budget (r.Limit); "resultPageSize" is emitted only when hasMore is true.
func StatusReply(r Record, offset, pageLimit, stored int) map[string]any {
	crawlLimit := r.Limit
	if crawlLimit < 1 {
		crawlLimit = DefaultPages
	}
	out := map[string]any{
		"id": r.ID, "rootUrl": r.RootURL, "status": r.Status,
		"discoveredCount": r.Counts.Discovered, "fetchedCount": r.Counts.Fetched, "failedCount": r.Counts.Failed,
		"createdAt": r.CreatedAt, "updatedAt": r.UpdatedAt, "finishedAt": r.FinishedAt,
		"offset": offset, "limit": crawlLimit, "hasMore": false, "nextOffset": nil,
	}
	if r.MaxDepth != nil {
		out["maxDepth"] = *r.MaxDepth
	}
	if offset >= 0 && pageLimit >= 0 && offset < stored && pageLimit < stored-offset {
		out["hasMore"], out["nextOffset"], out["resultPageSize"] = true, offset+pageLimit, pageLimit
	}
	if r.CollectionID != "" {
		out["collectionId"] = tenant.CollectionName(r.CollectionID, r.UserID)
	}
	if r.Private {
		out["visibility"] = "private"
	}
	return out
}

// StoredCrawlOptions is the subset of crawls.options_json needed to serve status and cancel endpoints.
type StoredCrawlOptions struct {
	Visibility       string           `json:"visibility,omitempty"`
	CollectionID     string           `json:"collectionId,omitempty"`
	Limit            int              `json:"limit"`
	MaxDepth         *int             `json:"maxDepth,omitempty"`
	Private          bool             `json:"private"`
	AllowedKeyPrefix string           `json:"allowedKeyPrefix"`
	Trace            []map[string]any `json:"trace,omitempty"`
	ErrorStatus      *int             `json:"errorStatus,omitempty"`
}

func clamp32(f float64) int {
	f = math.Floor(f)
	if f <= math.MinInt32 {
		return math.MinInt32
	}
	if f >= math.MaxInt32 {
		return math.MaxInt32
	}
	return int(f)
}

// ParseStoredOptions decodes crawls.options_json and computes privacy and the allowed R2 key prefix.
func ParseStoredOptions(rawJSON, userID string) StoredCrawlOptions {
	user := tenant.User(userID)
	var raw map[string]any
	if strings.TrimSpace(rawJSON) != "" {
		_ = json.Unmarshal([]byte(rawJSON), &raw)
	}
	var out StoredCrawlOptions
	if raw != nil {
		out.Visibility, _ = raw["visibility"].(string)
		out.CollectionID, _ = raw["collectionId"].(string)
		if n, ok := callerinput.Number(raw["limit"]); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
			out.Limit = clamp32(n)
		}
		if n, ok := callerinput.Number(raw["maxDepth"]); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
			d := clamp32(n)
			out.MaxDepth = &d
		}
		if tr, ok := raw["trace"].([]any); ok && len(tr) > 0 {
			for _, item := range tr {
				if m, ok := item.(map[string]any); ok {
					out.Trace = append(out.Trace, m)
				}
			}
		}
		if es, ok := raw["errorStatus"].(float64); ok && !math.IsNaN(es) && !math.IsInf(es, 0) {
			v := clamp32(es)
			out.ErrorStatus = &v
		}
	}
	out.Private = user != "owner" || out.Visibility == "private"
	if out.Private {
		out.AllowedKeyPrefix = "private/" + user + "/"
	} else {
		out.AllowedKeyPrefix = "derived/"
	}
	return out
}

// ParseRangeQuery parses optional raw query-string offset/limit values before passing them to PageRange, clamping
// parsed floats to signed 32-bit int bounds so wasip1/wasm never overflows negative on large values.
func ParseRangeQuery(offsetStr, limitStr string, offsetNum, limitNum *float64) (int, int) {
	read := func(s string, n *float64, fallback int) int {
		if n != nil && !math.IsNaN(*n) && !math.IsInf(*n, 0) {
			return clamp32(*n)
		}
		if strings.TrimSpace(s) != "" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return clamp32(f)
			}
		}
		return fallback
	}
	return PageRange(read(offsetStr, offsetNum, 0), read(limitStr, limitNum, defaultStatusPages))
}

// PollStepDecision controls one iteration of waitForSmallCrawl.
type PollStepDecision struct {
	Terminal      bool  `json:"terminal"`
	GiveUp        bool  `json:"giveUp"`
	SleepMs       int64 `json:"sleepMs"`
	NextDelayMs   int   `json:"nextDelayMs"`
	DefaultWaitMs int64 `json:"defaultWaitMs"`
}

// SmallCrawlPollStep decides whether a small crawl reached a terminal status, timed out, or should sleep and retry.
func SmallCrawlPollStep(status string, delayMs int, remainingMs int64) PollStepDecision {
	if delayMs <= 0 {
		delayMs = 250
	}
	if status == "completed" || status == "failed" || status == "cancelled" {
		return PollStepDecision{Terminal: true, DefaultWaitMs: SmallCrawlSyncWaitMs}
	}
	if remainingMs <= 0 {
		return PollStepDecision{GiveUp: true, DefaultWaitMs: SmallCrawlSyncWaitMs}
	}
	return PollStepDecision{
		SleepMs:       min(int64(delayMs), remainingMs),
		NextDelayMs:   min(delayMs*2, 2_000),
		DefaultWaitMs: SmallCrawlSyncWaitMs,
	}
}

// FinishedOutcome holds the outcome of a synchronous crawl start for FormatStartReply.
type FinishedOutcome struct {
	Status       string           `json:"status"`
	FetchedCount int              `json:"fetchedCount"`
	Error        string           `json:"error,omitempty"`
	HTTPStatus   *int             `json:"httpStatus,omitempty"`
	Trace        []map[string]any `json:"trace,omitempty"`
}

// FormatStartReply shapes the HTTP status and JSON body for POST /v1/crawl.
func FormatStartReply(crawlID, origin, collection string, finished *FinishedOutcome) (int, map[string]any) {
	statusURL := origin + "/v1/crawl/" + crawlID
	if finished != nil && finished.Status == "failed" && finished.FetchedCount == 0 {
		code := 502
		if finished.HTTPStatus != nil && *finished.HTTPStatus == 503 {
			code = 503
		}
		body := map[string]any{
			"ok":           false,
			"error":        "crawl_failed",
			"id":           crawlID,
			"status":       finished.Status,
			"collectionId": collection,
			"url":          statusURL,
		}
		if finished.Error != "" {
			body["message"] = finished.Error
		}
		if len(finished.Trace) > 0 {
			body["trace"] = finished.Trace
		}
		return code, body
	}
	code := 202
	statusText := "queued"
	if finished != nil {
		code = 200
		statusText = finished.Status
	}
	body := map[string]any{
		"ok":           true,
		"id":           crawlID,
		"status":       statusText,
		"collectionId": collection,
		"url":          statusURL,
	}
	if finished != nil && len(finished.Trace) > 0 {
		body["trace"] = finished.Trace
	}
	return code, body
}

// MCPAction is the parsed caller intent for the MCP crawl tool.
type MCPAction struct {
	ExistingID string   `json:"existingId,omitempty"`
	Cancel     bool     `json:"cancel"`
	Offset     float64  `json:"offset"`
	Limit      *float64 `json:"limit,omitempty"`
	Async      bool     `json:"async"`
}

// ReadMCPAction reads the existing-crawl vs new-crawl arguments of the MCP crawl tool.
func ReadMCPAction(args map[string]any) MCPAction {
	act := MCPAction{
		ExistingID: callerinput.Text(args["crawlId"]),
		Cancel:     args["cancel"] == true,
		Async:      args["async"] == true,
	}
	if n, ok := args["offset"].(float64); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
		act.Offset = n
	}
	if n, ok := args["limit"].(float64); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
		act.Limit = &n
	}
	return act
}

// ShouldWaitSync reports whether an MCP crawl tool call should wait synchronously for pages.
func ShouldWaitSync(async bool, limit int) bool {
	return !async && limit <= SmallCrawlSyncLimit
}

// FormatMCPCancel builds the cancel reply for the MCP crawl tool.
func FormatMCPCancel(ok bool, status int, crawlID, userID, visibility string, crawlStatus ...string) (int, map[string]any) {
	isPrivate := tenant.User(userID) != "owner" || visibility == "private"
	body := map[string]any{"ok": ok, "crawlId": crawlID}
	if ok {
		cs := "cancelled"
		if len(crawlStatus) > 0 && crawlStatus[0] != "" {
			cs = crawlStatus[0]
		}
		body["status"] = cs
	} else if status == 503 {
		body["error"] = "storage_unavailable"
	} else {
		body["error"] = "crawl_not_found"
	}
	if isPrivate {
		body["visibility"] = "private"
	}
	return status, body
}

// FormatMCPQueued builds the 202 queued reply for the MCP crawl tool.
func FormatMCPQueued(crawlID, collection, visibility string) (int, map[string]any) {
	body := map[string]any{
		"ok":           true,
		"crawlId":      crawlID,
		"status":       "queued",
		"collectionId": collection,
		"pollHint":     "Call crawl with { crawlId } to poll progress",
	}
	if visibility == "private" {
		body["visibility"] = "private"
	}
	return 202, body
}

// FormatMCPSyncStatus returns the HTTP status and whether a completed small MCP crawl should wrap an error envelope.
func FormatMCPSyncStatus(crawlStatus string, fetchedCount int, errorStatus *int) (int, bool) {
	if crawlStatus == "failed" && fetchedCount == 0 {
		if errorStatus != nil && *errorStatus == 503 {
			return 503, true
		}
		return 502, true
	}
	return 200, false
}
