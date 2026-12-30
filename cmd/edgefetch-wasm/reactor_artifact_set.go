package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/artifactpage"
	"github.com/bartrumb/edgefetch/v2/internal/artifactsearch"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
)

// handleArtifactSetRPC plans R2 lookups for an artifact set (private-first, preferred-retention-first) and exposes Go's
// set limits and 404 refusal.
func handleArtifactSetRPC(op string, payload json.RawMessage) (any, bool, error) {
	if op != "artifact_set_plan" {
		return nil, false, nil
	}
	var p struct {
		SHA         string `json:"sha"`
		Retention   string `json:"retention"`
		UserID      string `json:"userId"`
		PrivateOnly bool   `json:"privateOnly"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, true, err
	}
	order := []string{"transient", "stored"}
	if p.Retention == "stored" {
		order = []string{"stored", "transient"}
	}
	type candidate struct {
		Key       string  `json:"key"`
		Retention string  `json:"retention"`
		Owner     *string `json:"owner,omitempty"`
	}
	lookups := make([]candidate, 0, 4)
	if p.UserID != "" {
		owner := p.UserID
		for _, ret := range order {
			key, err := storagekeys.Key(storagekeys.Object{Kind: "set-index", Retention: ret, SHA256: p.SHA, UserID: &owner})
			if err != nil {
				return nil, true, err
			}
			lookups = append(lookups, candidate{Key: key, Retention: ret, Owner: &owner})
		}
	}
	if !p.PrivateOnly {
		for _, ret := range order {
			key, err := storagekeys.Key(storagekeys.Object{Kind: "set-index", Retention: ret, SHA256: p.SHA})
			if err != nil {
				return nil, true, err
			}
			lookups = append(lookups, candidate{Key: key, Retention: ret})
		}
	}
	return map[string]any{
		"maxBytes":      artifactset.MaxBytes,
		"maxIndexBytes": artifactset.MaxIndexBytes,
		"notFound":      artifactpage.NotFound,
		"lookups":       lookups,
	}, true, nil
}

// The artifact set ops for hub/src/artifact-set.ts. All take the index JSON as the raw payload; reading and hashing
// the stored objects stays in the Worker. Offsets are UTF-16 code units.
//
//	artifact_set_check        meta {sha, retention}  -> {ok, summary, blocks}      a node uploaded this index
//	artifact_set_page         meta {offset, limit}   -> {ok, totalChars, totalBytes, contentSha256, offset, blocks}
//	artifact_set_search_start meta {args, scope}     -> {ok, state, totalChars, blocks}, then artifact_search_feed per block
func handleArtifactSetRawRPC(op string, meta json.RawMessage, raw string) (any, bool, error) {
	switch op {
	case "artifact_set_check", "artifact_set_page", "artifact_set_search_start":
	default:
		return nil, false, nil
	}
	x, err := artifactset.Parse([]byte(raw))
	if err != nil {
		return map[string]any{"ok": false, "status": 422, "error": "invalid_artifact_set", "message": err.Error()}, true, nil
	}
	var m struct {
		SHA       string         `json:"sha"`
		Retention string         `json:"retention"`
		Offset    float64        `json:"offset"`
		Limit     float64        `json:"limit"`
		Args      map[string]any `json:"args"`
		Scope     string         `json:"scope"`
	}
	if err := json.Unmarshal(meta, &m); err != nil {
		return nil, true, err
	}
	switch op {
	case "artifact_set_check":
		return map[string]any{"ok": true, "summary": x.Summary(m.SHA, m.Retention), "blocks": x.Blocks, "blockTuples": x.BlockTuples()}, true, nil

	case "artifact_set_page":
		// One unit more on each side, so the Worker never splits a surrogate pair at the edge of a page.
		off := max(0, min(clampInt32(m.Offset), artifactset.MaxBytes))
		lim := max(0, min(clampInt32(m.Limit), artifactset.MaxBytes))
		span := x.Covering(max(0, off-1), lim+2, true)
		return map[string]any{
			"ok": true, "totalChars": x.Chars, "totalBytes": x.Bytes, "contentSha256": x.SHA256,
			"offset": span.Offset, "blocks": x.Blocks[span.First : span.First+span.Count],
		}, true, nil

	default:
		q, qErr := artifactsearch.ParseQuery(m.Args, m.Scope)
		if qErr != nil {
			return artifactSearchError(qErr), true, nil
		}
		span := x.From(q.StartOffset(), true)
		return map[string]any{
			"ok": true, "totalChars": x.Chars, "blocks": x.Blocks[span.First:],
			"state": artifactsearch.NewPartialScanner(q, true, span.Offset, span.Line, artifactset.SearchBytesPerCall),
		}, true, nil
	}
}
