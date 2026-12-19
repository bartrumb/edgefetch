package hubrules

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// OrgCheckTTLMs is how long a check of a GitHub organization counts.
const OrgCheckTTLMs = 5 * 60_000

// TokenOwner is the user ID of whoever signs in with the owner token.
const TokenOwner = "owner"

// User is a stored user of the hub.
type User struct {
	UserID       string `json:"userId"`
	GitHubID     string `json:"githubId"`
	GitHubLogin  string `json:"githubLogin"`
	Role         string `json:"role"`
	PromotedBy   string `json:"promotedByOwnerId"`
	SessionEpoch int    `json:"sessionEpoch"`
	Disabled     bool   `json:"disabled"`
	// AdmittedVia says why the user may sign in: "owner", "allowlist_id", "allowlist_login", "org" or "open".
	AdmittedVia   string `json:"admittedVia"`
	AdmittedOrg   string `json:"admittedOrg"`
	SealedToken   string `json:"encryptedGhToken"`
	OrgVerifiedAt int64  `json:"orgVerifiedAt"`
}

// Epoch counts the times that all sessions of the user were ended.
func (u User) Epoch() int { return max(u.SessionEpoch, 1) }

// IsFounder reports whether the user is the owner of the hub, by the owner token or by GITHUB_OWNER_ID.
func (s Settings) IsFounder(u User) bool {
	id := s.OwnerID()
	return u.UserID == TokenOwner || id != "" && u.GitHubID == id && u.UserID == "gh_"+id
}

// LiveRole is the role that the user has now. A stored owner keeps the role only if the present owner gave it.
func (s Settings) LiveRole(u User) string {
	if s.IsFounder(u) {
		return "owner"
	}
	id := s.OwnerID()
	if u.Role == "owner" && (id == "" || u.PromotedBy == id || u.PromotedBy == TokenOwner) {
		return "owner"
	}
	return "member"
}

// AdmittedVia says why the settings let the user in without asking GitHub, or "".
func (s Settings) AdmittedVia(u User) string {
	allowed := s.Allowlist()
	switch {
	case s.IsFounder(u):
		return "owner"
	case allowed.UserIDs[u.GitHubID]:
		return "allowlist_id"
	case allowed.Users[strings.ToLower(u.GitHubLogin)]:
		return "allowlist_login"
	case s.Mode() == "open":
		return "open"
	}
	return ""
}

// UserCheck says whether a user may still use the hub.
type UserCheck struct {
	// Status is "ok", "refused", "ask_github" if the answer depends on the organizations of the user, or "unavailable" if
	// GitHub did not answer. That refuses the request, but it must not take anything away.
	Status string `json:"status"`
	// Role is the role now, if the status is "ok" or "ask_github".
	Role   string `json:"role,omitempty"`
	Reason string `json:"reason,omitempty"`
	// EndAdmission is set if the organization no longer lets the user in, which ends all of the user's access.
	EndAdmission bool `json:"endAdmission,omitempty"`
}

// CheckUser applies the present settings to a stored user, so that a change of the settings ends access that was given
// before it. u is nil if the user is gone. sessionEpoch is the epoch in a session, 0 for an OAuth token. With always set,
// an earlier check of the organization does not count.
func (s Settings) CheckUser(u *User, sessionEpoch int, nowMs int64, always bool) UserCheck {
	refused := func(reason string) UserCheck { return UserCheck{Status: "refused", Reason: reason} }
	switch {
	case u == nil:
		return refused("user_missing")
	case u.Disabled:
		return refused("user_disabled")
	case sessionEpoch != 0 && sessionEpoch != u.Epoch():
		return refused("session_ended")
	case !s.GitHubConfigured():
		return refused("github_not_configured")
	}
	if s.AdmittedVia(*u) != "" {
		return UserCheck{Status: "ok", Role: s.LiveRole(*u)}
	}
	if u.AdmittedVia != "org" {
		return refused("not_admitted")
	}
	ended := func(reason string) UserCheck {
		return UserCheck{Status: "refused", Reason: reason, EndAdmission: true}
	}
	if !s.Allowlist().Orgs[strings.ToLower(u.AdmittedOrg)] {
		return ended("org_removed_from_allowlist")
	}
	if !always && u.OrgVerifiedAt > 0 && nowMs-u.OrgVerifiedAt <= OrgCheckTTLMs {
		return UserCheck{Status: "ok", Role: s.LiveRole(*u)}
	}
	if u.SealedToken == "" {
		return ended("missing_sealed_gh_token")
	}
	return UserCheck{Status: "ask_github", Role: s.LiveRole(*u)}
}

