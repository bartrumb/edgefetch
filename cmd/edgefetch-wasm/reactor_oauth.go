package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
)

// answer decodes the input of an operation and returns what f makes of it.
func answer[T any](payload json.RawMessage, f func(T) any) (any, bool, error) {
	var in T
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, true, err
	}
	return f(in), true, nil
}

// handleUserRPC serves the operations that decide which GitHub accounts may use the hub, and as what.
func handleUserRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "sign_in_settings": // what the settings of the operator come down to
		return answer(payload, func(s hubrules.Settings) any {
			secret, err := s.SigningSecret()
			out := map[string]any{
				"signingSecret": secret, "gitHub": s.GitHubConfigured(), "ownerId": s.OwnerID(), "mode": s.Mode(),
				"sealingSecrets": s.SealingSecrets(""), "asksOrgs": len(s.Allowlist().Orgs) > 0,
			}
			if s.OwnerIDMissing() {
				out["ownerIdProblem"] = hubrules.OwnerIDMessage
			}
			if err != nil {
				out["secretProblem"] = err.Error()
			}
			return out
		})

	case "check_user": // may this stored user still use the hub
		type input struct {
			Settings hubrules.Settings `json:"settings"`
			User     *hubrules.User    `json:"user"`
			Epoch    int               `json:"sessionEpoch"`
			Now      int64             `json:"now"`
			Always   bool              `json:"always"`
		}
		return answer(payload, func(in input) any {
			return userCheck(in.Settings.CheckUser(in.User, in.Epoch, in.Now, in.Always), "")
		})

	case "check_user_orgs": // the same, after GitHub was asked for the organizations
		type input struct {
			Settings hubrules.Settings  `json:"settings"`
			Check    hubrules.UserCheck `json:"check"`
			Status   int                `json:"status"`
			Body     string             `json:"body"`
			Earlier  string             `json:"earlier"`
		}
		return answer(payload, func(in input) any {
			orgs := in.Settings.ReadOrgs(in.Status, in.Body, in.Earlier)
			return userCheck(in.Check.WithOrgs(orgs), orgs.Org)
		})

	case "read_orgs": // which allowed organization a new user is in
		type input struct {
			Settings hubrules.Settings `json:"settings"`
			Status   int               `json:"status"`
			Body     string            `json:"body"`
		}
		return answer(payload, func(in input) any { return in.Settings.ReadOrgs(in.Status, in.Body, "") })

	case "read_github_profile":
		type input struct {
			Status int    `json:"status"`
			Body   string `json:"body"`
		}
		return answer(payload, func(in input) any {
			profile, refusal := hubrules.ReadProfile(in.Status, in.Body)
			return map[string]any{"profile": profile, "refusal": refusal}
		})

	case "check_sign_in":
		type input struct {
			Settings  hubrules.Settings      `json:"settings"`
			Profile   hubrules.GitHubProfile `json:"profile"`
			Users     []hubrules.User        `json:"users"`
			OrgsAsked bool                   `json:"orgsAsked"`
		}
		return answer(payload, func(in input) any {
			return in.Settings.CheckSignIn(in.Profile, in.Users, in.OrgsAsked)
		})

	case "complete_sign_in":
		type input struct {
			Settings hubrules.Settings      `json:"settings"`
			Profile  hubrules.GitHubProfile `json:"profile"`
			User     *hubrules.User         `json:"user"`
			Existed  bool                   `json:"existed"`
		}
		return answer(payload, func(in input) any {
			kind, refusal := in.Settings.CompleteSignIn(in.Profile, in.User, in.Existed)
			return map[string]any{"kind": kind, "refusal": refusal}
		})

	case "user_quota":
		type input struct {
			Settings hubrules.Settings `json:"settings"`
			UserID   string            `json:"userId"`
			User     *hubrules.User    `json:"user"`
		}
		return answer(payload, func(in input) any { return in.Settings.QuotaFor(in.UserID, in.User) })

	case "sign_in_return_to":
		return changeText(payload, hubrules.SafeReturnTo)
	}
	return nil, false, nil
}

// userCheck adds the reply of the token endpoint to a check that says no.
func userCheck(check hubrules.UserCheck, org string) any {
	out := struct {
		hubrules.UserCheck
		Org     string               `json:"org,omitempty"`
		Refusal *hubrules.OAuthError `json:"refusal,omitempty"`
	}{UserCheck: check, Org: org}
	if check.Status == "refused" || check.Status == "unavailable" {
		out.Refusal = hubrules.UserRefused(check)
	}
	return out
}

