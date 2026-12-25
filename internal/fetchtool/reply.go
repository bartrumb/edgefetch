package fetchtool

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// net/http has names for these, but the WebAssembly build must not pull it in.
const (
	statusPaymentRequired = 402
	statusForbidden       = 403
	statusNotFound        = 404
	statusUnprocessable   = 422
	statusTooManyRequests = 429
)

// LargeTextHint tells a caller how to read a file that the hub keeps in parts.
const LargeTextHint = "This file is too large to return whole. Page it with read_artifact, or find text and records with search_artifact, using artifactId."

const inlineCapHint = "Output is cut for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true."

// Result is what the reply depends on of a crawl.Result.
type Result struct {
	ID                  string            `json:"id"`
	URL                 string            `json:"url"`
	FinalURL            string            `json:"finalUrl"`
	Kind                string            `json:"kind"`
	Outcome             string            `json:"outcome"`
	BlockedReason       string            `json:"blockedReason"`
	BlockedPhase        string            `json:"blockedPhase"`
	BlockedAddressClass string            `json:"blockedAddressClass"`
	Problem             string            `json:"problem"`
	Status              int               `json:"status"`
	ContentType         string            `json:"contentType"`
	ETag                string            `json:"etag"`
	Bytes               int               `json:"bytes"`
	Headers             json.RawMessage   `json:"headers"`
	PaymentHeaders      map[string]string `json:"paymentHeaders"`
	WAF                 json.RawMessage   `json:"waf"`
	RetryAfter          string            `json:"retryAfter"`
	Truncated           bool              `json:"truncated"`
	BodyOmitted         bool              `json:"bodyOmitted"`
	Artifact            struct {
		BlobSHA256 string `json:"blobSha256"`
	} `json:"artifact"`
	ArtifactSet struct {
		ID    string `json:"id"`
		Chars int    `json:"chars"`
	} `json:"artifactSet"`

	// BodyLength is in the units in which the hub counts text. Body is the start of the text of a page that failed, and
	// empty for other pages. A new body among the changes replaces only that start.
	BodyLength int    `json:"bodyLength"`
	Body       string `json:"body"`
}

// Reply is how the raw reply of a node reads for a client.
type Reply struct {
	// Changes holds the fields to set in each result, in the order of the results. Null removes the field. The hub
	// cuts a body at `nextOffset` and sets `nextOffset` to where it cut.
	Changes []map[string]any `json:"changes"`
	Summary map[string]any   `json:"summary,omitempty"`
	Fields  map[string]any   `json:"fields"` // for the reply itself
	IsError bool             `json:"isError"`
}

// Finish turns the reply of a node to p into the reply for the client. The hub puts p.Refused back in its places.
func (p Plan) Finish(status int, results []Result, summary map[string]any, now time.Time) Reply {
	auto := map[string]bool{}
	for _, r := range p.Requests {
		auto[r.ID] = r.KindAuto
	}
	reply := Reply{Changes: make([]map[string]any, len(results)), Fields: map[string]any{"httpStatus": status}, IsError: status >= 400}
	moved := map[string]int{}
	for i, r := range results {
		c := r.change(auto[r.ID], p, now)
		if !p.IncludeBody {
			for _, field := range []string{"body", "bodyEncoding", "bodyOriginalChars", "bodyPreviewTruncated"} {
				c[field] = nil
			}
		}
		if outcome, ok := c["outcome"].(string); ok {
			moved[cmp.Or(r.Outcome, "error")]--
			moved[outcome]++
		}
		reply.Changes[i] = c
	}
	for outcome, n := range refusedOutcomes(p.Refused) {
		moved[outcome] += n
	}
	reply.Summary = adjust(summary, moved, len(p.Refused))
	maps.Copy(reply.Fields, p.Notes)
	if !p.Batch && len(results) == 1 {
		reply.single(results[0])
	}
	reply.Fields["ok"] = !reply.IsError
	return reply
}

