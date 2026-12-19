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
	case "fetch_summary": // how the requests of a call that several nodes answered went
		return answerWith(payload, func(in struct {
			Results []struct {
				Outcome classify.Outcome `json:"outcome"`
				Status  int              `json:"status"`
			} `json:"results"`
		}) classify.Summary {
			return classify.Summarize(func(yield func(classify.Outcome, int) bool) {
				for _, r := range in.Results {
					if !yield(r.Outcome, r.Status) {
						return
					}
				}
			})
		})
	case "robots_step": // what to do after an answer to a request for robots.txt
		return answerWith(payload, politeness.RobotsAnswer.Step)
	case "upload_allow":
		return answerWith(payload, func(in struct {
			Job    uploadclaim.Job    `json:"job"`
			Upload uploadclaim.Upload `json:"upload"`
		}) map[string]any {
			used, refusal := in.Job.Allow(in.Upload)
			return map[string]any{"used": used, "refusal": refusal}
		})
	case "hub_events_bound": // the entries as the log keeps them
		return answerWith(payload, func(in struct {
			Events []hubevent.Event `json:"events"`
		}) map[string]any {
			for i, event := range in.Events {
				in.Events[i] = event.Bounded()
			}
			return map[string]any{"events": in.Events}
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
