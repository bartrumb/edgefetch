package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/inlinebody"
	"github.com/bartrumb/edgefetch/v2/internal/noderequest"
	"github.com/bartrumb/edgefetch/v2/internal/uploadclaim"
)

// handleNodeRequestRPC serves what passes between the hub and its nodes: requests, uploads and stored bodies.
func handleNodeRequestRPC(op string, payload json.RawMessage) (any, bool, error) {
	read := func(p any) error { return json.Unmarshal(payload, p) }
	switch op {
	case "node_request":
		var p struct {
			Payload map[string]any     `json:"payload"`
			Caller  noderequest.Caller `json:"caller"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.Read(p.Payload, p.Caller), true, nil
	case "scrape_open": // a scrape by a node or by a server that the caller connected
		var p struct {
			Payload        map[string]any `json:"payload"`
			UserID         string         `json:"userId"`
			MayCallServers bool           `json:"mayCallServers"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.OpenScrape(p.Payload, p.UserID, p.MayCallServers), true, nil
	case "node_missing":
		var p noderequest.Plan
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return p.NoNode(), true, nil
	case "node_search_mode":
		var p struct {
			Configured []string `json:"configured"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return map[string]any{"mode": noderequest.SearchMode(p.Configured)}, true, nil
	case "page_indexable":
		var p struct {
			State string `json:"state"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return map[string]any{"isPage": classify.IsPage(p.State)}, true, nil
	case "encode_urls":
		var p struct {
			Value any `json:"value"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return map[string]any{"value": extract.EncodeRecordURLs(p.Value)}, true, nil
	case "upload_claim":
		var p struct {
			Headers map[string]string `json:"headers"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		claim, refusal := uploadclaim.Read(func(name string) string { return p.Headers[name] })
		return map[string]any{"claim": claim, "refusal": refusal}, true, nil
	case "inline_bodies":
		var p struct {
			Results      []inlinebody.Result `json:"results"`
			BudgetBytes  int                 `json:"budgetBytes"`
			PerItemBytes int                 `json:"perItemBytes"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		load, left := inlinebody.Choose(p.Results, p.BudgetBytes, p.PerItemBytes)
		return map[string]any{"load": load, "left": left}, true, nil
	}
	return nil, false, nil
}
