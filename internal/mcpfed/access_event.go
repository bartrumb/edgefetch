package mcpfed

import "strings"

// AccessChange is a change of a policy rule or of a share. Fields that the change does not have are nil.
type AccessChange struct {
	Action      string  `json:"action"` // rule_set, rule_delete, share_set or share_delete
	ActorUserID string  `json:"actorUserId"`
	Subject     string  `json:"subject"`
	Resource    *string `json:"resource"`
	Effect      *string `json:"effect"`
	OwnerUserID *string `json:"ownerUserId"`
	Slug        *string `json:"slug"`
}

// AccessEvent is an entry for the activity log.
type AccessEvent struct {
	Level    string            `json:"level"`
	Category string            `json:"category"`
	Event    string            `json:"event"`
	Summary  string            `json:"summary"`
	Details  map[string]string `json:"details"`
}

// Event words the change for the activity log. The values come from a request, so only harmless characters stay.
func (c AccessChange) Event() AccessEvent {
	details := map[string]string{"actor": cleanLogToken(c.ActorUserID, 128), "subject": cleanLogToken(c.Subject, 128)}
	add := func(name string, value *string, limit int) {
		if value != nil {
			details[name] = cleanLogToken(*value, limit)
		}
	}
	add("resource", c.Resource, 300)
	add("ownerUserId", c.OwnerUserID, 128)
	add("slug", c.Slug, 48)
	if c.Effect != nil {
		details["effect"] = "allow"
		if *c.Effect == "deny" {
			details["effect"] = "deny"
		}
	}
	what := "share " + details["ownerUserId"] + "/" + details["slug"] + " with " + details["subject"]
	if strings.HasPrefix(c.Action, "rule_") {
		what = strings.Join(strings.Fields("policy "+details["effect"]+" "+details["resource"]+" for "+details["subject"]), " ")
	}
	verb := "Set "
	if strings.HasSuffix(c.Action, "_delete") {
		verb = "Removed "
	}
	return AccessEvent{Level: "info", Category: "admin", Event: "access_" + c.Action, Summary: verb + what, Details: details}
}

func cleanLogToken(raw string, limit int) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.:@/*-", r) {
			return r
		}
		return -1
	}, raw)
	return clean[:min(len(clean), limit)]
}
