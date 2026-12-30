package hub

import (
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// targetURLRefusalBody builds a pre-dispatch URL refusal response, attaching structured SSRF metadata
// (phase "target" and non-identifying addressClass) when the target itself is non-public.
func targetURLRefusalBody(rawURL, reason, code, msg string) map[string]any {
	body := map[string]any{"ok": false, "error": code, "message": msg, "via": "hub"}
	if reason == publichost.NotPublic {
		blocked := map[string]any{"reason": "ssrf", "phase": "target", "retryable": false}
		addrClass := ""
		if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Hostname() != "" {
			addrClass = publichost.AddressClass(u.Hostname(), "")
		}
		if addrClass == "" {
			addrClass = classify.SSRFAddressClass(rawURL + " " + msg)
		}
		if addrClass != "" {
			blocked["addressClass"] = addrClass
		}
		body["blocked"] = blocked
	}
	return body
}

// validateTargetURL checks a caller-supplied target URL. It returns an empty reason when the URL may be fetched,
// otherwise the reason and the message to show. allow is the hub's URL policy and has the final say: a URL it
// accepts is fetched (a self-hosted hub run with --allow-private may reach private addresses). The checks below only
// explain a rejection, with the Cloudflare hub's reasons and messages, and apply on their own when there is no policy.
func validateTargetURL(raw string, allow func(*url.URL) error) (reason, message string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return publichost.Invalid, "url must be a non-empty https:// string"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return publichost.Invalid, "invalid URL: " + raw
	}
	if allow != nil && allow(u) == nil {
		return "", ""
	}
	if reason, message := publichost.CheckURL(u, ""); reason != "" {
		return reason, message
	}
	if allow != nil {
		return publichost.NotPublic, "disallowed hostname: " + u.Hostname()
	}
	return "", ""
}
