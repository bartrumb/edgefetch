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
	case "mcp_vault_verify_pkce_unseal":
		return handled(mcpVaultVerifyPKCEUnseal(payload))
	case "mcp_vault_prepare_oauth_bind":
		return handled(mcpVaultPrepareOAuthBind(payload))
	case "mcp_vault_prepare_oauth_pkce_init":
		return handled(mcpVaultPrepareOAuthPKCEInit(payload))
	case "mcp_vault_is_safe_id":
		return handled(mcpVaultIsSafeID(payload))
	case "mcp_vault_is_valid_slug":
		return handled(mcpVaultIsValidSlug(payload))
	case "mcp_vault_normalize_slug":
		return handled(mcpVaultNormalizeSlug(payload))
	case "mcp_vault_parse_allowed_tools":
		return handled(mcpVaultParseAllowedTools(payload))
	case "mcp_vault_is_tool_permitted":
		return handled(mcpVaultIsToolPermitted(payload))
	case "mcp_vendor_directory":
		return handled(mcpVendorDirectory())
	case "mcp_closed_api":
		return handled(mcpClosedAPI(payload))
	case "mcp_listed_tools":
		return handled(mcpListedTools(payload))
	case "mcp_decide_tool_call":
		return handled(mcpDecideToolCall(payload))
	case "mcp_virtual_server":
		return handled(mcpVirtualServer(payload))
	case "mcp_virtual_plan":
		return handled(mcpVirtualPlan(payload))
	case "mcp_virtual_credential":
		return handled(mcpVirtualCredential(payload))
	case "mcp_vault_resolve_user_id":
		return handled(mcpVaultResolveUserID(payload))
	case "mcp_vault_public_summary":
		return handled(mcpVaultPublicSummary(payload))
	case "mcp_vault_sanitize_headers":
		return handled(mcpVaultSanitizeHeaders(payload))
	case "mcp_vault_masked_auth_summary":
		return handled(mcpVaultMaskedAuthSummary(payload))
	case "mcp_vault_filter_cached_tools":
		return handled(mcpVaultFilterCachedTools(payload))
	case "mcp_vault_oauth_prepare_probe":
		return handled(mcpOAuthPrepareProbe(payload))
	case "mcp_vault_oauth_validate_prm":
		return handled(mcpOAuthValidatePRM(payload))
	case "mcp_vault_oauth_validate_asm":
		return handled(mcpOAuthValidateASM(payload))
	case "mcp_vault_oauth_validate_token_ep":
		return handled(mcpOAuthValidateTokenEndpoint(payload))
	case "mcp_fed_neutralize_boundary_tags":
		return handled(mcpFedNeutralizeBoundaryTags(payload))
	case "mcp_fed_format_envelope":
		return handled(mcpFedFormatEnvelope(payload))
	case "mcp_fed_extract_markdown":
		return handled(mcpFedExtractMarkdown(payload))
	case "mcp_fed_match_context":
		return handled(mcpFedMatchContext(payload))
	case "mcp_fed_select_scrape_tool":
		return handled(mcpFedSelectScrapeTool(payload))
	case "mcp_fed_build_outbound_headers":
		return handled(mcpFedBuildOutboundHeaders(payload))
	case "mcp_fed_canonical_cache_key":
		return handled(mcpFedCanonicalCacheKey(payload))
	case "mcp_reg_strip_smuggling":
		return handled(mcpRegistryStripSmuggling(payload))
	case "mcp_reg_check_https_url":
		return handled(mcpRegistryCheckHTTPSURL(payload))
	case "mcp_reg_validate_domains":
		return handled(mcpRegistryValidateDomains(payload))
	case "mcp_directory_requests":
		return handled(mcpDirectoryRequests(payload))
	case "mcp_directory_merge":
		return handled(mcpDirectoryMerge(payload))
	case "mcp_reg_is_community_blocked":
		return handled(mcpRegistryIsCommunityBlocked(payload))
	default:
		return nil, false, nil
	}
}

func mcpVendorDirectory() (any, error) {
	return map[string]any{"entries": mcpfed.OfficialVendorDirectory()}, nil
}

