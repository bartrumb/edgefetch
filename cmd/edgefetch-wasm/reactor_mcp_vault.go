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
	var p struct {
		VaultMasterKey string               `json:"vaultMasterKey"`
		UserID         string               `json:"userId"`
		RemoteOrigin   string               `json:"remoteOrigin"`
		ID             *string              `json:"id"`
		ServerID       *string              `json:"serverId"`
		Slug           *string              `json:"slug"`
		AuthType       *string              `json:"authType"`
		Payload        mcpfed.OrderedObject `json:"payload"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.PrepareSealVaultEnvelope(mcpfed.SealVaultParams{
		VaultMasterKey: p.VaultMasterKey,
		UserID:         p.UserID,
		RemoteOrigin:   p.RemoteOrigin,
		ID:             p.ID,
		ServerID:       p.ServerID,
		Slug:           p.Slug,
		AuthType:       p.AuthType,
		Payload:        p.Payload,
	}), nil
}

func mcpVaultPrepareUnseal(payload json.RawMessage) (any, error) {
	var p struct {
		VaultMasterKey string  `json:"vaultMasterKey"`
		UserID         string  `json:"userId"`
		RemoteOrigin   string  `json:"remoteOrigin"`
		RemoteURL      string  `json:"remoteUrl"`
		ID             *string `json:"id"`
		ServerID       *string `json:"serverId"`
		Slug           *string `json:"slug"`
		AuthType       *string `json:"authType"`
		SecretVersion  *int    `json:"secretVersion"`
		Ciphertext     string  `json:"ciphertext"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.PrepareUnsealVaultEnvelope(mcpfed.UnsealVaultParams{
		VaultMasterKey: p.VaultMasterKey,
		UserID:         p.UserID,
		RemoteOrigin:   p.RemoteOrigin,
		RemoteURL:      p.RemoteURL,
		ID:             p.ID,
		ServerID:       p.ServerID,
		Slug:           p.Slug,
		AuthType:       p.AuthType,
		SecretVersion:  p.SecretVersion,
		Ciphertext:     p.Ciphertext,
	}), nil
}

func mcpVaultVerifyUnseal(payload json.RawMessage) (any, error) {
	var p struct {
		VaultMasterKey      string  `json:"vaultMasterKey"`
		UserID              string  `json:"userId"`
		RemoteOrigin        string  `json:"remoteOrigin"`
		RemoteURL           string  `json:"remoteUrl"`
		ID                  *string `json:"id"`
		ServerID            *string `json:"serverId"`
		Slug                *string `json:"slug"`
		AuthType            *string `json:"authType"`
		SecretVersion       *int    `json:"secretVersion"`
		Ciphertext          string  `json:"ciphertext"`
		Plaintext           string  `json:"plaintext"`
		AttemptShouldReseal bool    `json:"attemptShouldReseal"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.VerifyUnsealedVaultPlaintext(mcpfed.UnsealVaultParams{
		VaultMasterKey: p.VaultMasterKey,
		UserID:         p.UserID,
		RemoteOrigin:   p.RemoteOrigin,
		RemoteURL:      p.RemoteURL,
		ID:             p.ID,
		ServerID:       p.ServerID,
		Slug:           p.Slug,
		AuthType:       p.AuthType,
		SecretVersion:  p.SecretVersion,
		Ciphertext:     p.Ciphertext,
	}, []byte(p.Plaintext), p.AttemptShouldReseal), nil
}

func mcpVaultIsSafeID(payload json.RawMessage) (any, error) {
	var p struct {
		Raw string `json:"raw"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"ok": mcpfed.IsSafeMCPIdentifier(p.Raw)}, nil
}

func mcpVaultIsValidSlug(payload json.RawMessage) (any, error) {
	var p struct {
		Raw string `json:"raw"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"ok": mcpfed.IsValidMCPConnectorSlug(p.Raw)}, nil
}

func mcpVaultNormalizeSlug(payload json.RawMessage) (any, error) {
	var p struct {
		RawName string `json:"rawName"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"slug": mcpfed.NormalizeMCPConnectorSlug(p.RawName)}, nil
}

func mcpVaultParseAllowedTools(payload json.RawMessage) (any, error) {
	var p struct {
		Raw json.RawMessage `json:"raw"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	allowed, ok, errCode, msg := mcpfed.ParseAllowedMCPTools(p.Raw)
	if !ok {
		return map[string]any{"ok": false, "error": errCode, "message": msg}, nil
	}
	return map[string]any{"ok": true, "allowed": allowed}, nil
}

func mcpVaultIsToolPermitted(payload json.RawMessage) (any, error) {
	var p struct {
		ServerSlug   string                     `json:"serverSlug"`
		RemoteOrigin string                     `json:"remoteOrigin"`
		Tool         mcpfed.CachedMCPToolSchema `json:"tool"`
		Allowed      []string                   `json:"allowed"`
		WriteConsent *bool                      `json:"writeConsent"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	allowedSet := make(map[string]bool, len(p.Allowed))
	for _, a := range p.Allowed {
		allowedSet[a] = true
	}
	if p.RemoteOrigin != "" || p.WriteConsent != nil {
		wc := len(allowedSet) > 0
		if p.WriteConsent != nil {
			wc = *p.WriteConsent
		}
		res := mcpfed.EvaluateMCPToolPermission(p.ServerSlug, p.RemoteOrigin, p.Tool, allowedSet, wc)
		return map[string]any{"permitted": res.Permitted, "result": res}, nil
	}
	return map[string]any{"permitted": mcpfed.IsCachedMCPToolPermitted(p.ServerSlug, p.Tool, allowedSet)}, nil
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

func mcpVaultSanitizeHeaders(payload json.RawMessage) (any, error) {
	var p struct {
		BearerToken *string         `json:"bearerToken"`
		Headers     json.RawMessage `json:"headers"`
		HasHeaders  bool            `json:"hasHeaders"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	hdrs, ok, errMsg := mcpfed.SanitizeSecretHeadersInput(p.BearerToken, p.Headers, p.HasHeaders)
	if !ok {
		return map[string]any{"ok": false, "error": errMsg}, nil
	}
	return map[string]any{"ok": true, "headers": hdrs}, nil
}

func mcpVaultMaskedAuthSummary(payload json.RawMessage) (any, error) {
	var p struct {
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	sec := decodeOptionalVaultSecret(p.Payload)
	var val mcpfed.VaultSecretPayload
	if sec != nil {
		val = *sec
	}
	return map[string]any{"summary": mcpfed.BuildMaskedAuthSummary(val)}, nil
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
