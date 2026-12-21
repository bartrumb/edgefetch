package main

import (
	"encoding/json"
	"slices"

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
		return map[string]any{
			"token": token, "siteHint": site, "problems": problems,
			"decision": hubrules.AuthorizeNode(token, site, secrets, in.Issued),
		}, true, nil

	case "is_site_id":
		return answer(payload, func(text string) any { return map[string]any{"ok": hubrules.ValidSiteID(text)} })

	case "token_hint":
		return changeText(payload, hubrules.TokenHint)

	case "caller_token": // the token of a caller, which of the secrets it is (-1 for none), and what a caller key needs here
		var in struct {
			Method        string   `json:"method"`
			Path          string   `json:"path"`
			Authorization string   `json:"authorization"`
			APIKey        string   `json:"apiKey"`
			Secrets       []string `json:"secrets"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		token := hubrules.PresentedToken(in.Authorization, in.APIKey)
		return map[string]any{
			"token": token, "match": matchingSecret(token, in.Secrets), "route": hubrules.RouteLabel(in.Method, in.Path),
			"keyPrefix": hubrules.CallerKeyPrefix(token), "keyScope": hubrules.CallerKeyScope(in.Path),
		}, true, nil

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
