package noderequest

import (
	"encoding/json"
	"reflect"
	"testing"
)

func read(t *testing.T, raw string, c Caller) Plan {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if c.Path == "" {
		c.Path = "/v1/scrape"
	}
	return Read(payload, c)
}

func TestWhatANodeGets(t *testing.T) {
	for _, tc := range []struct{ name, payload, want string }{
		{"nothing about connected servers", `{"url":"https://a.test/","preferMcp":true,"allowedMcpTools":["a.b"],"auth":{"type":"bearer"},"site":"x","target":"agent"}`, `{"url":"https://a.test/"}`},
		{"no keys", `{"url":"u","apiKeys":{"a":"k"},"headers":{"X-Edgefetch-Api-Keys":"{}","x-data-gov-api-key":"k","X-Region":"eu"}}`, `{"headers":{"X-Region":"eu"},"url":"u"}`},
		{"no collection and no model", `{"url":"u","collectionId":"docs","llm":{"apiKey":"k"}}`, `{"url":"u"}`},
		{"no comparison", `{"formats":["changes"]}`, `{"formats":["text"]}`},
	} {
		p := read(t, tc.payload, Caller{UserID: "owner"})
		if got, _ := json.Marshal(p.ForNode); p.Refusal != nil || string(got) != tc.want {
			t.Errorf("%s: %s %+v", tc.name, got, p.Refusal)
		}
	}
	if p := read(t, `{"url":"u","llm":{}}`, Caller{Path: "/v1/map"}); p.ForNode["llm"] == nil {
		t.Error("only reading a page uses the hub's language model")
	}
}

func TestWhatTheHubDoes(t *testing.T) {
	p := read(t, `{"collectionId":" docs ","formats":["summary",{"type":"json","prompt":" find it "},{"type":"changeTracking","tag":"n"}]}`, Caller{UserID: "gh_7"})
	if p.CollectionID != "private:gh_7:docs" || !p.Private || !p.Summary || p.JSON.Prompt != "find it" || p.Changes.Tag != "n" {
		t.Errorf("%+v", p)
	}
	if p = read(t, `{"formats":["json",{"type":"json"}]}`, Caller{}); p.JSON != nil || p.Summary || p.Changes != nil {
		t.Errorf("%+v", p)
	}
}

func TestRefusals(t *testing.T) {
	self := Caller{UserID: "owner", SelfHost: "hub.test"}
	for _, tc := range []struct {
		payload string
		caller  Caller
		status  int
		code    string
	}{
		{`{"url":"https://HUB.test./x"}`, self, 400, "invalid_url"},
		{`{"urls":["https://a.test","https://hub.test"]}`, self, 400, "invalid_url"},
		{`{"url":"https://a.test","cookies":"a=b"}`, self, 400, "session_cookies_not_supported"},
		{`{"collectionId":"private:gh_8:mine"}`, Caller{UserID: "gh_7"}, 403, "forbidden_collection"},
		{`{"sessionId":"efi_1"}`, Caller{Path: "/v1/interact"}, 400, "invalid_session_id"},
	} {
		p := read(t, tc.payload, tc.caller)
		if p.Refusal == nil || p.Refusal.Status != tc.status || p.Refusal.Body["error"] != tc.code {
			t.Errorf("%s: %+v", tc.payload, p.Refusal)
		}
	}
	if p := read(t, `{"url":"https://other.hub.test/"}`, self); p.Refusal != nil {
		t.Errorf("another host: %+v", p.Refusal)
	}
}

func TestWhichNode(t *testing.T) {
	p := read(t, `{"sessionId":" Home.efi_ab.cd ","site":"other"}`, Caller{Path: "/v1/interact"})
	if p.Site != "home" || p.ForNode["sessionId"] != "efi_ab.cd" || !p.KeepsSession || !p.NeedsBrowser {
		t.Errorf("%+v", p)
	}
	for payload, want := range map[string]bool{
		`{}`: false, `{"renderMode":" Always "}`: true, `{"renderMode":"auto"}`: false, `{"mobile":true}`: true, `{"actions":[]}`: false,
		`{"actions":[{}]}`: true, `{"formats":["screenshot"]}`: true, `{"formats":[{"type":"screenshot"}]}`: true, `{"formats":["markdown"]}`: false,
	} {
		if got := read(t, payload, Caller{}).NeedsBrowser; got != want {
			t.Errorf("%s needs a browser: %v", payload, got)
		}
	}
	for payload, want := range map[string]bool{
		`{}`: false, `{"maxAge":5}`: true, `{"maxAgeMs":0,"maxAge":5}`: false, `{"maxAge":"5"}`: true, `{"maxAge":5,"noCache":true}`: false,
	} {
		if got := read(t, payload, Caller{}).TakesCached; got != want {
			t.Errorf("%s takes a cached answer: %v", payload, got)
		}
	}
}

func TestNoNode(t *testing.T) {
	for want, p := range map[string]Plan{
		"The node that holds this browser session is busy or not connected.": {KeepsSession: true, Site: "a"},
		`The node "home" is busy or not connected.`:                          {Site: "home"},
		"No connected node has a browser right now.":                         {NeedsBrowser: true},
		"No connected node has room for this request right now.":             {},
	} {
		if got := p.NoNode(); got.Status != 503 || got.Body["message"] != want {
			t.Errorf("%+v", got)
		}
	}
}

func TestSearchMode(t *testing.T) {
	for want, names := range map[string][]string{"serper": {"SEARCH", "SERPER_API_KEY"}, "any": {"SEARXNG_URL"}, "": {"OTHER"}} {
		if got := SearchMode(names); got != want {
			t.Errorf("%v: %q", names, got)
		}
	}
	if !reflect.DeepEqual(Read(nil, Caller{}).ForNode, map[string]any{}) {
		t.Error("an empty request")
	}
}
