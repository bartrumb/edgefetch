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
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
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
	// URLSHA256 and FetchKeySHA256 are optional hex SHA-256 digests computed by the caller (e.g. WebCrypto) so Go owns
	// the pg_/ft_ ID formats without linking crypto into WASM.
	URLSHA256      string `json:"urlSha256,omitempty"`
	FetchKeySHA256 string `json:"fetchKeySha256,omitempty"`
}

// Body says how a result carries its body. The body itself stays with the hub, which hashes it.
type Body string

const (
	BodyInline Body = "inline"
	BodyEmpty  Body = "empty" // an empty text

	// MaxTrackedFetches caps how many per-call node fetches are persisted to fetch history.
	MaxTrackedFetches = 100
	// DefaultTabCollection is the default collection for clipped browser tabs.
	DefaultTabCollection = "browser-clips"
)

// Result is one entry of a node's reply, with its body left out.
type Result struct {
	Fields        map[string]any `json:"fields"`
	Body          Body           `json:"body,omitempty"`
	HasBody       bool           `json:"hasBody,omitempty"`
	BodyEmpty     bool           `json:"bodyEmpty,omitempty"`
	HasBodyBase64 bool           `json:"hasBodyBase64,omitempty"`
	BodyEncoding  string         `json:"bodyEncoding,omitempty"`
}

// Kept is an item and the place of its result in the reply.
type Kept struct {
	Item Item `json:"item"`
	From int  `json:"from"`
	// NeedsHash is set when the hub has to add the hash of the body.
	NeedsHash bool `json:"needsHash"`
	// HashField ("body" or "bodyBase64") and HashIsBase64 tell the caller which field and encoding to hash.
	HashField    string `json:"hashField,omitempty"`
	HashIsBase64 bool   `json:"hashIsBase64,omitempty"`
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
		hashField := ""
		hashIsBase64 := false
		bodyKind := result.Body
		if bodyKind == "" {
			switch {
			case result.HasBody || result.HasBodyBase64:
				bodyKind = BodyInline
			case result.BodyEmpty:
				bodyKind = BodyEmpty
			}
		}
		sha, _ := r["contentSha256"].(string)
		switch {
		case item.Artifact != nil:
			item.ContentSHA256 = item.Artifact.ContentSHA256
		case artifactset.IsSHA256(sha):
			item.ContentSHA256 = sha
		case item.Outcome != "ok" || item.Status == 304 || r["truncated"] == true:
		case bodyKind == BodyInline:
			needsHash = true
			if result.HasBody || !result.HasBodyBase64 {
				hashField = "body"
				hashIsBase64 = result.BodyEncoding == "base64"
			} else {
				hashField = "bodyBase64"
				hashIsBase64 = true
			}
		case bodyKind == BodyEmpty:
			needsHash = r["bodyOmitted"] != true && item.Status >= 200 && item.Status < 300
			if needsHash {
				hashField = "body"
			}
		}
		kept = append(kept, Kept{Item: item, From: i, NeedsHash: needsHash, HashField: hashField, HashIsBase64: hashIsBase64})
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
	ForgetsOther bool   `json:"forgetsOther"`
	PageID       string `json:"pageId,omitempty"`
	FetchID      string `json:"fetchId,omitempty"`
}

// PageID formats a page row ID from the SHA-256 hex digest of its URL.
func PageID(urlSHA256 string) string {
	if len(urlSHA256) > 32 {
		urlSHA256 = urlSHA256[:32]
	}
	if urlSHA256 == "" {
		return ""
	}
	return "pg_" + urlSHA256
}

// FetchID formats a fetch row ID from the SHA-256 hex digest of "<jobId>:<requestId>".
func FetchID(fetchKeySHA256 string) string {
	if len(fetchKeySHA256) > 32 {
		fetchKeySHA256 = fetchKeySHA256[:32]
	}
	if fetchKeySHA256 == "" {
		return ""
	}
	return "ft_" + fetchKeySHA256
}