// handleBrowserRPC serves the checks of cookies and of the pages that requests come from.
func handleBrowserRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "cookie_name": // the name of a cookie of the hub, and whether it needs HTTPS
		type input struct {
			Name   string `json:"name"`
			Self   string `json:"self"`
			Public string `json:"public"`
		}
		return answer(payload, func(in input) any {
			secure := hubrules.SecureCookies(in.Self, in.Public)
			return map[string]any{
				"name":        hubrules.CookieName(in.Name, secure),
				"secure":      secure,
				"mcpBindName": hubrules.CookieName(hubrules.MCPOAuthBindCookie, secure),
			}
		})

	case "public_origin":
		type input struct {
			Raw string `json:"raw"`
		}
		return answer(payload, func(in input) any {
			origin, protocol, host := hubrules.ParsePublicOrigin(in.Raw)
			return map[string]any{"origin": origin, "protocol": protocol, "host": host}
		})

	case "read_cookie": // host asks for the cookie that the hub set, which has the __Host- prefix over HTTPS
		type input struct {
			Header string `json:"header"`
			Name   string `json:"name"`
			Host   bool   `json:"host"`
			Secure bool   `json:"secure"`
		}
		return answer(payload, func(in input) any {
			if in.Host {
				return map[string]any{"value": hubrules.HostCookie(in.Header, in.Name, in.Secure)}
			}
			value, found := hubrules.ReadCookie(in.Header, in.Name)
			return map[string]any{"value": value, "found": found}
		})

	case "same_origin":
		type input struct {
			SecFetchSite string   `json:"secFetchSite"`
			Origin       string   `json:"origin"`
			Own          []string `json:"own"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"same": hubrules.SameOrigin(in.SecFetchSite, in.Origin, in.Own...)}
		})

	case "trusted_browser_origin":
		type input struct {
			Origin  string   `json:"origin"`
			Self    string   `json:"self"`
			Allowed []string `json:"allowed"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"trusted": hubrules.TrustedBrowserOrigin(in.Origin, in.Self, in.Allowed)}
		})
	}
	return nil, false, nil
}

