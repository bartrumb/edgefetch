package uploadclaim

import "testing"

func TestAllow(t *testing.T) {
	job := Job{
		Mode: "r2", TakesSets: true, Retention: "transient", MaxContentBytes: 100,
		Used: Amount{1, 10, 20}, Limit: Amount{3, 30, 60},
	}
	upload := Upload{Retention: "transient", StoredBytes: 5, ContentBytes: 10, OfJob: true}
	for name, tc := range map[string]struct {
		change func(*Job, *Upload)
		code   string
		used   Amount
	}{
		"a body":                  {func(*Job, *Upload) {}, "", Amount{2, 15, 30}},
		"one that arrived":        {func(_ *Job, u *Upload) { u.Arrived = true }, "", job.Used},
		"a part of a set":         {func(j *Job, u *Upload) { j.Mode, u.SetPart = "sets", "set-block" }, "", Amount{2, 15, 30}},
		"nothing allowed":         {func(j *Job, _ *Upload) { j.Mode = "" }, "artifacts_not_enabled_for_job", job.Used},
		"only sets allowed":       {func(j *Job, _ *Upload) { j.Mode = "sets" }, "artifacts_not_enabled_for_job", job.Used},
		"no sets allowed":         {func(j *Job, u *Upload) { j.TakesSets, u.SetPart = false, "set-block" }, "artifacts_not_enabled_for_job", job.Used},
		"another retention":       {func(_ *Job, u *Upload) { u.Retention = "stored" }, "retention_mismatch", job.Used},
		"another job's request":   {func(_ *Job, u *Upload) { u.OfJob = false }, "unknown_request_id", job.Used},
		"a large body":            {func(_ *Job, u *Upload) { u.ContentBytes = 101 }, "content_bytes_exceeds_limit", job.Used},
		"a negative size":         {func(_ *Job, u *Upload) { u.ContentBytes = -1 }, "content_bytes_exceeds_limit", job.Used},
		"too many":                {func(j *Job, _ *Upload) { j.Used.Objects = 3 }, "job_artifact_quota_exceeded", Amount{3, 10, 20}},
		"too many stored bytes":   {func(_ *Job, u *Upload) { u.StoredBytes = 21 }, "job_artifact_quota_exceeded", job.Used},
		"too many bytes":          {func(_ *Job, u *Upload) { u.ContentBytes = 41 }, "job_artifact_quota_exceeded", job.Used},
		"no limit":                {func(j *Job, u *Upload) { j.Limit, u.StoredBytes = Amount{}, 1000 }, "", Amount{2, 1010, 30}},
		"an index without blocks": {func(_ *Job, u *Upload) { u.SetPart, u.LacksBlocks = "set-index", true }, "artifact_set_block_missing", Amount{2, 15, 30}},
	} {
		j, u := job, upload
		tc.change(&j, &u)
		used, refusal := j.Allow(u)
		code := ""
		if refusal != nil {
			code = refusal.Code
		}
		if code != tc.code || used != tc.used {
			t.Errorf("%s: %q %+v, want %q %+v", name, code, used, tc.code, tc.used)
		}
	}
}

func TestDefaultWorkerLimitAndAuthorizedBlob(t *testing.T) {
	j := Job{
		Mode: "r2", Retention: "transient", MaxContentBytes: 100,
		Used: Amount{Objects: DefaultWorkerLimit.Objects}, UseDefaultLimit: true,
	}
	_, refusal := j.Allow(Upload{Retention: "transient", StoredBytes: 1, ContentBytes: 1, OfJob: true})
	if refusal == nil || refusal.Code != "job_artifact_quota_exceeded" {
		t.Fatalf("expected DefaultWorkerLimit quota error, got %+v", refusal)
	}
	hexUpper := "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"
	if got := (Upload{BlobSHA256: " " + hexUpper + " "}).AuthorizedBlob(); got != "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789" {
		t.Fatalf("AuthorizedBlob = %q", got)
	}
	if got := (Upload{BlobSHA256: hexUpper, SetPart: "set-block"}).AuthorizedBlob(); got != "" {
		t.Fatalf("set-part AuthorizedBlob = %q, want empty", got)
	}
	if got := (Upload{BlobSHA256: "not-a-sha"}).AuthorizedBlob(); got != "" {
		t.Fatalf("invalid AuthorizedBlob = %q, want empty", got)
	}
}
