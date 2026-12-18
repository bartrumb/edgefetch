package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/rerank"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// prepareRerank builds the OpenRouter /api/v1/rerank body for the first rerank.Head(n) fused search hits; the Worker only
// sends it. An unsupported model, empty query or fewer than two hits returns ok=false (keep fused order).
func prepareRerank(payload json.RawMessage) (any, error) {
	var p struct {
		Model      string             `json:"model"`
		Query      string             `json:"query"`
		Candidates []rerank.Candidate `json:"candidates"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	body, err := rerank.BuildRequest(p.Model, p.Query, p.Candidates)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "body": string(body), "n": rerank.Head(len(p.Candidates)), "endpoint": rerank.Endpoint}, nil
}

// blendRerank validates the rerank reply and returns the blended order of the n candidates sent (indexes into the fused
// order). A malformed reply returns ok=false so the Worker keeps the fused order.
func blendRerank(payload json.RawMessage) (any, error) {
	var p struct {
		N      int     `json:"n"`
		Reply  string  `json:"reply"`
		Weight float64 `json:"weight"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	scores, err := rerank.ParseResponse([]byte(p.Reply), p.N)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	order, blended := rerank.Blend(p.N, scores, p.Weight)
	return map[string]any{"ok": true, "order": order, "scores": blended}, nil
}

// planSearch resolves a search request into providers, phases, per-provider inputs and filters (websearch.MakePlan).
func planSearch(payload json.RawMessage) (any, error) {
	var p websearch.PlanInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return websearch.MakePlan(p), nil
}

// buildSearchProviderRequest builds one provider call from its manifest; the Worker attaches the secret named by
// secretEnv and sends it.
func buildSearchProviderRequest(payload json.RawMessage) (any, error) {
	var p struct {
		Provider string          `json:"provider"`
		Input    websearch.Input `json:"input"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	req, err := websearch.BuildRequest(p.Provider, p.Input)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "request": req}, nil
}

// parseSearchProviderReply parses one provider reply (status, Retry-After, body) into normalized hits or an error.
func parseSearchProviderReply(payload json.RawMessage) (any, error) {
	var p struct {
		Provider   string          `json:"provider"`
		Input      websearch.Input `json:"input"`
		Status     int             `json:"status"`
		RetryAfter string          `json:"retryAfter"`
		Body       string          `json:"body"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return websearch.ParseReply(p.Provider, p.Input, p.Status, p.RetryAfter, []byte(p.Body)), nil
}

// parseSearchProviderHTMLReply parses a provider's HTML results page (its manifest's htmlFallback), used when JSON
// output is unavailable.
func parseSearchProviderHTMLReply(payload json.RawMessage) (any, error) {
	var p struct {
		Provider string          `json:"provider"`
		Input    websearch.Input `json:"input"`
		Status   int             `json:"status"`
		Body     string          `json:"body"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return websearch.ParseHTMLReply(p.Provider, p.Input, p.Status, []byte(p.Body)), nil
}

// countSearchHits returns the number of distinct filtered hits (the waterfall's thin-results check) and of Wikipedia article
// hits.
func countSearchHits(payload json.RawMessage) (any, error) {
	var p struct {
		Lists   []websearch.List  `json:"lists"`
		Filters websearch.Filters `json:"filters"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"matching":          websearch.CountMatching(p.Lists, p.Filters),
		"wikipediaArticles": websearch.CountWikipediaArticles(p.Lists),
	}, nil
}

func shapeCollectionHits(payload json.RawMessage) (any, error) {
	var p struct {
		Hits    []websearch.CollectionHit `json:"hits"`
		Filters websearch.Filters         `json:"filters"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"items": websearch.ShapeCollectionHits(p.Hits, p.Filters)}, nil
}

func shapeEdgeMapEntries(payload json.RawMessage) (any, error) {
	var p struct {
		Entries     []websearch.MapEntry  `json:"entries"`
		Spec        websearch.EdgeMapSpec `json:"spec"`
		HasExternal bool                  `json:"hasExternal"`
		Domain      string                `json:"domain"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"items": websearch.ShapeEdgeMapEntries(p.Entries, p.Spec, p.HasExternal, p.Domain)}, nil
}

// fuseSearchLists merges all source lists into the candidate pool by reciprocal rank (websearch.Fuse).
func fuseSearchLists(payload json.RawMessage) (any, error) {
	var p websearch.FuseInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"pool": websearch.Fuse(p)}, nil
}

// finalizeSearch returns the top results from the pool, in rerank order when given, with their scores.
func finalizeSearch(payload json.RawMessage) (any, error) {
	var p struct {
		Pool       []websearch.Entry `json:"pool"`
		MaxResults int               `json:"maxResults"`
		Order      []int             `json:"order"`
		Scores     []float64         `json:"scores"`
		Diversity  bool              `json:"diversity"`
		Detail     string            `json:"detail"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"results": websearch.Finalize(p.Pool, p.MaxResults, p.Order, p.Scores, websearch.FinalizeOptions{Diversity: p.Diversity, Detail: p.Detail})}, nil
}

// recordSearchCall updates a provider's circuit with one call's outcome (hard failure, or an empty / slow answer).
func recordSearchCall(payload json.RawMessage) (any, error) {
	var p struct {
		State websearch.BreakerState `json:"state"`
		Call  websearch.CallRecord   `json:"call"`
		NowMs int64                  `json:"nowMs"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	failed := p.Call.Code != "" || websearch.SoftFailure(p.Call)
	next := websearch.BreakerRecord(p.State, failed, p.NowMs)
	return map[string]any{"state": next, "breaker": websearch.BreakerLabel(next, p.NowMs), "code": websearch.ErrorCode(p.Call.Code)}, nil
}

// summarizeSearch builds one search's telemetry row (without the query) and the compact trace returned to the caller.
func summarizeSearch(payload json.RawMessage) (any, error) {
	var p websearch.SummaryInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return websearch.Summarize(p), nil
}

// chooseRerank resolves a search request's loose `rerank` option against SEARCH_RERANK_MODEL (see rerank.Choose).
func chooseRerank(payload json.RawMessage) (any, error) {
	var p struct {
		Option          json.RawMessage `json:"option"`
		OperatorDefault string          `json:"operatorDefault"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return rerank.Choose(p.Option, p.OperatorDefault), nil
}
