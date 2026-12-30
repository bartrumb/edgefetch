package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/compat"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// handleHubPolicyRPC serves hub_secrets_* (admin-managed secret overrides) and access_policy_* (tool/route
// policy + MCP server shares) ops for hub/src/hub-secrets.ts and hub/src/access-policy.ts.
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
			ValueSHA256    string `json:"valueSha256"`
			ActorUserID    string `json:"actorUserId"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		prep := mcpfed.PrepareHubSecretSeal(p.VaultMasterKey, p.Name, p.Value)
		if prep.OK {
			if fp, ok := mcpfed.CleanHubSecretFingerprint(p.ValueSHA256); ok {
				prep.Fingerprint = fp
			}
			prep.UpdatedBy = mcpfed.NormalizeActorUserID(p.ActorUserID)
		}
		return prep, true, nil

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
			VaultMasterKey *string `json:"vaultMasterKey"`
			Name           string  `json:"name"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		var name string
		var nErr *mcpfed.HubSecretError
		if p.VaultMasterKey != nil {
			name, nErr = mcpfed.ValidateHubSecretDelete(*p.VaultMasterKey, p.Name)
		} else {
			name, nErr = mcpfed.ValidateHubSecretName(p.Name)
		}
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
			Rule        mcpfed.AccessRule `json:"rule"`
			ActorUserID string            `json:"actorUserId"`
			Now         *int64            `json:"now"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Now != nil || p.ActorUserID != "" {
			var now int64
			if p.Now != nil {
				now = *p.Now
			}
			row, rErr := mcpfed.NormalizeAccessRuleRow(p.Rule, p.ActorUserID, now)
			if rErr != nil {
				return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
			}
			return map[string]any{"ok": true, "rule": row}, true, nil
		}
		rule, rErr := mcpfed.NormalizeAccessRule(p.Rule)
		if rErr != nil {
			return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "rule": rule}, true, nil

	case "access_policy_normalize_share":
		var p struct {
			Share       mcpfed.MCPServerShare `json:"share"`
			Now         *int64                `json:"now"`
			CheckServer bool                  `json:"checkServer"`
			Server      *struct {
				UserID string `json:"userId"`
				Slug   string `json:"slug"`
			} `json:"server"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		share, sErr := mcpfed.NormalizeMCPServerShare(p.Share)
		if sErr != nil {
			return map[string]any{"ok": false, "status": sErr.Status, "error": sErr.Error, "message": sErr.Message}, true, nil
		}
		if p.Now != nil {
			share.CreatedAt = *p.Now
		}
		if p.CheckServer {
			var ownerID, slug string
			hasRow := p.Server != nil
			if p.Server != nil {
				ownerID, slug = p.Server.UserID, p.Server.Slug
			}
			if srvErr := mcpfed.CheckMCPServerShareServer(share, ownerID, slug, hasRow); srvErr != nil {
				return map[string]any{"ok": false, "status": srvErr.Status, "error": srvErr.Error, "message": srvErr.Message}, true, nil
			}
		}
		return map[string]any{"ok": true, "share": share}, true, nil

	case "access_policy_event": // a change, worded for the activity log
		return answer(payload, func(change mcpfed.AccessChange) any { return change.Event() })

	case "access_policy_route": // may a member send a request to this path; "path" is "" if the rules are not about it
		return answer(payload, func(in struct {
			Rules  []mcpfed.AccessRule `json:"rules"`
			Caller mcpfed.AccessCaller `json:"caller"`
			Path   string              `json:"path"`
		}) any {
			decision := mcpfed.AccessDecision{Allowed: true, Reason: "default_allow"}
			path := compat.PolicyPath(in.Path)
			if path != "" {
				decision = mcpfed.EvaluateRouteAccess(in.Rules, in.Caller, path)
			} else if in.Caller.Role == "owner" {
				decision.Reason = "owner_bypass"
			}
			return map[string]any{"path": path, "allowed": decision.Allowed, "reason": decision.Reason}
		})

	case "access_policy_list_shared":
		var p struct {
			Rules        []mcpfed.AccessRule               `json:"rules"`
			Shares       []mcpfed.MCPServerShare           `json:"shares"`
			CallerUserID string                            `json:"callerUserId"`
			Candidates   []mcpfed.SharedServerSummaryInput `json:"candidates"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Candidates != nil {
			return map[string]any{"summaries": mcpfed.BuildSharedServerSummaries(p.Candidates)}, true, nil
		}
		return map[string]any{"servers": mcpfed.ListSharedServersFor(p.Rules, p.Shares, p.CallerUserID)}, true, nil

	case "access_policy_callable":
		var p struct {
			Own    []mcpfed.OwnServerMeta             `json:"own"`
			Shared []mcpfed.SharedServerCandidateMeta `json:"shared"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.SelectCallableServers(p.Own, p.Shared), true, nil

	case "access_policy_resolve_shared":
		var p struct {
			Rules        []mcpfed.AccessRule     `json:"rules"`
			Shares       []mcpfed.MCPServerShare `json:"shares"`
			CallerUserID string                  `json:"callerUserId"`
			Ref          string                  `json:"ref"`
			CheckCaller  bool                    `json:"checkCaller"`
			Own          *mcpfed.OwnServerMeta   `json:"own"`
			VerifyRow    *struct {
				OwnerUserID string `json:"ownerUserId"`
				Slug        string `json:"slug"`
				HasRow      bool   `json:"hasRow"`
				RowUserID   string `json:"rowUserId"`
				RowSlug     string `json:"rowSlug"`
			} `json:"verifyRow"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.VerifyRow != nil {
			if rErr := mcpfed.VerifyResolvedSharedRow(p.VerifyRow.OwnerUserID, p.VerifyRow.Slug, p.VerifyRow.HasRow, p.VerifyRow.RowUserID, p.VerifyRow.RowSlug); rErr != nil {
				return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
			}
			return map[string]any{"ok": true}, true, nil
		}
		if p.CheckCaller {
			res, rErr := mcpfed.ResolveCallerServerRef(p.Rules, p.Shares, p.CallerUserID, p.Ref, p.Own)
			if rErr != nil {
				return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
			}
			return map[string]any{"ok": true, "shared": res.Shared, "ownerUserId": res.OwnerUserID, "slug": res.Slug, "ref": res.Ref}, true, nil
		}
		res, rErr := mcpfed.ResolveSharedServerRef(p.Rules, p.Shares, p.CallerUserID, p.Ref)
		if rErr != nil {
			return map[string]any{"ok": false, "status": rErr.Status, "error": rErr.Error, "message": rErr.Message}, true, nil
		}
		return map[string]any{"ok": true, "ownerUserId": res.OwnerUserID, "slug": res.Slug, "ref": res.Ref}, true, nil

	case "access_policy_shares_view":
		var p struct {
			UserID    string                          `json:"userId"`
			Role      string                          `json:"role"`
			Servers   []mcpfed.ShareableServerSummary `json:"servers"`
			AllShares []mcpfed.MCPServerShare         `json:"allShares"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.SharesAdminView(p.UserID, p.Role, p.Servers, p.AllShares), true, nil

	case "robots_bypass_set":
		var p struct {
			Hosts  []string `json:"hosts"`
			Actor  string   `json:"actor"`
			EnvRaw string   `json:"envRaw"`
			NowMs  int64    `json:"nowMs"`
		}
		if json.Unmarshal(payload, &p) != nil {
			p.Hosts = nil // a list of something other than texts
		}
		rec, problem := mcpfed.NewRobotsBypassRecord(p.Hosts, p.Actor, p.NowMs)
		if problem != nil {
			return map[string]any{"ok": false, "status": problem.Status, "error": problem.Error, "message": problem.Message}, true, nil
		}
		stored, err := json.Marshal(rec)
		return map[string]any{"ok": true, "storedJson": string(stored), "view": mcpfed.BuildRobotsBypassView([]string{p.EnvRaw}, rec)}, true, err

	case "robots_bypass_merge":
		var p struct {
			EnvRaw     string `json:"envRaw"`
			StoredJSON string `json:"storedJson"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.BuildRobotsBypassView([]string{p.EnvRaw}, mcpfed.ParseStoredRobotsBypassRecord(p.StoredJSON, false)), true, nil

	case "parse_redirect_allowlist":
		var p struct {
			Raw string `json:"raw"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		hosts := hubrules.ParseRedirectAllowlist(p.Raw)
		if hosts == nil {
			hosts = []string{}
		}
		return map[string]any{"hosts": hosts}, true, nil

	case "robots_bypass_check_call":
		var p struct {
			RawBody   string   `json:"rawBody"`
			Allowlist []string `json:"allowlist"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.CheckCallRobotsBypassPolicy(p.RawBody, p.Allowlist), true, nil

	default:
		return nil, false, nil
	}
}
