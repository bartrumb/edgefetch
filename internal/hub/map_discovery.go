package hub

// Pure helpers behind `POST /v1/map` (ExecuteMap): URL handling with the Cloudflare hub's (WHATWG `new URL`)
// conventions, robots/sitemap parsing, includePaths/excludePaths patterns, host scoping, tracking-parameter
// stripping, search scoring, and the per-process discovery caches. Ported from hub/src/map-crawl.ts.

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// jsLen is a string's length in UTF-16 code units, like JavaScript's `String.prototype.length`.
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// jsSliceUTF16 returns the first n UTF-16 code units of s (never splitting a rune).
func jsSliceUTF16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// asciiLowerString lowercases A-Z only, keeping byte offsets identical (asciiLower in hub/src/safe-input.ts).
func asciiLowerString(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c | 0x20
		}
	}
	return string(b)
}

func trimHostDots(h string) string { return strings.TrimRight(strings.ToLower(h), ".") }

// jsParseURL resolves raw against base like `new URL(raw, base)` and normalizes it like the WHATWG serializer:
// lowercase scheme and host, default port dropped, empty http(s) path becomes "/". base may be "".
func jsParseURL(raw, base string) (*url.URL, bool) {
	raw = strings.TrimFunc(raw, func(r rune) bool { return r <= 0x20 })
	raw = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(raw)
	ref, err := url.Parse(raw)
	if err != nil {
		return nil, false
	}
	if !ref.IsAbs() {
		if base == "" {
			return nil, false
		}
		b, ok := jsParseURL(base, "")
		if !ok {
			return nil, false
		}
		ref = b.ResolveReference(ref)
	}
	ref.Scheme = strings.ToLower(ref.Scheme)
	if ref.Scheme == "http" || ref.Scheme == "https" {
		if ref.Host == "" || ref.Opaque != "" {
			return nil, false
		}
		ref.Host = strings.ToLower(ref.Host)
		if (ref.Scheme == "https" && strings.HasSuffix(ref.Host, ":443")) || (ref.Scheme == "http" && strings.HasSuffix(ref.Host, ":80")) {
			ref.Host = ref.Host[:strings.LastIndexByte(ref.Host, ':')]
		} else if strings.HasSuffix(ref.Host, ":") {
			ref.Host = strings.TrimSuffix(ref.Host, ":")
		}
		if ref.Path == "" {
			ref.Path, ref.RawPath = "/", ""
		}
	}
	return ref, true
}

func jsHostname(u *url.URL) string { return strings.ToLower(u.Hostname()) }

func jsOrigin(u *url.URL) string { return u.Scheme + "://" + u.Host }

func jsPathname(u *url.URL) string {
	if p := u.EscapedPath(); p != "" {
		return p
	}
	return "/"
}

func jsSearch(u *url.URL) string {
	if u.RawQuery == "" {
		return ""
	}
	return "?" + u.RawQuery
}

func jsClearHash(u *url.URL) { u.Fragment, u.RawFragment = "", "" }

// mapSharedMultiTenantHosts are platforms whose subdomains or paths belong to unrelated tenants: a seed redirect to
// one of them never widens the map's host scope.
var mapSharedMultiTenantHosts = []string{
	"github.com", "gitlab.com", "bitbucket.org", "linkedin.com", "x.com", "twitter.com", "medium.com", "substack.com",
	"youtube.com", "reddit.com", "ashbyhq.com", "greenhouse.io", "lever.co", "smartrecruiters.com", "myworkdayjobs.com",
	"myworkdaysite.com", "workable.com", "rippling.com", "s3.amazonaws.com", "amazonaws.com", "storage.googleapis.com",
	"huggingface.co", "docs.google.com", "drive.google.com", "notion.so", "notion.site", "dropbox.com",
}

func isSharedMultiTenantHost(h string) bool {
	lh := trimHostDots(h)
	for _, d := range mapSharedMultiTenantHosts {
		if lh == d || strings.HasSuffix(lh, "."+d) {
			return true
		}
	}
	return false
}

