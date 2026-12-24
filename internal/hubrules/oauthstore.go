package hubrules

import (
	"cmp"
	"encoding/json"
	"strings"
)

const (
	// MaxAuthFailureBuckets bounds the SQLite auth_failures table against address floods.
	MaxAuthFailureBuckets = 100
	// MaxAdminRevocations bounds the SQLite admin_revocations table.
	MaxAdminRevocations = 4096

	errPerUserRotationQuota = "Per-user OAuth token quota exceeded; revoke unused grants before rotating"
	errGlobalTokenCapacity  = "Global OAuth token capacity reached; retry shortly"
	errGlobalCodeCapacity   = "Global OAuth authorization code capacity reached; retry shortly"
)

// StoredRefreshRow is a refresh or refresh_used row read from oauth_tokens.
type StoredRefreshRow struct {
	TokenHash       string `json:"token_hash,omitempty"`
	GrantID         string `json:"grant_id"`
	Kind            string `json:"kind"`
	ClientID        string `json:"client_id"`
	ClientName      string `json:"client_name"`
	ScopesJSON      string `json:"scopes_json"`
	Resource        string `json:"resource"`
	UserID          string `json:"user_id"`
	UserRole        string `json:"user_role"`
	UsedAt          *int64 `json:"used_at"`
	RotationCounter int64  `json:"rotation_counter"`
	CreatedAt       int64  `json:"created_at"`
	ExpiresAt       int64  `json:"expires_at"`
}

// RefreshRateWindow is the per-grant refresh rate-limit row.
type RefreshRateWindow struct {
	Count   int   `json:"count"`
	ResetAt int64 `json:"reset_at"`
}

// CheckActiveRefresh decides whether a stored unused refresh row is active and rate-limited.
func CheckActiveRefresh(row *StoredRefreshRow, nowMs int64, windowCount int, windowEnd int64) *ActiveRefreshHint {
	return CheckActiveRefreshWithGrace(row, nil, false, nowMs, windowCount, windowEnd)
}

// CheckActiveRefreshWithGrace extends CheckActiveRefresh with the 30-second idempotent concurrent-refresh grace
// window for authenticated confidential clients presenting the immediately preceding refresh token.
func CheckActiveRefreshWithGrace(row, activeRefreshRow *StoredRefreshRow, confidentialClient bool, nowMs int64, windowCount int, windowEnd int64) *ActiveRefreshHint {
	if row == nil || row.GrantID == "" {
		return nil
	}
	if row.Kind == "refresh_used" || row.UsedAt != nil {
		if !confidentialClient || row.UsedAt == nil || nowMs < *row.UsedAt || nowMs-*row.UsedAt > ConfidentialRefreshGraceMs {
			return nil
		}
		if activeRefreshRow == nil || activeRefreshRow.Kind != "refresh" || activeRefreshRow.UsedAt != nil || activeRefreshRow.ExpiresAt <= nowMs {
			return nil
		}
		if activeRefreshRow.GrantID != row.GrantID || activeRefreshRow.ClientID != row.ClientID || max(activeRefreshRow.RotationCounter, 0) != max(row.RotationCounter, 0)+1 {
			return nil
		}
		rot := CheckRotation(RotationRequest{
			ClientID:    row.ClientID,
			NowMs:       nowMs,
			Token:       &StoredRefresh{ClientID: activeRefreshRow.ClientID, ExpiresAt: activeRefreshRow.ExpiresAt, Used: false},
			WindowCount: windowCount,
			WindowEndMs: windowEnd,
		})
		return &ActiveRefreshHint{
			GrantID:         activeRefreshRow.GrantID,
			RotationCounter: max(row.RotationCounter, 0),
			ClientID:        row.ClientID,
			UserID:          cmp.Or(activeRefreshRow.UserID, TokenOwner),
			Limited:         rot.Action == "slow_down",
			GraceHit:        true,
		}
	}
	if row.ExpiresAt <= nowMs {
		return nil
	}
	rot := CheckRotation(RotationRequest{
		ClientID:    row.ClientID,
		NowMs:       nowMs,
		Token:       &StoredRefresh{ClientID: row.ClientID, ExpiresAt: row.ExpiresAt, Used: false},
		WindowCount: windowCount,
		WindowEndMs: windowEnd,
	})
	return &ActiveRefreshHint{
		GrantID:         row.GrantID,
		RotationCounter: max(row.RotationCounter, 0),
		ClientID:        row.ClientID,
		UserID:          cmp.Or(row.UserID, TokenOwner),
		Limited:         rot.Action == "slow_down",
	}
}

