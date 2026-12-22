// Package ingest decides what the Cloudflare hub records about the fetches of a job: the list of results it keeps, the
// facts of each database row, and whether a stored body is what the node said it is.
package ingest

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

// Artifact is a body a node stored.
type Artifact struct {
	BlobSHA256    string `json:"blobSha256"`
	ContentSHA256 string `json:"contentSha256"`
	ContentBytes  int64  `json:"contentBytes"`
	StoredBytes   int64  `json:"storedBytes"`
	Encoding      string `json:"encoding"`
	Retention     string `json:"retention"`
}

// Timing is what is kept of a result's times.
type Timing struct {
	TTFBMs int64 `json:"ttfbMs"`
}

// Item is one result as a job's manifest keeps it. The field names are stored.
type Item struct {
	ID            string    `json:"id"`
	URL           string    `json:"url"`
	Kind          *string   `json:"kind,omitempty"`
	Status        int64     `json:"status"`
	Outcome       string    `json:"outcome"`
	Problem       string    `json:"problem,omitempty"`
	ContentType   string    `json:"contentType,omitempty"`
	ETag          string    `json:"etag,omitempty"`
	LastModified  string    `json:"lastModified,omitempty"`
	Attempts      int64     `json:"attempts"`
	DurationMs    int64     `json:"durationMs"`
	Timing        *Timing   `json:"timing,omitempty"`
	ContentSHA256 string    `json:"contentSha256,omitempty"`
	Artifact      *Artifact `json:"artifact,omitempty"`
}

// Body says how a result carries its body. The body itself stays with the hub, which hashes it.
type Body string

const (
	BodyInline Body = "inline"
	BodyEmpty  Body = "empty" // an empty text
)

// Result is one entry of a node's reply, with its body left out.
type Result struct {
	Fields map[string]any `json:"fields"`
	Body   Body           `json:"body"`
}

// Kept is an item and the place of its result in the reply.
type Kept struct {
	Item Item `json:"item"`
	From int  `json:"from"`
	// NeedsHash is set when the hub has to add the hash of the body.
	NeedsHash bool `json:"needsHash"`
}

