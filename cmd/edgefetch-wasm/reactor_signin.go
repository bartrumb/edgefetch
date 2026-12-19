package main

import (
	"encoding/json"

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

	case "token_hint":
		return changeText(payload, hubrules.TokenHint)

	case "caller_token": // the token of a caller, and which of the secrets it is (-1 for none)
		var in struct {
			Authorization string   `json:"authorization"`
			APIKey        string   `json:"apiKey"`
			Secrets       []string `json:"secrets"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		token := hubrules.PresentedToken(in.Authorization, in.APIKey)
		return map[string]any{"token": token, "match": matchingSecret(token, in.Secrets)}, true, nil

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