// maxOrgsReplyBytes is far above the 100 organizations that one page holds.
const maxOrgsReplyBytes = 256 << 10

// OrgAnswer says what a reply of GitHub about the organizations of a user means.
type OrgAnswer struct {
	// Status is "member", "not_member", or "unavailable" if GitHub did not say.
	Status string `json:"status"`
	Org    string `json:"org,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ReadOrgs finds an allowed organization in the reply to /user/orgs, the earlier one if it is still there. httpStatus is
// 0 if no reply came. An outage is not an answer: it must not end anybody's access for good. GitHub refusing the token
// (401) is one, because the user or GitHub withdrew it and it will never work again.
func (s Settings) ReadOrgs(httpStatus int, body, earlier string) OrgAnswer {
	switch {
	case httpStatus == 0:
		return OrgAnswer{Status: "unavailable", Reason: "github_orgs_fetch_failed"}
	case httpStatus == 401:
		return OrgAnswer{Status: "not_member", Reason: "github_orgs_http_401"}
	case httpStatus != 200:
		return OrgAnswer{Status: "unavailable", Reason: "github_orgs_http_" + strconv.Itoa(httpStatus)}
	case len(body) > maxOrgsReplyBytes:
		return OrgAnswer{Status: "unavailable", Reason: "github_orgs_payload_too_large"}
	}
	var orgs []struct {
		Login any `json:"login"`
	}
	if json.Unmarshal([]byte(body), &orgs) != nil || orgs == nil {
		return OrgAnswer{Status: "unavailable", Reason: "github_orgs_unreadable"}
	}
	allowed, found := s.Allowlist().Orgs, ""
	for _, org := range orgs {
		login, _ := org.Login.(string)
		login = strings.ToLower(strings.TrimSpace(login))
		if allowed[login] && (found == "" || login == strings.ToLower(earlier)) {
			found = login
		}
	}
	if found == "" {
		return OrgAnswer{Status: "not_member", Reason: "org_membership_revoked"}
	}
	return OrgAnswer{Status: "member", Org: found}
}

// WithOrgs completes a check that asked for GitHub.
func (c UserCheck) WithOrgs(answer OrgAnswer) UserCheck {
	switch answer.Status {
	case "member":
		return UserCheck{Status: "ok", Role: c.Role}
	case "not_member":
		return UserCheck{Status: "refused", Reason: answer.Reason, EndAdmission: true}
	}
	return UserCheck{Status: "unavailable", Reason: answer.Reason}
}

const maxProfileReplyBytes = 128 << 10

// GitHubProfile is who GitHub says the person is.
type GitHubProfile struct {
	ID        string `json:"id"`
	Login     string `json:"login"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	UserID    string `json:"userId"`
}

// SignInRefusal ends a sign-in with a page. Event, Summary and Details are for the activity log, if Event is set.
type SignInRefusal struct {
	Status  int               `json:"status"`
	Outcome string            `json:"outcome"`
	Title   string            `json:"title"`
	Message string            `json:"message"`
	Event   string            `json:"event,omitempty"`
	Summary string            `json:"summary,omitempty"`
	Details map[string]string `json:"details,omitempty"`
}

