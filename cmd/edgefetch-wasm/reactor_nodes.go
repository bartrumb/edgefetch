package main

import (
	"encoding/json"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/uploadclaim"
)

// handleNodesRPC serves the rules for calls that no node answered, for uploads of nodes, and for what the log says of both.
func handleNodesRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "node_call_unanswered":
		return answerWith(payload, nodecall.Unanswered.Refusal)
	case "node_job_failure":
		return answerWith(payload, func(in struct {
			SiteID    string `json:"siteId"`
			Reason    string `json:"reason"`
			Permanent bool   `json:"permanent"`
		}) map[string]any {
			status, message := nodecall.JobFailure(in.SiteID, in.Reason, in.Permanent)
			return map[string]any{"status": status, "message": message}
		})
	case "node_routed_reply":
		return answerWith(payload, nodecall.FormatRoutedReply)
	case "node_relay_reply_check":
		return answerWith(payload, func(in struct {
			IsObject bool `json:"isObject"`
			Status   any  `json:"status"`
		}) map[string]any {
			return map[string]any{"ok": nodecall.ValidRelayReplyStatus(in.IsObject, in.Status)}
		})
	case "fetch_summary": // how the requests of a call that several nodes answered went
		return answerWith(payload, func(in struct {
			Results []struct {
				Outcome classify.Outcome `json:"outcome"`
				Status  int              `json:"status"`
			} `json:"results"`
			SitesUsed []string `json:"sitesUsed"`
		}) map[string]any {
			summary := classify.Summarize(func(yield func(classify.Outcome, int) bool) {
				for _, r := range in.Results {
					if !yield(r.Outcome, r.Status) {
						return
					}
				}
			})
			return map[string]any{"summary": summary, "siteId": nodecall.DistinctSites(in.SitesUsed)}
		})
	case "robots_step": // what to do after an answer to a request for robots.txt
		return answerWith(payload, politeness.RobotsAnswer.Step)
	case "upload_allow":
		return answerWith(payload, func(in struct {
			Job    uploadclaim.Job    `json:"job"`
			Upload uploadclaim.Upload `json:"upload"`
		}) map[string]any {
			used, refusal := in.Job.Allow(in.Upload)
			out := map[string]any{"used": used, "refusal": refusal}
			if refusal == nil {
				if blob := in.Upload.AuthorizedBlob(); blob != "" {
					out["authorizedBlob"] = blob
				}
			}
			return out
		})
	case "hub_events_bound": // the entries as the log keeps them
		return answerWith(payload, func(in struct {
			Events []hubevent.Event `json:"events"`
		}) map[string]any {
			for i, event := range in.Events {
				in.Events[i] = event.Bounded()
			}
			return map[string]any{"events": in.Events, "maxInfo": hubevent.MaxInfo, "maxWarnings": hubevent.MaxWarnings}
		})
	case "hub_mcp_activity_bound":
		return answerWith(payload, func(in struct {
			Principal string `json:"principal"`
			UserAgent string `json:"userAgent"`
			Method    string `json:"method"`
		}) map[string]any {
			p, ua, m := hubevent.BoundMcpActivity(in.Principal, in.UserAgent, in.Method)
			return map[string]any{"principal": p, "userAgent": ua, "method": m}
		})
	case "node_ready_event":
		return answerWith(payload, func(in struct {
			SiteID  string         `json:"siteId"`
			Version string         `json:"version"`
			Hello   map[string]any `json:"hello"`
		}) hubevent.Event {
			return hubevent.NodeReady(in.SiteID, in.Version, in.Hello)
		})
	case "tracker_list_event":
		return answerWith(payload, func(in struct {
			Version string `json:"version"`
			Hosts   int    `json:"hosts"`
		}) hubevent.Event {
			return hubevent.TrackerListBootstrapped(in.Version, in.Hosts)
		})
	case "unsaved_event":
		return answerWith(payload, func(in hubevent.Unsaved) map[string]any { return map[string]any{"event": in.Event()} })
	}
	return nil, false, nil
}

// handleRawFetchRPC reads the body of a request to POST /fetch or /fetch/batch.
func handleRawFetchRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	if op != "raw_fetch_read" {
		return nil, false, nil
	}
	return answerWith(meta, func(in struct {
		fetchtool.RawAsk
		NowMs int64 `json:"nowMs"`
	}) map[string]any {
		call, refusal := fetchtool.ReadRaw(in.RawAsk, text, time.UnixMilli(in.NowMs))
		return map[string]any{"call": call, "refusal": refusal}
	})
}
