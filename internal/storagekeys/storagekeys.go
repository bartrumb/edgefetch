// Package storagekeys names the objects the Cloudflare hub keeps in its bucket. The bucket's expiry rules go by these
// prefixes, and stored objects are found by these names, so an existing form must never change.
package storagekeys

import (
	"fmt"
	"regexp"
	"strconv"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

var (
	reJobID  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`) })
	reFormat = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9_-]{1,24}$`) })
)

// Object says which object is meant.
type Object struct {
	// Kind is "artifact" (a gzipped body), "derived" (something made from a body, such as its Markdown), "manifest" (the
	// results a job hands to the ingest workflow), "catalog" (the products of a shop, where JobID names the run), or
	// "set-block" and "set-index" (the parts of an artifact set).
	Kind      string `json:"kind"`
	SHA256    string `json:"sha256"`
	Retention string `json:"retention"` // "stored" or "transient"
	Version   int    `json:"version"`
	Format    string `json:"format"`
	JobID     string `json:"jobId"`
	// UserID is set when the object is private to a user.
	UserID *string `json:"userId"`
}

// Key returns the object's name in the bucket.
func Key(o Object) (string, error) {
	prefix := "tmp"
	if o.Retention == "stored" {
		prefix = "raw"
	}
	if o.Kind != "manifest" && o.Kind != "catalog" && !artifactset.IsSHA256(o.SHA256) {
		return "", fmt.Errorf("invalid sha256 (expected 64 lowercase hex characters)")
	}
	private := ""
	if o.UserID != nil {
		private = "private/" + tenant.User(*o.UserID) + "/"
	}
	switch o.Kind {
	case "artifact":
		return private + prefix + "/sha256/" + o.SHA256[:2] + "/" + o.SHA256 + ".gz", nil
	case "set-block": // the prefix stays in front, so that the expiry rules also cover a user's sets
		return prefix + "/" + private + "sha256/" + o.SHA256[:2] + "/" + o.SHA256 + ".gz", nil
	case "set-index":
		return prefix + "/" + private + "sets/" + o.SHA256[:2] + "/" + o.SHA256 + ".gz", nil
	case "derived":
		if o.Version < 1 {
			return "", fmt.Errorf("invalid pipelineVersion")
		}
		if !reFormat().MatchString(o.Format) {
			return "", fmt.Errorf("invalid derived format")
		}
		return private + "derived/" + strconv.Itoa(o.Version) + "/" + o.Format + "/" + o.SHA256, nil
	case "manifest", "catalog":
		if !reJobID().MatchString(o.JobID) {
			return "", fmt.Errorf("invalid jobId")
		}
		if o.Kind == "catalog" {
			return private + "catalog/" + o.JobID + ".ndjson", nil
		}
		return "tmp/manifests/" + o.JobID + ".json", nil
	}
	return "", fmt.Errorf("unknown kind of object %q", o.Kind)
}
