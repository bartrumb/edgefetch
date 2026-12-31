package hubstore

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

const (
	// MaxPhotoCacheEntries bounds persisted photo metadata records in Store.
	MaxPhotoCacheEntries = 4096
	// MaxPhotoBytes caps the decoded size of a cached image.
	MaxPhotoBytes = 8 << 20
	// DefaultPhotoCacheTTL is how long cached photo metadata stays fresh before revalidation.
	DefaultPhotoCacheTTL = 24 * time.Hour
	// DefaultPhotoMaxItems caps how many top image search results are fetched and cached per call.
	DefaultPhotoMaxItems = 12
	// DefaultPhotoTotalBudget bounds the wall-clock duration of photo caching for one search call.
	DefaultPhotoTotalBudget = 8 * time.Second
	// DefaultPhotoUserAgent identifies photo and robots.txt fetches.
	DefaultPhotoUserAgent = "EdgeFetch (bot@edgefetch.dev)"

	maxPhotoRedirects   = 3
	photoFetchTimeout   = 5 * time.Second
	minPhotoHostPause   = 1000 * time.Millisecond
	defaultPhotoWorkers = 4
)

type photoCacheEntry struct {
	Key          string `json:"key"`
	Scope        string `json:"scope"`
	SourceURL    string `json:"sourceUrl"`
	Namespace    string `json:"namespace"`
	BlobSHA      string `json:"blobSha"`
	ContentSHA   string `json:"contentSha"`
	ArtifactID   string `json:"artifactId"`
	MimeType     string `json:"mimeType"`
	Format       string `json:"format,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	ContentBytes int    `json:"contentBytes"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
	FetchedAtMs  int64  `json:"fetchedAtMs"`
	ExpiresAtMs  int64  `json:"expiresAtMs"`
}

// PhotoCacheOptions configures CacheSearchPhotos.
type PhotoCacheOptions struct {
	Store        *Store
	PublicOrigin string
	SelfHost     string
	OwnerID      string
	Private      bool
	TTL          time.Duration
	NoCache      bool
	MaxAge       time.Duration
	HasMaxAge    bool
	Now          func() time.Time
	// Client overrides the outbound HTTP client (for example in unit tests). When nil, a default client
	// using politeness.RejectNonPublicPeer is created.
	Client *http.Client
	// RobotsClient optionally overrides the HTTP client used for /robots.txt checks (defaults to Client).
	RobotsClient *http.Client
	Robots       *politeness.Registry
	UserAgent    string
	MaxItems     int
	MaxBytes     int
	TotalBudget  time.Duration
}

var defaultPhotoRobots = politeness.NewRegistry()

