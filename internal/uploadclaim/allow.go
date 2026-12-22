package uploadclaim

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
)

// DefaultWorkerLimit is the per-job artifact upload ceiling enforced by the Worker hub.
var DefaultWorkerLimit = Amount{Objects: 400, StoredBytes: 128 << 20, ContentBytes: 512 << 20}

// Amount is how much was or may be uploaded. A limit of 0 is none.
type Amount struct {
	Objects      int `json:"objects"`
	StoredBytes  int `json:"storedBytes"`
	ContentBytes int `json:"contentBytes"`
}

// Job is what a job may upload, and what it has uploaded. Each hub has limits of its own.
type Job struct {
	// Mode is "r2" for any body, "sets" for artifact sets only, or "" for nothing.
	Mode string `json:"mode"`
	// TakesSets is set when the job may upload artifact sets.
	TakesSets bool   `json:"takesSets"`
	Retention string `json:"retention"`
	// MaxContentBytes is the most in one body.
	MaxContentBytes int    `json:"maxContentBytes"`
	Used            Amount `json:"used"`
	Limit           Amount `json:"limit"`
	// UseDefaultLimit applies DefaultWorkerLimit when Limit is zero.
	UseDefaultLimit bool `json:"useDefaultLimit,omitempty"`
}

// Upload is a body that a node wants to upload for a job, or has uploaded.
type Upload struct {
	Retention    string `json:"retention"`
	StoredBytes  int    `json:"storedBytes"`
	ContentBytes int    `json:"contentBytes"`
	SetPart      string `json:"setPart"`
	BlobSHA256   string `json:"blobSha256,omitempty"`
	// OfJob is set when the request it belongs to is one of the job's.
	OfJob bool `json:"ofJob"`
	// Arrived is set once the body is stored. It was counted before.
	Arrived bool `json:"arrived"`
	// LacksBlocks is set for the index of a set that lists a block this job did not upload with that content, so that a
	// node cannot point a set at objects it has not shown.
	LacksBlocks bool `json:"lacksBlocks"`
}

// AuthorizedBlob returns the normalized lowercase 64-hex SHA-256 blob hash when u is a non-set artifact upload with a valid hash.
func (u Upload) AuthorizedBlob() string {
	if u.SetPart != "" {
		return ""
	}
	clean := strings.ToLower(strings.TrimSpace(u.BlobSHA256))
	if !artifactset.IsSHA256(clean) {
		return ""
	}
	return clean
}

// Allow decides whether a job may upload a body. Used is what the job has uploaded after that, also when the answer is no.
func (j Job) Allow(u Upload) (used Amount, refusal *Refusal) {
	if j.UseDefaultLimit && j.Limit == (Amount{}) {
		j.Limit = DefaultWorkerLimit
	}
	refuse := func(status int, code string) (Amount, *Refusal) { return j.Used, &Refusal{status, code} }
	isSetPart := u.SetPart != ""
	switch {
	case isSetPart && !j.TakesSets, !isSetPart && j.Mode != "r2":
		return refuse(400, "artifacts_not_enabled_for_job")
	case u.Retention != j.Retention:
		return refuse(400, "retention_mismatch")
	case !u.OfJob:
		return refuse(400, "unknown_request_id")
	case u.ContentBytes < 0 || u.StoredBytes < 0 || u.ContentBytes > j.MaxContentBytes:
		return refuse(413, "content_bytes_exceeds_limit")
	}
	if !u.Arrived {
		over := func(used, add, limit int) bool { return limit > 0 && add > limit-used }
		if over(j.Used.Objects, 1, j.Limit.Objects) || over(j.Used.StoredBytes, u.StoredBytes, j.Limit.StoredBytes) || over(j.Used.ContentBytes, u.ContentBytes, j.Limit.ContentBytes) {
			return refuse(413, "job_artifact_quota_exceeded")
		}
		j.Used = Amount{j.Used.Objects + 1, j.Used.StoredBytes + u.StoredBytes, j.Used.ContentBytes + u.ContentBytes}
	}
	if u.LacksBlocks {
		return refuse(422, "artifact_set_block_missing")
	}
	return j.Used, nil
}