// PrepareTrackedFetchIDs builds the synthetic job ID and per-fetch request IDs (capped at MaxTrackedFetches,
// prefixing rendered fetches with "render-" so gap-radar queries identify browser time).
func PrepareTrackedFetchIDs(rendered []bool, rawUUID string) (jobID string, ids []string) {
	jobID = "job_" + strings.ReplaceAll(strings.TrimSpace(rawUUID), "-", "")
	n := min(len(rendered), MaxTrackedFetches)
	ids = make([]string, n)
	for i := 0; i < n; i++ {
		if rendered[i] {
			ids[i] = "render-" + strconv.Itoa(i+1)
		} else {
			ids[i] = "fetch-" + strconv.Itoa(i+1)
		}
	}
	return jobID, ids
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
		row.PageID = PageID(item.URLSHA256)
		row.FetchID = FetchID(item.FetchKeySHA256)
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
	PageID        string `json:"pageId,omitempty"`
	URL           string `json:"url"`
	ContentSHA256 string `json:"contentSha256"`
	FetchedAt     int64  `json:"fetchedAt,omitempty"`
}

// PlanBodies returns the stored bodies to verify, the pages sorted by PageID (or URL when PageID is absent), and the
// pages grouped by contentSha256 so the caller never duplicates sorting or grouping.
func PlanBodies(items []Item, fetchedAt int64) (bodies []StoredBody, pages []PageBody, pagesByContentSHA map[string][]PageBody) {
	type bodyKey struct {
		blobSHA256    string
		contentSHA256 string
		contentBytes  int64
	}
	byKey, byURL := map[bodyKey]StoredBody{}, map[string]PageBody{}
	for _, item := range items {
		a := item.Artifact
		if a == nil || a.Retention != "stored" {
			continue
		}
		k := bodyKey{blobSHA256: a.BlobSHA256, contentSHA256: a.ContentSHA256, contentBytes: a.ContentBytes}
		byKey[k] = StoredBody{a.BlobSHA256, a.ContentSHA256, a.ContentBytes, item.ContentType, item.URL}
		if item.Outcome == "ok" {
			byURL[item.URL] = PageBody{
				PageID:        PageID(item.URLSHA256),
				URL:           item.URL,
				ContentSHA256: a.ContentSHA256,
				FetchedAt:     fetchedAt,
			}
		}
	}
	bodies, pages = []StoredBody{}, []PageBody{}
	for _, b := range byKey {
		bodies = append(bodies, b)
	}
	for _, p := range byURL {
		pages = append(pages, p)
	}
	slices.SortFunc(bodies, func(a, b StoredBody) int {
		if cmp := strings.Compare(a.BlobSHA256, b.BlobSHA256); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.ContentSHA256, b.ContentSHA256); cmp != 0 {
			return cmp
		}
		if a.ContentBytes < b.ContentBytes {
			return -1
		}
		if a.ContentBytes > b.ContentBytes {
			return 1
		}
		return 0
	})
	slices.SortFunc(pages, func(a, b PageBody) int {
		if a.PageID != "" || b.PageID != "" {
			if cmp := strings.Compare(a.PageID, b.PageID); cmp != 0 {
				return cmp
			}
		}
		return strings.Compare(a.URL, b.URL)
	})
	pagesByContentSHA = map[string][]PageBody{}
	for _, p := range pages {
		pagesByContentSHA[p.ContentSHA256] = append(pagesByContentSHA[p.ContentSHA256], p)
	}
	return bodies, pages, pagesByContentSHA
}

// Content is a body's hash and size.
type Content struct {
	SHA256 string `json:"sha256"`
	Bytes  *int64 `json:"bytes"` // nil when it is not known
}

// Recorded is what the database has about a stored body.
type Recorded struct {
	Content
	Verified  bool   `json:"verified"`
	Retention string `json:"retention,omitempty"`
}

// Verdict says what becomes of a stored body.
type Verdict struct {
	// Status is verified, rejected, or "" when the body has to be read first.
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Problem string `json:"problem,omitempty"`
	// Tiers is the R2 lookup order ("stored"/"transient") when the body must be read.
	Tiers []string `json:"tiers,omitempty"`
	// Stamp records the body as verified, and Delete removes a body that is not what was claimed.
	Stamp  bool `json:"stamp,omitempty"`
	Delete bool `json:"delete,omitempty"`
}

