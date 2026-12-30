package classify

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func headerGet(header map[string][]string, key string) string {
	if len(header) == 0 {
		return ""
	}
	if vals, ok := header[key]; ok && len(vals) > 0 {
		return vals[0]
	}
	for k, vals := range header {
		if len(vals) > 0 && strings.EqualFold(k, key) {
			return vals[0]
		}
	}
	return ""
}

func headerValues(header map[string][]string, key string) []string {
	if len(header) == 0 {
		return nil
	}
	var out []string
	for k, vals := range header {
		if strings.EqualFold(k, key) {
			out = append(out, vals...)
		}
	}
	return out
}

// Kind identifies what resource shape the caller expects from a URL.
type Kind string

const (
	KindFeed    Kind = "feed"    // Structured JSON product feed (`{"products": [...]}`)
	KindJSON    Kind = "json"    // Any valid 2xx JSON document
	KindPage    Kind = "page"    // Individual HTML or Markdown document (`text/markdown` / `text/html`, 404/410 -> `gone`)
	KindText    Kind = "text"    // Auxiliary HTML, Markdown, or XML document (e.g., sitemap or llms.txt)
	KindCatalog Kind = "catalog" // Full-catalog HTML page where non-2xx fails the host batch
	KindScrape  Kind = "scrape"  // Universal smart scrape (HTML, Markdown, PDF, JSON, or XML -> Markdown + metadata)
	KindRender  Kind = "render"  // Headless Chromium JS-rendered HTML document (`browser-v1`)
	KindPDF     Kind = "pdf"     // PDF document (`%PDF-` extracted via poppler `pdftotext` or pure-Go fallback)
	KindBinary  Kind = "binary"  // Binary resource returned as `bodyBase64` + `sha256`
)

// Outcome describes how the crawler and caller should act on an HTTP response.
type Outcome string

const (
	OutcomeOK              Outcome = "ok"
	OutcomeChallenge       Outcome = "challenge"        // Edge anti-bot challenge (`cf-mitigated`) — never retried
	OutcomeStop            Outcome = "stop"             // Origin answered 403 or 503 — halt remaining URLs for this host
	OutcomeRateLimited     Outcome = "rate_limited"     // Origin answered HTTP 429 (no WAF challenge) on any kind — halts remaining URLs for this host
	OutcomePaymentRequired Outcome = "payment_required" // Origin answered HTTP 402 (e.g. x402 / Monetization Gateway) — halt host, never auto-pay
	OutcomeNotFound        Outcome = "not_found"        // Document answered HTTP 404
	OutcomeGone            Outcome = "gone"             // Document answered HTTP 410
	OutcomeDNSNotFound     Outcome = "dns_not_found"    // Domain does not exist in DNS (NXDOMAIN) — never retried
	OutcomeBlockedSSRF     Outcome = "blocked_ssrf"     // Target or redirect blocked by SSRF policy — never retried
	OutcomeTooLarge        Outcome = "too_large"        // Origin answered 2xx but the body is over the size cap — never retried
	OutcomeSkip            Outcome = "skip"             // Non-200 or non-HTML/Markdown page that can be skipped without failing the host
	OutcomeError           Outcome = "error"            // Feed/transport failure
	OutcomeNotTried        Outcome = "not_tried"        // Left unsent because an earlier request stopped the host or timed out
)