func safePhotoClient(custom *http.Client) *http.Client {
	if custom != nil {
		cp := *custom
		cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &cp
	}
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   politeness.RejectNonPublicPeer,
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = dialer.DialContext
	return &http.Client{
		Timeout:       photoFetchTimeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func photoScope(ownerID string, isPrivate bool) (scopePrefix, blobNS string) {
	cleanOwner := strings.TrimSpace(ownerID)
	if isPrivate {
		scopePrefix = "priv:" + hashedUserNamespace(cleanOwner)
	} else {
		scopePrefix = "pub"
	}
	blobNS = sanitizeIdentifier("photo_"+scopePrefix, "photo_pub", 64)
	return scopePrefix, blobNS
}

func photoSelfHost(publicOrigin string) string {
	u, err := url.Parse(strings.TrimSpace(publicOrigin))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func photoArtifactURL(_, artifactID string) string {
	return "/v1/artifacts/" + artifactID
}

func (s *Store) getPhotoEntry(key string) *photoCacheEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.state.Photos[key]
	if !ok || e == nil {
		return nil
	}
	cp := *e
	return &cp
}

func (s *Store) findPhotoByContentSHA(scope, contentSHA string) *photoCacheEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.state.Photos {
		if e != nil && e.Scope == scope && e.ContentSHA == contentSHA && e.BlobSHA != "" {
			cp := *e
			return &cp
		}
	}
	return nil
}

func (s *Store) putPhotoEntry(entry *photoCacheEntry, ownerID string, isPrivate bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.state.Photos[entry.Key]; !exists {
		evictOldestEntry(s.state.Photos, MaxPhotoCacheEntries, func(v *photoCacheEntry) int64 {
			if v == nil {
				return 0
			}
			return v.FetchedAtMs
		})
	}
	cp := *entry
	s.state.Photos[entry.Key] = &cp
	s.evictMemArtifactsLocked(entry.ArtifactID)
	s.state.Artifacts[entry.ArtifactID] = &markdownArtifactRecord{
		ID:         entry.ArtifactID,
		OwnerID:    strings.TrimSpace(ownerID),
		URL:        entry.SourceURL,
		Namespace:  entry.Namespace,
		BlobSHA:    entry.BlobSHA,
		ContentSHA: entry.ContentSHA,
		IsPrivate:  isPrivate,
		Raw:        true,
		Binary:     true,
		TotalChars: entry.ContentBytes,
		CreatedAt:  entry.FetchedAtMs,
	}
	_ = s.saveStateLocked()
}

func (s *Store) putPhotoBlob(namespace string, raw []byte) (blobSHA, contentSHA string, contentBytes, storedBytes int, err error) {
	blobSHA, contentSHA, contentBytes, storedBytes, err = s.PutRawBlob(namespace, raw)
	if err == nil {
		s.mu.Lock()
		s.photoBlobPuts++
		s.mu.Unlock()
	}
	return blobSHA, contentSHA, contentBytes, storedBytes, err
}

func (s *Store) photoBlobExists(entry *photoCacheEntry) bool {
	if entry == nil || entry.Namespace == "" || entry.BlobSHA == "" {
		return false
	}
	_, ok, err := s.GetGzipBlob(entry.Namespace, entry.BlobSHA)
	return err == nil && ok
}

type photoRobotsFlight struct {
	done  chan struct{}
	entry *politeness.RobotsEntry
}

var (
	photoRobotsMu      sync.Mutex
	photoRobotsFlights = make(map[string]*photoRobotsFlight)
)

func fetchPhotoRobots(ctx context.Context, client *http.Client, reg *politeness.Registry, targetURL, selfHost, ua string, now time.Time) (*politeness.RobotsEntry, bool, string) {
	u, err := url.Parse(targetURL)
	if err != nil || u.Host == "" {
		return nil, false, "invalid_url"
	}
	origin := strings.ToLower(u.Scheme + "://" + u.Host)
	token := politeness.CanonicalProductToken(ua)
	hs := reg.Get(u.Hostname(), now)
	if cached := hs.CachedRobotsFor(now, origin, token); cached != nil {
		if cached.Distressed {
			return cached, false, "robots_unreachable"
		}
		if !cached.Allowed(u.RequestURI()) {
			return cached, false, "robots_disallowed"
		}
		return cached, true, ""
	}
	flightKey := origin + "\x00" + token
	photoRobotsMu.Lock()
	if existing, ok := photoRobotsFlights[flightKey]; ok {
		photoRobotsMu.Unlock()
		select {
		case <-existing.done:
		case <-ctx.Done():
			return nil, false, "timeout"
		}
		if existing.entry == nil || existing.entry.Distressed {
			return existing.entry, false, "robots_unreachable"
		}
		if !existing.entry.Allowed(u.RequestURI()) {
			return existing.entry, false, "robots_disallowed"
		}
		return existing.entry, true, ""
	}
	fl := &photoRobotsFlight{done: make(chan struct{})}
	photoRobotsFlights[flightKey] = fl
	photoRobotsMu.Unlock()
	defer func() {
		photoRobotsMu.Lock()
		delete(photoRobotsFlights, flightKey)
		photoRobotsMu.Unlock()
		close(fl.done)
	}()

	cacheDistressed := func(reason string) *politeness.RobotsEntry {
		entry := &politeness.RobotsEntry{
			Origin:     origin,
			AgentToken: token,
			Distressed: true,
			Reason:     reason,
			ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
		}
		hs.SetRobots(now, entry, 0)
		fl.entry = entry
		return entry
	}

	robotsURL := origin + "/robots.txt"
	cur := robotsURL
	for hops := 0; hops <= maxPhotoRedirects; hops++ {
		if _, ok := websearch.ValidatePhotoFetchURL(cur, selfHost); !ok {
			cacheDistressed("robots_invalid_redirect")
			return nil, false, "robots_disallowed"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return nil, false, "fetch_error"
		}
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, "timeout"
			}
			cacheDistressed("robots_unreachable")
			return nil, false, "robots_unreachable"
		}
		status := resp.StatusCode
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		var body []byte
		truncated := false
		if status >= 200 && status < 300 {
			raw, rErr := io.ReadAll(io.LimitReader(resp.Body, politeness.RobotsMaxBytes+1))
			_ = resp.Body.Close()
			if rErr != nil {
				cacheDistressed("robots_read_error")
				return nil, false, "robots_unreachable"
			}
			if len(raw) > politeness.RobotsMaxBytes {
				truncated = true
				raw = raw[:politeness.RobotsMaxBytes]
			}
			body = raw
		} else {
			_ = resp.Body.Close()
		}
		if status == 301 || status == 302 || status == 303 || status == 307 || status == 308 {
			if loc == "" {
				cacheDistressed("robots_invalid_redirect")
				return nil, false, "robots_unreachable"
			}
			nextURL, err := url.Parse(loc)
			if err != nil {
				cacheDistressed("robots_invalid_redirect")
				return nil, false, "robots_unreachable"
			}
			base, _ := url.Parse(cur)
			cur = base.ResolveReference(nextURL).String()
			continue
		}
		if reason := politeness.RobotsUnreachable(status); reason != "" {
			cacheDistressed(reason)
			return nil, false, "robots_unreachable"
		}
		var entry *politeness.RobotsEntry
		if status >= 200 && status < 300 {
			text := string(body)
			if truncated {
				text = politeness.TrimToCompleteRobotsLines(text)
			}
			entry = politeness.ParseRobotsTxt(text, token, now.Add(politeness.RobotsCacheTTL))
			entry.Origin = origin
			entry.AgentToken = token
		} else {
			entry = &politeness.RobotsEntry{
				Origin:     origin,
				AgentToken: token,
				ExpiresAt:  now.Add(politeness.RobotsCacheTTL),
			}
		}
		hs.SetRobots(now, entry, 0)
		fl.entry = entry
		if !entry.Allowed(u.RequestURI()) {
			return entry, false, "robots_disallowed"
		}
		return entry, true, ""
	}
	cacheDistressed("robots_too_many_redirects")
	return nil, false, "robots_unreachable"
}

