package websearch

import (
	"encoding/json"
	"strings"
)

// ReadNodeRelaySearch validates a node's /agent/relay-search request body and builds the search payload.
func ReadNodeRelaySearch(raw string, isPrivate bool) (map[string]any, bool) {
	var asked map[string]any
	if json.Unmarshal([]byte(raw), &asked) != nil || asked == nil {
		return nil, false
	}
	query, ok := asked["query"].(string)
	if !ok || strings.TrimSpace(query) == "" {
		return nil, false
	}
	payload := map[string]any{"query": query}
	if maxResults, exists := asked["maxResults"]; exists && maxResults != nil {
		payload["maxResults"] = maxResults
	}
	if mode, _ := asked["mode"].(string); mode == "serper" {
		payload["mode"] = mode
	}
	if isPrivate {
		payload["visibility"] = "private"
	}
	return payload, true
}

// FormatNodeRelaySearch shapes an executeSearchCall outcome into the /agent/relay-search wire response.
func FormatNodeRelaySearch(httpStatus int, body map[string]any) map[string]any {
	status := httpStatus
	if status == 200 {
		if okVal, exists := body["ok"].(bool); exists && !okVal {
			status = 502
		}
	}
	rawResults, _ := body["results"].([]any)
	results := make([]map[string]any, 0, len(rawResults))
	for _, item := range rawResults {
		rec, _ := item.(map[string]any)
		entry := map[string]any{}
		if v, exists := rec["title"]; exists && v != nil {
			entry["title"] = v
		}
		if v, exists := rec["url"]; exists && v != nil {
			entry["url"] = v
		}
		if v, exists := rec["content"]; exists && v != nil {
			entry["snippet"] = v
		}
		results = append(results, entry)
	}
	failedProviders := 0
	if errs, ok := body["providerErrors"].([]any); ok {
		failedProviders = len(errs)
	}
	return map[string]any{
		"status":          status,
		"results":         results,
		"failedProviders": failedProviders,
	}
}
