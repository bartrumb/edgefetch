package fetchtool

import (
	"fmt"
	"strings"
)

// HasCookies reports whether a caller sends session cookies along, as `cookies` or as a header.
func HasCookies(payload map[string]any) bool {
	switch c := payload["cookies"].(type) {
	case string:
		if strings.TrimSpace(c) != "" {
			return true
		}
	case []any:
		if len(c) > 0 {
			return true
		}
	case map[string]any:
		if len(c) > 0 {
			return true
		}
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

func isCookieHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "cookie", "cookie2", "set-cookie":
		return true
	}
	return false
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
