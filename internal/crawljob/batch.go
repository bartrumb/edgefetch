package crawljob

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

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
		b.Invalid = append(b.Invalid, map[string]any{"url": fmt.Sprint(raw), "error": problem})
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
