package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// handleOfficialAPIRPC serves the keys of official APIs: which one to use, where it goes, and keeping it out of sight.
func handleOfficialAPIRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "official_api_key_plan":
		var p struct {
			AdapterID string                    `json:"adapterId"`
			TargetURL string                    `json:"targetUrl"`
			Caller    extract.OfficialAPICaller `json:"caller"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return extract.PlanOfficialAPIKey(p.AdapterID, p.TargetURL, p.Caller), true, nil

	case "official_api_connector_key":
		var p struct {
			AccessToken string            `json:"accessToken"`
			Headers     map[string]string `json:"headers"`
			Prefix      string            `json:"prefix"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"apiKey": extract.OfficialAPIKeyFromConnector(p.AccessToken, p.Headers, p.Prefix)}, true, nil

	case "official_api_has_caller_keys":
		var p extract.OfficialAPICaller
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"has": len(p.CallerAPIKeys()) > 0}, true, nil

	case "official_api_companions":
		var p extract.OfficialAPICompanionInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return extract.ResolveOfficialAPICompanions(p), true, nil

	case "official_api_request":
		var p extract.OfficialAPIOutboundInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return extract.BuildOfficialAPIOutboundRequest(p), true, nil

	case "official_api_sensitive_headers":
		var p struct {
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"secrets": extract.ExtractSensitiveHeaderSecrets(p.Headers)}, true, nil

	case "official_api_same_endpoint":
		var p struct {
			A string `json:"a"`
			B string `json:"b"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"same": extract.IsSameAPIEndpointOriginAndPath(p.A, p.B)}, true, nil

	case "api_key_names": // the user and provider a stored key is filed under
		var p struct {
			UserID   string `json:"userId"`
			Provider string `json:"provider"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"userId":   extract.NormalizeAPIKeyUserID(p.UserID),
			"provider": extract.NormalizeProviderID(p.Provider),
		}, true, nil

	case "api_key_check": // a key as it is stored, and the hint that stands for it on screen
		var p struct {
			APIKey string `json:"apiKey"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		key := extract.CleanAPIKey(p.APIKey)
		return map[string]any{"apiKey": key, "hint": extract.MakeAPIKeyHint(key)}, true, nil
	}
	return nil, false, nil
}
