package tenant

import (
	"slices"
	"strings"
	"testing"
)

func TestUser(t *testing.T) {
	for in, want := range map[string]string{
		"": "owner", "  ": "owner", "owner": "owner", " gh_1001 ": "gh_1001",
	} {
		if got := User(in); got != want {
			t.Errorf("User(%q) = %q, want %q", in, got, want)
		}
	}
	// Disallowed characters and >64-byte IDs are collision-free and bounded to 64 bytes.
	distinct := []string{
		"alice@x.com", "alice.x.com", "alice/x.com", "a/../b c", "é", "😀",
		strings.Repeat("a", 70), strings.Repeat("a", 70) + "b",
	}
	seen := map[string]string{}
	for _, in := range distinct {
		got := User(in)
		if len(got) > maxUserLength || got == "" {
			t.Errorf("User(%q) = %q (len %d), want non-empty <= %d", in, got, len(got), maxUserLength)
		}
		if prev, dup := seen[got]; dup {
			t.Errorf("User collision: %q and %q both mapped to %q", prev, in, got)
		}
		seen[got] = in
	}
}

func TestResolveCollection(t *testing.T) {
	for _, tc := range []struct {
		name, user string
		private    bool
		key, code  string
	}{
		{" docs ", "owner", false, "docs", ""},
		{"docs", "", false, "docs", ""},
		{"docs", "owner", true, "private:owner:docs", ""},
		{"docs", "gh_1", false, "private:gh_1:docs", ""},
		{"a.b:c-d_e", "gh_1", true, "private:gh_1:a.b:c-d_e", ""},
		{"", "owner", false, "", "invalid_collection_id"},
		{"no spaces", "owner", false, "", "invalid_collection_id"},
		{strings.Repeat("c", 65), "owner", false, "", "invalid_collection_id"},
		{strings.Repeat("c", 60), strings.Repeat("u", 64), false, "", "invalid_collection_id"},
		{"private:gh_2:docs", "gh_1", false, "", "forbidden_collection"},
		{"private:gh_1:docs", "gh_1", false, "", "forbidden_collection"},
		{"private:gh_2:docs", "owner", false, "", "forbidden_collection"},
		{"private:", "owner", false, "", "forbidden_collection"},
	} {
		got, refusal := ResolveCollection(tc.name, tc.user, tc.private)
		code := ""
		if refusal != nil {
			code = refusal.Code
		}
		if got.Key != tc.key || code != tc.code {
			t.Errorf("ResolveCollection(%q, %q, %v) = %+v, %q", tc.name, tc.user, tc.private, got, code)
		}
		if code == "" && CollectionName(got.Key, tc.user) != strings.TrimSpace(tc.name) {
			t.Errorf("%q shows as %q", got.Key, CollectionName(got.Key, tc.user))
		}
	}
}

func TestStoredCollectionKeys(t *testing.T) {
	if got := CollectionKey("private:gh_1:docs", "gh_1", true); got != "private:gh_1:docs" {
		t.Errorf("a key changed to %q", got)
	}
	if got := CollectionKey("private:gh_2:docs", "gh_1", true); got != "private:gh_1:private:gh_2:docs" {
		t.Errorf("another user's key became %q", got)
	}
	if got := CollectionName("private:gh_2:docs", "gh_1"); got != "private:gh_2:docs" {
		t.Errorf("another user's collection shows as %q", got)
	}
}

func TestAskedCollections(t *testing.T) {
	for _, tc := range []struct {
		payload map[string]any
		want    []string
		chosen  bool
	}{
		{map[string]any{"query": "x"}, []string{"default"}, false},
		{map[string]any{"providers": []any{"brave"}}, []string{"default"}, false},
		{map[string]any{"collections": false}, nil, true},
		{map[string]any{"collectionId": " docs ", "collections": []any{"docs", 5.0, "", "b"}}, []string{"docs", "b"}, true},
		{map[string]any{"collection": "a"}, []string{"a"}, true},
		{map[string]any{"collections": []any{"1", "2", "3", "4", "5", "6"}}, []string{"1", "2", "3", "4", "5"}, true},
	} {
		if got, chosen := AskedCollections(tc.payload); !slices.Equal(got, tc.want) || chosen != tc.chosen {
			t.Errorf("AskedCollections(%v) = %v %v", tc.payload, got, chosen)
		}
	}
}

func TestWhoMayRead(t *testing.T) {
	owner, member := "owner", "gh_7"
	for _, tc := range []struct {
		runOwner, visibility string
		caller               *string
		want                 bool
	}{
		{"", "", &owner, true},
		{"gh_7", "private", &member, true},
		{"gh_7", "public", &owner, false},
		{"", "", &member, false},
		{"gh_7", "private", nil, false},
		{"gh_7", "", nil, true},
		{"", "private", nil, false},
	} {
		if got := MayReadRun(tc.runOwner, tc.visibility, tc.caller); got != tc.want {
			t.Errorf("run of %q, %q: %v", tc.runOwner, tc.visibility, got)
		}
	}
	for _, tc := range []struct {
		user, role, visibility string
		want                   bool
	}{
		{"", "", "", false}, {"owner", "owner", "", false}, {"gh_1", "owner", "", false}, {"gh_7", "member", "", true},
		{"gh_7", "", "public", true}, {"owner", "owner", "private", true},
	} {
		if got := ReadsPrivateOnly(tc.user, tc.role, tc.visibility); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}
