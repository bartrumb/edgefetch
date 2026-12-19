package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/company"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// handleCompanyRPC serves the part of a company lookup that the hub does itself: finding the headquarters on Google
// Maps, with the caller's connected server or with the hub's own key. A node does the rest.
func handleCompanyRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "company_places_request":
		var p company.PlanInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"request": company.PlacesRequestFor(p), "server": mcpfed.GoogleMapsMCPSlug}, true, nil

	case "company_places_call":
		var p struct {
			Tools []mcpfed.CachedMCPToolSchema `json:"tools"`
			Query string                       `json:"query"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"call": mcpfed.MapsSearch(p.Tools, p.Query)}, true, nil
	}
	return nil, false, nil
}