// Classify evaluates status code, response headers, and body bytes to determine `(Outcome, problem)`.
//
// Note that Go `switch` cases do NOT fall through unless `fallthrough` is written explicitly, and multiple values
// can share one `case 403, 503:` branch cleanly.
func Classify(kind Kind, status int, header map[string][]string, body []byte) (Outcome, string) {
	if waf := ClassifyWAF(status, header, body); waf != nil {
		return OutcomeChallenge, waf.Summary
	}
	if status == 402 {
		return OutcomePaymentRequired, "http 402 payment required"
	}
	// A plain HTTP 429 (no WAF / edge challenge marker, handled above) is a rate limit on EVERY kind. Before this,
	// `feed`/`json`/`catalog` fell through to the generic non-2xx `error` branch and page-like kinds returned `stop`,
	// so worker-node results disagreed with the in-Worker container path (`rate_limited`) and outcome-keyed host
	// cooldowns/failover skipped node 429s.
	if status == 429 {
		return OutcomeRateLimited, "HTTP 429"
	}
	ok := status >= 200 && status <= 299

	switch kind {
	case KindText:
		switch status {
		case 403, 503:
			return OutcomeStop, fmt.Sprintf("HTTP %d", status)
		}
		if !ok {
			return OutcomeSkip, ""
		}
		return OutcomeOK, ""

	case KindCatalog:
		switch status {
		case 404:
			return OutcomeNotFound, fmt.Sprintf("HTTP %d", status)
		case 410:
			return OutcomeGone, fmt.Sprintf("HTTP %d", status)
		}
		if !ok {
			return OutcomeError, fmt.Sprintf("HTTP %d", status)
		}
		return OutcomeOK, ""

	case KindPage:
		switch status {
		case 403, 503:
			return OutcomeStop, fmt.Sprintf("HTTP %d", status)
		case 404:
			return OutcomeNotFound, ""
		case 410:
			return OutcomeGone, ""
		}
		ctLower := strings.ToLower(headerGet(header, "content-type"))
		isPageDoc := strings.Contains(ctLower, "text/html") ||
			strings.Contains(ctLower, "text/markdown") ||
			strings.Contains(ctLower, "text/x-markdown")
		if !ok || !isPageDoc {
			return OutcomeSkip, ""
		}
		return OutcomeOK, ""

	case KindJSON:
		switch status {
		case 404:
			return OutcomeNotFound, fmt.Sprintf("HTTP %d", status)
		case 410:
			return OutcomeGone, fmt.Sprintf("HTTP %d", status)
		}
		if !ok {
			return OutcomeError, fmt.Sprintf("HTTP %d", status)
		}
		if !json.Valid(body) {
			return OutcomeError, invalidJSONMessage(header)
		}
		return OutcomeOK, ""

	case KindScrape, KindRender:
		switch status {
		case 403, 503:
			return OutcomeStop, fmt.Sprintf("HTTP %d", status)
		case 404:
			return OutcomeNotFound, fmt.Sprintf("HTTP %d", status)
		case 410:
			return OutcomeGone, fmt.Sprintf("HTTP %d", status)
		}
		if !ok {
			return OutcomeError, fmt.Sprintf("HTTP %d", status)
		}
		return OutcomeOK, ""

	case KindPDF:
		switch status {
		case 403, 503:
			return OutcomeStop, fmt.Sprintf("HTTP %d", status)
		case 404:
			return OutcomeNotFound, fmt.Sprintf("HTTP %d", status)
		case 410:
			return OutcomeGone, fmt.Sprintf("HTTP %d", status)
		}
		if !ok {
			return OutcomeError, fmt.Sprintf("HTTP %d", status)
		}
		ct := strings.ToLower(headerGet(header, "content-type"))
		prefix := body
		if len(prefix) > 1024 {
			prefix = prefix[:1024]
		}
		if !strings.Contains(ct, "pdf") && !strings.Contains(string(prefix), "%PDF-") {
			return OutcomeError, fmt.Sprintf("not a PDF (%s)", ct)
		}
		return OutcomeOK, ""

	case KindBinary:
		switch status {
		case 403, 503:
			return OutcomeStop, fmt.Sprintf("HTTP %d", status)
		case 404:
			return OutcomeNotFound, fmt.Sprintf("HTTP %d", status)
		case 410:
			return OutcomeGone, fmt.Sprintf("HTTP %d", status)
		}
		if !ok {
			return OutcomeError, fmt.Sprintf("HTTP %d", status)
		}
		return OutcomeOK, ""
	}

	// Default (`KindFeed`): HTTP 2xx JSON object containing a top-level `"products"` array.
	switch status {
	case 404:
		return OutcomeNotFound, fmt.Sprintf("HTTP %d", status)
	case 410:
		return OutcomeGone, fmt.Sprintf("HTTP %d", status)
	}
	if !ok {
		return OutcomeError, fmt.Sprintf("HTTP %d", status)
	}

	var parsed any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return OutcomeError, invalidJSONMessage(header)
	}
	obj, isObj := parsed.(map[string]any)
	if !isObj {
		if parsed == nil {
			return OutcomeError, "feed is JSON null"
		}
		return OutcomeError, "no products array"
	}
	if _, isArr := obj["products"].([]any); !isArr {
		return OutcomeError, "no products array"
	}
	return OutcomeOK, ""
}

