package crawljob

import (
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// maxTraceSteps is how many steps of its trace a crawl keeps.
const maxTraceSteps = 200

// MinStepErrorsToStore caps how many per-step crawl errors are stored when a crawl's page limit is smaller.
const MinStepErrorsToStore = 50

// StepStorageBounds returns the maximum number of pages and errors from a step that may be persisted for a crawl limit.
// When limit <= 0, pages are unbounded (returned as -1) and errors are capped at MinStepErrorsToStore.
func StepStorageBounds(limit, fetchedBefore int) (maxPages, maxErrors int) {
	if limit > 0 {
		maxPages = max(0, limit-fetchedBefore)
		maxErrors = max(limit, MinStepErrorsToStore)
		return maxPages, maxErrors
	}
	return -1, MinStepErrorsToStore
}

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

// StoredPageInput holds metadata for preparing one crawled page to be stored (never raw markdown).
type StoredPageInput struct {
	UserID          string `json:"userId"`
	Visibility      string `json:"visibility"`
	PageTitle       string `json:"pageTitle"`
	MetaTitle       string `json:"metaTitle"`
	ContentSHA256   string `json:"contentSha256"`
	PipelineVersion int    `json:"pipelineVersion"`
}

// StoredPagePlan holds visibility, fallback title, derived R2 key, and inline/preview caps for one crawled page.
type StoredPagePlan struct {
	IsPrivate       bool   `json:"isPrivate"`
	Title           string `json:"title,omitempty"`
	R2Key           string `json:"r2Key,omitempty"`
	InlineMaxChars  int    `json:"inlineMaxChars"`
	PreviewMaxChars int    `json:"previewMaxChars"`
	IndexOwner      string `json:"indexOwner"`
}

// PrepareStoredPage decides privacy, fallback title, derived R2 key, and inline/webhook slice caps for a crawled page.
func PrepareStoredPage(in StoredPageInput) (StoredPagePlan, error) {
	user := tenant.User(in.UserID)
	isPrivate := user != "owner" || in.Visibility == "private"
	title := in.PageTitle
	if title == "" {
		title = in.MetaTitle
	}
	plan := StoredPagePlan{
		IsPrivate:       isPrivate,
		Title:           title,
		InlineMaxChars:  InlineMarkdownMaxChars,
		PreviewMaxChars: WebhookPreviewMaxChars,
	}
	if isPrivate {
		plan.IndexOwner = user
	}
	if in.ContentSHA256 != "" {
		obj := storagekeys.Object{Kind: "derived", Version: in.PipelineVersion, Format: "markdown", SHA256: in.ContentSHA256}
		if isPrivate {
			obj.UserID = &user
		}
		key, err := storagekeys.Key(obj)
		if err != nil {
			return StoredPagePlan{}, err
		}
		plan.R2Key = key
	}
	return plan, nil
}

// StepBudgetDecision tells executeCrawlJob how many seconds to allocate to the next step or whether to stop.
type StepBudgetDecision struct {
	Stop        bool   `json:"stop"`
	Error       string `json:"problem,omitempty"`
	StepSeconds int    `json:"stepSeconds"`
}

// StepBudget computes the next crawl step duration or stops when the runtime budget has expired.
func StepBudget(remainingMs int64, hasState bool, fetched int) StepBudgetDecision {
	left := int(remainingMs / 1_000)
	if remainingMs < 0 && remainingMs%1_000 != 0 {
		left-- // match Math.floor(remainingMs / 1000)
	}
	if left < 1 && hasState {
		if fetched > 0 {
			return StepBudgetDecision{Stop: true}
		}
		return StepBudgetDecision{Stop: true, Error: "The crawl was stopped."}
	}
	return StepBudgetDecision{StepSeconds: min(StepSeconds, max(1, left))}
}
