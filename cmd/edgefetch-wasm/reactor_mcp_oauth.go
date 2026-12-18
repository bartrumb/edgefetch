package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func mcpVaultPreparePKCEUnseal(payload json.RawMessage) (any, error) {
	var p struct {
		UserID       string `json:"userId"`
		RemoteOrigin string `json:"remoteOrigin"`
		Ciphertext   string `json:"ciphertext"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	hkdfInfo, aad, saltB64, ivB64, ctB64, _, _, _, ok := mcpfed.PreparePKCEStateUnseal(p.UserID, p.RemoteOrigin, p.Ciphertext)
	if !ok {
		return map[string]any{"ok": false}, nil
	}
	return map[string]any{
		"ok":       true,
		"hkdfInfo": hkdfInfo,
		"aad":      aad,
		"saltB64":  saltB64,
		"ivB64":    ivB64,
		"ctB64":    ctB64,
	}, nil
}

func mcpVaultVerifyPKCEUnseal(payload json.RawMessage) (any, error) {
	var p struct {
		Plaintext string `json:"plaintext"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	blob, ok := mcpfed.VerifyPKCEStatePlaintext([]byte(p.Plaintext))
	if !ok {
		return map[string]any{"ok": false}, nil
	}
	return map[string]any{"ok": true, "blob": blob}, nil
}

func mcpVaultPrepareOAuthBind(payload json.RawMessage) (any, error) {
	var p struct {
		VaultMasterKey string `json:"vaultMasterKey"`
		UserID         string `json:"userId"`
		State          string `json:"state"`
		SessionCSRF    string `json:"sessionCsrf"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	macKey, macMsg := mcpfed.BuildOAuthBindMACInputs(p.VaultMasterKey, p.UserID, p.State, p.SessionCSRF)
	return map[string]any{"ok": true, "macKey": macKey, "macMessage": macMsg}, nil
}

func mcpVaultPrepareOAuthPKCEInit(payload json.RawMessage) (any, error) {
	var p struct {
		UserID                string   `json:"userId"`
		RemoteOrigin          string   `json:"remoteOrigin"`
		AuthorizationEndpoint string   `json:"authorizationEndpoint"`
		TokenEndpoint         string   `json:"tokenEndpoint"`
		ClientID              string   `json:"clientId"`
		ClientSecret          string   `json:"clientSecret"`
		RedirectURI           string   `json:"redirectUri"`
		Scope                 string   `json:"scope"`
		ScopesSupported       []string `json:"scopesSupported"`
		Resource              string   `json:"resource"`
		ConfirmedAuthOrigin   string   `json:"confirmedAuthOrigin"`
		Issuer                string   `json:"issuer"`
		CodeVerifier          string   `json:"codeVerifier"`
		CodeChallenge         string   `json:"codeChallenge"`
		State                 string   `json:"state"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	blob, authURLStr, err := mcpfed.BuildPKCEAuthorizationInit(
		p.AuthorizationEndpoint, p.TokenEndpoint, p.ClientID, p.ClientSecret,
		p.RedirectURI, p.Scope, p.ScopesSupported, p.Resource,
		p.ConfirmedAuthOrigin, p.Issuer, p.CodeVerifier, p.CodeChallenge, p.State,
	)
	if err != nil {
		return nil, err
	}
	hkdfInfo, aad, plain, err := mcpfed.PreparePKCEStateSeal(p.UserID, p.RemoteOrigin, blob)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":               true,
		"authorizationUrl": authURLStr,
		"hkdfInfo":         hkdfInfo,
		"aad":              aad,
		"plaintext":        plain,
	}, nil
}

func mcpOAuthPrepareProbe(payload json.RawMessage) (any, error) {
	var p struct {
		RemoteURL           string `json:"remoteUrl"`
		ConfirmedAuthOrigin string `json:"confirmedAuthOrigin"`
		SelfHost            string `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"plan": mcpfed.PrepareOAuthProbe(p.RemoteURL, p.ConfirmedAuthOrigin, p.SelfHost)}, nil
}

func mcpOAuthValidatePRM(payload json.RawMessage) (any, error) {
	var p struct {
		PRM                 json.RawMessage `json:"prm"`
		RemoteURL           string          `json:"remoteUrl"`
		ConfirmedAuthOrigin string          `json:"confirmedAuthOrigin"`
		SelfHost            string          `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"result": mcpfed.ValidateOAuthProtectedResource(p.PRM, p.RemoteURL, p.ConfirmedAuthOrigin, p.SelfHost),
	}, nil
}

func mcpOAuthValidateASM(payload json.RawMessage) (any, error) {
	var p struct {
		ASM               json.RawMessage `json:"asm"`
		ExpectedIssuerURL string          `json:"expectedIssuerUrl"`
		AllowedAuthOrigin string          `json:"allowedAuthOrigin"`
		ConnectorOrigin   string          `json:"connectorOrigin"`
		ResourceURI       string          `json:"resourceUri"`
		PRScopes          []string        `json:"prScopes"`
		SelfHost          string          `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	meta, abort := mcpfed.ValidateOAuthAuthorizationServer(
		p.ASM, p.ExpectedIssuerURL, p.AllowedAuthOrigin, p.ConnectorOrigin, p.ResourceURI, p.PRScopes, p.SelfHost,
	)
	return map[string]any{"meta": meta, "abort": abort}, nil
}

func mcpOAuthValidateTokenEndpoint(payload json.RawMessage) (any, error) {
	var p struct {
		TokenEndpoint       string `json:"tokenEndpoint"`
		ExpectedIssuer      string `json:"expectedIssuer"`
		ConfirmedAuthOrigin string `json:"confirmedAuthOrigin"`
		RemoteOrigin        string `json:"remoteOrigin"`
		SelfHost            string `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.ValidateOAuthTokenEndpoint(
		p.TokenEndpoint, p.ExpectedIssuer, p.ConfirmedAuthOrigin, p.RemoteOrigin, p.SelfHost,
	), nil
}
