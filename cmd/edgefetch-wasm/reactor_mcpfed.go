package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func decodeOptionalVaultSecret(raw json.RawMessage) *mcpfed.VaultSecretPayload {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	parsedAny, err := mcpfed.ParseOrderedJSON(raw, 16)
	if err != nil {
		return nil
	}
	obj, ok := parsedAny.(mcpfed.OrderedObject)
	if !ok {
		return nil
	}
	sec, err := mcpfed.ParseVaultSecretPayloadObject(obj)
	if err != nil {
		return nil
	}
	return &sec
}

// handled marks an operation's answer as served by this handler.
func handled(out any, err error) (any, bool, error) { return out, true, err }

func handleMcpRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "mcp_vault_validate_master_key":
		return handled(mcpVaultValidateMasterKey(payload))
	case "mcp_vault_prepare_seal":
		return handled(mcpVaultPrepareSeal(payload))
	case "mcp_vault_prepare_unseal":
		return handled(mcpVaultPrepareUnseal(payload))
	case "mcp_vault_verify_unseal":
		return handled(mcpVaultVerifyUnseal(payload))
	case "mcp_vault_prepare_pkce_unseal":
		return handled(mcpVaultPreparePKCEUnseal(payload))
	case "mcp_vault_prepare_oauth_bind":
		return handled(mcpVaultPrepareOAuthBind(payload))
	case "mcp_vault_prepare_oauth_pkce_init":
		return handled(mcpVaultPrepareOAuthPKCEInit(payload))
	case "mcp_vault_normalize_rows":
		return handled(mcpVaultNormalizeRows(payload))
	case "mcp_vault_lookup":
		return handled(mcpVaultLookup(payload))
	case "mcp_vault_prepare_upsert":
		return handled(mcpVaultPrepareUpsert(payload))
	case "mcp_vault_oauth_state":
		return handled(mcpVaultOAuthState(payload))
	case "mcp_exchange_budget":
		return handled(mcpExchangeBudget(payload))
	case "mcp_initialize_rpc":
		return handled(mcpInitializeRPC(payload))
	case "mcp_server_http_step":
		return handled(mcpServerHTTPStep(payload))
	case "mcp_server_secret_gate":
		return handled(mcpServerSecretGate(payload))
	case "mcp_vendor_directory":
		return handled(mcpVendorDirectory())
	case "mcp_virtual_credential":
		return handled(mcpVirtualCredential(payload))
	case "mcp_vault_resolve_user_id":
		return handled(mcpVaultResolveUserID(payload))
	case "mcp_vault_public_summary":
		return handled(mcpVaultPublicSummary(payload))
	case "mcp_vault_filter_cached_tools":
		return handled(mcpVaultFilterCachedTools(payload))
	case "mcp_fed_select_scrape_tool":
		return handled(mcpFedSelectScrapeTool(payload))
	case "mcp_fed_build_outbound_headers":
		return handled(mcpFedBuildOutboundHeaders(payload))
	case "mcp_reg_check_https_url":
		return handled(mcpRegistryCheckHTTPSURL(payload))
	case "mcp_directory_requests":
		return handled(mcpDirectoryRequests(payload))
	case "mcp_directory_merge":
		return handled(mcpDirectoryMerge(payload))
	default:
		return nil, false, nil
	}
}

func mcpVendorDirectory() (any, error) {
	return map[string]any{"entries": mcpfed.OfficialVendorDirectory()}, nil
}