// ReadProfile reads the reply to /user. httpStatus is 0 if no reply came.
func ReadProfile(httpStatus int, body string) (GitHubProfile, *SignInRefusal) {
	failed := func(outcome, title, message string) (GitHubProfile, *SignInRefusal) {
		return GitHubProfile{}, &SignInRefusal{Status: 502, Outcome: outcome, Title: title, Message: message}
	}
	var reply struct {
		ID     json.RawMessage `json:"id"`
		Login  any             `json:"login"`
		Avatar any             `json:"avatar_url"`
	}
	switch {
	case httpStatus != 0 && httpStatus != 200:
		return failed("github_user_error", "GitHub Profile Error", fmt.Sprintf("GitHub /user API returned HTTP %d.", httpStatus))
	case len(body) > maxProfileReplyBytes:
		return failed("github_user_error", "GitHub Profile Error", "GitHub /user payload exceeded size limit.")
	case httpStatus == 0 || json.Unmarshal([]byte(body), &reply) != nil:
		return failed("github_user_error", "GitHub Profile Fetch Failed", "Unable to verify GitHub account profile.")
	}
	id, err := strconv.ParseInt(string(reply.ID), 10, 64)
	login, _ := reply.Login.(string)
	login = strings.TrimSpace(login)
	if err != nil || id <= 0 || !gitHubLogin().MatchString(login) {
		return failed("github_user_invalid", "Invalid GitHub Profile", "GitHub profile response did not contain a valid numeric id and login.")
	}
	p := GitHubProfile{ID: strconv.FormatInt(id, 10), Login: login}
	p.UserID = "gh_" + p.ID
	if avatar, _ := reply.Avatar.(string); strings.HasPrefix(avatar, "https://") {
		p.AvatarURL = cutText(strings.TrimSpace(avatar), 512)
	}
	return p, nil
}

// SignInCheck says whether a person may sign in.
type SignInCheck struct {
	AdmittedVia string         `json:"admittedVia,omitempty"`
	Refusal     *SignInRefusal `json:"refusal,omitempty"`
	// AskOrgs asks for a second call with the organization of the person that the settings allow.
	AskOrgs bool `json:"askOrgs,omitempty"`
	// Evict are the users who hold the login of the owner. Their access ends.
	Evict []string `json:"evict,omitempty"`
	// Demote are stored owners whom nothing in the settings allows now. They become members.
	Demote []string `json:"demote,omitempty"`
}

// CheckSignIn decides whether the person may sign in. users are all users of the hub. orgsAsked is set on the second
// call, after the organizations were read and none was allowed. The role of an owner alone is no reason to let one in.
func (s Settings) CheckSignIn(p GitHubProfile, users []User, orgsAsked bool) SignInCheck {
	check := s.admit(p, users, orgsAsked)
	for _, u := range users {
		if u.UserID != TokenOwner && u.Role == "owner" && !u.Disabled && s.AdmittedVia(u) == "" && !(u.AdmittedVia == "org" && s.Allowlist().Orgs[strings.ToLower(u.AdmittedOrg)]) {
			check.Demote = append(check.Demote, u.UserID)
		}
	}
	return check
}