func invalidJSONMessage(header map[string][]string) string {
	ct := headerGet(header, "content-type")
	if ct == "" {
		ct = "null"
	}
	return fmt.Sprintf("not JSON (%s)", ct)
}

// IsAutoPageContentType reports whether a response `Content-Type` header should be accepted as `OutcomeOK` when a caller
// omitted an explicit `Kind` (`KindAuto == true`).
func IsAutoPageContentType(contentType string) bool {
	mediaType := strings.TrimSpace(strings.ToLower(contentType))
	if semi := strings.IndexByte(mediaType, ';'); semi >= 0 {
		mediaType = strings.TrimSpace(mediaType[:semi])
	}
	if mediaType == "" {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") && !strings.HasSuffix(mediaType, "+json") {
		return true
	}
	if mediaType == "image/svg+xml" {
		return true
	}
	if sub, ok := strings.CutPrefix(mediaType, "application/"); ok {
		if strings.HasSuffix(sub, "+json") || strings.HasSuffix(sub, "+xml") {
			return true
		}
		switch sub {
		case "json", "xml", "yaml", "x-yaml", "csv", "javascript", "x-javascript", "ecmascript", "x-ndjson", "jsonl", "toml", "sql", "graphql":
			return true
		}
	}
	return false
}

// ClassifyAuto evaluates `Classify` and promotes structured/text 2xx responses (`application/json`, `application/*+json`,
// `application/rss+xml`, `application/atom+xml`, `application/xml`, `text/xml`, `text/plain`, `text/markdown`) to
// `OutcomeOK` when `kindAuto` is true (or `kind == ""`).
func ClassifyAuto(kind Kind, kindAuto bool, status int, header map[string][]string, body []byte) (Outcome, string) {
	if kind == "" {
		kind = KindPage
		kindAuto = true
	}
	out, prob := Classify(kind, status, header, body)
	if kindAuto && kind == KindPage && out == OutcomeSkip && status >= 200 && status <= 299 {
		if IsAutoPageContentType(headerGet(header, "content-type")) {
			return OutcomeOK, ""
		}
	}
	return out, prob
}

// StopsHost reports whether `outcome` on `kind` should leave remaining queued URLs for the same host `not_tried`.
func StopsHost(kind Kind, o Outcome) bool {
	switch o {
	case OutcomeChallenge, OutcomeStop, OutcomeRateLimited, OutcomePaymentRequired:
		return true
	case OutcomeError:
		return kind == KindFeed || kind == KindJSON || kind == KindCatalog
	}
	return false
}

// DefaultAgentPageAccept negotiates Markdown for Agents first, falling back cleanly to HTML.
const DefaultAgentPageAccept = "text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, */*;q=0.7"

// DefaultHTMLFirstAccept requests HTML first for URLs matched by a site-specific HTML adapter.
const DefaultHTMLFirstAccept = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"

// NegotiatedMarkdownFallbackAccept asks for site-offered Markdown after a site HTML adapter returned nothing on 200 OK.
const NegotiatedMarkdownFallbackAccept = "text/markdown, text/x-markdown;q=0.9, text/html;q=0.1"

// maxJSONFamilyAcceptLen bounds a caller-requested `KindJSON` Accept header.
const maxJSONFamilyAcceptLen = 128