// RejectionProblem returns the problem text written to fetch rows when an artifact fails verification.
func RejectionProblem(reason string) string {
	return "artifact verification failed: " + reason
}

// VerificationTiers returns the ordered R2 retention tiers to check when reading an artifact for verification.
func VerificationTiers(recorded *Recorded) []string {
	if recorded != nil && recorded.Retention == "transient" {
		return []string{"transient", "stored"}
	}
	return []string{"stored", "transient"}
}

// Judge compares what a node claims about a stored body with what was recorded, and with the body itself once it was
// read. A false claim never removes a body that is what its record says.
func Judge(claimed Content, recorded *Recorded, read *Content) Verdict {
	rejected := func(reason string) Verdict {
		return Verdict{Status: "rejected", Reason: reason, Problem: RejectionProblem(reason)}
	}
	wrongSize := func(got Content) bool {
		return claimed.Bytes != nil && got.Bytes != nil && *got.Bytes != *claimed.Bytes
	}
	if read == nil {
		tiers := VerificationTiers(recorded)
		switch {
		case recorded == nil || !recorded.Verified:
			return Verdict{Tiers: tiers}
		case recorded.SHA256 != claimed.SHA256:
			return rejected("content_hash_mismatch")
		case wrongSize(recorded.Content):
			return rejected("content_bytes_mismatch")
		}
		return Verdict{Status: "verified", Tiers: tiers}
	}
	alreadyVerified := recorded != nil && recorded.Verified
	bytesMatchRecorded := recorded != nil && (recorded.Bytes == nil || read.Bytes == nil || *recorded.Bytes == *read.Bytes)
	isAsRecorded := recorded != nil && recorded.SHA256 == read.SHA256 && bytesMatchRecorded
	verifiedNow := isAsRecorded && !alreadyVerified
	if read.SHA256 != claimed.SHA256 {
		v := rejected("content_hash_mismatch")
		v.Delete = !alreadyVerified && !isAsRecorded
		v.Stamp = !v.Delete && verifiedNow
		return v
	}
	if wrongSize(*read) {
		v := rejected("content_bytes_mismatch")
		v.Delete = !alreadyVerified && (!isAsRecorded || recorded.Bytes == nil)
		return v
	}
	return Verdict{Status: "verified", Stamp: true}
}

// NormalizeTabURL validates an http(s) tab URL and strips its fragment.
func NormalizeTabURL(raw string) (string, bool) {
	u, ok := weburl.Parse(strings.TrimSpace(raw), "")
	if !ok || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	weburl.ClearFragment(u)
	return u.String(), true
}

// TabDocumentID formats the derived document ID for a clipped browser tab.
func TabDocumentID(contentSHA256 string) string {
	if len(contentSHA256) > 32 {
		contentSHA256 = contentSHA256[:32]
	}
	return "clip:" + contentSHA256
}

// TabIngestInput is the metadata of a POST /v1/ingest-tab request (large html/markdown stay outside WASM).
type TabIngestInput struct {
	URL             any    `json:"url"`
	CollectionID    any    `json:"collectionId"`
	Title           any    `json:"title"`
	HasMarkdown     bool   `json:"hasMarkdown"`
	OnlyMainContent any    `json:"onlyMainContent"`
	UserID          string `json:"userId"`
	IsPrivate       bool   `json:"isPrivate"`
}

// TabIngestPlan is the validated plan for POST /v1/ingest-tab.
type TabIngestPlan struct {
	OK          bool                 `json:"ok"`
	Refusal     *callerinput.Refusal `json:"refusal,omitempty"`
	URL         string               `json:"url,omitempty"`
	Visibility  string               `json:"visibility,omitempty"`
	Collection  tenant.Collection    `json:"collection,omitempty"`
	ContentType string               `json:"contentType,omitempty"`
	Title       string               `json:"title,omitempty"`
	WholePage   bool                 `json:"wholePage,omitempty"`
	PageIDInput string               `json:"pageIdInput,omitempty"`
}

