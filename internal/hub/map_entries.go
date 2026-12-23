package hub

import (
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// mapEntry is one discovered URL in a map answer.
type mapEntry struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	Score       int    `json:"score,omitempty"`
}

// orderedMapEntries keeps discovered entries in insertion order, like a JavaScript Map.
type orderedMapEntries struct {
	keys []string
	m    map[string]*mapEntry
}

func (o *orderedMapEntries) get(k string) *mapEntry { return o.m[k] }

func (o *orderedMapEntries) set(k string, e *mapEntry) {
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = e
}

func (o *orderedMapEntries) del(k string) { delete(o.m, k) }

func (o *orderedMapEntries) size() int { return len(o.m) }

func (o *orderedMapEntries) liveKeys() []string {
	out := make([]string, 0, len(o.m))
	for _, k := range o.keys {
		if _, ok := o.m[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// isBrandTwin tells whether host is the brand's .com site, named by a document of the mapped host itself.
func (m *siteMap) isBrandTwin(host, sourceHost string, allowSubdomains bool) bool {
	return m.brandComHost != "" && sourceHost != "" && trimHostDots(sourceHost) == trimHostDots(m.host) &&
		matchesHostScope(host, m.brandComHost, allowSubdomains)
}

func (m *siteMap) inScope(host string, allowSubdomains bool) bool {
	return matchesHostScope(host, m.host, allowSubdomains) ||
		(m.movedTo != nil && matchesSingleScopedHost(host, m.movedHost, allowSubdomains, m.movedHostShared))
}

// inSourceScope tells whether a document of sourceHost may name URLs on host.
func inSourceScope(host, sourceHost string, allowSubdomains bool) bool {
	return matchesSingleScopedHost(host, sourceHost, allowSubdomains, extract.HasPrivateSharedHostingSuffix(sourceHost))
}

// mapCandidate is a URL that a source names, with the source's words about it.
type mapCandidate struct {
	url, title, description string
	source                  string
	// base is the address that a relative url starts from, sourceHost the host of the document that names it.
	base, sourceHost string
}

// add puts a candidate into the map if it is in scope, and returns its key there, or "".
func (m *siteMap) add(c mapCandidate) string {
	u, ok := jsParseURL(c.url, c.base)
	if !ok || u.Scheme != "https" || u.Port() != "" || u.User != nil || !m.accepts(u, c.sourceHost) {
		return ""
	}
	jsClearHash(u)
	if m.opts.ignoreQueryParameters {
		u.RawQuery, u.ForceQuery = "", false
	} else {
		stripTrackingParams(u)
	}
	clean := u.String()
	similar := clean
	if m.opts.deduplicateSimilarURLs {
		p := jsPathname(u)
		if len(p) > 1 {
			p = strings.TrimRight(p, "/")
		}
		similar = jsOrigin(u) + p + jsSearch(u)
	}
	key := clean
	if k, hit := m.canonical[similar]; hit {
		key = k
	}
	title, description := extract.DecodeHTMLEntities(c.title), strings.TrimSpace(extract.DecodeHTMLEntities(c.description))
	if known := m.found.get(key); known != nil {
		known.improve(c.source, title, description)
		return key
	}
	m.canonical[similar] = clean
	m.found.set(clean, &mapEntry{URL: clean, Source: c.source, Title: title, Description: description})
	return clean
}

func (m *siteMap) accepts(u *url.URL, sourceHost string) bool {
	host := jsHostname(u)
	if !m.isBrandTwin(host, sourceHost, m.opts.includeSubdomains) {
		if !m.inScope(host, m.opts.includeSubdomains) || (sourceHost != "" && !inSourceScope(host, sourceHost, m.opts.includeSubdomains)) {
			return false
		}
	}
	if m.repoPrefix != "" && host == "github.com" {
		p := strings.ToLower(jsPathname(u))
		return p == m.repoPrefix || strings.HasPrefix(p, m.repoPrefix+"/")
	}
	return true
}

func isLlmsSource(source string) bool { return source == "llms.txt" || source == "subpath-llms.txt" }

// improve adds what another source says about a known URL. The titles of an llms.txt are curated, so they win.
func (e *mapEntry) improve(source, title, description string) {
	curated := isLlmsSource(source)
	if (e.Title == "" || curated) && title != "" {
		e.Title = title
	}
	if e.Description == "" {
		e.Description = description
	}
	if curated && !isLlmsSource(e.Source) {
		e.Source = source
	}
}

// mergeMarkdownTwins merges the `.md` and `/index.md` versions of pages, which an llms.txt lists, into the HTML pages.
func (m *siteMap) mergeMarkdownTwins() {
	keepMarkdown := reMapExplicitMd.MatchString(m.opts.search)
	for _, key := range m.found.liveKeys() {
		if !strings.HasSuffix(strings.ToLower(key), ".md") {
			continue
		}
		entry, twin := m.found.get(key), m.htmlTwin(key)
		if twin == nil {
			continue
		}
		if twin.Title == "" {
			twin.Title = entry.Title
		}
		if twin.Description == "" {
			twin.Description = entry.Description
		}
		if !keepMarkdown {
			m.found.del(key)
		}
	}
}

func (m *siteMap) htmlTwin(key string) *mapEntry {
	page := key[:len(key)-len(".md")]
	twins := []string{page, page + "/"}
	if reMapIndexMd.MatchString(key) {
		dir := key[:len(key)-len("index.md")]
		twins = append([]string{dir}, twins...)
		if len(dir) > len(m.origin)+1 {
			twins = slices.Insert(twins, 1, strings.TrimSuffix(dir, "/"))
		}
	}
	for _, t := range twins {
		if e := m.found.get(t); e != nil && e.URL != key {
			return e
		}
	}
	return nil
}