// IsJSONFamilyAccept reports whether `accept` is a bounded list of JSON media ranges that `KindJSON` may send verbatim:
// every comma-separated range is `application/json` or a structured-syntax `application/<vendor>+json` type (RFC 6839),
// optionally followed by `;q=` / `;` parameters. Vendor types matter for content negotiation: NIP-11 relays answer
// `application/nostr+json`, ActivityPub servers `application/activity+json`, and both return HTML to plain
// `application/json`. Anything else (wildcards, non-JSON types, control characters, overlong values) is rejected so
// `AcceptFor` falls back to `application/json` and no caller-controlled bytes reach the request header.
func IsJSONFamilyAccept(accept string) bool {
	accept = strings.TrimSpace(accept)
	if accept == "" || len(accept) > maxJSONFamilyAcceptLen {
		return false
	}
	for _, r := range accept {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	for _, part := range strings.Split(accept, ",") {
		media, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		media = strings.ToLower(strings.TrimSpace(media))
		if media != "application/json" {
			sub, ok := strings.CutPrefix(media, "application/")
			if !ok {
				return false
			}
			vendor, ok := strings.CutSuffix(sub, "+json")
			if !ok || vendor == "" || !isMediaTypeToken(vendor) {
				return false
			}
		}
		for _, p := range strings.Split(params, ";") {
			if p = strings.TrimSpace(p); p != "" && !isMediaTypeParam(p) {
				return false
			}
		}
	}
	return true
}

// isMediaTypeToken reports whether s uses only RFC 6838 restricted-name characters.
func isMediaTypeToken(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$&-^_.+", r):
		default:
			return false
		}
	}
	return true
}

// isMediaTypeParam reports whether p is a simple `name=value` media-type parameter with token characters only.
func isMediaTypeParam(p string) bool {
	name, value, ok := strings.Cut(p, "=")
	name = strings.ToLower(strings.TrimSpace(name))
	value = strings.ToLower(strings.TrimSpace(value))
	return ok && name != "" && value != "" && isMediaTypeToken(name) && isMediaTypeToken(value)
}

// AcceptFor validates `(kind, requestedAccept)` and returns the outbound `Accept` header value.
func AcceptFor(kind Kind, requested string) (string, error) {
	switch kind {
	case KindFeed:
		return "application/json", nil
	case KindJSON:
		if IsJSONFamilyAccept(requested) {
			return strings.TrimSpace(requested), nil
		}
		return "application/json", nil
	case KindPage:
		if requested == DefaultHTMLFirstAccept || requested == DefaultAgentPageAccept || requested == NegotiatedMarkdownFallbackAccept ||
			requested == "text/html" || requested == "text/markdown" || requested == "text/x-markdown" {
			return requested, nil
		}
		return DefaultAgentPageAccept, nil
	case KindCatalog:
		return "text/html", nil
	case KindRender:
		return "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8", nil
	case KindScrape:
		trimmed := strings.TrimSpace(requested)
		if trimmed != "" {
			if err := validateRawAccept(trimmed); err != nil {
				return "", err
			}
			return trimmed, nil
		}
		return DefaultAgentPageAccept, nil
	case KindPDF:
		return "application/pdf,*/*;q=0.8", nil
	case KindBinary:
		trimmed := strings.TrimSpace(requested)
		if trimmed != "" {
			if err := validateRawAccept(trimmed); err != nil {
				return "", err
			}
			return trimmed, nil
		}
		return "*/*", nil
	case KindText:
		switch requested {
		case "text/html", "text/markdown", "text/x-markdown", "application/xml", "text/xml", "application/rss+xml", "application/atom+xml", "application/json", "application/vnd.github.raw+json", "text/calendar", "text/plain", "image/svg+xml", "text/vtt":
			return requested, nil
		}
		return "", fmt.Errorf("unsupported KindText accept %q", requested)
	case "":
		return "", errors.New("missing kind")
	}
	return "", fmt.Errorf("unknown kind %q", kind)
}

const maxRawAcceptLen = 512

func validateRawAccept(v string) error {
	if len(v) > maxRawAcceptLen {
		return fmt.Errorf("accept header exceeds maximum length (%d bytes)", maxRawAcceptLen)
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return fmt.Errorf("invalid character in accept header")
		}
	}
	return nil
}
