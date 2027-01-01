// Package storagekeys names the objects the Cloudflare hub keeps in its bucket. The bucket's expiry rules go by these
// prefixes, and stored objects are found by these names, so an existing form must never change.
package storagekeys

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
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
	// "set-block" and "set-index" (the parts of an artifact set), or "photo" (a picture of a search result, as it came,
	// under the hash of its bytes).
	Kind      string `json:"kind"`
	SHA256    string `json:"sha256"`
	Retention string `json:"retention"` // "stored" or "transient"
	Version   int    `json:"version"`
	Format    string `json:"format"`
	JobID     string `json:"jobId"`
	// UserID is set when the object is private to a user.
	UserID *string `json:"userId"`
}

// PhotoPrefix is in front of every picture, so that one listing finds them all.
const PhotoPrefix = "photos/"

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
	case "photo": // no expiry rule covers these: the hub removes a picture when no search result names it any more
		return PhotoPrefix + private + "sha256/" + o.SHA256[:2] + "/" + o.SHA256, nil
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

// HashesKey maps a catalog NDJSON object key to its sidecar hashes key.
func HashesKey(ndjsonKey string) string {
	if len(ndjsonKey) >= 7 && ndjsonKey[len(ndjsonKey)-7:] == ".ndjson" {
		return ndjsonKey[:len(ndjsonKey)-7] + ".hashes.json"
	}
	return ndjsonKey + ".hashes.json"
}

// IsValidRetention reports whether raw is a valid artifact retention tier.
func IsValidRetention(raw string) bool {
	return raw == "transient" || raw == "stored"
}

// Placement is where an object for a caller lives and what owner metadata is written alongside it.
type Placement struct {
	Key   string            `json:"key"`
	Owner map[string]string `json:"owner"`
	ID    string            `json:"id,omitempty"`
}

// Place computes the bucket key and private-owner metadata for a caller's object.
func Place(userID string, privateOnly bool, o Object) (Placement, error) {
	user := tenant.User(userID)
	owner := map[string]string{}
	if !privateOnly && user == "owner" {
		o.UserID = nil
	} else {
		o.UserID = &user
		owner = map[string]string{"userId": user, "visibility": "private"}
	}
	key, err := Key(o)
	if err != nil {
		return Placement{}, err
	}
	p := Placement{Key: key, Owner: owner}
	if o.Kind == "derived" && o.Format == "markdown" && artifactset.IsSHA256(o.SHA256) {
		p.ID = "md:" + o.SHA256
	}
	return p, nil
}

// LookupCandidate is one bucket key and its retention tier to try in order.
type LookupCandidate struct {
	Key       string `json:"key"`
	Retention string `json:"retention"`
}

// ArtifactReadPlan is the ordered list of R2 keys to probe when reading a stored artifact.
type ArtifactReadPlan struct {
	Valid   bool              `json:"valid"`
	Status  int               `json:"status,omitempty"`
	Error   string            `json:"code,omitempty"`
	Lookups []LookupCandidate `json:"lookups,omitempty"`
}

// PlanArtifactRead validates blobSha256 and returns the private-first, retention-ordered R2 keys.
func PlanArtifactRead(blobSHA256, preferredRetention, userID, visibility string) (ArtifactReadPlan, error) {
	if !artifactset.IsSHA256(blobSHA256) {
		return ArtifactReadPlan{Valid: false, Status: 400, Error: "artifact_expired"}, nil
	}
	order := []string{"transient", "stored"}
	if preferredRetention == "stored" {
		order = []string{"stored", "transient"}
	}
	userID = strings.TrimSpace(userID)
	if visibility == "private" && userID == "" {
		return ArtifactReadPlan{Valid: false, Status: 404, Error: "artifact_not_found"}, nil
	}
	lookups := make([]LookupCandidate, 0, 4)
	if userID != "" {
		u := userID
		for _, ret := range order {
			key, err := Key(Object{Kind: "artifact", Retention: ret, SHA256: blobSHA256, UserID: &u})
			if err != nil {
				return ArtifactReadPlan{}, err
			}
			lookups = append(lookups, LookupCandidate{Key: key, Retention: ret})
		}
	}
	if visibility != "private" {
		for _, ret := range order {
			key, err := Key(Object{Kind: "artifact", Retention: ret, SHA256: blobSHA256})
			if err != nil {
				return ArtifactReadPlan{}, err
			}
			lookups = append(lookups, LookupCandidate{Key: key, Retention: ret})
		}
	}
	return ArtifactReadPlan{Valid: true, Lookups: lookups}, nil
}

// RecordedArtifact is the validated subset of a META artifacts row.
type RecordedArtifact struct {
	ContentSHA256 string `json:"contentSha256,omitempty"`
	Retention     string `json:"retention,omitempty"`
}

// ValidateRecorded filters a META artifacts row to valid SHA-256 and retention fields.
func ValidateRecorded(contentSHA256, retention string) RecordedArtifact {
	out := RecordedArtifact{}
	if artifactset.IsSHA256(contentSHA256) {
		out.ContentSHA256 = contentSHA256
	}
	if IsValidRetention(retention) {
		out.Retention = retention
	}
	return out
}

// DerivedDocumentPlan describes where a derived document is stored and how its ID is formed.
type DerivedDocumentPlan struct {
	Valid        bool   `json:"valid"`
	R2Key        string `json:"r2Key,omitempty"`
	DocHashInput string `json:"docHashInput,omitempty"`
	DocumentID   string `json:"documentId,omitempty"`
}

// PlanDerivedDocument validates hashes and computes the derived R2 key, hash input, and doc_<32hex> ID.
func PlanDerivedDocument(blobSHA256, contentSHA256, format string, version int, docKeySHA256 string) (DerivedDocumentPlan, error) {
	if !artifactset.IsSHA256(contentSHA256) || !artifactset.IsSHA256(blobSHA256) {
		return DerivedDocumentPlan{Valid: false}, nil
	}
	key, err := Key(Object{Kind: "derived", Version: version, Format: format, SHA256: contentSHA256})
	if err != nil {
		return DerivedDocumentPlan{}, err
	}
	plan := DerivedDocumentPlan{
		Valid:        true,
		R2Key:        key,
		DocHashInput: contentSHA256 + ":" + format + ":" + strconv.Itoa(version),
	}
	if artifactset.IsSHA256(docKeySHA256) {
		plan.DocumentID = "doc_" + docKeySHA256[:32]
	}
	return plan, nil
}
