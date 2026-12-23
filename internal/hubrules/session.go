package hubrules

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	// SessionJWTIssuer is the RFC 7519 issuer for hub browser session JWTs.
	SessionJWTIssuer = "urn:edgefetch:hub"
	// SessionJWTAudience is the RFC 7519 audience for hub browser session JWTs.
	SessionJWTAudience = "urn:edgefetch:admin"
)

// AdminCookieMintPlan holds the unsigned payload and expiry metadata for an owner v1 session cookie.
type AdminCookieMintPlan struct {
	Signed    string `json:"signed"`
	ExpiresAt int64  `json:"expiresAt"`
	MaxAgeSec int    `json:"maxAgeSec"`
}

// PrepareAdminCookie formats the unsigned v1 admin session cookie payload and max-age.
func PrepareAdminCookie(nowMs, ttlMs int64, csrf string) AdminCookieMintPlan {
	if ttlMs <= 0 {
		ttlMs = SessionTTLMs
	}
	expiresAt := nowMs + ttlMs
	return AdminCookieMintPlan{
		Signed:    "v1." + strconv.FormatInt(expiresAt, 10) + "." + csrf,
		ExpiresAt: expiresAt,
		MaxAgeSec: int(ttlMs / 1000),
	}
}

// SessionJWTMintInput describes the user and randomness inputs needed to build a session JWT.
type SessionJWTMintInput struct {
	UserID      string   `json:"userId"`
	Role        string   `json:"role"`
	Epoch       *float64 `json:"epoch,omitempty"`
	AuthMethod  string   `json:"authMethod,omitempty"`
	GitHubLogin string   `json:"githubLogin,omitempty"`
	AvatarURL   string   `json:"avatarUrl,omitempty"`
	CSRF        string   `json:"csrf"`
	RandomJTI   string   `json:"randomJti"`
	NowMs       int64    `json:"now"`
	TTLMs       int64    `json:"ttlMs,omitempty"`
}

// SessionJWTMintPlan holds the normalized JWT claims and envelope metadata for signing.
type SessionJWTMintPlan struct {
	Issuer      string         `json:"issuer"`
	Audience    string         `json:"audience"`
	Subject     string         `json:"subject"`
	JTI         string         `json:"jti"`
	CSRF        string         `json:"csrf"`
	Epoch       int            `json:"epoch"`
	IssuedAtSec int64          `json:"iatSec"`
	ExpSec      int64          `json:"expSec"`
	MaxAgeSec   int            `json:"maxAgeSec"`
	ExpiresAt   int64          `json:"expiresAt"`
	Claims      map[string]any `json:"claims"`
}

// PrepareSessionJWT normalizes epoch, TTL, JTI, and claims for an admin session JWT.
func PrepareSessionJWT(in SessionJWTMintInput) SessionJWTMintPlan {
	ttlMs := in.TTLMs
	if ttlMs <= 0 {
		ttlMs = SessionTTLMs
	}
	expiresAt := in.NowMs + ttlMs
	epoch := 1
	if in.Epoch != nil && !math.IsNaN(*in.Epoch) && !math.IsInf(*in.Epoch, 0) && math.Trunc(*in.Epoch) == *in.Epoch && *in.Epoch >= 1 && *in.Epoch <= math.MaxInt32 {
		epoch = int(*in.Epoch)
	}
	jti := "jti_" + in.RandomJTI
	authMethod := "github"
	if in.AuthMethod == "owner_token" {
		authMethod = "owner_token"
	}
	claims := map[string]any{
		"csrf": in.CSRF,
		"role": in.Role,
		"ep":   epoch,
		"auth": authMethod,
	}
	if in.GitHubLogin != "" {
		claims["login"] = in.GitHubLogin
	}
	if in.AvatarURL != "" {
		claims["avatar"] = in.AvatarURL
	}
	return SessionJWTMintPlan{
		Issuer:      SessionJWTIssuer,
		Audience:    SessionJWTAudience,
		Subject:     in.UserID,
		JTI:         jti,
		CSRF:        in.CSRF,
		Epoch:       epoch,
		IssuedAtSec: in.NowMs / 1000,
		ExpSec:      expiresAt / 1000,
		MaxAgeSec:   int(ttlMs / 1000),
		ExpiresAt:   expiresAt,
		Claims:      claims,
	}
}

