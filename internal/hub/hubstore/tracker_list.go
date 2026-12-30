package hubstore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/trackerlist"
)

const (
	TrackerListUserAgent       = "EdgeFetch"
	DefaultTrackerInitialDelay = 3 * time.Minute
	DefaultTrackerPollInterval = 6 * time.Hour
	DefaultTrackerRefreshAge   = 24 * time.Hour

	trackerBlobNamespace = "system_tracker"
	trackerMetaSetting   = "tracker_list_meta"
)

type persistedTrackerMeta struct {
	Version            string `json:"version"`
	LastModified       string `json:"lastModified,omitempty"`
	ETag               string `json:"etag,omitempty"`
	FetchedAt          int64  `json:"fetchedAt"`
	HostCount          int    `json:"hostCount"`
	RawParsedHostCount int    `json:"rawParsedHostCount"`
	SHA256             string `json:"sha256"`
	BlobSHA            string `json:"blobSha"`
	SourceURL          string `json:"sourceUrl"`
	LicenseURL         string `json:"licenseUrl"`
}

// TrackerConfig configures TrackerManager lifecycle, storage, HTTP transport, and update notifications.
type TrackerConfig struct {
	Store         *Store
	SourceURL     string
	Client        *http.Client
	InitialDelay  time.Duration
	PollInterval  time.Duration
	RefreshMaxAge time.Duration
	SelfHost      string
	PublicOrigin  string
	Getenv        func(string) string
	OnUpdate      func(version string, hosts []string)
}

// TrackerManager manages runtime EasyPrivacy validation, persistence, and delayed background refreshes.
type TrackerManager struct {
	mu            sync.RWMutex
	store         *Store
	sourceURL     string
	client        *http.Client
	initialDelay  time.Duration
	pollInterval  time.Duration
	refreshMaxAge time.Duration
	ownOrigins    []string
	getenv        func(string) string
	onUpdate      func(version string, hosts []string)

	meta  persistedTrackerMeta
	hosts []string

	startOnce sync.Once
	stopOnce  sync.Once
	stopCh    chan struct{}
}

// BuildTrackerListFrames returns the messages that bring a list to a node.
func BuildTrackerListFrames(version string, hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	raw := []byte(strings.Join(hosts, "\n"))
	packed, err := gzipCompressBytes(raw)
	if err != nil {
		return nil
	}
	return trackerlist.Packed{
		Version: strings.TrimSpace(version), SHA256: sha256Hex(raw), HostCount: len(hosts), FetchedAt: time.Now().UnixMilli(),
		Hosts: base64.StdEncoding.EncodeToString(packed),
	}.Frames()
}

// NewTrackerManager creates a TrackerManager, loading any persisted list from Store with ZERO network I/O.
func NewTrackerManager(cfg TrackerConfig) (*TrackerManager, error) {
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	srcURL := strings.TrimSpace(cfg.SourceURL)
	if srcURL == "" {
		srcURL = trackerlist.SourceURL
	}
	initDelay := cfg.InitialDelay
	if initDelay <= 0 {
		initDelay = DefaultTrackerInitialDelay
	}
	if envMs := strings.TrimSpace(getenv("EDGEFETCH_TRACKER_INITIAL_DELAY_MS")); envMs != "" && (cfg.InitialDelay <= 0 || cfg.InitialDelay == DefaultTrackerInitialDelay) {
		if ms, err := strconv.ParseInt(envMs, 10, 64); err == nil && ms >= 0 {
			initDelay = max(time.Millisecond, time.Duration(ms)*time.Millisecond)
		}
	}
	pollInt := cfg.PollInterval
	if pollInt <= 0 {
		pollInt = DefaultTrackerPollInterval
	}
	maxAge := cfg.RefreshMaxAge
	if maxAge <= 0 {
		maxAge = DefaultTrackerRefreshAge
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}

	tm := &TrackerManager{
		store: cfg.Store, sourceURL: srcURL, client: client,
		initialDelay: initDelay, pollInterval: pollInt, refreshMaxAge: maxAge,
		ownOrigins: []string{cfg.SelfHost, cfg.PublicOrigin},
		getenv:     getenv, onUpdate: cfg.OnUpdate, stopCh: make(chan struct{}),
	}
	if tm.IsEnabled() && tm.store != nil {
		tm.loadPersistedFromStore()
	}
	return tm, nil
}

