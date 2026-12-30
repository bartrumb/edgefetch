package websearch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultRateLimitCooldownMs applies to a 429 without a usable Retry-After.
	DefaultRateLimitCooldownMs = 15_000
	// MaxRateLimitCooldownMs bounds any provider-requested cooldown.
	MaxRateLimitCooldownMs = 300_000
	minRateLimitCooldownMs = 2_000
	// MaxReplyBytes bounds a provider reply read by either hub.
	MaxReplyBytes = 4 << 20
)

// Hit is one normalized result: URL is the canonical dedupe key, FetchURL the provider's exact URL when it differs.
type Hit struct {
	URL      string `json:"url"`
	FetchURL string `json:"fetchUrl,omitempty"`
	Title    string `json:"title"`
	Snippet  string `json:"snippet"`
}

// Reply is a parsed provider reply.
type Reply struct {
	Hits []Hit `json:"hits"`
	// Error is "<provider>_http_<status>" or "<provider>_parse_error"; empty on success. Its JSON name is "failure"
	// because the Worker's WASM bridge treats an "error" key as a failed call.
	Error string `json:"failure,omitempty"`
	// RateLimited is set for HTTP 429, with the cooldown the provider asked for.
	RateLimited  bool `json:"rateLimited,omitempty"`
	RetryAfterMs int  `json:"retryAfterMs,omitempty"`
}

// ParseReply turns a provider's HTTP status, Retry-After header and body into hits (or an error).
func ParseReply(id string, in Input, status int, retryAfter string, body []byte) Reply {
	spec, ok := Lookup(id)
	if !ok {
		return Reply{Error: id + "_unknown_provider"}
	}
	if status == 429 {
		ms := RetryAfterMs(retryAfter, time.Now())
		if f := spec.Response.RetryAfterBodyField; f != "" {
			var doc any
			if json.Unmarshal(body, &doc) == nil {
				if n, ok := lookupPath(doc, f).(float64); ok && n > 0 && !math.IsNaN(n) && !math.IsInf(n, 0) {
					msF := math.Round(n * 1000)
					if msF >= MaxRateLimitCooldownMs {
						ms = MaxRateLimitCooldownMs
					} else {
						ms = max(minRateLimitCooldownMs, int(msF))
					}
				}
			}
		}
		return Reply{Error: fmt.Sprintf("%s_http_429", id), RateLimited: true, RetryAfterMs: ms}
	}
	if status < 200 || status > 299 {
		return Reply{Error: fmt.Sprintf("%s_http_%d", id, status)}
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&doc); err != nil {
		return Reply{Error: id + "_parse_error"}
	}
	hits := make([]Hit, 0, 16)
	for _, l := range spec.Response.Lists {
		var node any
		for _, p := range l.Path {
			if node = lookupPath(doc, p); node != nil {
				break
			}
		}
		var items []any
		if l.Single {
			if m, ok := node.(map[string]any); ok {
				items = []any{m}
			}
		} else if arr, ok := node.([]any); ok {
			items = arr
		}
		if f := spec.Response.MaxItemsPerCount; f > 0 && in.Count > 0 && len(items) > in.Count*f {
			items = items[:in.Count*f]
		}
		for _, it := range items {
			if h, ok := mapItem(l, it); ok {
				hits = append(hits, h)
			}
		}
	}
	return Reply{Hits: hits}
}

func mapItem(l ListSpec, item any) (Hit, bool) {
	rawURL, ok := lookupPath(item, l.URL).(string)
	if !ok {
		return Hit{}, false
	}
	canon, ok := CanonicalizeURL(rawURL)
	if !ok {
		return Hit{}, false
	}
	h := Hit{URL: canon}
	if l.FetchURL == nil || *l.FetchURL {
		h.FetchURL = FetchURL(rawURL, canon)
	}
	title, _ := lookupPath(item, l.Title).(string)
	if h.Title = CleanText(title); h.Title == "" {
		h.Title = HumanizeURLTitle(canon)
	}
	snippet, _ := lookupPath(item, l.Snippet).(string)
	if l.Compose {
		parts := []string{CleanText(snippet)}
		if extras, ok := lookupPath(item, l.ExtraSnippets).([]any); ok {
			for _, e := range extras[:min(len(extras), 5)] {
				if s, ok := e.(string); ok {
					parts = append(parts, CleanText(s))
				}
			}
		}
		date := ""
		for _, f := range l.Dates {
			if s, ok := lookupPath(item, f).(string); ok {
				if date = absoluteDate(s); date != "" {
					break
				}
			}
		}
		h.Snippet = ComposeSnippet(date, parts)
	} else {
		if l.SnippetMaxChars > 0 && utf8.RuneCountInString(snippet) > l.SnippetMaxChars {
			snippet = string([]rune(snippet)[:l.SnippetMaxChars])
		}
		h.Snippet = CleanText(snippet)
	}
	return h, true
}

// lookupPath walks a dotted path through decoded JSON objects; nil when any step is missing.
func lookupPath(doc any, path string) any {
	if path == "" {
		return nil
	}
	cur := doc
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		if cur, ok = m[key]; !ok {
			return nil
		}
	}
	return cur
}

// RetryAfterMs reads a Retry-After header (seconds or an HTTP date) as a cooldown bounded to [2 s, 5 min]; absent or
// unusable gives DefaultRateLimitCooldownMs.
func RetryAfterMs(header string, now time.Time) int {
	h := strings.TrimSpace(header)
	if h == "" {
		return DefaultRateLimitCooldownMs
	}
	if secs, err := strconv.ParseFloat(h, 64); err == nil {
		if secs > 0 && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
			msF := math.Ceil(secs * 1000)
			if msF >= MaxRateLimitCooldownMs {
				return MaxRateLimitCooldownMs
			}
			return max(minRateLimitCooldownMs, int(msF))
		}
		return DefaultRateLimitCooldownMs
	}
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC850, time.ANSIC} {
		if t, err := time.Parse(layout, h); err == nil {
			if d := t.Sub(now); d > 0 {
				if d >= MaxRateLimitCooldownMs*time.Millisecond {
					return MaxRateLimitCooldownMs
				}
				return max(minRateLimitCooldownMs, int(d.Milliseconds()))
			}
			return DefaultRateLimitCooldownMs
		}
	}
	return DefaultRateLimitCooldownMs
}
