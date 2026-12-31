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
	DefaultPhotoCacheTTL = 7 * 24 * time.Hour
	// DefaultPhotoUserAgent identifies photo and robots.txt fetches.
	DefaultPhotoUserAgent = "EdgeFetch (bot@edgefetch.dev)"

	maxPhotoRedirects   = 3
	photoFetchTimeout   = 10 * time.Second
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
	OwnerID      string
	Private      bool
	TTL          time.Duration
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

func photoArtifactURL(publicOrigin, artifactID string) string {
	base := strings.TrimRight(strings.TrimSpace(publicOrigin), "/")
	if base == "" {
		return "/v1/artifacts/" + artifactID
	}
	return base + "/v1/artifacts/" + artifactID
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

func (s *Store) putPhotoEntry(entry *photoCacheEntry, ownerID string, isPrivate, recordArtifact bool) {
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
	if recordArtifact {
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
			TotalChars: entry.ContentBytes,
			CreatedAt:  entry.FetchedAtMs,
		}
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

func checkPhotoRobots(ctx context.Context, client *http.Client, reg *politeness.Registry, targetURL, selfHost, ua string, now time.Time) bool {
	u, err := url.Parse(targetURL)
	if err != nil || u.Host == "" {
		return false
	}
	origin := u.Scheme + "://" + u.Host
	token := politeness.CanonicalProductToken(ua)
	hs := reg.Get(u.Hostname(), now)
	if cached := hs.CachedRobotsFor(now, origin, token); cached != nil {
		if cached.Distressed {
			return false
		}
		return cached.Allowed(u.RequestURI())
	}
	robotsURL := origin + "/robots.txt"
	cur := robotsURL
	for hops := 0; hops <= maxPhotoRedirects; hops++ {
		if _, ok := websearch.ValidatePhotoFetchURL(cur, selfHost); !ok {
			return false
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return false
		}
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		status := resp.StatusCode
		loc := resp.Header.Get("Location")
		var body []byte
		truncated := false
		if status >= 200 && status < 300 {
			raw, rErr := io.ReadAll(io.LimitReader(resp.Body, politeness.RobotsMaxBytes+1))
			_ = resp.Body.Close()
			if rErr != nil {
				return false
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
				return false
			}
			nextURL, err := url.Parse(loc)
			if err != nil {
				return false
			}
			base, _ := url.Parse(cur)
			cur = base.ResolveReference(nextURL).String()
			continue
		}
		if politeness.RobotsUnreachable(status) != "" {
			return false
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
		return entry.Allowed(u.RequestURI())
	}
	return false
}

func applyCachedPhotoFields(r *websearch.Result, e *photoCacheEntry, publicOrigin string, updated bool) {
	r.PhotoSHA256 = e.ContentSHA
	r.ArtifactID = e.ArtifactID
	r.ArtifactURL = photoArtifactURL(publicOrigin, e.ArtifactID)
	r.ImageMimeType = e.MimeType
	r.ImageBytes = e.ContentBytes
	if e.Width > 0 {
		r.ImageWidth = e.Width
	}
	if e.Height > 0 {
		r.ImageHeight = e.Height
	}
	r.PhotoCached = true
	r.PhotoR2Updated = updated
}

// CacheSearchPhotos fetches, validates, deduplicates, and stores images from search results into Store.
// Blobs are written only when new content bytes differ from the cached digest or the blob is not yet stored.
func CacheSearchPhotos(ctx context.Context, results []websearch.Result, opts PhotoCacheOptions) []websearch.Result {
	if opts.Store == nil || len(results) == 0 {
		return results
	}
	out := make([]websearch.Result, len(results))
	copy(out, results)

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultPhotoCacheTTL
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
	limit := len(out)
	if opts.MaxItems > 0 && opts.MaxItems < limit {
		limit = opts.MaxItems
	}
	client := safePhotoClient(opts.Client)
	robotsClient := client
	if opts.RobotsClient != nil {
		robotsClient = safePhotoClient(opts.RobotsClient)
	}
	selfHost := photoSelfHost(opts.PublicOrigin)
	scopePrefix, blobNS := photoScope(opts.OwnerID, opts.Private)
	cleanOwner := strings.TrimSpace(opts.OwnerID)

	jobs := make(chan int, limit)
	for i := range limit {
		if strings.TrimSpace(out[i].ImageURL) != "" {
			jobs <- i
		}
	}
	close(jobs)

	workers := min(defaultPhotoWorkers, max(1, len(jobs)))
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				cacheOnePhoto(ctx, &out[idx], opts.Store, client, robotsClient, reg, opts.PublicOrigin, selfHost, scopePrefix, blobNS, cleanOwner, opts.Private, ua, maxBytes, ttl, nowFn())
			}
		}()
	}
	wg.Wait()
	return out
}

