package main

import (
	"encoding/json"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
)

func handleCatalogRawRPC(op string, meta json.RawMessage, body string) (any, bool, error) {
	switch op {
	case "catalog_page": // body: products of a stored run, one JSON document per line
		var in struct {
			Filter catalog.CatalogRecordFilter  `json:"filter"`
			Run    catalog.CatalogStatusSummary `json:"run"`
			Before *catalog.RecordsPage         `json:"before"`
		}
		if err := json.Unmarshal(meta, &in); err != nil {
			return nil, true, err
		}
		records, err := catalog.ParseRecordsNDJSON(body)
		if err != nil {
			return nil, true, err
		}
		return in.Filter.PageOf(records, in.Run, in.Before), true, nil

	case "catalog_diff": // body: the hashes of the run before, a line break, the hashes of this run
		before, now, _ := strings.Cut(body, "\n")
		var old, current catalog.SnapshotHashBundle
		if err := json.Unmarshal([]byte(before), &old); err != nil {
			return nil, true, err
		}
		if err := json.Unmarshal([]byte(now), &current); err != nil {
			return nil, true, err
		}
		return catalog.ComputeCatalogSnapshotDiff(old, current), true, nil

	default:
		return nil, false, nil
	}
}

func handleCatalogRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "catalog_read_call":
		var in struct {
			Call     map[string]any `json:"call"`
			SelfHost string         `json:"selfHost"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		call := catalog.ReadCall(in.Call)
		if call.CatalogID != "" {
			if !catalog.IsValidCatalogID(call.CatalogID) {
				return map[string]any{"ok": false, "error": "invalid_catalog_id", "message": "Malformed `catalogId`."}, true, nil
			}
			return map[string]any{"ok": true, "catalogId": call.CatalogID, "wantsRecords": call.WantsRecords, "filter": call.Filter}, true, nil
		}
		call.Start.SelfHost = in.SelfHost
		plan, invalid := catalog.InitCatalogPullPlan(call.Start)
		if invalid != nil {
			return map[string]any{"ok": false, "error": invalid.ErrorCode, "message": invalid.Message}, true, nil
		}
		return map[string]any{"ok": true, "plan": plan}, true, nil

	case "catalog_resolve_tenant":
		var p struct {
			CleanUserID  string `json:"cleanUserId"`
			Principal    string `json:"principal"`
			ActiveUserID string `json:"activeUserId"`
			ActiveRole   string `json:"activeRole"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return catalog.ResolveCatalogTenantBucket(p.CleanUserID, p.Principal, p.ActiveUserID, p.ActiveRole), true, nil

	default:
		return nil, false, nil
	}
}
