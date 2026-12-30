// Package uploadclaim reads what a node says about a body it uploads, before the hub takes any of it.
package uploadclaim

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
)

const (
	maxStoredBytes  = 18 << 20
	maxContentBytes = 16 << 20

	hourMs = 60 * 60_000
	// A set's blocks and its index must expire together, so a part is written again unless it is minutes old.
	setPartRewriteMs = 10 * 60_000
)

// Headers are the request headers a claim is read from.
var Headers = []string{
	"content-encoding", "content-length", "x-content-sha256", "x-content-bytes", "x-artifact-retention", "x-artifact-kind",
	"x-job-id", "x-job-nonce", "x-request-id",
}

// Claim is what a node uploads, for which request of which job.
type Claim struct {
	ContentSHA256 string `json:"contentSha256"`
	StoredBytes   int    `json:"storedBytes"`
	ContentBytes  int    `json:"contentBytes"`
	SetPart       string `json:"setPart,omitempty"` // set-block, set-index or ""
	SetContent    string `json:"setContent,omitempty"`
	JobID         string `json:"jobId"`
	JobNonce      string `json:"jobNonce"`
	RequestID     string `json:"requestId"`
	Retention     string `json:"retention"`
	// RewriteAfterMs says how old a stored copy of the same bytes may be, by its retention, before they are written
	// again. Objects expire a fixed time after their upload, so that is half their lifetime.
	RewriteAfterMs map[string]int64 `json:"rewriteAfterMs"`
}

// Refusal is the answer to an upload whose headers are not right.
type Refusal struct {
	Status int    `json:"status"`
	Code   string `json:"error"`
}

