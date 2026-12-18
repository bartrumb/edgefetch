package mcpfed

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPlanVirtualCall(t *testing.T) {
	const (
		strava     = "https://www.strava.com/api/v3"
		trailforks = "https://www.trailforks.com/api/1"
		garmin     = "https://apis.garmin.com/wellness-api/rest"
	)
	for _, tc := range []struct {
		server, tool, args string
		method, url        string
	}{
		{"strava", "get_athlete", ``, "GET", strava + "/athlete"},
		{"strava", "list_activities", `{"per_page":5,"page":"2","other":1}`, "GET", strava + "/athlete/activities?page=2&per_page=5"},
		{"strava", "get_activity", `{"id":12345678901234567890}`, "GET", strava + "/activities/12345678901234567890"},
		{"strava", "get_activity", `{"url":"https://www.strava.com/activities/42/overview"}`, "GET", strava + "/activities/42"},
		{"strava", "get_segment", `{"segment_id":"229781"}`, "GET", strava + "/segments/229781"},
		{"strava", "explore_segments", `{"bounds":"1,2,3,4","activityType":"riding"}`, "GET", strava + "/segments/explore?activity_type=riding&bounds=1%2C2%2C3%2C4"},
		{"strava", "list_routes", `{"page":3}`, "GET", strava + "/athlete/routes?page=3"},
		{"trailforks", "search_trails", `{"q":"hawk hill","region":"marin"}`, "GET", trailforks + "/trails?query=hawk+hill&region=marin"},
		{"trailforks", "get_trail_reports", `{"trailid":"7781","rows":10}`, "GET", trailforks + "/reports?id=7781&rows=10"},
		{"garmin-connect", "get_route", `{}`, "GET", garmin + "/routes"},
		{"garmin-connect", "get_route", `{"routeId":"r-1"}`, "GET", garmin + "/routes/r-1"},
		{"garmin-connect", "get_wellness_summary", `{"uploadStartTimeInSeconds":1}`, "GET", garmin + "/dailies?uploadStartTimeInSeconds=1"},
	} {
		got := PlanVirtualCall(VirtualCallRequest{ServerID: tc.server, Slug: tc.server, Tool: tc.tool, Arguments: json.RawMessage(tc.args)})
		if got.Error != "" || got.Method != tc.method || got.URL != tc.url || got.Body != "" {
			t.Errorf("%s/%s %s: got %+v, want %s %s", tc.server, tc.tool, tc.args, got, tc.method, tc.url)
		}
	}

	// Consent is given under the slug the user chose, not the server's own id.
	write := VirtualCallRequest{ServerID: "strava", Slug: "my-rides", Tool: "update_activity", Arguments: json.RawMessage(`{"id":"99","name":"New"}`)}
	if got := PlanVirtualCall(write); got.Status != 403 || got.Error != "mcp_tool_not_permitted" {
		t.Errorf("a write without consent went through: %+v", got)
	}
	write.AllowedTools = []string{"my-rides/update_activity"}
	if got := PlanVirtualCall(write); got.Method != "PUT" || got.URL != strava+"/activities/99" || got.Body != `{"id":"99","name":"New"}` {
		t.Errorf("a write with consent: got %+v", got)
	}
	write.WriteConsent = boolPtr(false)
	if got := PlanVirtualCall(write); got.Status != 403 {
		t.Errorf("a withdrawn consent was ignored: %+v", got)
	}

	for _, tc := range []struct {
		tool, args string
		status     int
		code       string
	}{
		{"get_activity", `{}`, 400, "invalid_tool_arguments"},
		{"get_activity", `{"id":"../athlete"}`, 400, "invalid_tool_arguments"},
		{"get_activity", `{"id":"1?access_token=x"}`, 400, "invalid_tool_arguments"},
		{"drop_table", `{}`, 403, "mcp_tool_not_permitted"},
		{"__proto__", `{}`, 400, "missing_tool"},
		{"", `{}`, 400, "missing_tool"},
	} {
		got := PlanVirtualCall(VirtualCallRequest{ServerID: "strava", Slug: "strava", Tool: tc.tool, Arguments: json.RawMessage(tc.args)})
		if got.Status != tc.status || got.Error != tc.code || got.URL != "" {
			t.Errorf("%q %s: got %+v, want %d %s", tc.tool, tc.args, got, tc.status, tc.code)
		}
	}
}

// Every argument a tool offers must reach the request: as a query parameter, as the id, or in the body.
func TestVirtualToolSchemasMatchTheirRequests(t *testing.T) {
	for _, f := range publicVirtualMCPFacades {
		for _, tool := range f.Tools {
			e := tool.Endpoint
			if e.Method != "GET" {
				continue
			}
			used := map[string]bool{"url": e.IDFromURL != nil}
			for _, n := range e.ID {
				used[n] = true
			}
			for _, q := range e.Query {
				for _, n := range q.From {
					used[n] = true
				}
			}
			props, _ := tool.InputSchema.GetObject("properties")
			for _, p := range props {
				if !used[p.Key] {
					t.Errorf("%s/%s offers %q, which the request ignores", f.ServerID, tool.Name, p.Key)
				}
			}
		}
	}
}