// IsEnabled reports whether runtime EasyPrivacy tracker blocking is enabled via env and Hub settings.
func (tm *TrackerManager) IsEnabled() bool {
	setting := ""
	if tm.store != nil {
		setting, _ = tm.store.GetSetting("tracker_list")
	}
	return !trackerlist.Disabled(tm.getenv("EDGEFETCH_TRACKER_LIST"), setting)
}

func (tm *TrackerManager) loadPersistedFromStore() {
	rawMeta, ok := tm.store.GetSetting(trackerMetaSetting)
	if !ok || strings.TrimSpace(rawMeta) == "" {
		return
	}
	var meta persistedTrackerMeta
	if json.Unmarshal([]byte(rawMeta), &meta) != nil || meta.Version == "" || !isValidSHA256Hex(meta.BlobSHA) || !isValidSHA256Hex(meta.SHA256) {
		return
	}
	decoded, found, err := tm.store.GetDecodedBlob(trackerBlobNamespace, meta.BlobSHA, MaxArtifactContentBytes)
	if !found || err != nil || sha256Hex(decoded) != meta.SHA256 {
		return
	}
	hosts, err := trackerlist.ReadStored(string(decoded))
	if err != nil {
		return
	}
	meta.HostCount = len(hosts)
	tm.mu.Lock()
	tm.meta, tm.hosts = meta, hosts
	tm.mu.Unlock()
}

// Status returns the current tracker list readiness and metadata snapshot.
func (tm *TrackerManager) Status() map[string]any {
	enabled := tm.IsEnabled()
	tm.mu.RLock()
	meta, hostCount := tm.meta, len(tm.hosts)
	tm.mu.RUnlock()
	if !enabled {
		return map[string]any{
			"available": false, "enabled": false, "version": "", "hostCount": 0,
			"fetchedAt": int64(0), "sourceUrl": tm.sourceURL, "licenseUrl": trackerlist.LicenseURL,
		}
	}
	return map[string]any{
		"available": meta.Version != "" && hostCount > 0, "enabled": true, "version": meta.Version,
		"hostCount": hostCount, "fetchedAt": meta.FetchedAt, "sourceUrl": tm.sourceURL,
		"licenseUrl": trackerlist.LicenseURL, "sha256": meta.SHA256, "lastModified": meta.LastModified,
	}
}

// CurrentList returns the active tracker list version and a copy of the host slice.
func (tm *TrackerManager) CurrentList() (version string, hosts []string) {
	if !tm.IsEnabled() {
		return "", nil
	}
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if tm.meta.Version == "" || len(tm.hosts) == 0 {
		return "", nil
	}
	return tm.meta.Version, slices.Clone(tm.hosts)
}

func (tm *TrackerManager) needsScheduledRefresh() bool {
	if !tm.IsEnabled() {
		return false
	}
	tm.mu.RLock()
	fetchedAt, hasHosts := tm.meta.FetchedAt, len(tm.hosts) > 0
	tm.mu.RUnlock()
	return !hasHosts || fetchedAt <= 0 || time.Since(time.UnixMilli(fetchedAt)) >= tm.refreshMaxAge
}

