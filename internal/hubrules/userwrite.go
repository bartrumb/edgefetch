package hubrules

import "strings"

// UserWrite is a change to a stored user. Whoever asks for it may have read the user a while ago.
type UserWrite struct {
	// Kind is one of
	//   - "org_reverify": GitHub confirmed the organization that lets the user in
	//   - "org_revoke": the user left that organization
	//   - "oauth_login_existing", "oauth_login_new": a sign-in of somebody who was, or was not, stored when it began
	//   - "founder_heal": a sign-in of the founder
	//   - "admin_disable"
	//   - "admin_role", "demote_unapproved_owner"
	//   - "": write the record as it is
	Kind string `json:"mutationKind"`
	// User is what the user should become.
	User
	// ExpectedEpoch and ExpectedRole are what the asker saw. An answer about the organization is void if they changed.
	ExpectedEpoch int    `json:"expectedSessionEpoch"`
	ExpectedRole  string `json:"expectedRole"`
	// FounderUserID is the user of GITHUB_OWNER_ID, "" if it is not set. Nobody can disable that user.
	FounderUserID string `json:"configuredFounderUserId"`
	// ByFounder says whether the founder asks: only the founder can disable another owner.
	ByFounder bool `json:"callerIsImmutableFounder"`
	// Again allows to disable a user twice, to clear away what is left of them.
	Again bool `json:"allowAlreadyDisabled"`
}

// AbortedUser is the fallback record returned when a conditional user write does not apply.
type AbortedUser struct {
	User
	MutationAborted     bool   `json:"mutationAborted"`
	DisableFailedReason string `json:"disableFailedReason,omitempty"`
}

// WrittenUser is what a change comes to.
type WrittenUser struct {
	// User is the record to store, nil if the change does not apply to the user as they are now.
	User *User `json:"user"`
	// Reason is why disabling was refused: "founder_protected", "owner_protected", "not_found" or "already_disabled".
	Reason string `json:"reason,omitempty"`
	// EndAccess is set if the user's OAuth tokens and codes go.
	EndAccess bool `json:"endAccess,omitempty"`
	// Evicted are the changed records of others who hold the login or the GitHub ID of the founder. Their access ends.
	Evicted []User `json:"evicted,omitempty"`
}

// StoreUserWrite extends WrittenUser with role-sync and aborted-fallback guidance for the SQLite user store.
type StoreUserWrite struct {
	WrittenUser
	SyncRole bool         `json:"syncRole,omitempty"`
	Aborted  *AbortedUser `json:"aborted,omitempty"`
}

// ApplyForStore runs Apply and attaches SQLite role-propagation and aborted-mutation fallback fields.
func (w UserWrite) ApplyForStore(stored *User, holders []User) StoreUserWrite {
	out := w.Apply(stored, holders)
	res := StoreUserWrite{WrittenUser: out}
	if out.User == nil {
		base := w.User
		base.Disabled = true
		if stored != nil {
			base = *stored
		}
		res.Aborted = &AbortedUser{
			User:                base,
			MutationAborted:     true,
			DisableFailedReason: out.Reason,
		}
		return res
	}
	if !out.EndAccess && (stored == nil || out.User.Role != stored.Role) {
		res.SyncRole = true
	}
	return res
}

