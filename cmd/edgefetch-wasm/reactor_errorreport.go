package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
)

// handleErrorReportRPC writes the request that reports failed spans to the collector and resolves telemetry state.
func handleErrorReportRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "error_report":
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
	case "error_report_state":
		var in struct {
			DoNotTrack         string `json:"doNotTrack"`
			Setting            string `json:"setting"`
			EnvEnabled         string `json:"envEnabled"`
			ConfiguredURL      string `json:"configuredUrl"`
			ConfiguredEndpoint string `json:"configuredEndpoint"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return errorreport.ResolveState(in.DoNotTrack, in.Setting, in.EnvEnabled, in.ConfiguredURL, in.ConfiguredEndpoint), true, nil
	}
	return nil, false, nil
}
