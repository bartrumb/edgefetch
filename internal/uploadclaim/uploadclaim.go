// Package uploadclaim reads what a node says about a body it uploads, before the hub takes any of it.
package uploadclaim

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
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
	}
	return c, nil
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
