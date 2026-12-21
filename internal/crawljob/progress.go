package crawljob

import (
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// maxTraceSteps is how many steps of its trace a crawl keeps.
const maxTraceSteps = 200

// Progress is what a crawl that runs in steps has done so far.
type Progress struct {
	Counts
	Done  bool             `json:"done"`
	Trace []map[string]any `json:"trace"`
}

// Answer is a node's answer to one step of a crawl, without its pages.
type Answer struct {
	Status int `json:"status"`
	Pages  int `json:"pages"` // how many it read
	Reply  struct {
		OK      bool             `json:"ok"`
		Error   string           `json:"error"`
		Message string           `json:"message"`
		Done    bool             `json:"done"`
		Total   int              `json:"total"` // the pages it knows of
		Errors  []PageError      `json:"errors"`
		Trace   []map[string]any `json:"trace"`
	} `json:"reply"`
}

// PageError is a page that a crawl could not read.
type PageError struct {
	URL     string `json:"url"`
	Status  int    `json:"status"`
	Outcome string `json:"outcome"`
}

// Add counts a step. The second result says why the step failed, if it did, and the third whether another try may help.
func (p Progress) Add(a Answer) (Progress, string, bool) {
	if a.Status != 200 || !a.Reply.OK {
		reply := map[string]any{"ok": false, "message": a.Reply.Message, "error": a.Reply.Error}
		return p, Problem(a.Status, reply), a.Status >= 500 || a.Status == 429
	}
	p.Done = a.Reply.Done
	p.Discovered = max(p.Discovered, a.Reply.Total)
	p.Fetched += a.Pages
	p.Failed += len(a.Reply.Errors)
	p.Trace = append(p.Trace[:len(p.Trace):len(p.Trace)], a.Reply.Trace...)
	p.Trace = p.Trace[:min(len(p.Trace), maxTraceSteps)]
	return p, "", false
}

// EndEvent returns the event that tells a webhook how a crawl ended. problem is empty when the crawl did not fail.
func EndEvent(rootURL, collectionKey, userID string, counts Counts, problem string) (event string, data map[string]any) {
	if problem != "" {
		return Failed, map[string]any{"rootUrl": rootURL, "error": problem}
	}
	data = map[string]any{
		"rootUrl": rootURL, "discoveredCount": counts.Discovered, "fetchedCount": counts.Fetched, "failedCount": counts.Failed,
	}
	if collectionKey != "" {
		data["collectionId"] = tenant.CollectionName(collectionKey, userID)
	}
	return Completed, data
}
