package websearch

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// SnippetMaxChars is the per-result snippet ceiling. Engines return ~150-character descriptions; one more excerpt and
// a date give an answer extractor the context it lacked while staying far below full-page text.
const SnippetMaxChars = 1_200

var trackingQueryParams = map[string]bool{
	"utm_source": true, "utm_medium": true, "utm_campaign": true, "utm_term": true, "utm_content": true,
	"utm_id": true, "gclid": true, "fbclid": true, "msclkid": true, "mc_cid": true, "mc_eid": true,
	"_hsenc": true, "_hsmi": true,
}

var (
	reYear      = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	reISODate   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	reIndexFile = regexp.MustCompile(`(?i)^index\.[a-z0-9]+$`)
	reFileExt   = regexp.MustCompile(`(?i)\.[a-z0-9]{1,5}$`)
	reDashRuns  = regexp.MustCompile(`[-_]+`)
)

// CanonicalizeURL is the dedupe key for a result URL: https only, no credentials or fragment, lowercase host without a
// trailing dot, tracking parameters (utm_*, gclid, …) removed, and no trailing slash on a non-root path. ok=false
// drops the hit.
func CanonicalizeURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return "", false
	}
	u.Fragment, u.RawFragment = "", ""
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", false
	}
	if port := u.Port(); port != "" && port != "443" {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	if u.RawQuery != "" {
		kept := make([]string, 0, 4)
		for _, pair := range strings.Split(u.RawQuery, "&") {
			if pair == "" {
				continue
			}
			key, _, _ := strings.Cut(pair, "=")
			if k, err := url.QueryUnescape(key); err == nil {
				lk := strings.ToLower(k)
				if trackingQueryParams[lk] || strings.HasPrefix(lk, "utm_") {
					continue
				}
			}
			kept = append(kept, pair)
		}
		u.RawQuery = strings.Join(kept, "&")
		u.ForceQuery = false
	}
	if len(u.Path) > 1 && strings.HasSuffix(u.Path, "/") {
		u.Path = strings.TrimRight(u.Path, "/")
		if u.Path == "" {
			u.Path = "/"
		}
		u.RawPath = ""
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), true
}

// FetchURL is the URL to fetch for a hit whose canonical key dropped a trailing slash: docs sites serve "/page/" and
// 301 "/page" to it, so fetching the key costs a redirect plus a same-host pause. "" when the key is already exact.
func FetchURL(raw, canon string) string {
	ru, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || len(ru.Path) <= 1 || !strings.HasSuffix(ru.Path, "/") {
		return ""
	}
	cu, err := url.Parse(canon)
	if err != nil || strings.HasSuffix(cu.Path, "/") {
		return ""
	}
	cu.Path += "/"
	cu.RawPath = ""
	return cu.String()
}

// CleanText turns a provider field into plain single-line text: inline tags (<b>, <em>) become spaces, entities are
// decoded, zero-width marks dropped and whitespace collapsed.
func CleanText(raw string) string {
	if raw == "" {
		return ""
	}
	s := stripInlineTags(raw)
	if strings.IndexByte(s, '&') >= 0 {
		s = extract.DecodeHTMLEntities(s)
	}
	s = strings.Map(dropZeroWidth, s)
	return strings.Join(strings.Fields(s), " ")
}