func applyCachedPhotoFields(r *websearch.Result, e *photoCacheEntry, publicOrigin string, cached, updated bool) {
	r.PhotoSHA256 = e.ContentSHA
	r.ArtifactID = e.ArtifactID
	r.ArtifactURL = photoArtifactURL(publicOrigin, e.ArtifactID)
	r.ImageMimeType = e.MimeType
	r.ImageFormat = e.Format
	r.ImageBytes = e.ContentBytes
	if e.Width > 0 {
		r.ImageWidth = e.Width
	}
	if e.Height > 0 {
		r.ImageHeight = e.Height
	}
	r.PhotoCached = cached
	r.PhotoR2Updated = updated
	r.PhotoSkipped = ""
}

// CacheSearchPhotos fetches, validates, deduplicates, and stores images from search results into Store.
// Blobs are written only when new content bytes differ from the cached digest or the blob is not yet stored.
func CacheSearchPhotos(ctx context.Context, results []websearch.Result, opts PhotoCacheOptions) []websearch.Result {
	if opts.Store == nil || len(results) == 0 {
		return results
	}
	out := make([]websearch.Result, len(results))
	copy(out, results)

	budget := opts.TotalBudget
	if budget <= 0 {
		budget = DefaultPhotoTotalBudget
	}
	runCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	storeTTL := opts.TTL
	if storeTTL <= 0 {
		storeTTL = DefaultPhotoCacheTTL
	}
	freshMaxAge := storeTTL
	if opts.HasMaxAge && opts.MaxAge < freshMaxAge {
		freshMaxAge = max(0, opts.MaxAge)
	}
	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = DefaultPhotoUserAgent
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 || maxBytes > MaxPhotoBytes {
		maxBytes = MaxPhotoBytes
	}
	reg := opts.Robots
	if reg == nil {
		reg = defaultPhotoRobots
	}
	limit := min(len(out), DefaultPhotoMaxItems)
	if opts.MaxItems > 0 && opts.MaxItems < limit {
		limit = opts.MaxItems
	}
	client := safePhotoClient(opts.Client)
	robotsClient := client
	if opts.RobotsClient != nil {
		robotsClient = safePhotoClient(opts.RobotsClient)
	}
	selfHost := strings.TrimSpace(opts.SelfHost)
	if selfHost == "" {
		selfHost = photoSelfHost(opts.PublicOrigin)
	}
	scopePrefix, blobNS := photoScope(opts.OwnerID, opts.Private)
	cleanOwner := strings.TrimSpace(opts.OwnerID)

	byHost := make(map[string][]int)
	var hostOrder []string
	for i := range limit {
		rawURL := strings.TrimSpace(out[i].ImageURL)
		if rawURL == "" {
			continue
		}
		cleanURL, ok := websearch.ValidatePhotoFetchURL(rawURL, selfHost)
		if !ok {
			out[i].PhotoSkipped = "invalid_url"
			continue
		}
		u, _ := url.Parse(cleanURL)
		h := strings.ToLower(u.Hostname())
		if _, seen := byHost[h]; !seen {
			hostOrder = append(hostOrder, h)
		}
		byHost[h] = append(byHost[h], i)
	}

	hostJobs := make(chan []int, len(hostOrder))
	for _, h := range hostOrder {
		hostJobs <- byHost[h]
	}
	close(hostJobs)

	workers := min(defaultPhotoWorkers, max(1, len(hostOrder)))
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idxs := range hostJobs {
				for _, idx := range idxs {
					if runCtx.Err() != nil {
						out[idx].PhotoSkipped = "timeout"
						continue
					}
					cacheOnePhoto(runCtx, &out[idx], opts.Store, client, robotsClient, reg, opts.PublicOrigin, selfHost, scopePrefix, blobNS, cleanOwner, opts.Private, opts.NoCache, ua, maxBytes, storeTTL, freshMaxAge, nowFn)
				}
			}
		}()
	}
	wg.Wait()
	return out
}