func mcpExchangeBudget(payload json.RawMessage) (any, error) {
	var p struct {
		NowMs     int64    `json:"nowMs"`
		TimeoutMs *float64 `json:"timeoutMs"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	deadlineAt, remainingBytes := mcpfed.ExchangeBudget(p.NowMs, p.TimeoutMs)
	return map[string]any{"deadlineAt": deadlineAt, "remainingBytes": remainingBytes}, nil
}

func mcpInitializeRPC(payload json.RawMessage) (any, error) {
	var p struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"rpc": mcpfed.InitializeRPC(p.Version)}, nil
}

func mcpServerHTTPStep(payload json.RawMessage) (any, error) {
	var p mcpfed.ServerHTTPStepInput
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.EvaluateServerHTTPStep(p), nil
}

func mcpServerSecretGate(payload json.RawMessage) (any, error) {
	var p struct {
		Row mcpfed.StoredMCPServerRow `json:"row"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.GateServerSecret(p.Row), nil
}

func mcpVirtualCredential(payload json.RawMessage) (any, error) {
	var p struct {
		Secret         json.RawMessage `json:"secret"`
		FallbackAPIKey string          `json:"fallbackApiKey"`
		ServerID       string          `json:"serverId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	credential, refusal := mcpfed.ResolveVirtualRESTCredential(decodeOptionalVaultSecret(p.Secret), p.FallbackAPIKey, p.ServerID)
	return map[string]any{"credential": credential, "refusal": refusal}, nil
}

func mcpFedSelectScrapeTool(payload json.RawMessage) (any, error) {
	var p struct {
		Servers             []mcpfed.StoredMCPServerRow `json:"servers"`
		TargetURL           string                      `json:"targetUrl"`
		Query               string                      `json:"query"`
		PreferMCP           bool                        `json:"preferMcp"`
		HasAllowedServerIDs bool                        `json:"hasAllowedServerIds"`
		AllowedServerIDs    []string                    `json:"allowedServerIds"`
		AllowedTools        json.RawMessage             `json:"allowedTools"`
		SelfHost            string                      `json:"selfHost"`
		CallerUserID        string                      `json:"callerUserId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	srvSet := make(map[string]bool, len(p.AllowedServerIDs))
	for _, id := range p.AllowedServerIDs {
		srvSet[id] = true
	}
	allowed, ok, _, _ := mcpfed.ParseAllowedMCPTools(p.AllowedTools)
	if !ok {
		return map[string]any{"plan": mcpfed.ScrapeMCPPlan{}}, nil
	}
	toolSet := make(map[string]bool, len(allowed))
	for _, t := range allowed {
		toolSet[t] = true
	}
	plan := mcpfed.SelectScrapeMCPCandidate(
		p.Servers, p.TargetURL, p.Query, p.PreferMCP,
		p.HasAllowedServerIDs, srvSet, toolSet, p.SelfHost, p.CallerUserID,
	)
	return map[string]any{"plan": plan}, nil
}

func mcpFedBuildOutboundHeaders(payload json.RawMessage) (any, error) {
	var p struct {
		Secret       json.RawMessage `json:"secret"`
		TargetOrigin string          `json:"targetOrigin"`
		SessionID    string          `json:"sessionId"`
		SSE          bool            `json:"sse"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	hdrs, ok, errMsg := mcpfed.BuildPinnedOutboundHeaders(decodeOptionalVaultSecret(p.Secret), p.TargetOrigin, p.SessionID, p.SSE)
	if !ok {
		return map[string]any{"ok": false, "error": errMsg}, nil
	}
	return map[string]any{"ok": true, "headers": hdrs}, nil
}

func mcpRegistryCheckHTTPSURL(payload json.RawMessage) (any, error) {
	var p struct {
		RawURL   string `json:"rawUrl"`
		SelfHost string `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.IsSafePublicHTTPSURL(p.RawURL, p.SelfHost), nil
}

func mcpDirectoryRequests(payload json.RawMessage) (any, error) {
	var in struct {
		Q           *string `json:"q"`
		Query       *string `json:"query"`
		RemoteOnly  any     `json:"remoteOnly"`
		Limit       any     `json:"limit"`
		SelfHost    string  `json:"selfHost"`
		HasGlamaKey bool    `json:"hasGlamaKey"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	search := mcpfed.ReadDirectoryQuery(in.Q, in.Query, in.RemoteOnly, in.Limit, in.SelfHost, in.HasGlamaKey)
	return map[string]any{
		"search":       search,
		"requests":     search.Requests(),
		"cacheKey":     search.CacheKey(),
		"fullTtlMs":    mcpfed.RegistryCacheTTLMs,
		"partialTtlMs": mcpfed.RegistryPartialCacheTTLMs,
	}, nil
}

func mcpDirectoryMerge(payload json.RawMessage) (any, error) {
	var p struct {
		Search  mcpfed.DirectorySearch   `json:"search"`
		Answers []mcpfed.DirectoryAnswer `json:"answers"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return p.Search.Merge(p.Answers), nil
}

// answeredCall is the tool call that an answer belongs to.
type answeredCall struct {
	Row             mcpfed.StoredMCPServerRow `json:"row"`
	Access          mcpfed.ServerAccess       `json:"access"`
	ToolName        string                    `json:"toolName"`
	SanitizeBaseURL string                    `json:"sanitizeBaseUrl"`
	TokenRefreshed  bool                      `json:"tokenRefreshed"`
	Secret          json.RawMessage           `json:"secret"`
	ExtraSecrets    []string                  `json:"extraSecrets"`
}

func (c answeredCall) reply(rpc mcpfed.OrderedObject) map[string]any {
	status, body := mcpfed.SanitizeCallToolRPCResponseWithExtra(
		rpc, c.Row.Slug, c.Row.Name, c.Row.RemoteOrigin, c.ToolName,
		c.SanitizeBaseURL, c.Access.SelfHost, c.TokenRefreshed, decodeOptionalVaultSecret(c.Secret), c.ExtraSecrets...,
	)
	return c.keepable(status, body)
}

func (c answeredCall) keepable(status int, body mcpfed.OrderedObject) map[string]any {
	reply := mcpfed.QueryReply{Status: status, Body: mcpfed.HideSharedServer(body, c.Row, c.Access.CallerID)}
	return map[string]any{"status": status, "body": reply.Body, "mayKeep": reply.MayKeep()}
}

func handleMcpRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	case "mcp_fed_sanitize_structured":
		var m struct {
			BaseURL                string          `json:"baseUrl"`
			ApplyRedact            bool            `json:"applyRedact"`
			RedactSecret           json.RawMessage `json:"redactSecret"`
			MaxDepth               int             `json:"maxDepth"`
			MaxEntriesPerContainer int             `json:"maxEntriesPerContainer"`
			MaxNodeBudget          int             `json:"maxNodeBudget"`
			MaxStringChars         int             `json:"maxStringChars"`
			MaxTotalChars          *int            `json:"maxTotalChars"`
		}
		if len(meta) > 0 {
			if err := json.Unmarshal(meta, &m); err != nil {
				return nil, true, err
			}
		}
		parsedAny, err := mcpfed.ParseOrderedJSON([]byte(rawStr), 128)
		if err != nil {
			return mcpfed.SanitizedConnectorStructuredResult{
				Value:          "[truncated]",
				Sanitized:      true,
				FullySanitized: false,
				Truncated:      true,
				Triggers:       []string{},
			}, true, nil
		}
		return mcpfed.SanitizeConnectorStructuredValue(parsedAny, mcpfed.StructuredSanitizeOptions{
			BaseURL:                m.BaseURL,
			ApplyRedact:            m.ApplyRedact,
			RedactSecret:           decodeOptionalVaultSecret(m.RedactSecret),
			MaxDepth:               m.MaxDepth,
			MaxEntriesPerContainer: m.MaxEntriesPerContainer,
			MaxNodeBudget:          m.MaxNodeBudget,
			MaxStringChars:         m.MaxStringChars,
			MaxTotalChars:          m.MaxTotalChars,
		}), true, nil

	case "mcp_fed_parse_sse_rpc":
		var m struct {
			ExpectedID mcpfed.RPCID `json:"expectedId"`
			Ended      *bool        `json:"ended"`
		}
		if len(meta) > 0 {
			if err := json.Unmarshal(meta, &m); err != nil {
				return nil, true, err
			}
		}
		if m.Ended != nil {
			rpc, ok, consumed := mcpfed.ParseSSEJSONRPCStream(rawStr, *m.Ended, m.ExpectedID)
			if !ok {
				return map[string]any{"rpc": nil, "consumed": consumed}, true, nil
			}
			return map[string]any{"rpc": rpc, "consumed": consumed}, true, nil
		}
		rpc, ok := mcpfed.ParseSSEJSONRPCResponse(rawStr, m.ExpectedID)
		if !ok {
			return map[string]any{"rpc": nil}, true, nil
		}
		return map[string]any{"rpc": rpc}, true, nil

	case "mcp_fed_parse_remote_rpc":
		var m struct {
			ContentType string       `json:"contentType"`
			ExpectedID  mcpfed.RPCID `json:"expectedId"`
		}
		if len(meta) > 0 {
			if err := json.Unmarshal(meta, &m); err != nil {
				return nil, true, err
			}
		}
		rpc, depthExceeded, found := mcpfed.ParseRemoteJSONRPCBody(rawStr, m.ContentType, m.ExpectedID)
		out := map[string]any{
			"found":         found,
			"depthExceeded": depthExceeded,
		}
		if found {
			out["rpc"] = rpc
		}
		return out, true, nil

	case "mcp_fed_parse_and_sanitize_call_result":
		var m struct {
			answeredCall
			ContentType       string       `json:"contentType"`
			ExpectedID        mcpfed.RPCID `json:"expectedId"`
			AllowSessionRetry bool         `json:"allowSessionRetry"`
		}
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		rpc, depthExceeded, found := mcpfed.ParseRemoteJSONRPCBody(rawStr, m.ContentType, m.ExpectedID)
		if depthExceeded || !found {
			return map[string]any{"found": found, "depthExceeded": depthExceeded}, true, nil
		}
		if m.AllowSessionRetry && mcpfed.AsksForSession(rpc) {
			return map[string]any{"found": true, "needsSessionInit": true}, true, nil
		}
		return map[string]any{"found": true, "call": m.reply(rpc)}, true, nil

	case "mcp_fed_sanitize_call_result":
		var m answeredCall
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		parsedAny, err := mcpfed.ParseOrderedJSON([]byte(rawStr), 64)
		if err != nil {
			return nil, true, fmt.Errorf("invalid rpc JSON: %w", err)
		}
		rpcObj, isObj := parsedAny.(mcpfed.OrderedObject)
		if !isObj {
			return nil, true, fmt.Errorf("expected rpc JSON object")
		}
		return m.reply(rpcObj), true, nil

	case "mcp_virtual_sanitize_answer":
		var m answeredCall
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		status, body := mcpfed.SanitizeVirtualRESTAnswer(
			rawStr, m.Row.Slug, m.Row.Name, m.Row.RemoteOrigin, m.ToolName, m.Access.SelfHost,
			decodeOptionalVaultSecret(m.Secret), m.ExtraSecrets...,
		)
		return m.keepable(status, body), true, nil

	case "mcp_directory_read":
		var m struct {
			Search mcpfed.DirectorySearch `json:"search"`
			Source string                 `json:"source"`
		}
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		entries, err := m.Search.ReadAnswer(m.Source, rawStr)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"entries": entries}, true, nil

	default:
		return nil, false, nil
	}
}
