package main

import (
	"encoding/json"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/passages"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// handleHubTextRawRPC serves the operations on one text file, which is passed raw.
func handleHubTextRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	switch op {
	case "robots_check": // may userAgent request path, by this robots.txt?
		var p struct {
			UserAgent string `json:"userAgent"`
			Path      string `json:"path"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		rules := politeness.ParseRobotsTxt(text, p.UserAgent, time.Time{})
		return map[string]any{"allowed": rules.Allowed(p.Path), "aiInputBlocked": rules.ContentSignalBlocked()}, true, nil

	case "passages": // the passages of a Markdown page and, with a query, the best 20
		var p struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		all := passages.Split(text, passages.DefaultChunkChars, passages.DefaultChunkOverlap)
		out := map[string]any{"passages": all}
		if p.Query != "" {
			out["ranked"] = passages.Rank(all, p.Query, 20)
		}
		return out, true, nil
	}
	return nil, false, nil
}
