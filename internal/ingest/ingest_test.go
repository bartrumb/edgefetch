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
	bodies, pages := BodiesToCheck([]Item{
		{URL: "https://b.test/", Outcome: "ok", Artifact: stored(shaB, "stored")},
		{URL: "https://a.test/", Outcome: "ok", Artifact: stored(shaA, "stored")},
		{URL: "https://c.test/", Outcome: "http_error", Artifact: stored(shaA, "stored")},
		{URL: "https://d.test/", Outcome: "ok", Artifact: stored(shaB, "transient")},
	})
	if len(bodies) != 2 || bodies[0].BlobSHA256 != shaA || bodies[0].URL != "https://c.test/" {
		t.Errorf("bodies = %+v", bodies)
	}
	if !reflect.DeepEqual(pages, []PageBody{{"https://a.test/", shaA}, {"https://b.test/", shaA}}) {
		t.Errorf("pages = %+v", pages)
	}
}

func TestJudge(t *testing.T) {
	of := func(sha string, bytes int64) Content { return Content{SHA256: sha, Bytes: &bytes} }
	known := func(sha string, bytes int64, verified bool) *Recorded { return &Recorded{of(sha, bytes), verified} }
	a5, b5, a6 := of(shaA, 5), of(shaB, 5), of(shaA, 6)
	for _, tc := range []struct {
		name     string
		claimed  Content
		recorded *Recorded
		read     *Content
		want     Verdict
	}{
		{"unknown", a5, nil, nil, Verdict{}},
		{"not verified yet", a5, known(shaA, 5, false), nil, Verdict{}},
		{"verified before", a5, known(shaA, 5, true), nil, Verdict{Status: "verified"}},
		{"false hash about a verified body", b5, known(shaA, 5, true), nil, Verdict{Status: "rejected", Reason: "content_hash_mismatch"}},
		{"false size about a verified body", a6, known(shaA, 5, true), nil, Verdict{Status: "rejected", Reason: "content_bytes_mismatch"}},
		{"as claimed", a5, nil, &a5, Verdict{Status: "verified", Stamp: true}},
		{"not as claimed", b5, known(shaB, 5, false), &a5, Verdict{Status: "rejected", Reason: "content_hash_mismatch", Delete: true}},
		{"not as claimed, but as recorded", b5, known(shaA, 5, false), &a5, Verdict{Status: "rejected", Reason: "content_hash_mismatch", Stamp: true}},
		{"other size", a6, nil, &a5, Verdict{Status: "rejected", Reason: "content_bytes_mismatch", Delete: true}},
		{"other size, but as recorded", a6, known(shaA, 5, false), &a5, Verdict{Status: "rejected", Reason: "content_bytes_mismatch"}},
	} {
		if got := Judge(tc.claimed, tc.recorded, tc.read); got != tc.want {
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