// matchesHostScope reports whether candidateHost is rootHost, its www./bare twin, or (allowSubdomains) a subdomain.
func matchesHostScope(candidateHost, rootHost string, allowSubdomains bool) bool {
	ch := trimHostDots(candidateHost)
	rh := trimHostDots(rootHost)
	if ch == rh {
		return true
	}
	bareRoot := strings.TrimPrefix(rh, "www.")
	if ch == "www."+bareRoot || ch == bareRoot {
		return true
	}
	return allowSubdomains && strings.HasSuffix(ch, "."+bareRoot)
}

// matchesSingleScopedHost is matchesHostScope, or an exact host match when exactOnly (private shared-hosting hosts).
func matchesSingleScopedHost(candidateHost, scopeHost string, allowSubdomains, exactOnly bool) bool {
	if exactOnly {
		return trimHostDots(candidateHost) == trimHostDots(scopeHost)
	}
	return matchesHostScope(candidateHost, scopeHost, allowSubdomains)
}

// mapTargetCheck validates a discovered URL like validatePublicHttpsTargetUrl (hub/src/overflow.ts): public https on
// port 443 without credentials, accepted by the node's URL policy. It returns the parsed URL and its serialization.
type mapTargetCheck func(raw string) (*url.URL, string, bool)

func newMapTargetCheck(allow func(*url.URL) error) mapTargetCheck {
	return func(raw string) (*url.URL, string, bool) {
		u, ok := jsParseURL(strings.TrimSpace(raw), "")
		if !ok || u.Scheme != "https" || u.User != nil || u.Port() != "" {
			return nil, "", false
		}
		s := u.String()
		if reason, _ := validateTargetURL(s, allow); reason != "" {
			return nil, "", false
		}
		return u, s, true
	}
}

var reRobotsSitemapLine = regexp.MustCompile(`(?i)^sitemap\s*:\s*(\S+)$`)

// extractRobotsSitemaps returns the (at most 10) valid `Sitemap:` URLs declared in a robots.txt body.
func extractRobotsSitemaps(robotsText, origin string, check mapTargetCheck) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, rawLine := range strings.Split(robotsText, "\n") {
		rawLine = strings.TrimSuffix(rawLine, "\r")
		if i := strings.IndexByte(rawLine, '#'); i >= 0 {
			rawLine = rawLine[:i]
		}
		m := reRobotsSitemapLine.FindStringSubmatch(strings.TrimSpace(rawLine))
		if m == nil || m[1] == "" {
			continue
		}
		u, ok := jsParseURL(m[1], origin)
		if !ok {
			continue
		}
		if _, norm, ok := check(u.String()); ok && !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
			if len(out) >= 10 {
				break
			}
		}
	}
	return out
}

func unwrapXMLCDATA(raw string) string {
	const open, closeTok = "<![CDATA[", "]]>"
	if !strings.Contains(raw, open) {
		return raw
	}
	var sb strings.Builder
	pos := 0
	for pos < len(raw) {
		start := strings.Index(raw[pos:], open)
		if start < 0 {
			sb.WriteString(raw[pos:])
			break
		}
		start += pos
		sb.WriteString(raw[pos:start])
		end := strings.Index(raw[start+len(open):], closeTok)
		if end < 0 {
			sb.WriteString(raw[start+len(open):])
			break
		}
		end += start + len(open)
		sb.WriteString(raw[start+len(open) : end])
		pos = end + len(closeTok)
	}
	return sb.String()
}

func isXMLTagNameBoundary(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == 0x0B || c == 0x0C || c == '\r' || c == '/' || c == '>'
}

var reSitemapIndexTag = regexp.MustCompile(`(?i)<\s*sitemapindex\b`)

