package jobs

import (
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	pageCacheTTL        = 5 * time.Minute
	pageCacheMaxEntries = 128
	pageCacheMaxRecords = 8000
)

// PageCache keeps successful pages for a few minutes and shares a page that is being fetched, across jobs calls. Keys
// hold the caller, so one caller never gets a page that was fetched for another.
type PageCache struct {
	mu       sync.Mutex
	entries  map[string]pageCacheEntry
	order    []string // oldest use first
	inFlight map[string]*pageFlight
}

type pageCacheEntry struct {
	reply   *PageReply
	expires time.Time
}

// pageFlight is a page being fetched; reply is set before done closes.
type pageFlight struct {
	done  chan struct{}
	reply *PageReply
}

func NewPageCache() *PageCache {
	return &PageCache{entries: map[string]pageCacheEntry{}, inFlight: map[string]*pageFlight{}}
}

func (c *PageCache) drop(key string) {
	delete(c.entries, key)
	if i := slices.Index(c.order, key); i >= 0 {
		c.order = slices.Delete(c.order, i, i+1)
	}
}

func (c *PageCache) get(key string) *PageReply {
	c.mu.Lock()
	defer c.mu.Unlock()
	hit, ok := c.entries[key]
	if !ok {
		return nil
	}
	c.drop(key)
	if !hit.expires.After(time.Now()) {
		return nil
	}
	c.entries[key] = hit
	c.order = append(c.order, key)
	return hit.reply
}

func (c *PageCache) put(key string, reply *PageReply) {
	if !reply.good() {
		return
	}
	size := func(r *PageReply) int {
		if r.Jobs == nil {
			return 1
		}
		return len(r.Jobs)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	records := size(reply)
	for k, e := range c.entries {
		if k == key || !e.expires.After(now) {
			c.drop(k)
		} else {
			records += size(e.reply)
		}
	}
	c.entries[key] = pageCacheEntry{reply: reply, expires: now.Add(pageCacheTTL)}
	c.order = append(c.order, key)
	for len(c.order) > pageCacheMaxEntries || (len(c.order) > 1 && records > pageCacheMaxRecords) {
		oldest := c.order[0]
		records -= size(c.entries[oldest].reply)
		c.drop(oldest)
	}
}

func (c *PageCache) flight(key string) *pageFlight {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inFlight[key]
}

func (c *PageCache) startFlight(key string, f *pageFlight) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.inFlight[key] = f
}

func (c *PageCache) endFlight(key string, f *pageFlight) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight[key] == f {
		delete(c.inFlight, key)
	}
}

// pageCacheKey names a page for one caller. Spellings of one job board share a key. "" means the page is not cached.
func pageCacheKey(req PageRequest, caller string) string {
	raw := trimSpaceJS(req.URL)
	if !strings.HasPrefix(raw, "https://") {
		return ""
	}
	u, ok := parseStrictURL(raw)
	if !ok {
		return ""
	}
	u.Fragment, u.RawFragment = "", ""
	page, ok := canonicalBoardURL(u)
	if !ok {
		return ""
	}
	formats := "markdown"
	if req.Formats != nil {
		formats = strings.Join(slices.Sorted(slices.Values(req.Formats)), ",")
	}
	key := caller + "|" + page + "|" + formats + "|" + strings.ToLower(trimSpaceJS(req.Target)) + "|" + strings.ToLower(trimSpaceJS(req.Site))
	if req.ATSLiteBoard {
		key += "|lite"
	}
	return key
}

func canonicalBoardURL(u *url.URL) (string, bool) {
	host := strings.ToLower(u.Hostname())
	parts := splitCleanPathSegments(u.EscapedPath())
	query := u.Query()
	firstPage := len(parts) == 1 && !query.Has("offset")
	switch {
	case host == "jobs.ashbyhq.com" && firstPage:
		org, ok := DecodeURIComponent(parts[0])
		return "https://jobs.ashbyhq.com/" + EncodeURIComponent(strings.ToLower(org)), ok
	case (host == "boards.greenhouse.io" || host == "job-boards.greenhouse.io") && firstPage:
		page := "https://job-boards.greenhouse.io/" + strings.ToLower(parts[0])
		if strings.EqualFold(query.Get("content"), "false") {
			page += "?content=false"
		}
		return page, true
	case host == "jobs.lever.co" && firstPage:
		return "https://jobs.lever.co/" + strings.ToLower(parts[0]), true
	case host == "ats.rippling.com" && len(parts) >= 1:
		if len(parts) >= 2 && reLocaleSegment.MatchString(parts[0]) {
			parts = parts[1:]
		}
		if len(parts) == 1 || (len(parts) == 2 && parts[1] == "jobs") {
			return "https://ats.rippling.com/" + strings.ToLower(parts[0]) + "/jobs", true
		}
	}
	return canonicalWhatwgURLString(u), true
}
