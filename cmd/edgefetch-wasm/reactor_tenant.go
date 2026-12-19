package main

import (
	"encoding/json"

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
	case "collections_choose": // the collections one search reads
		var call struct {
			Payload map[string]any `json:"payload"`
			UserID  string         `json:"userId"`
			Private bool           `json:"private"`
		}
		if err := json.Unmarshal(payload, &call); err != nil {
			return nil, true, err
		}
		names, isChosen := tenant.AskedCollections(call.Payload)
		collections := []tenant.Collection{}
		for _, name := range names {
			collection, refusal := tenant.ResolveCollection(name, call.UserID, call.Private)
			if refusal != nil {
				return map[string]any{"refusal": refusal}, true, nil
			}
			collections = append(collections, collection)
		}
		return map[string]any{"collections": collections, "areChosen": isChosen}, true, nil
	case "tenant_user", "collection_resolve", "collection_key", "collection_name":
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
	case "collection_name": // and the name its user knows it by
		return map[string]any{"name": tenant.CollectionName(p.Key, p.UserID)}, true, nil
	}
	return nil, false, nil
}
