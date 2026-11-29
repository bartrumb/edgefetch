package classify

import "strings"

// Magento PWA Studio / Apollo SSR storefronts (Harbor Freight and other Venia-based shops) answer a retired or
// renamed product URL with HTTP 200 and a generic site shell: the server-rendered body is only header/footer chrome
// (site title, navigation ItemList JSON-LD) and the real redirect is carried inside `window.__APOLLO_STATE__`, where
// the `ROOT_QUERY.route({"url":"/old.html"})` entity has `redirect_code: 301` and `relative_url: "new.html"`. The
// browser then navigates client-side. Such a shell has no content of the requested page and must never be presented
// (or cached) as that page.

const (
	apolloRouteKeyCSGo        = `"route({\"url\":\"`
	apolloRouteKeyEndCSGo     = `\"})"`
	apolloRouteRefPrefixCSGo  = `:{"__ref":"`
	apolloRouteMaxURLCSGo     = 2048
	apolloRouteMaxRefCSGo     = 256
	apolloRouteMaxEntityCSGo  = 64 * 1024
	apolloRouteRedirectKey    = `"redirect_code":`
	apolloRouteRelativeURLKey = `"relative_url":"`
)

// ApolloRouteSoftRedirect linearly scans rawHTML (bounded to 2 MiB) for an Apollo `ROOT_QUERY.route(...)` entity
// carrying a 3xx `redirect_code` whose `relative_url` differs from the requested route URL. It returns the requested
// and target paths (both with a leading "/") and ok=true only for such a client-side redirect shell.
func ApolloRouteSoftRedirect(rawHTML string) (fromPath, toPath string, ok bool) {
	s := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
	stateIdx := strings.Index(s, "__APOLLO_STATE__")
	if stateIdx < 0 {
		return "", "", false
	}
	s = s[stateIdx:]
	keyIdx := strings.Index(s, apolloRouteKeyCSGo)
	if keyIdx < 0 {
		return "", "", false
	}
	urlStart := keyIdx + len(apolloRouteKeyCSGo)
	urlWindow := s[urlStart:]
	if len(urlWindow) > apolloRouteMaxURLCSGo+len(apolloRouteKeyEndCSGo) {
		urlWindow = urlWindow[:apolloRouteMaxURLCSGo+len(apolloRouteKeyEndCSGo)]
	}
	urlEnd := strings.Index(urlWindow, apolloRouteKeyEndCSGo)
	if urlEnd <= 0 {
		return "", "", false
	}
	routeURL := urlWindow[:urlEnd]
	afterKey := s[urlStart+urlEnd+len(apolloRouteKeyEndCSGo):]
	if !strings.HasPrefix(afterKey, apolloRouteRefPrefixCSGo) {
		return "", "", false
	}
	refWindow := afterKey[len(apolloRouteRefPrefixCSGo):]
	if len(refWindow) > apolloRouteMaxRefCSGo {
		refWindow = refWindow[:apolloRouteMaxRefCSGo]
	}
	refEnd := strings.IndexByte(refWindow, '"')
	if refEnd <= 0 {
		return "", "", false
	}
	ref := refWindow[:refEnd]
	entIdx := strings.Index(s, `"`+ref+`":{`)
	if entIdx < 0 {
		return "", "", false
	}
	entity := apolloEntitySpanCSGo(s[entIdx+len(ref)+4:])
	code := apolloEntityRedirectCodeCSGo(entity)
	if code != 301 && code != 302 && code != 303 && code != 307 && code != 308 {
		return "", "", false
	}
	relIdx := strings.Index(entity, apolloRouteRelativeURLKey)
	if relIdx < 0 {
		return "", "", false
	}
	relWindow := entity[relIdx+len(apolloRouteRelativeURLKey):]
	relEnd := strings.IndexByte(relWindow, '"')
	if relEnd <= 0 || relEnd > apolloRouteMaxURLCSGo {
		return "", "", false
	}
	from := normalizeApolloRoutePathCSGo(routeURL)
	to := normalizeApolloRoutePathCSGo(relWindow[:relEnd])
	if from == "" || to == "" || strings.EqualFold(from, to) {
		return "", "", false
	}
	return from, to, true
}

// apolloEntitySpanCSGo returns the body of the JSON object that starts right after its opening brace, bounded to
// apolloRouteMaxEntityCSGo bytes, using a single string-aware brace-depth pass.
func apolloEntitySpanCSGo(body string) string {
	if len(body) > apolloRouteMaxEntityCSGo {
		body = body[:apolloRouteMaxEntityCSGo]
	}
	depth := 1
	inStr := false
	esc := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return body[:i]
			}
		}
	}
	return body
}

func apolloEntityRedirectCodeCSGo(entity string) int {
	idx := strings.Index(entity, apolloRouteRedirectKey)
	if idx < 0 {
		return 0
	}
	code := 0
	digits := 0
	for i := idx + len(apolloRouteRedirectKey); i < len(entity) && digits < 4; i++ {
		c := entity[i]
		if c < '0' || c > '9' {
			break
		}
		code = code*10 + int(c-'0')
		digits++
	}
	return code
}

// apolloJSONSlashEscapeCSGo is the JSON unicode escape for "/" (backslash, "u002F") that Apollo emits in route keys.
const apolloJSONSlashEscapeCSGo = "\\" + "u002F"

// normalizeApolloRoutePathCSGo decodes the JSON unicode and `\/` slash escapes Apollo emits, drops any query or
// fragment, and returns the path with exactly one leading "/".
func normalizeApolloRoutePathCSGo(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.ReplaceAll(p, apolloJSONSlashEscapeCSGo, "/")
	p = strings.ReplaceAll(p, strings.ToLower(apolloJSONSlashEscapeCSGo), "/")
	p = strings.ReplaceAll(p, `\/`, "/")
	if cut := strings.IndexAny(p, "?#"); cut >= 0 {
		p = p[:cut]
	}
	p = strings.TrimLeft(p, "/")
	if p == "" || strings.ContainsAny(p, "\\\"<> ") || strings.Contains(p, "://") {
		return ""
	}
	return "/" + p
}
