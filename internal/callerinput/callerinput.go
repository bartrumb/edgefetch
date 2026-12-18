// Package callerinput reads what a caller adds to a page request: headers, cookies and keys of their own. Any of them can
// change what a site answers, so such an answer belongs to that caller alone.
package callerinput

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var reHeaderName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

// Headers reads the request headers a caller wants sent to the page, from an object or a list of pairs.
// Names and values that are not valid in HTTP are dropped.
func Headers(raw any) map[string]string {
	out := map[string]string{}
	set := func(k, v any) {
		name, value := strings.TrimSpace(scalar(k)), strings.TrimSpace(scalar(v))
		if value == "" || !reHeaderName.MatchString(name) || strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) {
			return
		}
		for have := range out {
			if strings.EqualFold(have, name) {
				delete(out, have)
			}
		}
		out[name] = value
	}
	switch h := raw.(type) {
	case map[string]any:
		names := make([]string, 0, len(h))
		for k := range h {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			set(k, h[k])
		}
	case []any:
		for _, entry := range h {
			if pair, ok := entry.([]any); ok && len(pair) >= 2 {
				set(pair[0], pair[1])
			}
		}
	}
	return out
}

func scalar(v any) string {
	switch v.(type) {
	case string, float64, bool:
		if s, ok := v.(string); ok {
			return s
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	return ""
}

// HasCookies reports whether a caller sends session cookies along, as `cookies` or as a header.
func HasCookies(payload map[string]any) bool {
	if filled(payload["cookies"]) {
		return true
	}
	switch headers := payload["headers"].(type) {
	case map[string]any:
		for name, value := range headers {
			if isCookieHeader(name) && value != nil && strings.TrimSpace(fmt.Sprint(value)) != "" {
				return true
			}
		}
	case []any:
		for _, entry := range headers {
			if pair, ok := entry.([]any); ok && len(pair) > 0 {
				if name, ok := pair[0].(string); ok && isCookieHeader(name) {
					return true
				}
			}
		}
	}
	return false
}

func filled(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return false
}

func isCookieHeader(name string) bool {
	return slices.Contains([]string{"cookie", "cookie2", "set-cookie"}, strings.ToLower(strings.TrimSpace(name)))
}

// CookiesRefused is the answer to a caller who sends session cookies.
func CookiesRefused(private bool) map[string]any {
	out := map[string]any{
		"ok": false, "success": false, "error": "session_cookies_not_supported",
		"message": "Caller session cookies (payload.cookies / Cookie header) are never accepted or replayed by EdgeFetch.",
	}
	if private {
		out["visibility"] = "private"
	}
	return out
}

// IsPrivate reports whether only this caller may see the answer to a request, or get it from a cache: everything a member
// reads, and everything read with something of the caller's own, even if the request says `visibility: "public"`.
// A new input that can change what a site answers belongs here, or one caller's page is served to another.
func IsPrivate(payload map[string]any, userID string) bool {
	if id := strings.TrimSpace(userID); id != "" && id != "owner" {
		return true
	}
	if v, _ := payload["visibility"].(string); strings.EqualFold(strings.TrimSpace(v), "private") {
		return true
	}
	return payload["useConnectedMcp"] == true || payload["preferMcp"] == true || payload["auth"] == true || filled(payload["auth"]) ||
		filled(payload["cookies"]) || len(Headers(payload["headers"])) > 0 || hasAPIKeys(payload)
}

func hasAPIKeys(payload map[string]any) bool {
	if payload["apiKeys"] == nil {
		return false // keys in headers are headers
	}
	keys, err := json.Marshal(payload["apiKeys"])
	return err == nil && len(extract.OfficialAPICaller{APIKeys: keys}.CallerAPIKeys()) > 0
}
