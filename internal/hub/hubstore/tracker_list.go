package hubstore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
	MaxSingleTrackerFrameBytes = 768 * 1024
	TrackerChunkB64Chars       = 450000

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

func isTrackerDisabledFlag(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "false", "0", "disabled", "no":
		return true
	}
	return false
}

// BuildTrackerListFrames builds WebSocket JSON frames (`tracker_list` when <= 768 KiB, else `tracker_list_chunk` frames).
func BuildTrackerListFrames(version string, hosts []string) [][]byte {
	if strings.TrimSpace(version) == "" || len(hosts) == 0 {
		return nil
	}
	fetchedAtMs := time.Now().UnixMilli()
	rawBytes := []byte(strings.Join(hosts, "\n"))
	sha := sha256Hex(rawBytes)
	gzBytes, err := gzipCompressBytes(rawBytes)
	if err != nil {
		return nil
	}
	b64 := base64.StdEncoding.EncodeToString(gzBytes)

	singleFrame, err := json.Marshal(map[string]any{
		"type": "tracker_list", "version": version, "sha256": sha,
		"hostCount": len(hosts), "fetchedAt": fetchedAtMs, "hostsGzipB64": b64,
	})
	if err == nil && len(singleFrame) <= MaxSingleTrackerFrameBytes {
		return [][]byte{singleFrame}
	}

	totalChunks := (len(b64) + TrackerChunkB64Chars - 1) / TrackerChunkB64Chars
	frames := make([][]byte, 0, totalChunks)
	for idx := 0; idx < totalChunks; idx++ {
		start, end := idx*TrackerChunkB64Chars, min(len(b64), (idx+1)*TrackerChunkB64Chars)
		frameBytes, err := json.Marshal(map[string]any{
			"type": "tracker_list_chunk", "version": version, "sha256": sha,
			"hostCount": len(hosts), "fetchedAt": fetchedAtMs,
			"chunkIndex": idx, "totalChunks": totalChunks, "data": b64[start:end],
		})
		if err != nil {
			return nil
		}
		frames = append(frames, frameBytes)
	}
	return frames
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
	if isTrackerDisabledFlag(tm.getenv("EDGEFETCH_TRACKER_LIST")) {
		return false
	}
	if tm.store != nil {
		if v, ok := tm.store.GetSetting("tracker_list"); ok && isTrackerDisabledFlag(v) {
			return false
		}
	}
	return true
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
	lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
	hosts := make([]string, 0, len(lines))
	for _, l := range lines {
		if h := strings.TrimSpace(l); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) < trackerlist.MinHosts || len(hosts) > trackerlist.MaxHosts {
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
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, tm.sourceURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", TrackerListUserAgent)
	req.Header.Set("Accept", "text/plain")
	if prevMeta.ETag != "" {
		req.Header.Set("If-None-Match", prevMeta.ETag)
	}
	if prevMeta.LastModified != "" {
		req.Header.Set("If-Modified-Since", prevMeta.LastModified)
	}

	resp, err := tm.client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified {
		if prevCount == 0 {
			return false, errors.New("unexpected 304 Not Modified without cached list")
		}
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	if ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))); ct != "" && !strings.HasPrefix(ct, "text/plain") {
		return false, fmt.Errorf("invalid content-type %q (expected text/plain)", ct)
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
		FetchedAt: time.Now().UnixMilli(), HostCount: len(list.Hosts), RawParsedHostCount: list.ParsedHosts,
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