// parseSitemapXML reads `<loc>` entries of a `<urlset>` or `<sitemapindex>` in linear time (parseSitemapXml).
func parseSitemapXML(xmlText string, check mapTargetCheck) (isIndex bool, locs []string) {
	bounded := xmlText
	if len(bounded) > 4*1024*1024 {
		bounded = bounded[:4*1024*1024]
	}
	head := bounded
	if len(head) > 4096 {
		head = head[:4096]
	}
	isIndex = reSitemapIndexTag.MatchString(head)
	locs = []string{}
	seen := map[string]bool{}
	lower := asciiLowerString(bounded)
	indexFrom := func(s, sub string, from int) int {
		if from > len(s) {
			return -1
		}
		i := strings.Index(s[from:], sub)
		if i < 0 {
			return -1
		}
		return i + from
	}
	pos := 0
	for pos < len(bounded) && len(locs) < 5000 {
		openIdx := indexFrom(lower, "<loc", pos)
		if openIdx < 0 {
			break
		}
		afterName := openIdx + 4
		if afterName >= len(bounded) {
			break
		}
		if !isXMLTagNameBoundary(bounded[afterName]) {
			pos = afterName
			continue
		}
		openGt := indexFrom(bounded, ">", afterName)
		if openGt < 0 {
			break
		}
		if bounded[openGt-1] == '/' {
			pos = openGt + 1
			continue
		}
		closeIdx := indexFrom(lower, "</loc", openGt+1)
		if closeIdx < 0 {
			break
		}
		afterCloseName := closeIdx + 5
		if afterCloseName >= len(bounded) {
			break
		}
		closeGt := indexFrom(bounded, ">", afterCloseName)
		if closeGt < 0 {
			break
		}
		innerStart := openGt + 1
		if closeIdx-innerStart > 2048 {
			nested := strings.LastIndex(lower[:closeIdx], "<loc")
			if nested > openIdx && nested+4 < closeIdx && isXMLTagNameBoundary(bounded[nested+4]) {
				nestedGt := indexFrom(bounded, ">", nested+4)
				if nestedGt > nested && nestedGt < closeIdx {
					innerStart = nestedGt + 1
				}
			}
		}
		pos = closeGt + 1
		if closeIdx-innerStart > 8192 {
			continue
		}
		raw := strings.TrimSpace(strings.ReplaceAll(unwrapXMLCDATA(bounded[innerStart:closeIdx]), "&amp;", "&"))
		if raw == "" || seen[raw] {
			continue
		}
		if u, _, ok := check(raw); ok {
			jsClearHash(u)
			clean := u.String()
			if !seen[clean] {
				seen[clean] = true
				locs = append(locs, clean)
			}
		}
	}
	return isIndex, locs
}

// decodeXMLOrGzipBody turns a fetched sitemap body into XML text: base64 bodies (and `.gz` URLs) are decoded and
// gunzipped (capped at 4 MiB); anything that does not decode is returned unchanged.
func decodeXMLOrGzipBody(body, bodyEncoding, urlHint string) string {
	if body == "" {
		return ""
	}
	if bodyEncoding != "base64" && !strings.HasSuffix(strings.ToLower(urlHint), ".gz") {
		return body
	}
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' {
			return -1
		}
		return r
	}, body)
	raw, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(compact, "="))
		if err != nil {
			return body
		}
	}
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return body
		}
		defer func() { _ = zr.Close() }()
		out, _ := io.ReadAll(io.LimitReader(zr, 4<<20))
		return strings.ToValidUTF8(string(out), string(utf8.RuneError))
	}
	return strings.ToValidUTF8(string(raw), string(utf8.RuneError))
}

// validateCrawlPathPatterns checks includePaths/excludePaths: at most 20 non-empty strings up to 160 characters,
// each a plain `/prefix` or a safe regular expression. msg is the 400 message when ok is false.
func validateCrawlPathPatterns(raw any, field string) (patterns []string, msg string, ok bool) {
	if raw == nil {
		return []string{}, "", true
	}
	list, isList := raw.([]any)
	if !isList {
		if ss, isStrs := raw.([]string); isStrs {
			for _, s := range ss {
				list = append(list, s)
			}
			isList = true
		}
	}
	if !isList {
		return nil, field + " must be an array of pattern strings", false
	}
	if len(list) > 20 {
		return nil, field + " exceeds maximum of 20 patterns", false
	}
	patterns = make([]string, 0, len(list))
	for i, item := range list {
		p, isStr := item.(string)
		if !isStr || strings.TrimSpace(p) == "" || jsLen(p) > 160 {
			return nil, fmt.Sprintf("%s[%d] must be a non-empty pattern string up to 160 characters", field, i), false
		}
		trimmed := strings.TrimSpace(p)
		if !(strings.HasPrefix(trimmed, "/") && !strings.ContainsAny(trimmed, `\^$*+?()[]{}|`)) && compileSafePathRegex(trimmed) == nil {
			return nil, fmt.Sprintf("%s[%d] is an invalid or unsafe regular expression: %s", field, i, jsSliceUTF16(trimmed, 80)), false
		}
		patterns = append(patterns, trimmed)
	}
	return patterns, "", true
}

