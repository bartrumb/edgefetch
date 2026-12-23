package main

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

// handleSignInRPC serves the operations that decide who may use the hub.
func handleSignInRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "node_auth": // may this node connect, and as which site
		var in struct {
			Request    hubrules.NodeRequest      `json:"request"`
			SiteTokens string                    `json:"siteTokens"`
			Shared     string                    `json:"sharedToken"`
			Issued     *hubrules.IssuedNodeToken `json:"issued"`
			AuthLogEnv string                    `json:"authLogEnv"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		sites, problems, err := hubrules.ParseNodeTokens(in.SiteTokens)
		if err != nil {
			problems = []string{err.Error()}
		}
		token, site := in.Request.Credentials()
		secrets := hubrules.NodeSecrets{Sites: sites, Shared: in.Shared, Malformed: err != nil}
		decision := hubrules.AuthorizeNode(token, site, secrets, in.Issued)
		jobID := strings.TrimSpace(in.Request.JobID)
		jobNonce := strings.TrimSpace(in.Request.JobNonce)
		tokenHint := "none"
		if token != "" {
			tokenHint = hubrules.TokenHint(token)
		}
		return map[string]any{
			"token": token, "siteHint": site, "problems": problems,
			"decision":        decision,
			"authLog":         hubrules.AuthLogEnabled(in.AuthLogEnv),
			"tokenHint":       tokenHint,
			"jobId":           jobID,
			"jobNonce":        jobNonce,
			"validJobHeaders": hubrules.ValidJobHeader(jobID) && hubrules.ValidJobHeader(jobNonce),
			"verifiedIp":      hubrules.VerifiedNodeIP(in.Request.CFConnectingIP, in.Request.XForwardedFor),
			"selectedShard":   hubrules.SelectNodeShard(in.Request.ShardParam, in.Request.Shards),
		}, true, nil

	case "caller_token": // the token of a caller, which of the secrets it is (-1 for none), and what a caller key needs here
		var in struct {
			Method        string   `json:"method"`
			Path          string   `json:"path"`
			Authorization string   `json:"authorization"`
			APIKey        string   `json:"apiKey"`
			Origin        string   `json:"origin"`
			ScopeOverride string   `json:"scopeOverride"`
			Secrets       []string `json:"secrets"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return hubrules.InspectCallerToken(in.Method, in.Path, in.Authorization, in.APIKey, in.Origin, in.ScopeOverride, in.Secrets), true, nil

	case "format_caller_key":
		var in struct {
			RandomPoolB64 string `json:"randomPoolB64"`
			SecretB64     string `json:"secretB64"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		pool, err1 := base64.RawURLEncoding.DecodeString(in.RandomPoolB64)
		secret, err2 := base64.RawURLEncoding.DecodeString(in.SecretB64)
		if err1 != nil || err2 != nil {
			return map[string]any{"ok": false}, true, nil
		}
		id, prefix, key, ok := hubrules.FormatCallerKey(pool, secret)
		return map[string]any{"ok": ok, "id": id, "prefix": prefix, "key": key}, true, nil

	case "usable_secret": // is one of them long enough to let somebody in
		return answer(payload, func(secrets []string) any {
			usable := slices.ContainsFunc(secrets, func(s string) bool { return hubrules.MatchesSecret(s, s) })
			return map[string]any{"usable": usable}
		})

	case "match_secret":
		var in struct {
			Presented string   `json:"presented"`
			Secrets   []string `json:"secrets"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"match": matchingSecret(in.Presented, in.Secrets)}, true, nil
	}
	return nil, false, nil
}

func matchingSecret(presented string, secrets []string) int {
	match := -1
	for i, secret := range secrets {
		if hubrules.MatchesSecret(presented, secret) && match < 0 {
			match = i
		}
	}
	return match
}