func mcpClosedAPI(payload json.RawMessage) (any, error) {
	var p struct {
		Identifiers []string `json:"identifiers"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.CheckClosedAPIMCPTarget(p.Identifiers...), nil
}

func mcpListedTools(payload json.RawMessage) (any, error) {
	var p struct {
		Slug         string                       `json:"slug"`
		RemoteOrigin string                       `json:"remoteOrigin"`
		Tools        []mcpfed.CachedMCPToolSchema `json:"tools"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"tools": mcpfed.ListedVendorTools(p.Slug, p.RemoteOrigin, p.Tools)}, nil
}

func mcpDecideToolCall(payload json.RawMessage) (any, error) {
	var p mcpfed.ToolCallRequest
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.DecideToolCall(p), nil
}

func mcpVirtualServer(payload json.RawMessage) (any, error) {
	var p struct {
		Slug        string `json:"slug"`
		RemoteURL   string `json:"remoteUrl"`
		CachedTools int    `json:"cachedTools"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	server, ok := mcpfed.VirtualServerForRow(p.Slug, p.RemoteURL, p.CachedTools)
	if !ok {
		return map[string]any{"server": nil}, nil
	}
	return map[string]any{"server": server}, nil
}

func mcpVirtualPlan(payload json.RawMessage) (any, error) {
	var p mcpfed.VirtualCallRequest
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return mcpfed.PlanVirtualCall(p), nil
}

func mcpVirtualCredential(payload json.RawMessage) (any, error) {
	var p struct {
		Secret json.RawMessage `json:"secret"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	credential, ok := mcpfed.RESTCredentialFor(decodeOptionalVaultSecret(p.Secret))
	if !ok {
		return map[string]any{"credential": nil}, nil
	}
	return map[string]any{"credential": credential}, nil
}

func mcpFedNeutralizeBoundaryTags(payload json.RawMessage) (any, error) {
	var p struct {
		Input string `json:"input"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"out": mcpfed.NeutralizeUntrustedMCPBoundaryTags(p.Input)}, nil
}

func mcpFedFormatEnvelope(payload json.RawMessage) (any, error) {
	var p struct {
		Tag        string               `json:"tag"`
		Attributes mcpfed.OrderedObject `json:"attributes"`
		Content    string               `json:"content"`
		MaxChars   int                  `json:"maxChars"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{
		"out": mcpfed.FormatFenceSafeUntrustedMCPEnvelope(p.Tag, p.Attributes, p.Content, p.MaxChars),
	}, nil
}

func mcpFedExtractMarkdown(payload json.RawMessage) (any, error) {
	var p struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"markdown": mcpfed.ExtractMarkdownFromQueryMCPBody(p.Body)}, nil
}

func mcpFedMatchContext(payload json.RawMessage) (any, error) {
	var p struct {
		Servers []mcpfed.StoredMCPServerRow `json:"servers"`
		Query   string                      `json:"query"`
		URLs    []string                    `json:"urls"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"matches": mcpfed.MatchConnectedMCPsForContext(p.Servers, p.Query, p.URLs)}, nil
}

func mcpFedSelectScrapeTool(payload json.RawMessage) (any, error) {
	var p struct {
		Servers                     []mcpfed.StoredMCPServerRow `json:"servers"`
		TargetURL                   string                      `json:"targetUrl"`
		Query                       string                      `json:"query"`
		PreferMCP                   bool                        `json:"preferMcp"`
		HasAllowedServerIDs         bool                        `json:"hasAllowedServerIds"`
		AllowedServerIDs            []string                    `json:"allowedServerIds"`
		AllowedTools                []string                    `json:"allowedTools"`
		RequireExplicitReadOnlyHint bool                        `json:"requireExplicitReadOnlyHint"`
		SelfHost                    string                      `json:"selfHost"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	srvSet := make(map[string]bool, len(p.AllowedServerIDs))
	for _, id := range p.AllowedServerIDs {
		srvSet[id] = true
	}
	toolSet := make(map[string]bool, len(p.AllowedTools))
	for _, t := range p.AllowedTools {
		toolSet[t] = true
	}
	plan := mcpfed.SelectScrapeMCPCandidate(
		p.Servers, p.TargetURL, p.Query, p.PreferMCP,
		p.HasAllowedServerIDs, srvSet, toolSet, p.RequireExplicitReadOnlyHint, p.SelfHost,
	)
	return map[string]any{"plan": plan}, nil
}

func mcpFedBuildOutboundHeaders(payload json.RawMessage) (any, error) {
	var p struct {
		Secret       json.RawMessage `json:"secret"`
		TargetOrigin string          `json:"targetOrigin"`
		SessionID    string          `json:"sessionId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	hdrs, ok, errMsg := mcpfed.BuildPinnedOutboundHeaders(decodeOptionalVaultSecret(p.Secret), p.TargetOrigin, p.SessionID)
	if !ok {
		return map[string]any{"ok": false, "error": errMsg}, nil
	}
	return map[string]any{"ok": true, "headers": hdrs}, nil
}

func mcpFedCanonicalCacheKey(payload json.RawMessage) (any, error) {
	var p struct {
		UserID     string          `json:"userId"`
		ServerSlug string          `json:"serverSlug"`
		ToolName   string          `json:"toolName"`
		Arguments  json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	key, err := mcpfed.BuildFederatedMCPCacheKey(p.UserID, p.ServerSlug, p.ToolName, p.Arguments)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "key": key}, nil
}

func mcpRegistryStripSmuggling(payload json.RawMessage) (any, error) {
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	return map[string]any{"out": mcpfed.StripMCPSmugglingChars(p.Text)}, nil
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

func mcpRegistryValidateDomains(payload json.RawMessage) (any, error) {
	var p struct {
		RawDomains            json.RawMessage `json:"rawDomains"`
		RemoteOrigin          string          `json:"remoteOrigin"`
		AllowUnrelatedDomains bool            `json:"allowUnrelatedDomains"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	doms, ok, errMsg := mcpfed.ValidateConnectorDomains(p.RawDomains, p.RemoteOrigin, p.AllowUnrelatedDomains)
	if !ok {
		return map[string]any{"ok": false, "error": errMsg}, nil
	}
	return map[string]any{"ok": true, "domains": doms}, nil
}

func mcpDirectoryRequests(payload json.RawMessage) (any, error) {
	var search mcpfed.DirectorySearch
	if err := json.Unmarshal(payload, &search); err != nil {
		return nil, err
	}
	return map[string]any{"search": search.Normalized(), "requests": search.Requests()}, nil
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

func mcpRegistryIsCommunityBlocked(payload json.RawMessage) (any, error) {
	var p struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		RemoteURL    string `json:"remoteUrl"`
		RemoteOrigin string `json:"remoteOrigin"`
		TrustTier    string `json:"trustTier"`
		Untrusted    bool   `json:"untrusted"`
		Source       string `json:"source"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	blocked := mcpfed.IsCommunityDirectoryMcpBlocked(
		p.Slug, p.Name, p.RemoteURL, p.RemoteOrigin, p.TrustTier, p.Untrusted, p.Source,
	)
	return map[string]any{"blocked": blocked}, nil
}

func handleMcpRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	case "mcp_fed_sanitize_markdown":
		var m struct {
			BaseURL  string `json:"baseUrl"`
			MaxChars int    `json:"maxChars"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
		}
		return map[string]any{"out": mcpfed.SanitizeMCPMarkdownOutput(rawStr, m.BaseURL, m.MaxChars)}, true, nil

	case "mcp_fed_sanitize_remote_text":
		var m struct {
			MaxChars int `json:"maxChars"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
		}
		return mcpfed.SanitizeRemoteMCPText(rawStr, m.MaxChars), true, nil

	case "mcp_fed_sanitize_connector_text":
		var m struct {
			MaxChars     int             `json:"maxChars"`
			BaseURL      string          `json:"baseUrl"`
			ApplyRedact  bool            `json:"applyRedact"`
			RedactSecret json.RawMessage `json:"redactSecret"`
			ExtraSecrets []string        `json:"extraSecrets"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
		}
		return mcpfed.SanitizeConnectorTextWithExtra(
			rawStr, m.MaxChars, m.BaseURL, m.ApplyRedact, decodeOptionalVaultSecret(m.RedactSecret), m.ExtraSecrets...,
		), true, nil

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
			_ = json.Unmarshal(meta, &m)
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

	case "mcp_fed_sanitize_tool_defs":
		var m struct {
			Origin string `json:"origin"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
		}
		return mcpfed.SanitizeRemoteMCPToolDefsForOrigin([]byte(rawStr), m.Origin), true, nil

	case "mcp_fed_parse_sse_rpc":
		var m struct {
			ExpectedID mcpfed.RPCID `json:"expectedId"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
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
			_ = json.Unmarshal(meta, &m)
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
			ContentType       string          `json:"contentType"`
			ExpectedID        mcpfed.RPCID    `json:"expectedId"`
			AllowSessionRetry bool            `json:"allowSessionRetry"`
			ServerSlug        string          `json:"serverSlug"`
			ServerName        string          `json:"serverName"`
			RemoteOrigin      string          `json:"remoteOrigin"`
			ToolName          string          `json:"toolName"`
			SanitizeBaseURL   string          `json:"sanitizeBaseUrl"`
			SelfHost          string          `json:"selfHost"`
			TokenRefreshed    bool            `json:"tokenRefreshed"`
			ActiveSecret      json.RawMessage `json:"activeSecret"`
			ExtraSecrets      []string        `json:"extraSecrets"`
		}
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		rpc, depthExceeded, found := mcpfed.ParseRemoteJSONRPCBody(rawStr, m.ContentType, m.ExpectedID)
		if depthExceeded || !found {
			return map[string]any{"found": found, "depthExceeded": depthExceeded}, true, nil
		}
		if m.AllowSessionRetry {
			if errObj, hasErr := rpc.GetObject("error"); hasErr {
				if msg, okM := errObj.GetString("message"); okM {
					low := strings.ToLower(msg)
					if strings.Contains(low, "session") || (strings.Contains(low, "not") && strings.Contains(low, "initialized")) {
						return map[string]any{"found": true, "needsSessionInit": true}, true, nil
					}
				}
			}
		}
		status, body := mcpfed.SanitizeCallToolRPCResponseWithExtra(
			rpc, m.ServerSlug, m.ServerName, m.RemoteOrigin, m.ToolName,
			m.SanitizeBaseURL, m.SelfHost, m.TokenRefreshed, decodeOptionalVaultSecret(m.ActiveSecret), m.ExtraSecrets...,
		)
		return map[string]any{"found": true, "status": status, "body": body}, true, nil

	case "mcp_fed_sanitize_call_result":
		var m struct {
			ServerSlug      string          `json:"serverSlug"`
			ServerName      string          `json:"serverName"`
			RemoteOrigin    string          `json:"remoteOrigin"`
			ToolName        string          `json:"toolName"`
			SanitizeBaseURL string          `json:"sanitizeBaseUrl"`
			SelfHost        string          `json:"selfHost"`
			TokenRefreshed  bool            `json:"tokenRefreshed"`
			ActiveSecret    json.RawMessage `json:"activeSecret"`
			ExtraSecrets    []string        `json:"extraSecrets"`
		}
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
		status, body := mcpfed.SanitizeCallToolRPCResponseWithExtra(
			rpcObj, m.ServerSlug, m.ServerName, m.RemoteOrigin, m.ToolName,
			m.SanitizeBaseURL, m.SelfHost, m.TokenRefreshed, decodeOptionalVaultSecret(m.ActiveSecret), m.ExtraSecrets...,
		)
		return map[string]any{"status": status, "body": body}, true, nil

	case "mcp_virtual_sanitize_answer":
		var m struct {
			ServerSlug   string          `json:"serverSlug"`
			ServerName   string          `json:"serverName"`
			RemoteOrigin string          `json:"remoteOrigin"`
			ToolName     string          `json:"toolName"`
			SelfHost     string          `json:"selfHost"`
			Secret       json.RawMessage `json:"secret"`
			ExtraSecrets []string        `json:"extraSecrets"`
		}
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		status, body := mcpfed.SanitizeVirtualRESTAnswer(
			rawStr, m.ServerSlug, m.ServerName, m.RemoteOrigin, m.ToolName, m.SelfHost,
			decodeOptionalVaultSecret(m.Secret), m.ExtraSecrets...,
		)
		return map[string]any{"status": status, "body": body}, true, nil

	case "mcp_reg_json_depth":
		var m struct {
			MaxDepth int `json:"maxDepth"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
		}
		return map[string]any{"withinLimit": mcpfed.IsJSONDepthWithinLimit(rawStr, m.MaxDepth)}, true, nil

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
