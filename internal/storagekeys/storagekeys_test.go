package storagekeys

import (
	"strings"
	"testing"
)

func TestKey(t *testing.T) {
	sha, user := strings.Repeat("ab", 32), "gh:7"
	for _, tc := range []struct {
		object Object
		want   string
	}{
		{Object{Kind: "artifact", Retention: "transient", SHA256: sha}, "tmp/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "artifact", Retention: "stored", SHA256: sha}, "raw/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "artifact", Retention: "stored", SHA256: sha, UserID: &user}, "private/gh_7/raw/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "derived", Version: 51, Format: "markdown", SHA256: sha}, "derived/51/markdown/" + sha},
		{Object{Kind: "derived", Version: 51, Format: "last-version", SHA256: sha, UserID: &user}, "private/gh_7/derived/51/last-version/" + sha},
		{Object{Kind: "manifest", JobID: "job_1"}, "tmp/manifests/job_1.json"},
		{Object{Kind: "set-block", Retention: "transient", SHA256: sha}, "tmp/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "set-block", Retention: "stored", SHA256: sha, UserID: &user}, "raw/private/gh_7/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "set-index", Retention: "transient", SHA256: sha}, "tmp/sets/ab/" + sha + ".gz"},
		{Object{Kind: "set-index", Retention: "transient", SHA256: sha, UserID: &user}, "tmp/private/gh_7/sets/ab/" + sha + ".gz"},
		{Object{Kind: "artifact", SHA256: strings.ToUpper(sha)}, ""},
		{Object{Kind: "artifact", SHA256: "../" + sha[3:]}, ""},
		{Object{Kind: "derived", Format: "markdown", SHA256: sha}, ""},
		{Object{Kind: "derived", Version: 1, Format: "a/b", SHA256: sha}, ""},
		{Object{Kind: "manifest", JobID: "../job"}, ""},
		{Object{Kind: "catalog", JobID: "cat_1"}, "catalog/cat_1.ndjson"},
		{Object{Kind: "catalog", JobID: "cat_1", UserID: new("owner")}, "private/owner/catalog/cat_1.ndjson"},
		{Object{Kind: "other", SHA256: sha}, ""},
	} {
		got, err := Key(tc.object)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("Key(%+v) = %q, %v; want %q", tc.object, got, err, tc.want)
		}
	}
}
