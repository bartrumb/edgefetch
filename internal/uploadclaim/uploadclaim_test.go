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