// RefreshNow downloads, validates, persists, and activates the EasyPrivacy list immediately.
func (tm *TrackerManager) RefreshNow(ctx context.Context) (updated bool, err error) {
	if !tm.IsEnabled() {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tm.mu.RLock()
	prevMeta, prevCount := tm.meta, len(tm.hosts)
	tm.mu.RUnlock()

	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := tm.download(reqCtx, prevMeta)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified {
		if prevCount == 0 {
			return false, errors.New("unexpected 304 Not Modified without cached list")
		}
		nowMs := time.Now().UTC().UnixMilli()
		tm.mu.Lock()
		tm.meta.FetchedAt = nowMs
		if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
			tm.meta.ETag = etag
		}
		if lastMod := strings.TrimSpace(resp.Header.Get("Last-Modified")); lastMod != "" {
			tm.meta.LastModified = lastMod
		}
		updatedMeta := tm.meta
		tm.mu.Unlock()
		if tm.store != nil {
			if metaJSON, err := json.Marshal(updatedMeta); err == nil {
				tm.store.SetSetting(trackerMetaSetting, string(metaJSON))
			}
		}
		return false, nil
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, trackerlist.MaxBytes+1))
	if err != nil {
		return false, err
	}
	list, err := trackerlist.Parse(string(rawBytes), prevCount, tm.ownOrigins...)
	if err != nil {
		return false, err
	}

	joined := []byte(strings.Join(list.Hosts, "\n"))
	contentSHA := sha256Hex(joined)
	var blobSHA string
	if tm.store != nil {
		if blobSHA, _, _, _, err = tm.store.PutRawBlob(trackerBlobNamespace, joined); err != nil {
			return false, err
		}
	}

	lastMod := strings.TrimSpace(resp.Header.Get("Last-Modified"))
	if lastMod == "" {
		lastMod = list.LastModified
	}
	nextMeta := persistedTrackerMeta{
		Version: list.Version, LastModified: lastMod, ETag: strings.TrimSpace(resp.Header.Get("ETag")),
		FetchedAt: time.Now().UTC().UnixMilli(), HostCount: len(list.Hosts), RawParsedHostCount: list.ParsedHosts,
		SHA256: contentSHA, BlobSHA: blobSHA, SourceURL: tm.sourceURL, LicenseURL: trackerlist.LicenseURL,
	}
	if tm.store != nil {
		if metaJSON, err := json.Marshal(nextMeta); err == nil {
			tm.store.SetSetting(trackerMetaSetting, string(metaJSON))
		}
	}

	changed := prevMeta.Version != nextMeta.Version || prevMeta.SHA256 != nextMeta.SHA256
	tm.mu.Lock()
	tm.meta, tm.hosts = nextMeta, list.Hosts
	cb := tm.onUpdate
	tm.mu.Unlock()
	if changed && cb != nil {
		cb(list.Version, slices.Clone(list.Hosts))
	}
	return changed, nil
}

// download asks for the list, unless it is still the one that prev describes: then the answer is a 304.
func (tm *TrackerManager) download(ctx context.Context, prev persistedTrackerMeta) (*http.Response, error) {
	client := *tm.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for address, redirects := tm.sourceURL, 0; ; redirects++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", TrackerListUserAgent)
		req.Header.Set("Accept", "text/plain")
		if prev.ETag != "" {
			req.Header.Set("If-None-Match", prev.ETag)
		}
		if prev.LastModified != "" {
			req.Header.Set("If-Modified-Since", prev.LastModified)
		}
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode == http.StatusNotModified {
			return resp, err
		}
		next, err := trackerlist.Answer{
			Asked: address, Redirects: redirects, Status: resp.StatusCode,
			Location: resp.Header.Get("Location"), ContentType: resp.Header.Get("Content-Type"),
		}.Next()
		if err == nil && next == "" {
			return resp, nil
		}
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		address = next
	}
}

// StartBackground schedules the initial delayed refresh (`InitialDelay`) followed by `PollInterval` checks.
func (tm *TrackerManager) StartBackground(ctx context.Context) {
	if !tm.IsEnabled() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tm.startOnce.Do(func() {
		go func() {
			timer := time.NewTimer(tm.initialDelay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-tm.stopCh:
				return
			case <-timer.C:
				if tm.needsScheduledRefresh() {
					_, _ = tm.RefreshNow(ctx)
				}
			}
			ticker := time.NewTicker(tm.pollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tm.stopCh:
					return
				case <-ticker.C:
					if tm.needsScheduledRefresh() {
						_, _ = tm.RefreshNow(ctx)
					}
				}
			}
		}()
	})
}

// Stop halts background refresh timers.
func (tm *TrackerManager) Stop() {
	tm.stopOnce.Do(func() { close(tm.stopCh) })
}
