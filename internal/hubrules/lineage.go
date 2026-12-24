package hubrules

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	lineageToken = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^efr_(grant_[A-Za-z0-9_-]{8,40})\.([0-9]{1,12})\.([A-Za-z0-9_-]{16,64})\.([A-Za-z0-9_-]{22})$`)
	})
	signedGrantID = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^grant_[A-Za-z0-9_-]{8,40}$`)
	})
)

// ValidSignedGrantID reports whether id matches the signed lineage grant identifier format.
func ValidSignedGrantID(id string) bool {
	return signedGrantID().MatchString(id)
}

// RefreshMint holds the exact signed input, token prefix, and HMAC slice length for minting a refresh token.
type RefreshMint struct {
	Signed string `json:"signed"`
	Prefix string `json:"prefix"`
	SigLen int    `json:"sigLen"`
}

// FormatRefreshMint builds the lineage-bearing refresh token layout for signing.
func FormatRefreshMint(grantID string, generation int64, clientID, random string) RefreshMint {
	gen := strconv.FormatInt(generation, 10)
	return RefreshMint{
		Signed: grantID + "." + gen + "." + clientID + "." + random,
		Prefix: "efr_" + grantID + "." + gen + "." + random + ".",
		SigLen: 22,
	}
}

// ActiveRefreshHint is the pre-rotation lookup hint for an unused refresh token.
type ActiveRefreshHint struct {
	GrantID         string `json:"grantId"`
	RotationCounter int64  `json:"rotationCounter"`
	ClientID        string `json:"clientId"`
	UserID          string `json:"userId"`
	Limited         bool   `json:"limited"`
	GraceHit        bool   `json:"graceHit,omitempty"`
}

// RefreshRotationPlanInput describes a refresh_token request and any active hint row.
type RefreshRotationPlanInput struct {
	Presented     string             `json:"presented"`
	ClientID      string             `json:"clientId"`
	Active        *ActiveRefreshHint `json:"active,omitempty"`
	RandomGrant   string             `json:"randomGrant"`
	RandomRefresh string             `json:"randomRefresh"`
	NowMs         int64              `json:"now"`
}

// RefreshRotationPlan is the pre-rotation decision, next token minting layout, and fallback lineage parse.
type RefreshRotationPlan struct {
	ClientID                string       `json:"clientId,omitempty"`
	Refusal                 *OAuthError  `json:"refusal,omitempty"`
	CheckLiveUser           bool         `json:"checkLiveUser,omitempty"`
	NextGrantID             string       `json:"nextGrantId,omitempty"`
	NextGeneration          int64        `json:"nextGeneration,omitempty"`
	Mint                    *RefreshMint `json:"mint,omitempty"`
	AccessExpiresAt         int64        `json:"accessExpiresAt,omitempty"`
	RefreshExpiresAt        int64        `json:"refreshExpiresAt,omitempty"`
	ExpectedRotationCounter *int64       `json:"expectedRotationCounter,omitempty"`
	UpgradeLegacyGrantID    string       `json:"upgradeLegacyGrantId,omitempty"`
	Lineage                 *Lineage     `json:"lineage,omitempty"`
}

// PlanRefreshRotation validates a refresh_token request and computes its next grant/generation/mint plan.
func PlanRefreshRotation(in RefreshRotationPlanInput) RefreshRotationPlan {
	clientID := strings.TrimSpace(in.ClientID)
	if in.Presented == "" || clientID == "" {
		return RefreshRotationPlan{ClientID: clientID, Refusal: OAuthRefused("missing_refresh_token")}
	}
	checkLive := in.Active != nil && in.Active.UserID != TokenOwner && in.Active.ClientID == clientID && !in.Active.Limited
	keepsName := in.Active != nil && ValidSignedGrantID(in.Active.GrantID)
	nextGrantID := "grant_" + in.RandomGrant
	var nextGen int64 = 1
	if keepsName {
		nextGrantID = in.Active.GrantID
		nextGen = in.Active.RotationCounter + 1
	}
	mint := FormatRefreshMint(nextGrantID, nextGen, clientID, in.RandomRefresh)
	plan := RefreshRotationPlan{
		ClientID:         clientID,
		CheckLiveUser:    checkLive,
		NextGrantID:      nextGrantID,
		NextGeneration:   nextGen,
		Mint:             &mint,
		AccessExpiresAt:  in.NowMs + AccessTokenTTLMs,
		RefreshExpiresAt: in.NowMs + RefreshTokenTTLMs,
	}
	if in.Active != nil {
		counter := in.Active.RotationCounter
		plan.ExpectedRotationCounter = &counter
		if !keepsName {
			plan.UpgradeLegacyGrantID = nextGrantID
		}
	} else {
		lin := ReadLineage(in.Presented, clientID)
		plan.Lineage = &lin
	}
	return plan
}

// Lineage is what a refresh token of the Worker says about itself: its grant and how often that grant was refreshed.
// Nothing of it counts before the signature is checked over Signed.
type Lineage struct {
	// Signed is empty for the older tokens that are one random text.
	Signed     string `json:"signed,omitempty"`
	GrantID    string `json:"grantId,omitempty"`
	Generation int64  `json:"generation"`
	Signature  string `json:"signature,omitempty"`
}

// ReadLineage takes a refresh token apart. The client is part of the signed text, so that a stolen token does not work
// for another client.
func ReadLineage(token, clientID string) Lineage {
	m := lineageToken().FindStringSubmatch(token)
	if m == nil {
		return Lineage{}
	}
	generation, _ := strconv.ParseInt(m[2], 10, 64)
	return Lineage{Signed: m[1] + "." + m[2] + "." + clientID + "." + m[3], GrantID: m[1], Generation: generation, Signature: m[4]}
}
