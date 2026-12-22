package main

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/artifactpage"
	"github.com/bartrumb/edgefetch/v2/internal/artifactsearch"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// The search_artifact ops for hub/src/artifact-read.ts searchArtifact. A document may be larger than one WASM input, so the
// Worker feeds it in chunks and holds the scanner state between calls (it survives a reactor eviction):
//
//	artifact_search_start  {args, scope}                              -> {ok, state}
//	artifact_search_feed   meta {state, final} + raw chunk            -> {ok, state, done, windows}
//	artifact_search_finish {state, artifactId, format, totalChars, texts, agent} -> the tool result
//
// Offsets are UTF-16 code units, the unit the Worker's read_artifact pages in.
func handleArtifactSearchRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "artifact_request": // what an artifact ID names, and the page asked for
		var p struct {
			ID     string   `json:"id"`
			Offset *float64 `json:"offset"`
			Limit  *float64 `json:"limit"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		kind, sha, ok := artifactpage.ReadID(p.ID)
		if !ok {
			return map[string]any{"refusal": artifactpage.InvalidID}, true, nil
		}
		out := map[string]any{"kind": kind, "sha": sha, "offset": 0, "limit": artifactpage.Limit(0), "notFound": artifactpage.NotFound}
		if p.Offset != nil {
			out["offset"] = clampRangeInt(*p.Offset, 0, math.MaxInt32)
		}
		if p.Limit != nil {
			out["limit"] = artifactpage.Limit(clampRangeInt(*p.Limit, 1, math.MaxInt32))
		}
		return out, true, nil

	case "artifact_http_open":
		var p artifactpage.HTTPRequest
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return artifactpage.OpenHTTP(p), true, nil

	case "artifact_http_headers":
		var p artifactpage.DownloadHeadersInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"headers": artifactpage.DownloadHeaders(p)}, true, nil

	case "artifact_page": // `splits` lists the units of the text that a cut must not stand before
		var p struct {
			Total  int   `json:"total"`
			Offset int   `json:"offset"`
			Limit  int   `json:"limit"`
			Splits []int `json:"splits"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return artifactpage.Cut(p.Total, p.Offset, p.Limit, func(i int) bool { return slices.Contains(p.Splits, i) }), true, nil

	case "artifact_search_start":
		var p struct {
			Args   map[string]any `json:"args"`
			Scope  string         `json:"scope"`
			ID     *string        `json:"id"`
			Format string         `json:"format"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		scope := p.Scope
		var normID string
		var isSet bool
		if scope == "" && p.ID != nil {
			normID, isSet, scope = artifactsearch.Scope(*p.ID, p.Format)
		}
		q, qErr := artifactsearch.ParseQuery(p.Args, scope)
		if qErr != nil {
			return artifactSearchError(qErr), true, nil
		}
		out := map[string]any{
			"ok":             true,
			"state":          artifactsearch.NewScanner(q, true),
			"scope":          scope,
			"notTextRefusal": artifactSearchHubError(artifactsearch.NotTextError),
		}
		if p.ID != nil {
			kind, sha, ok := artifactpage.ReadID(*p.ID)
			if !ok {
				return map[string]any{"ok": false, "status": artifactpage.InvalidID.Status, "error": artifactpage.InvalidID.Code, "message": artifactpage.InvalidID.Message}, true, nil
			}
			out["id"] = normID
			out["isSet"] = isSet
			out["kind"] = kind
			out["sha"] = sha
			out["notFound"] = artifactpage.NotFound
		}
		return out, true, nil

	case "artifact_search_finish":
		var p struct {
			State      json.RawMessage `json:"state"`
			ArtifactID string          `json:"artifactId"`
			Format     string          `json:"format"`
			TotalChars int             `json:"totalChars"`
			Texts      []string        `json:"texts"`
			// Agent sizes the reply for one /v1/agent tool message instead of an MCP client.
			Agent bool `json:"agent"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		s, err := artifactsearch.LoadScanner(p.State)
		if err != nil {
			return nil, true, err
		}
		maxChars := extract.MCPSafeInlineChars
		if p.Agent {
			maxChars = agentloop.SearchResultMaxChars
		}
		res, fErr := s.Finish(p.ArtifactID, p.Format, p.TotalChars, maxChars, p.Texts)
		if fErr != nil {
			return artifactSearchError(fErr), true, nil
		}
		return res, true, nil

	default:
		return nil, false, nil
	}
}

func handleArtifactSearchRawRPC(op string, meta json.RawMessage, chunk string) (any, bool, error) {
	if op != "artifact_search_feed" {
		return nil, false, nil
	}
	var m struct {
		State json.RawMessage `json:"state"`
		Final bool            `json:"final"`
	}
	if err := json.Unmarshal(meta, &m); err != nil {
		return nil, true, err
	}
	s, err := artifactsearch.LoadScanner(m.State)
	if err != nil {
		return nil, true, err
	}
	if fErr := s.Feed(chunk, m.Final); fErr != nil {
		return artifactSearchError(fErr), true, nil
	}
	out := map[string]any{"ok": true, "state": s, "done": m.Final || s.Done()}
	if m.Final || s.Done() {
		out["windows"] = s.Windows()
	}
	return out, true, nil
}

func artifactSearchError(e *artifactsearch.Error) map[string]any {
	return map[string]any{"ok": false, "status": e.Status, "error": e.Code, "message": e.Message}
}

func artifactSearchHubError(e *artifactsearch.Error) map[string]any {
	return map[string]any{"ok": false, "status": e.Status, "via": "hub", "error": e.Code, "message": e.Message}
}

func clampRangeInt(v float64, lo, hi int) int {
	if math.IsNaN(v) || v <= float64(lo) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	return int(math.Floor(v))
}