func waitPhotoHostTurn(ctx context.Context, hs *politeness.HostState, crawlDelay time.Duration, nowFn func() time.Time) (bool, string) {
	now := nowFn()
	wait := max(minPhotoHostPause, crawlDelay)
	if rem := hs.WaitDelay(now); rem > 0 {
		if deadline, hasDL := ctx.Deadline(); hasDL && time.Now().Add(rem).After(deadline) {
			if crawlDelay > minPhotoHostPause {
				return false, "crawl_delay_exceeds_budget"
			}
			return false, "timeout"
		}
		timer := time.NewTimer(rem)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return false, "timeout"
		}
		now = nowFn()
	}
	hs.RecordOutcome(now, wait, 0, http.StatusOK, false, false)
	return true, ""
}

func cacheOnePhoto(
	ctx context.Context,
	r *websearch.Result,
	store *Store,
	client, robotsClient *http.Client,
	reg *politeness.Registry,
	publicOrigin, selfHost, scopePrefix, blobNS, ownerID string,
	isPrivate, noCache bool,
	ua string,
	maxBytes int,
	storeTTL, freshMaxAge time.Duration,
	nowFn func() time.Time,
) {
	cleanURL, ok := websearch.ValidatePhotoFetchURL(r.ImageURL, selfHost)
	if !ok {
		r.PhotoSkipped = "invalid_url"
		return
	}
	now := nowFn()
	nowMs := now.UnixMilli()
	cacheKey := scopePrefix + "\x00" + cleanURL
	prev := store.getPhotoEntry(cacheKey)
	hasBlob := store.photoBlobExists(prev)
	if !noCache && freshMaxAge > 0 && prev != nil && nowMs < prev.ExpiresAtMs && nowMs-prev.FetchedAtMs <= freshMaxAge.Milliseconds() && hasBlob {
		applyCachedPhotoFields(r, prev, publicOrigin, true, false)
		return
	}

	curURL := cleanURL
	for hops := 0; hops <= maxPhotoRedirects; hops++ {
		validURL, valid := websearch.ValidatePhotoFetchURL(curURL, selfHost)
		if !valid {
			r.PhotoSkipped = "invalid_url"
			return
		}
		entry, allowed, skipReason := fetchPhotoRobots(ctx, robotsClient, reg, validURL, selfHost, ua, now)
		if !allowed {
			r.PhotoSkipped = skipReason
			return
		}
		u, _ := url.Parse(validURL)
		var crawlDelay time.Duration
		if entry != nil {
			crawlDelay = entry.CrawlDelay
		}
		hs := reg.Get(u.Hostname(), now)
		if okTurn, turnSkip := waitPhotoHostTurn(ctx, hs, crawlDelay, nowFn); !okTurn {
			r.PhotoSkipped = turnSkip
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, validURL, nil)
		if err != nil {
			r.PhotoSkipped = "invalid_url"
			return
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif,*/*;q=0.5")
		if hops == 0 && prev != nil && hasBlob {
			if prev.ETag != "" {
				req.Header.Set("If-None-Match", prev.ETag)
			}
			if prev.LastModified != "" {
				req.Header.Set("If-Modified-Since", prev.LastModified)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				r.PhotoSkipped = "timeout"
			} else {
				r.PhotoSkipped = "fetch_error"
			}
			return
		}
		status := resp.StatusCode
		if status == 301 || status == 302 || status == 303 || status == 307 || status == 308 {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			if loc == "" || hops == maxPhotoRedirects {
				r.PhotoSkipped = "too_many_redirects"
				return
			}
			nextRef, err := url.Parse(loc)
			if err != nil {
				r.PhotoSkipped = "invalid_url"
				return
			}
			base, _ := url.Parse(validURL)
			curURL = base.ResolveReference(nextRef).String()
			continue
		}
		if status == http.StatusNotModified && prev != nil && hasBlob {
			_ = resp.Body.Close()
			refreshed := *prev
			refreshed.FetchedAtMs = nowMs
			refreshed.ExpiresAtMs = nowMs + storeTTL.Milliseconds()
			if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
				refreshed.ETag = etag
			}
			if lm := strings.TrimSpace(resp.Header.Get("Last-Modified")); lm != "" {
				refreshed.LastModified = lm
			}
			store.putPhotoEntry(&refreshed, ownerID, isPrivate)
			applyCachedPhotoFields(r, &refreshed, publicOrigin, true, false)
			return
		}
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			ra := resp.Header.Get("Retry-After")
			_ = resp.Body.Close()
			wait := politeness.ParseRetryAfter(ra, now)
			if wait > 0 {
				hs.NoteRateLimit(now, wait)
			}
			hs.RecordOutcome(now, minPhotoHostPause, wait, status, true, false)
			r.PhotoSkipped = "rate_limited"
			return
		}
		if status < 200 || status >= 300 {
			_ = resp.Body.Close()
			r.PhotoSkipped = "http_error"
			return
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
		_ = resp.Body.Close()
		if rErr != nil {
			r.PhotoSkipped = "fetch_error"
			return
		}
		if len(body) == 0 {
			r.PhotoSkipped = "empty_body"
			return
		}
		if len(body) > maxBytes {
			r.PhotoSkipped = "too_large"
			return
		}
		info := websearch.InspectPhotoResponse(body, resp.Header.Get("Content-Type"))
		if !info.Valid {
			r.PhotoSkipped = "not_image"
			return
		}
		newContentSHA := sha256Hex(body)
		artifactID := sha256Hex([]byte(scopePrefix + "\x00" + newContentSHA))
		var blobSHA string
		contentBytes := len(body)
		needWrite := true
		cachedHit := false
		if prev != nil && prev.Scope == scopePrefix && prev.ContentSHA == newContentSHA && hasBlob {
			needWrite = false
			cachedHit = true
			blobSHA = prev.BlobSHA
			contentBytes = prev.ContentBytes
		} else if existing := store.findPhotoByContentSHA(scopePrefix, newContentSHA); existing != nil && store.photoBlobExists(existing) {
			needWrite = false
			cachedHit = true
			blobSHA = existing.BlobSHA
			contentBytes = existing.ContentBytes
		}
		if needWrite {
			var err error
			blobSHA, _, contentBytes, _, err = store.putPhotoBlob(blobNS, body)
			if err != nil {
				r.PhotoSkipped = "storage_error"
				return
			}
		}
		photoEntry := &photoCacheEntry{
			Key:          cacheKey,
			Scope:        scopePrefix,
			SourceURL:    cleanURL,
			Namespace:    blobNS,
			BlobSHA:      blobSHA,
			ContentSHA:   newContentSHA,
			ArtifactID:   artifactID,
			MimeType:     info.MimeType,
			Format:       info.Format,
			Width:        info.Width,
			Height:       info.Height,
			ContentBytes: contentBytes,
			ETag:         strings.TrimSpace(resp.Header.Get("ETag")),
			LastModified: strings.TrimSpace(resp.Header.Get("Last-Modified")),
			FetchedAtMs:  nowMs,
			ExpiresAtMs:  nowMs + storeTTL.Milliseconds(),
		}
		store.putPhotoEntry(photoEntry, ownerID, isPrivate)
		applyCachedPhotoFields(r, photoEntry, publicOrigin, cachedHit, needWrite)
		return
	}
}