var reID = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`) })

// Read reads a claim from the headers of an upload, which header returns by their lower-case names.
func Read(header func(name string) string) (Claim, *Refusal) {
	if header == nil {
		return Claim{}, &Refusal{Status: 400, Code: "missing_headers"}
	}
	get := func(name string) string { return strings.TrimSpace(header(name)) }
	refuse := func(status int, code string) (Claim, *Refusal) { return Claim{}, &Refusal{status, code} }

	if get("content-encoding") != "" { // the stored bytes are gzip themselves
		return refuse(400, "unexpected_content_encoding")
	}
	c := Claim{
		ContentSHA256: get("x-content-sha256"), SetPart: get("x-artifact-kind"), Retention: get("x-artifact-retention"),
		JobID: get("x-job-id"), JobNonce: get("x-job-nonce"), RequestID: get("x-request-id"),
		RewriteAfterMs: map[string]int64{"transient": 12 * hourMs, "stored": 15 * 24 * hourMs},
	}
	if !artifactset.IsSHA256(c.ContentSHA256) {
		return refuse(400, "invalid_content_sha256")
	}
	var ok bool
	switch c.StoredBytes, ok = count(get("content-length")); {
	case !ok:
		return refuse(411, "missing_content_length")
	case c.StoredBytes > maxStoredBytes:
		return refuse(413, "invalid_stored_bytes")
	case c.StoredBytes == 0:
		return refuse(400, "invalid_stored_bytes")
	}
	if c.ContentBytes, ok = count(get("x-content-bytes")); !ok {
		return refuse(400, "invalid_content_bytes")
	}
	most := maxContentBytes
	switch c.SetPart {
	case "":
	case "set-block":
		most = artifactset.MaxBlockBytes
	case "set-index":
		most = artifactset.MaxIndexBytes
	default:
		return refuse(400, "invalid_artifact_kind")
	}
	if c.ContentBytes > most {
		return refuse(413, "content_bytes_exceeds_limit")
	}
	if c.Retention != "stored" && c.Retention != "transient" {
		return refuse(400, "invalid_retention")
	}
	for _, id := range []string{c.JobID, c.JobNonce, c.RequestID} {
		if !reID().MatchString(id) {
			return refuse(400, "bad_job_or_request_headers")
		}
	}
	if c.SetPart != "" {
		c.RewriteAfterMs = map[string]int64{"transient": setPartRewriteMs, "stored": setPartRewriteMs}
		if c.SetPart == "set-block" {
			c.SetContent = artifactset.BlockTuple(c.ContentSHA256, c.ContentBytes)
		}
	}
	return c, nil
}

// ReadWithBlob validates blobSha256 before reading the upload headers.
func ReadWithBlob(blobSHA256 string, header func(name string) string) (Claim, *Refusal) {
	if !artifactset.IsSHA256(blobSHA256) {
		return Claim{}, &Refusal{Status: 400, Code: "invalid_blob_sha256"}
	}
	return Read(header)
}

// CopyPlanInput holds the META row and optional R2 head timestamp for deciding whether an artifact upload can be
// deduplicated or must overwrite an existing aging copy.
type CopyPlanInput struct {
	HasRow         bool             `json:"hasRow"`
	RowRetention   string           `json:"rowRetention"`
	RowLastSeenAt  *int64           `json:"rowLastSeenAt"`
	BlobSHA256     string           `json:"blobSha256"`
	Retention      string           `json:"retention"`
	RewriteAfterMs map[string]int64 `json:"rewriteAfterMs"`
	Now            int64            `json:"now"`
	UploadedAt     *int64           `json:"uploadedAt"`
}

// CopyPlan is the lookup/dedup/overwrite decision for one artifact upload.
type CopyPlan struct {
	Lookup        bool   `json:"lookup"`
	CopyRetention string `json:"copyRetention,omitempty"`
	Key           string `json:"key,omitempty"`
	Fresh         bool   `json:"fresh"`
	Overwrite     bool   `json:"overwrite"`
}

// PlanCopy decides which R2 key to check for an existing copy (phase 1, UploadedAt == nil) and whether an existing
// object at UploadedAt is still fresh or should be overwritten (phase 2, UploadedAt != nil).
func PlanCopy(in CopyPlanInput) (CopyPlan, error) {
	if !in.HasRow {
		return CopyPlan{Lookup: false, Overwrite: true}, nil
	}
	isAging := func(atMs int64, kept string) bool {
		return in.Now-atMs >= in.RewriteAfterMs[kept]
	}
	rowRetention := in.Retention
	if in.RowRetention == "stored" {
		rowRetention = "stored"
	}
	rowServes := in.RowRetention == in.Retention || rowRetention != in.Retention
	seenLately := rowServes && in.RowLastSeenAt != nil && *in.RowLastSeenAt != 0 && !isAging(*in.RowLastSeenAt, rowRetention)
	copyRetention := in.Retention
	if seenLately {
		copyRetention = rowRetention
	}
	key, err := storagekeys.Key(storagekeys.Object{Kind: "artifact", Retention: copyRetention, SHA256: in.BlobSHA256})
	if err != nil {
		return CopyPlan{}, err
	}
	plan := CopyPlan{Lookup: true, CopyRetention: copyRetention, Key: key}
	if in.UploadedAt != nil {
		if !isAging(*in.UploadedAt, copyRetention) {
			plan.Fresh = true
			plan.Overwrite = false
		} else {
			plan.Overwrite = copyRetention == in.Retention
		}
	}
	return plan, nil
}

var rePutChecksum = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)sha-?256|checksum|digest`) })

// PutErrorClassification maps an R2 put error message to a checksum mismatch (400) or upload conflict (409).
type PutErrorClassification struct {
	ChecksumMismatch bool   `json:"checksumMismatch"`
	Status           int    `json:"status"`
	Error            string `json:"code"`
	Message          string `json:"message"`
}

// ClassifyPutError bounds an R2 error message and classifies checksum/digest failures separately from race failures.
func ClassifyPutError(raw string) PutErrorClassification {
	msg := cutUTF16(raw, 180)
	scan := cutUTF16(raw, 4096)
	if rePutChecksum().MatchString(scan) {
		return PutErrorClassification{ChecksumMismatch: true, Status: 400, Error: "blob_sha256_mismatch", Message: msg}
	}
	return PutErrorClassification{ChecksumMismatch: false, Status: 409, Error: "r2_upload_failed", Message: msg}
}

func cutUTF16(s string, maxUnits int) string {
	if maxUnits <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxUnits {
		return s
	}
	units := 0
	for i, r := range s {
		if units += utf16.RuneLen(r); units > maxUnits {
			return s[:i]
		}
	}
	return s
}

// count reads a number written in digits only. One that is too large to hold is as good as the largest.
func count(text string) (int, bool) {
	if text == "" || strings.Trim(text, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return 1<<31 - 1, true
	}
	return n, true
}
