package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// handleHubPolicyRPC serves hub_secrets_* (admin-managed secret overrides) and access_policy_* (tool/route
// policy + MCP server shares) ops for hub/src/hub-secrets.ts and hub/src/access-policy.ts. Dispatched from
// handlePhase2McpRPC's default branch so reactor.go's hook list is untouched.
func handleHubPolicyRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "hub_secrets_catalog":
		return map[string]any{
			"managed":       mcpfed.HubManagedSecretNames(),
			"bootstrap":     mcpfed.HubBootstrapSecretNames(),
			"urlNames":      mcpfed.HubSecretURLNames(),
			"plainConfig":   mcpfed.HubPlainConfigNames(),
			"maxValueBytes": mcpfed.MaxHubSecretValueBytes,
			"info":          mcpfed.HubSecretInfos(),
		}, true, nil

	case "hub_secrets_prepare_seal":
		var p struct {
			VaultMasterKey string `json:"vaultMasterKey"`
			Name           string `json:"name"`
			Value          string `json:"value"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.PrepareHubSecretSeal(p.VaultMasterKey, p.Name, p.Value), true, nil

	case "hub_secrets_prepare_unseal":
		var p struct {
			VaultMasterKey string `json:"vaultMasterKey"`
			Name           string `json:"name"`
			Ciphertext     string `json:"ciphertext"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.PrepareHubSecretUnseal(p.VaultMasterKey, p.Name, p.Ciphertext), true, nil

	case "hub_secrets_verify_unseal":
		var p struct {
			Name      string `json:"name"`
			Plaintext string `json:"plaintext"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		value, ok := mcpfed.VerifyHubSecretPlaintext(p.Name, []byte(p.Plaintext))
		if !ok {
			return map[string]any{"ok": false}, true, nil
		}
		return map[string]any{"ok": true, "value": value}, true, nil

	case "hub_secrets_validate_name":
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		name, nErr := mcpfed.ValidateHubSecretName(p.Name)
		if nErr != nil {
			return map[string]any{"ok": false, "status": nErr.Status, "error": nErr.Error, "message": nErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "name": name}, true, nil

	case "hub_secrets_build_status":
		var p struct {
			Env       []mcpfed.HubSecretEnvProbe     `json:"env"`
			Overrides []mcpfed.HubSecretOverrideMeta `json:"overrides"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"secrets": mcpfed.BuildHubSecretStatus(p.Env, p.Overrides)}, true, nil

	case "access_policy_normalize_rule":
		var p struct {
			Rule mcpfed.AccessRule `json:"rule"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		rule, rErr := mcpfed.NormalizeAccessRule(p.Rule)
		if rErr != nil {
			return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "rule": rule}, true, nil

	case "access_policy_normalize_share":
		var p struct {
			Share mcpfed.MCPServerShare `json:"share"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		share, sErr := mcpfed.NormalizeMCPServerShare(p.Share)
		if sErr != nil {
			return map[string]any{"ok": false, "status": sErr.Status, "error": sErr.Error, "message": sErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "share": share}, true, nil

	case "access_policy_normalize_route":
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		norm, ok := mcpfed.NormalizeAccessRoutePath(p.Path)
		return map[string]any{"ok": ok, "path": norm}, true, nil

	case "access_policy_evaluate":
		var p struct {
			Rules    []mcpfed.AccessRule `json:"rules"`
			Caller   mcpfed.AccessCaller `json:"caller"`
			Resource string              `json:"resource"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.EvaluateAccess(p.Rules, p.Caller, p.Resource), true, nil

	case "access_policy_filter_tools":
		var p struct {
			Rules  []mcpfed.AccessRule `json:"rules"`
			Caller mcpfed.AccessCaller `json:"caller"`
			Names  []string            `json:"names"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"names": mcpfed.FilterAllowedToolNames(p.Rules, p.Caller, p.Names)}, true, nil

	case "access_policy_evaluate_share":
		var p struct {
			Rules        []mcpfed.AccessRule     `json:"rules"`
			Shares       []mcpfed.MCPServerShare `json:"shares"`
			CallerUserID string                  `json:"callerUserId"`
			OwnerUserID  string                  `json:"ownerUserId"`
			Slug         string                  `json:"slug"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.EvaluateSharedServerAccess(p.Rules, p.Shares, p.CallerUserID, p.OwnerUserID, p.Slug), true, nil

	case "access_policy_list_shared":
		var p struct {
			Rules        []mcpfed.AccessRule     `json:"rules"`
			Shares       []mcpfed.MCPServerShare `json:"shares"`
			CallerUserID string                  `json:"callerUserId"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"servers": mcpfed.ListSharedServersFor(p.Rules, p.Shares, p.CallerUserID)}, true, nil

	case "access_policy_resolve_shared":
		var p struct {
			Rules        []mcpfed.AccessRule     `json:"rules"`
			Shares       []mcpfed.MCPServerShare `json:"shares"`
			CallerUserID string                  `json:"callerUserId"`
			Ref          string                  `json:"ref"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		res, rErr := mcpfed.ResolveSharedServerRef(p.Rules, p.Shares, p.CallerUserID, p.Ref)
		if rErr != nil {
			return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "ownerUserId": res.OwnerUserID, "slug": res.Slug, "ref": res.Ref}, true, nil

	case "robots_bypass_validate":
		var p struct {
			Hosts        []string `json:"hosts"`
			AllowPrivate bool     `json:"allowPrivate"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return map[string]any{"ok": false, "status": 400, "error": "invalid_hosts", "message": "hosts must be a JSON array of hostname strings."}, true, nil
		}
		if p.Hosts == nil {
			return map[string]any{"ok": false, "status": 400, "error": "invalid_hosts", "message": "hosts must be a JSON array of hostname strings."}, true, nil
		}
		hosts, hErr := mcpfed.ValidateAdminRobotsBypassHosts(p.Hosts, p.AllowPrivate)
		if hErr != nil {
			return map[string]any{"ok": false, "status": hErr.Status, "error": hErr.Error, "message": hErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "hosts": hosts}, true, nil

	case "robots_bypass_merge":
		var p struct {
			EnvRaw       string   `json:"envRaw"`
			EnvHosts     []string `json:"envHosts"`
			StoredJSON   string   `json:"storedJson"`
			AllowPrivate bool     `json:"allowPrivate"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		envInputs := make([]string, 0, len(p.EnvHosts)+1)
		if p.EnvRaw != "" {
			envInputs = append(envInputs, p.EnvRaw)
		}
		envInputs = append(envInputs, p.EnvHosts...)
		rec := mcpfed.ParseStoredRobotsBypassRecord(p.StoredJSON, p.AllowPrivate)
		return mcpfed.BuildRobotsBypassView(envInputs, rec), true, nil

	case "robots_bypass_match":
		var p struct {
			Host      string   `json:"host"`
			Allowlist []string `json:"allowlist"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"allowed": mcpfed.IsRobotsBypassHostAllowed(p.Host, p.Allowlist)}, true, nil

	case "robots_bypass_check_call":
		var p struct {
			RawBody   string   `json:"rawBody"`
			Allowlist []string `json:"allowlist"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.CheckCallRobotsBypassPolicy(p.RawBody, p.Allowlist), true, nil

	case "mcp_clamp_inline_chars":
		// K1: the MCP inline output cap (scrape maxChars, read_artifact limit, fetch body previews) for hub/src/mcp.ts.
		var p struct {
			Requested  int  `json:"requested"`
			Fallback   int  `json:"fallback"`
			HardMax    int  `json:"hardMax"`
			AllowLarge bool `json:"allowLarge"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		chars, clamped := extract.ClampMCPInlineChars(p.Requested, p.Fallback, p.HardMax, p.AllowLarge)
		return map[string]any{"chars": chars, "clamped": clamped, "safeCap": extract.MCPSafeInlineChars}, true, nil

	case "mcp_cap_inline_chunks":
		// K1 follow-up: the scrape `chunks` array gets the same inline budget as the Markdown (hub/src/scrape.ts).
		var p struct {
			Lengths []int `json:"lengths"`
			Budget  int   `json:"budget"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		keep, truncated := extract.CapInlineChunks(p.Lengths, p.Budget)
		return map[string]any{"keep": keep, "truncated": truncated}, true, nil

	default:
		return handleArtifactSearchRPC(op, payload)
	}
}
