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

func mcpVaultPrepareOAuthBind(payload json.RawMessage) (any, error) {
	var p struct {
		VaultMasterKey string  `json:"vaultMasterKey"`
		UserID         string  `json:"userId"`
		State          string  `json:"state"`
		SessionCSRF    string  `json:"sessionCsrf"`
		Cookie         *string `json:"cookie"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	if p.Cookie != nil && !mcpfed.IsValidOAuthBindCookie(*p.Cookie) {
		return map[string]any{"ok": false}, nil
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
		NowMs                 int64    `json:"nowMs"`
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
		"envelopeVersion":  mcpfed.VaultPKCEEnvelopeVersion,
		"ttlMs":            mcpfed.OAuthStateTTLMs,
		"expiresAt":        p.NowMs + mcpfed.OAuthStateTTLMs,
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

// handleMcpOAuthRPC signs the hub in to connected servers.
func handleMcpOAuthRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "mcp_oauth_check":
		var p struct {
			ConfirmedAuthOrigin string          `json:"confirmedAuthOrigin"`
			Domains             json.RawMessage `json:"domains"`
			AutoRouteScrape     bool            `json:"autoRouteScrape"`
			Transport           string          `json:"transport"`
			SelfHost            string          `json:"selfHost"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		request := mcpfed.SignInRequest{
			ConfirmedAuthOrigin: p.ConfirmedAuthOrigin, Domains: p.Domains, AutoRouteScrape: p.AutoRouteScrape,
			Transport: p.Transport, SelfHost: p.SelfHost,
		}
		if err := json.Unmarshal(payload, &request.ServerIdentity); err != nil {
			return nil, true, err
		}
		connector, refusal := mcpfed.CheckSignIn(request)
		return map[string]any{"connector": connector, "refusal": refusal}, true, nil

	case "mcp_oauth_probe":
		return handled(mcpOAuthPrepareProbe(payload))

	case "mcp_oauth_hint":
		var p struct {
			Challenge string `json:"challenge"`
			SelfHost  string `json:"selfHost"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		address, refusal := mcpfed.ResourceMetadataHint(p.Challenge, p.SelfHost)
		return map[string]any{"url": address, "refusal": refusal}, true, nil

	case "mcp_oauth_start_form":
		var p struct {
			Form      json.RawMessage `json:"form"`
			FromQuery bool            `json:"fromQuery"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		input, refusal := mcpfed.ReadOAuthStartForm(p.Form, p.FromQuery)
		return map[string]any{"input": input, "refusal": refusal}, true, nil

	case "mcp_oauth_resource_metadata":
		var p struct {
			Body                string `json:"body"`
			RemoteURL           string `json:"remoteUrl"`
			ConfirmedAuthOrigin string `json:"confirmedAuthOrigin"`
			SelfHost            string `json:"selfHost"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		source := mcpfed.ValidateOAuthProtectedResource(json.RawMessage(p.Body), p.RemoteURL, p.ConfirmedAuthOrigin, p.SelfHost)
		return map[string]any{"source": source, "failure": source.FailureMeta()}, true, nil

	case "mcp_oauth_host_metadata":
		var p struct {
			Body            string                     `json:"body"`
			Source          mcpfed.OAuthPRMCheckResult `json:"source"`
			ConnectorOrigin string                     `json:"connectorOrigin"`
			SelfHost        string                     `json:"selfHost"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		meta, abort := mcpfed.ValidateOAuthAuthorizationServer(json.RawMessage(p.Body), p.Source, p.ConnectorOrigin, p.SelfHost)
		return map[string]any{"meta": meta, "abort": abort}, true, nil

	case "mcp_oauth_client":
		var p mcpfed.SignInHost
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return p.ChooseClient(), true, nil

	case "mcp_oauth_exchange":
		var p mcpfed.SignInCallback
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		request, refusal := p.Exchange()
		return map[string]any{"request": request, "refusal": refusal}, true, nil

	case "mcp_oauth_exchanged", "mcp_oauth_renewed":
		var p struct {
			mcpfed.TokenAnswer
			OAuth        mcpfed.VaultSecretOAuth `json:"oauth"`
			RemoteURL    string                  `json:"remoteUrl"`
			RemoteOrigin string                  `json:"remoteOrigin"`
			NowMs        int64                   `json:"nowMs"`
			Forced       bool                    `json:"forced"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		var oauth mcpfed.VaultSecretOAuth
		var refusal *mcpfed.SignInRefusal
		var failure *mcpfed.ExchangeFailure
		problem := ""
		if op == "mcp_oauth_exchanged" {
			oauth, refusal = mcpfed.ReadCodeExchange(p.TokenAnswer, p.OAuth, p.NowMs)
		} else {
			oauth, problem = mcpfed.ReadRenewal(p.TokenAnswer, p.OAuth, p.NowMs)
			failure = mcpfed.RenewalFailure(p.OAuth, p.NowMs, p.Forced, problem)
		}
		secret := mcpfed.OAuthSecret(oauth, p.RemoteURL, p.RemoteOrigin)
		return map[string]any{
			"secret":      secret,
			"authSummary": mcpfed.BuildMaskedAuthSummary(secret),
			"refusal":     refusal,
			"problem":     problem,
			"failure":     failure,
		}, true, nil

	case "mcp_oauth_renewal":
		var p struct {
			OAuth        mcpfed.VaultSecretOAuth `json:"oauth"`
			RemoteOrigin string                  `json:"remoteOrigin"`
			SelfHost     string                  `json:"selfHost"`
			NowMs        int64                   `json:"nowMs"`
			DeadlineAt   int64                   `json:"deadlineAt"`
			WallNowMs    int64                   `json:"wallNowMs"`
			Forced       bool                    `json:"forced"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.PlanOAuthRenewal(p.OAuth, p.RemoteOrigin, p.SelfHost, p.NowMs, p.DeadlineAt, p.WallNowMs, p.Forced), true, nil
	}
	return nil, false, nil
}
