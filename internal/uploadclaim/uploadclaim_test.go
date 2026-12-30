package uploadclaim

import (
	"maps"
	"strings"
	"testing"
)

func TestRead(t *testing.T) {
	good := map[string]string{
		"x-content-sha256": strings.Repeat("a", 64), "content-length": "10", "x-content-bytes": "20", "x-artifact-retention": "transient",
		"x-job-id": "job_1", "x-job-nonce": "n1", "x-request-id": "req-1",
	}
	with := func(name, value string) map[string]string {
		h := maps.Clone(good)
		h[name] = value
		return h
	}
	for _, tc := range []struct {
		name    string
		headers map[string]string
		status  int
		code    string
	}{
		{"as a node sends it", good, 0, ""},
		{"an empty body", with("x-content-bytes", "0"), 0, ""},
		{"a block", with("x-artifact-kind", "set-block"), 0, ""},
		{"encoded", with("content-encoding", "gzip"), 400, "unexpected_content_encoding"},
		{"upper-case hash", with("x-content-sha256", strings.Repeat("A", 64)), 400, "invalid_content_sha256"},
		{"no length", with("content-length", ""), 411, "missing_content_length"},
		{"negative length", with("content-length", "-1"), 411, "missing_content_length"},
		{"nothing stored", with("content-length", "0"), 400, "invalid_stored_bytes"},
		{"too much stored", with("content-length", "18874369"), 413, "invalid_stored_bytes"},
		{"far too much stored", with("content-length", strings.Repeat("9", 40)), 413, "invalid_stored_bytes"},
		{"no size", with("x-content-bytes", "1e3"), 400, "invalid_content_bytes"},
		{"too long", with("x-content-bytes", "16777217"), 413, "content_bytes_exceeds_limit"},
		{"other kind", with("x-artifact-kind", "set-other"), 400, "invalid_artifact_kind"},
		{"other retention", with("x-artifact-retention", "forever"), 400, "invalid_retention"},
		{"no request", with("x-request-id", ""), 400, "bad_job_or_request_headers"},
		{"bad job", with("x-job-id", "a b"), 400, "bad_job_or_request_headers"},
	} {
		_, refusal := Read(func(name string) string { return tc.headers[name] })
		if (refusal == nil) != (tc.status == 0) || (refusal != nil && *refusal != Refusal{tc.status, tc.code}) {
			t.Errorf("%s: %+v", tc.name, refusal)
		}
	}

	large := with("x-artifact-kind", "set-block")
	large["x-content-bytes"] = "1048577"
	if _, refusal := Read(func(name string) string { return large[name] }); refusal == nil || refusal.Status != 413 {
		t.Errorf("a block over its limit: %+v", refusal)
	}
	c, _ := Read(func(name string) string { return good[name] })
	if c.StoredBytes != 10 || c.ContentBytes != 20 || c.JobID != "job_1" || c.RewriteAfterMs["transient"] != 12*hourMs {
		t.Errorf("%+v", c)
	}
}

func TestReadWithBlobPlanCopyAndClassifyPutError(t *testing.T) {
	sha := strings.Repeat("a", 64)
	if _, ref := ReadWithBlob("bad", func(string) string { return "" }); ref == nil || ref.Status != 400 || ref.Code != "invalid_blob_sha256" {
		t.Fatalf("ref=%+v", ref)
	}
	p1, err := PlanCopy(CopyPlanInput{HasRow: false, BlobSHA256: sha, Retention: "transient"})
	if err != nil || p1.Lookup || !p1.Overwrite {
		t.Fatalf("p1=%+v err=%v", p1, err)
	}
	lastSeen := int64(1000)
	upAt := int64(1500)
	p2, err := PlanCopy(CopyPlanInput{
		HasRow: true, RowRetention: "stored", RowLastSeenAt: &lastSeen, BlobSHA256: sha, Retention: "transient",
		RewriteAfterMs: map[string]int64{"transient": 1000, "stored": 10000}, Now: 2000, UploadedAt: &upAt,
	})
	if err != nil || !p2.Lookup || p2.CopyRetention != "stored" || !p2.Fresh || p2.Overwrite {
		t.Fatalf("p2=%+v err=%v", p2, err)
	}
	if cls := ClassifyPutError("SHA-256 digest mismatch"); !cls.ChecksumMismatch || cls.Status != 400 || cls.Error != "blob_sha256_mismatch" {
		t.Fatalf("cls=%+v", cls)
	}
	longUTF8 := strings.Repeat("é", 200)
	if cls := ClassifyPutError(longUTF8); cls.ChecksumMismatch || cls.Status != 409 || len([]rune(cls.Message)) != 180 {
		t.Fatalf("longUTF8 cls=%+v runeLen=%d", cls, len([]rune(cls.Message)))
	}
	// Nil header func must return a clean refusal instead of panicking.
	if _, ref := Read(nil); ref == nil || ref.Status != 400 {
		t.Fatalf("Read(nil) = %+v, want 400 refusal", ref)
	}
	// Checksum keyword past 180 chars must still classify as mismatch while keeping Message bounded.
	longMismatch := strings.Repeat("x", 200) + " sha-256 digest mismatch"
	if cls := ClassifyPutError(longMismatch); !cls.ChecksumMismatch || cls.Status != 400 || len(cls.Message) != 180 {
		t.Fatalf("longMismatch cls=%+v", cls)
	}
}
