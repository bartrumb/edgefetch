package hubpages

import (
	"cmp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const sourceURL = "https://github.com/bartrumb/edgefetch"

// BotParams are the facts about one hub that its bot document states.
type BotParams struct {
	Version      string   `json:"version"`
	UserAgent    string   `json:"userAgent"`
	Contact      string   `json:"contact"`
	Origin       string   `json:"origin"`
	KeyIDs       []string `json:"keyIds"`
	SelfSigned   bool     `json:"selfSigned"`   // the hub signs its key directory
	ExemptsHosts bool     `json:"exemptsHosts"` // the owner lets some sites' robots.txt be ignored
}

// BotDocument tells site owners who this crawler is and which rules it keeps. It is served at
// /.well-known/edgefetch-bot.json.
func BotDocument(p BotParams) map[string]any {
	robots := "enforced"
	if p.ExemptsHosts {
		robots = "enforced-except-hosts-exempted-by-operator"
	}
	keyIDs := p.KeyIDs
	if keyIDs == nil {
		keyIDs = []string{}
	}
	ua := cmp.Or(strings.TrimSpace(p.UserAgent), extract.DefaultPolicyUserAgent)
	webBotAuth := map[string]any{
		"rfc9421Supported":    true,
		"keyScope":            "per-hub-deployment",
		"directorySelfSigned": p.SelfSigned,
		"activeKeyIds":        keyIDs,
	}
	if origin := safeOrigin(p.Origin); (len(keyIDs) > 0 || p.SelfSigned) && origin != "" {
		webBotAuth["directoryUrl"] = origin + "/.well-known/http-message-signatures-directory"
	}
	return map[string]any{
		"bot":              "EdgeFetch",
		"version":          p.Version,
		"category":         "user-triggered-agent-retrieval",
		"userAgent":        ua,
		"robotsToken":      robotsTokenForUserAgent(ua),
		"operatorContact":  cmp.Or(strings.TrimSpace(p.Contact), sourceURL),
		"documentation":    "https://edgefetch.dev/site-owners/",
		"sourceRepository": sourceURL,
		"policies": map[string]any{
			"robotsTxt":            robots,
			"robotsTxtUnreachable": "proceed-when-no-rules-returned",
			"contentSignals":       "honored (ai-input)",
			"crawlDelay":           "honored",
			"retryAfter":           "honored",
			"http402":              "reported-never-auto-paid",
			"antiBotChallenges":    "halt-immediately-never-bypass",
			"aiModelTraining":      false,
		},
		"webBotAuth": webBotAuth,
	}
}

func robotsTokenForUserAgent(ua string) string {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" || strings.HasPrefix(trimmed, "EdgeFetch") {
		return "EdgeFetch"
	}
	end := strings.IndexAny(trimmed, "/ (\t")
	if end <= 0 {
		if end == 0 {
			return "EdgeFetch"
		}
		return trimmed
	}
	return trimmed[:end]
}

var htmlEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&#39;",
)

func esc(s string) string {
	return htmlEscaper.Replace(s)
}

func safeOrigin(raw string) string {
	origin := strings.TrimRight(strings.TrimSpace(raw), "/")
	if origin == "" {
		return ""
	}
	lower := strings.ToLower(origin)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return origin
	}
	return ""
}

// BotPageHTML renders a public, human-readable HTML bot documentation page served at GET /bot.
func BotPageHTML(p BotParams) string {
	ua := cmp.Or(strings.TrimSpace(p.UserAgent), extract.DefaultPolicyUserAgent)
	contact := cmp.Or(strings.TrimSpace(p.Contact), sourceURL)
	origin := safeOrigin(p.Origin)
	dirURL := origin + "/.well-known/http-message-signatures-directory"
	jsonURL := origin + "/.well-known/edgefetch-bot.json"
	robotsPolicy := "Enforces robots.txt, Crawl-delay, Content-Signal (ai-input), and Retry-After."
	if p.ExemptsHosts {
		robotsPolicy = "Enforces robots.txt, Crawl-delay, Content-Signal (ai-input), and Retry-After, except on hosts explicitly exempted by this hub operator."
	}
	authStatus := "Supported (per-hub signing keys; no signing key configured on this endpoint)"
	kidsHTML := "none configured"
	if len(p.KeyIDs) > 0 {
		if p.SelfSigned {
			authStatus = "Active (Ed25519 RFC 9421, directory self-signed)"
		} else {
			authStatus = "Active (Ed25519 RFC 9421)"
		}
		var escaped []string
		for _, k := range p.KeyIDs {
			escaped = append(escaped, "<code>"+esc(k)+"</code>")
		}
		kidsHTML = strings.Join(escaped, ", ")
	}
	contactHTML := esc(contact)
	if strings.HasPrefix(contact, "https://") || strings.HasPrefix(contact, "http://") || strings.HasPrefix(contact, "mailto:") {
		contactHTML = `<a href="` + esc(contact) + `">` + esc(contact) + `</a>`
	}
	version := esc(cmp.Or(strings.TrimSpace(p.Version), "unknown"))
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>EdgeFetch Bot Documentation</title>
<style>
body{font-family:system-ui,-apple-system,sans-serif;line-height:1.55;max-width:46rem;margin:2.5rem auto;padding:0 1.25rem;color:#111827;background:#ffffff}
h1{font-size:1.75rem;margin-bottom:.5rem}
h2{font-size:1.15rem;margin-top:1.75rem}
table{width:100%;border-collapse:collapse;margin-top:.75rem}
th,td{text-align:left;padding:.55rem .6rem;border-bottom:1px solid #e5e7eb;vertical-align:top}
th{width:13rem;color:#374151;font-weight:600}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.9em;background:#f3f4f6;padding:.1rem .3rem;border-radius:4px;word-break:break-all}
a{color:#1d4ed8}
ul{padding-left:1.25rem}
@media (prefers-color-scheme:dark){body{color:#f3f4f6;background:#0b1120}th{color:#cbd5e1}th,td{border-color:#1e293b}code{background:#1e293b}a{color:#93c5fd}}
</style>
</head>
<body>
<h1>EdgeFetch Bot Documentation</h1>
<p>This hub runs <strong>EdgeFetch</strong>, a fetcher that reads public web pages and product feeds on demand for its operator&#39;s workflows and tools. It does not crawl websites to train AI models.</p>
<h2>Behavior and rules</h2>
<ul>
<li>` + esc(robotsPolicy) + `</li>
<li>Stops immediately on HTTP 401/403 responses and anti-bot challenges, and honors HTTP 429 Retry-After (retrying non-challenge 429s at most twice when the wait is 30 seconds or less); it never attempts to bypass blocks or CAPTCHAs.</li>
<li>Limits concurrency per host and spaces repeated requests to the same origin.</li>
</ul>
<h2>Identity details</h2>
<table>
<tr><th>User-Agent</th><td><code>` + esc(ua) + `</code></td></tr>
<tr><th>Operator contact</th><td>` + contactHTML + `</td></tr>
<tr><th>Version</th><td><code>` + version + `</code></td></tr>
<tr><th>Web Bot Auth (RFC 9421)</th><td>` + esc(authStatus) + `</td></tr>
<tr><th>Active key IDs</th><td>` + kidsHTML + `</td></tr>
<tr><th>Key directory</th><td><a href="` + esc(dirURL) + `"><code>` + esc(dirURL) + `</code></a></td></tr>
<tr><th>Machine-readable policy</th><td><a href="` + esc(jsonURL) + `"><code>` + esc(jsonURL) + `</code></a></td></tr>
</table>
</body>
</html>
`
}
