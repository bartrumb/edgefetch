package extract

import (
	"net/url"
	"strings"
)

// WaybackRawSnapshotURL rewrites a Wayback Machine HTML replay URL to its raw `id_` form:
//
//	https://web.archive.org/web/20200101000000/https://example.com/  ->  .../web/20200101000000id_/https://example.com/
//
// Replay pages wrap the archived page in the Wayback toolbar and rewrite every link and script through the archive,
// which makes static extraction see a script-heavy shell and fall back to a headless browser. The `id_` form returns
// the page exactly as it was archived. Only HTML replay modes are rewritten (no modifier, `if_` and `fw_`); URLs
// already in `id_` mode, asset modes (`im_`, `js_`, `cs_`, `oe_`) and calendar or search pages (`*` timestamps,
// `/web/*/...`) are left alone, as is any other host. ok reports whether a rewrite happened.
func WaybackRawSnapshotURL(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return "", false
	}
	if !IsWaybackReplayHost(u.Hostname()) || (u.Port() != "" && u.Port() != "443") {
		return "", false
	}
	// Work on the escaped path so an archived URL's own percent-encoding is preserved byte for byte.
	path := u.EscapedPath()
	const prefix = "/web/"
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	rest := path[len(prefix):]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", false
	}
	stamp, archived := rest[:slash], rest[slash+1:]

	digits := 0
	for digits < len(stamp) && stamp[digits] >= '0' && stamp[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits > 14 {
		return "", false
	}
	switch stamp[digits:] {
	case "", "if_", "fw_":
	default:
		return "", false
	}
	// The archived part must itself be an absolute http(s) URL (Wayback may collapse "//" to "/").
	lowerArchived := strings.ToLower(archived)
	if !strings.HasPrefix(lowerArchived, "http:/") && !strings.HasPrefix(lowerArchived, "https:/") {
		return "", false
	}

	out := "https://web.archive.org/web/" + stamp[:digits] + "id_/" + archived
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, true
}

// IsWaybackReplayHost reports whether host is the Wayback Machine replay host (web.archive.org). A replay URL's path
// embeds another site's absolute URL (`/web/<ts>/https://<site>/...`), so the host never identifies the archived
// site: host-derived twins (`https://<host>/products/<handle>.json`, same-origin APIs, any-domain adapter routes)
// must not be built from it. Archived pages are fetched through WaybackRawSnapshotURL's `id_` form instead.
func IsWaybackReplayHost(host string) bool {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".") == "web.archive.org"
}