// handleOAuthRPC serves the rules of the OAuth server. Tokens, hashes and signatures are made by the caller.
func handleOAuthRPC(op string, payload json.RawMessage) (any, bool, error) {
	type site struct {
		Origin  string   `json:"origin"`
		Allowed []string `json:"allowed"`
	}
	switch op {
	case "oauth_limits": // the scopes, lifetimes and limits that the storage and the token endpoint need
		return map[string]any{
			"supportedScopes": hubrules.SupportedScopes, "defaultScopes": hubrules.DefaultScopes,
			"codeTtlMs": hubrules.CodeTTLMs, "accessTokenTtlMs": hubrules.AccessTokenTTLMs,
			"refreshTokenTtlMs": int64(hubrules.RefreshTokenTTLMs), "sessionTtlMs": hubrules.SessionTTLMs,
			"attemptWindowMs": hubrules.AttemptWindowMs, "maxFailedLogins": hubrules.MaxFailedLogins,
			"maxFailedCallbacks": hubrules.MaxFailedCallbacks, "maxRegistrations": hubrules.MaxRegistrations,
			"rotationWindowMs":    hubrules.RotationWindowMs,
			"routeScopes":         hubrules.RouteScopes,
			"callerLimits":        hubrules.CallerConcurrencyLimits(),
			"defaultDevTelemetry": errorreport.ResolveState("", "", "", "", ""),
			"mcpHttp":             mcpserver.HTTPPolicy(),
		}, true, nil

	case "extract_slot_cost":
		type input struct {
			URLs []any `json:"urls"`
		}
		return answer(payload, func(in input) any {
			take, urlCost := hubrules.ExtractSlotCost(in.URLs)
			return map[string]any{"take": take, "urlCost": urlCost}
		})

	case "caller_is_member":
		type input struct {
			UserID string `json:"userId"`
			Role   string `json:"role"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"isMember": hubrules.IsMemberCaller(in.UserID, in.Role)}
		})

	case "oauth_metadata":
		type input struct {
			Origin string `json:"origin"`
			Name   string `json:"name"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"resource": hubrules.ResourceMetadata(in.Origin, in.Name), "server": hubrules.ServerMetadata(in.Origin)}
		})

	case "oauth_token_is_for": // was an access token issued for the hub at this origin
		type input struct {
			Resource string `json:"resource"`
			Origin   string `json:"origin"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"same": hubrules.TokenIsFor(in.Resource, in.Origin)}
		})

	case "oauth_form":
		type input struct {
			ContentType string `json:"contentType"`
			Body        string `json:"body"`
		}
		return answer(payload, func(in input) any {
			params, err := hubrules.ReadForm(in.ContentType, in.Body)
			if err != nil {
				return map[string]any{"problem": err.Error()}
			}
			return map[string]any{"params": params}
		})

	case "oauth_register":
		type input struct {
			site
			Body        string `json:"body"`
			LogRejected bool   `json:"logRejected"`
			UserAgent   string `json:"userAgent"`
		}
		return answer(payload, func(in input) any {
			client, refusal := hubrules.ReadRegistration(in.Body, in.Origin, in.Allowed)
			out := map[string]any{"client": client, "refusal": refusal}
			if refusal != nil && in.LogRejected {
				out["diagnostic"] = hubrules.SummarizeRejectedRegistration(in.Body, in.UserAgent, refusal)
			}
			return out
		})

	case "oauth_register_rejected_diag":
		type input struct {
			Body        string `json:"body"`
			UserAgent   string `json:"userAgent"`
			Outcome     string `json:"outcome"`
			Code        string `json:"code"`
			Description string `json:"description"`
		}
		return answer(payload, func(in input) any {
			return hubrules.SummarizeRejectedRegistration(in.Body, in.UserAgent, &hubrules.OAuthError{
				Outcome:     in.Outcome,
				Code:        in.Code,
				Description: in.Description,
			})
		})

	case "oauth_client_document": // without a status: may it be fetched
		type input struct {
			site
			ClientID string `json:"clientId"`
			Status   int    `json:"status"`
			Body     string `json:"body"`
		}
		return answer(payload, func(in input) any {
			if in.Status == 0 {
				return map[string]any{"allowed": hubrules.IsClientDocument(in.ClientID, in.Origin, in.Allowed)}
			}
			return map[string]any{"client": hubrules.ReadClientDocument(in.ClientID, in.Status, in.Body, in.Origin, in.Allowed)}
		})

	case "oauth_authorize":
		type input struct {
			site
			Query      string           `json:"query"`
			Client     *hubrules.Client `json:"client"`
			SignedIn   bool             `json:"signedIn"`
			WithGitHub bool             `json:"withGitHub"`
		}
		return answer(payload, func(in input) any {
			consent, refusal := hubrules.CheckAuthorize(in.Query, in.Client, in.Origin, in.Allowed)
			return map[string]any{
				"consent": consent, "refusal": refusal, "ttlMs": hubrules.ConsentTTLMs,
				"external":          !hubrules.IsLoopbackRedirect(consent.RedirectURI),
				"sessionMayConsent": hubrules.SessionMayConsent(in.SignedIn, in.WithGitHub, consent.RedirectURI),
			}
		})

	case "oauth_consent":
		type input struct {
			site
			Form       map[string]string `json:"form"`
			Consent    *hubrules.Consent `json:"consent"`
			CookieCSRF string            `json:"cookieCsrf"`
			Now        int64             `json:"now"`
			Code       string            `json:"code"`
			SignedIn   bool              `json:"signedIn"`
			WithGitHub bool              `json:"withGitHub"`
		}
		return answer(payload, func(in input) any {
			if refusal := hubrules.CheckConsent(in.Form, in.Consent, in.CookieCSRF, in.Origin, in.Allowed, in.Now); refusal != nil {
				return map[string]any{"refusal": refusal}
			}
			return map[string]any{
				"location":          hubrules.CodeLocation(*in.Consent, in.Code, in.Origin),
				"expiresAt":         in.Now + hubrules.CodeTTLMs,
				"external":          !hubrules.IsLoopbackRedirect(in.Consent.RedirectURI),
				"sessionMayConsent": hubrules.SessionMayConsent(in.SignedIn, in.WithGitHub, in.Consent.RedirectURI),
			}
		})

	case "oauth_code_request":
		type input struct {
			Params map[string]string `json:"params"`
		}
		return answer(payload, func(in input) any {
			request, refusal := hubrules.ReadCodeRequest(in.Params)
			return map[string]any{"request": request, "refusal": refusal}
		})

	case "oauth_code":
		type input struct {
			Params    map[string]string `json:"params"`
			Issued    *hubrules.Consent `json:"issued"`
			Challenge string            `json:"challenge"`
			Origin    string            `json:"origin"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"refusal": hubrules.CheckCode(in.Params, in.Issued, in.Challenge, in.Origin)}
		})

	case "oauth_refresh_lineage":
		type input struct {
			Token    string `json:"token"`
			ClientID string `json:"clientId"`
		}
		return answer(payload, func(in input) any { return hubrules.ReadLineage(in.Token, in.ClientID) })

	case "oauth_rotation":
		return answer(payload, func(in hubrules.RotationRequest) any { return hubrules.CheckRotation(in) })
	}
	return nil, false, nil
}