func stripInlineTags(raw string) string {
	if strings.IndexByte(raw, '<') < 0 {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	i := 0
	for i < len(raw) {
		lt := strings.IndexByte(raw[i:], '<')
		if lt < 0 {
			b.WriteString(raw[i:])
			break
		}
		b.WriteString(raw[i : i+lt])
		gt := strings.IndexByte(raw[i+lt+1:], '>')
		if gt < 0 {
			b.WriteString(raw[i+lt:])
			break
		}
		b.WriteByte(' ')
		i = i + lt + 1 + gt + 1
	}
	return b.String()
}

// CapSnippet bounds a snippet at SnippetMaxChars runes, cutting at a word boundary when one is reasonably close.
func CapSnippet(text string) string {
	if utf8.RuneCountInString(text) <= SnippetMaxChars {
		return text
	}
	runes := []rune(text)
	cut := -1
	for i := SnippetMaxChars - 1; i >= 0; i-- {
		if runes[i] == ' ' {
			cut = i
			break
		}
	}
	if cut <= SnippetMaxChars*6/10 {
		cut = SnippetMaxChars - 1
	}
	return strings.TrimRightFunc(string(runes[:cut]), unicode.IsSpace) + "…"
}

// MergeSnippets appends the excerpts of extra (joined with " … ") that base lacks, then caps the result. Excerpt-level
// dedupe matters when two engines quote the same sentence among different ones.
func MergeSnippets(base, extra string) string {
	b, e := strings.TrimSpace(base), strings.TrimSpace(extra)
	if e == "" {
		return b
	}
	if b == "" {
		return CapSnippet(e)
	}
	if strings.Contains(strings.ToLower(e), strings.ToLower(b)) {
		return CapSnippet(e)
	}
	out := b
	for _, seg := range strings.Split(e, " … ") {
		s := strings.TrimSpace(seg)
		if s == "" || strings.Contains(strings.ToLower(out), strings.ToLower(s)) {
			continue
		}
		if utf8.RuneCountInString(out) >= SnippetMaxChars {
			break
		}
		out += " … " + s
	}
	return CapSnippet(out)
}

// ComposeSnippet builds a snippet from a description plus extra excerpts, prefixed with the publication date when it
// is absolute (has a year). Relative ages ("2 days ago") are dropped: they go stale in caches.
func ComposeSnippet(date string, parts []string) string {
	text := ""
	for _, p := range parts {
		if p != "" {
			text = MergeSnippets(text, p)
		}
	}
	d := strings.TrimSpace(date)
	if text == "" || d == "" || !reYear.MatchString(d) {
		return text
	}
	return CapSnippet(d + " — " + text)
}

// HumanizeURLTitle makes a readable title from a URL path ("Docs › Getting Started — example.com") for hits with none.
func HumanizeURLTitle(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	var segs []string
	for _, s := range strings.Split(u.EscapedPath(), "/") {
		if d, err := url.PathUnescape(s); err == nil {
			s = d
		}
		s = strings.TrimSpace(s)
		if s == "" || reIndexFile.MatchString(s) {
			continue
		}
		segs = append(segs, s)
	}
	if len(segs) > 4 {
		segs = segs[len(segs)-4:]
	}
	if len(segs) == 0 {
		return u.Hostname()
	}
	for i, s := range segs {
		s = reFileExt.ReplaceAllString(s, "")
		s = reDashRuns.ReplaceAllString(s, " ")
		segs[i] = capitalizeWordStarts(s)
	}
	return strings.Join(segs, " › ") + " — " + u.Hostname()
}

// capitalizeWordStarts upper-cases an ASCII letter that starts a word (after a non-word character), like JS
// `replace(/\b[a-z]/g, …)`.
func capitalizeWordStarts(s string) string {
	b := []byte(s)
	prevWord := false
	for i, c := range b {
		isWord := c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !prevWord && c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
		prevWord = isWord
	}
	return string(b)
}

// absoluteDate returns a publication date usable in a snippet: an ISO date's calendar part, or text with a year.
func absoluteDate(raw string) string {
	if reISODate.MatchString(raw) {
		return raw[:10]
	}
	if reYear.MatchString(raw) {
		return CleanText(raw)
	}
	return ""
}

// dropZeroWidth removes zero-width space, LTR/RTL marks and the byte-order mark.
func dropZeroWidth(r rune) rune {
	switch r {
	case 0x200b, 0x200e, 0x200f, 0xfeff:
		return -1
	}
	return r
}