// PlanTabIngest validates a clipped browser tab request and resolves its collection and page-ID hash input.
func PlanTabIngest(in TabIngestInput) TabIngestPlan {
	rawURL := callerinput.Text(in.URL)
	cleanURL, ok := NormalizeTabURL(rawURL)
	if !ok {
		return TabIngestPlan{Refusal: &callerinput.Refusal{Status: 400, Code: "invalid_url", Message: "Valid http(s) tab url required"}}
	}
	visibility := "public"
	if in.IsPrivate {
		visibility = "private"
	}
	colName := callerinput.Text(in.CollectionID)
	if colName == "" {
		colName = DefaultTabCollection
	}
	col, refusal := tenant.ResolveCollection(colName, in.UserID, in.IsPrivate)
	if refusal != nil {
		return TabIngestPlan{Refusal: refusal}
	}
	contentType := "text/html"
	if in.HasMarkdown {
		contentType = "text/markdown"
	}
	wholePage := false
	if b, ok := in.OnlyMainContent.(bool); ok && !b {
		wholePage = true
	}
	pageIDInput := cleanURL
	if in.IsPrivate {
		pageIDInput = tenant.User(in.UserID) + ":" + cleanURL
	}
	return TabIngestPlan{
		OK:          true,
		URL:         cleanURL,
		Visibility:  visibility,
		Collection:  col,
		ContentType: contentType,
		Title:       callerinput.Text(in.Title),
		WholePage:   wholePage,
		PageIDInput: pageIDInput,
	}
}

// TabIngestFinishInput holds the rendered tab metadata and hashes for FinishTabIngest.
type TabIngestFinishInput struct {
	URL             string `json:"url"`
	PageTitle       string `json:"pageTitle"`
	Description     string `json:"description"`
	HasMarkdown     bool   `json:"hasMarkdown"`
	ContentSHA256   string `json:"contentSha256"`
	PageIDSHA256    string `json:"pageIdSha256"`
	CollectionID    string `json:"collectionId"`
	Visibility      string `json:"visibility"`
	UserID          string `json:"userId"`
	IsPrivate       bool   `json:"isPrivate"`
	PipelineVersion int    `json:"pipelineVersion"`
}

// TabIngestFinished holds the storage key, search index IDs, and response envelope fields (excluding large markdown).
type TabIngestFinished struct {
	OK         bool                 `json:"ok"`
	Refusal    *callerinput.Refusal `json:"refusal,omitempty"`
	Title      string               `json:"title,omitempty"`
	R2Key      string               `json:"r2Key,omitempty"`
	DocumentID string               `json:"documentId,omitempty"`
	PageID     string               `json:"pageId,omitempty"`
	Body       map[string]any       `json:"body,omitempty"`
}

// FinishTabIngest validates rendered tab output and computes the R2 key, index IDs, and response envelope.
func FinishTabIngest(in TabIngestFinishInput) (TabIngestFinished, error) {
	if !in.HasMarkdown {
		return TabIngestFinished{Refusal: &callerinput.Refusal{Status: 400, Code: "empty_content", Message: "Clipped tab produced empty Markdown"}}, nil
	}
	title := in.PageTitle
	if title == "" {
		title = in.URL
	}
	obj := storagekeys.Object{Kind: "derived", Version: in.PipelineVersion, Format: "markdown", SHA256: in.ContentSHA256}
	if in.IsPrivate {
		u := in.UserID
		obj.UserID = &u
	}
	r2Key, err := storagekeys.Key(obj)
	if err != nil {
		return TabIngestFinished{}, err
	}
	pageID := in.PageIDSHA256
	if len(pageID) > 32 {
		pageID = pageID[:32]
	}
	body := map[string]any{
		"ok":              true,
		"url":             in.URL,
		"title":           title,
		"collectionId":    in.CollectionID,
		"visibility":      in.Visibility,
		"contentSha256":   in.ContentSHA256,
		"pipelineVersion": in.PipelineVersion,
	}
	if in.Description != "" {
		body["description"] = in.Description
	}
	return TabIngestFinished{
		OK:         true,
		Title:      title,
		R2Key:      r2Key,
		DocumentID: TabDocumentID(in.ContentSHA256),
		PageID:     pageID,
		Body:       body,
	}, nil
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
