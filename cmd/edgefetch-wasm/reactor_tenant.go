package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// handleTenantRPC serves the names that keep one user's data apart from everything else.
func handleTenantRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		UserID  string `json:"userId"`
		Name    string `json:"name"`
		Key     string `json:"key"`
		Private bool   `json:"private"`
	}
	switch op {
	case "storage_key": // the name of an object in the bucket
		var object storagekeys.Object
		if err := json.Unmarshal(payload, &object); err != nil {
			return nil, true, err
		}
		key, err := storagekeys.Key(object)
		return map[string]any{"key": key}, true, err
	case "storage_is_sha256":
		var in struct {
			SHA256 any `json:"sha256"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		s, ok := in.SHA256.(string)
		return map[string]any{"valid": ok && artifactset.IsSHA256(s)}, true, nil
	case "storage_place":
		var in struct {
			UserID      string             `json:"userId"`
			PrivateOnly bool               `json:"privateOnly"`
			Object      storagekeys.Object `json:"object"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		place, err := storagekeys.Place(in.UserID, in.PrivateOnly, in.Object)
		return place, true, err
	case "storage_read_plan":
		var in struct {
			BlobSHA256         string `json:"blobSha256"`
			PreferredRetention string `json:"preferredRetention"`
			UserID             string `json:"userId"`
			Visibility         string `json:"visibility"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		plan, err := storagekeys.PlanArtifactRead(in.BlobSHA256, in.PreferredRetention, in.UserID, in.Visibility)
		return plan, true, err
	case "storage_recorded":
		var in struct {
			ContentSHA256 string `json:"contentSha256"`
			Retention     string `json:"retention"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return storagekeys.ValidateRecorded(in.ContentSHA256, in.Retention), true, nil
	case "storage_derived_plan":
		var in struct {
			BlobSHA256    string `json:"blobSha256"`
			ContentSHA256 string `json:"contentSha256"`
			Format        string `json:"format"`
			Version       int    `json:"version"`
			DocKeySHA256  string `json:"docKeySha256"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		plan, err := storagekeys.PlanDerivedDocument(in.BlobSHA256, in.ContentSHA256, in.Format, in.Version, in.DocKeySHA256)
		return plan, true, err
	case "agent_run_access":
		var run struct {
			Owner      string  `json:"owner"`
			Visibility string  `json:"visibility"`
			Caller     *string `json:"caller"`
		}
		if err := json.Unmarshal(payload, &run); err != nil {
			return nil, true, err
		}
		return map[string]any{"mayRead": tenant.MayReadRun(run.Owner, run.Visibility, run.Caller)}, true, nil
	case "artifact_access":
		var caller struct {
			UserID     string `json:"userId"`
			Role       string `json:"role"`
			Visibility string `json:"visibility"`
		}
		if err := json.Unmarshal(payload, &caller); err != nil {
			return nil, true, err
		}
		return map[string]any{"privateOnly": tenant.ReadsPrivateOnly(caller.UserID, caller.Role, caller.Visibility)}, true, nil
	case "collection_key_valid":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"valid": tenant.ValidCollectionKey(in.Key)}, true, nil
	case "collection_search_read":
		var in struct {
			ID          string            `json:"id"`
			UserID      string            `json:"userId"`
			Method      string            `json:"method"`
			CallPrivate bool              `json:"callPrivate"`
			QueryParams map[string]string `json:"queryParams"`
			Payload     map[string]any    `json:"payload"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		plan, refusal := tenant.ReadCollectionSearch(in.ID, in.UserID, in.Method, in.CallPrivate, in.QueryParams, in.Payload)
		return map[string]any{"ok": refusal == nil, "plan": plan, "refusal": refusal}, true, nil
	case "tenant_user", "collection_resolve", "collection_key":
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
	}
	switch op {
	case "tenant_user": // a user's name in storage keys
		return map[string]any{"user": tenant.User(p.UserID)}, true, nil
	case "collection_resolve": // the collection a caller names
		collection, refusal := tenant.ResolveCollection(p.Name, p.UserID, p.Private)
		return map[string]any{"collection": collection, "refusal": refusal}, true, nil
	case "collection_key": // the key of a collection this hub stored
		return map[string]any{"key": tenant.CollectionKey(p.Key, p.UserID, p.Private)}, true, nil
	}
	return nil, false, nil
}
