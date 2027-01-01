package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// searchHealth is shared by all searches of this instance.
var searchHealth websearch.Health

// handleSearchRPC runs a web search (websearch.Search): start it, or pass its state with how a call ended.
func handleSearchRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "relay_search_read":
		return answerWith(payload, func(in struct {
			Raw       string `json:"raw"`
			IsPrivate bool   `json:"isPrivate"`
		}) map[string]any {
			out, ok := websearch.ReadNodeRelaySearch(in.Raw, in.IsPrivate)
			return map[string]any{"ok": ok, "payload": out}
		})
	case "relay_search_format":
		return answerWith(payload, func(in struct {
			Status int            `json:"status"`
			Body   map[string]any `json:"body"`
		}) map[string]any {
			return websearch.FormatNodeRelaySearch(in.Status, in.Body)
		})
	case "photo_inspect":
		return answerWith(payload, func(in struct {
			Mode        string                    `json:"mode"`
			URL         string                    `json:"url"`
			SelfHost    string                    `json:"selfHost"`
			HeadBase64  string                    `json:"headBase64"`
			ContentType string                    `json:"contentType"`
			Sources     any                       `json:"sources"`
			Ask         websearch.PhotoAsk        `json:"ask"`
			Result      websearch.PhotoNodeResult `json:"result"`
		}) any {
			switch in.Mode {
			case "url":
				clean, valid := websearch.ValidatePhotoFetchURL(in.URL, in.SelfHost)
				return map[string]any{"valid": valid, "url": clean}
			case "bytes":
				raw, err := base64.StdEncoding.DecodeString(in.HeadBase64)
				if err != nil {
					return websearch.PhotoInfo{}
				}
				return websearch.InspectPhotoResponse(raw, in.ContentType)
			case "call": // the call a node gets for one picture
				return map[string]any{"call": websearch.PhotoCall(in.Ask)}
			case "reply": // what the node's result means for the picture
				return websearch.ReadPhotoReply(in.Result)
			case "limits":
				return map[string]any{
					"maxBytes": websearch.PhotoMaxBytes, "sniffBytes": websearch.PhotoSniffBytes, "sniffMaxBytes": websearch.PhotoSniffMaxBytes,
					"requestId": websearch.PhotoRequestID, "prefix": storagekeys.PhotoPrefix,
				}
			case "groups":
				groups := websearch.RequestedSourceGroups(in.Sources)
				if groups == nil {
					groups = []string{}
				}
				return map[string]any{"groups": groups}
			default:
				return map[string]any{"valid": false}
			}
		})
	case "search_step":
	default:
		return nil, false, nil
	}
	var p struct {
		Start *websearch.SearchInput `json:"start"`
		State *websearch.Search      `json:"state"`
		Event websearch.SearchEvent  `json:"event"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, true, err
	}
	state, action := p.State, websearch.SearchAction{}
	switch {
	case p.Start != nil:
		refusal, err := chooseCollections(p.Start, p.Start.UserID)
		if err != nil {
			action.Reply = &websearch.SearchReply{
				Status: 400,
				Via:    "hub",
				Body:   map[string]any{"ok": false, "error": "invalid_payload", "message": "Invalid search JSON payload."},
			}
			break
		}
		if refusal != nil {
			action.Reply = &websearch.SearchReply{Status: refusal.Status, Via: "hub", Body: refusal.Body()}
			if p.Start.Private {
				action.Reply.Body["visibility"] = "private"
			}
			break
		}
		state, action = websearch.StartSearch(&searchHealth, *p.Start)
	case state != nil:
		action = state.Step(&searchHealth, p.Event)
	default:
		return nil, true, errors.New("state or start is required")
	}
	return map[string]any{"state": state, "action": action}, true, nil
}

// chooseCollections finds the stored collections that the caller may and wants to search.
func chooseCollections(in *websearch.SearchInput, userID string) (*callerinput.Refusal, error) {
	var asked map[string]any
	if err := json.Unmarshal(in.Payload, &asked); err != nil {
		return nil, err
	}
	names, isChosen := tenant.AskedCollections(asked)
	in.CollectionsChosen = isChosen
	for _, name := range names {
		c, refusal := tenant.ResolveCollection(name, userID, in.Private)
		if refusal != nil {
			return refusal, nil
		}
		in.Collections = append(in.Collections, websearch.StoredCollection{Key: c.Key, Name: c.Name})
	}
	return nil, nil
}
