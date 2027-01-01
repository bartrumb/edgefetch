package hubstore

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
	var dropped []*photoCacheEntry
	if prev, exists := s.state.Photos[entry.Key]; exists {
		dropped = append(dropped, prev)
	} else {
		for len(s.state.Photos) >= MaxPhotoCacheEntries {
			oldestKey, oldestAt := "", int64(1<<63-1)
			for k, v := range s.state.Photos {
				if v == nil {
					oldestKey, oldestAt = k, 0
					break
				}
				if v.FetchedAtMs < oldestAt {
					oldestKey, oldestAt = k, v.FetchedAtMs
				}
			}
			if oldestKey == "" {
				break
			}
			dropped = append(dropped, s.state.Photos[oldestKey])
			delete(s.state.Photos, oldestKey)
		}
	}
	cp := *entry
	s.state.Photos[entry.Key] = &cp
	s.dropUnusedPhotoBlobsLocked(dropped)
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

// dropUnusedPhotoBlobsLocked removes the stored picture, and the artifact that served it, of entries that left the
// cache, unless another entry still has the same picture. Without it a picture outlived every result that named it.
func (s *Store) dropUnusedPhotoBlobsLocked(dropped []*photoCacheEntry) {
	for _, gone := range dropped {
		if gone == nil || gone.BlobSHA == "" {
			continue
		}
		blobInUse, artifactInUse := false, false
		for _, e := range s.state.Photos {
			if e == nil {
				continue
			}
			blobInUse = blobInUse || (e.Namespace == gone.Namespace && e.BlobSHA == gone.BlobSHA)
			artifactInUse = artifactInUse || e.ArtifactID == gone.ArtifactID
		}
		if !artifactInUse {
			delete(s.state.Artifacts, gone.ArtifactID)
		}
		if blobInUse {
			continue
		}
		ns := sanitizeIdentifier(gone.Namespace, "default", 64)
		key := ns + "\x00" + gone.BlobSHA
		if s.dataDir != "" {
			if isValidSHA256Hex(gone.BlobSHA) {
				_ = os.Remove(filepath.Join(s.dataDir, "artifacts", blobNamespaceDir(ns), gone.BlobSHA[:2], gone.BlobSHA+".gz"))
			}
		} else if blob, ok := s.memBlobs[key]; ok {
			s.curMemBytes -= len(blob)
			delete(s.memBlobs, key)
			delete(s.memGen, key)
		}
		delete(s.state.Blobs, key)
	}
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

	cache := func(entry *politeness.RobotsEntry) *politeness.RobotsEntry {
		entry.Origin, entry.AgentToken = origin, token
		hs.SetRobots(now, entry, 0)
		fl.entry = entry
		return entry
	}
	refuse := func(reason string) (*politeness.RobotsEntry, bool, string) {
		cache(&politeness.RobotsEntry{Distressed: true, Reason: reason, ExpiresAt: now.Add(politeness.RobotsDistressTTL)})
		return nil, false, "robots_unreachable"
	}
	// A file that does not arrive, and a redirect that leads nowhere, mean a site without rules, as for the crawler.
	noRules := func(ttl time.Duration) (*politeness.RobotsEntry, bool, string) {
		return cache(&politeness.RobotsEntry{ExpiresAt: now.Add(ttl)}), true, ""
	}

	// politeness.RobotsAnswer.Step decides each step, as it does for the nodes and the Worker, so this hub follows the
	// same redirects, refuses the same answers and allows the same ones.
	cur := ""
	answer := politeness.RobotsAnswer{Next: origin + "/robots.txt", SelfHost: selfHost}
	var visited []string
	redirects, retried := 0, false
	for {
		if deadline, ok := ctx.Deadline(); ok {
			remainingMs := time.Until(deadline).Milliseconds()
			answer.RemainingMs = &remainingMs
		}
		step := answer.Step()
		switch {
		case step.Refusal != "":
			return refuse(step.Refusal)
		case step.Allowed && answer.Next == "" && answer.Status < 400:
			return noRules(politeness.RobotsDistressTTL)
		case step.Allowed:
			return noRules(politeness.RobotsCacheTTL)
		case step.Again:
			retried = true
		case step.Ask:
			if answer.Status != 0 {
				redirects++
			}
			if cur = answer.Next; step.UpgradedNext != "" {
				cur = step.UpgradedNext
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return refuse("robots_unreachable: robots.txt request invalid")
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "text/plain,*/*;q=0.8")
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, "timeout"
			}
			return noRules(politeness.RobotsDistressTTL)
		}
		visited = append(visited, cur)
		answer = politeness.RobotsAnswer{Status: resp.StatusCode, Current: cur, Visited: visited, Redirects: redirects, Retried: retried, SelfHost: selfHost}
		// The client has already failed on a Location that is no address, which counts as a file that did not arrive.
		if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" {
			if ref, err := url.Parse(loc); err == nil {
				answer.Next = req.URL.ResolveReference(ref).String()
			}
		}
		if !answer.Step().Read {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, politeness.RobotsMaxBytes+1))
		_ = resp.Body.Close()
		ttl := politeness.RobotsCacheTTL
		switch {
		case readErr != nil && ctx.Err() != nil:
			return nil, false, "timeout"
		case readErr != nil && !errors.Is(readErr, context.DeadlineExceeded) && !os.IsTimeout(readErr):
			return refuse("robots_unreachable: mid-stream read error")
		case readErr != nil, len(raw) > politeness.RobotsMaxBytes:
			// The file stalled or is longer than is read: the whole lines that came count.
			raw = []byte(politeness.TrimToCompleteRobotsLines(string(raw[:min(len(raw), politeness.RobotsMaxBytes)])))
			if readErr != nil {
				ttl = politeness.RobotsDistressTTL
			}
		}
		entry := cache(politeness.ParseRobotsTxt(string(raw), token, now.Add(ttl)))
		if !entry.Allowed(u.RequestURI()) {
			return entry, false, "robots_disallowed"
		}
		return entry, true, ""
	}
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
	limit := DefaultPhotoMaxItems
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
	// Only a hit with a picture takes one of the places, and a hit beyond them says so.
	withPicture := 0
	for i := range out {
		rawURL := strings.TrimSpace(out[i].ImageURL)
		if rawURL == "" {
			continue
		}
		if withPicture++; withPicture > limit {
			out[i].PhotoSkipped = "over_limit"
			continue
		}
		cleanURL, ok := websearch.ValidatePhotoFetchURL(rawURL, selfHost)
		if !ok {
			out[i].PhotoSkipped = "invalid_url"
			continue
		}
		u, _ := url.Parse(cleanURL)
		h := politeness.CanonicalHost(u.Hostname())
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

// waitPhotoHostTurn waits for the host's pause and takes the next slot. It holds the host for both, so that fetches
// which reach one host together (several searches, or redirects from other hosts) go one after another, each a pause
// after the one before, and do not all find the host free.
func waitPhotoHostTurn(ctx context.Context, hs *politeness.HostState, crawlDelay time.Duration, nowFn func() time.Time) (bool, string) {
	if hs.Acquire(ctx) != nil {
		return false, "timeout"
	}
	defer hs.Release()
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
