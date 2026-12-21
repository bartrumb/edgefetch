package hubrules

// Quota limits how much of the OAuth storage one user can fill, so that strangers on an open hub cannot lock out others.
type Quota struct {
	// Tier is "owner", "allowlist" or "open".
	Tier string `json:"tier"`
	// Grants, Tokens and Codes are for this user, the others for the whole hub when this user asks.
	Grants       int `json:"grants"`
	Tokens       int `json:"tokens"`
	Codes        int `json:"codes"`
	GlobalTokens int `json:"globalTokens"`
	GlobalCodes  int `json:"globalCodes"`
}

// Each grant has at most three tokens: access, refresh and the used refresh token before it.
const (
	tokensPerGrant     = 3
	maxGrants          = 64
	maxOpenGrants      = 4
	maxCodes           = 32
	maxOpenCodes       = 4
	maxGlobalTokens    = 65_536
	maxGlobalCodes     = 16_384
	reservedForOwner   = maxGrants * tokensPerGrant * 4
	reservedFromOpen   = maxGlobalTokens / 5
	maxGlobalOpenCodes = maxGlobalCodes * 4 / 5
)

// QuotaFor returns the limits of a user. u is nil if there is no such active user.
func (s Settings) QuotaFor(userID string, u *User) Quota {
	switch s.quotaTier(userID, u) {
	case "owner":
		return Quota{"owner", maxGrants, maxGrants * tokensPerGrant, maxCodes, maxGlobalTokens, maxGlobalCodes}
	case "open":
		return Quota{"open", maxOpenGrants, maxOpenGrants * tokensPerGrant, maxOpenCodes, maxGlobalTokens - reservedFromOpen, maxGlobalOpenCodes}
	}
	return Quota{"allowlist", maxGrants, maxGrants * tokensPerGrant, maxCodes, maxGlobalTokens - reservedForOwner, maxGlobalCodes}
}

func (s Settings) quotaTier(userID string, u *User) string {
	if id := s.OwnerID(); userID == TokenOwner || id != "" && userID == "gh_"+id {
		return "owner"
	}
	if u != nil && (u.Role == "owner" || u.AdmittedVia == "owner") {
		return "owner"
	}
	if u != nil {
		switch u.AdmittedVia {
		case "allowlist_id", "allowlist_login", "org":
			return "allowlist"
		}
		if via := s.AdmittedVia(*u); via == "allowlist_id" || via == "allowlist_login" {
			return "allowlist"
		}
	}
	if s.Mode() == "open" || u != nil && u.AdmittedVia == "open" {
		return "open"
	}
	return "allowlist"
}
