package jobs

import (
	"net/url"
	"strings"
	"unicode"
)

// The Cloudflare hub's answers are shaped by JavaScript's text and URL rules. These helpers follow them.

// jsSpace is JavaScript's `\s`, for use inside a character class.
const jsSpace = `\s\v\p{Z}\x{FEFF}`

func trimSpaceJS(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return (unicode.IsSpace(r) && r != 0x85) || r == 0xFEFF })
}

// lenUTF16 is JavaScript's `.length`.
func lenUTF16(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}
	return n
}

// cleanURLKey compares URLs without case or trailing slashes.
func cleanURLKey(u string) string { return strings.ToLower(strings.TrimRight(u, "/")) }

func urlHost(raw string) string {
	u, ok := parseStrictURL(raw)
	if !ok {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// stringSet keeps strings in the order they were first added.
type stringSet struct {
	list []string
	has  map[string]bool
}

func (s *stringSet) add(values ...string) {
	if s.has == nil {
		s.has = map[string]bool{}
	}
	for _, v := range values {
		if !s.has[v] {
			s.has[v] = true
			s.list = append(s.list, v)
		}
	}
}

func uniqueStrings(lists ...[]string) []string {
	var s stringSet
	for _, l := range lists {
		s.add(l...)
	}
	return s.list
}

// editedURL changes query parameters like `URL.searchParams`: order is kept, and the query is written anew only when
// a parameter was set.
type editedURL struct {
	u     *url.URL
	pairs [][2]string
	dirty bool
}

func editURL(raw string) (*editedURL, bool) {
	u, ok := parseStrictURL(raw)
	if !ok {
		return nil, false
	}
	e := &editedURL{u: u}
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part != "" {
			k, v, _ := strings.Cut(part, "=")
			e.pairs = append(e.pairs, [2]string{formDecode(k), formDecode(v)})
		}
	}
	return e, true
}

func (e *editedURL) hasParam(key string) bool {
	for _, p := range e.pairs {
		if p[0] == key {
			return true
		}
	}
	return false
}

func (e *editedURL) setParam(key, value string) {
	e.dirty = true
	kept, found := e.pairs[:0], false
	for _, p := range e.pairs {
		if p[0] == key {
			if found {
				continue
			}
			found, p[1] = true, value
		}
		kept = append(kept, p)
	}
	if !found {
		kept = append(kept, [2]string{key, value})
	}
	e.pairs = kept
}

func (e *editedURL) String() string {
	if e.dirty {
		parts := make([]string, len(e.pairs))
		for i, p := range e.pairs {
			parts[i] = formEncode(p[0]) + "=" + formEncode(p[1])
		}
		e.u.RawQuery = strings.Join(parts, "&")
	}
	return canonicalWhatwgURLString(e.u)
}

func formDecode(s string) string {
	if v, err := url.QueryUnescape(s); err == nil {
		return v
	}
	return strings.ReplaceAll(s, "+", " ")
}

func formEncode(s string) string {
	return strings.NewReplacer("~", "%7E", "%2A", "*").Replace(url.QueryEscape(s))
}
