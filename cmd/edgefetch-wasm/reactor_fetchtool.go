package main

import (
	"encoding/json"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
)

func handleFetchToolRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "fetch_plan": // what fetch_url or fetch_batch asks a node for
		var p struct {
			fetchtool.Call
			NowMs int64 `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return fetchtool.NewPlan(p.Call, time.UnixMilli(p.NowMs)), true, nil

	case "fetch_finish": // how the reply of the node reads for the client
		var p struct {
			Plan    fetchtool.Plan     `json:"plan"`
			Status  int                `json:"status"`
			Results []fetchtool.Result `json:"results"`
			Summary map[string]any     `json:"summary"`
			NowMs   int64              `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return p.Plan.Finish(p.Status, p.Results, p.Summary, time.UnixMilli(p.NowMs)), true, nil

	case "fetch_take_article": // counts a page against the hourly limit if it is a Wikipedia article
		var p struct {
			URL    string `json:"url"`
			Caller string `json:"caller"`
			NowMs  int64  `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"refusal": fetchtool.TakeArticle(p.URL, p.Caller, time.UnixMilli(p.NowMs))}, true, nil

	case "fetch_dns_not_found": // does this error say that the domain does not exist?
		var p struct {
			Problem string `json:"problem"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if classify.IsDNSNotFound("", p.Problem) {
			return map[string]any{"reason": classify.DNSNotFoundMessage}, true, nil
		}
		return map[string]any{"reason": ""}, true, nil
	}
	return nil, false, nil
}