// PrepareRotationInput bundles SQLite rows and request params for deciding a refresh token rotation.
type PrepareRotationInput struct {
	Settings                Settings           `json:"settings"`
	ClientID                string             `json:"clientId"`
	ConfidentialClient      bool               `json:"confidentialClient,omitempty"`
	NowMs                   int64              `json:"now"`
	RefreshExpiresAt        int64              `json:"refreshExpiresAt"`
	ExpectedRotationCounter *int64             `json:"expectedRotationCounter,omitempty"`
	UpgradeLegacyGrantID    string             `json:"upgradeLegacyGrantId,omitempty"`
	ClaimedGrantID          string             `json:"claimedGrantId,omitempty"`
	ClaimedGeneration       *int64             `json:"claimedGeneration,omitempty"`
	NextRefreshHash         string             `json:"nextRefreshHash,omitempty"`
	Row                     *StoredRefreshRow  `json:"row,omitempty"`
	ActiveRefreshRow        *StoredRefreshRow  `json:"activeRefreshRow,omitempty"`
	EarlierRow              *StoredRefreshRow  `json:"earlierRow,omitempty"`
	RLRow                   *RefreshRateWindow `json:"rlRow,omitempty"`
	LiveUser                *User              `json:"liveUser,omitempty"`
}

// RotationResultView mirrors the RotateRefreshResult returned by the OAuth store.
type RotationResultView struct {
	OK              bool     `json:"ok"`
	GraceHit        bool     `json:"graceHit,omitempty"`
	Error           string   `json:"error,omitempty"`
	Message         string   `json:"message,omitempty"`
	RetryAfterSec   int64    `json:"retryAfterSec,omitempty"`
	ReplayDetected  bool     `json:"replayDetected,omitempty"`
	GrantID         string   `json:"grantId,omitempty"`
	ClientID        string   `json:"clientId,omitempty"`
	ClientName      string   `json:"clientName,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
	Resource        string   `json:"resource,omitempty"`
	UserID          string   `json:"userId,omitempty"`
	UserRole        string   `json:"userRole,omitempty"`
	RotationCounter int64    `json:"rotationCounter,omitempty"`
}

// PrepareRotationPlan is Go's complete decision for rotateRefreshToken before SQLite writes.
type PrepareRotationPlan struct {
	Proceed              bool                `json:"proceed"`
	GraceReplay          bool                `json:"graceReplay,omitempty"`
	EndGrantID           string              `json:"endGrantId,omitempty"`
	Refusal              *RotationResultView `json:"refusal,omitempty"`
	UserID               string              `json:"userId,omitempty"`
	UserRole             string              `json:"userRole,omitempty"`
	Quota                Quota               `json:"quota,omitempty"`
	EffectiveGrantID     string              `json:"effectiveGrantId,omitempty"`
	MigratedGrant        bool                `json:"migratedGrant,omitempty"`
	NextCounter          int64               `json:"nextCounter,omitempty"`
	NextRLCount          int                 `json:"nextRlCount,omitempty"`
	NextRLResetAt        int64               `json:"nextRlResetAt,omitempty"`
	UsedRefreshExpiresAt int64               `json:"usedRefreshExpiresAt,omitempty"`
	Result               *RotationResultView `json:"result,omitempty"`
}

// PrepareRefreshRotation runs all replay, expiry, rate-limit, counter, live-user, and next-row rules in Go.
func PrepareRefreshRotation(in PrepareRotationInput) PrepareRotationPlan {
	windowCount, windowEnd := 0, int64(0)
	if in.RLRow != nil {
		windowCount, windowEnd = in.RLRow.Count, in.RLRow.ResetAt
	}
	if in.ConfidentialClient && in.Row != nil && (in.Row.Kind == "refresh_used" || in.Row.UsedAt != nil) &&
		in.Row.UsedAt != nil && in.NowMs >= *in.Row.UsedAt && in.NowMs-*in.Row.UsedAt <= ConfidentialRefreshGraceMs &&
		in.ActiveRefreshRow != nil && in.ActiveRefreshRow.Kind == "refresh" && in.ActiveRefreshRow.UsedAt == nil &&
		in.ActiveRefreshRow.ExpiresAt > in.NowMs &&
		in.ActiveRefreshRow.GrantID == in.Row.GrantID &&
		in.ActiveRefreshRow.ClientID == in.ClientID && in.Row.ClientID == in.ClientID &&
		max(in.ActiveRefreshRow.RotationCounter, 0) == max(in.Row.RotationCounter, 0)+1 &&
		(in.NextRefreshHash == "" || in.ActiveRefreshRow.TokenHash == "" || SameText(in.NextRefreshHash, in.ActiveRefreshRow.TokenHash)) {
		rot := CheckRotation(RotationRequest{
			ClientID:    in.ClientID,
			NowMs:       in.NowMs,
			Token:       &StoredRefresh{ClientID: in.ActiveRefreshRow.ClientID, ExpiresAt: in.ActiveRefreshRow.ExpiresAt, Used: false},
			WindowCount: windowCount,
			WindowEndMs: windowEnd,
		})
		if rot.Action == "slow_down" {
			retryAfter := max(rot.RetryAfterSec, 1)
			return PrepareRotationPlan{
				Refusal: &RotationResultView{OK: false, Error: "slow_down", RetryAfterSec: retryAfter, GrantID: in.ActiveRefreshRow.GrantID, ClientID: in.ActiveRefreshRow.ClientID},
			}
		}
		userID := cmp.Or(in.ActiveRefreshRow.UserID, TokenOwner)
		userRole := NormalizeUserRole(userID, in.ActiveRefreshRow.UserRole)
		if userID != TokenOwner {
			if in.LiveUser == nil || in.LiveUser.Disabled {
				return PrepareRotationPlan{
					EndGrantID: in.ActiveRefreshRow.GrantID,
					Refusal:    &RotationResultView{OK: false, Error: "invalid_grant"},
				}
			}
			userRole = NormalizeUserRole(userID, in.LiveUser.Role)
		}
		var scopes []string
		_ = json.Unmarshal([]byte(in.ActiveRefreshRow.ScopesJSON), &scopes)
		if scopes == nil {
			scopes = []string{}
		}
		return PrepareRotationPlan{
			Proceed:     false,
			GraceReplay: true,
			Result: &RotationResultView{
				OK:              true,
				GraceHit:        true,
				GrantID:         in.ActiveRefreshRow.GrantID,
				ClientID:        in.ActiveRefreshRow.ClientID,
				ClientName:      in.ActiveRefreshRow.ClientName,
				Scopes:          scopes,
				Resource:        in.ActiveRefreshRow.Resource,
				UserID:          userID,
				UserRole:        userRole,
				RotationCounter: max(in.ActiveRefreshRow.RotationCounter, 0),
			},
		}
	}
	var token *StoredRefresh
	var grantID, clientID string
	if in.Row != nil {
		grantID, clientID = in.Row.GrantID, in.Row.ClientID
		token = &StoredRefresh{
			ClientID:  in.Row.ClientID,
			ExpiresAt: in.Row.ExpiresAt,
			Used:      in.Row.Kind == "refresh_used" || in.Row.UsedAt != nil,
		}
	} else if in.ClaimedGrantID != "" && in.ClaimedGeneration != nil && in.EarlierRow != nil && *in.ClaimedGeneration < max(in.EarlierRow.RotationCounter, 0) {
		grantID, clientID = in.EarlierRow.GrantID, in.EarlierRow.ClientID
		token = &StoredRefresh{
			ClientID:  in.EarlierRow.ClientID,
			ExpiresAt: in.EarlierRow.ExpiresAt,
			Used:      true,
		}
	}
	if token == nil || grantID == "" {
		return PrepareRotationPlan{Refusal: &RotationResultView{OK: false, Error: "invalid_grant"}}
	}
	rot := CheckRotation(RotationRequest{
		ClientID:    in.ClientID,
		NowMs:       in.NowMs,
		Token:       token,
		WindowCount: windowCount,
		WindowEndMs: windowEnd,
	})
	switch rot.Action {
	case "slow_down":
		retryAfter := rot.RetryAfterSec
		if retryAfter <= 0 {
			retryAfter = 1
		}
		return PrepareRotationPlan{
			Refusal: &RotationResultView{OK: false, Error: "slow_down", RetryAfterSec: retryAfter, GrantID: grantID, ClientID: clientID},
		}
	case "revoke":
		return PrepareRotationPlan{
			EndGrantID: grantID,
			Refusal:    &RotationResultView{OK: false, Error: "invalid_grant", ReplayDetected: true, GrantID: grantID, ClientID: clientID},
		}
	case "expire":
		return PrepareRotationPlan{
			EndGrantID: grantID,
			Refusal:    &RotationResultView{OK: false, Error: "invalid_grant"},
		}
	case "rotate":
		if in.Row == nil {
			return PrepareRotationPlan{Refusal: &RotationResultView{OK: false, Error: "invalid_grant"}}
		}
	default:
		return PrepareRotationPlan{Refusal: &RotationResultView{OK: false, Error: "invalid_grant"}}
	}
	if in.ExpectedRotationCounter != nil && max(in.Row.RotationCounter, 0) != *in.ExpectedRotationCounter {
		return PrepareRotationPlan{Refusal: &RotationResultView{OK: false, Error: "invalid_grant"}}
	}
	userID := cmp.Or(in.Row.UserID, TokenOwner)
	userRole := NormalizeUserRole(userID, in.Row.UserRole)
	if userID != TokenOwner {
		if in.LiveUser == nil || in.LiveUser.Disabled {
			return PrepareRotationPlan{
				EndGrantID: grantID,
				Refusal:    &RotationResultView{OK: false, Error: "invalid_grant"},
			}
		}
		userRole = NormalizeUserRole(userID, in.LiveUser.Role)
	}
	quota := in.Settings.QuotaFor(userID, in.LiveUser)
	effectiveGrantID := cmp.Or(in.UpgradeLegacyGrantID, in.Row.GrantID)
	migrated := effectiveGrantID != in.Row.GrantID
	nextCounter := max(in.Row.RotationCounter, 0) + 1
	if migrated {
		nextCounter = 1
	}
	nextRLCount, nextRLResetAt := 1, in.NowMs+RotationWindowMs
	if in.RLRow != nil && in.RLRow.ResetAt > in.NowMs {
		nextRLCount = in.RLRow.Count + 1
		nextRLResetAt = in.RLRow.ResetAt
	}
	var scopes []string
	_ = json.Unmarshal([]byte(in.Row.ScopesJSON), &scopes)
	if scopes == nil {
		scopes = []string{}
	}
	return PrepareRotationPlan{
		Proceed:              true,
		UserID:               userID,
		UserRole:             userRole,
		Quota:                quota,
		EffectiveGrantID:     effectiveGrantID,
		MigratedGrant:        migrated,
		NextCounter:          nextCounter,
		NextRLCount:          nextRLCount,
		NextRLResetAt:        nextRLResetAt,
		UsedRefreshExpiresAt: max(in.Row.ExpiresAt, in.RefreshExpiresAt),
		Result: &RotationResultView{
			OK:              true,
			GrantID:         effectiveGrantID,
			ClientID:        in.Row.ClientID,
			ClientName:      in.Row.ClientName,
			Scopes:          scopes,
			Resource:        in.Row.Resource,
			UserID:          userID,
			UserRole:        userRole,
			RotationCounter: nextCounter,
		},
	}
}

// RotationRoomInput describes current row counts when checking quota room for a refresh rotation.
type RotationRoomInput struct {
	Phase           string `json:"phase"` // "user", "user_check", "global", "global_after"
	Quota           Quota  `json:"quota"`
	GrantID         string `json:"grantId"`
	ClientID        string `json:"clientId"`
	OtherUserRows   int    `json:"otherUserRows"`
	OtherUserGrants int    `json:"otherUserGrants"`
	TotalOtherRows  int    `json:"totalOtherRows"`
}

// RotationRoomPlan tells SQLite which trim query to run or returns a quota refusal.
type RotationRoomPlan struct {
	TrimUserUsed      int                 `json:"trimUserUsed,omitempty"`
	TrimGlobalScope   string              `json:"trimGlobalScope,omitempty"` // "", "open", "non_owner"
	TrimGlobalLimit   int                 `json:"trimGlobalLimit,omitempty"`
	TrimOwnerSelfUsed int                 `json:"trimOwnerSelfUsed,omitempty"`
	Refusal           *RotationResultView `json:"refusal,omitempty"`
}

// PlanRefreshRotationRoom owns the +3 grant-row quota math and tier-isolated eviction policy for refresh rotations.
func PlanRefreshRotationRoom(in RotationRoomInput) RotationRoomPlan {
	switch in.Phase {
	case "user":
		if excess := in.OtherUserRows + tokensPerGrant - in.Quota.Tokens; excess > 0 {
			return RotationRoomPlan{TrimUserUsed: excess}
		}
		return RotationRoomPlan{}
	case "user_check":
		if in.OtherUserRows+tokensPerGrant > in.Quota.Tokens || in.OtherUserGrants+1 > in.Quota.Grants {
			return RotationRoomPlan{
				Refusal: &RotationResultView{
					OK:       false,
					Error:    "user_quota_exceeded",
					Message:  errPerUserRotationQuota,
					GrantID:  in.GrantID,
					ClientID: in.ClientID,
				},
			}
		}
		return RotationRoomPlan{}
	case "global":
		if needed := in.TotalOtherRows + tokensPerGrant - in.Quota.GlobalTokens; needed > 0 {
			scope := "non_owner"
			if in.Quota.Tier == "open" {
				scope = "open"
			}
			return RotationRoomPlan{TrimGlobalScope: scope, TrimGlobalLimit: needed}
		}
		return RotationRoomPlan{}
	case "global_after":
		if excess := in.TotalOtherRows + tokensPerGrant - in.Quota.GlobalTokens; excess > 0 {
			if in.Quota.Tier != "owner" {
				return RotationRoomPlan{
					Refusal: &RotationResultView{
						OK:       false,
						Error:    "user_quota_exceeded",
						Message:  errGlobalTokenCapacity,
						GrantID:  in.GrantID,
						ClientID: in.ClientID,
					},
				}
			}
			return RotationRoomPlan{TrimOwnerSelfUsed: excess}
		}
		return RotationRoomPlan{}
	default:
		return RotationRoomPlan{}
	}
}

// PrepareTokenPairInput is the input for putTokenPair preparation.
type PrepareTokenPairInput struct {
	Settings Settings `json:"settings"`
	UserID   string   `json:"userId"`
	UserRole string   `json:"userRole"`
	Scopes   []string `json:"scopes"`
	User     *User    `json:"user,omitempty"`
}

// PrepareTokenPairPlan holds normalized fields and per-user/global offsets for putTokenPair.
type PrepareTokenPairPlan struct {
	UserID          string `json:"userId"`
	UserRole        string `json:"userRole"`
	ScopesJSON      string `json:"scopesJson"`
	Quota           Quota  `json:"quota"`
	UserGrantOffset int    `json:"userGrantOffset"`
	UserTokenOffset int    `json:"userTokenOffset"`
}

// PrepareTokenPair normalizes userId, userRole, scopesJson, and quota offsets for putTokenPair.
func PrepareTokenPair(in PrepareTokenPairInput) PrepareTokenPairPlan {
	userID := cmp.Or(in.UserID, TokenOwner)
	userRole := NormalizeUserRole(userID, in.UserRole)
	scopes := in.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	rawScopes, _ := json.Marshal(scopes)
	quota := in.Settings.QuotaFor(userID, in.User)
	return PrepareTokenPairPlan{
		UserID:          userID,
		UserRole:        userRole,
		ScopesJSON:      string(rawScopes),
		Quota:           quota,
		UserGrantOffset: quota.Grants - 1,
		UserTokenOffset: quota.Tokens - 2,
	}
}

// TokenPairRoomInput describes counts when checking headroom for inserting a 2-row token pair.
type TokenPairRoomInput struct {
	Phase         string `json:"phase"` // "user", "global", "global_after"
	Quota         Quota  `json:"quota"`
	CurUserTokens int    `json:"curUserTokens"`
	TotalTokens   int    `json:"totalTokens"`
}

// TokenPairRoomPlan tells putTokenPair which eviction to perform or which quota error to throw.
type TokenPairRoomPlan struct {
	TrimUserUsed          int    `json:"trimUserUsed,omitempty"`
	TrimGlobalScope       string `json:"trimGlobalScope,omitempty"` // "", "open", "non_owner"
	TrimGlobalLimit       int    `json:"trimGlobalLimit,omitempty"`
	EvictOwnerOldestGrant bool   `json:"evictOwnerOldestGrant,omitempty"`
	QuotaError            string `json:"quotaError,omitempty"`
}

// PlanTokenPairRoom owns the +2 headroom and tier eviction rules for putTokenPair.
func PlanTokenPairRoom(in TokenPairRoomInput) TokenPairRoomPlan {
	switch in.Phase {
	case "user":
		if excess := in.CurUserTokens + 2 - in.Quota.Tokens; excess > 0 {
			return TokenPairRoomPlan{TrimUserUsed: excess}
		}
		return TokenPairRoomPlan{}
	case "global":
		if needed := in.TotalTokens + 2 - in.Quota.GlobalTokens; needed > 0 {
			scope := "non_owner"
			if in.Quota.Tier == "open" {
				scope = "open"
			}
			return TokenPairRoomPlan{TrimGlobalScope: scope, TrimGlobalLimit: needed}
		}
		return TokenPairRoomPlan{}
	case "global_after":
		if in.TotalTokens+2 > in.Quota.GlobalTokens {
			if in.Quota.Tier != "owner" {
				return TokenPairRoomPlan{QuotaError: DefaultOverQuotaMessage}
			}
			return TokenPairRoomPlan{EvictOwnerOldestGrant: true}
		}
		return TokenPairRoomPlan{}
	default:
		return TokenPairRoomPlan{}
	}
}

// PrepareCodeInput is the input for putCode preparation.
type PrepareCodeInput struct {
	Settings  Settings `json:"settings"`
	UserID    string   `json:"userId"`
	UserRole  string   `json:"userRole"`
	Scopes    []string `json:"scopes"`
	ExpiresAt int64    `json:"expiresAt"`
	User      *User    `json:"user,omitempty"`
}

// PrepareCodePlan holds normalized fields and quota bounds for putCode.
type PrepareCodePlan struct {
	UserID         string `json:"userId"`
	UserRole       string `json:"userRole"`
	ScopesJSON     string `json:"scopesJson"`
	Quota          Quota  `json:"quota"`
	PruneExpiresAt int64  `json:"pruneExpiresAt"`
	PerUserOffset  int    `json:"perUserOffset"`
	GlobalCap      int    `json:"globalCap"`
}

// PrepareAuthCode normalizes userId, userRole, scopesJson, and eviction offsets for putCode.
func PrepareAuthCode(in PrepareCodeInput) PrepareCodePlan {
	userID := cmp.Or(in.UserID, TokenOwner)
	userRole := NormalizeUserRole(userID, in.UserRole)
	scopes := in.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	rawScopes, _ := json.Marshal(scopes)
	quota := in.Settings.QuotaFor(userID, in.User)
	return PrepareCodePlan{
		UserID:         userID,
		UserRole:       userRole,
		ScopesJSON:     string(rawScopes),
		Quota:          quota,
		PruneExpiresAt: in.ExpiresAt - CodeTTLMs,
		PerUserOffset:  quota.Codes - 1,
		GlobalCap:      quota.GlobalCodes,
	}
}

// CodeRoomInput describes global code counts during putCode.
type CodeRoomInput struct {
	Quota      Quota `json:"quota"`
	TotalCodes int   `json:"totalCodes"`
	AfterOpen  bool  `json:"afterOpen"`
}

// CodeRoomPlan tells putCode whether to evict an open code, evict an owner code, or throw quota error.
type CodeRoomPlan struct {
	EvictOpenCode  bool   `json:"evictOpenCode,omitempty"`
	EvictOwnerCode bool   `json:"evictOwnerCode,omitempty"`
	QuotaError     string `json:"quotaError,omitempty"`
}

// PlanAuthCodeRoom enforces global authorization code caps and tier isolation.
func PlanAuthCodeRoom(in CodeRoomInput) CodeRoomPlan {
	if in.TotalCodes < in.Quota.GlobalCodes {
		return CodeRoomPlan{}
	}
	if in.Quota.Tier != "owner" {
		return CodeRoomPlan{QuotaError: errGlobalCodeCapacity}
	}
	if in.AfterOpen {
		return CodeRoomPlan{EvictOwnerCode: true}
	}
	return CodeRoomPlan{EvictOpenCode: true}
}

// StoredCodeRow is a row read from oauth_codes.
type StoredCodeRow struct {
	CodeHash      string `json:"code_hash"`
	ClientID      string `json:"client_id"`
	ClientName    string `json:"client_name"`
	RedirectURI   string `json:"redirect_uri"`
	CodeChallenge string `json:"code_challenge"`
	ScopesJSON    string `json:"scopes_json"`
	Resource      string `json:"resource"`
	UserID        string `json:"user_id"`
	UserRole      string `json:"user_role"`
	ExpiresAt     int64  `json:"expires_at"`
}

// ConsumedAuthCode is the normalized OAuthCodeRecord returned by consumeCode.
type ConsumedAuthCode struct {
	CodeHash      string   `json:"codeHash"`
	ClientID      string   `json:"clientId"`
	ClientName    string   `json:"clientName"`
	RedirectURI   string   `json:"redirectUri"`
	CodeChallenge string   `json:"codeChallenge"`
	Scopes        []string `json:"scopes"`
	Resource      string   `json:"resource"`
	UserID        string   `json:"userId"`
	UserRole      string   `json:"userRole"`
	ExpiresAt     int64    `json:"expiresAt"`
}

// ConsumeAuthCode checks expiry and normalizes a stored oauth_codes row.
func ConsumeAuthCode(row *StoredCodeRow, nowMs int64) *ConsumedAuthCode {
	if row == nil || row.ExpiresAt <= nowMs {
		return nil
	}
	userID := cmp.Or(row.UserID, TokenOwner)
	var scopes []string
	_ = json.Unmarshal([]byte(row.ScopesJSON), &scopes)
	if scopes == nil {
		scopes = []string{}
	}
	return &ConsumedAuthCode{
		CodeHash:      row.CodeHash,
		ClientID:      row.ClientID,
		ClientName:    row.ClientName,
		RedirectURI:   row.RedirectURI,
		CodeChallenge: row.CodeChallenge,
		Scopes:        scopes,
		Resource:      row.Resource,
		UserID:        userID,
		UserRole:      NormalizeUserRole(userID, row.UserRole),
		ExpiresAt:     row.ExpiresAt,
	}
}

// LockoutCheckResult is the decision for an existing admin_revocations or auth_failures row.
type LockoutCheckResult struct {
	Allowed       bool  `json:"allowed"`
	RetryAfterSec int64 `json:"retryAfterSec"`
	Prune         bool  `json:"prune,omitempty"`
}

// CheckAuthLockoutRow evaluates an existing lockout or admin revocation row against nowMs.
func CheckAuthLockoutRow(revocation bool, count int, expiresAt, nowMs int64, maxFailures int) LockoutCheckResult {
	if maxFailures <= 0 {
		maxFailures = MaxFailedLogins
	}
	if expiresAt <= nowMs {
		return LockoutCheckResult{Allowed: true, RetryAfterSec: 0, Prune: true}
	}
	if revocation || count >= maxFailures {
		return LockoutCheckResult{Allowed: false, RetryAfterSec: max(1, (expiresAt-nowMs+999)/1000)}
	}
	return LockoutCheckResult{Allowed: true, RetryAfterSec: 0}
}

// LockoutRow represents an existing auth_failures row.
type LockoutRow struct {
	Count   int   `json:"count"`
	ResetAt int64 `json:"reset_at"`
}

// LockoutRecordPlan instructs recordAuthFailure which table mutation to run and what decision to return.
type LockoutRecordPlan struct {
	Kind             string             `json:"kind"` // "revocation", "insert_failure", "increment_failure", "locked"
	RevocationOffset int                `json:"revocationOffset,omitempty"`
	FailureOffset    int                `json:"failureOffset,omitempty"`
	ExpiresAt        int64              `json:"expiresAt,omitempty"`
	ResetAt          int64              `json:"resetAt,omitempty"`
	Decision         LockoutCheckResult `json:"decision"`
}

// PlanAuthFailureRecord computes the bucket classification, table bounds, timestamps, and decision for recordAuthFailure.
func PlanAuthFailureRecord(bucket string, nowMs, windowMs int64, maxFailures int, existing *LockoutRow) LockoutRecordPlan {
	if strings.HasPrefix(bucket, "revoked_admin:") {
		return LockoutRecordPlan{
			Kind:             "revocation",
			RevocationOffset: MaxAdminRevocations - 1,
			ExpiresAt:        nowMs + windowMs,
			Decision:         LockoutCheckResult{Allowed: false, RetryAfterSec: max(1, (windowMs+999)/1000)},
		}
	}
	if maxFailures <= 0 {
		maxFailures = MaxFailedLogins
	}
	if existing == nil || existing.ResetAt <= nowMs {
		return LockoutRecordPlan{
			Kind:          "insert_failure",
			FailureOffset: MaxAuthFailureBuckets - 1,
			ResetAt:       nowMs + windowMs,
			Decision:      LockoutCheckResult{Allowed: true, RetryAfterSec: 0},
		}
	}
	if existing.Count >= maxFailures {
		return LockoutRecordPlan{
			Kind:     "locked",
			Decision: LockoutCheckResult{Allowed: false, RetryAfterSec: max(1, (existing.ResetAt-nowMs+999)/1000)},
		}
	}
	return LockoutRecordPlan{
		Kind:     "increment_failure",
		Decision: LockoutCheckResult{Allowed: true, RetryAfterSec: 0},
	}
}