// Apply decides about the change. stored is the user as they are now, nil if there is none, so that somebody who was
// disabled, demoted or deleted meanwhile stays so. holders are the others who hold the login or the GitHub ID of the
// founder; only "founder_heal" looks at them.
func (w UserWrite) Apply(stored *User, holders []User) WrittenUser {
	active := stored != nil && !stored.Disabled
	switch w.Kind {
	case "founder_heal":
		return w.restoreFounder(stored, holders)
	case "admin_disable":
		return w.disable(stored)
	case "oauth_login_new":
		if stored == nil {
			stored, active = &User{UserID: w.UserID, GitHubID: w.GitHubID, Role: "member", SessionEpoch: 1, CreatedAt: w.CreatedAt}, true
		}
	case "":
		return w.save(stored)
	}
	if !active {
		return WrittenUser{}
	}
	next := *stored
	next.SessionEpoch = stored.Epoch()
	switch w.Kind {
	case "org_reverify", "org_revoke":
		if stored.Epoch() != max(w.ExpectedEpoch, 1) || w.Kind == "org_reverify" && stored.Role != w.ExpectedRole {
			return WrittenUser{}
		}
		if w.Kind == "org_revoke" {
			next = next.endSessions()
			next.clearAdmission()
			break
		}
		next.AdmittedVia, next.AdmittedOrg, next.OrgVerifiedAt = "org", strings.ToLower(w.AdmittedOrg), w.OrgVerifiedAt
		if w.SealedToken != "" {
			next.SealedToken = w.SealedToken
		}
	case "oauth_login_existing", "oauth_login_new": // the role and the sessions stay
		if w.GitHubID != "" {
			next.GitHubID = w.GitHubID
		}
		next.GitHubLogin, next.AvatarURL, next.LastLoginAt = w.GitHubLogin, w.AvatarURL, w.LastLoginAt
		next.AdmittedVia, next.AdmittedOrg = w.AdmittedVia, strings.ToLower(w.AdmittedOrg)
		next.SealedToken, next.OrgVerifiedAt = w.SealedToken, w.OrgVerifiedAt
	case "admin_role", "demote_unapproved_owner":
		next = next.endSessions()
		next.Role, next.PromotedBy = "member", ""
		if w.Kind == "admin_role" && w.Role == "owner" {
			next.Role, next.PromotedBy = "owner", w.PromotedBy
		}
	default:
		return WrittenUser{}
	}
	return WrittenUser{User: &next}
}

func (u User) endSessions() User {
	u.SessionEpoch = u.Epoch() + 1
	return u
}

func (u *User) clearAdmission() {
	u.AdmittedVia, u.AdmittedOrg, u.SealedToken, u.OrgVerifiedAt = "", "", "", 0
}

// disabled is the user without any access or role.
func (u User) disabled() User {
	u = u.endSessions()
	u.clearAdmission()
	u.Role, u.PromotedBy, u.Disabled = "member", "", true
	return u
}

func (w UserWrite) disable(stored *User) WrittenUser {
	switch {
	case w.UserID == TokenOwner || w.FounderUserID != "" && w.UserID == w.FounderUserID:
		return WrittenUser{Reason: "founder_protected"}
	case stored == nil:
		return WrittenUser{Reason: "not_found"}
	case stored.Role == "owner" && !w.ByFounder:
		return WrittenUser{Reason: "owner_protected"}
	case stored.Disabled && w.Again:
		return WrittenUser{User: stored, EndAccess: true}
	case stored.Disabled:
		return WrittenUser{Reason: "already_disabled"}
	}
	next := stored.disabled()
	return WrittenUser{User: &next, EndAccess: true}
}

// restoreFounder makes the founder an owner even if somebody disabled or demoted them.
func (w UserWrite) restoreFounder(stored *User, holders []User) WrittenUser {
	next := w.User
	next.Role, next.PromotedBy, next.AdmittedVia, next.AdmittedOrg = "owner", next.GitHubID, "owner", ""
	next.Disabled, next.SessionEpoch = false, 1
	if next.PromotedBy == "" {
		next.PromotedBy = TokenOwner
	}
	if stored != nil {
		next.CreatedAt, next.SessionEpoch = stored.CreatedAt, stored.Epoch()
		if stored.Disabled {
			next.SessionEpoch++
		}
	}
	out := WrittenUser{User: &next}
	for _, holder := range holders {
		evicted := holder.disabled()
		evicted.GitHubLogin = "__evicted_" + holder.UserID
		if evicted.GitHubID == next.GitHubID {
			evicted.GitHubID = ""
		}
		out.Evicted = append(out.Evicted, evicted)
	}
	return out
}

func (w UserWrite) save(stored *User) WrittenUser {
	next := w.User
	if stored != nil {
		if stored.Disabled && !next.Disabled {
			return WrittenUser{}
		}
		next.CreatedAt = stored.CreatedAt
		if next.SessionEpoch < 1 {
			next.SessionEpoch = stored.SessionEpoch
		}
		if next.GitHubID == "" {
			next.GitHubID = stored.GitHubID
		}
		if next.PromotedBy == "" {
			next.PromotedBy = stored.PromotedBy
		}
	}
	next.SessionEpoch = next.Epoch()
	if next.Role != "owner" || next.Disabled {
		next.PromotedBy = ""
	}
	if next.Disabled {
		next.SealedToken = ""
	}
	return WrittenUser{User: &next, EndAccess: next.Disabled}
}
