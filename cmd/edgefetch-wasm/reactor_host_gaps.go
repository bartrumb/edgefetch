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
			Days      any    `json:"days"`
			Limit     any    `json:"limit"`
			Unadapted any    `json:"unadapted"`
			NowMs     int64  `json:"nowMs"`
			Role      string `json:"role"`
			HasMeta   bool   `json:"hasMeta"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		asked := hostgaps.Read(p.Days, p.Limit, p.Unadapted, p.NowMs)
		if p.Role != "" && p.Role != "owner" {
			return map[string]any{
				"windowDays":    asked.Days,
				"sinceMs":       asked.SinceMs,
				"limit":         asked.Limit,
				"onlyUnadapted": asked.OnlyUnadapted,
				"mostRows":      asked.MostRows,
				"memberReply":   asked.MemberEmptyReply(p.HasMeta),
			}, true, nil
		}
		return asked, true, nil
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
