package callerinput

import (
	"encoding/json"
	"maps"
	"testing"
)

func payload(t *testing.T, text string) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHeaders(t *testing.T) {
	for text, want := range map[string]map[string]string{
		`{"headers": {"Accept": "text/html", "X-N": 5, "X-B": true}}`:                                 {"Accept": "text/html", "X-N": "5", "X-B": "true"},
		`{"headers": [["Accept", "text/html"], ["accept", " text/plain "]]}`:                          {"accept": "text/plain"},
		`{"headers": [["X-Object", {}], [{}, "v"], ["X-One"], "X-Text", ["", "v"], ["X-Empty", ""]]}`: {},
		`{"headers": {"X-Split": "a\r\nX-Injected: b", "X-Null": "a\u0000b", "bad name": "v"}}`:       {},
		`{"headers": {"X-Latin": "café", "X-Tab": "a\tb"}}`:                                           {"X-Latin": "café", "X-Tab": "a\tb"},
		`{"headers": "Accept: text/html"}`:                                                            {},
		`{}`:                                                                                          {},
	} {
		if got := Headers(payload(t, text)["headers"]); !maps.Equal(got, want) {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

func TestHasCookies(t *testing.T) {
	for text, want := range map[string]bool{
		`{"cookies": "sid=1"}`:                        true,
		`{"cookies": [{"name": "sid"}]}`:              true,
		`{"cookies": {"sid": "1"}}`:                   true,
		`{"headers": {"Cookie": "sid=1"}}`:            true,
		`{"headers": {" cookie2 ": "sid=1"}}`:         true,
		`{"headers": [["Set-Cookie", "sid=1"]]}`:      true,
		`{"headers": [["cookie"]]}`:                   true,
		`{"cookies": " ", "headers": {"Cookie": ""}}`: false,
		`{"cookies": [], "headers": []}`:              false,
		`{"headers": {"X-Cookie": "sid=1"}}`:          false,
		`{}`:                                          false,
	} {
		if got := HasCookies(payload(t, text)); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
}

func TestIsPrivate(t *testing.T) {
	for _, text := range []string{
		`{"visibility": " Private "}`,
		`{"visibility": "public", "headers": {"X-Region": "north"}}`,
		`{"visibility": "public", "headers": [["X-Region", "north"]]}`,
		`{"visibility": "public", "headers": {"X-Region": "☕"}}`,
		`{"visibility": "public", "cookies": "sid=1"}`,
		`{"visibility": "public", "useConnectedMcp": true}`,
		`{"visibility": "public", "preferMcp": true}`,
		`{"visibility": "public", "auth": {"server": "notes"}}`,
		`{"visibility": "public", "auth": "connected"}`,
		`{"visibility": "public", "apiKeys": {"nps": "abcdef123456"}}`,
	} {
		if !IsPrivate(payload(t, text), "owner") {
			t.Errorf("%s is public", text)
		}
	}
	public := payload(t, `{"headers": {"X-Split": "a\r\nb"}, "cookies": "", "preferMcp": false, "useConnectedMcp": "no", "auth": null, "apiKeys": {}}`)
	for user, want := range map[string]bool{"": false, "owner": false, "gh_1": true} {
		if got := IsPrivate(public, user); got != want {
			t.Errorf("user %q: %v", user, got)
		}
	}
	if IsPrivate(payload(t, `{"auth": {}}`), "owner") {
		t.Error("empty auth object {} must remain public for owner")
	}
	if !IsPrivate(payload(t, `{"auth": {"bearer": "tok"}}`), "owner") {
		t.Error("non-empty auth object must mark request private")
	}
}
