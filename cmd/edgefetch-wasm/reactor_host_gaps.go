package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/hostgaps"
)

// handleHostGapsRPC serves `GET /v1/hosts/gaps`: first what to read from the fetch log, then the list made from it.
func handleHostGapsRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "host_gaps_request":
		var p struct {
			Days      any   `json:"days"`
			Limit     any   `json:"limit"`
			Unadapted any   `json:"unadapted"`
			NowMs     int64 `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return hostgaps.Read(p.Days, p.Limit, p.Unadapted, p.NowMs), true, nil
	case "host_gaps":
		var p struct {
			Asked hostgaps.Asked  `json:"asked"`
			Hosts []hostgaps.Host `json:"hosts"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"hosts": hostgaps.List(p.Hosts, p.Asked)}, true, nil
	}
	return nil, false, nil
}
