package main

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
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
			Call      map[string]any `json:"call"`
			SelfHost  string         `json:"selfHost"`
			RequireID bool           `json:"requireId"`
			Run       struct {
				CatalogID string `json:"catalogId"`
				Private   bool   `json:"private"`
				Now       string `json:"now"`
			} `json:"run"`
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
		if in.RequireID {
			ref := catalog.Refusal("missing_catalog_id", "")
			return map[string]any{"ok": false, "status": ref.Status, "error": ref.Body["error"], "message": ref.Body["message"]}, true, nil
		}
		call.Start.SelfHost = in.SelfHost
		plan, invalid := catalog.InitCatalogPullPlan(call.Start)
		if invalid != nil {
			return map[string]any{"ok": false, "error": invalid.ErrorCode, "message": invalid.Message}, true, nil
		}
		return map[string]any{"ok": true, "plan": plan, "run": catalog.NewRun(plan, in.Run.CatalogID, in.Run.Private, in.Run.Now)}, true, nil

	case "catalog_has_room":
		var in struct {
			Active []catalog.ActiveRun `json:"active"`
			Next   catalog.ActiveRun   `json:"next"`
			Now    int64               `json:"now"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		hasRoom := catalog.HasRoomAt(in.Active, in.Next, in.Now)
		out := map[string]any{"hasRoom": hasRoom}
		if !hasRoom {
			out["refusal"] = catalog.Refusal("catalog_busy", "")
		}
		return out, true, nil

	case "catalog_runs_to_forget":
		var in struct {
			Held []catalog.HeldRun `json:"held"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"forget": catalog.RunsToForget(in.Held)}, true, nil

	case "catalog_baseline": // the place in `runs`, newest first, of the run that `run` is compared with, or -1
		var in struct {
			Runs []catalog.CatalogStatusSummary `json:"runs"`
			Run  catalog.CatalogStatusSummary   `json:"run"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		at := slices.IndexFunc(in.Runs, func(r catalog.CatalogStatusSummary) bool { return r.IsBaselineFor(in.Run) })
		return map[string]any{"at": at}, true, nil

	case "catalog_finish_run":
		var in catalog.FinishRunInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		out, err := catalog.FinishRun(in)
		return out, true, err

	case "catalog_hashes_key":
		var in struct {
			ProductsKey string `json:"productsKey"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"key": storagekeys.HashesKey(in.ProductsKey)}, true, nil

	case "catalog_refusal":
		var in struct {
			Kind      string `json:"kind"`
			CatalogID string `json:"catalogId"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return catalog.Refusal(in.Kind, in.CatalogID), true, nil

	case "catalog_status_reply":
		var in struct {
			UserID     string `json:"userId"`
			Visibility string `json:"visibility"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		isPrivate := catalog.IsPrivateRun(in.UserID, in.Visibility)
		out := map[string]any{"isPrivate": isPrivate}
		if isPrivate {
			out["visibility"] = "private"
		}
		return out, true, nil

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

	case "catalog_sync_status":
		var in struct {
			OK        bool   `json:"ok"`
			PagesRead int    `json:"pagesRead"`
			Reason    string `json:"reason"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"status": catalog.SyncHTTPStatus(in.OK, in.PagesRead, in.Reason)}, true, nil

	default:
		return nil, false, nil
	}
}