func (s Settings) admit(p GitHubProfile, users []User, orgsAsked bool) SignInCheck {
	login, person := strings.ToLower(p.Login), User{UserID: p.UserID, GitHubID: p.ID, GitHubLogin: p.Login}
	var holder *User
	var evict []string
	for i, u := range users {
		if u.UserID == p.UserID {
			person.Disabled = u.Disabled
		} else if strings.ToLower(u.GitHubLogin) == login {
			evict = append(evict, u.UserID)
			if !u.Disabled && holder == nil {
				holder = &users[i]
			}
		}
	}
	if s.IsFounder(person) {
		return SignInCheck{AdmittedVia: "owner", Evict: evict}
	}
	refuse := func(r SignInRefusal) SignInCheck {
		r.Status = 403
		return SignInCheck{Refusal: &r}
	}
	if person.Disabled {
		return refuse(SignInRefusal{
			Outcome: "account_disabled", Title: "Account Removed",
			Message: fmt.Sprintf("GitHub account @%s has been disabled or removed from this Hub.", p.Login),
			Event:   "github_disabled_user_denied",
			Summary: fmt.Sprintf("Blocked sign-in for removed/disabled GitHub user @%s (%s)", p.Login, p.UserID),
		})
	}
	// GitHub gives a login that someone left to the next person who asks for it. The numeric ID tells them apart.
	if holder != nil {
		return refuse(SignInRefusal{
			Outcome: "login_collision", Title: "Account Handle Conflict",
			Message: fmt.Sprintf("GitHub login @%s is already bound to a different immutable GitHub numeric ID on this Hub.", p.Login),
			Event:   "github_login_collision_blocked",
			Summary: fmt.Sprintf("Blocked recycled GitHub handle @%s (%s) colliding with existing %s", p.Login, p.UserID, holder.UserID),
			Details: map[string]string{"existingUserId": holder.UserID},
		})
	}
	if login == strings.ToLower(strings.TrimSpace(s.GitHubOwnerLogin)) {
		return refuse(SignInRefusal{
			Outcome: "owner_id_mismatch", Title: "Owner Identity Mismatch",
			Message: "This GitHub handle does not match the Hub’s configured immutable numeric GITHUB_OWNER_ID.",
			Event:   "github_owner_impersonation_blocked",
			Summary: fmt.Sprintf("Blocked GitHub login @%s (%s) from claiming owner handle configured for gh_%s", p.Login, p.UserID, s.OwnerID()),
			Details: map[string]string{"configuredOwnerGithubId": s.OwnerID()},
		})
	}
	via := s.AdmittedVia(person)
	if (via == "" || via == "open") && !orgsAsked && len(s.Allowlist().Orgs) > 0 {
		return SignInCheck{AskOrgs: true}
	}
	if via != "" {
		return SignInCheck{AdmittedVia: via}
	}
	return refuse(SignInRefusal{
		Outcome: "signup_denied", Title: "Account Not Authorized",
		Message: fmt.Sprintf("GitHub account @%s is not authorized on this Hub (SIGNUP_MODE=%s). Ask the Hub owner to add your login to GITHUB_ALLOWED_USERS.", p.Login, s.Mode()),
		Event:   "github_signup_denied",
		Summary: fmt.Sprintf("Denied GitHub sign-in for @%s (%s) under SIGNUP_MODE=%s", p.Login, p.UserID, s.Mode()),
		Details: map[string]string{"signupMode": s.Mode()},
	})
}

// SignedInUser is what a sign-in changes in the stored user.
type SignedInUser struct {
	Role       string `json:"role"`
	PromotedBy string `json:"promotedByOwnerId,omitempty"`
	Epoch      int    `json:"sessionEpoch"`
	// Refusal is set if the user was disabled or deleted while GitHub was asked.
	Refusal *SignInRefusal `json:"refusal,omitempty"`
}

// CompleteSignIn decides the role of a person who was let in. latest is the stored user, read after GitHub answered, and
// nil if there is none; existed tells whether there was one when the sign-in began.
func (s Settings) CompleteSignIn(p GitHubProfile, latest *User, existed bool) SignedInUser {
	founder := s.IsFounder(User{UserID: p.UserID, GitHubID: p.ID})
	if !founder && (latest == nil && existed || latest != nil && latest.Disabled) {
		return SignedInUser{Refusal: &SignInRefusal{
			Status: 403, Outcome: "account_disabled", Title: "Account Disabled",
			Message: fmt.Sprintf("GitHub account @%s has been disabled or removed from this Hub.", p.Login),
		}}
	}
	if latest == nil {
		latest = &User{UserID: p.UserID, GitHubID: p.ID}
	}
	out := SignedInUser{Role: "member", Epoch: latest.Epoch()}
	if latest.Disabled {
		out.Epoch++
	}
	if founder {
		out.Role, out.PromotedBy = "owner", p.ID
	} else if s.LiveRole(*latest) == "owner" {
		out.Role, out.PromotedBy = "owner", latest.PromotedBy
	}
	return out
}
