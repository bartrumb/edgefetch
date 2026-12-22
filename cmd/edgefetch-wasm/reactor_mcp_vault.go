package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func mcpVaultValidateMasterKey(payload json.RawMessage) (any, error) {
	var p struct {
		VaultMasterKey string `json:"vaultMasterKey"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	clean, ok, msg := mcpfed.ValidateVaultMasterKey(p.VaultMasterKey)
	if !ok {
		return map[string]any{
			"ok":      false,
			"status":  503,
			"error":   "vault_master_key_unconfigured",
			"message": msg,
		}, nil
	}
	return map[string]any{"ok": true, "key": clean}, nil
}

func mcpVaultPrepareSeal(payload json.RawMessage) (any, error) {
	var p mcpfed.SealVaultParams
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.PrepareSealVaultEnvelope(p), nil
}

func mcpVaultPrepareUnseal(payload json.RawMessage) (any, error) {
	var p mcpfed.UnsealVaultParams
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.PrepareUnsealVaultEnvelope(p), nil
}

func mcpVaultVerifyUnseal(payload json.RawMessage) (any, error) {
	var p struct {
		mcpfed.UnsealVaultParams
		Plaintext    string `json:"plaintext"`
		ShouldReseal bool   `json:"shouldReseal"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.VerifyUnsealedVaultPlaintext(p.UnsealVaultParams, []byte(p.Plaintext), p.ShouldReseal), nil
}

// handleAPIKeyVaultRPC serves the keys for official APIs that users store in the hub.
func handleAPIKeyVaultRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		VaultMasterKey string                  `json:"vaultMasterKey"`
		UserID         string                  `json:"userId"`
		Provider       string                  `json:"provider"`
		APIKey         string                  `json:"apiKey"`
		Row            *mcpfed.SealedAPIKeyRow `json:"row"`
		Plaintext      *string                 `json:"plaintext"`
	}
	switch op {
	case "api_key_seal", "api_key_open", "api_key_opened":
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
	}
	var out any
	var refusal *mcpfed.VaultRefusal
	switch op {
	case "api_key_seal":
		out, refusal = mcpfed.SealAPIKey(p.VaultMasterKey, p.UserID, p.Provider, p.APIKey)
	case "api_key_open":
		out, refusal = mcpfed.OpenAPIKey(p.VaultMasterKey, p.UserID, p.Provider, p.Row)
	case "api_key_opened":
		var key string
		key, refusal = mcpfed.ReadOpenedAPIKey(p.UserID, p.Provider, p.Plaintext)
		out = map[string]any{"ok": true, "apiKey": key}
	default:
		return nil, false, nil
	}
	if refusal != nil {
		return refusal, true, nil
	}
	return out, true, nil
}

func mcpVaultNormalizeRows(payload json.RawMessage) (any, error) {
	var p struct {
		Rows []mcpfed.RawStoredMCPServerRow `json:"rows"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"rows": mcpfed.NormalizeStoredRows(p.Rows)}, nil
}

func mcpVaultLookup(payload json.RawMessage) (any, error) {
	var p struct {
		UserID   string `json:"userId"`
		SlugOrID string `json:"slugOrId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	uid, needle, ok := mcpfed.LookupServerKey(p.UserID, p.SlugOrID)
	return map[string]any{"ok": ok, "userId": uid, "needle": needle}, nil
}

func mcpVaultPrepareUpsert(payload json.RawMessage) (any, error) {
	var p struct {
		Row json.RawMessage `json:"row"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.PrepareUpsertRow(p.Row), nil
}

func mcpVaultOAuthState(payload json.RawMessage) (any, error) {
	var p struct {
		Mode      string          `json:"mode"`
		UserID    string          `json:"userId"`
		Domains   []string        `json:"domains"`
		ExpiresAt int64           `json:"expiresAt"`
		Row       json.RawMessage `json:"row"`
		NowMs     int64           `json:"nowMs"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	if p.Mode == "consume" {
		return map[string]any{"row": mcpfed.NormalizeOAuthStateRow(p.Row, p.NowMs)}, nil
	}
	return mcpfed.PreparePutOAuthState(p.UserID, p.Domains, p.ExpiresAt), nil
}

func mcpVaultResolveUserID(payload json.RawMessage) (any, error) {
	var p struct {
		UserID    string `json:"userId"`
		Principal string `json:"principal"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"userId": mcpfed.ResolveCallerUserID(p.UserID, p.Principal)}, nil
}

func mcpVaultPublicSummary(payload json.RawMessage) (any, error) {
	var p struct {
		Row mcpfed.StoredMCPServerRow `json:"row"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"summary": mcpfed.ToPublicMCPServerSummary(p.Row)}, nil
}

func mcpVaultFilterCachedTools(payload json.RawMessage) (any, error) {
	var p struct {
		Tools json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"tools": mcpfed.FilterSafeCachedMCPTools(p.Tools)}, nil
}