// SiteIDFromVia extracts the site ID from a "agent:<siteId>" via label, or "" when via does not name an agent site.
var reViaSite = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)^agent:([a-z0-9_-]+)`) })

func SiteIDFromVia(via string) string {
	m := reViaSite().FindStringSubmatch(via)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// Items returns what is kept of a node's results. One without an address is left out.
func Items(results []Result) []Kept {
	kept := []Kept{}
	for i, result := range results {
		r := result.Fields
		text := func(name string, most int) string {
			s, _ := r[name].(string)
			return cut(s, most)
		}
		item := Item{URL: text("url", math.MaxInt), ID: callerinput.Text(r["id"]), Artifact: artifactOf(r["artifact"])}
		if item.URL == "" {
			continue
		}
		if item.ID == "" {
			item.ID = "req-" + strconv.Itoa(i+1)
		}
		if kind, ok := r["kind"].(string); ok {
			item.Kind = &kind
		}
		if status, ok := r["status"].(float64); ok {
			item.Status = int64(math.Floor(status))
		}
		item.Outcome = "error"
		if outcome, ok := r["outcome"].(string); ok {
			item.Outcome = outcome
		}
		item.Problem, item.ContentType = text("problem", 500), text("contentType", 160)
		item.ETag, item.LastModified = text("etag", 200), text("lastModified", 120)
		item.Attempts, item.DurationMs = count(r["attempts"], 1), count(r["durationMs"], 0)
		if timing, _ := r["timing"].(map[string]any); timing != nil {
			if _, ok := timing["ttfbMs"].(float64); ok {
				item.Timing = &Timing{TTFBMs: count(timing["ttfbMs"], 0)}
			}
		}

		needsHash := false
		sha, _ := r["contentSha256"].(string)
		switch {
		case item.Artifact != nil:
			item.ContentSHA256 = item.Artifact.ContentSHA256
		case artifactset.IsSHA256(sha):
			item.ContentSHA256 = sha
		case item.Outcome != "ok" || item.Status == 304 || r["truncated"] == true:
		case result.Body == BodyInline:
			needsHash = true
		case result.Body == BodyEmpty:
			needsHash = r["bodyOmitted"] != true && item.Status >= 200 && item.Status < 300
		}
		kept = append(kept, Kept{Item: item, From: i, NeedsHash: needsHash})
	}
	return kept
}

func artifactOf(v any) *Artifact {
	a, _ := v.(map[string]any)
	blob, _ := a["blobSha256"].(string)
	content, _ := a["contentSha256"].(string)
	_, hasContent := a["contentBytes"].(float64)
	_, hasStored := a["storedBytes"].(float64)
	retention, _ := a["retention"].(string)
	if !artifactset.IsSHA256(blob) || !artifactset.IsSHA256(content) || !hasContent || !hasStored || (retention != "stored" && retention != "transient") {
		return nil
	}
	return &Artifact{
		BlobSHA256: blob, ContentSHA256: content, ContentBytes: count(a["contentBytes"], 0), StoredBytes: count(a["storedBytes"], 0),
		Encoding: "gzip", Retention: retention,
	}
}

// count reads a number of things. What is not a number becomes fallback.
func count(v any, fallback int64) int64 {
	f, ok := v.(float64)
	if !ok {
		return fallback
	}
	return int64(math.Floor(min(max(f, 0), 1<<53)))
}

// Row is what the database needs to know about one item beyond its own fields.
type Row struct {
	Host   string `json:"host"`
	Robots string `json:"robots"` // allowed, disallowed, unreachable or not_checked
	// Problem is without query strings, which can hold secrets.
	Problem       *string `json:"problem"`
	ContentSHA256 *string `json:"contentSha256"`
	ArtifactKey   string  `json:"artifactKey,omitempty"`
	// ForgetsOther is set when the page is known to have changed although its new body is not stored: an older stored
	// body must then not count as the page's latest.
	ForgetsOther bool `json:"forgetsOther"`
}

var reQuery = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\?[^\s]*`) })

// Rows returns the facts for each item, nil for one whose address has no host.
func Rows(items []Item, via string) ([]*Row, error) {
	rows := make([]*Row, len(items))
	for i, item := range items {
		u, ok := weburl.Parse(item.URL, "")
		if !ok {
			continue
		}
		row := &Row{Host: strings.TrimRight(strings.ToLower(u.Hostname()), "."), Robots: robotsOf(item)}
		if row.Host == "" {
			continue
		}
		if item.Problem != "" {
			problem := cut(reQuery().ReplaceAllString(item.Problem, ""), 300)
			row.Problem = &problem
		}
		if item.Artifact != nil {
			key, err := storagekeys.Key(storagekeys.Object{Kind: "artifact", Retention: item.Artifact.Retention, SHA256: item.Artifact.BlobSHA256})
			if err != nil {
				return nil, err
			}
			row.ArtifactKey, row.ContentSHA256 = key, &item.Artifact.ContentSHA256
		} else {
			if artifactset.IsSHA256(item.ContentSHA256) {
				row.ContentSHA256 = &item.ContentSHA256
			}
			row.ForgetsOther = item.Outcome == "ok" && item.Status != 304 && (via == "container" || item.ETag != "" || item.LastModified != "")
		}
		rows[i] = row
	}
	return rows, nil
}

func robotsOf(item Item) string {
	problem := strings.ToLower(item.Problem)
	switch {
	case strings.Contains(problem, "robots.txt disallowed"):
		return "disallowed"
	case strings.Contains(problem, "robots.txt") && (strings.Contains(problem, "unreachable") || strings.Contains(problem, "returned http")):
		return "unreachable"
	case item.Outcome == "not_tried":
		return "not_checked"
	}
	return "allowed"
}