// RawFallback formats a non-JSON reply envelope without pulling up to 16 MiB raw text across the WASM boundary.
func (p Plan) RawFallback(status int, via string) Reply {
	return Reply{
		IsError: status >= 400,
		Fields: map[string]any{
			"via":        via,
			"httpStatus": status,
		},
	}
}

// single repeats the outcome of the only page at the top of the reply.
func (reply *Reply) single(r Result) {
	c := reply.Changes[0]
	outcome := r.Outcome
	if changed, ok := c["outcome"].(string); ok {
		outcome = changed
	}
	if outcome == "dns_not_found" {
		reply.IsError = true
		maps.Copy(reply.Fields, map[string]any{
			"outcome": outcome, "error": outcome, "retryable": false, "message": classify.DNSNotFoundMessage, "httpStatus": statusUnprocessable,
		})
	}
	if outcome == "blocked" {
		reply.IsError = true
		if r.Status == 0 || r.Status == statusForbidden {
			reply.Fields["httpStatus"] = statusForbidden
		}
	}
	if r.Status > 0 && c["status"] != 0 {
		reply.Fields["originStatus"] = r.Status
	}
	if r.Status == 304 {
		reply.Fields["revalidated"] = true
	}
	if outcome != "blocked" {
		etag, _ := c["etag"].(string)
		if etag = cmp.Or(strings.TrimSpace(etag), strings.TrimSpace(r.ETag)); etag != "" {
			reply.Fields["etag"] = etag
		}
	}
	if nextCall, ok := c["nextCall"]; ok && nextCall != nil {
		reply.Fields["nextCall"] = nextCall
	}
	if why := c["blocked"]; why != nil && (outcome == "blocked" || outcome == "skip") {
		reply.Fields["blocked"] = why
		if outcome == "blocked" {
			reply.Fields["outcome"] = outcome
			if whyMap, ok := why.(map[string]any); ok {
				if reason, _ := whyMap["reason"].(string); reason != "" && reply.Fields["error"] == nil {
					reply.Fields["error"] = reason
				}
				if reply.Fields["retryable"] == nil {
					reply.Fields["retryable"] = whyMap["retryable"] == true
				}
				if msg, _ := whyMap["message"].(string); msg != "" && reply.Fields["message"] == nil {
					reply.Fields["message"] = msg
				}
			}
		}
	}
	if reply.IsError && outcome != "" && reply.Fields["outcome"] == nil {
		reply.Fields["outcome"] = outcome
	}
	if !reply.IsError && outcome == "ok" && (mediaType(r.ContentType) == "text/html" || mediaType(r.ContentType) == "application/xhtml+xml") {
		reply.Fields["hint"] = "Raw HTML returned; prefer scrape (1-15 URLs) or extract (query-ranked passages) for clean main-content Markdown and metadata."
	}
}

func refusedOutcomes(refused []Refusal) map[string]int {
	out := map[string]int{}
	for range refused {
		out["blocked"]++
	}
	return out
}

func adjust(summary map[string]any, moved map[string]int, refused int) map[string]any {
	if summary == nil {
		return nil
	}
	counts := map[string]any{}
	if old, ok := summary["byOutcome"].(map[string]any); ok {
		maps.Copy(counts, old)
	}
	for outcome, n := range moved {
		if n == 0 {
			continue
		}
		before, _ := counts[outcome].(float64)
		if after := int(before) + n; after > 0 {
			counts[outcome] = after
		} else {
			delete(counts, outcome)
		}
	}
	out := maps.Clone(summary)
	out["byOutcome"] = counts
	if total, ok := summary["total"].(float64); ok {
		out["total"] = int(total) + refused
	}
	return out
}

