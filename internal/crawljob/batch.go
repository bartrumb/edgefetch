package crawljob

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

const (
	maxBatchURLs            = 100
	defaultBatchConcurrency = 4
	maxBatchConcurrency     = 8
)

// Batch is a request to scrape a list of addresses.
type Batch struct {
	URLs        []string         `json:"urls"`
	Invalid     []map[string]any `json:"invalid"` // what was left out, as the job's first errors
	Concurrency int              `json:"concurrency"`
	Private     bool             `json:"private"`
	Item        map[string]any   `json:"item"` // the scrape options that apply to every address
}

// ReadBatch reads the request of userID for a batch scrape.
func ReadBatch(payload map[string]any, userID string, address Address) (Batch, *callerinput.Refusal) {
	var b Batch
	if callerinput.HasCookies(payload) {
		refused := callerinput.CookiesRefused(true)
		return b, callerinput.Refuse(callerinput.Text(refused["error"]), callerinput.Text(refused["message"]))
	}
	given, _ := payload["urls"].([]any)
	if len(given) == 0 {
		return b, callerinput.Refuse("missing_urls", "urls must be a non-empty array of public https:// URLs")
	}
	if len(given) > maxBatchURLs {
		return b, callerinput.Refuse("too_many_urls", fmt.Sprintf("maximum %d URLs per batch/scrape job", maxBatchURLs))
	}
	leaveOut, isBool := payload["ignoreInvalidURLs"].(bool)
	if payload["ignoreInvalidURLs"] != nil && !isBool {
		return b, callerinput.Refuse("invalid_request", "ignoreInvalidURLs must be true or false")
	}
	b.URLs, b.Invalid = make([]string, 0, len(given)), []map[string]any{}
	for _, raw := range given {
		u, problem := address(raw)
		if u != nil {
			weburl.ClearFragment(u)
			b.URLs = append(b.URLs, u.String())
			continue
		}
		if !leaveOut {
			return b, callerinput.Refuse("invalid_url", problem)
		}
		entry := map[string]any{"url": fmt.Sprint(raw), "error": problem}
		if blocked := TargetBlockedInfo(raw, ""); blocked != nil {
			entry["blocked"] = blocked
		}
		b.Invalid = append(b.Invalid, entry)
	}
	b.Concurrency = callerinput.Int(payload["maxConcurrency"], defaultBatchConcurrency, 1, maxBatchConcurrency)
	b.Private = callerinput.IsPrivate(payload, userID)
	b.Item = maps.Clone(payload)
	for _, name := range []string{"urls", "sync", "ignoreInvalidURLs", "interact", "sessionId", "maxConcurrency"} {
		delete(b.Item, name)
	}
	return b, nil
}

// Problem says why a page of a job could not be read, or returns "" when it could. reply is the scrape's answer.
func Problem(status int, reply map[string]any) string {
	if status == 200 && reply["ok"] != false {
		return ""
	}
	for _, name := range []string{"problem", "message", "error"} {
		if text, _ := reply[name].(string); text != "" {
			return text
		}
	}
	return fmt.Sprintf("HTTP %d", status)
}

// How much one member may have going at once. The owner has no such limits.
const (
	MemberJobsPerMinute = 20
	MemberJobsAtOnce    = 4
)

// RefuseJob returns the refusal of a member's next job of a kind ("crawl" or "batch scrape"), if there is one.
// overRate says that they started MemberJobsPerMinute within the last minute.
func RefuseJob(kind string, overRate bool, running int) *callerinput.Refusal {
	if overRate {
		return &callerinput.Refusal{Status: 429, Code: "rate_limited", Message: "Per-user " + kind + " rate quota exceeded. Please wait before starting more."}
	}
	if running >= MemberJobsAtOnce {
		return &callerinput.Refusal{Status: 429, Code: "rate_limited", Message: fmt.Sprintf("Per-user concurrent %s limit (%d) reached.", kind, MemberJobsAtOnce)}
	}
	return nil
}

const (
	keepJobsMs    = 24 * 60 * 60_000
	maxKeptJobs   = 128
	maxMemberJobs = 16
)

// KeptJob is a job whose results a hub holds.
type KeptJob struct {
	ID   string `json:"id"`
	User string `json:"user"`
	At   int64  `json:"at"` // when its day began, in Unix milliseconds
}

// JobsToDrop returns the jobs to drop: those older than a day, then the oldest ones of a member with too many, then the
// oldest ones of whoever has the most. A user therefore cannot push out the jobs of another by starting many.
func JobsToDrop(jobs []KeptJob, now int64) []string {
	dropped, byUser, total := []string{}, map[string][]KeptJob{}, 0
	oldestFirst := slices.SortedStableFunc(slices.Values(jobs), func(a, b KeptJob) int { return cmp.Compare(a.At, b.At) })
	for _, j := range oldestFirst {
		if now-j.At >= keepJobsMs {
			dropped = append(dropped, j.ID)
			continue
		}
		user := cmp.Or(j.User, "owner")
		byUser[user] = append(byUser[user], j)
		total++
	}
	drop := func(user string) {
		dropped = append(dropped, byUser[user][0].ID)
		byUser[user] = byUser[user][1:]
		total--
	}
	users := slices.Sorted(maps.Keys(byUser))
	for _, user := range users {
		for user != "owner" && len(byUser[user]) > maxMemberJobs {
			drop(user)
		}
	}
	for total > maxKeptJobs {
		drop(slices.MaxFunc(users, func(a, b string) int { return cmp.Compare(len(byUser[a]), len(byUser[b])) }))
	}
	return dropped
}