var (
	reUnsafeRegexConstructs = regexp.MustCompile(`(?i)\\[1-9]|\\k<|\(\?<[=!]|\(\?[=!]`)
	safePathRegexCache      sync.Map // pattern -> *regexp.Regexp (nil entries stored as false)
)

// compileSafePathRegex compiles a caller pattern (optional leading `(?i)`, at most 256 characters) with Go's RE2,
// which runs in linear time; backreferences and lookarounds (which RE2 cannot run) are rejected.
func compileSafePathRegex(pattern string) *regexp.Regexp {
	if pattern == "" || jsLen(pattern) > 256 {
		return nil
	}
	if v, ok := safePathRegexCache.Load(pattern); ok {
		re, _ := v.(*regexp.Regexp)
		return re
	}
	body := strings.TrimPrefix(pattern, "(?i)")
	var re *regexp.Regexp
	if body != "" && !reUnsafeRegexConstructs.MatchString(body) {
		if strings.HasPrefix(pattern, "(?i)") {
			body = "(?i)" + body
		}
		if c, err := regexp.Compile(body); err == nil {
			re = c
		}
	}
	if re == nil {
		safePathRegexCache.Store(pattern, false)
	} else {
		safePathRegexCache.Store(pattern, re)
	}
	return re
}

func isPlainSlashPrefixPattern(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p[1:], `\^$*+?()[]{}|`)
}

func matchesCrawlPatternList(subject string, patterns []string) bool {
	if len(subject) > 2048 {
		subject = subject[:2048]
	}
	for _, p := range patterns {
		if p == "" || jsLen(p) > 160 {
			continue
		}
		if isPlainSlashPrefixPattern(p) {
			if strings.HasPrefix(subject, p) {
				return true
			}
			continue
		}
		if re := compileSafePathRegex(p); re != nil && re.MatchString(subject) {
			return true
		}
	}
	return false
}

// pathAllowed applies includePaths/excludePaths to a URL's path (or the full URL when regexOnFullURL).
func pathAllowed(u *url.URL, includePaths, excludePaths []string, regexOnFullURL bool) bool {
	subject := jsPathname(u)
	if regexOnFullURL {
		subject = u.String()
	}
	if len(excludePaths) > 0 && matchesCrawlPatternList(subject, excludePaths) {
		return false
	}
	if len(includePaths) == 0 {
		return true
	}
	return matchesCrawlPatternList(subject, includePaths)
}

func isTrackingParam(k string) bool {
	lk := strings.ToLower(k)
	switch lk {
	case "gclid", "fbclid", "msclkid", "mc_cid", "mc_eid", "_hsenc", "_hsmi", "ref_src", "spm":
		return true
	}
	return strings.HasPrefix(lk, "utm_")
}

// formURLEncode serializes like the WHATWG application/x-www-form-urlencoded serializer (URLSearchParams).
func formURLEncode(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '*', c == '-', c == '.', c == '_':
			sb.WriteByte(c)
		case c == ' ':
			sb.WriteByte('+')
		default:
			sb.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)|0x100, 16)[1:]))
		}
	}
	return sb.String()
}

func formURLDecode(s string) string {
	if v, err := url.QueryUnescape(s); err == nil {
		return v
	}
	return strings.ReplaceAll(s, "+", " ")
}

// stripTrackingParams removes utm_*, gclid, fbclid and similar parameters. Like URLSearchParams.delete, the query
// is reserialized (form-urlencoded) only when a parameter is removed.
func stripTrackingParams(u *url.URL) {
	if u.RawQuery == "" {
		return
	}
	type pair struct{ k, v string }
	var kept []pair
	removed := false
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		k, v = formURLDecode(k), formURLDecode(v)
		if isTrackingParam(k) {
			removed = true
			continue
		}
		kept = append(kept, pair{k, v})
	}
	if !removed {
		return
	}
	parts := make([]string, 0, len(kept))
	for _, p := range kept {
		parts = append(parts, formURLEncode(p.k)+"="+formURLEncode(p.v))
	}
	u.RawQuery = strings.Join(parts, "&")
	u.ForceQuery = false
}

var (
	reMapTokenRun   = regexp.MustCompile(`[\p{L}\p{N}]+`)
	reMapCamelSplit = regexp.MustCompile(`([a-z\d])([A-Z])`)
)

