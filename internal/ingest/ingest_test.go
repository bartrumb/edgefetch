package ingest

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var shaA, shaB = strings.Repeat("a", 64), strings.Repeat("b", 64)

func results(t *testing.T, raw string) (out []Result) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestItems(t *testing.T) {
	artifact := `{"blobSha256":"` + shaA + `","contentSha256":"` + shaB + `","contentBytes":10.7,"storedBytes":5,"retention":"stored","extra":1}`
	kept := Items(results(t, `[
		{"fields":{"id":" a ","url":"https://a.test/","kind":"page","status":200,"outcome":"ok","attempts":2,"durationMs":12.9,"timing":{"ttfbMs":3.2},"artifact":`+artifact+`}},
		{"fields":{"status":200}},
		{"fields":{"url":"https://b.test/","status":"200","problem":"`+strings.Repeat("\u00e9", 600)+`","artifact":{"blobSha256":"x"}}},
		{"fields":{"url":"https://c.test/","status":200,"outcome":"ok"},"body":"inline"},
		{"fields":{"url":"https://d.test/","status":200,"outcome":"ok","contentSha256":"`+shaA+`"},"body":"inline"}
	]`))
	if len(kept) != 4 {
		t.Fatalf("kept %d", len(kept))
	}
	got, _ := json.Marshal(kept[0].Item)
	want := `{"id":"a","url":"https://a.test/","kind":"page","status":200,"outcome":"ok","attempts":2,"durationMs":12,"timing":{"ttfbMs":3},"contentSha256":"` + shaB +
		`","artifact":{"blobSha256":"` + shaA + `","contentSha256":"` + shaB + `","contentBytes":10,"storedBytes":5,"encoding":"gzip","retention":"stored"}}`
	if string(got) != want {
		t.Errorf("item = %s", got)
	}
	if b := kept[1]; b.From != 2 || b.Item.ID != "req-3" || b.Item.Outcome != "error" || b.Item.Status != 0 || b.Item.Attempts != 1 ||
		b.Item.Artifact != nil || len([]rune(b.Item.Problem)) != 500 || b.NeedsHash {
		t.Errorf("item = %+v", b)
	}
	if !kept[2].NeedsHash || kept[3].NeedsHash || kept[3].Item.ContentSHA256 != shaA {
		t.Errorf("hashes: %+v %+v", kept[2], kept[3])
	}
}

func TestWhichBodiesAreHashed(t *testing.T) {
	for fields, want := range map[string]bool{
		`{"url":"u","status":200,"outcome":"ok"},"body":"inline"`:                   true,
		`{"url":"u","status":304,"outcome":"ok"},"body":"inline"`:                   false,
		`{"url":"u","status":200,"outcome":"ok","truncated":true},"body":"inline"`:  false,
		`{"url":"u","status":403,"outcome":"blocked"},"body":"inline"`:              false,
		`{"url":"u","status":204,"outcome":"ok"},"body":"empty"`:                    true,
		`{"url":"u","status":200,"outcome":"ok","bodyOmitted":true},"body":"empty"`: false,
		`{"url":"u","status":404,"outcome":"ok"},"body":"empty"`:                    false,
		`{"url":"u","status":200,"outcome":"ok"},"body":""`:                         false,
	} {
		if kept := Items(results(t, `[{"fields":`+fields+`}]`)); len(kept) != 1 || kept[0].NeedsHash != want {
			t.Errorf("%s: %+v", fields, kept)
		}
	}
}

