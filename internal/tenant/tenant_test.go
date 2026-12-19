package tenant

import (
	"strings"
	"testing"
)

func TestUser(t *testing.T) {
	for in, want := range map[string]string{
		"": "owner", "  ": "owner", "owner": "owner", " gh_1001 ": "gh_1001", "a/../b c": "a____b_c",
		"é": "_", "😀": "__", strings.Repeat("a", 70): strings.Repeat("a", 64),
	} {
		if got := User(in); got != want {
			t.Errorf("User(%q) = %q, want %q", in, got, want)
		}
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
