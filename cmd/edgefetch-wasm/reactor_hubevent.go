package main

import (
	"encoding/json"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/trackerlist"
)

// handleHubEventRPC writes entries for the activity log.
func handleHubEventRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "reply_events":
		var reply hubevent.Reply
		_ = json.Unmarshal(payload, &reply) // a value of a wrong type counts as missing
		return map[string]any{"events": hubevent.ForReply(reply)}, true, nil
	case "robots_bypassed_hosts":
		var in struct {
			Trace []hubevent.Step `json:"trace"`
		}
		_ = json.Unmarshal(payload, &in) // malformed trace entries count as absent
		return map[string]any{"hosts": hubevent.BypassedHosts(in.Trace)}, true, nil
	case "robots_bypass_event":
		return answerWith(payload, func(in struct {
			Actor      string   `json:"actor"`
			Problem    string   `json:"problem"` // why the list was refused
			AdminHosts []string `json:"adminHosts"`
			Effective  int      `json:"effective"`
		}) hubevent.Event {
			if in.Problem != "" {
				return hubevent.RobotsBypassRejected(in.Actor, in.Problem)
			}
			return hubevent.RobotsBypassUpdated(in.Actor, in.AdminHosts, in.Effective)
		})
	case "node_event":
		return answerWith(payload, func(in struct {
			SiteID  string `json:"siteId"`
			Arch    string `json:"arch"`
			Version string `json:"version"`
			Left    bool   `json:"left"`
			Code    int    `json:"code"`
			Reason  string `json:"reason"`
		}) hubevent.Event {
			if in.Left {
				return hubevent.NodeLeft(in.SiteID, in.Code, in.Reason)
			}
			return hubevent.NodeConnected(in.SiteID, in.Arch, in.Version)
		})
	}
	return nil, false, nil
}

// handleTrackerListRPC serves the rules for the list of tracker hosts.
func handleTrackerListRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "tracker_list_disabled":
		return answerWith(payload, func(in struct {
			Settings []string `json:"settings"`
		}) map[string]any {
			return map[string]any{"disabled": trackerlist.Disabled(in.Settings...)}
		})
	case "tracker_list_next": // where to ask next, or why the answer has no list
		return answerWith(payload, func(answer trackerlist.Answer) map[string]any {
			next, err := answer.Next()
			if err != nil {
				return map[string]any{"problem": err.Error()}
			}
			return map[string]any{"next": next}
		})
	case "tracker_list_frames":
		return answerWith(payload, func(list trackerlist.Packed) map[string]any { return map[string]any{"frames": list.Frames()} })
	}
	return nil, false, nil
}

func handleTrackerListRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	switch op {
	case "parse_tracker_list":
		return answerWith(meta, func(in struct {
			PreviousHostCount int      `json:"previousHostCount"`
			OwnOrigins        []string `json:"ownOrigins"`
		}) map[string]any {
			list, err := trackerlist.Parse(text, in.PreviousHostCount, in.OwnOrigins...)
			if err != nil {
				return map[string]any{"ok": false, "reason": err.Error()}
			}
			return map[string]any{
				"ok": true, "version": list.Version, "lastModified": list.LastModified,
				"hostCount": len(list.Hosts), "parsedHostCount": list.ParsedHosts, "hosts": strings.Join(list.Hosts, "\n"),
			}
		})
	case "validate_stored_tracker_list":
		hosts, err := trackerlist.ReadStored(text)
		if err != nil {
			return map[string]any{"ok": false, "reason": err.Error()}, true, nil
		}
		return map[string]any{"ok": true, "hostCount": len(hosts)}, true, nil
	}
	return nil, false, nil
}