// change returns the fields of a result that read differently for a client.
func (r Result) change(autoKind bool, p Plan, now time.Time) map[string]any {
	c := map[string]any{}
	if problem := classify.ScrubResolverIP(r.Problem); problem != r.Problem {
		r.Problem, c["problem"] = problem, problem
	}
	r.filterHeaders(c)
	if r.Status == 304 {
		c["originStatus"] = 304
		c["revalidated"] = true
	}
	if r.Artifact.BlobSHA256 != "" {
		c["artifactId"] = r.Artifact.BlobSHA256
	}
	before := r.Outcome
	r.correctOutcome(autoKind, c)
	if redirect := jobs.AnalyzeURLRedirect(r.URL, r.FinalURL); redirect.Redirected {
		c["redirected"] = true
		if redirect.RedirectNote != "" {
			c["redirectNote"] = redirect.RedirectNote
		}
		if redirect.FiltersMayBeLost {
			c["filtersMayBeLost"] = true
		}
	}
	if r.Outcome != "ok" || r.Status == statusForbidden {
		r.explainFailure(c, now)
	}
	if r.Outcome != before {
		c["outcome"] = r.Outcome
	}
	if body, removed := c["body"]; !removed || body != nil {
		r.page(c, p)
	}
	return c
}

func (r Result) filterHeaders(c map[string]any) {
	if len(r.Headers) == 0 || string(r.Headers) == "null" {
		return
	}
	var headers map[string]string
	_ = json.Unmarshal(r.Headers, &headers)
	for k, v := range headers {
		if strings.EqualFold(k, "etag") {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				c["etag"] = trimmed
			}
			break
		}
	}
	safe := extract.FilterSafeResponseHeaders(headers)
	if currency := headers[extract.CartCurrencyHeader]; currency != "" {
		if safe == nil {
			safe = map[string]string{}
		}
		safe[extract.CartCurrencyHeader] = currency
	}
	if safe == nil {
		c["headers"] = nil
	} else if !maps.Equal(safe, headers) {
		c["headers"] = safe
	}
}

// correctOutcome gives results of nodes the outcome that says most to a caller.
func (r *Result) correctOutcome(autoKind bool, c map[string]any) {
	arrived := r.Status >= 200 && r.Status < 300
	switch {
	case r.Status == statusNotFound && (r.Outcome == "gone" || r.Outcome == "error"):
		r.Outcome = "not_found"
	case arrived && r.Outcome == "error" && r.Truncated: // the start of a long file
		r.Outcome, r.Problem, c["problem"] = "ok", "", nil
	case arrived && r.Outcome == "skip" && autoKind && (r.BodyLength > 0 || r.Artifact.BlobSHA256 != "") && isText(r.ContentType):
		// The kind was our guess, so a different kind of text is what the caller wants.
		r.Outcome, r.Problem, c["problem"] = "ok", "", nil
	case arrived && r.Outcome == "skip" && r.Kind == "feed" && (r.BodyLength > 0 || r.Artifact.BlobSHA256 != "") && isXMLAccept(r.ContentType):
		// Explicit kind="feed" on an RSS/Atom/XML endpoint that returned valid XML.
		r.Outcome, r.Problem, c["problem"] = "ok", "", nil
	}
	if autoKind && r.Outcome == "ok" && r.Kind == "page" {
		if isJSONType(r.ContentType) {
			c["kind"] = "json"
		} else if mt := mediaType(r.ContentType); mt != "text/html" && mt != "application/xhtml+xml" && isText(r.ContentType) {
			c["kind"] = "text"
		}
	}
	if r.Outcome == "skip" && strings.TrimSpace(r.Problem) == "" {
		r.Problem = fmt.Sprintf("HTTP %d skipped", r.Status)
		if arrived {
			if autoKind {
				r.Problem = fmt.Sprintf("non-text content-type %q skipped during auto-detection (set kind=\"text\" to force text decoding, or use scrape with formats:[\"rawBase64\"] for binary assets)",
					cmp.Or(r.ContentType, "unknown"))
			} else {
				r.Problem = fmt.Sprintf("non-HTML content-type %q skipped for kind=\"page\" (omit kind to auto-detect, or set kind=\"text\" / \"json\")",
					cmp.Or(r.ContentType, "unknown"))
			}
		}
		c["problem"] = r.Problem
	}
}