// StoredBody is a body that is checked, and whose text is stored and indexed.
type StoredBody struct {
	BlobSHA256    string `json:"blobSha256"`
	ContentSHA256 string `json:"contentSha256"`
	ContentBytes  int64  `json:"contentBytes"`
	ContentType   string `json:"contentType,omitempty"`
	URL           string `json:"url,omitempty"`
}

// PageBody says which body a page has.
type PageBody struct {
	URL           string `json:"url"`
	ContentSHA256 string `json:"contentSha256"`
}

// BodiesToCheck returns each body that a job stored for good, in the order of their hashes, and the pages they belong to.
func BodiesToCheck(items []Item) (bodies []StoredBody, pages []PageBody) {
	byBlob, byURL := map[string]StoredBody{}, map[string]PageBody{}
	for _, item := range items {
		a := item.Artifact
		if a == nil || a.Retention != "stored" {
			continue
		}
		byBlob[a.BlobSHA256] = StoredBody{a.BlobSHA256, a.ContentSHA256, a.ContentBytes, item.ContentType, item.URL}
		if item.Outcome == "ok" {
			byURL[item.URL] = PageBody{item.URL, a.ContentSHA256}
		}
	}
	bodies, pages = []StoredBody{}, []PageBody{}
	for _, b := range byBlob {
		bodies = append(bodies, b)
	}
	for _, p := range byURL {
		pages = append(pages, p)
	}
	slices.SortFunc(bodies, func(a, b StoredBody) int { return strings.Compare(a.BlobSHA256, b.BlobSHA256) })
	slices.SortFunc(pages, func(a, b PageBody) int { return strings.Compare(a.URL, b.URL) })
	return bodies, pages
}

// Content is a body's hash and size.
type Content struct {
	SHA256 string `json:"sha256"`
	Bytes  *int64 `json:"bytes"` // nil when it is not known
}

// Recorded is what the database has about a stored body.
type Recorded struct {
	Content
	Verified bool `json:"verified"`
}

// Verdict says what becomes of a stored body.
type Verdict struct {
	// Status is verified, rejected, or "" when the body has to be read first.
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Stamp records the body as verified, and Delete removes a body that is not what was claimed.
	Stamp  bool `json:"stamp,omitempty"`
	Delete bool `json:"delete,omitempty"`
}

// Judge compares what a node claims about a stored body with what was recorded, and with the body itself once it was
// read. A false claim never removes a body that is what its record says.
func Judge(claimed Content, recorded *Recorded, read *Content) Verdict {
	rejected := func(reason string) Verdict { return Verdict{Status: "rejected", Reason: reason} }
	wrongSize := func(got Content) bool {
		return claimed.Bytes != nil && got.Bytes != nil && *got.Bytes != *claimed.Bytes
	}
	if read == nil {
		switch {
		case recorded == nil || !recorded.Verified:
			return Verdict{}
		case recorded.SHA256 != claimed.SHA256:
			return rejected("content_hash_mismatch")
		case wrongSize(recorded.Content):
			return rejected("content_bytes_mismatch")
		}
		return Verdict{Status: "verified"}
	}
	isAsRecorded := recorded != nil && recorded.SHA256 == read.SHA256
	if read.SHA256 != claimed.SHA256 {
		v := rejected("content_hash_mismatch")
		v.Stamp, v.Delete = isAsRecorded, !isAsRecorded
		return v
	}
	if wrongSize(*read) {
		v := rejected("content_bytes_mismatch")
		v.Delete = !isAsRecorded || recorded.Bytes == nil || *recorded.Bytes != *read.Bytes
		return v
	}
	return Verdict{Status: "verified", Stamp: true}
}

// cut keeps the first most UTF-16 units of s, the unit the stored rows were cut in.
func cut(s string, most int) string {
	if len(s) <= most {
		return s
	}
	units := 0
	for i, r := range s {
		if units += utf16.RuneLen(r); units > most {
			return s[:i]
		}
	}
	return s
}
