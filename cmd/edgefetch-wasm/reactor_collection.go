package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

// handleCollectionRPC serves the search of a collection. The Worker asks its database for the terms in between.
func handleCollectionRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		Query string                   `json:"query"`
		Terms []string                 `json:"terms"`
		Found []passages.StoredPassage `json:"found"`
	}
	switch op {
	case "collection_terms", "collection_rank":
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
	}
	switch op {
	case "collection_terms": // the words to look for
		return map[string]any{"terms": passages.SearchTerms(p.Query)}, true, nil
	case "collection_rank": // the order, score and snippet of what was found
		return map[string]any{"hits": passages.RankStored(p.Found, p.Terms)}, true, nil
	}
	return nil, false, nil
}
