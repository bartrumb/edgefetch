package main

import (
	"encoding/json"
	"math"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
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
	case "crawl_end":
		call = crawlEnd
	case "crawl_preview":
		call = crawlPreview
	case "crawl_status":
		call = crawlStatus
	case "batch_request":
		call = batchRequest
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
		Payload  map[string]any `json:"payload"`
		SelfHost string         `json:"selfHost"`
		UserID   string         `json:"userId"`
		CrawlID  string         `json:"crawlId"`
		CanStore bool           `json:"canStore"`
		IsMember bool           `json:"isMember"`
		OverRate bool           `json:"overRate"`
		Running  int            `json:"running"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	if name := callerinput.Text(p.Payload["collectionId"]); name != "" {
		collection, refusal := tenant.ResolveCollection(name, p.UserID, callerinput.IsPrivate(p.Payload, p.UserID))
		if refusal != nil {
			return map[string]any{"refusal": refusal}, nil
		}
		p.Payload["collectionId"] = collection.Key
	}
	root, options, refusal := crawljob.ReadOptions(p.Payload, p.UserID, p.CrawlID, crawljob.PublicAddress(p.SelfHost))
	if refusal == nil && !p.CanStore {
		refusal = &callerinput.Refusal{Status: 503, Code: "tracking_not_configured", Message: "Async crawl requires META D1 binding"}
	}
	if refusal == nil && p.IsMember {
		refusal = crawljob.RefuseJob("crawl", p.OverRate, p.Running)
	}
	if refusal != nil {
		return map[string]any{"refusal": refusal}, nil
	}
	return map[string]any{
		"rootUrl": root.String(), "options": options, "stored": crawljob.StoredOptions(options),
		"collection": tenant.CollectionName(options.CollectionID, p.UserID),
	}, nil
}

// crawlStep counts what a node did in one step of a crawl.
func crawlStep(payload json.RawMessage) (any, error) {
	var p struct {
		Progress crawljob.Progress `json:"progress"`
		Answer   crawljob.Answer   `json:"answer"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	progress, problem, mayRetry := p.Progress.Add(p.Answer)
	return map[string]any{"progress": progress, "problem": problem, "mayRetry": mayRetry}, nil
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
		Record crawljob.Record `json:"record"`
		Stored crawljob.Stored `json:"stored"`
		Offset float64         `json:"offset"`
		Limit  float64         `json:"limit"`
		Now    int64           `json:"now"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	record, ended := crawljob.Settle(p.Record, p.Stored, p.Now)
	offset, limit := crawljob.PageRange(clampInt32(p.Offset), clampInt32(p.Limit))
	return map[string]any{
		"record": record, "ended": ended, "offset": offset, "limit": limit,
		"reply": crawljob.StatusReply(record, offset, limit, p.Stored.Fetched+p.Stored.Failed),
	}, nil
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
		Payload  map[string]any `json:"payload"`
		SelfHost string         `json:"selfHost"`
		UserID   string         `json:"userId"`
		IsMember bool           `json:"isMember"`
		OverRate bool           `json:"overRate"`
		Running  int            `json:"running"`

		Kept []crawljob.KeptJob `json:"kept"` // the jobs held now, and the new one
		Now  int64              `json:"now"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	batch, refusal := crawljob.ReadBatch(p.Payload, p.UserID, crawljob.PublicAddress(p.SelfHost))
	if refusal == nil && p.IsMember {
		refusal = crawljob.RefuseJob("batch scrape", p.OverRate, p.Running)
	}
	if refusal != nil {
		return map[string]any{"refusal": refusal}, nil
	}
	return map[string]any{"batch": batch, "drop": crawljob.JobsToDrop(p.Kept, p.Now)}, nil
}

// jobProblems says for each scrape of a batch why it failed, or "" if it did not.
func jobProblems(payload json.RawMessage) (any, error) {
	var p struct {
		Answers []struct {
			Status int            `json:"status"`
			Body   map[string]any `json:"body"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	problems := make([]string, len(p.Answers))
	for i, a := range p.Answers {
		problems[i] = crawljob.Problem(a.Status, a.Body)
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
