package main

import (
	"encoding/json"
	"strings"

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
				"signingSecret":         secret,
				"gitHub":                s.GitHubConfigured(),
				"ownerId":               s.OwnerID(),
				"mode":                  s.Mode(),
				"asksOrgs":              len(s.Allowlist().Orgs) > 0,
				"clientId":              strings.TrimSpace(s.GitHubClientID),
				"gitHubStartRefusal":    s.CheckGitHubStart(false),
				"gitHubCallbackRefusal": s.CheckGitHubStart(true),
			}
			if s.OwnerIDMissing() {
				out["ownerIdProblem"] = hubrules.OwnerIDMessage
			}
			if err != nil {
				out["secretProblem"] = err.Error()
			}
			if _, signInErr := s.SignInSecret(); signInErr != nil {
				out["oauthSecretRefusal"] = &hubrules.OAuthError{
					Status:      503,
					Outcome:     "unconfigured",
					Code:        "server_error",
					Description: signInErr.Error(),
				}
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
			Existing  *hubrules.User         `json:"existing"`
			OrgsAsked bool                   `json:"orgsAsked"`
		}
		return answer(payload, func(in input) any {
			users := hubrules.MergeSignInUsers(in.Users, in.Existing)
			return in.Settings.CheckSignIn(in.Profile, users, in.OrgsAsked)
		})

	case "complete_sign_in":
		type input struct {
			Settings   hubrules.Settings      `json:"settings"`
			Profile    hubrules.GitHubProfile `json:"profile"`
			User       *hubrules.User         `json:"user"`
			Existed    bool                   `json:"existed"`
			WithUpsert bool                   `json:"withUpsert"`
			Admission  hubrules.User          `json:"admission"`
			Now        int64                  `json:"now"`
		}
		return answer(payload, func(in input) any {
			kind, refusal := in.Settings.CompleteSignIn(in.Profile, in.User, in.Existed)
			out := map[string]any{"kind": kind, "refusal": refusal}
			if refusal == nil && in.WithUpsert {
				out["upsert"] = in.Settings.BuildSignInUpsert(in.Profile, kind, in.Admission, in.Now)
				if ownerID := in.Settings.OwnerID(); ownerID != "" {
					out["reconcilePinnedOwnerId"] = ownerID
				}
			}
			return out
		})

	case "github_oauth_start":
		type input struct {
			Settings hubrules.Settings `json:"settings"`
			hubrules.GitHubStartInput
		}
		return answer(payload, func(in input) any {
			return in.Settings.PlanGitHubStart(in.GitHubStartInput)
		})

	case "github_token_envelope":
		type input struct {
			Mode          string            `json:"mode"` // "seal", "unseal", "verify"
			Settings      hubrules.Settings `json:"settings"`
			Secret        string            `json:"secret"`
			SigningSecret string            `json:"signingSecret"`
			UserID        string            `json:"userId"`
			Ciphertext    string            `json:"ciphertext"`
			Plaintext     string            `json:"plaintext"`
		}
		return answer(payload, func(in input) any {
			switch in.Mode {
			case "seal":
				return hubrules.PrepareGitHubTokenSeal(in.Secret, in.UserID)
			case "unseal":
				return hubrules.PrepareGitHubTokenUnseal(in.Settings, in.SigningSecret, in.UserID, in.Ciphertext)
			case "verify":
				tok, ok := hubrules.VerifyGitHubTokenPlaintext(in.Plaintext)
				return map[string]any{"ok": ok, "token": tok}
			default:
				return map[string]any{"ok": false}
			}
		})

	case "demote_unapproved_owners":
		type input struct {
			PinnedOwnerID string          `json:"pinnedOwnerId"`
			Owners        []hubrules.User `json:"owners"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"demoted": hubrules.DemoteUnapprovedOwners(in.PinnedOwnerID, in.Owners)}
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
				"callbackUrl": hubrules.EffectiveOrigin(in.Self, in.Public) + "/admin/auth/github/callback",
			}
		})

	case "read_cookie": // host asks for the cookie that the hub set, which has the __Host- prefix over HTTPS
		type input struct {
			Header       string `json:"header"`
			Name         string `json:"name"`
			Host         bool   `json:"host"`
			Secure       bool   `json:"secure"`
			AdminSession bool   `json:"adminSession"`
			Token        string `json:"token"`
			Now          int64  `json:"now"`
			SecretLen    int    `json:"secretLen"`
		}
		return answer(payload, func(in input) any {
			if in.AdminSession {
				raw := in.Token
				if raw == "" {
					raw = hubrules.HostCookie(in.Header, in.Name, in.Secure)
				}
				return hubrules.ParseAdminSessionToken(raw, in.Now, in.SecretLen)
			}
			if in.Host {
				return map[string]any{"value": hubrules.HostCookie(in.Header, in.Name, in.Secure)}
			}
			value, found := hubrules.ReadCookie(in.Header, in.Name)
			return map[string]any{"value": value, "found": found}
		})

	case "format_cookie":
		type input struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			MaxAge   int    `json:"maxAge"`
			Path     string `json:"path"`
			SameSite string `json:"sameSite"`
			Secure   bool   `json:"secure"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"cookie": hubrules.FormatCookie(in.Name, in.Value, in.MaxAge, in.Path, in.SameSite, in.Secure)}
		})

	case "prepare_session_token":
		type input struct {
			Kind string `json:"kind"` // "admin_cookie" or "jwt"
			hubrules.SessionJWTMintInput
		}
		return answer(payload, func(in input) any {
			if in.Kind == "admin_cookie" {
				return hubrules.PrepareAdminCookie(in.NowMs, in.TTLMs, in.CSRF)
			}
			return hubrules.PrepareSessionJWT(in.SessionJWTMintInput)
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
			trusted, cors := hubrules.OAuthBrowserOrigin(in.Origin, in.Self, in.Allowed)
			return map[string]any{"trusted": trusted, "oauthCors": cors}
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
			"accessOverlapGraceMs":       hubrules.AccessOverlapGraceMs,
			"confidentialRefreshGraceMs": hubrules.ConfidentialRefreshGraceMs,
			"refreshTokenTtlMs":          int64(hubrules.RefreshTokenTTLMs), "sessionTtlMs": hubrules.SessionTTLMs,
			"attemptWindowMs": hubrules.AttemptWindowMs, "maxFailedLogins": hubrules.MaxFailedLogins,
			"maxFailedCallbacks":              hubrules.MaxFailedCallbacks,
			"maxRegistrations":                hubrules.MaxRegistrations,
			"pendingClientProtectMs":          hubrules.PendingClientProtectMs,
			"globalRegistrationWindowMs":      hubrules.GlobalRegistrationWindowMs,
			"maxGlobalRegistrationsPerMinute": hubrules.MaxGlobalRegistrationsPerMinute,
			"maxRegistrationBodyBytes":        hubrules.MaxRegistrationBodyBytes,
			"gitHubStateTtlMs":                hubrules.GitHubStateTTLMs,
			"gitHubStateReplayTtlMs":          hubrules.GitHubStateReplayTTLMs,
			"rotationWindowMs":                hubrules.RotationWindowMs,
			"routeScopes":                     hubrules.RouteScopes,
			"callerLimits":                    hubrules.CallerConcurrencyLimits(),
			"defaultDevTelemetry":             errorreport.ResolveState("", "", "", "", ""),
			"mcpHttp":                         mcpserver.HTTPPolicy(),
			"admissionMethods":                hubrules.AdmissionMethods,
			"adminPolicy":                     hubrules.AdminPolicy(),
			"callerKeys":                      hubrules.CallerKeysPolicy(),
		}, true, nil

	case "extract_slot_cost":
		type input struct {
			URLs []any `json:"urls"`
		}
		return answer(payload, func(in input) any {
			take, urlCost := hubrules.ExtractSlotCost(in.URLs)
			return map[string]any{"take": take, "urlCost": urlCost}
		})

	case "caller_key_oauth_scopes":
		type input struct {
			Scopes []string `json:"scopes"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"scopes": hubrules.CallerKeyOAuthScopes(in.Scopes)}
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
			ContentType   string `json:"contentType"`
			Body          string `json:"body"`
			Authorization string `json:"authorization"`
		}
		return answer(payload, func(in input) any {
			params, err := hubrules.ReadForm(in.ContentType, in.Body)
			hasBasic := in.Authorization != "" && hubrules.HasBasicAuthScheme(in.Authorization)
			if err == nil && in.Authorization != "" {
				err = hubrules.ApplyBasicClientAuth(params, in.Authorization)
			}
			if err != nil {
				return map[string]any{"problem": err.Error(), "hasBasicAuth": hasBasic}
			}
			return map[string]any{"params": params, "hasBasicAuth": hasBasic}
		})

	case "oauth_register":
		type input struct {
			site
			Body             string `json:"body"`
			LogRejected      bool   `json:"logRejected"`
			UserAgent        string `json:"userAgent"`
			ClientID         string `json:"clientId"`
			ClientSecret     string `json:"clientSecret"`
			ClientSecretHash string `json:"clientSecretHash"`
			Now              int64  `json:"now"`
		}
		return answer(payload, func(in input) any {
			client, refusal := hubrules.ReadRegistration(in.Body, in.Origin, in.Allowed)
			if refusal == nil && in.ClientID != "" {
				client.ClientID = in.ClientID
			}
			replyClient := client
			if refusal == nil && client.NeedsSecret() && in.ClientSecret != "" && in.ClientSecretHash != "" {
				client.ClientSecretHash = in.ClientSecretHash
				replyClient.ClientSecretHash = in.ClientSecretHash
				replyClient.ClientSecret = in.ClientSecret
			}
			client.ClientSecret = ""
			out := map[string]any{"client": client, "refusal": refusal}
			if refusal == nil && in.ClientID != "" {
				out["reply"] = replyClient.RegistrationReply(in.Now)
			}
			if refusal != nil && in.LogRejected {
				out["diagnostic"] = hubrules.SummarizeRejectedRegistration(in.Body, in.UserAgent, refusal)
			}
			return out
		})

	case "oauth_verify_client":
		type input struct {
			Client              *hubrules.Client `json:"client"`
			ClientID            string           `json:"clientId"`
			PresentedSecretHash string           `json:"presentedSecretHash"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"refusal": hubrules.VerifyClientSecret(in.Client, in.ClientID, in.PresentedSecretHash)}
		})

	case "oauth_token_rejected_diag":
		type input struct {
			GrantType  string               `json:"grantType"`
			ClientID   string               `json:"clientId"`
			AuthMethod string               `json:"authMethod"`
			UserAgent  string               `json:"userAgent"`
			Refusal    *hubrules.OAuthError `json:"refusal"`
		}
		return answer(payload, func(in input) any {
			return hubrules.SummarizeRejectedTokenRequest(in.GrantType, in.ClientID, in.AuthMethod, in.UserAgent, in.Refusal)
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
			Query  string           `json:"query"`
			Client *hubrules.Client `json:"client"`
			hubrules.AuthorizeViewInput
		}
		return answer(payload, func(in input) any {
			return hubrules.AuthorizeView(in.Query, in.Client, in.Origin, in.Allowed, in.AuthorizeViewInput)
		})

	case "oauth_consent":
		type input struct {
			site
			hubrules.ConsentDecisionInput
		}
		return answer(payload, func(in input) any {
			return hubrules.DecideConsent(in.Origin, in.Allowed, in.ConsentDecisionInput)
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
		type mintInput struct {
			GrantID    string `json:"grantId"`
			Generation int64  `json:"generation"`
			ClientID   string `json:"clientId"`
			Random     string `json:"random"`
		}
		type input struct {
			Token    string                             `json:"token"`
			ClientID string                             `json:"clientId"`
			Mint     *mintInput                         `json:"mint,omitempty"`
			Plan     *hubrules.RefreshRotationPlanInput `json:"plan,omitempty"`
		}
		return answer(payload, func(in input) any {
			if in.Mint != nil {
				return hubrules.FormatRefreshMint(in.Mint.GrantID, in.Mint.Generation, in.Mint.ClientID, in.Mint.Random)
			}
			if in.Plan != nil {
				return hubrules.PlanRefreshRotation(*in.Plan)
			}
			return hubrules.ReadLineage(in.Token, in.ClientID)
		})

	case "oauth_active_refresh":
		type input struct {
			Row                *hubrules.StoredRefreshRow `json:"row"`
			ActiveRefreshRow   *hubrules.StoredRefreshRow `json:"activeRefreshRow,omitempty"`
			ConfidentialClient bool                       `json:"confidentialClient,omitempty"`
			Now                int64                      `json:"now"`
			WindowCount        int                        `json:"windowCount"`
			WindowEnd          int64                      `json:"windowEnd"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"active": hubrules.CheckActiveRefreshWithGrace(in.Row, in.ActiveRefreshRow, in.ConfidentialClient, in.Now, in.WindowCount, in.WindowEnd)}
		})

	case "oauth_prepare_rotation":
		return answer(payload, func(in hubrules.PrepareRotationInput) any {
			return hubrules.PrepareRefreshRotation(in)
		})

	case "oauth_rotation_room":
		return answer(payload, func(in hubrules.RotationRoomInput) any {
			return hubrules.PlanRefreshRotationRoom(in)
		})

	case "oauth_prepare_token_pair":
		return answer(payload, func(in hubrules.PrepareTokenPairInput) any {
			return hubrules.PrepareTokenPair(in)
		})

	case "oauth_token_pair_room":
		return answer(payload, func(in hubrules.TokenPairRoomInput) any {
			return hubrules.PlanTokenPairRoom(in)
		})

	case "oauth_prepare_code":
		return answer(payload, func(in hubrules.PrepareCodeInput) any {
			return hubrules.PrepareAuthCode(in)
		})

	case "oauth_code_room":
		return answer(payload, func(in hubrules.CodeRoomInput) any {
			return hubrules.PlanAuthCodeRoom(in)
		})

	case "oauth_consume_code":
		type input struct {
			Row *hubrules.StoredCodeRow `json:"row"`
			Now int64                   `json:"now"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"code": hubrules.ConsumeAuthCode(in.Row, in.Now)}
		})

	case "oauth_lockout_check":
		type input struct {
			Revocation  bool  `json:"revocation"`
			Count       int   `json:"count"`
			ExpiresAt   int64 `json:"expiresAt"`
			Now         int64 `json:"now"`
			MaxFailures int   `json:"maxFailures"`
		}
		return answer(payload, func(in input) any {
			return hubrules.CheckAuthLockoutRow(in.Revocation, in.Count, in.ExpiresAt, in.Now, in.MaxFailures)
		})

	case "oauth_lockout_record":
		type input struct {
			Bucket      string               `json:"bucket"`
			Now         int64                `json:"now"`
			WindowMs    int64                `json:"windowMs"`
			MaxFailures int                  `json:"maxFailures"`
			Existing    *hubrules.LockoutRow `json:"existing"`
		}
		return answer(payload, func(in input) any {
			return hubrules.PlanAuthFailureRecord(in.Bucket, in.Now, in.WindowMs, in.MaxFailures, in.Existing)
		})
	}
	return nil, false, nil
}