func TestRows(t *testing.T) {
	rows, err := Rows([]Item{
		{URL: "https://A.Test./x", Outcome: "ok", Status: 200, Artifact: &Artifact{BlobSHA256: shaA, ContentSHA256: shaB, Retention: "stored"}, ETag: "e"},
		{URL: "not an address"},
		{URL: "https://b.test/", Outcome: "robots_disallowed", Problem: "robots.txt disallowed https://b.test/?token=1 here"},
		{URL: "https://b.test/", Problem: "robots.txt returned HTTP 503"},
		{URL: "https://b.test/", Outcome: "not_tried"},
		{URL: "https://b.test/", Outcome: "ok", Status: 200, ETag: "e", ContentSHA256: shaB},
		{URL: "https://b.test/", Outcome: "ok", Status: 304, ETag: "e"},
		{URL: "https://b.test/", Outcome: "ok", Status: 200},
	}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	if r := rows[0]; r.Host != "a.test" || r.Robots != "allowed" || *r.ContentSHA256 != shaB || r.ArtifactKey != "raw/sha256/aa/"+shaA+".gz" || r.ForgetsOther {
		t.Errorf("%+v", r)
	}
	if rows[1] != nil {
		t.Error("an item without a host has no row")
	}
	if r := rows[2]; r.Robots != "disallowed" || *r.Problem != "robots.txt disallowed https://b.test/ here" {
		t.Errorf("%+v", r)
	}
	if rows[3].Robots != "unreachable" || rows[4].Robots != "not_checked" {
		t.Errorf("%+v %+v", rows[3], rows[4])
	}
	if !rows[5].ForgetsOther || *rows[5].ContentSHA256 != shaB || rows[6].ForgetsOther || rows[7].ForgetsOther {
		t.Errorf("%+v %+v %+v", rows[5], rows[6], rows[7])
	}
}

func TestBodiesToCheck(t *testing.T) {
	stored := func(blob, retention string) *Artifact {
		return &Artifact{BlobSHA256: blob, ContentSHA256: shaA, Retention: retention}
	}
	bodies, pages, _ := PlanBodies([]Item{
		{URL: "https://b.test/", Outcome: "ok", Artifact: stored(shaB, "stored")},
		{URL: "https://a.test/", Outcome: "ok", Artifact: stored(shaA, "stored")},
		{URL: "https://c.test/", Outcome: "http_error", Artifact: stored(shaA, "stored")},
		{URL: "https://d.test/", Outcome: "ok", Artifact: stored(shaB, "transient")},
	}, 0)
	if len(bodies) != 2 || bodies[0].BlobSHA256 != shaA || bodies[0].URL != "https://c.test/" {
		t.Errorf("bodies = %+v", bodies)
	}
	if !reflect.DeepEqual(pages, []PageBody{{URL: "https://a.test/", ContentSHA256: shaA}, {URL: "https://b.test/", ContentSHA256: shaA}}) {
		t.Errorf("pages = %+v", pages)
	}
}

func TestJudge(t *testing.T) {
	of := func(sha string, bytes int64) Content { return Content{SHA256: sha, Bytes: &bytes} }
	known := func(sha string, bytes int64, verified bool) *Recorded {
		return &Recorded{Content: of(sha, bytes), Verified: verified}
	}
	a5, b5, a6 := of(shaA, 5), of(shaB, 5), of(shaA, 6)
	tiers := []string{"stored", "transient"}
	for _, tc := range []struct {
		name     string
		claimed  Content
		recorded *Recorded
		read     *Content
		want     Verdict
	}{
		{"unknown", a5, nil, nil, Verdict{Tiers: tiers}},
		{"not verified yet", a5, known(shaA, 5, false), nil, Verdict{Tiers: tiers}},
		{"verified before", a5, known(shaA, 5, true), nil, Verdict{Status: "verified", Tiers: tiers}},
		{"false hash about a verified body", b5, known(shaA, 5, true), nil, Verdict{Status: "rejected", Reason: "content_hash_mismatch", Problem: RejectionProblem("content_hash_mismatch")}},
		{"false size about a verified body", a6, known(shaA, 5, true), nil, Verdict{Status: "rejected", Reason: "content_bytes_mismatch", Problem: RejectionProblem("content_bytes_mismatch")}},
		{"as claimed", a5, nil, &a5, Verdict{Status: "verified", Stamp: true}},
		{"not as claimed", b5, known(shaB, 5, false), &a5, Verdict{Status: "rejected", Reason: "content_hash_mismatch", Problem: RejectionProblem("content_hash_mismatch"), Delete: true}},
		{"not as claimed, but as recorded", b5, known(shaA, 5, false), &a5, Verdict{Status: "rejected", Reason: "content_hash_mismatch", Problem: RejectionProblem("content_hash_mismatch"), Stamp: true}},
		{"other size", a6, nil, &a5, Verdict{Status: "rejected", Reason: "content_bytes_mismatch", Problem: RejectionProblem("content_bytes_mismatch"), Delete: true}},
		{"other size, but as recorded", a6, known(shaA, 5, false), &a5, Verdict{Status: "rejected", Reason: "content_bytes_mismatch", Problem: RejectionProblem("content_bytes_mismatch")}},
	} {
		if got := Judge(tc.claimed, tc.recorded, tc.read); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestSiteIDFromVia(t *testing.T) {
	for in, want := range map[string]string{
		"agent:site-1":        "site-1",
		"AGENT:Site_2+site-3": "Site_2",
		"local-hub":           "",
		"auto":                "",
		"agent:":              "",
	} {
		if got := SiteIDFromVia(in); got != want {
			t.Errorf("SiteIDFromVia(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIngestItemsHashFieldAndRowsIDsAndTrackedFetches(t *testing.T) {
	kept := Items([]Result{
		{Fields: map[string]any{"url": "https://a.test/", "outcome": "ok", "status": float64(200)}, HasBody: true, BodyEncoding: "base64"},
		{Fields: map[string]any{"url": "https://b.test/", "outcome": "ok", "status": float64(200)}, HasBodyBase64: true},
		{Fields: map[string]any{"url": "https://c.test/", "outcome": "ok", "status": float64(200)}, BodyEmpty: true},
	})
	if len(kept) != 3 {
		t.Fatalf("got %d kept, want 3", len(kept))
	}
	if !kept[0].NeedsHash || kept[0].HashField != "body" || !kept[0].HashIsBase64 {
		t.Errorf("kept[0]=%+v", kept[0])
	}
	if !kept[1].NeedsHash || kept[1].HashField != "bodyBase64" || !kept[1].HashIsBase64 {
		t.Errorf("kept[1]=%+v", kept[1])
	}
	if !kept[2].NeedsHash || kept[2].HashField != "body" || kept[2].HashIsBase64 {
		t.Errorf("kept[2]=%+v", kept[2])
	}

	sha := strings.Repeat("a", 64)
	rows, err := Rows([]Item{{URL: "https://a.test/", Outcome: "ok", Status: 200, URLSHA256: sha, FetchKeySHA256: strings.Repeat("b", 64)}}, "agent:s1")
	if err != nil || rows[0] == nil || rows[0].PageID != "pg_"+sha[:32] || rows[0].FetchID != "ft_"+strings.Repeat("b", 32) {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}

	rendered := make([]bool, MaxTrackedFetches+5)
	rendered[0] = true
	jobID, ids := PrepareTrackedFetchIDs(rendered, "1234-5678")
	if jobID != "job_12345678" || len(ids) != MaxTrackedFetches || ids[0] != "render-1" || ids[1] != "fetch-2" {
		t.Fatalf("jobID=%q len=%d ids[0..1]=%v", jobID, len(ids), ids[:2])
	}
}

func TestIngestJudgeTiersAndPlanBodiesAndTabIngest(t *testing.T) {
	v := Judge(Content{SHA256: "a"}, &Recorded{Content: Content{SHA256: "a"}, Retention: "transient"}, nil)
	if len(v.Tiers) != 2 || v.Tiers[0] != "transient" || v.Tiers[1] != "stored" {
		t.Errorf("tiers=%v", v.Tiers)
	}
	if got := RejectionProblem("corrupt_gzip"); got != "artifact verification failed: corrupt_gzip" {
		t.Errorf("problem=%q", got)
	}

	sha1, sha2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
	bodies, pages, bySha := PlanBodies([]Item{
		{URL: "https://b.test/", Outcome: "ok", URLSHA256: sha2, Artifact: &Artifact{BlobSHA256: sha2, ContentSHA256: sha1, Retention: "stored"}},
		{URL: "https://a.test/", Outcome: "ok", URLSHA256: sha1, Artifact: &Artifact{BlobSHA256: sha1, ContentSHA256: sha1, Retention: "stored"}},
	}, 999)
	if len(bodies) != 2 || len(pages) != 2 || pages[0].PageID != "pg_"+sha1[:32] || len(bySha[sha1]) != 2 || pages[0].FetchedAt != 999 {
		t.Fatalf("bodies=%+v pages=%+v bySha=%+v", bodies, pages, bySha)
	}

	if _, ok := NormalizeTabURL("javascript:alert(1)"); ok {
		t.Fatal("javascript: URL must be rejected")
	}
	if _, ok := NormalizeTabURL("file:///etc/passwd"); ok {
		t.Fatal("file: URL must be rejected")
	}
	if got, ok := NormalizeTabURL("https://example.com/a#frag"); !ok || got != "https://example.com/a" {
		t.Fatalf("NormalizeTabURL = %q, %v", got, ok)
	}

	plan := PlanTabIngest(TabIngestInput{URL: "https://example.com/p#x", HasMarkdown: true, UserID: "gh_42", IsPrivate: true})
	if !plan.OK || plan.Visibility != "private" || plan.Collection.Name != DefaultTabCollection || plan.ContentType != "text/markdown" || plan.PageIDInput != "gh_42:https://example.com/p" {
		t.Fatalf("plan=%+v", plan)
	}
	fin, err := FinishTabIngest(TabIngestFinishInput{
		URL: plan.URL, HasMarkdown: true, ContentSHA256: sha1, PageIDSHA256: sha2,
		CollectionID: plan.Collection.Name, Visibility: "private", UserID: "gh_42", IsPrivate: true, PipelineVersion: 51,
	})
	if err != nil || !fin.OK || fin.DocumentID != "clip:"+sha1[:32] || fin.PageID != sha2[:32] || fin.Title != plan.URL {
		t.Fatalf("fin=%+v err=%v", fin, err)
	}
}

func TestPlanBodiesDedupsByFullContentTuple(t *testing.T) {
	bodies, _, _ := PlanBodies([]Item{
		{URL: "https://a.test/1", Outcome: "ok", Artifact: &Artifact{BlobSHA256: shaA, ContentSHA256: shaA, ContentBytes: 100, Retention: "stored"}},
		{URL: "https://a.test/2", Outcome: "ok", Artifact: &Artifact{BlobSHA256: shaA, ContentSHA256: shaB, ContentBytes: 100, Retention: "stored"}},
		{URL: "https://a.test/3", Outcome: "ok", Artifact: &Artifact{BlobSHA256: shaA, ContentSHA256: shaA, ContentBytes: 200, Retention: "stored"}},
		{URL: "https://a.test/4", Outcome: "ok", Artifact: &Artifact{BlobSHA256: shaA, ContentSHA256: shaA, ContentBytes: 100, Retention: "stored"}},
	}, 1234)
	if len(bodies) != 3 {
		t.Fatalf("expected 3 distinct (blob, content, bytes) claims, got %d: %+v", len(bodies), bodies)
	}
	if bodies[0].ContentSHA256 != shaA || bodies[0].ContentBytes != 100 ||
		bodies[1].ContentSHA256 != shaA || bodies[1].ContentBytes != 200 ||
		bodies[2].ContentSHA256 != shaB || bodies[2].ContentBytes != 100 {
		t.Fatalf("unexpected deterministic order: %+v", bodies)
	}
}

func TestJudgePreservesAlreadyVerifiedBlobs(t *testing.T) {
	of := func(sha string, bytes int64) Content { return Content{SHA256: sha, Bytes: &bytes} }
	verified := &Recorded{Content: of(shaA, 10), Verified: true}
	unverifiedWrongSize := &Recorded{Content: of(shaA, 99), Verified: false}
	shaC := strings.Repeat("c", 64)
	a10, b10, c10, a12 := of(shaA, 10), of(shaB, 10), of(shaC, 10), of(shaA, 12)

	// Already-verified blob must NEVER be deleted or re-stamped when read mismatches a false claim.
	if v := Judge(b10, verified, &c10); v.Status != "rejected" || v.Delete || v.Stamp {
		t.Fatalf("already verified hash mismatch: %+v", v)
	}
	if v := Judge(b10, verified, &a10); v.Status != "rejected" || v.Delete || v.Stamp {
		t.Fatalf("already verified false claimant hash: %+v", v)
	}
	if v := Judge(a12, verified, &a10); v.Status != "rejected" || v.Delete || v.Stamp {
		t.Fatalf("already verified false claimant size: %+v", v)
	}
	// Unverified recorded row whose recorded bytes disagree with actual bytes must NOT be stamped verified.
	if v := Judge(b10, unverifiedWrongSize, &a10); v.Status != "rejected" || !v.Delete || v.Stamp {
		t.Fatalf("unverified recorded size mismatch must delete and not stamp: %+v", v)
	}
}
