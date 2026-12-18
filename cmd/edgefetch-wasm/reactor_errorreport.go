package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
)

// handleErrorReportRPC writes the request that reports failed spans to the collector. The body is empty when there is
// nothing to report, and the URL when the configured one cannot be a collector.
func handleErrorReportRPC(op string, payload json.RawMessage) (any, bool, error) {
	if op != "error_report" {
		return nil, false, nil
	}
	var in struct {
		Endpoint string             `json:"endpoint"`
		Version  string             `json:"version"`
		Spans    []errorreport.Span `json:"spans"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, true, err
	}
	body := errorreport.Body(in.Spans, errorreport.Sender{
		Version: in.Version, Runtime: "workers", OS: "cloudflare", Arch: "v8", Mode: "hub",
	})
	return map[string]any{"url": errorreport.Endpoint(in.Endpoint), "body": string(body)}, true, nil
}
