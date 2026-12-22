package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/passages"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// handleCollectionRPC serves the search of a collection. The Worker asks its database for the terms in between.
func handleCollectionRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		CollectionID *string                  `json:"collectionId"`
		Query        string                   `json:"query"`
		Limit        *float64                 `json:"limit"`
		Terms        []string                 `json:"terms"`
		Found        []passages.StoredPassage `json:"found"`
	}
	switch op {
	case "collection_terms", "collection_rank":
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
	}
	switch op {
	case "collection_terms": // the words to look for, clamped limit, and FTS5 MATCH query
		validKey := p.CollectionID == nil || tenant.ValidCollectionKey(*p.CollectionID)
		if !validKey {
			return map[string]any{"validKey": false, "terms": []string{}, "matchQuery": "", "limit": passages.ClampSearchLimit(p.Limit)}, true, nil
		}
		terms := passages.SearchTerms(p.Query)
		return map[string]any{
			"validKey":   true,
			"terms":      terms,
			"matchQuery": passages.FTSMatchQuery(terms),
			"limit":      passages.ClampSearchLimit(p.Limit),
		}, true, nil
	case "collection_rank": // the order, score and snippet of what was found
		return map[string]any{"hits": passages.RankStored(p.Found, p.Terms)}, true, nil
	}
	return nil, false, nil
}