func cacheOnePhoto(
	ctx context.Context,
	r *websearch.Result,
	store *Store,
	client, robotsClient *http.Client,
	reg *politeness.Registry,
	publicOrigin, selfHost, scopePrefix, blobNS, ownerID string,
	isPrivate bool,
	ua string,
	maxBytes int,
	ttl time.Duration,
	now time.Time,
) {
	cleanURL, ok := websearch.ValidatePhotoFetchURL(r.ImageURL, selfHost)
	if !ok {
		return
	}
	nowMs := now.UnixMilli()
	cacheKey := scopePrefix + "\x00" + cleanURL
	prev := store.getPhotoEntry(cacheKey)
	hasBlob := store.photoBlobExists(prev)
	if prev != nil && nowMs < prev.ExpiresAtMs && hasBlob {
		applyCachedPhotoFields(r, prev, publicOrigin, false)
		return
	}

	curURL := cleanURL
	for hops := 0; hops <= maxPhotoRedirects; hops++ {
		validURL, valid := websearch.ValidatePhotoFetchURL(curURL, selfHost)
		if !valid {
			return
		}
		if !checkPhotoRobots(ctx, robotsClient, reg, validURL, selfHost, ua, now) {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, validURL, nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif,*/*;q=0.8")
		if prev != nil && hasBlob {
			if prev.ETag != "" {
				req.Header.Set("If-None-Match", prev.ETag)
			}
			if prev.LastModified != "" {
				req.Header.Set("If-Modified-Since", prev.LastModified)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		status := resp.StatusCode
		if status == 301 || status == 302 || status == 303 || status == 307 || status == 308 {
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			if loc == "" || hops == maxPhotoRedirects {
				return
			}
			nextRef, err := url.Parse(loc)
			if err != nil {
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
			refreshed.ExpiresAtMs = nowMs + ttl.Milliseconds()
			if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
				refreshed.ETag = etag
			}
			if lm := strings.TrimSpace(resp.Header.Get("Last-Modified")); lm != "" {
				refreshed.LastModified = lm
			}
			store.putPhotoEntry(&refreshed, ownerID, isPrivate, false)
			applyCachedPhotoFields(r, &refreshed, publicOrigin, false)
			return
		}
		if status < 200 || status >= 300 {
			_ = resp.Body.Close()
			return
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
		_ = resp.Body.Close()
		if rErr != nil || len(body) == 0 || len(body) > maxBytes {
			return
		}
		info := websearch.InspectPhoto(body)
		if !info.Valid {
			return
		}
		newContentSHA := sha256Hex(body)
		artifactID := sha256Hex([]byte(scopePrefix + "\x00" + newContentSHA))
		var blobSHA string
		contentBytes := len(body)
		needWrite := true
		if prev != nil && prev.Scope == scopePrefix && prev.ContentSHA == newContentSHA && hasBlob {
			needWrite = false
			blobSHA = prev.BlobSHA
			contentBytes = prev.ContentBytes
		} else if existing := store.findPhotoByContentSHA(scopePrefix, newContentSHA); existing != nil && store.photoBlobExists(existing) {
			needWrite = false
			blobSHA = existing.BlobSHA
			contentBytes = existing.ContentBytes
		}
		if needWrite {
			var err error
			blobSHA, _, contentBytes, _, err = store.putPhotoBlob(blobNS, body)
			if err != nil {
				return
			}
		}
		entry := &photoCacheEntry{
			Key:          cacheKey,
			Scope:        scopePrefix,
			SourceURL:    cleanURL,
			Namespace:    blobNS,
			BlobSHA:      blobSHA,
			ContentSHA:   newContentSHA,
			ArtifactID:   artifactID,
			MimeType:     info.MimeType,
			Width:        info.Width,
			Height:       info.Height,
			ContentBytes: contentBytes,
			ETag:         strings.TrimSpace(resp.Header.Get("ETag")),
			LastModified: strings.TrimSpace(resp.Header.Get("Last-Modified")),
			FetchedAtMs:  nowMs,
			ExpiresAtMs:  nowMs + ttl.Milliseconds(),
		}
		store.putPhotoEntry(entry, ownerID, isPrivate, needWrite)
		applyCachedPhotoFields(r, entry, publicOrigin, needWrite)
		return
	}
}
