package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/botauth/botkeys"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

type objectFields = map[string]json.RawMessage

// handleAccountRPC serves the operations that change users, tokens and settings, and the words for a refusal or an entry
// in the activity log.
func handleAccountRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "write_user": // what a change makes of a stored user
		type input struct {
			Change  hubrules.UserWrite `json:"change"`
			Stored  *hubrules.User     `json:"stored"`
			Holders []hubrules.User    `json:"holders"`
		}
		return answer(payload, func(in input) any { return in.Change.Apply(in.Stored, in.Holders) })

	case "audit_event":
		type input struct {
			Name    string         `json:"name"`
			Details map[string]any `json:"details"`
		}
		return answer(payload, func(in input) any {
			event, _ := hubevent.Audit(in.Name, in.Details)
			return event
		})

	case "refusal": // where: "login", "consent" or "callback" for a page, else the OAuth API
		type input struct {
			Where         string `json:"where"`
			Outcome       string `json:"outcome"`
			RetryAfterSec int64  `json:"retryAfterSec"`
			Description   string `json:"description"` // of a full quota
		}
		return answer(payload, func(in input) any {
			var refusal any
			switch in.Where {
			case "login":
				refusal = hubrules.LoginRefused(in.Outcome, in.RetryAfterSec)
			case "consent":
				refusal = hubrules.ConsentRefused(in.Outcome, in.RetryAfterSec)
			case "callback":
				refusal = hubrules.CallbackRefused(in.Outcome, in.RetryAfterSec)
			case "quota":
				refusal = hubrules.OverQuota(in.Description)
			default:
				refusal = hubrules.OAuthRefused(in.Outcome)
			}
			return map[string]any{"refusal": refusal}
		})

	case "caller_refused":
		type input struct {
			Reason string `json:"reason"`
		}
		return answer(payload, func(in input) any { return map[string]any{"message": hubrules.CallerRefused(in.Reason)} })

	case "oauth_registration_reply":
		type input struct {
			Client hubrules.Client `json:"client"`
			Now    int64           `json:"now"`
		}
		return answer(payload, func(in input) any { return in.Client.RegistrationReply(in.Now) })

	case "oauth_token_reply":
		type input struct {
			Access   string   `json:"access"`
			Refresh  string   `json:"refresh"`
			Scopes   []string `json:"scopes"`
			Resource string   `json:"resource"`
		}
		return answer(payload, func(in input) any { return hubrules.TokenReply(in.Access, in.Refresh, in.Scopes, in.Resource) })

	case "check_node_token":
		type input struct {
			SiteID string   `json:"siteId"`
			Sites  []string `json:"sites"` // with a token
			Revoke bool     `json:"revoke"`
		}
		return answer(payload, func(in input) any {
			siteID, hasToken, refusal := hubrules.CheckNodeToken(in.SiteID, in.Sites, in.Revoke)
			return map[string]any{"siteId": siteID, "hasToken": hasToken, "refusal": refusal}
		})

	case "read_bypass_hosts":
		type input struct {
			Fields objectFields `json:"fields"`
		}
		return answer(payload, func(in input) any {
			hosts, refusal := hubrules.ReadBypassHosts(in.Fields)
			return map[string]any{"hosts": hosts, "refusal": refusal}
		})

	case "read_texts":
		type input struct {
			Fields objectFields `json:"fields"`
			Names  []string     `json:"names"`
		}
		return answer(payload, func(in input) any { return hubrules.Texts(in.Fields, in.Names) })

	case "read_share":
		type input struct {
			Fields   objectFields `json:"fields"`
			CallerID string       `json:"callerId"`
			Role     string       `json:"role"`
		}
		return answer(payload, func(in input) any {
			texts := hubrules.Texts(in.Fields, []string{"ownerUserId", "slug", "subject"})
			owner, refusal := hubrules.ShareOwner(in.CallerID, in.Role, texts["ownerUserId"])
			return map[string]any{"ownerUserId": owner, "slug": texts["slug"], "subject": texts["subject"], "refusal": refusal}
		})

	case "bot_keys": // the keys in a list, each with the text whose hash names it
		type input struct {
			List string `json:"list"`
		}
		return answer(payload, func(in input) any {
			keys := []map[string]string{}
			for _, x := range botkeys.PublicKeys(in.List) {
				keys = append(keys, map[string]string{"x": x, "thumbprintInput": botkeys.ThumbprintInput(x)})
			}
			return map[string]any{"keys": keys}
		})

	case "bot_directory": // with a key ID to sign for, also the text to sign
		type input struct {
			Keys      []struct{ X, Kid string } `json:"keys"`
			NotBefore string                    `json:"notBefore"`
			Expires   string                    `json:"expires"`
			SignAs    string                    `json:"signAs"`
			Authority string                    `json:"authority"`
			Nonce     string                    `json:"nonce"`
			Now       int64                     `json:"now"`
		}
		return answer(payload, func(in input) any {
			directory := botkeys.Directory{Keys: []botkeys.PublicJWK{}}
			nbf, exp := botkeys.Validity(in.NotBefore, in.Expires)
			for _, key := range in.Keys {
				directory.Keys = append(directory.Keys, botkeys.NewPublicJWK(key.X, key.Kid, nbf, exp))
			}
			params, base := botkeys.DirectorySignature(in.Authority, in.SignAs, in.Nonce, in.Now/1000)
			return map[string]any{
				"body": string(directory.JSON()), "cacheControl": botkeys.CacheControl(in.SignAs != ""), "params": params, "base": base,
			}
		})
	}
	return nil, false, nil
}
