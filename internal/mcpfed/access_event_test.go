package mcpfed

import (
	"reflect"
	"strings"
	"testing"
)

func TestAccessChangeEvent(t *testing.T) {
	text := func(s string) *string { return &s }
	for _, c := range []struct {
		change  AccessChange
		summary string
		details map[string]string
	}{
		{
			AccessChange{Action: "rule_set", ActorUserID: "gh_1", Subject: "*", Resource: text("tool:agent"), Effect: text("deny")},
			"Set policy deny tool:agent for *",
			map[string]string{"actor": "gh_1", "subject": "*", "resource": "tool:agent", "effect": "deny"},
		},
		{
			AccessChange{Action: "rule_delete", ActorUserID: "gh_1", Subject: "gh_2", Resource: text("route:/v1/*")},
			"Removed policy route:/v1/* for gh_2",
			map[string]string{"actor": "gh_1", "subject": "gh_2", "resource": "route:/v1/*"},
		},
		{
			AccessChange{Action: "share_delete", ActorUserID: "gh_1", Subject: "gh_2", OwnerUserID: text("gh_1"), Slug: text("notes")},
			"Removed share gh_1/notes with gh_2",
			map[string]string{"actor": "gh_1", "subject": "gh_2", "ownerUserId": "gh_1", "slug": "notes"},
		},
		{ // markup, line breaks and long values from a request do not reach the log
			AccessChange{Action: "share_set", ActorUserID: "gh_1", Subject: "gh_2\n<script>", OwnerUserID: text("gh 1é"), Slug: text(strings.Repeat("s", 60))},
			"Set share gh1/" + strings.Repeat("s", 48) + " with gh_2script",
			map[string]string{"actor": "gh_1", "subject": "gh_2script", "ownerUserId": "gh1", "slug": strings.Repeat("s", 48)},
		},
	} {
		got := c.change.Event()
		if got.Summary != c.summary || !reflect.DeepEqual(got.Details, c.details) || got.Event != "access_"+c.change.Action {
			t.Errorf("got %+v", got)
		}
	}
}
