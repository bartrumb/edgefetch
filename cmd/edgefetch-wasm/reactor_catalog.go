package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
)

func init() {
	catalogRPC = handleCatalogRPC
	catalogRawRPC = handleCatalogRawRPC
}

func handleCatalogRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	case "catalog_parse_ndjson":
		recs, approxBytes := catalog.ParseRecordsNDJSON(rawStr)
		return map[string]any{"records": recs, "bytes": approxBytes}, true, nil

	default:
		return nil, false, nil
	}
}

func handleCatalogRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "catalog_project_lean":
		var p struct {
			Record catalog.CatalogRecord `json:"record"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"lean": catalog.ProjectLeanCatalogRecord(p.Record)}, true, nil

	case "catalog_snapshot_diff":
		var p struct {
			Prev catalog.SnapshotHashBundle `json:"prev"`
			Curr catalog.SnapshotHashBundle `json:"curr"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"diff": catalog.ComputeCatalogSnapshotDiff(p.Prev, p.Curr)}, true, nil

	case "catalog_approx_hash_bytes":
		var p struct {
			Hashes *catalog.SnapshotHashBundle `json:"hashes"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"bytes": catalog.ApproxHashBundleBytes(p.Hashes)}, true, nil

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

	case "catalog_init_pull":
		var req catalog.CatalogInitRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, err
		}
		plan, valErr := catalog.InitCatalogPullPlan(req)
		if valErr != nil {
			return map[string]any{"ok": false, "error": valErr.ErrorCode, "message": valErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "plan": plan}, true, nil

	case "catalog_filter_records":
		var p struct {
			Records []catalog.CatalogRecord     `json:"records"`
			Filter  catalog.CatalogRecordFilter `json:"filter"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return catalog.FilterCatalogRecords(p.Records, p.Filter), true, nil

	default:
		return nil, false, nil
	}
}