// AdminPrincipalView is the normalized admin session principal returned after token parsing.
type AdminPrincipalView struct {
	OK          bool   `json:"ok"`
	UserID      string `json:"userId"`
	Role        string `json:"role"`
	AuthMethod  string `json:"authMethod"`
	Epoch       int    `json:"epoch,omitempty"`
	JTI         string `json:"jti,omitempty"`
	CSRF        string `json:"csrf"`
	GitHubLogin string `json:"githubLogin,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	ExpiresAt   int64  `json:"expiresAt"`
}

// AdminSessionParse describes the structural parse of an admin session cookie or JWT prior to MAC verification.
type AdminSessionParse struct {
	Kind      string              `json:"kind"` // "invalid", "v1_hmac", or "jwt"
	Raw       string              `json:"raw,omitempty"`
	Signed    string              `json:"signed,omitempty"`
	Signature string              `json:"signature,omitempty"`
	Issuer    string              `json:"issuer,omitempty"`
	Audience  string              `json:"audience,omitempty"`
	Principal *AdminPrincipalView `json:"principal,omitempty"`
}

// ParseAdminSessionToken structurally parses and validates either a 4-part v1 HMAC cookie or a 3-part HS256 session JWT.
// Callers MUST still verify the cryptographic signature before trusting Principal.
func ParseAdminSessionToken(raw string, nowMs int64, secretLen int) AdminSessionParse {
	if raw == "" || secretLen <= 0 {
		return AdminSessionParse{Kind: "invalid"}
	}
	parts := strings.Split(raw, ".")
	switch len(parts) {
	case 4:
		expiresAt, err := strconv.ParseInt(parts[1], 10, 64)
		if parts[0] != "v1" || err != nil || expiresAt <= nowMs || len(parts[2]) < 16 || parts[3] == "" {
			return AdminSessionParse{Kind: "invalid"}
		}
		return AdminSessionParse{
			Kind:      "v1_hmac",
			Raw:       raw,
			Signed:    "v1." + parts[1] + "." + parts[2],
			Signature: parts[3],
			Principal: &AdminPrincipalView{
				OK:         true,
				UserID:     TokenOwner,
				Role:       "owner",
				AuthMethod: "owner_token",
				CSRF:       parts[2],
				ExpiresAt:  expiresAt,
			},
		}
	case 3:
		if secretLen < minGitHubSecretLength || parts[2] == "" {
			return AdminSessionParse{Kind: "invalid"}
		}
		hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
		if err != nil {
			return AdminSessionParse{Kind: "invalid"}
		}
		var hdr struct {
			Alg string `json:"alg"`
		}
		if json.Unmarshal(hdrBytes, &hdr) != nil || hdr.Alg != "HS256" {
			return AdminSessionParse{Kind: "invalid"}
		}
		payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return AdminSessionParse{Kind: "invalid"}
		}
		var p map[string]json.RawMessage
		if json.Unmarshal(payloadBytes, &p) != nil {
			return AdminSessionParse{Kind: "invalid"}
		}
		iss, ok := jsonText(p["iss"])
		if !ok || iss != SessionJWTIssuer {
			return AdminSessionParse{Kind: "invalid"}
		}
		if !matchesJWTAudience(p["aud"], SessionJWTAudience) {
			return AdminSessionParse{Kind: "invalid"}
		}
		sub, _ := jsonText(p["sub"])
		sub = strings.TrimSpace(sub)
		jti, _ := jsonText(p["jti"])
		jti = strings.TrimSpace(jti)
		csrf, _ := jsonText(p["csrf"])
		csrf = strings.TrimSpace(csrf)
		role, _ := jsonText(p["role"])
		if sub == "" || jti == "" || len(csrf) < 16 || (role != "owner" && role != "member") {
			return AdminSessionParse{Kind: "invalid"}
		}
		epoch := 1
		if rawEp, hasEp := p["ep"]; hasEp && string(rawEp) != "null" {
			var epNum float64
			if json.Unmarshal(rawEp, &epNum) != nil || math.IsNaN(epNum) || math.IsInf(epNum, 0) || math.Trunc(epNum) != epNum || epNum < -9007199254740991 || epNum > math.MaxInt32 {
				return AdminSessionParse{Kind: "invalid"}
			}
			epoch = max(int(epNum), 1)
		}
		var expSec float64
		if rawExp, hasExp := p["exp"]; !hasExp || json.Unmarshal(rawExp, &expSec) != nil || math.IsNaN(expSec) || math.IsInf(expSec, 0) || expSec > 8.64e12 || expSec*1000 <= float64(nowMs) {
			return AdminSessionParse{Kind: "invalid"}
		}
		authRaw, _ := jsonText(p["auth"])
		authMethod := "github"
		if authRaw == "owner_token" {
			authMethod = "owner_token"
		}
		login, _ := jsonText(p["login"])
		avatar, _ := jsonText(p["avatar"])
		return AdminSessionParse{
			Kind:     "jwt",
			Raw:      raw,
			Issuer:   SessionJWTIssuer,
			Audience: SessionJWTAudience,
			Principal: &AdminPrincipalView{
				OK:          true,
				UserID:      sub,
				Role:        role,
				AuthMethod:  authMethod,
				Epoch:       epoch,
				JTI:         jti,
				CSRF:        csrf,
				GitHubLogin: login,
				AvatarURL:   avatar,
				ExpiresAt:   int64(expSec * 1000),
			},
		}
	default:
		return AdminSessionParse{Kind: "invalid"}
	}
}

func matchesJWTAudience(raw json.RawMessage, want string) bool {
	if len(raw) == 0 {
		return false
	}
	if s, ok := jsonText(raw); ok {
		return s == want
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return slices.Contains(list, want)
	}
	return false
}
