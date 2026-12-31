package main

import (
	"encoding/json"
	"math"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// handleCrawlRPC serves crawls, batch scrapes and their webhooks.
func handleCrawlRPC(op string, payload json.RawMessage) (any, bool, error) {
	var call func(json.RawMessage) (any, error)
	switch op {
	case "crawl_request":
		call = crawlRequest
	case "crawl_step":
		call = crawlStep
	case "crawl_prepare_page":
		call = crawlPreparePage
	case "crawl_step_budget":
		call = crawlStepBudget
	case "crawl_poll_step":
		call = crawlPollStep
	case "crawl_end":
		call = crawlEnd
	case "crawl_preview":
		call = crawlPreview
	case "crawl_status":
		call = crawlStatus
	case "crawl_cancel":
		call = crawlCancel
	case "crawl_start_reply":
		call = crawlStartReply
	case "crawl_mcp_plan":
		call = crawlMCPPlan
	case "batch_request":
		call = batchRequest
	case "batch_reply":
		call = batchReply
	case "job_problems":
		call = jobProblems
	case "webhook_delivery":
		call = webhookDelivery
	default:
		return nil, false, nil
	}
	out, err := call(payload)
	return out, true, err
}

// crawlRequest decides whether a crawl may start, and with which options.
func crawlRequest(payload json.RawMessage) (any, error) {
	var p struct {
		Payload           map[string]any `json:"payload"`
		SelfHost          string         `json:"selfHost"`
		UserID            string         `json:"userId"`
		CrawlID           string         `json:"crawlId"`
		RawUUID           string         `json:"rawUuid"`
		CanStore          bool           `json:"canStore"`
		IsMember          bool           `json:"isMember"`
		OverRate          bool           `json:"overRate"`
		Running           float64        `json:"running"`
		RobotsBypassHosts []string       `json:"robotsBypassHosts"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	crawlID := p.CrawlID
	if crawlID == "" && p.RawUUID != "" {
		crawlID = crawljob.FormatCrawlID(p.RawUUID)
	}
	if name := callerinput.Text(p.Payload["collectionId"]); name != "" {
		collection, refusal := tenant.ResolveCollection(name, p.UserID, callerinput.IsPrivate(p.Payload, p.UserID))
		if refusal != nil {
			return map[string]any{"refusal": refusal}, nil
		}
		p.Payload["collectionId"] = collection.Key
	}
	root, options, refusal := crawljob.ReadOptions(p.Payload, p.UserID, crawlID, crawljob.PublicAddress(p.SelfHost))
	if refusal == nil && !p.CanStore {
		refusal = &callerinput.Refusal{Status: 503, Code: "tracking_not_configured", Message: "Async crawl requires META D1 binding"}
	}
	if refusal == nil && p.IsMember {
		refusal = crawljob.RefuseJob("crawl", p.OverRate, max(0, clampInt32(p.Running)))
	}
	if refusal == nil && options.IgnoresRobots() {
		rawCheck, err := json.Marshal(map[string]any{
			"options":  map[string]any{"respectRobots": false},
			"requests": []map[string]any{{"url": root.String()}},
		})
		if err != nil {
			return nil, err
		}
		if dec := mcpfed.CheckCallRobotsBypassPolicy(string(rawCheck), p.RobotsBypassHosts); !dec.OK {
			refusal = &callerinput.Refusal{Status: 400, Code: "robots_required", Message: dec.Message}
		}
	}
	if refusal != nil {
		return map[string]any{"refusal": refusal}, nil
	}
	return map[string]any{
		"crawlId":             crawlID,
		"rootUrl":             root.String(),
		"options":             options,
		"stored":              crawljob.StoredOptions(options),
		"collection":          tenant.CollectionName(options.CollectionID, p.UserID),
		"stepSeconds":         crawljob.StepSeconds,
		"smallCrawlSyncLimit": crawljob.SmallCrawlSyncLimit,
		"smallCrawlWaitMs":    crawljob.SmallCrawlSyncWaitMs,
	}, nil
}

func crawlPreparePage(payload json.RawMessage) (any, error) {
	var p crawljob.StoredPageInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return crawljob.PrepareStoredPage(p)
}

func crawlStepBudget(payload json.RawMessage) (any, error) {
	var p struct {
		RemainingMs int64   `json:"remainingMs"`
		HasState    bool    `json:"hasState"`
		Fetched     float64 `json:"fetched"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return crawljob.StepBudget(p.RemainingMs, p.HasState, max(0, clampInt32(p.Fetched))), nil
}

func crawlPollStep(payload json.RawMessage) (any, error) {
	var p struct {
		Status      string  `json:"status"`
		DelayMs     float64 `json:"delayMs"`
		RemainingMs int64   `json:"remainingMs"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return crawljob.SmallCrawlPollStep(p.Status, max(0, clampInt32(p.DelayMs)), p.RemainingMs), nil
}

// crawlStep counts what a node did in one step of a crawl.
func crawlStep(payload json.RawMessage) (any, error) {
	var p struct {
		Progress crawljob.Progress `json:"progress"`
		Answer   crawljob.Answer   `json:"answer"`
		Limit    float64           `json:"limit"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	var extra struct {
		Progress struct {
			Blocked map[string]any `json:"blocked"`
		} `json:"progress"`
		Answer struct {
			Reply struct {
				Blocked map[string]any `json:"blocked"`
				Errors  []struct {
					Blocked map[string]any `json:"blocked"`
				} `json:"errors"`
			} `json:"reply"`
		} `json:"answer"`
	}
	_ = json.Unmarshal(payload, &extra)
	blocked := extra.Progress.Blocked
	if len(blocked) == 0 && len(extra.Answer.Reply.Blocked) > 0 {
		blocked = extra.Answer.Reply.Blocked
	}
	if len(blocked) == 0 {
		for _, e := range extra.Answer.Reply.Errors {
			if len(e.Blocked) > 0 {
				blocked = e.Blocked
				break
			}
		}
	}
	limit := max(0, clampInt32(p.Limit))
	fetchedBefore := p.Progress.Fetched
	maxPagesToStore, maxErrorsToStore := crawljob.StepStorageBounds(limit, fetchedBefore)
	if maxPagesToStore >= 0 && p.Answer.Pages > maxPagesToStore {
		p.Answer.Pages = maxPagesToStore
	}
	if maxErrorsToStore >= 0 && len(p.Answer.Reply.Errors) > maxErrorsToStore {
		p.Answer.Reply.Errors = p.Answer.Reply.Errors[:maxErrorsToStore]
	}
	progress, problem, mayRetry := p.Progress.Add(p.Answer)
	progressOut := map[string]any{
		"discovered": progress.Discovered,
		"fetched":    progress.Fetched,
		"failed":     progress.Failed,
		"done":       progress.Done,
		"trace":      progress.Trace,
	}
	if len(blocked) > 0 {
		progressOut["blocked"] = blocked
	}
	out := map[string]any{
		"progress":         progressOut,
		"problem":          problem,
		"mayRetry":         mayRetry,
		"maxPagesToStore":  maxPagesToStore,
		"maxErrorsToStore": maxErrorsToStore,
	}
	if len(blocked) > 0 {
		out["blocked"] = blocked
	}
	return out, nil
}

// crawlEnd says what a webhook hears about the end of a crawl.
func crawlEnd(payload json.RawMessage) (any, error) {
	var p struct {
		RootURL      string          `json:"rootUrl"`
		CollectionID string          `json:"collectionId"`
		UserID       string          `json:"userId"`
		Counts       crawljob.Counts `json:"counts"`
		Problem      string          `json:"problem"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	event, data := crawljob.EndEvent(p.RootURL, p.CollectionID, p.UserID, p.Counts, p.Problem)
	return map[string]any{"event": event, "data": data}, nil
}

func crawlPreview(payload json.RawMessage) (any, error) {
	var p struct {
		Payload  map[string]any `json:"payload"`
		SelfHost string         `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	body, refusal := crawljob.Preview(p.Payload, crawljob.PublicAddress(p.SelfHost))
	if refusal != nil {
		body = refusal.Body()
		body["success"] = false
		return map[string]any{"status": refusal.Status, "body": body}, nil
	}
	return map[string]any{"status": 200, "body": body}, nil
}

// crawlStatus brings a crawl up to date and describes it, without its pages.
func crawlStatus(payload json.RawMessage) (any, error) {
	var p struct {
		Record      crawljob.Record `json:"record"`
		OptionsJSON *string         `json:"optionsJson"`
		Stored      crawljob.Stored `json:"stored"`
		Offset      *float64        `json:"offset"`
		Limit       *float64        `json:"limit"`
		OffsetStr   string          `json:"offsetStr"`
		LimitStr    string          `json:"limitStr"`
		Now         int64           `json:"now"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	var parsed *crawljob.StoredCrawlOptions
	if p.OptionsJSON != nil {
		opts := crawljob.ParseStoredOptions(*p.OptionsJSON, p.Record.UserID)
		parsed = &opts
		p.Record.Private = opts.Private
		p.Record.CollectionID = opts.CollectionID
		p.Record.Limit = opts.Limit
		p.Record.MaxDepth = opts.MaxDepth
	}
	record, ended := crawljob.Settle(p.Record, p.Stored, p.Now)
	var offset, limit int
	if p.OffsetStr != "" || p.LimitStr != "" || p.Offset == nil || p.Limit == nil {
		offset, limit = crawljob.ParseRangeQuery(p.OffsetStr, p.LimitStr, p.Offset, p.Limit)
	} else {
		offset, limit = crawljob.PageRange(clampInt32(*p.Offset), clampInt32(*p.Limit))
	}
	reply := crawljob.StatusReply(record, offset, limit, p.Stored.Fetched+p.Stored.Failed)
	out := map[string]any{
		"record": record, "ended": ended, "offset": offset, "limit": limit, "reply": reply,
	}
	if parsed != nil {
		out["isPrivate"] = parsed.Private
		out["allowedKeyPrefix"] = parsed.AllowedKeyPrefix
		if len(parsed.Trace) > 0 {
			reply["trace"] = parsed.Trace
		}
		if parsed.ErrorStatus != nil {
			out["errorStatus"] = *parsed.ErrorStatus
		}
		if p.OptionsJSON != nil {
			var rawBlocked struct {
				Blocked map[string]any `json:"blocked"`
			}
			if json.Unmarshal([]byte(*p.OptionsJSON), &rawBlocked) == nil && len(rawBlocked.Blocked) > 0 {
				reply["blocked"] = rawBlocked.Blocked
				out["blocked"] = rawBlocked.Blocked
			}
		}
	}
	return out, nil
}

func crawlCancel(payload json.RawMessage) (any, error) {
	var p struct {
		UserID      string `json:"userId"`
		OptionsJSON string `json:"optionsJson"`
		Found       bool   `json:"found"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	if !p.Found {
		return map[string]any{"ok": false, "status": 404, "error": "crawl_not_found"}, nil
	}
	opts := crawljob.ParseStoredOptions(p.OptionsJSON, p.UserID)
	crawlStatus := p.Status
	if crawlStatus == "" {
		crawlStatus = "cancelled"
	}
	out := map[string]any{"ok": true, "status": 200, "crawlStatus": crawlStatus}
	if opts.Private {
		out["visibility"] = "private"
	}
	return out, nil
}

func crawlStartReply(payload json.RawMessage) (any, error) {
	var p struct {
		CrawlID    string `json:"crawlId"`
		Origin     string `json:"origin"`
		Collection string `json:"collection"`
		Finished   *struct {
			crawljob.FinishedOutcome
			Blocked map[string]any `json:"blocked,omitempty"`
		} `json:"finished"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	var finished *crawljob.FinishedOutcome
	if p.Finished != nil {
		finished = &p.Finished.FinishedOutcome
	}
	status, body := crawljob.FormatStartReply(p.CrawlID, p.Origin, p.Collection, finished)
	if p.Finished != nil && len(p.Finished.Blocked) > 0 {
		body["blocked"] = p.Finished.Blocked
	}
	return map[string]any{"status": status, "body": body}, nil
}

func crawlMCPPlan(payload json.RawMessage) (any, error) {
	var p struct {
		Action       string         `json:"action"` // "read", "cancel", "should_wait", "sync_done", "queued"
		Args         map[string]any `json:"args"`
		OK           bool           `json:"ok"`
		Status       float64        `json:"status"`
		CrawlID      string         `json:"crawlId"`
		UserID       string         `json:"userId"`
		Visibility   string         `json:"visibility"`
		Collection   string         `json:"collection"`
		Async        bool           `json:"async"`
		Limit        float64        `json:"limit"`
		CrawlStatus  string         `json:"crawlStatus"`
		FetchedCount float64        `json:"fetchedCount"`
		ErrorStatus  *float64       `json:"errorStatus"`
		Blocked      map[string]any `json:"blocked"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	switch p.Action {
	case "cancel":
		status, body := crawljob.FormatMCPCancel(p.OK, clampInt32(p.Status), p.CrawlID, p.UserID, p.Visibility, p.CrawlStatus)
		return map[string]any{"status": status, "body": body}, nil
	case "should_wait":
		return map[string]any{"wait": crawljob.ShouldWaitSync(p.Async, max(0, clampInt32(p.Limit)))}, nil
	case "sync_done":
		var errStatus *int
		if p.ErrorStatus != nil {
			v := clampInt32(*p.ErrorStatus)
			errStatus = &v
		}
		status, isFailure := crawljob.FormatMCPSyncStatus(p.CrawlStatus, max(0, clampInt32(p.FetchedCount)), errStatus)
		out := map[string]any{"status": status, "isFailure": isFailure}
		if len(p.Blocked) > 0 {
			out["blocked"] = p.Blocked
		}
		return out, nil
	case "queued":
		status, body := crawljob.FormatMCPQueued(p.CrawlID, p.Collection, p.Visibility)
		return map[string]any{"status": status, "body": body}, nil
	default:
		return crawljob.ReadMCPAction(p.Args), nil
	}
}

func clampInt32(v float64) int {
	if math.IsNaN(v) {
		return 0
	}
	if v <= math.MinInt32 {
		return math.MinInt32
	}
	if v >= math.MaxInt32 {
		return math.MaxInt32
	}
	return int(math.Trunc(v))
}

// batchRequest decides whether a batch scrape may start, with which addresses, and which finished jobs make room for it.
func batchRequest(payload json.RawMessage) (any, error) {
	var p struct {
		Payload      map[string]any     `json:"payload"`
		SelfHost     string             `json:"selfHost"`
		UserID       string             `json:"userId"`
		RawUUID      string             `json:"rawUuid"`
		HasWaitUntil bool               `json:"hasWaitUntil"`
		IsMember     bool               `json:"isMember"`
		OverRate     bool               `json:"overRate"`
		Running      float64            `json:"running"`
		Kept         []crawljob.KeptJob `json:"kept"` // the jobs held now, and the new one
		Now          int64              `json:"now"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	batchID := ""
	if p.RawUUID != "" {
		batchID = crawljob.FormatBatchID(p.RawUUID)
		p.Kept = append(p.Kept, crawljob.KeptJob{ID: batchID, User: p.UserID, At: p.Now})
	}
	batch, refusal := crawljob.ReadBatch(p.Payload, p.UserID, crawljob.PublicAddress(p.SelfHost))
	if refusal == nil && p.IsMember {
		refusal = crawljob.RefuseJob("batch scrape", p.OverRate, max(0, clampInt32(p.Running)))
	}
	if refusal != nil {
		return map[string]any{"refusal": refusal}, nil
	}
	syncRequested := p.Payload["sync"] == true
	out := map[string]any{
		"batch":         batch,
		"drop":          crawljob.JobsToDrop(p.Kept, p.Now),
		"syncRequested": syncRequested,
		"runSync":       syncRequested || !p.HasWaitUntil,
	}
	if batchID != "" {
		out["job"] = crawljob.NewBatchRecord(batchID, p.UserID, batch, p.Now)
	}
	return out, nil
}

func batchReply(payload json.RawMessage) (any, error) {
	var p crawljob.BatchReplyInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return crawljob.FormatBatchReply(p), nil
}

// jobProblems says for each scrape of a batch why it failed, or "" if it did not.
func jobProblems(payload json.RawMessage) (any, error) {
	var p struct {
		Answers []struct {
			Status float64        `json:"status"`
			Body   map[string]any `json:"body"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	problems := make([]string, len(p.Answers))
	for i, a := range p.Answers {
		problems[i] = crawljob.Problem(clampInt32(a.Status), a.Body)
	}
	return map[string]any{"problems": problems}, nil
}

func webhookDelivery(payload json.RawMessage) (any, error) {
	var p struct {
		Webhook  crawljob.Webhook `json:"webhook"`
		SelfHost string           `json:"selfHost"`
		Event    string           `json:"event"`
		JobID    string           `json:"jobId"`
		Data     json.RawMessage  `json:"data"`
		Now      int64            `json:"now"` // Unix seconds
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	target, _ := crawljob.PublicAddress(p.SelfHost)(p.Webhook.URL)
	if target == nil {
		return map[string]any{"delivery": nil}, nil
	}
	return map[string]any{
		"delivery": crawljob.Deliver(p.Webhook, p.Event, p.JobID, p.Data, p.Now),
		"url":      target.String(), "signatureHeader": crawljob.SignatureHeader,
	}, nil
}