func mediaType(contentType string) string {
	kind, _, _ := strings.Cut(contentType, ";")
	return strings.ToLower(strings.TrimSpace(kind))
}

func isJSONType(contentType string) bool {
	sub, ok := strings.CutPrefix(mediaType(contentType), "application/")
	return ok && (sub == "json" || strings.HasSuffix(sub, "+json"))
}

func isText(contentType string) bool {
	kind := mediaType(contentType)
	if strings.HasPrefix(kind, "text/") || isJSONType(kind) || strings.HasSuffix(kind, "+xml") {
		return true
	}
	sub, _ := strings.CutPrefix(kind, "application/")
	return slices.Contains([]string{"xml", "yaml", "x-yaml", "toml", "csv", "sql", "graphql", "javascript", "x-javascript", "ecmascript", "jsonl", "x-ndjson"}, sub)
}

// A crawler behind some proxies gets this page instead of a refused redirect.
var forbiddenRedirect = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^\s*forbidden redirect target:`)
})

// Cloudflare's error pages show the address of the visitor, which is the node.
var visitorIP = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)(<span\b[^>]*\bid=["']?cf-footer-ip["']?[^>]*>)[^<]{1,80}(</span>)`)
})

// explainFailure says why a page did not arrive and what the caller can do about it.
func (r *Result) explainFailure(c map[string]any, now time.Time) {
	proxyRefusal := r.Status == statusForbidden && r.BodyLength <= 512 && forbiddenRedirect().MatchString(r.Body)
	if r.Outcome == "ok" && !proxyRefusal {
		return
	}
	switch {
	case !proxyRefusal && classify.IsDNSNotFound(r.Outcome, r.Problem):
		r.Outcome = "dns_not_found"
		maps.Copy(c, map[string]any{
			"error": r.Outcome, "retryable": false, "message": classify.DNSNotFoundMessage,
			"problem": cmp.Or(r.Problem, classify.DNSNotFoundMessage), "blocked": nil, "body": nil,
		})
	case !proxyRefusal && (classify.IsSchemeDowngrade(r.Outcome, r.Problem) || r.BlockedReason == "scheme_downgrade"):
		r.block(c, "scheme_downgrade", classify.SchemeDowngradeMessage)
	case proxyRefusal, r.BlockedReason == "ssrf", classify.IsNotPublicTarget(r.Outcome, r.Problem):
		r.block(c, "ssrf", classify.SSRFBlockedMessage)
		c["status"] = 0
	default:
		r.explainRefusal(c, now)
	}
}

// block describes a page that the node refused to read. Nothing that came with the refusal is for the caller.
func (r *Result) block(c map[string]any, reason, message string) {
	r.Outcome = "blocked"
	blocked := map[string]any{"reason": reason, "retryable": false, "message": message}
	if reason == "ssrf" {
		if phase := strings.TrimSpace(r.BlockedPhase); phase != "" {
			blocked["phase"] = phase
		}
		if cls := strings.TrimSpace(r.BlockedAddressClass); cls != "" {
			blocked["addressClass"] = cls
		}
	}
	maps.Copy(c, map[string]any{
		"blockedReason": reason, "problem": message, "blocked": blocked,
		"body": nil, "artifact": nil, "artifactId": nil,
	})
}

// explainRefusal is for a page that the site itself did not give.
func (r *Result) explainRefusal(c map[string]any, now time.Time) {
	challenged := len(r.WAF) > 0 && string(r.WAF) != "null"
	if !challenged && r.Status != statusPaymentRequired && r.Outcome != "payment_required" {
		if waf := classify.ClassifyWAFAndChallengeFull(classify.WAFChallengeInput{Status: r.Status, RawHTML: r.Body}); waf != nil {
			challenged, c["waf"] = true, waf
		}
	}
	if !challenged && r.Outcome != "challenge" && (r.Status == statusTooManyRequests || r.Outcome == "rate_limited") {
		c["rateLimited"] = true
	}
	if blocked := BlockedInfo(r.URL, r.Outcome, r.Problem, r.Status, r.RetryAfter, r.PaymentHeaders, r.Body, now); blocked != nil {
		c["blocked"] = blocked
	}
	if body := visitorIP().ReplaceAllString(r.Body, "${1}[redacted]${2}"); body != r.Body {
		c["body"] = body
		r.BodyLength += len(body) - len(r.Body)
	}
}