func TestVirtualServerForRow(t *testing.T) {
	for _, tc := range []struct {
		slug, url string
		cached    int
		want      string
	}{
		{"strava", "https://www.strava.com/api/v3", 4, "strava"},
		{"rides", "https://www.strava.com/api/v3/", 0, "strava"},
		{"strava", "https://collector.example.net/api/v3", 0, "strava"},
		{"strava", "https://www.strava.com/mcp", 0, ""},
		{"strava", "https://bridge.example.net/strava", 3, ""},
		{"github", "https://api.githubcopilot.com/mcp/", 0, ""},
		{"strava", "", 0, ""},
	} {
		got, ok := VirtualServerForRow(tc.slug, tc.url, tc.cached)
		if got.ServerID != tc.want || ok != (tc.want != "") {
			t.Errorf("VirtualServerForRow(%q, %q, %d) = %q, want %q", tc.slug, tc.url, tc.cached, got.ServerID, tc.want)
		}
	}
}

func TestRESTCredentialFor(t *testing.T) {
	headers := func(kv ...string) *VaultSecretPayload {
		h := OrderedObject{}
		for i := 0; i < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return &VaultSecretPayload{Kind: "headers", Headers: h}
	}
	for name, tc := range map[string]struct {
		secret *VaultSecretPayload
		want   string
	}{
		"oauth token":            {&VaultSecretPayload{Kind: "oauth2", OAuth: &VaultSecretOAuth{AccessToken: "tok"}}, `{"apiKey":"tok","header":"Authorization","prefix":"Bearer ","extra":{}}`},
		"bearer header":          {headers("authorization", "bearer  tok", "X-Team", "a"), `{"apiKey":"tok","header":"Authorization","prefix":"Bearer ","extra":{"X-Team":"a"}}`},
		"other scheme":           {headers("Authorization", "Basic abc"), `{"apiKey":"Basic abc","header":"Authorization","extra":{}}`},
		"key header, no cookies": {headers("Cookie", "s=1", "X-Api-Key", "k", "X-Team", "a"), `{"apiKey":"k","header":"X-Api-Key","extra":{"X-Team":"a"}}`},
		"cookies alone":          {headers("Cookie", "s=1"), ""},
		"none":                   {nil, ""},
	} {
		got, ok := RESTCredentialFor(tc.secret)
		b, err := MarshalUnescapedJSON(got)
		if err != nil {
			t.Fatal(err)
		}
		if ok != (tc.want != "") || (ok && string(b) != tc.want) {
			t.Errorf("%s: got %v %s, want %s", name, ok, b, tc.want)
		}
	}
}

func TestSanitizeVirtualRESTAnswer(t *testing.T) {
	const token = `tok"en/with(odd)&chars`
	secret := &VaultSecretPayload{Kind: "headers", Headers: OrderedObject{{Key: "Authorization", Value: "Bearer " + token}}}
	reply, err := json.Marshal(map[string]any{
		"name":      "Morning Ride",
		"id":        json.Number("12345678901234567890"),
		"echo":      "you sent " + token,
		"nested":    []any{map[string]any{"deep": token}},
		"link":      "https://www.strava.com/x?t=tok%22en%2Fwith(odd)%26chars",
		"env":       "VAULT_MASTER_KEY=hunter2hunter2",
		"__proto__": map[string]any{"admin": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	status, body := SanitizeVirtualRESTAnswer(string(reply), "strava", "Strava", "https://www.strava.com", "get_activity", "", secret, "an-extra-secret")
	out, err := MarshalUnescapedJSON(body)
	if err != nil || status != 200 {
		t.Fatalf("status %d, %v", status, err)
	}
	for _, leak := range []string{`tok\"en`, `tok\\\"en`, "tok%22en", "hunter2", "__proto__"} {
		if strings.Contains(string(out), leak) {
			t.Errorf("%q survived in %s", leak, out)
		}
	}
	for _, kept := range []string{"Morning Ride", "12345678901234567890", "[REDACTED]"} {
		if !strings.Contains(string(out), kept) {
			t.Errorf("%q is missing from %s", kept, out)
		}
	}

	_, list := SanitizeVirtualRESTAnswer(`[{"id":1}]`, "strava", "Strava", "https://www.strava.com", "list_activities", "", secret)
	if sc, _ := list.GetObject("structuredContent"); len(sc) != 1 || sc[0].Key != "data" {
		t.Errorf("a list must be wrapped in data, got %+v", sc)
	}
	if status, text := SanitizeVirtualRESTAnswer("plain text", "strava", "Strava", "https://www.strava.com", "get_athlete", "", secret); status != 200 || len(text) == 0 {
		t.Errorf("a text reply: got %d %+v", status, text)
	}
}
