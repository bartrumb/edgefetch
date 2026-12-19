package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/rerank"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// handleSearchStepsRPC serves the decisions between the calls of one search.
func handleSearchStepsRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "search_next": // the providers to ask now
		var p struct {
			Plan    websearch.Plan     `json:"plan"`
			Step    int                `json:"step"`
			Answers []websearch.Answer `json:"answers"`
			Filters websearch.Filters  `json:"filters"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		ids, step := p.Plan.Next(p.Step, p.Answers, p.Filters)
		return map[string]any{"ids": append([]string{}, ids...), "step": step}, true, nil

	case "search_sources": // where the hits came from
		var p websearch.SourcesInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return websearch.SourcesOf(p), true, nil

	case "rerank_decide":
		var p rerank.Asked
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return rerank.Decide(p), true, nil

	case "rerank_reply": // the new order of the n candidates sent, or why the order stays
		var p struct {
			N      int    `json:"n"`
			Status int    `json:"status"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		order, scores, err := rerank.ReadReply(p.N, p.Status, []byte(p.Body))
		if err != nil {
			return map[string]any{"failure": err.Error()}, true, nil
		}
		return map[string]any{"order": order, "scores": scores}, true, nil
	}
	return nil, false, nil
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

// countSearchHits tells whether enough hits match the filters, and how many hits are Wikipedia articles.
func countSearchHits(payload json.RawMessage) (any, error) {
	var p struct {
		Lists      []websearch.List  `json:"lists"`
		Filters    websearch.Filters `json:"filters"`
		MaxResults int               `json:"maxResults"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"isEnough":          websearch.HasEnough(websearch.CountMatching(p.Lists, p.Filters), p.MaxResults),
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
