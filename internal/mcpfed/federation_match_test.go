package mcpfed

import "testing"

func TestSelectScrapeMCPCandidateOwnershipPrecedence(t *testing.T) {
	readOnly := true
	makeRow := func(id, slug, userID string, auto bool) StoredMCPServerRow {
		return StoredMCPServerRow{
			ID:              id,
			Slug:            slug,
			UserID:          userID,
			Enabled:         true,
			AutoRouteScrape: auto,
			Domains:         []string{"docs.example.com"},
			CachedTools: []CachedMCPToolSchema{
				{
					Name:         "fetch_doc",
					Description:  "Fetch documentation page",
					ReadOnlyHint: &readOnly,
					InputSchema: OrderedObject{
						{Key: "type", Value: "object"},
						{Key: "properties", Value: OrderedObject{
							{Key: "url", Value: OrderedObject{{Key: "type", Value: "string"}}},
						}},
					},
				},
			},
		}
	}

	shared := makeRow("srv-shared", "aaa-shared", "other-user", true)
	owned := makeRow("srv-owned", "zzz-owned", "caller-user", true)

	// Without explicit naming, preferMCP must not select another user's server.
	planOnlyShared := SelectScrapeMCPCandidate(
		[]StoredMCPServerRow{shared},
		"https://docs.example.com/guide",
		"",
		true,
		false,
		nil,
		nil,
		"hub.example.com",
		"caller-user",
	)
	if planOnlyShared.Matched {
		t.Fatalf("expected un-named other-user server not to match, got %q", planOnlyShared.ServerSlug)
	}

	// Explicit naming still allows selecting the shared server.
	planNamed := SelectScrapeMCPCandidate(
		[]StoredMCPServerRow{shared},
		"https://docs.example.com/guide",
		"",
		false,
		true,
		map[string]bool{"srv-shared": true},
		nil,
		"hub.example.com",
		"caller-user",
	)
	if !planNamed.Matched || planNamed.ServerSlug != "aaa-shared" {
		t.Fatalf("expected explicitly named shared server to match, got %+v", planNamed)
	}

	// When both match with equal score (and both explicitly named), caller-owned beats alphabetical shared slug.
	planTie := SelectScrapeMCPCandidate(
		[]StoredMCPServerRow{shared, owned},
		"https://docs.example.com/guide",
		"",
		false,
		true,
		map[string]bool{"srv-shared": true, "srv-owned": true},
		nil,
		"hub.example.com",
		"caller-user",
	)
	if !planTie.Matched || planTie.ServerSlug != "zzz-owned" {
		t.Fatalf("expected caller-owned server to win tie, got %+v", planTie)
	}
}
