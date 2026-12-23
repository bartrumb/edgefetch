package hubrules

import (
	"encoding/json"
	"strings"
)

// AdminRefusal is a refusal of a request to the dashboard.
type AdminRefusal struct {
	Status  int    `json:"status"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// UserChange is a change that an owner wants to make to a user.
type UserChange struct {
	UserID  string `json:"userId"`
	Role    string `json:"role,omitempty"`
	Disable bool   `json:"disable"`
	Delete  bool   `json:"delete"`
	// PromotedBy is stored with a new owner. If the founder is replaced, the owners that the old one made lose the role.
	PromotedBy string `json:"promotedBy,omitempty"`
	// ByFounder says whether the caller is the founder, the only one who may change owners.
	ByFounder bool `json:"byFounder"`
	// FounderUserID is the user of GITHUB_OWNER_ID, "" if it is not set. Nobody may change that user.
	FounderUserID string `json:"founderUserId"`
}

// ReadUserChange reads a request of the owner callerID and refuses what is wrong whoever the user is.
func (s Settings) ReadUserChange(op AdminOp, fields map[string]json.RawMessage, queryUserID, callerID string) (UserChange, *AdminRefusal) {
	c := UserChange{UserID: op.ID, Delete: op.Name == "user_delete"}
	if id := s.OwnerID(); id != "" {
		c.FounderUserID = "gh_" + id
	}
	founder := func(id string) bool { return id == TokenOwner || id != "" && id == c.FounderUserID }
	c.ByFounder = founder(callerID)
	if c.UserID == "" {
		c.UserID, _ = OptionalText(fields, "userId")
		c.UserID = strings.TrimSpace(c.UserID)
	}
	if c.UserID == "" && c.Delete {
		c.UserID = strings.TrimSpace(queryUserID)
	}
	if !c.Delete {
		c.Role, _ = OptionalText(fields, "role")
		if c.Role != "owner" && c.Role != "member" {
			c.Role = ""
		}
		c.Disable = string(fields["disabled"]) == "true"
	}
	if c.Role == "owner" {
		c.PromotedBy = TokenOwner
		if callerID == c.FounderUserID {
			c.PromotedBy = s.OwnerID()
		}
	}
	switch {
	case c.UserID == "" || !c.Delete && !c.Disable && c.Role == "":
		return c, &AdminRefusal{400, "invalid_params", ""}
	case c.UserID == callerID && c.Delete:
		return c, &AdminRefusal{400, "self_modification_forbidden", "Cannot delete your own account"}
	case c.UserID == callerID:
		return c, &AdminRefusal{400, "self_modification_forbidden", "Cannot modify your own role"}
	case founder(c.UserID):
		return c, c.failure("founder_protected")
	}
	return c, nil
}

// Check decides about the change once the user is read. After a save that the store refused, storeReason is its reason:
// the user can become an owner between the reading and the saving.
func (c UserChange) Check(u *User, storeReason string) *AdminRefusal {
	switch {
	case storeReason != "":
		return c.failure(storeReason)
	case u == nil || u.Disabled && !c.Delete:
		return c.failure("user_not_found")
	case (u.Role == "owner" || c.Role == "owner") && !c.ByFounder:
		return c.failure("owner_protected")
	}
	return nil
}

// UserChangeCompletion is the final HTTP status, audit outcome, and JSON body after saving a user change.
type UserChangeCompletion struct {
	Updated bool           `json:"updated"`
	Status  int            `json:"status"`
	Outcome string         `json:"outcome"`
	Body    map[string]any `json:"body"`
}

// Complete evaluates the saved user record after a role or disable/delete mutation.
func (c UserChange) Complete(saved *User, mutationAborted bool) UserChangeCompletion {
	if c.Delete || c.Disable {
		outcome := "disabled"
		if c.Delete {
			outcome = "deleted"
		}
		return UserChangeCompletion{
			Updated: true,
			Status:  200,
			Outcome: outcome,
			Body:    map[string]any{"ok": true, outcome: true, "userId": c.UserID},
		}
	}
	updated := saved != nil && !mutationAborted && !saved.Disabled && saved.Role == c.Role
	status, outcome := 404, "not_found"
	if updated {
		status, outcome = 200, "updated"
	}
	return UserChangeCompletion{
		Updated: updated,
		Status:  status,
		Outcome: outcome,
		Body:    map[string]any{"ok": updated, "userId": c.UserID, "role": c.Role},
	}
}

func (c UserChange) failure(reason string) *AdminRefusal {
	switch {
	case reason == "founder_protected" && c.Delete:
		return &AdminRefusal{403, reason, "Immutable founder/owner cannot be deleted"}
	case reason == "founder_protected":
		return &AdminRefusal{403, reason, "Immutable founder/owner cannot be disabled, demoted, or modified"}
	case reason == "owner_protected" && c.Delete:
		return &AdminRefusal{403, reason, "Only the immutable founder may disable or delete another owner account"}
	case reason == "owner_protected":
		return &AdminRefusal{403, reason, "Only the immutable founder may promote, disable, demote, or delete an owner account"}
	}
	return &AdminRefusal{404, "user_not_found", ""}
}