func safeDecodeURIComponent(raw string) string {
	v, err := url.PathUnescape(raw)
	if err != nil || !utf8.ValidString(v) {
		return raw
	}
	return v
}

// tokenizeMapSegment splits a URL path or title into lowercase letter/digit tokens, whole and camelCase-split.
func tokenizeMapSegment(raw string) []string {
	dec := safeDecodeURIComponent(raw)
	whole := reMapTokenRun.FindAllString(strings.ToLower(dec), -1)
	split := reMapTokenRun.FindAllString(strings.ToLower(reMapCamelSplit.ReplaceAllString(dec, "${1} ${2}")), -1)
	out := make([]string, 0, len(whole)+len(split))
	seen := map[string]bool{}
	for _, t := range append(whole, split...) {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// matchesWholeMapToken matches a query term against whole tokens, allowing a short plural/stem suffix
// (`voice` -> `voices`) only at a token's start, never mid-word (`invoices`).
func matchesWholeMapToken(tokens []string, term string) (matched, exact bool) {
	q := strings.ToLower(term)
	for _, tok := range tokens {
		if tok == q {
			return true, true
		}
		if jsLen(q) >= 4 && strings.HasPrefix(tok, q) && jsLen(tok) <= jsLen(q)+3 {
			return true, false
		}
	}
	return false, false
}

var (
	reMapRegionalLocale   = regexp.MustCompile(`(?i)^/([a-z]{2}-[a-z]{2,4})(?:/|$)`)
	reMapTranslatedLocale = regexp.MustCompile(`(?i)^/(de|fr|es|ja|ko|zh|pt|ru|it|nl|pl|tr|vi|id|th|ar|uk|cs|sv|da|fi|he)(?:/|$)`)
	reMapLowValuePage     = regexp.MustCompile(`/(?:login|signup|contact/report-content)\b`)
	reMapRepoChrome       = regexp.MustCompile(`/(?:actions|activity|pulse|stargazers|watchers|forks|network|security/advisories|custom-properties)(?:/|$)`)
	reMapDotfileBlob      = regexp.MustCompile(`/blob/[^/]+/\.[a-z0-9]`)
	reMapDocsLike         = regexp.MustCompile(`/(?:readme\.md|docs/|guide|getting-started|reference|api/)`)
	reMapArchiveSitemap   = regexp.MustCompile(`(?i)(?:^|[-_/])(?:authors?|archives?|tags?|users?|categories)(?:[-_.\d]|$)`)
	reMapSitemapSeq       = regexp.MustCompile(`(?i)(?:^|[-_/])(\d{1,5})\.xml(?:\.gz)?(?:$|[?#])`)
)

func extractURLLocalePrefix(pathname string) string {
	if m := reMapRegionalLocale.FindStringSubmatch(pathname); m != nil {
		return strings.ToLower(m[1])
	}
	if m := reMapTranslatedLocale.FindStringSubmatch(pathname); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// scoreMapURLQuality ranks docs-like URLs up and login pages, repository chrome, dotfiles and (when the map root has
// no locale) translated locales down.
func scoreMapURLQuality(urlStr, rootLocale, searchFilter string) int {
	lower := strings.ToLower(urlStr)
	if reMapLowValuePage.MatchString(lower) {
		return -30
	}
	if reMapRepoChrome.MatchString(lower) {
		return -15
	}
	localePenalty := 0
	if rootLocale == "" {
		if u, ok := jsParseURL(urlStr, ""); ok {
			if cand := extractURLLocalePrefix(jsPathname(u)); cand != "" && (searchFilter == "" || !strings.Contains(searchFilter, cand)) {
				localePenalty = -18
			}
		}
	}
	if reMapDotfileBlob.MatchString(lower) {
		return -10 + localePenalty
	}
	if reMapDocsLike.MatchString(lower) {
		return 10 + localePenalty
	}
	return localePenalty
}

// scoreChildSitemap favours child sitemaps naming the map's subpath or search terms and demotes archive/tag/author ones.
func scoreChildSitemap(smURL string, pathHintTokens, searchHintTokens []string) int {
	lower := strings.ToLower(smURL)
	score := 0
	for _, pt := range pathHintTokens {
		if strings.Contains(lower, pt) {
			score += 10
		}
	}
	for _, st := range searchHintTokens {
		if strings.Contains(lower, st) {
			score += 6
		}
	}
	if score == 0 && reMapArchiveSitemap.MatchString(lower) {
		score -= 8
	}
	return score
}

// extractSitemapSeq returns the trailing number of `sitemap-12.xml`-style names, or -1.
func extractSitemapSeq(smURL string) int {
	m := reMapSitemapSeq.FindStringSubmatch(smURL)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// Per-process memory of discovery probes (`/llms.txt`, a subpath `llms.txt`, `/sitemap.xml`, `/sitemap-index.xml`)
// that answered a definitive 404/410: map skips them for mapProbeMissTTL and reports them with `cached: true`.
const (
	mapProbeMissTTL        = 6 * time.Hour
	mapProbeMissMaxEntries = 2000
)

var mapProbeIDs = map[string]bool{"llms": true, "llms-sub": true, "sitemap": true, "sitemap-index": true}

type expiringEntry[T any] struct {
	val       T
	expiresAt time.Time
	seq       uint64
}

// expiringCache is a small insertion-ordered TTL cache that evicts the oldest entry past maxEntries.
type expiringCache[T any] struct {
	mu         sync.Mutex
	m          map[string]expiringEntry[T]
	seq        uint64
	ttl        time.Duration
	maxEntries int
	touchOnGet bool
}

func newExpiringCache[T any](ttl time.Duration, maxEntries int, touchOnGet bool) *expiringCache[T] {
	return &expiringCache[T]{m: map[string]expiringEntry[T]{}, ttl: ttl, maxEntries: maxEntries, touchOnGet: touchOnGet}
}

func (c *expiringCache[T]) get(key string, now time.Time) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	e, ok := c.m[key]
	if !ok {
		return zero, false
	}
	if !now.Before(e.expiresAt) {
		delete(c.m, key)
		return zero, false
	}
	if c.touchOnGet {
		c.seq++
		e.seq = c.seq
		c.m[key] = e
	}
	return e.val, true
}

func (c *expiringCache[T]) set(key string, val T, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
	for len(c.m) >= c.maxEntries {
		oldestKey, oldestSeq := "", uint64(0)
		for k, e := range c.m {
			if oldestKey == "" || e.seq < oldestSeq {
				oldestKey, oldestSeq = k, e.seq
			}
		}
		delete(c.m, oldestKey)
	}
	c.seq++
	c.m[key] = expiringEntry[T]{val: val, expiresAt: now.Add(c.ttl), seq: c.seq}
}

func (c *expiringCache[T]) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m = map[string]expiringEntry[T]{}
}

var (
	mapProbeMisses = newExpiringCache[int](mapProbeMissTTL, mapProbeMissMaxEntries, false)
	// wikipediaSitemapCache remembers a Wikipedia host's sitemap URLs for a day (hub/src/wikipedia.ts).
	wikipediaSitemapCache = newExpiringCache[[]string](24*time.Hour, 64, true)
)

func getCachedWikipediaSitemapURLs(host string, now time.Time) []string {
	v, ok := wikipediaSitemapCache.get(strings.ToLower(strings.TrimSpace(host)), now)
	if !ok {
		return nil
	}
	return v
}

func setCachedWikipediaSitemapURLs(host string, urls []string, now time.Time) {
	if len(urls) > 5000 {
		urls = urls[:5000]
	}
	wikipediaSitemapCache.set(strings.ToLower(strings.TrimSpace(host)), append([]string(nil), urls...), now)
}

// payloadHasCallerCookies reports caller session cookies (payload.cookies or a Cookie header), which map refuses.
func payloadHasCallerCookies(payload map[string]any) bool {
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
	isCookieName := func(k string) bool {
		lk := strings.ToLower(strings.TrimSpace(k))
		return lk == "cookie" || lk == "cookie2" || lk == "set-cookie"
	}
	switch hdrs := payload["headers"].(type) {
	case map[string]any:
		for k, v := range hdrs {
			if isCookieName(k) && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
				return true
			}
		}
	case []any:
		for _, entry := range hdrs {
			if pair, ok := entry.([]any); ok && len(pair) > 0 {
				if k, ok := pair[0].(string); ok && isCookieName(k) {
					return true
				}
			}
		}
	}
	return false
}
