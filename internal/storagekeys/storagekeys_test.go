package storagekeys

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

func TestKey(t *testing.T) {
	sha, cleanUser, punctuatedUser := strings.Repeat("ab", 32), "gh_7", "gh:7"
	punctuatedSlug := tenant.User(punctuatedUser)
	for _, tc := range []struct {
		object Object
		want   string
	}{
		{Object{Kind: "artifact", Retention: "transient", SHA256: sha}, "tmp/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "artifact", Retention: "stored", SHA256: sha}, "raw/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "artifact", Retention: "stored", SHA256: sha, UserID: &cleanUser}, "private/gh_7/raw/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "artifact", Retention: "stored", SHA256: sha, UserID: &punctuatedUser}, "private/" + punctuatedSlug + "/raw/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "derived", Version: 51, Format: "markdown", SHA256: sha}, "derived/51/markdown/" + sha},
		{Object{Kind: "derived", Version: 51, Format: "last-version", SHA256: sha, UserID: &cleanUser}, "private/gh_7/derived/51/last-version/" + sha},
		{Object{Kind: "derived", Version: 51, Format: "last-version", SHA256: sha, UserID: &punctuatedUser}, "private/" + punctuatedSlug + "/derived/51/last-version/" + sha},
		{Object{Kind: "manifest", JobID: "job_1"}, "tmp/manifests/job_1.json"},
		{Object{Kind: "set-block", Retention: "transient", SHA256: sha}, "tmp/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "set-block", Retention: "stored", SHA256: sha, UserID: &cleanUser}, "raw/private/gh_7/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "set-block", Retention: "stored", SHA256: sha, UserID: &punctuatedUser}, "raw/private/" + punctuatedSlug + "/sha256/ab/" + sha + ".gz"},
		{Object{Kind: "set-index", Retention: "transient", SHA256: sha}, "tmp/sets/ab/" + sha + ".gz"},
		{Object{Kind: "set-index", Retention: "transient", SHA256: sha, UserID: &cleanUser}, "tmp/private/gh_7/sets/ab/" + sha + ".gz"},
		{Object{Kind: "set-index", Retention: "transient", SHA256: sha, UserID: &punctuatedUser}, "tmp/private/" + punctuatedSlug + "/sets/ab/" + sha + ".gz"},
		{Object{Kind: "photo", SHA256: sha}, "photos/sha256/ab/" + sha},
		{Object{Kind: "photo", Retention: "stored", SHA256: sha, UserID: &cleanUser}, "photos/private/gh_7/sha256/ab/" + sha},
		{Object{Kind: "photo", SHA256: sha, UserID: &punctuatedUser}, "photos/private/" + punctuatedSlug + "/sha256/ab/" + sha},
		{Object{Kind: "photo", SHA256: "../" + sha[3:]}, ""},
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

func TestPlaceReadPlanRecordedAndDerivedPlan(t *testing.T) {
	sha := strings.Repeat("a", 64)
	if got := HashesKey("catalog/cat_1.ndjson"); got != "catalog/cat_1.hashes.json" {
		t.Fatalf("HashesKey=%q", got)
	}
	pPub, err := Place("owner", false, Object{Kind: "derived", Version: 51, Format: "markdown", SHA256: sha})
	if err != nil || len(pPub.Owner) != 0 || pPub.ID != "md:"+sha {
		t.Fatalf("pPub=%+v err=%v", pPub, err)
	}
	pPriv, err := Place("gh_7", false, Object{Kind: "artifact", Retention: "transient", SHA256: sha})
	if err != nil || pPriv.Owner["userId"] != "gh_7" || pPriv.Owner["visibility"] != "private" || !strings.HasPrefix(pPriv.Key, "private/gh_7/") {
		t.Fatalf("pPriv=%+v err=%v", pPriv, err)
	}
	badPlan, err := PlanArtifactRead("bad", "stored", "owner", "")
	if err != nil || badPlan.Valid || badPlan.Status != 400 {
		t.Fatalf("badPlan=%+v err=%v", badPlan, err)
	}
	okPlan, err := PlanArtifactRead(sha, "stored", "gh_7", "")
	if err != nil || !okPlan.Valid || len(okPlan.Lookups) != 4 || okPlan.Lookups[0].Retention != "stored" || !strings.HasPrefix(okPlan.Lookups[0].Key, "private/gh_7/") {
		t.Fatalf("okPlan=%+v err=%v", okPlan, err)
	}
	rec := ValidateRecorded(sha, "stored")
	if rec.ContentSHA256 != sha || rec.Retention != "stored" {
		t.Fatalf("rec=%+v", rec)
	}
	if bad := ValidateRecorded("nope", "bogus"); bad.ContentSHA256 != "" || bad.Retention != "" {
		t.Fatalf("bad=%+v", bad)
	}
	dp, err := PlanDerivedDocument(sha, sha, "markdown", 51, strings.Repeat("b", 64))
	if err != nil || !dp.Valid || dp.DocHashInput != sha+":markdown:51" || dp.DocumentID != "doc_"+strings.Repeat("b", 32) {
		t.Fatalf("dp=%+v err=%v", dp, err)
	}
}
