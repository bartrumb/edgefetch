package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// keyedAPI is a request to a site's official API that needs a key. The hub adds the key and sends it.
type keyedAPI struct {
	ID          string            `json:"id"`
	FetchURL    string            `json:"fetchUrl"`
	Method      string            `json:"method,omitempty"`
	RequestBody string            `json:"requestBody,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Accept      string            `json:"accept"`
	MaxBytes    int64             `json:"maxBytes"`
}

// handleAdapterRPC serves hub/src/adapters.ts.
func handleAdapterRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		Category string `json:"category"`
		URL      string `json:"url"`
	}
	if op != "list_adapters" && op != "keyed_api_for_page" {
		return nil, false, nil
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, true, err
	}
	if op == "list_adapters" {
		list := extract.ListAdapters(p.Category)
		return map[string]any{
			"adapters":   list,
			"total":      len(list),
			"categories": extract.CountAdapterCategories(list),
		}, true, nil
	}
	return map[string]any{"api": keyedAPIForPage(p.URL)}, true, nil
}

// keyedAPIForPage returns nil for a page whose adapter needs no key. Job boards have public APIs.
func keyedAPIForPage(pageURL string) *keyedAPI {
	if jobs.ResolveATSPreFetchSpec(pageURL) != nil {
		return nil
	}
	pageKeys := false
	m, ok := extract.ResolveDeclarativeTwinWithOptions(pageURL, extract.DeclarativeResolveOptions{AllowPageKeyTwins: &pageKeys})
	if !ok || m == nil || m.AuthMode != "key" || !extract.IsSafeDeclarativeTwinURL(m.FetchURL) {
		return nil
	}
	return &keyedAPI{
		ID: m.ID, FetchURL: m.FetchURL, Method: m.Method, RequestBody: m.RequestBody, ContentType: m.ContentType,
		Headers: m.Headers, Accept: m.Accept, MaxBytes: int64(m.EffectiveMaxBytes()),
	}
}