// FormatBatchID formats a batch scrape job identifier from a raw UUID string.
func FormatBatchID(rawUUID string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(rawUUID), "-", "")
	if len(clean) > 24 {
		clean = clean[:24]
	}
	return "bch_" + clean
}

// BatchRecord is the initial in-memory state of a batch scrape job.
type BatchRecord struct {
	ID         string           `json:"id"`
	UserID     string           `json:"userId"`
	Visibility string           `json:"visibility"`
	Status     string           `json:"status"`
	Total      int              `json:"total"`
	Completed  int              `json:"completed"`
	Failed     int              `json:"failed"`
	Retryable  int              `json:"retryable"`
	CreatedAt  int64            `json:"createdAt"`
	UpdatedAt  int64            `json:"updatedAt"`
	ExpiresAt  int64            `json:"expiresAt"`
	Data       []map[string]any `json:"data"`
	Errors     []map[string]any `json:"errors"`
}

// NewBatchRecord constructs the initial job record and decides whether the batch runs synchronously.
func NewBatchRecord(batchID, userID string, b Batch, now int64) BatchRecord {
	vis := "public"
	if b.Private {
		vis = "private"
	}
	errs := b.Invalid
	if errs == nil {
		errs = []map[string]any{}
	}
	return BatchRecord{
		ID:         batchID,
		UserID:     userID,
		Visibility: vis,
		Status:     "scraping",
		Total:      len(b.URLs),
		Completed:  0,
		Failed:     len(errs),
		Retryable:  0,
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now + keepJobsMs,
		Data:       []map[string]any{},
		Errors:     errs,
	}
}

// CancelBatchStatus returns the next status of a batch job when cancelled.
func CancelBatchStatus(current string) string {
	if current == "scraping" {
		return "cancelled"
	}
	return current
}

// BatchReplyInput holds scalar metadata for shaping batch scrape HTTP responses (never large data/errors arrays).
type BatchReplyInput struct {
	Action     string `json:"action"` // "start", "status", "cancel"
	Found      bool   `json:"found"`
	Origin     string `json:"origin,omitempty"`
	Sync       bool   `json:"sync,omitempty"`
	ID         string `json:"id"`
	UserID     string `json:"userId,omitempty"`
	Visibility string `json:"visibility,omitempty"`
	Status     string `json:"status,omitempty"`
	Total      int    `json:"total"`
	Completed  int    `json:"completed"`
	Failed     int    `json:"failed"`
	Retryable  int    `json:"retryable"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// BatchReplyOutput is the HTTP response shape for batch scrape start, status, and cancel endpoints.
type BatchReplyOutput struct {
	HTTPStatus    int            `json:"httpStatus"`
	IsPrivate     bool           `json:"isPrivate"`
	IncludeData   bool           `json:"includeData,omitempty"`
	NextJobStatus string         `json:"nextJobStatus,omitempty"`
	Body          map[string]any `json:"body"`
}

// FormatBatchReply shapes start, status, and cancel replies for /v1/batch/scrape endpoints.
func FormatBatchReply(in BatchReplyInput) BatchReplyOutput {
	isPrivate := in.Visibility == "private"
	switch in.Action {
	case "start":
		return BatchReplyOutput{
			HTTPStatus:  200,
			IsPrivate:   isPrivate,
			IncludeData: in.Sync,
			Body: map[string]any{
				"ok":        true,
				"id":        in.ID,
				"status":    in.Status,
				"total":     in.Total,
				"completed": in.Completed,
				"failed":    in.Failed,
				"retryable": in.Retryable,
				"url":       in.Origin + "/v1/batch/scrape/" + in.ID,
			},
		}
	case "cancel":
		if !in.Found {
			return BatchReplyOutput{
				HTTPStatus: 404,
				IsPrivate:  isPrivate,
				Body:       map[string]any{"ok": false, "error": "batch_not_found"},
			}
		}
		nextStatus := CancelBatchStatus(in.Status)
		return BatchReplyOutput{
			HTTPStatus:    200,
			IsPrivate:     isPrivate,
			NextJobStatus: nextStatus,
			Body: map[string]any{
				"ok":     true,
				"id":     in.ID,
				"status": nextStatus,
			},
		}
	default: // "status"
		if !in.Found {
			return BatchReplyOutput{
				HTTPStatus: 404,
				IsPrivate:  isPrivate,
				Body:       map[string]any{"ok": false, "error": "batch_not_found"},
			}
		}
		return BatchReplyOutput{
			HTTPStatus:  200,
			IsPrivate:   isPrivate,
			IncludeData: true,
			Body: map[string]any{
				"ok":        true,
				"id":        in.ID,
				"userId":    in.UserID,
				"status":    in.Status,
				"total":     in.Total,
				"completed": in.Completed,
				"failed":    in.Failed,
				"retryable": in.Retryable,
				"createdAt": in.CreatedAt,
				"updatedAt": in.UpdatedAt,
				"expiresAt": in.ExpiresAt,
			},
		}
	}
}
