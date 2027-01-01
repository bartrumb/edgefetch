// Package artifactpage reads what a caller of read_artifact asks for and cuts the page out of a stored text.
package artifactpage

import (
	"math"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

const (
	defaultLimit = 65_536
	maxLimit     = 1 << 20
)

// Kind is what an artifact ID names.
type Kind string

const (
	Body     Kind = "body"     // a stored body
	Markdown Kind = "markdown" // Markdown stored under the hash of its text
	Set      Kind = "set"      // a large download in parts
)

// Failure is a hub-level refusal returned by artifact reads and searches.
type Failure struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status"`
	Via     string `json:"via,omitempty"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// NotFound is the standard 404 answer when an artifact or set is missing or expired.
var NotFound = Failure{
	OK:      false,
	Status:  404,
	Via:     "hub",
	Error:   "artifact_not_found",
	Message: "Artifact was not found or has expired.",
}

// InvalidID is the answer to an ID of another form.
var InvalidID = callerinput.Refusal{
	Status: 400, Code: "invalid_artifact_id",
	Message: "artifactId must be a 64-character lowercase hex SHA-256 (or md:<sha256> for derived Markdown, set:<sha256> for a large download).",
}

// ReadID reads an artifact ID. ok is false when it has no valid form.
func ReadID(id string) (kind Kind, sha string, ok bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	kind, sha = Body, id
	if rest, found := strings.CutPrefix(id, "md:"); found {
		kind, sha = Markdown, rest
	} else if rest, found := strings.CutPrefix(id, artifactset.IDPrefix); found {
		kind, sha = Set, rest
	}
	return kind, sha, artifactset.IsSHA256(sha)
}

// Limit is the page size for what a caller asked for, where 0 is the default.
func Limit(asked int) int {
	if asked == 0 {
		asked = defaultLimit
	}
	return min(max(asked, 1), maxLimit)
}

// Page is the place of one page in a text.
type Page struct {
	Start int `json:"start"`
	End   int `json:"end"`
	// Next is where the next page starts, nil at the end of the text.
	Next *int `json:"next"`
}

// Cut places a page in a text of total units. splits reports whether a cut before unit i would divide a character: a
// page never does, so it may start one character earlier, and ends earlier unless it would then be empty.
func Cut(total, offset, limit int, splits func(i int) bool) Page {
	inside := func(i int) bool { return i > 0 && i < total && splits(i) }
	p := Page{Start: min(max(offset, 0), total)}
	for inside(p.Start) {
		p.Start--
	}
	p.End = min(total, p.Start+limit)
	if inside(p.End) {
		for p.End > p.Start && inside(p.End) {
			p.End--
		}
		if p.End == p.Start {
			for p.End++; inside(p.End); p.End++ {
			}
		}
	}
	if p.End < total {
		p.Next = &p.End
	}
	return p
}

// Refusals of a content or format parameter that names nothing the hubs serve.
var (
	InvalidContent = callerinput.Refusal{Status: 400, Code: "invalid_content", Message: "content must be raw or markdown."}
	InvalidFormat  = callerinput.Refusal{Status: 400, Code: "invalid_format", Message: "format must be json, text, raw or markdown."}
)

// ContentChoice is what the content and format parameters of GET /v1/artifacts/<id> ask for.
type ContentChoice struct {
	// Form is "raw", "markdown", or empty for the form the artifact was stored in.
	Form string
	// JSON is true when format asks for a JSON reply.
	JSON bool
}

// ReadContentChoice reads the content and format parameters, where an empty value is an absent one. content names the
// form of the text. format names the encoding of the reply (json or text) or, for callers from before content
// existed, the form of the text; content wins when both name a form. Any other value is refused, so that a caller
// is never handed one form of an artifact labelled as another.
func ReadContentChoice(content, format string) (ContentChoice, *callerinput.Refusal) {
	content, format = strings.TrimSpace(content), strings.TrimSpace(format)
	var choice ContentChoice
	switch format {
	case "", "text":
	case "json":
		choice.JSON = true
	case "raw", "markdown":
		choice.Form = format
	default:
		return ContentChoice{}, &InvalidFormat
	}
	switch content {
	case "":
	case "raw", "markdown":
		choice.Form = content
	default:
		return ContentChoice{}, &InvalidContent
	}
	return choice, nil
}

// StoredForm reduces a requested format to the form of text it names: "raw", "markdown", or empty for any other value.
func StoredForm(format string) string {
	switch f := strings.ToLower(strings.TrimSpace(format)); f {
	case "raw", "markdown":
		return f
	}
	return ""
}

// HTTPRequest holds the query parameters and caller metadata of GET /v1/artifacts/<id>.
type HTTPRequest struct {
	BlobSHA256 string            `json:"blobSha256"`
	Query      map[string]string `json:"query"`
	Accept     string            `json:"accept"`
	UserID     string            `json:"userId"`
	HasBucket  bool              `json:"hasBucket"`
}

// HTTPPlan is the validated plan or early refusal for GET /v1/artifacts/<id>.
type HTTPPlan struct {
	OK           bool           `json:"ok"`
	Status       int            `json:"status,omitempty"`
	Body         map[string]any `json:"body,omitempty"`
	IsPrivate    bool           `json:"isPrivate"`
	CacheControl string         `json:"cacheControl"`
	Visibility   string         `json:"visibility,omitempty"`
	Retention    string         `json:"retention,omitempty"`
	Format       string         `json:"format,omitempty"`
	WantsJSON    bool           `json:"wantsJson"`
	Offset       *float64       `json:"offset,omitempty"`
	Limit        *float64       `json:"limit,omitempty"`
}

// OpenHTTP parses query parameters, visibility/privacy policy, and ID validation for GET /v1/artifacts/<id>.
func OpenHTTP(req HTTPRequest) HTTPPlan {
	oneOf := func(name string, values ...string) string {
		v := req.Query[name]
		for _, want := range values {
			if v == want {
				return v
			}
		}
		return ""
	}
	visibility := oneOf("visibility", "private", "public")
	isPrivate := (req.UserID != "" && tenant.User(req.UserID) != "owner") || visibility == "private"
	cacheControl := "no-store"
	if isPrivate {
		cacheControl = "private, no-store"
	}
	refuse := func(status int, code string) HTTPPlan {
		body := map[string]any{"error": code}
		if isPrivate {
			body["visibility"] = "private"
		}
		return HTTPPlan{OK: false, Status: status, Body: body, IsPrivate: isPrivate, CacheControl: cacheControl}
	}
	if !req.HasBucket {
		return refuse(503, "artifacts_not_configured")
	}
	stripped := req.BlobSHA256
	if rest, ok := strings.CutPrefix(stripped, "md:"); ok {
		stripped = rest
	} else if rest, ok := strings.CutPrefix(stripped, artifactset.IDPrefix); ok {
		stripped = rest
	}
	if !artifactset.IsSHA256(stripped) {
		return refuse(400, "invalid_blob_sha256")
	}
	retention := oneOf("retention", "stored", "transient")
	choice, refusal := ReadContentChoice(req.Query["content"], req.Query["format"])
	if refusal != nil {
		plan := refuse(refusal.Status, refusal.Code)
		plan.Body["message"] = refusal.Message
		return plan
	}
	format := choice.Form
	wantsJSON := choice.JSON || strings.Contains(strings.ToLower(req.Accept), "application/json")
	parseNum := func(name string) *float64 {
		raw, present := req.Query[name]
		if !present {
			return nil
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			z := 0.0
			return &z
		}
		f, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil
		}
		return &f
	}
	return HTTPPlan{
		OK:           true,
		IsPrivate:    isPrivate,
		CacheControl: cacheControl,
		Visibility:   visibility,
		Retention:    retention,
		Format:       format,
		WantsJSON:    wantsJSON,
		Offset:       parseNum("offset"),
		Limit:        parseNum("limit"),
	}
}

// DownloadHeadersInput holds the page metadata needed to build sandboxed plain-text download headers.
type DownloadHeadersInput struct {
	BlobSHA256      string `json:"blobSha256"`
	CacheControl    string `json:"cacheControl"`
	TotalBytes      int    `json:"totalBytes"`
	TotalChars      int    `json:"totalChars"`
	HasMore         bool   `json:"hasMore"`
	SourceTruncated bool   `json:"sourceTruncated"`
	NextOffset      *int   `json:"nextOffset"`
}

// DownloadHeaders returns the sandboxed plain-text download headers for GET /v1/artifacts/<id>.
func DownloadHeaders(in DownloadHeadersInput) map[string]string {
	fname := strings.Replace(in.BlobSHA256, ":", "-", 1)
	if len(fname) > 16 {
		fname = fname[:16]
	}
	headers := map[string]string{
		"content-type":            "text/plain; charset=utf-8",
		"cache-control":           in.CacheControl,
		"x-content-type-options":  "nosniff",
		"content-security-policy": "sandbox",
		"content-disposition":     `attachment; filename="` + fname + `.txt"`,
		"x-artifact-total-bytes":  strconv.Itoa(in.TotalBytes),
		"x-artifact-total-chars":  strconv.Itoa(in.TotalChars),
		"x-artifact-has-more":     strconv.FormatBool(in.HasMore),
	}
	if in.SourceTruncated {
		headers["x-artifact-source-truncated"] = "true"
	}
	if in.NextOffset != nil {
		headers["x-artifact-next-offset"] = strconv.Itoa(*in.NextOffset)
	}
	return headers
}
