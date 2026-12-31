package websearch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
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
	URL          string `json:"url"`
	FetchURL     string `json:"fetchUrl,omitempty"`
	Title        string `json:"title"`
	Snippet      string `json:"snippet"`
	ImageURL     string `json:"imageUrl,omitempty"`
	ThumbnailURL string `json:"thumbnailUrl,omitempty"`
	ImageWidth   int    `json:"imageWidth,omitempty"`
	ImageHeight  int    `json:"imageHeight,omitempty"`
	ImageFormat  string `json:"imageFormat,omitempty"`
	Source       string `json:"source,omitempty"`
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
	isImage := l.ImageURL != ""
	var canonImg, exactImg string
	if isImage {
		rawImg, _ := lookupPath(item, l.ImageURL).(string)
		var ok bool
		canonImg, exactImg, ok = normalizeImageURL(rawImg)
		if !ok {
			return Hit{}, false
		}
	}
	rawURL, _ := lookupPath(item, l.URL).(string)
	canon, ok := CanonicalizeURL(rawURL)
	fetchURL := ""
	if ok {
		if l.FetchURL == nil || *l.FetchURL {
			fetchURL = FetchURL(rawURL, canon)
		}
	} else if isImage {
		if cLanding, exactLanding, okLanding := normalizeImageURL(rawURL); okLanding {
			canon = cLanding
			if l.FetchURL == nil || *l.FetchURL {
				fetchURL = exactLanding
				if fetchURL == canon {
					fetchURL = ""
				}
			}
		} else {
			canon = canonImg
		}
	} else {
		return Hit{}, false
	}
	h := Hit{URL: canon, FetchURL: fetchURL}
	if isImage {
		h.ImageURL = exactImg
		if rawThumb, ok := lookupPath(item, l.ThumbnailURL).(string); ok {
			if _, exactThumb, okThumb := normalizeImageURL(rawThumb); okThumb {
				h.ThumbnailURL = exactThumb
			}
		}
		h.ImageWidth = parseImageDim(lookupPath(item, l.ImageWidth))
		h.ImageHeight = parseImageDim(lookupPath(item, l.ImageHeight))
		if (h.ImageWidth == 0 || h.ImageHeight == 0) && l.Resolution != "" {
			if resStr, ok := lookupPath(item, l.Resolution).(string); ok {
				rw, rh := parseResolution(resStr)
				if h.ImageWidth == 0 {
					h.ImageWidth = rw
				}
				if h.ImageHeight == 0 {
					h.ImageHeight = rh
				}
			}
		}
		if fmtStr, ok := lookupPath(item, l.ImageFormat).(string); ok {
			h.ImageFormat = cleanImageFormat(fmtStr)
		}
		if srcStr, ok := lookupPath(item, l.Source).(string); ok {
			h.Source = CleanText(srcStr)
		}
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

const maxImageDimension = 65535

// normalizeImageURL validates an http/https URL without credentials and preserves exact query parameters.
// canon is the https canonical key (falling back to the normalized URL for http), exact retains CDN query params.
func normalizeImageURL(raw string) (canon, exact string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" {
		return "", "", false
	}
	u.Fragment, u.RawFragment = "", ""
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", "", false
	}
	port := u.Port()
	if port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	exact = u.String()
	if c, cok := CanonicalizeURL(exact); cok {
		canon = c
	} else {
		if u.Path == "" {
			u.Path = "/"
		}
		canon = u.String()
	}
	if exact == "" {
		exact = canon
	}
	// Preserve exact CDN query params; FetchURL returns "" when no trailing slash was stripped.
	if f := FetchURL(exact, canon); f != "" && !strings.Contains(exact, "utm_") && !strings.Contains(exact, "gclid=") {
		exact = f
	}
	return canon, exact, true
}

func parseImageDim(v any) int {
	switch t := v.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return 0
		}
		n := int(t)
		if float64(n) != math.Floor(t) || n < 1 || n > maxImageDimension {
			return 0
		}
		return n
	case int:
		if t >= 1 && t <= maxImageDimension {
			return t
		}
	case int64:
		if t >= 1 && t <= maxImageDimension {
			return int(t)
		}
	case json.Number:
		if n, err := t.Int64(); err == nil && n >= 1 && n <= maxImageDimension {
			return int(n)
		}
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0
		}
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= maxImageDimension {
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			n := int(f)
			if float64(n) == f && n >= 1 && n <= maxImageDimension {
				return n
			}
		}
	}
	return 0
}

// parseResolution reads "WxH" or "W x H" (ASCII x or multiplication sign) into bounded 1..65535 dimensions.
func parseResolution(raw string) (w, h int) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, 0
	}
	s = strings.ReplaceAll(s, "\u00d7", "x")
	s = strings.ToLower(s)
	left, right, ok := strings.Cut(s, "x")
	if !ok {
		return 0, 0
	}
	w = parseImageDim(left)
	h = parseImageDim(right)
	if w == 0 || h == 0 {
		return 0, 0
	}
	return w, h
}

func cleanImageFormat(raw string) string {
	s := strings.ToLower(strings.TrimPrefix(CleanText(raw), "."))
	if len(s) == 0 || len(s) > 32 {
		return ""
	}
	return s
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