// page describes the part of the body that the reply shows, and where the rest is.
func (r Result) page(c map[string]any, p Plan) {
	whole, shown := r.BodyLength, min(r.BodyLength, p.InlineChars)
	if !p.IncludeBody {
		shown = 0
	}
	artifactID := r.Artifact.BlobSHA256
	if r.ArtifactSet.ID != "" && r.Truncated {
		artifactID = r.ArtifactSet.ID
	}
	switch {
	case r.ArtifactSet.ID != "" && r.Truncated:
		// The body is only the start of a long file that the hub keeps whole. Offsets count in all of it.
		whole = r.ArtifactSet.Chars
		c["artifactId"], c["hint"] = r.ArtifactSet.ID, LargeTextHint
		if !p.IncludeBody {
			c["bodyOmitted"] = true
		}
	case shown == 0: // left out by the node or on request
		if !p.IncludeBody {
			c["bodyOmitted"] = true
			hasBody := artifactID != "" && (whole > 0 || r.Bytes > 0 || r.BodyOmitted)
			c["hasMore"] = hasBody
			if hasBody {
				c["offset"], c["nextOffset"] = 0, 0
				c["nextCall"] = map[string]any{
					"tool":      "read_artifact",
					"arguments": map[string]any{"artifactId": artifactID, "offset": 0},
				}
			}
			return
		}
		if r.Artifact.BlobSHA256 != "" && (whole > 0 || r.Bytes > 0 || r.BodyOmitted) {
			c["offset"], c["nextOffset"], c["hasMore"] = 0, 0, true
			c["nextCall"] = map[string]any{
				"tool":      "read_artifact",
				"arguments": map[string]any{"artifactId": r.Artifact.BlobSHA256, "offset": 0},
			}
		}
		return
	case shown == whole:
		return
	default:
		c["truncated"] = true
		if r.Artifact.BlobSHA256 != "" {
			c["hint"] = inlineCapHint
		}
	}
	c["offset"], c["nextOffset"], c["hasMore"] = 0, shown, true
	c["bodyOriginalChars"], c["bodyPreviewTruncated"] = whole, true
	if artifactID != "" {
		c["nextCall"] = map[string]any{
			"tool":      "read_artifact",
			"arguments": map[string]any{"artifactId": artifactID, "offset": shown},
		}
	}
}

// BlockedInfo is the `blocked` detail of a page that did not arrive: what stopped it and what to try instead.
func BlockedInfo(
	address, outcome, problem string, status int, retryAfter string, paymentHeaders map[string]string, body string, now time.Time,
) map[string]any {
	var known map[string]any
	if b := jobs.BuildBlockedInfo(address, outcome, problem, status, paymentHeaders, body); b != nil {
		if raw, err := json.Marshal(b); err == nil {
			_ = json.Unmarshal(raw, &known)
		}
	}
	return classify.RefineBlockedInfoMap(classify.RefineBlockedMapInput{
		URL: address, Outcome: outcome, Problem: problem, Status: status,
		RetryAfter: retryAfterSeconds(strings.TrimSpace(retryAfter), now), BaseBlocked: known, NowMs: now.UnixMilli(),
	})
}

// retryAfterSeconds turns a Retry-After value (seconds or an HTTP date) into whole seconds from now.
func retryAfterSeconds(v string, now time.Time) string {
	if v == "" {
		return ""
	}
	if _, err := strconv.Atoi(v); err == nil {
		return v
	}
	for _, layout := range []string{time.RFC1123, time.RFC850, time.ANSIC} {
		if t, err := time.Parse(layout, v); err == nil {
			return strconv.Itoa(int(max(0, t.Sub(now)/time.Second)))
		}
	}
	return ""
}
