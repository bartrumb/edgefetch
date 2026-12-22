package main

import (
	"encoding/json"
	"errors"

	"github.com/bartrumb/edgefetch/v2/internal/pagechange"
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
			Pathname  string `json:"pathname"`
			Truncated bool   `json:"truncated"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		pathname := p.Pathname
		if pathname == "" {
			pathname = p.Path
		}
		return politeness.CheckRobotsTxt(text, p.UserAgent, p.Path, pathname, p.Truncated), true, nil

	case "passages": // the passages of a Markdown page, and its title
		var p struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"passages": passages.Split(text, passages.DefaultChunkChars, passages.DefaultChunkOverlap), "title": passages.Title(p.Title),
		}, true, nil

	case "page_changes": // what is different between two versions of a page, which follow each other in text
		var p struct {
			Tracking      pagechange.Tracking `json:"tracking"`
			HasPrevious   bool                `json:"hasPrevious"`
			PreviousBytes int                 `json:"previousBytes"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		if p.PreviousBytes < 0 || p.PreviousBytes > len(text) {
			return nil, true, errors.New("previousBytes is out of range")
		}
		var previous *string
		if before := text[:p.PreviousBytes]; p.HasPrevious {
			previous = &before
		}
		return map[string]any{"fields": p.Tracking.Fields(pagechange.Compare(previous, text[p.PreviousBytes:]))}, true, nil
	}
	return nil, false, nil
}
